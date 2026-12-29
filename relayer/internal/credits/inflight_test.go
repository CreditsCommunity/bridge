package credits

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// chainStub is a stub that behaves like the node's inner ids: a transaction with a used id is rejected, the last id is
// the highest used and the history of the wallet holds them.
type chainStub struct {
	*stub

	cmu  sync.Mutex
	used map[int64]bool
	// hold keeps a transaction of these methods without an answer until release
	hold    map[string]bool
	release chan struct{}
	waiting int
}

func newChain(t *testing.T) *chainStub {
	t.Helper()
	c := &chainStub{stub: newStub(t), used: map[int64]bool{}, hold: map[string]bool{}, release: make(chan struct{})}
	t.Cleanup(c.open) // before the stub's: the handlers must end
	c.count = nil
	c.contracts = &api.TransactionsGetResult_{Status: ok()}
	c.balance = &api.WalletBalanceGetResult_{Status: ok(), Balance: &general.Amount{Integral: 1_000_000}}
	c.decide = func(tx *api.Transaction) *api.TransactionFlowResult_ {
		method := "transfer"
		if tx.SmartContract != nil {
			method = tx.SmartContract.Method
		}
		c.cmu.Lock()
		held, release := c.hold[method], c.release
		if held {
			c.waiting++
		}
		c.cmu.Unlock()
		if held {
			<-release
		}
		if !c.land(int64(tx.ID)) {
			return answer(1, "Failure: transaction is rejected by consensus")
		}
		return answer(0, "Success: ")
	}
	return c
}

func (c *chainStub) open() {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	select {
	case <-c.release:
	default:
		close(c.release)
	}
}

func (c *chainStub) holding() int {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return c.waiting
}

// land puts a transaction of the wallet with id in the chain; false: the id was used.
func (c *chainStub) land(id int64) bool {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	if c.used[id] {
		return false
	}
	c.used[id] = true
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	c.lastInnerID = max(c.lastInnerID, id)
	c.contracts.Transactions = append([]*api.SealedTransaction{walletRow(key.Public(), id)}, c.contracts.Transactions...)
	return true
}

// ids are the inner ids of the transactions handed to the node, in order.
func (c *chainStub) ids() (out []int64) {
	for _, tx := range c.sent() {
		out = append(out, int64(tx.ID))
	}
	return out
}

func testStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path, store.Identity{ChainID: 1, Registry: [32]byte{1}, NodeWallet: key.Public()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func storePath(t *testing.T) string { return filepath.Join(t.TempDir(), "db", "store.db") }

// wallet is a node with an allocator of max places over st (nil: in memory).
func wallet(t *testing.T, h *stub, max int, st IDStore, now func() time.Time) *Node {
	t.Helper()
	n := dial(h)
	if err := n.SetWallet(WalletOptions{MaxInFlight: max, Store: st, Now: now}); err != nil {
		t.Fatal(err)
	}
	return n
}

func call(method string) func(uint64) (*api.Transaction, error) {
	return func(id uint64) (*api.Transaction, error) {
		return NewCall(key, id, contract, method, nil, EncodeMaxFee(0.1), time.Now())
	}
}

func landed(t *testing.T, r SendResult, err error) {
	t.Helper()
	if err != nil || r.Code != 0 {
		t.Fatal(r, err)
	}
}

// eventually waits for cond.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited for", what)
		}
	}
}

func TestIDsAreStoredBeforeSending(t *testing.T) {
	h := newChain(t)
	st := testStore(t, storePath(t))
	n := wallet(t, h.stub, 8, st, nil)
	var recs []store.InFlight
	h.onFlow = func(int) { recs, _ = st.InFlight() }
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
	if len(recs) != 1 || recs[0].ID != 16 || recs[0].Method != "approve" || recs[0].Contract != contract ||
		recs[0].Hash == ([32]byte{}) || recs[0].Source != key.Public() {
		t.Fatalf("%+v", recs)
	}
}

