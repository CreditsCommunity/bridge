package evm

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const testChainID = 80002

var (
	target   = common.HexToAddress("0x2222222222222222222222222222222222222222")
	fallback = common.HexToAddress("0x3333333333333333333333333333333333333333")
	user     = common.HexToAddress("0x4444444444444444444444444444444444444444")
	wrapper  = common.HexToAddress("0x5555555555555555555555555555555555555555")
)

// vaultSource is a fake provider holding a fake vault: views answer from
// `views`, transactions from `txs`; the send side records what it gets.
type vaultSource struct {
	*fakeSource
	t      *testing.T
	views  map[string]func(args []any) []any // by method name
	calls  []string                          // "method(args)"
	blocks []uint64                          // block of each call
	txs    map[common.Hash]*types.Transaction

	nonce, gas uint64
	latest     uint64                         // mined nonce
	final      *uint64                        // at the finalized block; latest when nil
	lag        int                            // pending nonce one short, so many times
	sendFn     func(*types.Transaction) error // overrides sendErr
	mu         sync.Mutex                     // the submitter calls in parallel
	price      *big.Int
	balance    *big.Int
	estErr     error
	estimates  []ethereum.CallMsg
	afterEst   func() // called once an estimate is given, with mu held
	sendErr    error
	sent       []*types.Transaction
}

func newVaultSource(t *testing.T) *vaultSource {
	v := &vaultSource{fakeSource: fake(100), t: t, views: map[string]func([]any) []any{},
		txs: map[common.Hash]*types.Transaction{}, nonce: 7, latest: 7, gas: 200_000, price: gwei(50), balance: gwei(1e9)}
	return v
}

func gwei(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e9)) }

// set makes a view answer with fixed values.
func (v *vaultSource) set(method string, out ...any) {
	v.views[method] = func([]any) []any { return out }
}

func (v *vaultSource) CallContract(c context.Context, msg ethereum.CallMsg, block *big.Int) ([]byte, error) {
	if err := v.gate(c, "call"); err != nil {
		return nil, err
	}
	if msg.To == nil || *msg.To != vaultAddr {
		return nil, errors.New("fake: not the vault")
	}
	m, err := vaultABI.MethodById(msg.Data)
	if err != nil {
		return nil, err
	}
	args, err := m.Inputs.Unpack(msg.Data[4:])
	if err != nil {
		return nil, err
	}
	// only the payments of the queue and of claims are simulated on the latest state (queue.go, claimpay.go)
	if block == nil && m.Name != "executeQueued" && m.Name != "executeQueuedFrom" && m.Name != "claim" {
		return nil, errors.New("fake: latest asked")
	}
	v.calls = append(v.calls, fmt.Sprintf("%s%v", m.Name, args))
	if block != nil {
		v.blocks = append(v.blocks, block.Uint64())
	}
	f := v.views[m.Name]
	if f == nil {
		return nil, fmt.Errorf("fake: no view %s", m.Name)
	}
	out, err := m.Outputs.Pack(f(args)...)
	if err != nil {
		v.t.Errorf("fake: pack %s: %v", m.Name, err)
	}
	return out, err
}

