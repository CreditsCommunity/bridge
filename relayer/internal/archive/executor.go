package archive

// The contract executor of a replay (plan Decision 30): the jar and JDK of ReplayCfg as a child process, with
// the services of the node it asks (apiexec) answered here. It gets no environment, a temporary working
// directory, limits on time and memory, its own process group and is killed with the relayer.

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/apache/thrift/lib/go/thrift"
	"golang.org/x/sys/unix"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive/gen/apiexec"
	"github.com/CreditsCommunity/bridge/relayer/internal/archive/gen/executor"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

const (
	executorVersion = 4                // cs::Executor::EXECUTOR_VERSION
	executionTimeMs = 10_000           // of one call; the node uses 2 s, a cold JVM needs more
	startTimeout    = 90 * time.Second // of the executor
	rpcTimeout      = 2 * time.Minute
	cpuSeconds      = 3 * 3600 // of one executor process; a replay is bounded by replayTimeout
)

// ErrExecutor is a failure of the replay executor, not of a contract.
var ErrExecutor = errors.New("archive: the replay executor")

// nodeStub answers what the executor asks its node. The contracts of the bridge ask only the block time and
// send transactions, which the executor itself returns; anything else would make the replay differ from the
// chain, and fails it.
type nodeStub struct {
	mu       sync.Mutex
	times    map[int64]int64 // access id of a call -> its block time
	violated string
}

func ok() *general.APIResponse { return &general.APIResponse{} }

func (s *nodeStub) refuse(what string) *general.APIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.violated = what
	return &general.APIResponse{Code: 1, Message: "not available in a replay"}
}

func (s *nodeStub) GetDateTime(_ context.Context, id general.AccessID) (*apiexec.GetDateTimeResult_, error) {
	s.mu.Lock()
	ms, found := s.times[int64(id)]
	s.mu.Unlock()
	if !found { // a getter has no block, as on the node
		return &apiexec.GetDateTimeResult_{Status: &general.APIResponse{Code: 1, Message: "Failure: "}}, nil
	}
	return &apiexec.GetDateTimeResult_{Status: ok(), Timestamp: ms}, nil
}

func (s *nodeStub) SendTransaction(context.Context, general.AccessID, *api.Transaction) (*apiexec.SendTransactionResult_, error) {
	return &apiexec.SendTransactionResult_{Status: ok()}, nil
}

func (s *nodeStub) GetSeed(context.Context, general.AccessID) (*apiexec.GetSeedResult_, error) {
	return &apiexec.GetSeedResult_{Status: s.refuse("a seed")}, nil
}

func (s *nodeStub) SmartContractGet(context.Context, general.AccessID, general.Address) (*apiexec.SmartContractGetResult_, error) {
	return &apiexec.SmartContractGetResult_{Status: s.refuse("another contract")}, nil
}

func (s *nodeStub) WalletIdGet(context.Context, general.AccessID, general.Address) (*api.WalletIdGetResult_, error) {
	return &api.WalletIdGetResult_{Status: s.refuse("a wallet id")}, nil
}

func (s *nodeStub) WalletBalanceGet(context.Context, general.Address) (*api.WalletBalanceGetResult_, error) {
	return &api.WalletBalanceGetResult_{Status: s.refuse("a balance"), Balance: &general.Amount{}}, nil
}

func (s *nodeStub) PoolGet(context.Context, int64) (*apiexec.PoolGetResult_, error) {
	return &apiexec.PoolGetResult_{Status: s.refuse("a block")}, nil
}

type executorEngine struct {
	work     string
	contract [32]byte
	code     []*general.ByteCodeObject
	stub     *nodeStub
	server   *thrift.TSimpleServer
	cmd      *exec.Cmd
	done     <-chan struct{}
	trans    thrift.TTransport
	client   *executor.ContractExecutorClient
	accessID int64
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// portIsFree fails when something already listens on port: the replay would talk to that executor.
func portIsFree(port int) error {
	l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return fmt.Errorf("replay.port %d is in use: %w", port, err)
	}
	return l.Close()
}

