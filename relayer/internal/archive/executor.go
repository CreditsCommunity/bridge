package archive

// The contract executor of a replay (plan Decision 30): the jar and JDK of ReplayCfg as a child process, with
// the services of the node it asks (apiexec) answered here. It gets no environment, a temporary working
// directory, limits on time and memory, its own process group and is killed with the relayer.

import (
	"context"
	"crypto/rand"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
// chain, and fails it. Access ids are random and each request counts against the one it names: what names
// another is refused and forgotten.
type nodeStub struct {
	mu       sync.Mutex
	current  int64
	time     *int64 // the block time of the current access id; nil for a getter
	violated string
}

func ok() *general.APIResponse { return &general.APIResponse{} }

func unavailable() *general.APIResponse {
	return &general.APIResponse{Code: 1, Message: "not available in a replay"}
}

// refuse records what against the access id, if it is the current one.
func (s *nodeStub) refuse(id int64, what string) *general.APIResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.current && id != 0 {
		s.violated = what
	}
	return unavailable()
}

// refuseCurrent is refuse for the requests that name no access id.
func (s *nodeStub) refuseCurrent(what string) *general.APIResponse {
	s.mu.Lock()
	id := s.current
	s.mu.Unlock()
	return s.refuse(id, what)
}

func (s *nodeStub) GetDateTime(_ context.Context, id general.AccessID) (*apiexec.GetDateTimeResult_, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if int64(id) != s.current || s.time == nil { // a getter has no block, as on the node
		return &apiexec.GetDateTimeResult_{Status: &general.APIResponse{Code: 1, Message: "Failure: "}}, nil
	}
	return &apiexec.GetDateTimeResult_{Status: ok(), Timestamp: *s.time}, nil
}

func (s *nodeStub) SendTransaction(context.Context, general.AccessID, *api.Transaction) (*apiexec.SendTransactionResult_, error) {
	return &apiexec.SendTransactionResult_{Status: ok()}, nil
}

func (s *nodeStub) GetSeed(_ context.Context, id general.AccessID) (*apiexec.GetSeedResult_, error) {
	return &apiexec.GetSeedResult_{Status: s.refuse(int64(id), "a seed")}, nil
}

func (s *nodeStub) SmartContractGet(_ context.Context, id general.AccessID, _ general.Address) (*apiexec.SmartContractGetResult_, error) {
	return &apiexec.SmartContractGetResult_{Status: s.refuse(int64(id), "another contract")}, nil
}

func (s *nodeStub) WalletIdGet(_ context.Context, id general.AccessID, _ general.Address) (*api.WalletIdGetResult_, error) {
	return &api.WalletIdGetResult_{Status: s.refuse(int64(id), "a wallet id")}, nil
}

func (s *nodeStub) WalletBalanceGet(context.Context, general.Address) (*api.WalletBalanceGetResult_, error) {
	return &api.WalletBalanceGetResult_{Status: s.refuseCurrent("a balance"), Balance: &general.Amount{}}, nil
}

func (s *nodeStub) PoolGet(context.Context, int64) (*apiexec.PoolGetResult_, error) {
	return &apiexec.PoolGetResult_{Status: s.refuseCurrent("a block")}, nil
}

// childOnly is the stub's listener: a connection that is not the executor's is closed before it is read.
type childOnly struct {
	*thrift.TServerSocket
	started <-chan struct{} // closed once pid is set
	pid     *int
}

func (c childOnly) Accept() (thrift.TTransport, error) {
	for {
		t, err := c.TServerSocket.Accept()
		if err != nil {
			return nil, err
		}
		<-c.started
		if sock, is := t.(*thrift.TSocket); is && c.ours(sock.Conn()) {
			return t, nil
		}
		_ = t.Close()
	}
}

func (c childOnly) ours(conn net.Conn) bool {
	peer, err1 := netip.ParseAddrPort(conn.RemoteAddr().String())
	local, err2 := netip.ParseAddrPort(conn.LocalAddr().String())
	return *c.pid > 0 && err1 == nil && err2 == nil && ownsSocket(*c.pid, unmap(peer), unmap(local)) == nil
}