func TestIDsAreMultiplesOf16(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.setLast(41)
	for range 3 {
		r, err := n.Send(ctx, key, call("approve"))
		landed(t, r, err)
	}
	if got := h.ids(); !slices.Equal(got, []int64{48, 64, 80}) {
		t.Fatal(got)
	}
	// and of those in flight together
	h.hold["slow"] = true
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = n.Send(ctx, key, call("slow"))
		}()
	}
	eventually(t, "eight in flight", func() bool { return h.holding() == 8 })
	got := h.ids()[3:]
	h.open()
	wg.Wait()
	slices.Sort(got)
	for i, id := range got {
		if id != 96+16*int64(i) {
			t.Fatal(got)
		}
	}
}

func TestResendKeepsIDAndContent(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.disconnectNext()
	h.setDecide(nil) // the first is lost on the way
	_, err := n.Send(ctx, key, call("approve"))
	wantUnknown(t, err)
	h.mu.Lock()
	h.answers = []*api.TransactionFlowResult_{answer(4, "Transaction in progress: ")}
	h.mu.Unlock()
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
	f := h.sent()
	if len(f) != 3 || f[0].ID != 16 || f[1].ID != 16 || f[2].ID != 16 ||
		string(f[0].Signature) != string(f[1].Signature) || string(f[0].Signature) != string(f[2].Signature) {
		t.Fatal(f)
	}
	// new content of the same subject keeps the id while the first may still land
	h.disconnectNext()
	subject := WithSubject(ctx, "Mint|7|mint")
	_, err = n.Send(subject, key, call("first"))
	wantUnknown(t, err)
	r, err = n.Send(subject, key, call("second"))
	landed(t, r, err)
	f = h.sent()[3:]
	if len(f) != 2 || f[0].ID != f[1].ID {
		t.Fatal(f)
	}
}

func TestRestartDoesNotReuseAnIDInFlight(t *testing.T) {
	h := newChain(t)
	path := storePath(t)
	st := testStore(t, path)
	n := wallet(t, h.stub, 8, st, nil)
	h.hold["slow"] = true
	c, cancel := context.WithCancel(ctx)
	done := make(chan error)
	go func() { _, err := n.Send(c, key, call("slow")); done <- err }()
	eventually(t, "the call in flight", func() bool { return h.holding() == 1 })
	cancel() // the process ends with the call unanswered
	wantUnknown(t, <-done)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	n = wallet(t, h.stub, 8, testStore(t, path), nil)
	r, err := n.Send(ctx, key, call("other"))
	landed(t, r, err)
	if got := h.ids(); !slices.Equal(got, []int64{16, 32}) {
		t.Fatal(got)
	}
}

func TestAWalletSendingMeanwhileDoesNotCollide(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.hold["slow"] = true
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := n.Send(ctx, key, call("slow"))
			if err != nil || r.Code != 0 {
				t.Error(i, r, err)
			}
		}()
	}
	eventually(t, "eight in flight", func() bool { return h.holding() == 8 })
	// a wallet program takes the chain's last id plus one, again and again
	for range 14 {
		h.mu.Lock()
		next := h.lastInnerID + 1
		h.mu.Unlock()
		if !h.land(next) {
			t.Fatal("the wallet collided at", next)
		}
	}
	h.open()
	wg.Wait()
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
}

func TestUnknownOutcomeReadsTheChainFirst(t *testing.T) {
	for _, itLanded := range []bool{true, false} {
		h := newChain(t)
		n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
		inner := h.decider()
		h.setDecide(nil)
		h.disconnectNext()
		_, err := n.Send(ctx, key, call("approve"))
		wantUnknown(t, err)
		h.setDecide(inner)
		if itLanded {
			h.land(16)
		}
		h.land(40) // other sends moved the chain's last id past it
		before := h.countCalls("TransactionsGet")
		r, err := n.Send(ctx, key, call("approve"))
		landed(t, r, err)
		if h.countCalls("TransactionsGet") == before {
			t.Fatal("the chain was not read")
		}
		want := int64(16)
		if itLanded {
			want = 48
		}
		if got := h.ids(); got[len(got)-1] != want {
			t.Fatal(itLanded, got)
		}
	}
	// nothing is sent while the chain cannot be read
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.disconnectNext()
	_, err := n.Send(ctx, key, call("approve"))
	wantUnknown(t, err)
	h.land(40)
	h.mu.Lock()
	h.contracts = &api.TransactionsGetResult_{Status: &general.APIResponse{Code: 1}}
	h.mu.Unlock()
	sent := len(h.sent())
	if _, err := n.Send(ctx, key, call("approve")); err == nil || len(h.sent()) != sent {
		t.Fatal(err)
	}
}

