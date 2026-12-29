package sim

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The wallet table of Bonds (spec 9.11, contracts/credits/src/bonds, evictable, statusFloor, free).

func testNode(i int) [32]byte { return [32]byte{0: 0xaa, 30: byte(i >> 8), 31: byte(i)} }

// fullBonds is Bonds with maxWallets rows, row i made by row(i).
func fullBonds(row func(i int) walletRec) (*bondsModel, *callCtx) {
	m := newBonds()
	for i := range maxWallets {
		r := row(i)
		m.wallets[testNode(i)] = &r
	}
	w := NewWorld(Options{Relayers: 3, Founders: 3})
	return m, &callCtx{w: w, now: w.NowMs()}
}

func statusFact(t *testing.T, seq uint64, node [32]byte) cert.Fact {
	t.Helper()
	f, err := cert.NewRelayerStatus(statusValues(seq, 1, node, contracts.RelayerApplied, [32]byte{1}, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func refused(fn func()) (word string) {
	defer func() {
		if r := recover(); r != nil {
			word = r.(revert).reason
		}
	}()
	fn()
	return ""
}

func TestFullWalletTableEvictsTheLowestStatusOnlyRow(t *testing.T) {
	// row 0 has the lowest seq but holds a nonce floor, row 1 is slashed, row 2 had a life: none is given up
	m, c := fullBonds(func(i int) walletRec {
		r := walletRec{statusSeq: uint64(1000 + i)}
		switch i {
		case 0:
			r.nextNonce = 1
		case 1:
			r.slashed = true
		case 2:
			r.lives = 1
		}
		return r
	})
	fresh := testNode(5000)
	if got := m.status(c, statusFact(t, 1100, fresh)); got != "applied" {
		t.Fatal(got)
	}
	if m.wallets[testNode(3)] != nil || len(m.wallets) != maxWallets || m.statusFloor != 1003 {
		t.Fatalf("row 3 kept or floor %d, %d rows", m.statusFloor, len(m.wallets))
	}
	// the evicted wallet answers the floor, and its last status is not `applied` any more
	gone := testNode(3)
	if m.statusSeq(gone) != 1003 {
		t.Fatal(m.statusSeq(gone))
	}
	if got := m.certDone(c, cert.RelayerStatus, b58(gone)+":1003"); got == "applied" {
		t.Fatal(got)
	}
	// a status at or below the floor of a wallet with no row is counted, not applied, and makes no row
	late := testNode(5001)
	if got := m.status(c, statusFact(t, 1002, late)); got != "received" || m.wallets[late] != nil {
		t.Fatal(got)
	}
	// a row made by a nonce starts at the floor
	m.seen(testNode(5002), 0)
	if r := m.wallets[testNode(5002)]; r == nil || r.statusSeq != 1004 || m.statusFloor != 1004 {
		t.Fatalf("%+v floor %d", r, m.statusFloor)
	}
}

func TestFullWalletTableWithNoStatusOnlyRowIsLimit(t *testing.T) {
	m, c := fullBonds(func(i int) walletRec { return walletRec{statusSeq: uint64(i), lives: 1} })
	if got := refused(func() { m.status(c, statusFact(t, 3000, testNode(5000))) }); !strings.HasPrefix(got, "limit:") {
		t.Fatalf("refused %q", got)
	}
}

func TestDroppedInertBondLeavesAnEvictableRow(t *testing.T) {
	for _, x := range []struct {
		seq, floor uint64
		row        bool
	}{{seq: 0, floor: 0}, {seq: 7, floor: 7}, {seq: 8, floor: 7, row: true}} {
		m := newBonds()
		node := testNode(1)
		m.statusFloor = x.floor
		m.wallets[node] = &walletRec{statusSeq: x.seq, nextNonce: 4, lives: 2}
		b := &bond{node: node, life: 1, slashID: -1}
		m.bonds[node] = b
		m.drop(b)
		r := m.wallets[node]
		if (r != nil) != x.row {
			t.Fatalf("%+v: row %+v", x, r)
		}
		if r != nil && (r.nextNonce != 0 || r.lives != 0 || r.statusSeq != x.seq) {
			t.Fatalf("%+v: %+v", x, r)
		}
	}
}
