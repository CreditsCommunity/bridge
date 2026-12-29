package harness

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The public API of run.sh's nodes: n1 on 9090, n_i on 9100+i.
func TestNetworkNodeAPIs(t *testing.T) {
	want := []string{"127.0.0.1:9090", "127.0.0.1:9102", "127.0.0.1:9103", "127.0.0.1:9104", "127.0.0.1:9105"}
	if got := networkAPIs(5); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// Seven relayers on five nodes: the sixth is on n1 again. Off the network every relayer is on the one node.
func TestNodeAPIOfARelayer(t *testing.T) {
	e := &Env{Credits: &Credits{Addr: "127.0.0.1:1"}}
	if got := e.nodeAPI(6); got != "127.0.0.1:1" {
		t.Fatal(got)
	}
	e.net = &network{apis: networkAPIs(5)}
	for i, want := range map[int]string{0: "127.0.0.1:9090", 4: "127.0.0.1:9105", 5: "127.0.0.1:9090", 6: "127.0.0.1:9102"} {
		if got := e.nodeAPI(i); got != want {
			t.Fatal(i, got)
		}
	}
}

// An applicant attests every other one's four conditions and leaves its own unknown.
func TestBootEntries(t *testing.T) {
	list := []contracts.Relayer{{ID: 2, NodeWallet: [32]byte{2}}, {ID: 1, NodeWallet: [32]byte{1}}}
	got := bootEntries(list, [32]byte{1})
	want := []cert.BootEntry{{RelayerID: 2, D: cert.True, T: cert.True, F: cert.True, B: cert.True}, {RelayerID: 1}}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

// Real nodes have no clock of ours to move.
func TestNetworkTimeDoesNotJump(t *testing.T) {
	e := &Env{net: &network{}}
	if err := e.Jump(context.Background(), time.Hour); err == nil {
		t.Fatal("a jump on real nodes")
	}
}

// Money is only ever sent on a chain that starts from block 0.
func TestOnlyATestChain(t *testing.T) {
	for head, ok := range map[int64]bool{-1: false, 0: true, 4_000: true, 5_000_000: true, 5_000_001: false, 190_000_000: false} {
		if err := testChain(head); (err == nil) != ok {
			t.Fatal(head, err)
		}
	}
}

// Scenarios ask only relayers that run: one stopped on purpose, or one that died, has no socket to answer at.
func TestRunningRelayers(t *testing.T) {
	proc := func() *Proc {
		p, err := start("", nil, filepath.Join(t.TempDir(), "p.log"), "", "sleep", "30")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Kill)
		return p
	}
	dead := proc()
	dead.Kill()
	e := &Env{Relayers: []*Proc{nil, proc(), dead, proc()}}
	if got := e.RunningRelayers(); !slices.Equal(got, []int{1, 3}) {
		t.Fatal(got)
	}
}
