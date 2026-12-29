package sim

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	mk "github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Parking of small balances (spec 5.5.2) in the model of Token.

type vecRow struct{ Key, Wallet, Units, Amount string }

type vecProof struct {
	Index, Units, Key, Leaf, RootBefore, RootAfter string
	Path                                           string
}

type parkingVector struct {
	Ledger, Rows    []vecRow
	AllowanceOwners []string
	Parked, Root    string
	Proofs          []vecProof
	StalePath       string
}

func b32(t *testing.T, s string) [32]byte {
	t.Helper()
	return [32]byte(hexutil.MustDecode(s))
}

func unitsOf(t *testing.T, s string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func pathOf(t *testing.T, s string) (out [][32]byte) {
	t.Helper()
	b := hexutil.MustDecode(s)
	for ; len(b) > 0; b = b[32:] {
		out = append(out, [32]byte(b[:32]))
	}
	return out
}

func rowLeaf(k [32]byte, u int64) [32]byte {
	var a [8]byte
	binary.BigEndian.PutUint64(a[:], uint64(u))
	return crypto.Keccak256Hash(k[:], a[:])
}

func supplied(t *testing.T, w *World) {
	t.Helper()
	if err := w.CheckI5(); err != nil {
		t.Fatal(err)
	}
}

func parkedInfo(t *testing.T, w *World) contracts.ParkedInfo {
	t.Helper()
	return ok[contracts.ParkedInfo](t)(w.Token(0).ParkedInfo(bctx))
}

func register(t *testing.T, w *World) {
	t.Helper()
	if err := w.Token(0).Register(bctx); err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
}

func unpark(w *World, caller, owner [32]byte, bucket uint64, index int, u int64, path [][32]byte, to *[32]byte) error {
	return w.Unpark(caller, owner, bucket, index, units.CsUSDC(u), path, to)
}

func mustRefuse(t *testing.T, w *World, err error, word string) {
	t.Helper()
	if err == nil {
		t.Fatalf("not refused, want %q", word)
	}
	if got := w.LastRefusal(); got[:min(len(got), len(word)+1)] != word+":" {
		t.Fatalf("refused with %q, want %q", got, word)
	}
}

// testvectors/parking.json: the rows, their root, the two proofs and the path that is stale after the first.
func TestParkingVector(t *testing.T) {
	raw, err := os.ReadFile("../../../testvectors/parking.json")
	if err != nil {
		t.Fatal(err)
	}
	var v parkingVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	w := NewWorld(Options{HolderCap: 500})
	tok := w.token()
	for _, r := range v.Ledger {
		u := unitsOf(t, r.Units)
		tok.balances[b32(t, r.Key)] = u
		tok.supply += u
	}
	for _, o := range v.AllowanceOwners {
		if err := w.Approve(b32(t, o), wallet(9), usdc); err != nil {
			t.Fatal(err)
		}
	}
	register(t, w)
	supplied(t, w)

	info := parkedInfo(t, w)
	if info != (contracts.ParkedInfo{Buckets: 1, Max: 8192, Parked: units.CsUSDC(unitsOf(t, v.Parked))}) {
		t.Fatalf("%+v", info)
	}
	list, found, err := w.Token(0).Parked(bctx, 0)
	if err != nil || !found || len(list.Rows) != len(v.Rows) || len(v.Rows) != 256 {
		t.Fatal(found, err, len(list.Rows))
	}
	var leaves [][32]byte
	for i, r := range v.Rows {
		k, u := b32(t, r.Key), unitsOf(t, r.Units)
		if list.Rows[i] != (contracts.ParkedRow{Wallet: k, Amount: units.CsUSDC(u)}) {
			t.Fatal(i, list.Rows[i])
		}
		if got := ok[units.CsUSDC](t)(w.Token(0).BalanceOf(bctx, k)); got != 0 {
			t.Fatal("parked, still in the ledger", i, got)
		}
		leaves = append(leaves, rowLeaf(k, u))
	}
	if list.Root != b32(t, v.Root) || mk.Root(leaves) != list.Root {
		t.Fatal("root", hexWord(list.Root))
	}
	if len(tok.balances) != len(v.Ledger)-256 {
		t.Fatal("rows left", len(tok.balances))
	}

	for i, p := range v.Proofs {
		index, k := int(unitsOf(t, p.Index)), b32(t, p.Key)
		path, u := pathOf(t, p.Path), unitsOf(t, p.Units)
		if rowLeaf(k, u) != b32(t, p.Leaf) || !mk.Verify(b32(t, p.Leaf), uint64(index), path, b32(t, p.RootBefore)) {
			t.Fatal(i, "leaf or proof")
		}
		if i == 0 && hexutil.Encode(flat32(mk.Path(leaves, index))) != p.Path {
			t.Fatal("path")
		}
		if i == 1 {
			mustRefuse(t, w, unpark(w, k, k, 0, index, u, pathOf(t, v.StalePath), nil), "proof")
		}
		before := parkedInfo(t, w).Parked
		if err := unpark(w, k, k, 0, index, u, path, nil); err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		supplied(t, w)
		list, _, err := w.Token(0).Parked(bctx, 0)
		if err != nil || list.Root != b32(t, p.RootAfter) || list.Rows[index] != (contracts.ParkedRow{Taken: true}) {
			t.Fatal(i, err, hexWord(list.Root), list.Rows[index])
		}
		if got := ok[units.CsUSDC](t)(w.Token(0).BalanceOf(bctx, k)); got != units.CsUSDC(u) {
			t.Fatal("not given back", got)
		}
		if parkedInfo(t, w).Parked != before-units.CsUSDC(u) {
			t.Fatal("parked not lowered")
		}
		// each balance is taken once
		mustRefuse(t, w, unpark(w, k, k, 0, index, u, path, nil), "proof")
	}
}

func flat32(p [][32]byte) (out []byte) {
	for _, x := range p {
		out = append(out, x[:]...)
	}
	return out
}

// small is the i-th wallet that holds a small row.
func small(i int) [32]byte { return [32]byte{0: 0xaa, 30: byte(i >> 8), 31: byte(i)} }

// rows mints u to the wallets small(from) .. small(from+n-1).
func rows(w *World, from, n int, u units.CsUSDC) {
	for i := from; i < from+n; i++ {
		w.ForceMint(small(i), u)
	}
}

const whale = 200

// A parking needs HOLDER_CAP - 256 holders and 256 rows below 1 csUSDC with no open allowance.
func TestWhenTokenParks(t *testing.T) {
	const cap = 600 // parking from 344 holders
	for name, c := range map[string]struct {
		small, large, allowances int
		parks                    bool
	}{
		"below the cap":          {small: 343, parks: false},
		"at the cap":             {small: 344, parks: true},
		"255 may be parked":      {small: 255, large: 100, parks: false},
		"256 may be parked":      {small: 256, large: 100, parks: true},
		"one has an allowance":   {small: 256, large: 100, allowances: 1, parks: false},
		"one more than it needs": {small: 257, large: 100, allowances: 1, parks: true},
	} {
		w := NewWorld(Options{HolderCap: cap})
		rows(w, 0, c.small, 20_000)
		rows(w, 10_000, c.large, usdc)
		for i := range c.allowances {
			if err := w.Approve(small(i), wallet(9), usdc); err != nil {
				t.Fatal(err)
			}
		}
		register(t, w)
		if got := parkedInfo(t, w).Buckets == 1; got != c.parks {
			t.Fatal(name, got)
		}
		supplied(t, w)
	}
}

// The smallest rows go, ties by the raw key.
func TestParkingTakesTheSmallest(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	rows(w, 0, 255, 20_000)
	rows(w, 1000, 3, 30_000) // one of them goes: the first by key
	rows(w, 2000, 1, 999_999)
	register(t, w)
	tok := w.token()
	for i, want := range map[int]bool{1000: false, 1001: true, 1002: true, 2000: true, 0: false} {
		if _, has := tok.balances[small(i)]; has != want {
			t.Fatal(i, has)
		}
	}
	if parkedInfo(t, w).Parked != 255*20_000+30_000 {
		t.Fatal(parkedInfo(t, w).Parked)
	}
}

// relay, relayMany, register and unpark park, once a call; nothing else does, and a refused call parks nothing.
func TestWhichCallsPark(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	w.ForceMint(wallet(whale), 1_000*usdc)
	w.ForceMint(wallet(2), usdc)
	_, o := minted(t, w, 3, 100*usdc)
	rows(w, 0, 3*256, 20_000)
	buckets := func(want uint64, after string) {
		t.Helper()
		if got := parkedInfo(t, w).Buckets; got != want {
			t.Fatalf("after %s: %d buckets, want %d", after, got, want)
		}
		supplied(t, w)
	}
	if err := w.Transfer(wallet(whale), wallet(2), usdc); err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	ok[uint64](t)(w.BurnForEvm(wallet(whale), 10*usdc, common.Address{1}))
	ok[uint64](t)(w.ToExchange(wallet(whale), 10*usdc, 0))
	if err := w.Token(0).PauseCall(bctx, "x"); err != nil {
		t.Fatal(err)
	}
	buckets(0, "the other calls")
	throws(t, w, cert.TargetToken, "paused", func() ([]contracts.EntryAnswer, error) {
		return w.Token(0).RelayMany(bctx, cert.MintOrder, signed(w, both, o[0]))
	})
	register(t, w) // parks while paused
	buckets(1, "register")

	w = NewWorld(Options{HolderCap: 300})
	_, o = minted(t, w, 3, 100*usdc)
	rows(w, 0, 3*256, 20_000)
	// a refused relay keeps nothing of its parking
	_, err := w.Token(0).Relay(bctx, w.Sign(o[0], 0))
	mustRefuse(t, w, err, "signature")
	buckets(0, "a refused relay")
	if _, err := w.Token(0).Relay(bctx, w.Sign(o[0], both...)); err != nil {
		t.Fatal(err)
	}
	buckets(1, "relay")
	answers(t, w)(w.Token(0).RelayMany(bctx, cert.MintOrder, signed(w, both, o[1], o[2])))
	buckets(2, "relayMany")
	list, _, err := w.Token(0).Parked(bctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var leaves [][32]byte
	for _, r := range list.Rows {
		leaves = append(leaves, rowLeaf(r.Wallet, int64(r.Amount)))
	}
	k, path := list.Rows[0].Wallet, mk.Path(leaves, 0)
	// a refused unpark keeps nothing of its parking
	mustRefuse(t, w, unpark(w, k, k, 0, 0, 20_001, path, nil), "proof")
	buckets(2, "a refused unpark")
	if err := unpark(w, k, k, 0, 0, 20_000, path, nil); err != nil {
		t.Fatal(w.LastRefusal())
	}
	buckets(3, "unpark")
}

// A parked wallet has no row: a transfer below 1 csUSDC to it is refused as to a new holder; a mint order and a debit
// still reach it.
func TestParkedWalletIsANewHolder(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	w.ForceMint(wallet(whale), 1_000*usdc)
	rows(w, 0, 256, 20_000)
	register(t, w)
	k := small(0)
	mustRefuse(t, w, w.Transfer(wallet(whale), k, 999_999), "amount")
	balance := func(want units.CsUSDC) {
		t.Helper()
		if got := ok[units.CsUSDC](t)(w.Token(0).BalanceOf(bctx, k)); got != want {
			t.Fatal("balance", got, want)
		}
		supplied(t, w)
	}
	balance(0)
	// a mint order reaches it
	if _, err := w.Token(0).Relay(bctx, w.Sign(orderFact(0, k, 20_000), both...)); err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	balance(20_000)
	if err := w.Transfer(wallet(whale), k, 1); err != nil {
		t.Fatal("it has a row again:", w.LastRefusal())
	}
	// and a debit reaches another
	id := ok[uint64](t)(w.ToExchange(wallet(whale), 10*usdc, 0))
	k = small(1)
	debit, err := cert.NewExchangeDebits(0, 0, []cert.Debit{{ID: 0, CreditID: id, Kind: 1, Wallet: k, Amount: 30_000}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Token(0).Relay(bctx, w.Sign(debit, both...)); err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	balance(30_000)
	// a transfer of 1 csUSDC gives a parked wallet a row too
	k = small(2)
	if err := w.Transfer(wallet(whale), k, usdc); err != nil {
		t.Fatal(w.LastRefusal())
	}
	balance(usdc)
}

// The rules of a user's transfer that the model holds.
func TestTransfer(t *testing.T) {
	w := NewWorld(Options{HolderCap: 2})
	a, b, c := wallet(1), wallet(2), wallet(3)
	w.ForceMint(a, 10*usdc)
	mustRefuse(t, w, w.Transfer(a, w.Address(cert.TargetMint), usdc), "address")
	mustRefuse(t, w, w.Transfer(a, [32]byte{}, usdc), "address")
	mustRefuse(t, w, w.Transfer(a, b, 0), "amount")
	mustRefuse(t, w, w.Transfer(a, b, 11*usdc), "amount")
	// to oneself nothing moves
	if err := w.Transfer(a, a, usdc); err != nil || w.token().balances[a] != 10_000_000 {
		t.Fatal(err, w.token().balances[a])
	}
	supplied(t, w)
	if err := w.Transfer(a, b, usdc); err != nil {
		t.Fatal(w.LastRefusal())
	}
	mustRefuse(t, w, w.Transfer(a, c, usdc), "limit")
	// the sender's emptied row makes room, and a rest below 0.01 goes to the dust with its allowances
	mustRefuse(t, w, w.Approve(c, a, usdc), "state")
	if err := w.Approve(a, b, usdc); err != nil {
		t.Fatal(err)
	}
	if err := w.Transfer(a, c, 9*usdc-9_999); err != nil {
		t.Fatal(w.LastRefusal())
	}
	if w.token().dust != 9_999 || len(w.token().approved[a]) > 0 {
		t.Fatal("dust", w.token().dust)
	}
	supplied(t, w)
}

func TestUnparkRules(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	rows(w, 0, 256, 20_000)
	register(t, w)
	list, _, err := w.Token(0).Parked(bctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var leaves [][32]byte
	for _, r := range list.Rows {
		leaves = append(leaves, rowLeaf(r.Wallet, int64(r.Amount)))
	}
	k, u, path := list.Rows[3].Wallet, int64(20_000), mk.Path(leaves, 3)
	other, bridge, zero := wallet(8), w.Address(cert.TargetExchange), [32]byte{}
	for _, c := range []struct {
		word          string
		caller, owner [32]byte
		bucket        uint64
		index         int
		u             int64
		path          [][32]byte
		to            *[32]byte
	}{
		{word: "amount", caller: k, owner: k, index: 3, u: 0, path: path},
		{word: "address", caller: other, owner: k, index: 3, u: u, path: path, to: &other},
		{word: "address", caller: k, owner: k, index: 3, u: u, path: path, to: &bridge},
		{word: "address", caller: k, owner: k, index: 3, u: u, path: path, to: &zero},
		{word: "proof", caller: k, owner: k, bucket: 1, index: 3, u: u, path: path},
		{word: "proof", caller: k, owner: k, index: 4, u: u, path: path},
		{word: "proof", caller: k, owner: k, index: -1, u: u, path: path},
		{word: "proof", caller: k, owner: k, index: 256 + 3, u: u, path: path},
		{word: "proof", caller: k, owner: k, index: 3, u: u + 1, path: path},
		{word: "proof", caller: k, owner: other, index: 3, u: u, path: path},
		{word: "proof", caller: k, owner: k, index: 3, u: u, path: path[:7]},
	} {
		before := cloneModel(w.models[cert.TargetToken])
		mustRefuse(t, w, unpark(w, c.caller, c.owner, c.bucket, c.index, c.u, c.path, c.to), c.word)
		if w.token().parked != before.(*tokenModel).parked || len(w.token().balances) != len(before.(*tokenModel).balances) {
			t.Fatal(c.word, "changed")
		}
	}
	// anyone may take it back to its owner, naming it or not, also at a full pause and while blocked
	for i := range 2 {
		if err := w.Token(i).PauseCall(bctx, "x"); err != nil {
			t.Fatal(err)
		}
	}
	w.token().blocked = true
	if err := unpark(w, other, k, 0, 3, u, path, &k); err != nil {
		t.Fatal(w.LastRefusal())
	}
	// only the owner may name another recipient
	k = list.Rows[4].Wallet
	leaves[3] = [32]byte{}
	if err := unpark(w, k, k, 0, 4, u, mk.Path(leaves, 4), &other); err != nil {
		t.Fatal(w.LastRefusal())
	}
	if ok[units.CsUSDC](t)(w.Token(0).BalanceOf(bctx, other)) != 20_000 {
		t.Fatal("not there")
	}
	supplied(t, w)

	w = NewWorld(Options{NoGenesis: true})
	mustRefuse(t, w, unpark(w, k, k, 0, 0, u, path, nil), "state")
}

// The rows of the last 4 buckets are shown; older ones only their root, and a balance of them is still taken back.
func TestParkedListsOfTheLastFour(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	var firstRows []contracts.ParkedRow
	for i := range 6 {
		rows(w, 256*i, 256, 20_000)
		register(t, w)
		if i == 0 {
			list, _, _ := w.Token(0).Parked(bctx, 0)
			firstRows = list.Rows
		}
	}
	if got := parkedInfo(t, w); got != (contracts.ParkedInfo{Buckets: 6, Max: 8192, FirstKept: 2, Parked: 6 * 256 * 20_000}) {
		t.Fatalf("%+v", got)
	}
	for b := range uint64(7) {
		list, found, err := w.Token(0).Parked(bctx, b)
		if err != nil || found != (b < 6) || (list.Rows != nil) != (b >= 2 && b < 6) {
			t.Fatal(b, found, err, len(list.Rows))
		}
	}
	var leaves [][32]byte
	for _, r := range firstRows {
		leaves = append(leaves, rowLeaf(r.Wallet, int64(r.Amount)))
	}
	k := firstRows[0].Wallet
	if err := unpark(w, k, k, 0, 0, 20_000, mk.Path(leaves, 0), nil); err != nil {
		t.Fatal(w.LastRefusal())
	}
	supplied(t, w)
	if a := ok[contracts.Accounts](t)(w.Token(0).Accounts(bctx)); a.Parked != 6*256*20_000-20_000 {
		t.Fatal(a.Parked)
	}
}

// I5 counts parked: a unit that is in no balance and in no leaf is found.
func TestCheckI5(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	rows(w, 0, 256, 20_000)
	register(t, w)
	supplied(t, w)
	w.token().parked--
	if w.CheckI5() == nil {
		t.Fatal("parked is one short")
	}
	w.token().parked++
	w.token().supply++
	if w.CheckI5() == nil {
		t.Fatal("the supply is one more")
	}
}

// No parking before the contracts are linked, nor with the 8,192 buckets there can be.
func TestNoParkingUnlinkedOrFull(t *testing.T) {
	for name, w := range map[string]*World{
		"unlinked": NewWorld(Options{HolderCap: 300, NoGenesis: true}),
		"full":     NewWorld(Options{HolderCap: 300}),
	} {
		rows(w, 0, 256, 20_000)
		want := 0
		if name == "full" {
			w.token().parkRoots, want = make([][32]byte, maxBuckets), maxBuckets
		}
		register(t, w)
		if n := len(w.token().parkRoots); n != want || w.token().parked != 0 {
			t.Fatal(name, n)
		}
	}
}

// EXCHANGE is never parked, however small its row.
func TestExchangeIsNotParked(t *testing.T) {
	w := NewWorld(Options{HolderCap: 300})
	w.ForceMint(exchangeAccount, 10_000)
	rows(w, 0, 256, 20_000)
	register(t, w)
	if w.token().balances[exchangeAccount] != 10_000 || parkedInfo(t, w).Buckets != 1 {
		t.Fatal(w.token().balances[exchangeAccount])
	}
}
