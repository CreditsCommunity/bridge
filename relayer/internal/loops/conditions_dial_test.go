// The full-node check dials an address an applicant chose: only the public internet, and not this machine.
package loops_test

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// apiRegistry gives the records other node APIs.
type apiRegistry struct {
	contracts.Registry
	apis map[uint64]string
}

func (r apiRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	out, err := r.Registry.Relayers(ctx)
	for i := range out {
		if a, ok := r.apis[out[i].ID]; ok {
			out[i].NodeAPI = a
		}
	}
	return out, err
}

// listen accepts and counts on addr; "" when this machine cannot.
func listen(t *testing.T, addr string, count *atomic.Int32) string {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return ""
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			c.Close()
		}
	}()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// localTargets are node APIs that lead to this machine or a private network, all with a listener where one can be.
func localTargets(t *testing.T, count *atomic.Int32) []string {
	t.Helper()
	four, six := listen(t, "127.0.0.1:0", count), listen(t, "[::1]:0", count)
	targets := []string{"127.0.0.1:" + four, "[::ffff:127.0.0.1]:" + four, "localhost:" + four, "10.255.255.1:9090"}
	if six != "" {
		targets = append(targets, "[::1]:"+six)
	}
	// an address of this machine that is not loopback
	all := listen(t, "0.0.0.0:0", count)
	addrs, err := net.InterfaceAddrs()
	must(t, err)
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return append(targets, net.JoinHostPort(n.IP.String(), all))
		}
	}
	return targets
}

// dialCase is relayer 0 over a cluster whose other records name the targets; its reading of conditions gives the F of
// each target and of the last, good record.
func dialCase(t *testing.T, targets []string, set func(e *env, good string)) (f []byte, good byte) {
	t.Helper()
	c := attestCluster(t, len(targets)+2)
	c.healthy()
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	e.L.DialRemote = nil // healthy set it
	apis := map[uint64]string{}
	for i, a := range targets {
		apis[c.W.Identities[i+1].RelayerID] = a
	}
	last := c.W.Identities[len(targets)+1].RelayerID
	apis[last] = "good.example:9090"
	e.L.Ten.Registry = apiRegistry{e.L.Ten.Registry, apis}
	set(e, apis[last])
	e.conditions(t)
	_, payloads := c.attestCalls(t, 0, "conditions")
	if len(payloads) != 1 {
		t.Fatal(payloads)
	}
	got := entries(t, payloads[0])
	for i := range targets {
		f = append(f, got[strconv.FormatUint(c.W.Identities[i+1].RelayerID, 10)][2])
	}
	return f, got[strconv.FormatUint(last, 10)][2]
}

func TestFullNodeCheckNeverDialsLocalOrPrivate(t *testing.T) {
	var accepted atomic.Int32
	targets := localTargets(t, &accepted)
	f, good := dialCase(t, targets, func(e *env, good string) {
		w := e.W
		restricted := *e.L // the default dialer of this relayer
		restricted.DialRemote = nil
		e.L.DialRemote = func(addr string) credits.Chain {
			if addr == good {
				return w.Chain()
			}
			return restricted.DialCandidate(addr)
		}
	})
	time.Sleep(100 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("%d connections arrived", n)
	}
	if string(f) != strings.Repeat("u", len(targets)) || good != '1' {
		t.Fatalf("F %q of %q, the good one %q", f, targets, good)
	}
}

// With the hook unset the restriction applies.
func TestFullNodeCheckDefaultDialerIsRestricted(t *testing.T) {
	var accepted atomic.Int32
	targets := localTargets(t, &accepted)
	f, good := dialCase(t, targets, func(*env, string) {})
	time.Sleep(100 * time.Millisecond)
	if n := accepted.Load(); n != 0 || string(f) != strings.Repeat("u", len(targets)) || good != 'u' {
		t.Fatalf("%d connections, F %q, the unresolvable one %q", n, f, good)
	}
}

// allow_http_peers, the opt-out of tests and private networks, opens them.
func TestFullNodeCheckPrivateNetworkOptOut(t *testing.T) {
	var accepted atomic.Int32
	port := listen(t, "127.0.0.1:0", &accepted)
	dialCase(t, []string{"127.0.0.1:" + port}, func(e *env, _ string) { e.L.Cfg.Relayer.AllowHTTPPeers = true })
	time.Sleep(100 * time.Millisecond)
	if accepted.Load() == 0 {
		t.Fatal("no connection")
	}
}
