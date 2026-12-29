package archive

// The node's own executor runs third-party code on the same host, and that code reaches the loopback: both ends
// of the replay executor's connections are proven to be the child's.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/thrift/lib/go/thrift"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive/gen/apiexec"
)

func TestOwnsTheServerEndOfAConnection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	must(t, err)
	defer c.Close()
	s, err := l.Accept()
	must(t, err)
	defer s.Close()
	server, client := netip.MustParseAddrPort(l.Addr().String()), netip.MustParseAddrPort(c.LocalAddr().String())
	must(t, ownsSocket(os.Getpid(), server, client))
	other := exec.Command("sleep", "30")
	must(t, other.Start())
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if ownsSocket(other.Process.Pid, server, client) == nil {
		t.Error("a connection that ends in another process accepted")
	}
	if ownsSocket(os.Getpid(), server, netip.AddrPortFrom(client.Addr(), client.Port()+1)) == nil {
		t.Error("another connection accepted")
	}
}

// A child of the child counts as the child.
func TestOwnsTheSocketOfADescendant(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	// the shell is the parent of the process that connects
	cmd := exec.Command("/bin/bash", "-c", "bash -c 'exec 3<>/dev/tcp/127.0.0.1/"+strconv.Itoa(port)+"; sleep 5'; true")
	must(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	s, err := l.Accept()
	must(t, err)
	defer s.Close()
	peer := netip.MustParseAddrPort(s.RemoteAddr().String())
	must(t, ownsSocket(cmd.Process.Pid, peer, netip.MustParseAddrPort(l.Addr().String())))
}

// The listener is the child's, the connection that is kept ends in someone else.
func TestExecutorRefusesAConnectionThatEndsElsewhere(t *testing.T) {
	landlockABI(t)
	real := dialExecutor
	defer func() { dialExecutor = real }()
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer proxy.Close()
	target := make(chan string, 1)
	go func() {
		in, err := proxy.Accept()
		if err != nil {
			return
		}
		defer in.Close()
		out, err := net.Dial("tcp", <-target)
		if err != nil {
			return
		}
		defer out.Close()
		go func() { _, _ = io.Copy(out, in) }()
		_, _ = io.Copy(in, out)
	}()
	dialExecutor = func(addr string) (net.Conn, error) {
		select {
		case target <- addr:
		default:
		}
		return real(proxy.Addr().String())
	}
	e, err := start(t, standInCfg(t), protected(t))
	if err == nil {
		e.Close()
		t.Fatal("started")
	}
	if !errors.Is(err, ErrExecutor) || !strings.Contains(err.Error(), "connection") {
		t.Fatal(err)
	}
}

// Another process of the host connects to the stub while a replay runs: it gets nothing and changes nothing.
func TestStubDropsAStranger(t *testing.T) {
	landlockABI(t)
	ctx := context.Background()
	e, err := start(t, standInCfg(t), protected(t))
	must(t, err)
	defer e.Close()
	out, err := e.Deploy(ctx, [32]byte{1}, 10)
	must(t, err)

	conf := &thrift.TConfiguration{SocketTimeout: 5 * time.Second}
	trans := thrift.NewTBufferedTransport(thrift.NewTSocketConf(
		net.JoinHostPort("127.0.0.1", strconv.Itoa(e.(*executorEngine).stubPort)), conf), 8192)
	must(t, trans.Open())
	defer trans.Close()
	node := apiexec.NewAPIEXECClient(thrift.NewTStandardClient(thrift.NewTBinaryProtocolConf(trans, conf),
		thrift.NewTBinaryProtocolConf(trans, conf)))
	if r, err := node.WalletBalanceGet(ctx, []byte{1}); err == nil {
		t.Errorf("a stranger was answered: %v", r)
	}
	if _, err := e.Call(ctx, [32]byte{2}, out.State, "burn", nil, 20); err != nil {
		t.Errorf("the replay after a stranger: %v", err)
	}
}

// What is asked under an access id that was never given does not stop the replay.
func TestStubRecordsViolationsPerAccessID(t *testing.T) {
	landlockABI(t)
	ctx := context.Background()
	e, err := start(t, standInCfg(t), protected(t))
	must(t, err)
	defer e.Close()
	out, err := e.Deploy(ctx, [32]byte{1}, 10)
	must(t, err)
	if _, err := e.Call(ctx, [32]byte{2}, out.State, "stray", nil, 20); err != nil {
		t.Errorf("an unknown access id: %v", err)
	}
	if _, err := e.Call(ctx, [32]byte{2}, out.State, "seed", nil, 30); !errors.Is(err, ErrExecutor) {
		t.Errorf("a seed asked by the call: %v", err)
	}
	// and it was that call's alone
	if _, err := e.Call(ctx, [32]byte{2}, out.State, "burn", nil, 40); err != nil {
		t.Errorf("the next call: %v", err)
	}
}