func (v *vaultSource) FilterLogs(c context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	all, err := v.fakeSource.FilterLogs(c, q)
	if err != nil {
		return nil, err
	}
	var out []types.Log
	for _, l := range all {
		if matches(q.Topics, l.Topics) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (v *vaultSource) TransactionByHash(c context.Context, h common.Hash) (*types.Transaction, bool, error) {
	if err := v.gate(c, "tx"); err != nil {
		return nil, false, err
	}
	if tx := v.txs[h]; tx != nil {
		return tx, false, nil
	}
	return nil, false, ethereum.NotFound
}

func (v *vaultSource) BalanceAt(c context.Context, _ common.Address, block *big.Int) (*big.Int, error) {
	if block == nil {
		return nil, errors.New("fake: latest asked")
	}
	return v.balance, v.gate(c, "balance")
}

func (v *vaultSource) PendingNonceAt(c context.Context, _ common.Address) (uint64, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.lag > 0 {
		v.lag--
		return v.nonce - 1, v.gate(c, "nonce")
	}
	return v.nonce, v.gate(c, "nonce")
}

func (v *vaultSource) NonceAt(c context.Context, _ common.Address, block *big.Int) (uint64, error) {
	if block != nil && v.final != nil {
		return *v.final, v.gate(c, "latest")
	}
	return v.latest, v.gate(c, "latest")
}

func (v *vaultSource) SuggestGasPrice(c context.Context) (*big.Int, error) {
	return v.price, v.gate(c, "price")
}

func (v *vaultSource) EstimateGas(c context.Context, msg ethereum.CallMsg) (uint64, error) {
	if err := v.gate(c, "estimate"); err != nil {
		return 0, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.estimates = append(v.estimates, msg)
	gas, err := v.gas, v.estErr
	if v.afterEst != nil {
		v.afterEst()
	}
	return gas, err
}

func (v *vaultSource) SendTransaction(c context.Context, tx *types.Transaction) error {
	if err := v.gate(c, "send"); err != nil {
		return err
	}
	v.mu.Lock()
	v.sent = append(v.sent, tx)
	v.mu.Unlock()
	if v.sendFn != nil {
		return v.sendFn(tx)
	}
	return v.sendErr
}

func vaultPair(t *testing.T) (*vaultSource, *vaultSource, *Multi) {
	a, b := newVaultSource(t), newVaultSource(t)
	return a, b, newMulti(a, b)
}

// both sets one view on the two sources.
func both(a, b *vaultSource, method string, out ...any) {
	a.set(method, out...)
	b.set(method, out...)
}

func setValues(a, b *vaultSource, userUsdc *big.Int) {
	both(a, b, "userUsdc", userUsdc)
	both(a, b, "cap", big.NewInt(10_000_000_000))
	both(a, b, "dailyCap", big.NewInt(2_000_000_000))
	both(a, b, "nextDepositId", uint64(3))
	both(a, b, "signerNonce", uint64(2))
	both(a, b, "blockedDepositId", uint64(0))
	both(a, b, "withdrawOnly", true)
}

func TestValuesDecode(t *testing.T) {
	a, b, m := vaultPair(t)
	setValues(a, b, big.NewInt(400_050_000))
	v, err := NewVaultReader(m, vaultAddr).Values(ctx, 90)
	if err != nil {
		t.Fatal(err)
	}
	if v.UserUsdc != 400_050_000 || v.Cap != 10_000_000_000 || v.DailyCap != 2_000_000_000 ||
		v.NextDepositID != 3 || v.SignerNonce != 2 || v.BlockedDepositID != 0 || !v.WithdrawOnly {
		t.Fatalf("%+v", v)
	}
	for _, n := range append(a.blocks, b.blocks...) {
		if n != 90 {
			t.Fatalf("read at block %d", n)
		}
	}
}

func TestValuesRejectAboveInt64(t *testing.T) {
	a, b, m := vaultPair(t)
	setValues(a, b, new(big.Int).Lsh(big.NewInt(1), 63))
	if _, err := NewVaultReader(m, vaultAddr).Values(ctx, 90); !errors.Is(err, ErrBadData) {
		t.Fatal(err)
	}
}

func TestValuesDisagreeAndShortAnswer(t *testing.T) {
	a, b, m := vaultPair(t)
	setValues(a, b, big.NewInt(1))
	b.set("cap", big.NewInt(5))
	_, err := NewVaultReader(m, vaultAddr).Values(ctx, 90)
	wantErr(t, err, ErrDisagree)

	// an address with no code answers nothing: an error, not zero
	c, d := fake(100), fake(100)
	_, err = NewVaultReader(newMulti(c, d), vaultAddr).Values(ctx, 90)
	wantErr(t, err, ErrBadData)
}

func TestViews(t *testing.T) {
	a, b, m := vaultPair(t)
	r := NewVaultReader(m, vaultAddr)
	signers := []common.Address{user, wrapper}
	both(a, b, "signerNonce", uint64(4))
	both(a, b, "signers", signers)
	both(a, b, "claimed", true)
	both(a, b, "whitelist", []common.Address{wrapper})
	both(a, b, "nonces", uint64(11))
	both(a, b, "pauseNonces", uint64(5))
	both(a, b, "threshold", big.NewInt(7))
	both(a, b, "unpauseThreshold", big.NewInt(10))
	both(a, b, "paused", true)
	both(a, b, "isFullyPaused", false)
	both(a, b, "migrationTime", uint64(t0))

	nonce, got, err := r.Signers(ctx, 90)
	if err != nil || nonce != 4 || !slices.Equal(got, signers) {
		t.Fatal(nonce, got, err)
	}
	if list, err := r.Whitelist(ctx, 90); err != nil || !slices.Equal(list, []common.Address{wrapper}) {
		t.Fatal(list, err)
	}
	if ok, err := r.Claimed(ctx, 9, 90); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := r.PauseNonce(ctx, user, 90); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if th, u, err := r.Thresholds(ctx, 90); err != nil || th != 7 || u != 10 {
		t.Fatal(th, u, err)
	}
	if p, f, err := r.Paused(ctx, 90); err != nil || !p || f {
		t.Fatal(p, f, err)
	}
	if at, err := r.MigrationTime(ctx, 90); err != nil || at != t0 {
		t.Fatal(at, err)
	}
	for _, kind := range []uint8{9, 255} {
		if _, err := r.Nonce(ctx, kind, 90); err == nil {
			t.Fatal("kind accepted", kind)
		}
	}
	for _, bad := range []*big.Int{big.NewInt(65), new(big.Int).Lsh(big.NewInt(1), 200), big.NewInt(1)} {
		both(a, b, "threshold", bad)
		if _, _, err := r.Thresholds(ctx, 90); !errors.Is(err, ErrBadData) {
			t.Fatal(bad, err)
		}
	}
}

func TestFounderRemovalCancelNonceKind8(t *testing.T) {
	a, b, m := vaultPair(t)
	both(a, b, "nonces", uint64(3))
	n, err := NewVaultReader(m, vaultAddr).Nonce(ctx, KindFounderRemovalCancel, 90)
	if err != nil || n != 3 || !slices.Equal(a.calls, []string{"nonces[8]"}) {
		t.Fatal(n, a.calls, err)
	}
	got := []uint8{KindFounderRemoval, KindWhitelist, KindCap, KindUnpause, KindBlock, KindMigration,
		KindGasParams, KindMinDeposit, KindFounderRemovalCancel}
	if !slices.Equal(got, []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}) {
		t.Fatal(got)
	}
}

func TestLastPauseByNodeWallet(t *testing.T) {
	a, b, m := vaultPair(t)
	nw := [32]byte{1, 2, 3}
	for _, s := range []*vaultSource{a, b} {
		s.views["lastPauseByNodeWallet"] = func(args []any) []any {
			if args[0].([32]byte) != nw {
				return []any{uint64(0)}
			}
			return []any{uint64(t0 + 5)}
		}
	}
	at, err := NewVaultReader(m, vaultAddr).LastPauseByNodeWallet(ctx, nw, 90)
	if err != nil || at != t0+5 {
		t.Fatal(at, err)
	}
}

type queuedTuple struct {
	WithdrawalId uint64
	Kind         uint8
	Delayed      bool
	Paid         bool
	UnlockTime   uint64
	FirstSeen    uint64
	To           common.Address
	FallbackTo   common.Address
	Amount       *big.Int
	CreditsTo    [32]byte
}

func queueViews(a, b *vaultSource, head, tail int64, entries map[int64]queuedTuple) {
	both(a, b, "queueHead", big.NewInt(head))
	both(a, b, "queueTail", big.NewInt(tail))
	for _, s := range []*vaultSource{a, b} {
		s.views["queued"] = func(args []any) []any {
			e, ok := entries[args[0].(*big.Int).Int64()]
			if !ok {
				e.Amount = new(big.Int)
			}
			return []any{e}
		}
	}
}

func TestQueue(t *testing.T) {
	a, b, m := vaultPair(t)
	queueViews(a, b, 1, 4, map[int64]queuedTuple{
		1: {WithdrawalId: 5, Delayed: true, UnlockTime: t0 + 9, FirstSeen: t0, To: user, Amount: big.NewInt(100)},
		2: {WithdrawalId: 6, Paid: true, To: user, Amount: big.NewInt(1)},
		3: {WithdrawalId: 7, Kind: 1, To: target, FallbackTo: fallback, Amount: big.NewInt(200), CreditsTo: [32]byte{9}},
	})
	q, err := NewVaultReader(m, vaultAddr).Queue(ctx, 90)
	if err != nil || len(q) != 2 {
		t.Fatal(q, err)
	}
	if q[0].Index != 1 || q[0].ID != 5 || !q[0].Delayed || q[0].UnlockTime != t0+9 || q[0].FirstSeen != t0 {
		t.Fatalf("%+v", q[0])
	}
	want := eip712.Claim{WithdrawalID: 7, Kind: 1, To: target, Amount: big.NewInt(200), CreditsTo: [32]byte{9}, Fallback: fallback}
	if got := q[1].Claim(); q[1].Index != 3 || !sameClaim(got, want) {
		t.Fatalf("%+v", got)
	}

	for _, r := range [][2]int64{{5, 4}, {0, maxQueue + 1}} {
		queueViews(a, b, r[0], r[1], nil)
		if _, err := NewVaultReader(m, vaultAddr).Queue(ctx, 90); err == nil {
			t.Fatal("accepted", r)
		}
	}
}

// An entry set aside is unpaid behind the head: the watchdog must still read it at its index.
func TestQueueRangeReadsBehindTheHead(t *testing.T) {
	a, b, m := vaultPair(t)
	queueViews(a, b, 2, 3, map[int64]queuedTuple{
		0: {WithdrawalId: 5, UnlockTime: SetAside, To: user, Amount: big.NewInt(100)},
		1: {WithdrawalId: 6, Paid: true, To: user, Amount: big.NewInt(1)},
		2: {WithdrawalId: 7, To: user, Amount: big.NewInt(2)},
	})
	q, tail, err := NewVaultReader(m, vaultAddr).QueueRange(ctx, 0, 1, 90)
	if err != nil || tail != 3 || len(q) != 1 || q[0].Index != 0 || q[0].ID != 5 || q[0].Paid || q[0].UnlockTime != SetAside {
		t.Fatal(q, tail, err)
	}
	if q, _, err = NewVaultReader(m, vaultAddr).QueueRange(ctx, 0, 10, 90); err != nil || len(q) != 3 || q[2].Index != 2 {
		t.Fatal(q, err)
	}
}

func sameClaim(a, b eip712.Claim) bool {
	return a.WithdrawalID == b.WithdrawalID && a.Kind == b.Kind && a.To == b.To && a.Amount.Cmp(b.Amount) == 0 &&
		a.CreditsTo == b.CreditsTo && a.Fallback == b.Fallback
}

// claimData is the calldata of claim(c, sigs).
func claimData(t *testing.T, c eip712.Claim, sigs ...[]byte) []byte {
	t.Helper()
	data, err := vaultABI.Pack("claim", claimTuple{c.WithdrawalID, c.Kind, c.To, c.Amount, c.CreditsTo, c.Fallback},
		append([][]byte{}, sigs...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

var fakeSig = bytes.Repeat([]byte{7}, 65)

// addTx makes a transaction to `to` with data, known to both sources.
func addTx(a, b *vaultSource, to common.Address, data []byte) common.Hash {
	tx := types.NewTx(&types.LegacyTx{Nonce: uint64(len(a.txs)), To: &to, Gas: 1, GasPrice: big.NewInt(1), Data: data})
	a.txs[tx.Hash()], b.txs[tx.Hash()] = tx, tx
	return tx.Hash()
}

func vaultLog(a, b *vaultSource, block uint64, tx common.Hash, topics []common.Hash, data ...[]byte) {
	l := types.Log{Address: vaultAddr, Topics: topics, Data: bytes.Join(data, nil), BlockNumber: block,
		BlockHash: header(block).Hash(), TxHash: tx, Index: uint(len(a.logs))}
	a.logs = append(a.logs, clone([]types.Log{l})...)
	b.logs = append(b.logs, clone([]types.Log{l})...)
}

func uintWord(n uint64) []byte       { return word(new(big.Int).SetUint64(n)) }
func uintTopic(n uint64) common.Hash { return common.BytesToHash(uintWord(n)) }
func addrTopic(a common.Address) common.Hash {
	return common.BytesToHash(a.Bytes())
}

func claimedLog(a, b *vaultSource, tx common.Hash, id uint64, kind uint8, to common.Address, amount int64) {
	vaultLog(a, b, 20, tx, []common.Hash{vaultABI.Events["Claimed"].ID, uintTopic(id), addrTopic(to)},
		uintWord(uint64(kind)), uintWord(uint64(amount)))
}

func oneEvent(t *testing.T, m *Multi) ClaimEvent {
	t.Helper()
	es, err := NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30)
	if err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
	return es[0]
}

func TestClaimEventKind1PaidIsTarget(t *testing.T) {
	c := eip712.Claim{WithdrawalID: 4, Kind: 1, To: target, Amount: big.NewInt(500), CreditsTo: [32]byte{8}, Fallback: fallback}
	a, b, m := vaultPair(t)
	tx := addTx(a, b, vaultAddr, claimData(t, c, fakeSig))
	vaultLog(a, b, 20, tx, []common.Hash{vaultABI.Events["MigratedToTarget"].ID, uintTopic(4), addrTopic(target)},
		uintWord(500), c.CreditsTo[:])
	claimedLog(a, b, tx, 4, 1, target, 500)
	e := oneEvent(t, m)
	if e.ID != 4 || e.Kind != 1 || e.Paid != target || e.Amount.Int64() != 500 || e.Queued || e.TxHash != tx || e.Block != 20 {
		t.Fatalf("%+v", e)
	}
	if e.Claim == nil || !sameClaim(*e.Claim, c) || len(e.Sigs) != 1 || e.Sigs[0] != [65]byte(fakeSig) {
		t.Fatalf("%+v %v", e.Claim, e.Sigs)
	}
}

func TestClaimEventKind1Fallback(t *testing.T) {
	c := eip712.Claim{WithdrawalID: 4, Kind: 1, To: target, Amount: big.NewInt(500), CreditsTo: [32]byte{8}, Fallback: fallback}
	a, b, m := vaultPair(t)
	claimedLog(a, b, addTx(a, b, vaultAddr, claimData(t, c, fakeSig)), 4, 1, fallback, 500)
	e := oneEvent(t, m)
	if e.Paid != fallback || e.Claim == nil || e.Claim.To != target {
		t.Fatalf("%+v", e)
	}
}

func TestClaimEventWithoutUsableCalldata(t *testing.T) {
	kind1 := eip712.Claim{WithdrawalID: 4, Kind: 1, To: target, Amount: big.NewInt(500), CreditsTo: [32]byte{8}, Fallback: fallback}
	other := kind1
	other.WithdrawalID = 99
	for name, tx := range map[string]struct {
		to   common.Address
		data []byte
	}{
		"through a contract": {wrapper, claimData(t, kind1, fakeSig)},
		"another id":         {vaultAddr, claimData(t, other, fakeSig)},
		"garbage":            {vaultAddr, []byte{1, 2, 3}},
	} {
		a, b, m := vaultPair(t)
		claimedLog(a, b, addTx(a, b, tx.to, tx.data), 4, 1, target, 500)
		if e := oneEvent(t, m); e.Claim != nil || e.Sigs != nil {
			t.Fatal(name, e.Claim)
		}
	}
	// a kind 0 claim is all in the event: the vault refuses creditsTo and fallback
	a, b, m := vaultPair(t)
	claimedLog(a, b, addTx(a, b, wrapper, nil), 4, 0, user, 500)
	e := oneEvent(t, m)
	want := eip712.Claim{WithdrawalID: 4, To: user, Amount: big.NewInt(500)}
	if e.Claim == nil || !sameClaim(*e.Claim, want) || e.Sigs != nil {
		t.Fatalf("%+v", e.Claim)
	}
}

func TestClaimEventQueuedAndPaidFromQueue(t *testing.T) {
	c := eip712.Claim{WithdrawalID: 4, To: user, Amount: big.NewInt(500)}
	a, b, m := vaultPair(t)
	queueViews(a, b, 0, 3, map[int64]queuedTuple{
		2: {WithdrawalId: 4, To: user, Amount: big.NewInt(500)},
		1: {WithdrawalId: 3, Kind: 1, To: target, FallbackTo: fallback, Amount: big.NewInt(9), CreditsTo: [32]byte{8}},
	})
	queuedTx := addTx(a, b, vaultAddr, claimData(t, c, fakeSig))
	vaultLog(a, b, 20, queuedTx, []common.Hash{vaultABI.Events["ClaimQueued"].ID, uintTopic(4)},
		uintWord(2), uintWord(t0), uintWord(1))
	exec := addTx(a, b, vaultAddr, []byte{1, 2, 3, 4})
	vaultLog(a, b, 25, exec, []common.Hash{vaultABI.Events["QueuedClaimPaid"].ID, uintTopic(1), uintTopic(3)})
	vaultLog(a, b, 25, exec, []common.Hash{vaultABI.Events["Claimed"].ID, uintTopic(3), addrTopic(fallback)},
		uintWord(1), uintWord(9))
	es, err := NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30)
	if err != nil || len(es) != 2 {
		t.Fatal(es, err)
	}
	q, p := es[0], es[1]
	if q.ID != 4 || !q.Queued || q.Paid != (common.Address{}) || q.Amount.Int64() != 500 || !sameClaim(*q.Claim, c) || len(q.Sigs) != 1 {
		t.Fatalf("%+v", q)
	}
	if p.ID != 3 || p.Queued || p.Paid != fallback || p.Claim == nil || p.Claim.To != target || p.Claim.Fallback != fallback || p.Sigs != nil {
		t.Fatalf("%+v", p)
	}
}

func TestClaimEventsRefusesBadData(t *testing.T) {
	// queued(index) must be the claim of the event
	a, b, m := vaultPair(t)
	queueViews(a, b, 0, 1, nil)
	vaultLog(a, b, 20, addTx(a, b, vaultAddr, nil), []common.Hash{vaultABI.Events["ClaimQueued"].ID, uintTopic(4)},
		uintWord(0), uintWord(t0), uintWord(0))
	_, err := NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30)
	wantErr(t, err, ErrBadData)

	for name, data := range map[string][][]byte{
		"short": {uintWord(0)},
		"kind":  {uintWord(256), uintWord(1)},
	} {
		a, b, m := vaultPair(t)
		vaultLog(a, b, 20, addTx(a, b, vaultAddr, nil),
			[]common.Hash{vaultABI.Events["Claimed"].ID, uintTopic(1), addrTopic(user)}, data...)
		if _, err := NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30); !errors.Is(err, ErrBadData) {
			t.Fatal(name, err)
		}
	}
	// the sources must agree on the transaction
	a, b, m = vaultPair(t)
	tx := addTx(a, b, vaultAddr, nil)
	claimedLog(a, b, tx, 1, 0, user, 1)
	b.txs[tx] = types.NewTx(&types.LegacyTx{To: &wrapper, GasPrice: big.NewInt(1)})
	_, err = NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30)
	wantErr(t, err, ErrDisagree)
	delete(b.txs, tx)
	_, err = NewVaultReader(m, vaultAddr).ClaimEvents(ctx, 10, 30)
	wantErr(t, err, ErrUnavailable)
}