// classPath is the files the manifest of jar loads from the jar's directory (the community executor names
// sc-api-support.jar there). Entries that lead elsewhere are left out; a jar that cannot be read names none,
// and java will not start on it.
func classPath(jar string) []string {
	z, err := zip.OpenReader(jar)
	if err != nil {
		return nil
	}
	defer z.Close()
	f, err := z.Open("META-INF/MANIFEST.MF")
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<16))
	if err != nil {
		return nil
	}
	// a long line goes on in lines that start with a space
	text := strings.NewReplacer("\r\n ", "", "\n ", "", "\r\n", "\n").Replace(string(data))
	var out []string
	for _, line := range strings.Split(text, "\n") {
		entries, ok := strings.CutPrefix(line, "Class-Path:")
		if !ok {
			continue
		}
		for _, e := range strings.Fields(entries) {
			if filepath.IsLocal(e) {
				out = append(out, filepath.Join(filepath.Dir(jar), e))
			}
		}
	}
	return out
}

// executorConfinement is what the JVM may touch: its own code, what a JVM reads of the system and its working
// directory; TCP only to listen on its port and to reach the stub.
func executorConfinement(cfg config.ReplayCfg, work string, port, stubPort int) confinement {
	read := []string{cfg.JDK, cfg.ExecutorJar, "/usr", "/lib", "/lib64", "/proc", "/sys/fs/cgroup",
		"/sys/devices/system/cpu", "/sys/kernel/mm", "/dev/urandom", "/dev/random", "/etc/ld.so.cache",
		"/etc/localtime", "/etc/timezone", "/etc/nsswitch.conf", "/etc/hosts", "/etc/passwd"}
	// a distribution's JDK reads its configuration under /etc
	javas, _ := filepath.Glob("/etc/java*")
	read = append(append(read, javas...), classPath(cfg.ExecutorJar)...)
	return confinement{readOnly: read, readWrite: []string{work, "/dev/null"},
		bindPorts: []uint16{uint16(port)}, connectPorts: []uint16{uint16(stubPort)}}
}

// startExecutor starts an executor for contract with the byte code code.
func startExecutor(ctx context.Context, cfg config.ReplayCfg, contract [32]byte,
	code []*general.ByteCodeObject) (engine, error) {
	port := cfg.Port
	var err error
	if port == 0 {
		if port, err = freePort(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrExecutor, err)
		}
	}
	if err := portIsFree(port); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	work, err := os.MkdirTemp("", "relayer-replay-")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	e := &executorEngine{work: work, contract: contract, code: code, stub: &nodeStub{times: map[int64]int64{}},
		accessID: 1000}
	if err := e.start(ctx, cfg, port); err != nil {
		e.Close()
		return nil, fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	return e, nil
}

