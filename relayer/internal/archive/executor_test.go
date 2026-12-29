package archive

// The executor client and its confinement, with a stand-in for the jar: the test binary itself, started by a
// "java" script the way java is, serving the executor's Thrift service.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive/gen/apiexec"
	"github.com/CreditsCommunity/bridge/relayer/internal/archive/gen/executor"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

type standIn struct {
	executor.ContractExecutor // unused methods panic
	node                      *apiexec.APIEXECClient
}

func (s *standIn) GetExecutorBuildVersion(context.Context, int16) (*executor.ExecutorBuildVersionResult_, error) {
	return &executor.ExecutorBuildVersionResult_{Status: &general.APIResponse{}}, nil
}

// ExecuteByteCode appends to the state the method and the block time the node gives; "balance" asks the node
// for a balance, "env" answers the environment.
func (s *standIn) ExecuteByteCode(ctx context.Context, id general.AccessID, _ general.Address,
	c *executor.SmartContractBinary, methods []*executor.MethodHeader, _ int64, _ int16) (*executor.ExecuteByteCodeResult_, error) {
	date, err := s.node.GetDateTime(ctx, id)
	if err != nil {
		return nil, err
	}
	name := "deploy"
	if len(methods) > 0 {
		name = methods[0].MethodName
	}
	status := &general.APIResponse{}
	switch name {
	case "listen": // one more listener, without bind
		listenUnbound()
	case "churn": // threads that come and go, as a JVM's do
		churnThreads()
	case "hide": // the same, in the descriptor table of one thread only
		listenInOneThread()
	case "seed": // asked under the call's own access id
		if _, err := s.node.GetSeed(ctx, id); err != nil {
			return nil, err
		}
	case "stray": // under one that was never given
		if _, err := s.node.GetSeed(ctx, id+1); err != nil {
			return nil, err
		}
	case "balance":
		if _, err := s.node.WalletBalanceGet(ctx, c.ContractAddress); err != nil {
			return nil, err
		}
	case "fail":
		status = &general.APIResponse{Code: 1, Message: "java.lang.IllegalStateException: no\n at x"}
	}
	state := append(c.Object.Instance, []byte(fmt.Sprintf("%s@%d;", name, date.Timestamp))...)
	return &executor.ExecuteByteCodeResult_{Status: &general.APIResponse{}, Results: []*executor.SetterMethodResult_{{
		Status: status, RetVal: credits.VString(""), ContractsState: map[string][]byte{string(c.ContractAddress): state}}}}, nil
}

func (s *standIn) ExecuteByteCodeMultiple(ctx context.Context, id general.AccessID, _ general.Address,
	c *executor.SmartContractBinary, method string, _ [][]*general.Variant, _ int64, _ int16) (*executor.ExecuteByteCodeMultipleResult_, error) {
	date, err := s.node.GetDateTime(ctx, id)
	if err != nil {
		return nil, err
	}
	answer := string(c.Object.Instance) + method + ":" + strconv.Itoa(int(date.Status.Code))
	if method == "args" {
		answer = strings.Join(standInArgs, " ")
	}
	if method == "env" {
		answer = strings.Join(os.Environ(), " ")
	}
	return &executor.ExecuteByteCodeMultipleResult_{Status: &general.APIResponse{},
		Results: []*executor.GetterMethodResult_{{Status: &general.APIResponse{}, RetVal: credits.VString(answer)}}}, nil
}

func TestStandInProcess(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "stand-in" {
		t.Skip("only as the executor of TestExecutorEngine")
	}
	settings := map[string]string{}
	data, err := os.ReadFile("settings.properties")
	must(t, err)
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			settings[k] = v
		}
	}
	conf := &thrift.TConfiguration{}
	trans := thrift.NewTBufferedTransport(thrift.NewTSocketConf(
		net.JoinHostPort("127.0.0.1", settings["contract.executor.node.api.port"]), conf), 8192)
	must(t, trans.Open())
	node := apiexec.NewAPIEXECClient(thrift.NewTStandardClient(thrift.NewTBinaryProtocolConf(trans, conf),
		thrift.NewTBinaryProtocolConf(trans, conf)))
	socket, err := thrift.NewTServerSocket(net.JoinHostPort(settings["contract.executor.host"],
		settings["contract.executor.port"]))
	must(t, err)
	if _, err := os.Stat(filepath.Join(filepath.Dir(standInArgs[0]), "listen-at-start")); err == nil {
		listenUnbound()
	}
	server := thrift.NewTSimpleServer4(executor.NewContractExecutorProcessor(&standIn{node: node}), socket,
		thrift.NewTBufferedTransportFactory(8192), thrift.NewTBinaryProtocolFactoryConf(nil))
	must(t, server.Serve())
}

// standInCfg is a ReplayCfg whose "java" starts the test binary as the executor.
func standInCfg(t *testing.T) config.ReplayCfg {
	t.Helper()
	jdk := t.TempDir()
	must(t, os.Mkdir(filepath.Join(jdk, "bin"), 0o700))
	self, err := os.Executable()
	must(t, err)
	bin, err := os.ReadFile(self)
	must(t, err)
	// "java" is the test binary, which plays the executor (TestMain)
	must(t, os.WriteFile(filepath.Join(jdk, "bin", "java"), bin, 0o700))
	must(t, os.WriteFile(filepath.Join(jdk, "release"), []byte("MODULES=\"java.base java.sql jdk.unsupported\"\n"), 0o600))
	// the "jar" lies with the two others the release ships
	dir := t.TempDir()
	jar := filepath.Join(dir, "contract-executor.jar")
	for _, name := range []string{"contract-executor.jar", "contract-executor-core.jar", "sc-api-support.jar"} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("library"), 0o600))
	}
	return config.ReplayCfg{JDK: jdk, ExecutorJar: jar}
}