func TestDecodeClaimCall(t *testing.T) {
	c := eip712.Claim{WithdrawalID: 1<<63 + 1, Kind: 1, To: target, Amount: new(big.Int).Lsh(big.NewInt(1), 200),
		CreditsTo: [32]byte{1}, Fallback: fallback}
	data := claimData(t, c, fakeSig, bytes.Repeat([]byte{9}, 65))
	got, sigs, err := DecodeClaimCall(data)
	if err != nil || !sameClaim(got, c) || len(sigs) != 2 || sigs[0] != [65]byte(fakeSig) || sigs[1][64] != 9 {
		t.Fatal(got, sigs, err)
	}
	// padding after the arguments is what the vault ignores too
	if _, _, err := DecodeClaimCall(append(slices.Clone(data), 0xff)); err != nil {
		t.Fatal(err)
	}
	many := make([][]byte, maxSigs+1)
	for i := range many {
		many[i] = fakeSig
	}
	bad := [][]byte{nil, data[:3], data[:4], data[:100], append([]byte{0, 0, 0, 0}, data[4:]...),
		claimData(t, c, fakeSig[:64]), claimData(t, c, many...), make([]byte, maxClaimData+1)}
	// every truncation (but of the last padding, 31 bytes) and every word turned
	// huge: errors at most, never a panic
	for n := 4; n < len(data)-31; n += 7 {
		bad = append(bad, data[:n])
	}
	for i, d := range bad {
		if _, _, err := DecodeClaimCall(d); err == nil {
			t.Error("accepted", i, len(d))
		}
	}
	for at := 4; at+32 <= len(data); at += 32 {
		for _, w := range [][]byte{bytes.Repeat([]byte{0xff}, 32), uintWord(math.MaxInt64), uintWord(1 << 40)} {
			d := slices.Clone(data)
			copy(d[at:], w)
			DecodeClaimCall(d)
		}
	}
}