func unmap(a netip.AddrPort) netip.AddrPort { return netip.AddrPortFrom(a.Addr().Unmap(), a.Port()) }

// dialExecutor opens the connection to the executor that is kept; a test replaces it.
var dialExecutor = func(addr string) (net.Conn, error) { return net.DialTimeout("tcp", addr, 5*time.Second) }

type executorEngine struct {
	work     string
	contract [32]byte
	code     []*general.ByteCodeObject
	stub     *nodeStub
	server   *thrift.TSimpleServer
	cmd      *exec.Cmd
	done     <-chan struct{}
	log      *os.File // of its output
	trans    thrift.TTransport
	client   *executor.ContractExecutorClient
	stubPort int
	// the stub accepts nothing before started is closed, and only from pid
	pid     int
	started chan struct{}
	unwatch func() bool

	// the watch of its sockets
	sockets  ownSockets
	alarm    func(name string, critical bool, details string)
	mu       sync.Mutex // of violated and raised
	violated error
	raised   bool
	stop     chan struct{}
	watching sync.WaitGroup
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

// What a JVM reads of the system: the directories of the shared libraries, the locale, and the few files it
// opens. No other part of /usr, so no program of the system.
func systemReads() []string {
	triplet := map[string]string{"amd64": "x86_64-linux-gnu", "arm64": "aarch64-linux-gnu"}[runtime.GOARCH]
	return []string{"/lib/" + triplet, "/usr/lib/" + triplet, "/lib64", "/usr/lib64", "/usr/lib/locale",
		"/proc/self", "/proc/meminfo", "/proc/cpuinfo", "/proc/stat", "/proc/cgroups", "/proc/sys/vm",
		"/sys/fs/cgroup", "/sys/devices/system/cpu", "/sys/kernel/mm", "/dev/urandom", "/dev/random",
		"/etc/ld.so.cache", "/etc/localtime", "/etc/timezone", "/etc/nsswitch.conf", "/etc/hosts", "/etc/passwd"}
}

// elfInterpreter is the dynamic loader program names, "" for a program that names none.
func elfInterpreter(program string) string {
	f, err := elf.Open(program)
	if err != nil {
		return ""
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			data, err := io.ReadAll(io.LimitReader(p.Open(), 4096))
			if err == nil {
				return strings.TrimRight(string(data), "\x00")
			}
		}
	}
	return ""
}

// executorConfinement is what the JVM may touch: its own code, what a JVM reads of the system and its working
// directory; to execute, its java and the loader that java names; TCP only to listen on its port and to reach
// the stub.
func executorConfinement(jdk string, jar []string, work string, port, stubPort int) confinement {
	java := filepath.Join(jdk, "bin", "java")
	execute := []string{java}
	if loader := elfInterpreter(java); loader != "" {
		execute = append(execute, loader)
	}
	read := append([]string{jdk}, systemReads()...)
	// a distribution's JDK reads its configuration under /etc
	javas, _ := filepath.Glob("/etc/java*")
	read = append(append(read, javas...), jar...)
	return confinement{ReadOnly: read, Execute: execute, ReadWrite: []string{work, "/dev/null"},
		BindPorts: []uint16{uint16(port)}, ConnectPorts: []uint16{uint16(stubPort)}}
}

// The modules of the JDK the executor is started without: jdk.unsupported and those that require it.
var modulesLeftOut = []string{"jdk.unsupported", "jdk.aot", "jdk.internal.vm.compiler",
	"jdk.internal.vm.compiler.management"}

