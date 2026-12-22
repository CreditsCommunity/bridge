package archive

// The executor client and its confinement, with a stand-in for the jar: the test binary itself, started by a
// "java" script the way java is, serving the executor's Thrift service.

import (
	"archive/zip"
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
	"time"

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
	script := "#!/bin/sh\nfor jar; do :; done\nexec \"$jar\" -test.run=TestStandInProcess -- stand-in\n"
	must(t, os.WriteFile(filepath.Join(jdk, "bin", "java"), []byte(script), 0o700))
	return config.ReplayCfg{JDK: jdk, ExecutorJar: self}
}

func landlockABI(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("/sys/kernel/security/lsm")
	if err == nil && !strings.Contains(string(data), "landlock") {
		t.Skip("the kernel has no Landlock")
	}
}

func TestExecutorEngine(t *testing.T) {
	landlockABI(t)
	t.Setenv("RELAYER_SECRET", "not-for-the-executor")
	ctx := context.Background()
	code := []*general.ByteCodeObject{{Name: "Outer", ByteCode: []byte{1}}}
	e, err := startExecutor(ctx, standInCfg(t), [32]byte{7}, code)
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
	if e, err := startExecutor(context.Background(), cfg, [32]byte{7}, nil); !errors.Is(err, ErrExecutor) {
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

func TestConfinedProcess(t *testing.T) {
	landlockABI(t)
	secret := filepath.Join(t.TempDir(), "key")
	must(t, os.WriteFile(secret, []byte("secret"), 0o600))
	work := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port

	run := func(script string) string {
		t.Helper()
		out, err := os.Create(filepath.Join(t.TempDir(), "out"))
		must(t, err)
		defer out.Close()
		cmd := exec.Command("/bin/bash", "-c", script)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = work, []string{}, out, out
		done, err := startConfined(cmd, confinement{readOnly: []string{"/usr", "/bin", "/lib", "/lib64"},
			readWrite: []string{work, "/dev/null"}})
		must(t, err)
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("still running")
		}
		data, err := os.ReadFile(out.Name())
		must(t, err)
		return string(data)
	}
	if got := run("cat " + secret + " && echo READ"); strings.Contains(got, "secret") || strings.Contains(got, "READ") {
		t.Errorf("a file outside was read: %s", got)
	}
	if got := run("echo x > " + filepath.Dir(secret) + "/new && echo WROTE"); strings.Contains(got, "WROTE") {
		t.Errorf("a file outside was written: %s", got)
	}
	if got := run("echo x > f && cat f"); strings.TrimSpace(got) != "x" {
		t.Errorf("the working directory: %s", got)
	}
	// TCP ports are confined from Linux 6.7
	if abiHasNet(t) {
		connect := fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d && echo CONNECTED", port)
		if got := run(connect); strings.Contains(got, "CONNECTED") {
			t.Errorf("connected to a port that is not allowed: %s", got)
		}
	}
	// the confinement is that of the child only
	if _, err := os.ReadFile(secret); err != nil {
		t.Errorf("the relayer itself is confined: %v", err)
	}
}

func abiHasNet(t *testing.T) bool {
	t.Helper()
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	must(t, err)
	var major, minor int
	_, err = fmt.Sscanf(string(data), "%d.%d", &major, &minor)
	must(t, err)
	return major > 6 || major == 6 && minor >= 7
}

// The community jar's manifest names its libraries beside it (Class-Path: sc-api-support.jar logback.xml):
// those are readable, and nothing else of that directory.
func TestExecutorMayReadTheClassPathOfItsJarOnly(t *testing.T) {
	landlockABI(t)
	dir := t.TempDir()
	jar := filepath.Join(dir, "contract-executor.jar")
	f, err := os.Create(jar)
	must(t, err)
	z := zip.NewWriter(f)
	m, err := z.Create("META-INF/MANIFEST.MF")
	must(t, err)
	// a manifest line is folded at 72 bytes; an entry may not lead out of the directory
	_, err = m.Write([]byte("Manifest-Version: 1.0\r\nMain-Class: x\r\nClass-Path: sc-api-su\r\n pport.jar logback.xml ../outside\r\n  absent.jar\r\n\r\n"))
	must(t, err)
	must(t, z.Close())
	must(t, f.Close())
	outside := filepath.Join(filepath.Dir(dir), "outside")
	must(t, os.WriteFile(outside, []byte("no"), 0o600))
	defer os.Remove(outside)
	for _, name := range []string{"sc-api-support.jar", "logback.xml", "NodePrivate.txt"} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte("content of "+name), 0o600))
	}
	work := t.TempDir()
	out, err := os.Create(filepath.Join(work, "out"))
	must(t, err)
	defer out.Close()
	cmd := exec.Command("/bin/bash", "-c", "cd "+dir+"; for f in contract-executor.jar sc-api-support.jar logback.xml "+
		"NodePrivate.txt ../outside; do head -c 1 $f >/dev/null 2>&1 && echo $f; done")
	cmd.Dir, cmd.Env, cmd.Stdout = work, []string{}, out
	done, err := startConfined(cmd, executorConfinement(config.ReplayCfg{JDK: t.TempDir(), ExecutorJar: jar}, work, 1, 2))
	must(t, err)
	<-done
	got, err := os.ReadFile(out.Name())
	must(t, err)
	if want := "contract-executor.jar\nsc-api-support.jar\nlogback.xml\n"; string(got) != want {
		t.Errorf("readable: %q, want %q", got, want)
	}
}