// ---------------------------------------------------------------- submitter

func testKey(t *testing.T) *keys.ECKey {
	t.Helper()
	k, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "submitter.key"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signerKeys are n fixed test keys in ascending address order.
func signerKeys(n int) []*ecdsa.PrivateKey {
	out := make([]*ecdsa.PrivateKey, n)
	for i := range out {
		out[i], _ = crypto.ToECDSA(crypto.Keccak256([]byte(fmt.Sprintf("signer-%d", i))))
	}
	slices.SortFunc(out, func(a, b *ecdsa.PrivateKey) int {
		return bytes.Compare(crypto.PubkeyToAddress(a.PublicKey).Bytes(), crypto.PubkeyToAddress(b.PublicKey).Bytes())
	})
	return out
}

func signed(kind string, msg eip712.Message, ks []*ecdsa.PrivateKey) SignedUpdate {
	u := SignedUpdate{Kind: kind, Message: msg}
	digest := eip712.Digest(eip712.VaultDomain(big.NewInt(testChainID), vaultAddr), msg)
	for _, k := range ks {
		sig, err := crypto.Sign(digest[:], k)
		if err != nil {
			panic(err)
		}
		sig[64] += 27
		u.Sigs = append(u.Sigs, [65]byte(sig))
	}
	return u
}

var capMsg = eip712.Cap{Nonce: 3, Cap: big.NewInt(5_000_000_000), DailyCap: big.NewInt(1_000_000_000)}

type sendEnv struct {
	a, b *vaultSource
	key  *keys.ECKey
	s    Submitter
}

func submitEnv(t *testing.T) sendEnv {
	a, b := newVaultSource(t), newVaultSource(t)
	key := testKey(t)
	s, err := NewSubmitter([]Source{a, b}, testChainID, vaultAddr, key)
	if err != nil {
		t.Fatal(err)
	}
	s.(*submitter).retryDelay = 0
	return sendEnv{a, b, key, s}
}

func (e sendEnv) nothingSent(t *testing.T) {
	t.Helper()
	if n := len(e.a.sent) + len(e.b.sent); n != 0 {
		t.Fatal("sent", n)
	}
}

func TestSubmitRefusesUnsortedSigs(t *testing.T) {
	e := submitEnv(t)
	ks := signerKeys(3)
	good := signed("cap", capMsg, ks)
	unsorted := good
	unsorted.Sigs = [][65]byte{good.Sigs[1], good.Sigs[0]}
	dup := good
	dup.Sigs = [][65]byte{good.Sigs[0], good.Sigs[0]}
	none := good
	none.Sigs = nil
	badV := good
	badV.Sigs = slices.Clone(good.Sigs)
	badV.Sigs[0][64] = 1
	long := signed("cap", capMsg, signerKeys(maxSigs+1))
	pause := signed("pause", eip712.Pause{Nonce: 1, Deadline: t0}, ks[:2])
	for name, u := range map[string]SignedUpdate{
		"unsorted": unsorted, "duplicate": dup, "none": none, "v": badV, "too many": long, "two on pause": pause,
		"unknown kind":    {Kind: "drain", Message: capMsg, Sigs: good.Sigs},
		"other message":   {Kind: "cap", Message: eip712.Block{Nonce: 1}, Sigs: good.Sigs},
		"no message":      {Kind: "cap", Sigs: good.Sigs},
		"pointer message": {Kind: "cap", Message: &capMsg, Sigs: good.Sigs},
		"nil integer":     {Kind: "cap", Message: eip712.Cap{Nonce: 1, Cap: big.NewInt(1)}, Sigs: good.Sigs},
		"negative":        {Kind: "mindeposit", Message: eip712.MinDeposit{Nonce: 1, Amount: big.NewInt(-1)}, Sigs: good.Sigs},
		"oversized": {Kind: "mindeposit", Message: eip712.MinDeposit{Nonce: 1, Amount: new(big.Int).Lsh(big.NewInt(1), 256)},
			Sigs: good.Sigs},
	} {
		if _, err := e.s.Submit(ctx, u); !errors.Is(err, ErrBadUpdate) {
			t.Error(name, err)
		}
	}
	e.nothingSent(t)
}

func TestSubmitCalldata(t *testing.T) {
	e := submitEnv(t)
	u := signed("cap", capMsg, signerKeys(2))
	hash, err := e.s.Submit(ctx, u)
	if err != nil || len(e.a.sent) != 1 || len(e.b.sent) != 1 {
		t.Fatal(err, len(e.a.sent), len(e.b.sent))
	}
	tx := e.a.sent[0]
	selector := crypto.Keccak256([]byte("setCap((uint64,uint256,uint256),bytes[])"))[:4]
	if !bytes.Equal(tx.Data()[:4], selector) {
		t.Fatal(hexutil.Encode(tx.Data()[:4]))
	}
	args, err := vaultABI.Methods["setCap"].Inputs.Unpack(tx.Data()[4:])
	if err != nil {
		t.Fatal(err)
	}
	got := *abi.ConvertType(args[0], new(eip712.Cap)).(*eip712.Cap)
	sigs := args[1].([][]byte)
	if got.Nonce != 3 || got.Cap.Cmp(capMsg.Cap) != 0 || got.DailyCap.Cmp(capMsg.DailyCap) != 0 ||
		len(sigs) != 2 || !bytes.Equal(sigs[1], u.Sigs[1][:]) {
		t.Fatal(got, sigs)
	}
	sender, err := types.Sender(types.NewEIP155Signer(big.NewInt(testChainID)), tx)
	if err != nil || sender != e.key.Address() || e.s.Address() != e.key.Address() {
		t.Fatal(sender, err)
	}
	// legacy EIP-155 transaction, pending nonce, price +20 %, gas +20 % and 30,000
	if tx.Hash() != hash || tx.Type() != types.LegacyTxType || !tx.Protected() || tx.ChainId().Int64() != testChainID ||
		*tx.To() != vaultAddr || tx.Value().Sign() != 0 || tx.Nonce() != 7 ||
		tx.GasPrice().Cmp(gwei(60)) != 0 || tx.Gas() != 270_000 {
		t.Fatal(tx.Nonce(), tx.GasPrice(), tx.Gas())
	}
	sim := e.a.estimates[0]
	if sim.From != e.key.Address() || *sim.To != vaultAddr || !bytes.Equal(sim.Data, tx.Data()) {
		t.Fatalf("%+v", sim)
	}
}

func TestSubmitAllKinds(t *testing.T) {
	ks := signerKeys(1)
	one, addr := big.NewInt(1), []common.Address{user}
	for kind, c := range map[string]struct {
		msg    eip712.Message
		method string
	}{
		"signerset":            {eip712.SignerSet{Nonce: 1, Signers: addr, NodeWallets: [][32]byte{{1}}, EvmWallets: addr}, "updateSigners"},
		"founderremoval":       {eip712.FounderRemoval{Nonce: 1, Founder: user}, "requestFounderRemoval"},
		"founderremovalcancel": {eip712.FounderRemovalCancel{Nonce: 1, Founder: user}, "cancelFounderRemoval"},
		"whitelist":            {eip712.Whitelist{Nonce: 1, Whitelist: addr}, "setWhitelist"},
		"cap":                  {capMsg, "setCap"},
		"pause":                {eip712.Pause{Nonce: 1, Deadline: t0}, "pause"},
		"unpause":              {eip712.Unpause{Nonce: 1, Unfounded: true}, "unpause"},
		"block":                {eip712.Block{Nonce: 1}, "permanentBlock"},
		"migration":            {eip712.Migration{Nonce: 1, Target: target}, "setMigration"},
		"gasparams": {eip712.GasParams{Nonce: 1, GasFee: one, GasPoolTarget: one, MaxRefundPerTx: one,
			MaxRefundGasPrice: one, MaxRefundPerHour: one}, "setGasParams"},
		"mindeposit": {eip712.MinDeposit{Nonce: 1, Amount: one}, "setMinDeposit"},
		"claim":      {eip712.Claim{WithdrawalID: 1, Kind: 1, To: target, Amount: one, CreditsTo: [32]byte{1}, Fallback: fallback}, "claim"},
	} {
		e := submitEnv(t)
		e.a.set("signers", []common.Address{crypto.PubkeyToAddress(ks[0].PublicKey)})
		e.b.set("signers", []common.Address{crypto.PubkeyToAddress(ks[0].PublicKey)})
		if _, err := e.s.Submit(ctx, signed(kind, c.msg, ks)); err != nil {
			t.Fatal(kind, err)
		}
		m, err := vaultABI.MethodById(e.a.sent[0].Data())
		if err != nil || m.Name != c.method {
			t.Fatal(kind, m, err)
		}
		args, err := m.Inputs.Unpack(e.a.sent[0].Data()[4:])
		if err != nil {
			t.Fatal(kind, err)
		}
		// the tuple in the calldata carries the fields that were signed
		var got eip712.Message
		if kind == "claim" {
			d := *abi.ConvertType(args[0], new(claimTuple)).(*claimTuple)
			got = eip712.Claim{WithdrawalID: d.WithdrawalId, Kind: d.Kind, To: d.To, Amount: d.Amount,
				CreditsTo: d.CreditsTo, Fallback: d.FallbackTo}
		} else {
			p := reflect.New(reflect.TypeOf(c.msg))
			abi.ConvertType(args[0], p.Interface())
			got = p.Elem().Interface().(eip712.Message)
		}
		if eip712.HashStruct(got) != eip712.HashStruct(c.msg) {
			t.Fatalf("%s: %+v", kind, got)
		}
	}
}

func TestVaultMajorityForSignerSet(t *testing.T) {
	for _, n := range []int{3, 4, 7, 14} {
		e := submitEnv(t)
		ks := signerKeys(n)
		var set []common.Address
		for _, k := range ks {
			set = append(set, crypto.PubkeyToAddress(k.PublicKey))
		}
		e.a.set("signers", set)
		e.b.set("signers", set)
		msg := eip712.SignerSet{Nonce: 1, Signers: set, NodeWallets: make([][32]byte, n), EvmWallets: set}
		major := n/2 + 1 // 8 at N = 14, where T is 7
		if _, err := e.s.Submit(ctx, signed("signerset", msg, ks[:major-1])); !errors.Is(err, ErrBadUpdate) {
			t.Fatal(n, err)
		}
		e.nothingSent(t)
		if len(e.a.estimates) != 0 {
			t.Fatal("simulated")
		}
		if _, err := e.s.Submit(ctx, signed("signerset", msg, ks[:major])); err != nil {
			t.Fatal(n, err)
		}
		if e.a.blocks[0] != 100 {
			t.Fatal("signers read at", e.a.blocks[0])
		}
	}
	// the signer set is not taken from one source alone
	e := submitEnv(t)
	e.a.set("signers", []common.Address{user})
	e.b.set("signers", []common.Address{user, wrapper, target})
	msg := eip712.SignerSet{Nonce: 1}
	_, err := e.s.Submit(ctx, signed("signerset", msg, signerKeys(2)))
	wantErr(t, err, ErrDisagree)
	e.nothingSent(t)
}

func TestSubmitRefusals(t *testing.T) {
	u := signed("cap", capMsg, signerKeys(2))
	refused := func(name string, want error, set func(sendEnv)) {
		t.Helper()
		e := submitEnv(t)
		set(e)
		if _, err := e.s.Submit(ctx, u); !errors.Is(err, want) {
			t.Fatal(name, err)
		}
		e.nothingSent(t)
	}
	refused("revert", ErrReverted, func(e sendEnv) { e.a.estErr = ErrReverted })
	refused("gas", ErrTooExpensive, func(e sendEnv) { e.a.gas, e.b.gas = maxGasLimit+1, maxGasLimit+1 })
	refused("price", ErrTooExpensive, func(e sendEnv) {
		e.a.price = new(big.Int).Add(maxGasPrice, big.NewInt(1))
		e.b.price = e.a.price
	})
	refused("huge price", ErrTooExpensive, func(e sendEnv) {
		e.a.price = new(big.Int).Lsh(big.NewInt(1), 300)
		e.b.price = e.a.price
	})
	down := errors.New("down")
	for _, m := range []string{"estimate", "price", "nonce"} {
		refused(m, down, func(e sendEnv) { e.a.err[m], e.b.err[m] = down, down })
	}
}

func TestSubmitBounds(t *testing.T) {
	u := signed("cap", capMsg, signerKeys(2))
	e := submitEnv(t)
	e.a.gas, e.a.price, e.b.gas, e.b.price = maxGasLimit, maxGasPrice, maxGasLimit, maxGasPrice
	if _, err := e.s.Submit(ctx, u); err != nil {
		t.Fatal(err)
	}
	if tx := e.a.sent[0]; tx.Gas() != maxGasLimit || tx.GasPrice().Cmp(maxGasPrice) != 0 {
		t.Fatal(tx.Gas(), tx.GasPrice())
	}
	// a price of nothing would leave the transaction pending for ever
	e = submitEnv(t)
	e.a.price = big.NewInt(0)
	if _, err := e.s.Submit(ctx, u); err != nil || e.a.sent[0].GasPrice().Cmp(minGasPrice) != 0 {
		t.Fatal(err)
	}
}

func TestSubmitSendOutcomes(t *testing.T) {
	u := signed("cap", capMsg, signerKeys(2))
	lost := errors.New("connection lost")
	refused := fmt.Errorf("%w: nonce too low", ErrRejected)

	// the first source that accepts it, the same bytes to each
	e := submitEnv(t)
	e.a.sendErr = refused
	hash, err := e.s.Submit(ctx, u)
	if err != nil || len(e.a.sent) != 1 || len(e.b.sent) != 1 || e.a.sent[0].Hash() != hash || e.b.sent[0].Hash() != hash {
		t.Fatal(err)
	}
	e = submitEnv(t)
	e.a.sendErr = lost
	if hash, err = e.s.Submit(ctx, u); err != nil || e.b.sent[0].Hash() != hash || e.a.sent[0].Hash() != hash {
		t.Fatal(err)
	}

	// refused by all: not sent
	e = submitEnv(t)
	e.a.sendErr, e.b.sendErr = refused, refused
	_, err = e.s.Submit(ctx, u)
	wantErr(t, err, ErrRejected)
	if errors.Is(err, ErrSendUnknown) {
		t.Fatal(err)
	}

	// one unknown answer: it may be on its way, whatever the others say
	e = submitEnv(t)
	e.a.sendErr, e.b.sendErr = lost, refused
	hash, err = e.s.Submit(ctx, u)
	wantErr(t, err, ErrSendUnknown)
	var unknown *SendUnknownError
	if !errors.As(err, &unknown) || errors.Is(err, ErrRejected) || unknown.Hash != hash || hash != e.a.sent[0].Hash() || unknown.Nonce != 7 {
		t.Fatal(err, hash)
	}

	// the context ends during the first send
	e = submitEnv(t)
	cancelled, cancel := context.WithCancel(ctx)
	s, _ := NewSubmitter([]Source{cancelling{e.a, cancel}, e.b}, testChainID, vaultAddr, e.key)
	e.b.sendErr = context.Canceled
	_, err = s.Submit(cancelled, u)
	wantErr(t, err, ErrSendUnknown)
}

type cancelling struct {
	*vaultSource
	cancel context.CancelFunc
}

func (c cancelling) SendTransaction(context.Context, *types.Transaction) error {
	c.cancel()
	return context.Canceled
}

func TestNewSubmitterRefuses(t *testing.T) {
	k := testKey(t)
	a, b := newVaultSource(t), newVaultSource(t)
	for name, err := range map[string]error{
		"one source":  second(NewSubmitter([]Source{a}, testChainID, vaultAddr, k)),
		"cannot send": second(NewSubmitter([]Source{a, fake(1)}, testChainID, vaultAddr, k)),
		"chain 0":     second(NewSubmitter([]Source{a, b}, 0, vaultAddr, k)),
		"no vault":    second(NewSubmitter([]Source{a, b}, testChainID, common.Address{}, k)),
		"no key":      second(NewSubmitter([]Source{a, b}, testChainID, vaultAddr, nil)),
	} {
		if err == nil {
			t.Error("accepted", name)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestSubmitterBalance(t *testing.T) {
	e := submitEnv(t)
	got, err := e.s.Balance(ctx)
	if err != nil || got.Cmp(gwei(1e9)) != 0 {
		t.Fatal(got, err)
	}
	e.b.balance = big.NewInt(1)
	_, err = e.s.Balance(ctx)
	wantErr(t, err, ErrDisagree)
}

func TestSetSubmitterCalldata(t *testing.T) {
	want := append(crypto.Keccak256([]byte("setSubmitter(address)"))[:4], common.LeftPadBytes(user.Bytes(), 32)...)
	if got := SetSubmitterCalldata(user); !bytes.Equal(got, want) {
		t.Fatal(hex.EncodeToString(got))
	}
}

// ---------------------------------------------------------- real RPC client

// rpcServer answers each JSON-RPC method with a raw "result" or "error" member.
func providerStub(t *testing.T, answers map[string]string) TxSource {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage
			Method string
		}
		json.Unmarshal(body, &req)
		a, ok := answers[req.Method]
		if !ok {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, req.ID, a)
	}))
	t.Cleanup(srv.Close)
	s, err := DialSource(srv.URL + "/v2/SECRETKEY")
	if err != nil {
		t.Fatal(err)
	}
	return s.(TxSource)
}