// relayerFiles is the configuration of a relayer whose paths the executor's grants must stay clear of.
func relayerFiles(t *testing.T) config.Config {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"keys", "db", "public", "control"} {
		must(t, os.Mkdir(filepath.Join(root, d), 0o700))
	}
	var c config.Config
	c.Keys.Dir = filepath.Join(root, "keys")
	c.Store.Path = filepath.Join(root, "db", "store.db")
	c.Publish.Dir = filepath.Join(root, "public")
	c.Control.Socket = filepath.Join(root, "control", "ctl.sock")
	return c
}

func protected(t *testing.T) Protected { return ProtectedPaths(relayerFiles(t)) }

func start(t *testing.T, cfg config.ReplayCfg, p Protected) (engine, error) {
	t.Helper()
	return startExecutor(context.Background(), cfg, p, func(string, bool, string) {}, [32]byte{7},
		[]*general.ByteCodeObject{{Name: "Outer", ByteCode: []byte{1}}})
}

func landlockABI(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("/sys/kernel/security/lsm")
	if err == nil && !strings.Contains(string(data), "landlock") || landlockVersion() < 4 {
		t.Skip("the kernel has no Landlock ABI 4 (Linux 6.7)")
	}
}

func TestExecutorEngine(t *testing.T) {
	landlockABI(t)
	t.Setenv("RELAYER_SECRET", "not-for-the-executor")
	ctx := context.Background()
	cfg := standInCfg(t)
	e, err := start(t, cfg, protected(t))
	must(t, err)
	eng := e.(*executorEngine)
	defer e.Close()

	out, err := e.Deploy(ctx, [32]byte{1}, 10)
	must(t, err)
	if !out.OK || string(out.State) != "deploy@10;" {
		t.Fatalf("deploy: %+v", out)
	}
	out, err = e.Call(ctx, [32]byte{2}, out.State, "burn", nil, 20)
	must(t, err)
	if !out.OK || string(out.State) != "deploy@10;burn@20;" {
		t.Fatalf("call: %s", out.State)
	}
	failed, err := e.Call(ctx, [32]byte{2}, out.State, "fail", nil, 30)
	must(t, err)
	if failed.OK || failed.Err != "java.lang.IllegalStateException: no" {
		t.Errorf("failed call: %+v", failed)
	}
	// a getter has no block time
	v, err := e.Get(ctx, out.State, "g")
	must(t, err)
	if *v.VString != "deploy@10;burn@20;g:1" {
		t.Errorf("getter: %s", *v.VString)
	}
	env, err := e.Get(ctx, out.State, "env")
	must(t, err)
	if strings.Contains(*env.VString, "not-for-the-executor") || strings.Contains(*env.VString, "PATH=") {
		t.Errorf("environment: %s", *env.VString)
	}
	// the module form, without jdk.unsupported
	args, err := e.Get(ctx, out.State, "args")
	must(t, err)
	dir, err := filepath.EvalSymlinks(filepath.Dir(cfg.ExecutorJar))
	must(t, err)
	want := "--illegal-access=deny --limit-modules java.base,java.sql --add-modules ALL-DEFAULT " +
		"--add-reads com.credits.contract.executor=ALL-UNNAMED -p " + filepath.Join(dir, "contract-executor-core.jar") +
		" -cp " + filepath.Join(dir, "contract-executor.jar") + " -m com.credits.contract.executor/com.credits.ExecutorApp"
	if !strings.HasSuffix(*args.VString, want) {
		t.Errorf("arguments: %s, want ... %s", *args.VString, want)
	}
	if _, err := e.Call(ctx, [32]byte{2}, out.State, "balance", nil, 40); !errors.Is(err, ErrExecutor) {
		t.Errorf("a balance asked: %v", err)
	}

	pid := eng.cmd.Process.Pid
	if group, err := syscall.Getpgid(pid); err != nil || group != pid {
		t.Errorf("process group %d of %d (%v)", group, pid, err)
	}
	e.Close()
	if eng.cmd != nil {
		t.Error("closing again would signal a process id that may be another's by then")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the process is still there: %v", err)
	}
	if _, err := os.Stat(eng.work); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the working directory is still there: %v", err)
	}
}

func TestExecutorRefusesAPortInUse(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	cfg := standInCfg(t)
	cfg.Port = l.Addr().(*net.TCPAddr).Port
	if e, err := start(t, cfg, protected(t)); !errors.Is(err, ErrExecutor) {
		if e != nil {
			e.Close()
		}
		t.Fatalf("got %v", err)
	}
}

func TestOwnsListenerRefusesAnotherProcessAndOtherAddresses(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if err := ownsListener(os.Getpid(), port); err != nil {
		t.Errorf("own loopback listener: %v", err)
	}
	other := exec.Command("sleep", "30")
	must(t, other.Start())
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if ownsListener(other.Process.Pid, port) == nil {
		t.Error("another process's listener accepted")
	}
	all, err := net.Listen("tcp", ":0")
	must(t, err)
	defer all.Close()
	if ownsListener(os.Getpid(), all.Addr().(*net.TCPAddr).Port) == nil {
		t.Error("a listener on every address accepted")
	}
}