func (e *executorEngine) start(ctx context.Context, cfg config.ReplayCfg, port int) error {
	socket, err := thrift.NewTServerSocket("127.0.0.1:0")
	if err != nil {
		return err
	}
	if err := socket.Listen(); err != nil {
		return err
	}
	stubPort := socket.Addr().(*net.TCPAddr).Port
	e.server = thrift.NewTSimpleServer4(apiexec.NewAPIEXECProcessor(e.stub), socket,
		thrift.NewTBufferedTransportFactory(8192), thrift.NewTBinaryProtocolFactoryConf(nil))
	server := e.server
	go func() { _ = server.AcceptLoop() }()

	settings := fmt.Sprintf("node.api.host=127.0.0.1\nnode.api.port=1\ncontract.executor.host=127.0.0.1\n"+
		"contract.executor.port=%d\ncontract.executor.node.api.host=127.0.0.1\ncontract.executor.node.api.port=%d\n"+
		"contract.executor.read.client.timeout=0\njdk.path=%s\n", port, stubPort, cfg.JDK)
	if err := os.WriteFile(filepath.Join(e.work, "settings.properties"), []byte(settings), 0o600); err != nil {
		return err
	}
	logPath := filepath.Join(e.work, "executor.log")
	log, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(filepath.Join(cfg.JDK, "bin", "java"), "-Xmx768m", "-XX:MaxMetaspaceSize=256m",
		"-XX:MaxDirectMemorySize=64m", "-XX:-UsePerfData", "-Djava.io.tmpdir="+e.work, "-Duser.home="+e.work,
		"-jar", cfg.ExecutorJar)
	cmd.Dir = e.work
	cmd.Env = []string{"LANG=C.UTF-8", "HOME=" + e.work, "TMPDIR=" + e.work}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	done, err := startConfined(cmd, executorConfinement(cfg, e.work, port, stubPort))
	if err != nil {
		return err
	}
	e.cmd, e.done = cmd, done
	for resource, limit := range map[int]uint64{unix.RLIMIT_CORE: 0, unix.RLIMIT_FSIZE: 256 << 20,
		unix.RLIMIT_NOFILE: 1024, unix.RLIMIT_CPU: cpuSeconds} {
		if err := unix.Prlimit(cmd.Process.Pid, resource, &unix.Rlimit{Cur: limit, Max: limit}, nil); err != nil {
			return fmt.Errorf("limit: %w", err)
		}
	}

	conf := &thrift.TConfiguration{ConnectTimeout: 5 * time.Second, SocketTimeout: rpcTimeout}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for {
		trans := thrift.NewTBufferedTransport(thrift.NewTSocketConf(addr, conf), 8192)
		if err := trans.Open(); err == nil {
			in := thrift.NewTBinaryProtocolConf(trans, conf)
			out := thrift.NewTBinaryProtocolConf(trans, conf)
			client := executor.NewContractExecutorClient(thrift.NewTStandardClient(in, out))
			if _, err := client.GetExecutorBuildVersion(ctx, executorVersion); err == nil {
				e.trans, e.client = trans, client
				return ownsListener(cmd.Process.Pid, port)
			}
			_ = trans.Close()
		}
		select {
		case <-done:
			return fmt.Errorf("it exited: %s", logTail(logPath))
		case <-ctx.Done():
			return fmt.Errorf("it did not answer: %w: %s", ctx.Err(), logTail(logPath))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func logTail(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	return string(data[max(0, len(data)-1000):])
}

// the loopback address of a listener in /proc/net/tcp and tcp6 (IPv4-mapped and ::1)
var loopback = map[string]bool{"0100007F": true, "0000000000000000FFFF00000100007F": true,
	"00000000000000000000000001000000": true}

// ownsListener checks that every socket listening on port is of the process pid and on the loopback address.
func ownsListener(pid, port int) error {
	own := map[string]bool{}
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return err
	}
	for _, fd := range fds {
		if link, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd.Name())); err == nil {
			own[link] = true
		}
	}
	found := false
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(table)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			fields := strings.Fields(lines.Text())
			if len(fields) < 10 || fields[3] != "0A" { // LISTEN
				continue
			}
			addr, hexPort, _ := strings.Cut(fields[1], ":")
			if p, err := strconv.ParseUint(hexPort, 16, 16); err != nil || int(p) != port {
				continue
			}
			if !own["socket:["+fields[9]+"]"] {
				f.Close()
				return fmt.Errorf("port %d is served by another process", port)
			}
			if !loopback[addr] {
				f.Close()
				return fmt.Errorf("the executor listens beyond the loopback address (it must honour "+
					"contract.executor.host, as the community executor does): %s", addr)
			}
			found = true
		}
		f.Close()
		if err := lines.Err(); err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("nothing listens on port %d", port)
	}
	return nil
}

// Close kills the executor's process group and removes its working directory.
func (e *executorEngine) Close() {
	if e.trans != nil {
		_ = e.trans.Close()
	}
	if e.cmd != nil {
		_ = syscall.Kill(-e.cmd.Process.Pid, syscall.SIGKILL)
		<-e.done
		e.cmd = nil // once reaped, its process id is free for another
	}
	if e.server != nil {
		_ = e.server.Stop()
		e.server = nil
	}
	_ = os.RemoveAll(e.work)
}