func rpcError(code int, message, data string) string {
	return fmt.Sprintf(`"error":{"code":%d,"message":%q,"data":%q}`, code, message, data)
}

func clean(t *testing.T, err error) {
	t.Helper()
	if err != nil && (strings.Contains(err.Error(), "SECRETKEY") || strings.Contains(err.Error(), "echo")) {
		t.Fatal("leaks:", err)
	}
}

func TestRPCSendClassification(t *testing.T) {
	tx := types.NewTx(&types.LegacyTx{GasPrice: big.NewInt(1)})
	send := func(answer string) error {
		err := providerStub(t, map[string]string{"eth_sendRawTransaction": answer}).SendTransaction(ctx, tx)
		clean(t, err)
		return err
	}
	if err := send(fmt.Sprintf(`"result":%q`, tx.Hash())); err != nil {
		t.Fatal(err)
	}
	if err := send(rpcError(-32000, "already known", "")); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"nonce too low", "insufficient funds for gas * price + value echo",
		"replacement transaction underpriced", "transaction underpriced", "intrinsic gas too low",
		"exceeds block gas limit", "invalid sender", "max fee per gas less than block base fee"} {
		if err := send(rpcError(-32000, m, "")); !errors.Is(err, ErrRejected) {
			t.Error(m, err)
		}
	}
	for _, a := range []string{rpcError(-32603, "internal error echo", ""), rpcError(-32005, "rate limited", "")} {
		if err := send(a); err == nil || errors.Is(err, ErrRejected) {
			t.Error(a, err)
		}
	}
	err := providerStub(t, nil).SendTransaction(ctx, tx) // HTTP 502
	clean(t, err)
	if err == nil || errors.Is(err, ErrRejected) {
		t.Fatal(err)
	}
}