// moduleArgs starts the executor in its module form (executor-community-4 and later; contract-executor's
// BUILDING.md, "Running"), with jar as jarFiles gives it. The modules of the JDK are read from its release file.
func moduleArgs(jdk string, jar []string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(jdk, "release"))
	if err != nil {
		return nil, fmt.Errorf("the modules of replay.jdk: %w", err)
	}
	var modules []string
	for _, line := range strings.Split(string(data), "\n") {
		if list, ok := strings.CutPrefix(strings.TrimSpace(line), "MODULES="); ok {
			modules = strings.Fields(strings.Trim(list, `"`))
		}
	}
	modules = slices.DeleteFunc(modules, func(m string) bool { return slices.Contains(modulesLeftOut, m) })
	if !slices.Contains(modules, "java.base") {
		return nil, fmt.Errorf("replay.jdk: %s has no list of its modules", filepath.Join(jdk, "release"))
	}
	return []string{"--illegal-access=deny", "--limit-modules", strings.Join(modules, ","),
		"--add-modules", "ALL-DEFAULT", "--add-reads", "com.credits.contract.executor=ALL-UNNAMED",
		"-p", jar[1], "-cp", jar[0], "-m", "com.credits.contract.executor/com.credits.ExecutorApp"}, nil
}

// startExecutor starts an executor for contract with the byte code code, clear of the protected paths.
func startExecutor(ctx context.Context, cfg config.ReplayCfg, protected Protected,
	alarm func(name string, critical bool, details string), contract [32]byte,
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
	e := &executorEngine{work: work, contract: contract, code: code, stub: &nodeStub{}, started: make(chan struct{}),
		sockets: ownSockets{port: port}, alarm: alarm, stop: make(chan struct{})}
	if err := e.start(ctx, cfg, protected, alarm, port); err != nil {
		e.Close()
		return nil, fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	return e, nil
}

func (e *executorEngine) start(ctx context.Context, cfg config.ReplayCfg, protected Protected,
	alarm func(string, bool, string), port int) error {
	// absolute: the executor starts in its working directory
	jdk, err1 := filepath.Abs(cfg.JDK)
	executorJar, err2 := filepath.Abs(cfg.ExecutorJar)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	cfg.JDK, cfg.ExecutorJar = jdk, executorJar
	jar, err := jarFiles(cfg.ExecutorJar)
	if err != nil {
		return err
	}
	rules := executorConfinement(cfg.JDK, jar, e.work, port, 0)
	// checked before anything starts; the stub's port is not known yet and is no path
	if err := protected.check(slices.Concat(rules.ReadOnly, rules.Execute, []string{e.work})); err != nil {
		return err
	}
	modules, err := moduleArgs(cfg.JDK, jar)
	if err != nil {
		return err
	}
	socket, err := thrift.NewTServerSocket("127.0.0.1:0")
	if err != nil {
		return err
	}
	if err := socket.Listen(); err != nil {
		return err
	}
	stubPort := socket.Addr().(*net.TCPAddr).Port
	e.stubPort, e.sockets.stubPort = stubPort, stubPort
	// whatever happens, an accept that waits for the pid goes on
	var once sync.Once
	ready := func() { once.Do(func() { close(e.started) }) }
	defer ready()
	e.server = thrift.NewTSimpleServer4(apiexec.NewAPIEXECProcessor(e.stub), childOnly{socket, e.started, &e.pid},
		thrift.NewTBufferedTransportFactory(8192), thrift.NewTBinaryProtocolFactoryConf(nil))
	server := e.server
	go func() { _ = server.AcceptLoop() }()

	settings := fmt.Sprintf("node.api.host=127.0.0.1\nnode.api.port=1\ncontract.executor.host=127.0.0.1\n"+
		"contract.executor.port=%d\ncontract.executor.node.api.host=127.0.0.1\ncontract.executor.node.api.port=%d\n"+
		"contract.executor.read.client.timeout=0\njdk.path=%s\n", port, stubPort, cfg.JDK)
	if err := os.WriteFile(filepath.Join(e.work, "settings.properties"), []byte(settings), 0o600); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(e.work, "executor.log"))
	if err != nil {
		return err
	}
	e.log = log
	cmd := exec.Command(filepath.Join(cfg.JDK, "bin", "java"), append([]string{"-Xmx768m",
		"-XX:MaxMetaspaceSize=256m", "-XX:MaxDirectMemorySize=64m", "-XX:-UsePerfData",
		"-XX:+DisableAttachMechanism", "-Djava.io.tmpdir=" + e.work, "-Duser.home=" + e.work}, modules...)...)
	cmd.Dir = e.work
	cmd.Env = []string{"LANG=C.UTF-8", "HOME=" + e.work, "TMPDIR=" + e.work}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	rules.ConnectPorts, rules.Optional = []uint16{uint16(stubPort)}, cfg.AllowUnconfined
	done, abi, err := startConfined(cmd, rules)
	if err != nil {
		return err
	}
	switch {
	case abi < 1:
		alarm(AlarmUnconfined, false, "the kernel has no Landlock: the relayer's files can be read and "+
			"destroyed by the replay executor, and its network is open")
	case abi < minimumABI:
		alarm(AlarmUnconfined, false, fmt.Sprintf("Landlock ABI %d is older than %d (Linux 6.7): files of the "+
			"relayer's user can be destroyed by the replay executor, and its network is open", abi, minimumABI))
	}
	e.cmd, e.done = cmd, done
	e.pid = cmd.Process.Pid
	ready()
	// a replay that is given up does not wait for an answer the executor still owes
	process := cmd.Process
	e.unwatch = context.AfterFunc(ctx, func() { _ = process.Kill() })
	for resource, limit := range map[int]uint64{unix.RLIMIT_CORE: 0, unix.RLIMIT_FSIZE: 256 << 20,
		unix.RLIMIT_NOFILE: 1024, unix.RLIMIT_CPU: cpuSeconds} {
		if err := unix.Prlimit(cmd.Process.Pid, resource, &unix.Rlimit{Cur: limit, Max: limit}, nil); err != nil {
			return fmt.Errorf("limit: %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for {
		// first who listens, then the connection that is kept, then who is at its other end
		err := ownsListener(cmd.Process.Pid, port)
		if err == nil {
			if err := e.connect(ctx, port); err != nil {
				return err
			}
			if err := e.inspect(); err != nil {
				e.raise()
				return err
			}
			e.watching.Add(1)
			go e.watch(listenerEvery)
			return nil
		}
		if !errors.Is(err, errNoListener) {
			return err
		}
		select {
		case <-done:
			return fmt.Errorf("it exited: %s", logTail(log))
		case <-ctx.Done():
			return fmt.Errorf("it did not listen: %w: %s", ctx.Err(), logTail(log))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// maxExecutorMessage bounds one answer of the executor, which runs foreign byte code: the library's default is
// 100 MB. An answer carries a contract's state, its variables and the call's result; the largest state a bridge
// contract can reach is 600,000 B (spec 7.9, Registry), so 16 MiB leaves more than twenty times that.
const maxExecutorMessage = 16 << 20

// connect opens the one connection the replay uses and proves that the executor holds its other end. It is never
// opened again.
func (e *executorEngine) connect(ctx context.Context, port int) error {
	conn, err := dialExecutor(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	conf := &thrift.TConfiguration{SocketTimeout: rpcTimeout, MaxMessageSize: maxExecutorMessage}
	e.trans = thrift.NewTBufferedTransport(thrift.NewTSocketFromConnConf(conn, conf), 8192)
	client := executor.NewContractExecutorClient(thrift.NewTStandardClient(
		thrift.NewTBinaryProtocolConf(e.trans, conf), thrift.NewTBinaryProtocolConf(e.trans, conf)))
	// an answer first: a connection has a socket on the other side only once it is accepted
	if _, err := client.GetExecutorBuildVersion(ctx, executorVersion); err != nil {
		return fmt.Errorf("its connection: %w", err)
	}
	local, err1 := netip.ParseAddrPort(conn.LocalAddr().String())
	remote, err2 := netip.ParseAddrPort(conn.RemoteAddr().String())
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if err := ownsSocket(e.pid, unmap(remote), unmap(local)); err != nil {
		return fmt.Errorf("its connection: %w", err)
	}
	e.client, e.sockets.kept = client, unmap(local)
	return nil
}

// logTail is the end of the executor's log, read from the file the relayer opened: the path lies in a directory
// the executor writes, so it is not opened again.
func logTail(log *os.File) string {
	info, err := log.Stat()
	if err != nil {
		return err.Error()
	}
	data := make([]byte, min(info.Size(), 1000))
	if _, err := log.ReadAt(data, info.Size()-int64(len(data))); err != nil {
		return err.Error()
	}
	return string(data)
}

// listenerEvery is how often the executor's sockets are looked at while it runs; a test changes it.
var listenerEvery = 3 * time.Second

// inspect checks the executor's TCP sockets (ownSockets). One that holds another, or has given up its listener,
// is killed for good.
func (e *executorEngine) inspect() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.violated != nil {
		return e.violated
	}
	err := e.sockets.check(e.pid)
	if err == nil {
		return nil
	}
	// a process that ends loses its sockets: that is no violation, but nothing of it is accepted either
	select {
	case <-e.done:
		if e.cmd == nil { // closed
			return errors.New("it has exited")
		}
		return fmt.Errorf("it has exited (%v): %s", e.cmd.ProcessState, logTail(e.log))
	case <-time.After(500 * time.Millisecond):
	}
	e.violated = fmt.Errorf("its sockets: %w", err)
	_ = e.cmd.Process.Kill()
	return e.violated
}

// raise raises the alarm of a violation once. It is called by the goroutine that uses the engine only: the
// watch records, and the next call, Check or Close reports.
func (e *executorEngine) raise() {
	e.mu.Lock()
	violated, raised := e.violated, e.raised
	e.raised = violated != nil
	e.mu.Unlock()
	if violated != nil && !raised {
		e.alarm(AlarmExecutorListener, true, "the replay executor was killed and its results dropped: "+
			violated.Error())
	}
}

// Check is to be called before anything the executor answered is accepted.
func (e *executorEngine) Check() error {
	err := e.inspect()
	e.raise()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	return nil
}

func (e *executorEngine) watch(every time.Duration) {
	defer e.watching.Done()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-e.done:
			return
		case <-tick.C:
			if e.inspect() != nil {
				return
			}
		}
	}
}

// Close kills the executor's process group and removes its working directory.
func (e *executorEngine) Close() {
	if e.stop != nil {
		close(e.stop)
		e.watching.Wait()
		e.stop = nil
		e.raise()
	}
	if e.unwatch != nil {
		e.unwatch()
	}
	if e.trans != nil {
		_ = e.trans.Close()
	}
	if e.cmd != nil {
		_ = syscall.Kill(-e.cmd.Process.Pid, syscall.SIGKILL)
		<-e.done
		e.cmd = nil // once reaped, its process id is free for another
	}
	if e.log != nil {
		_ = e.log.Close()
	}
	if e.server != nil {
		_ = e.server.Stop()
		e.server = nil
	}
	_ = os.RemoveAll(e.work)
}

// accessID is a new access id that nobody outside can guess.
func accessID() (int64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return int64(binary.BigEndian.Uint64(b[:])>>2) + 1, nil
}

// run gives fn an access id, with the block time ms of a call (none for a getter), and reports what the
// executor asked under it that a replay cannot answer.
func (e *executorEngine) run(ms *int64, fn func(general.AccessID) error) error {
	id, err := accessID()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExecutor, err)
	}
	e.stub.mu.Lock()
	e.stub.current, e.stub.time, e.stub.violated = id, ms, ""
	e.stub.mu.Unlock()
	err = fn(general.AccessID(id))
	e.stub.mu.Lock()
	defer e.stub.mu.Unlock()
	e.stub.current, e.stub.time = 0, nil
	e.mu.Lock()
	violated := e.violated
	e.mu.Unlock()
	if violated != nil {
		e.raise()
		return fmt.Errorf("%w: %w", ErrExecutor, violated)
	}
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