// run gives fn an access id, with the block time ms of a call (none for a getter), and reports what the
// executor asked that a replay cannot answer.
func (e *executorEngine) run(ms *int64, fn func(general.AccessID) error) error {
	e.accessID++
	id := e.accessID
	e.stub.mu.Lock()
	if ms != nil {
		e.stub.times[id] = *ms
	}
	e.stub.mu.Unlock()
	err := fn(general.AccessID(id))
	e.stub.mu.Lock()
	defer e.stub.mu.Unlock()
	delete(e.stub.times, id)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrExecutor, err)
	case e.stub.violated != "":
		return fmt.Errorf("%w: the contract asked for %s", ErrExecutor, e.stub.violated)
	}
	return nil
}

func (e *executorEngine) binary(state []byte, modify bool) *executor.SmartContractBinary {
	if state == nil {
		state = []byte{}
	}
	return &executor.SmartContractBinary{ContractAddress: general.Address(e.contract[:]),
		Object: &general.ClassObject{ByteCodeObjects: e.code, Instance: state}, StateCanModify: modify}
}

func (e *executorEngine) execute(ctx context.Context, caller [32]byte, state []byte,
	methods []*executor.MethodHeader, ms int64) (out outcome, err error) {
	var r *executor.ExecuteByteCodeResult_
	err = e.run(&ms, func(id general.AccessID) (err error) {
		r, err = e.client.ExecuteByteCode(ctx, id, general.Address(caller[:]), e.binary(state, true), methods,
			executionTimeMs, executorVersion)
		return err
	})
	if err != nil {
		return outcome{}, err
	}
	if r.Status == nil || r.Status.Code != 0 || len(r.Results) == 0 {
		return outcome{Err: firstLine(r.Status)}, nil
	}
	res := r.Results[0]
	if res.Status == nil || res.Status.Code != 0 {
		return outcome{Err: firstLine(res.Status)}, nil
	}
	return outcome{OK: true, State: res.ContractsState[string(e.contract[:])]}, nil
}

func firstLine(s *general.APIResponse) string {
	if s == nil {
		return "no status"
	}
	line, _, _ := strings.Cut(s.Message, "\n")
	return line[:min(len(line), 300)]
}

func (e *executorEngine) Deploy(ctx context.Context, deployer [32]byte, ms int64) (outcome, error) {
	return e.execute(ctx, deployer, nil, []*executor.MethodHeader{}, ms)
}

func (e *executorEngine) Call(ctx context.Context, caller [32]byte, state []byte, method string,
	params []*general.Variant, ms int64) (outcome, error) {
	if params == nil {
		params = []*general.Variant{}
	}
	return e.execute(ctx, caller, state, []*executor.MethodHeader{{MethodName: method, Params: params}}, ms)
}

func (e *executorEngine) Get(ctx context.Context, state []byte, method string,
	params ...*general.Variant) (*general.Variant, error) {
	if params == nil {
		params = []*general.Variant{}
	}
	var r *executor.ExecuteByteCodeMultipleResult_
	err := e.run(nil, func(id general.AccessID) (err error) {
		r, err = e.client.ExecuteByteCodeMultiple(ctx, id, general.Address(e.contract[:]), e.binary(state, false),
			method, [][]*general.Variant{params}, executionTimeMs, executorVersion)
		return err
	})
	if err != nil {
		return nil, err
	}
	if r.Status == nil || r.Status.Code != 0 || len(r.Results) != 1 {
		return nil, fmt.Errorf("%w: %s: %s", ErrExecutor, method, firstLine(r.Status))
	}
	if res := r.Results[0]; res.Status == nil || res.Status.Code != 0 || res.RetVal == nil {
		return nil, fmt.Errorf("%w: %s: %s", ErrExecutor, method, firstLine(res.Status))
	}
	return r.Results[0].RetVal, nil
}