// places fills n places of nd with calls that get no answer until h.open.
func places(t *testing.T, h *chainStub, nd *Node, n int) *sync.WaitGroup {
	t.Helper()
	h.hold["slow"] = true
	wg := &sync.WaitGroup{}
	before := h.holding()
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = nd.Send(ctx, key, call("slow"))
		}()
	}
	eventually(t, "the places to be taken", func() bool { return h.holding() == before+n })
	return wg
}

func TestPauseHasItsPlace(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	wg := places(t, h, n, 8)
	c, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := n.Send(c, key, call("approve")); !errors.Is(err, context.DeadlineExceeded) || len(h.sent()) != 8 {
		t.Fatal("a ninth call went out:", err)
	}
	within(t, func() {
		r, err := n.Send(Urgent(ctx), key, call("pause"))
		if err != nil || r.Code != 0 {
			t.Error(r, err)
		}
	})
	h.open()
	wg.Wait()
}

func TestBalanceBoundsTheCallsInFlight(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	// 4.5 max fees: two calls and the two places of Token's pause
	fee := decodeFee(EncodeMaxFee(0.1))
	h.balance = &api.WalletBalanceGetResult_{Status: ok(),
		Balance: &general.Amount{Fraction: int64(4.5 * fee * 1e18)}}
	wg := places(t, h, n, 2)
	done := make(chan error, 1)
	go func() { _, err := n.Send(ctx, key, call("third")); done <- err }()
	time.Sleep(100 * time.Millisecond)
	if len(h.sent()) != 2 {
		t.Fatal("sent beyond the balance:", len(h.sent()))
	}
	// the pause is covered
	r, err := n.Send(Urgent(ctx), key, call("pause"))
	landed(t, r, err)
	h.open()
	wg.Wait()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// with nothing in flight the node decides
	h.setBalance(&general.Amount{})
	r, err = n.Send(ctx, key, call("approve"))
	landed(t, r, err)
}

type clockAt struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockAt) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clockAt) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *clockAt { return &clockAt{t: time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)} }