func TestRPCEstimateRevert(t *testing.T) {
	estimate := func(answer string) (uint64, error) {
		n, err := providerStub(t, map[string]string{"eth_estimateGas": answer}).EstimateGas(ctx, ethereum.CallMsg{To: &vaultAddr})
		clean(t, err)
		return n, err
	}
	if n, err := estimate(`"result":"0x5208"`); err != nil || n != 21000 {
		t.Fatal(n, err)
	}
	badNonce := hexutil.Encode(crypto.Keccak256([]byte("BadNonce()"))[:4])
	_, err := estimate(rpcError(3, "execution reverted echo", badNonce))
	if !errors.Is(err, ErrReverted) || !strings.Contains(err.Error(), "BadNonce") {
		t.Fatal(err)
	}
	for _, a := range []string{rpcError(-32000, "execution reverted: echo", ""), rpcError(3, "echo", "0xzz")} {
		if _, err := estimate(a); !errors.Is(err, ErrReverted) {
			t.Error(err)
		}
	}
	if _, err := estimate(rpcError(-32005, "rate limited", "")); err == nil || errors.Is(err, ErrReverted) {
		t.Fatal(err)
	}
}

func TestRPCNoncePriceAndTransaction(t *testing.T) {
	// a type this go-ethereum does not know (0x04, EIP-7702) is still readable
	h := common.HexToHash("0x0abc")
	s := providerStub(t, map[string]string{
		"eth_getTransactionCount":  `"result":"0x11"`,
		"eth_gasPrice":             `"result":"0x12"`,
		"eth_getTransactionByHash": fmt.Sprintf(`"result":{"hash":%q,"type":"0x4","to":%q,"input":"0x010203"}`, h, vaultAddr),
	})
	if n, err := s.PendingNonceAt(ctx, user); err != nil || n != 17 {
		t.Fatal(n, err)
	}
	if p, err := s.SuggestGasPrice(ctx); err != nil || p.Int64() != 18 {
		t.Fatal(p, err)
	}
	c, err := s.(callSource).TransactionCall(ctx, h)
	if err != nil || c.To == nil || *c.To != vaultAddr || !bytes.Equal(c.Input, []byte{1, 2, 3}) {
		t.Fatal(c, err)
	}
	_, err = s.(callSource).TransactionCall(ctx, common.HexToHash("0x0def"))
	wantErr(t, err, ErrBadData)
	null := providerStub(t, map[string]string{"eth_getTransactionByHash": `"result":null`})
	_, err = null.(callSource).TransactionCall(ctx, h)
	wantErr(t, err, ethereum.NotFound)
}

// The submitter's key and any provider detail stay out of errors and printing.
func TestSubmitterPrintsNoSecret(t *testing.T) {
	e := submitEnv(t)
	secret := e.key.Private().D.Text(16)
	for _, s := range []string{fmt.Sprintf("%v", e.s), fmt.Sprintf("%+v", e.s), fmt.Sprintf("%#v", e.s), fmt.Sprintf("%x", e.s)} {
		if strings.Contains(s, secret) || strings.Contains(s, e.key.Private().D.String()) {
			t.Fatal("key printed")
		}
	}
}