func TestHoldWaitsForTheCallsInFlight(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	wg := places(t, h, n, 2)
	type got struct {
		until   time.Time
		unknown []store.InFlight
		err     error
	}
	held := make(chan got, 1)
	go func() {
		until, unknown, err := n.Holder(key.Public()).Hold(ctx, 30*time.Minute)
		held <- got{until, unknown, err}
	}()
	select {
	case g := <-held:
		t.Fatal("the wallet was given while calls were in flight", g)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := n.Send(ctx, key, call("approve")); !errors.Is(err, ErrHeld) {
		t.Fatal("a new send during the hold:", err)
	}
	h.open()
	wg.Wait()
	g := <-held
	if g.err != nil || len(g.unknown) != 0 || time.Until(g.until) < 29*time.Minute {
		t.Fatal(g)
	}
	// an outcome that stays unknown is named, and the hold stands
	if err := n.Holder(key.Public()).Release(); err != nil {
		t.Fatal(err)
	}
	h.setDecide(nil)
	h.disconnectNext()
	_, err := n.Send(ctx, key, call("approveUnpause"))
	wantUnknown(t, err)
	_, unknown, err := n.Holder(key.Public()).Hold(ctx, time.Minute)
	if err != nil || len(unknown) != 1 || unknown[0].Method != "approveUnpause" {
		t.Fatal(unknown, err)
	}
	if _, on := n.Holder(key.Public()).Held(); !on {
		t.Fatal("no hold")
	}
}

func TestHoldStopsOnlyTheNodeWallet(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	if _, _, err := n.Holder(key.Public()).Hold(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Send(ctx, key, call("approve")); !errors.Is(err, ErrHeld) || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	if _, _, err := n.ReadSigned(ctx, key, contract, "getTime", EncodeMaxFee(0.1)); !errors.Is(err, ErrHeld) {
		t.Fatal(err)
	}
	if len(h.sent()) != 0 {
		t.Fatal(h.sent())
	}
	// a getter is not sent: it goes on
	h.setDecide(func(*api.Transaction) *api.TransactionFlowResult_ { return value(VLong(5)) })
	if v, err := n.Read(ctx, key.Public(), contract, "get"); err != nil || *v.VLong != 5 {
		t.Fatal(v, err)
	}
}

func TestPauseIsSentDuringAHoldWithADistantID(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.setLast(41)
	if _, _, err := n.Holder(key.Public()).Hold(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	r, err := n.Send(Urgent(ctx), key, call("pause"))
	landed(t, r, err)
	if got := h.ids(); !slices.Equal(got, []int64{112}) {
		t.Fatal(got)
	}
}

func TestHoldEndsByItselfAndAfterARestart(t *testing.T) {
	h := newChain(t)
	path, clock := storePath(t), newClock()
	st := testStore(t, path)
	n := wallet(t, h.stub, 8, st, clock.now)
	until, _, err := n.Holder(key.Public()).Hold(ctx, 30*time.Minute)
	if err != nil || !until.Equal(clock.now().Add(30*time.Minute)) {
		t.Fatal(until, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	n = wallet(t, h.stub, 8, testStore(t, path), clock.now)
	if got, on := n.Holder(key.Public()).Held(); !on || !got.Equal(until) {
		t.Fatal(got, on)
	}
	if _, err := n.Send(ctx, key, call("approve")); !errors.Is(err, ErrHeld) {
		t.Fatal(err)
	}
	clock.advance(31 * time.Minute)
	if _, on := n.Holder(key.Public()).Held(); on {
		t.Fatal("still held")
	}
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
}

func TestAfterAHoldTheOperatorsIDsAreSkipped(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
	if _, _, err := n.Holder(key.Public()).Hold(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	for id := int64(17); id <= 200; id++ {
		h.land(id)
	}
	if err := n.Holder(key.Public()).Release(); err != nil {
		t.Fatal(err)
	}
	r, err = n.Send(ctx, key, call("approve"))
	landed(t, r, err)
	if got := h.ids(); got[len(got)-1] != 208 {
		t.Fatal(got)
	}
}

func TestHoldIsBoundedToFourHours(t *testing.T) {
	h := newChain(t)
	clock := newClock()
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), clock.now)
	w := n.Holder(key.Public())
	for _, d := range []time.Duration{4*time.Hour + time.Second, 0, -time.Minute} {
		if _, _, err := w.Hold(ctx, d); err == nil {
			t.Fatal("held for", d)
		}
		if _, on := w.Held(); on {
			t.Fatal("held after a refused", d)
		}
	}
	if _, _, err := w.Hold(ctx, 4*time.Hour); err != nil {
		t.Fatal(err)
	}
	clock.advance(time.Hour)
	// a second hold replaces the end
	until, _, err := w.Hold(ctx, time.Hour)
	if err != nil || !until.Equal(clock.now().Add(time.Hour)) {
		t.Fatal(until, err)
	}
	// a store that was tampered with or a clock set back holds no longer than four hours from now
	clock.advance(-24 * time.Hour)
	if got, _ := w.Held(); got.After(clock.now().Add(4 * time.Hour)) {
		t.Fatal(got)
	}
}

// walletRow is a row of a wallet's history: its transaction with id.
func walletRow(wallet [32]byte, id int64) *api.SealedTransaction {
	zero := &general.Amount{}
	return &api.SealedTransaction{ID: &api.TransactionId{PoolSeq: 1}, Trxn: &api.Transaction{ID: api.TransactionInnerId(id),
		Source: wallet[:], Target: contract[:], Amount: zero, Balance: zero, Fee: &api.AmountCommission{},
		TimeCreation: api.Time(time.Now().UnixMilli())}}
}

func (c *chainStub) setDecide(f func(*api.Transaction) *api.TransactionFlowResult_) {
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	c.decide = f
}

// decider is the decide in force.
func (c *chainStub) decider() func(*api.Transaction) *api.TransactionFlowResult_ {
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	return c.decide
}

func (c *chainStub) disconnectNext() {
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	c.failNextFlowWithDisconnect = true
}

func (c *chainStub) setBalance(a *general.Amount) {
	c.stub.mu.Lock()
	defer c.stub.mu.Unlock()
	c.balance = &api.WalletBalanceGetResult_{Status: ok(), Balance: a}
}
