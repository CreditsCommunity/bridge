package evm

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// A pause goes out on one lane per source: nothing one source answers changes
// what another source is offered by its own lane.

// txPool is a mempool: one transaction per nonce, replaced for a tenth more.
type txPool struct {
	mu              sync.Mutex
	held            map[uint64]*types.Transaction
	mined           uint64
	balance, feeCap *big.Int // nil: no limit
}

func newTxPool(sources ...*vaultSource) *txPool {
	p := &txPool{held: map[uint64]*types.Transaction{}, mined: 7}
	for _, s := range sources {
		s.sendFn = p.send
	}
	return p
}

func (p *txPool) send(tx *types.Transaction) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cost := new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas()))
	old := p.held[tx.Nonce()]
	switch {
	case old != nil && old.Hash() == tx.Hash():
		return nil
	case tx.Nonce() < p.mined:
		return ErrNonceTooLow
	case p.feeCap != nil && cost.Cmp(p.feeCap) > 0:
		return fmt.Errorf("%w: exceeds the configured cap", ErrRejected)
	case p.balance != nil && cost.Cmp(p.balance) > 0:
		return ErrInsufficientFunds
	case old != nil && tx.GasPrice().Cmp(raisedPrice(old.GasPrice())) < 0:
		return ErrUnderpriced
	}
	p.held[tx.Nonce()] = tx
	return nil
}

// is checks what the pool holds at nonce 7, and that it holds nothing else.
func (p *txPool) is(t *testing.T, price int64, gas uint64) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	tx := p.held[7]
	if len(p.held) != 1 || tx == nil || tx.GasPrice().Cmp(gwei(price)) != 0 || tx.Gas() != gas {
		for n, tx := range p.held {
			t.Log(n, tx.GasPrice(), tx.Gas())
		}
		t.Fatal("pool: want", price, "gwei", gas, "gas at nonce 7")
	}
}

func drops(*types.Transaction) error { return nil }

func pol(tenths int64) *big.Int { return new(big.Int).Mul(big.NewInt(tenths), big.NewInt(1e17)) }

// N-1: a source that takes everything, drops it and changes its price.
func TestLaneHostileSourceCannotKeepANonce(t *testing.T) {
	e := newPendingEnv(t)
	honest := newTxPool(e.b)
	honest.balance = pol(5)
	e.a.sendFn = drops
	e.a.price, e.b.price = big.NewInt(0), gwei(100)
	e.submit(t, pauseUpdate)
	honest.is(t, 120, minPauseGas)
	e.a.price = maxPauseGasPrice // more than the account covers
	for range 6 {
		*e.now = e.now.Add(time.Hour)
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
			t.Fatal(err)
		}
	}
	p := honest.held[7]
	if len(honest.held) != 1 || p.GasPrice().Cmp(gwei(300)) <= 0 {
		t.Fatal("the stuck pause was not replaced", len(honest.held), p.GasPrice())
	}
}

// N-2: neither another source's estimate nor the fee cap of an RPC keeps a
// pause out.
func TestLaneFeeCapOfOnePOL(t *testing.T) {
	e := newPendingEnv(t)
	honest := newTxPool(e.b)
	honest.feeCap = pol(10)
	e.a.sendFn, e.a.gas = drops, 3_400_000
	e.price(gwei(300))
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	honest.is(t, 360, minPauseGas)
}

func TestLaneHangingSource(t *testing.T) {
	for _, hangs := range []string{"price", "latest", "send"} {
		e := newPendingEnv(t)
		e.s.(*submitter).timeout = 200 * time.Millisecond
		e.a.hang = hangs
		var reached time.Duration
		start := time.Now()
		var once sync.Once
		e.b.sendFn = func(*types.Transaction) error {
			once.Do(func() { reached = time.Since(start) })
			return nil
		}
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
			t.Fatal(hangs, err)
		}
		if reached > 100*time.Millisecond || time.Since(start) > 2*time.Second {
			t.Fatal(hangs, reached, time.Since(start))
		}
	}
}

func TestLaneAlwaysUnderpriced(t *testing.T) {
	e := newPendingEnv(t)
	honest := newTxPool(e.b)
	e.a.sendFn = func(*types.Transaction) error { return ErrUnderpriced }
	for range 3 {
		e.a.sent = nil
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
			t.Fatal(err)
		}
		// its own climb to the cap
		last := gwei(0)
		for _, tx := range e.a.sent {
			if tx.GasPrice().Cmp(maxPauseGasPrice) > 0 {
				t.Fatal(tx.GasPrice())
			}
			if tx.GasPrice().Cmp(last) > 0 {
				last = tx.GasPrice()
			}
		}
		if len(e.a.sent) > 10 || last.Cmp(maxPauseGasPrice) != 0 {
			t.Fatal(len(e.a.sent), last)
		}
		honest.is(t, 60, minPauseGas)
		*e.now = e.now.Add(10 * time.Second)
	}
}

func TestLaneWrongNonce(t *testing.T) {
	for _, wrong := range []uint64{0, lie} {
		e := newPendingEnv(t)
		honest := newTxPool(e.b)
		e.a.sendFn, e.a.latest = drops, wrong
		for range 3 {
			if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
				t.Fatal(wrong, err)
			}
			if tx := honest.held[7]; tx == nil || tx.GasPrice().Cmp(gwei(60)) != 0 {
				t.Fatal(wrong, tx)
			}
		}
	}
}

// A nonce the source calls used is read again, once.
func TestLaneNonceTooLowReadsAgain(t *testing.T) {
	e := newPendingEnv(t)
	for _, s := range []*vaultSource{e.a, e.b} {
		p := newTxPool(s)
		p.mined = 9
		s.sendFn = func(tx *types.Transaction) error {
			s.latest = 9 // only this lane's goroutine reads it
			return p.send(tx)
		}
	}
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	// and a source that goes on saying it is asked no more
	e = newPendingEnv(t)
	e.a.sendErr, e.b.sendErr = ErrNonceTooLow, ErrNonceTooLow
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrNonceTooLow)
	if len(e.a.sent) != 1 || len(e.b.sent) != 1 {
		t.Fatal(len(e.a.sent), len(e.b.sent))
	}
}

func TestLaneSourcesDisagreeOnEverything(t *testing.T) {
	e := newPendingEnv(t)
	a, b := newTxPool(e.a), newTxPool(e.b)
	a.mined = 9
	e.a.latest, e.a.price = 9, gwei(500)
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	// each source has what its own lane signed, and nothing else
	if tx := a.held[9]; tx == nil || tx.GasPrice().Cmp(gwei(600)) != 0 || tx.Gas() != minPauseGas {
		t.Fatal(a.held)
	}
	if tx := b.held[7]; tx == nil || tx.GasPrice().Cmp(gwei(60)) != 0 || tx.Gas() != minPauseGas {
		t.Fatal(b.held)
	}
}

func TestLaneNoFunds(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b).balance = big.NewInt(0)
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrInsufficientFunds)
	if errors.Is(err, ErrSendUnknown) || len(e.a.sent) != 1 || len(e.b.sent) != 1 {
		t.Fatal(err, len(e.a.sent), len(e.b.sent))
	}
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Sources share one mempool and differ a little: repeated calls do not climb.
func TestLaneRepeatedCallsDoNotClimb(t *testing.T) {
	e := newPendingEnv(t)
	p := newTxPool(e.a, e.b)
	e.a.price, e.b.price = gwei(50), gwei(52)
	var after *big.Int
	for i := range 5 {
		_, err := e.s.Submit(ctx, pauseUpdate)
		if i == 0 {
			if err != nil {
				t.Fatal(err)
			}
			after = p.held[7].GasPrice()
		}
		*e.now = e.now.Add(5 * time.Second)
	}
	if p.held[7].GasPrice().Cmp(after) != 0 || after.Cmp(gwei(250)) > 0 {
		t.Fatal(after, p.held[7].GasPrice())
	}
}

// Stuck past the wait, it is replaced, until the cap leaves no room for the
// tenth a pool asks; then the same bytes are offered.
func TestLaneStuckIsReplaced(t *testing.T) {
	e := newPendingEnv(t)
	p := newTxPool(e.a, e.b)
	e.submit(t, pauseUpdate)
	last := p.held[7]
	for range 30 {
		*e.now = e.now.Add(pauseReplaceAfter)
		e.submit(t, pauseUpdate)
		tx := p.held[7]
		if raisedPrice(last.GasPrice()).Cmp(maxPauseGasPrice) <= 0 {
			raised(t, last, tx)
		} else if tx.Hash() != last.Hash() {
			t.Fatal("signed anew", tx.GasPrice())
		}
		last = tx
	}
	if raisedPrice(last.GasPrice()).Cmp(maxPauseGasPrice) <= 0 {
		t.Fatal(last.GasPrice())
	}
}

// Another pause takes over the nonce of a pending one; the same message signed
// by another is another pause.
func TestLaneAnotherSignerIsAnotherPause(t *testing.T) {
	e := newPendingEnv(t)
	p := newTxPool(e.a, e.b)
	first := e.submit(t, pauseUpdate)
	second := e.submit(t, otherSigner(pauseUpdate))
	raised(t, first, second)
	if p.held[7].Hash() != second.Hash() {
		t.Fatal("not held")
	}
}

func TestLaneConcurrentCalls(t *testing.T) {
	e := newPendingEnv(t)
	p := newTxPool(e.a, e.b)
	var calls sync.WaitGroup
	for i := range 8 {
		calls.Add(1)
		go func() {
			defer calls.Done()
			u := pauseUpdate
			if i%2 == 1 {
				u = otherPause(2, t0+600)
			}
			e.s.Submit(ctx, u)
		}()
	}
	calls.Wait()
	got, _ := e.s.(*submitter).log.Load()
	if len(got) != 1 || got[0].Nonce != 7 {
		t.Fatalf("%+v", got)
	}
	// whatever the pool holds is in the record
	for _, h := range got[0].Hashes {
		if h == p.held[7].Hash() {
			return
		}
	}
	t.Fatal("held but not recorded")
}

func TestLaneCancelledInTheMiddle(t *testing.T) {
	// during a send: it may be on its way
	e := newPendingEnv(t)
	cancelled, cancel := context.WithCancel(ctx)
	release := make(chan struct{})
	defer close(release)
	var arrived sync.WaitGroup
	arrived.Add(2)
	for _, s := range []*vaultSource{e.a, e.b} {
		s.sendFn = func(*types.Transaction) error {
			arrived.Done()
			<-release // deaf to the context
			return nil
		}
	}
	go func() { arrived.Wait(); cancel() }()
	hash, err := e.s.Submit(cancelled, pauseUpdate)
	var unknown *SendUnknownError
	if !errors.As(err, &unknown) || unknown.Hash != hash || hash != e.a.sent[0].Hash() {
		t.Fatal(err)
	}
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 1 {
		t.Fatal(got)
	}
	// before anything was signed: nothing is sent, nothing recorded
	e = newPendingEnv(t)
	cancelled, cancel = context.WithCancel(ctx)
	e.a.hang, e.b.hang = "price", "price"
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err = e.s.Submit(cancelled, pauseUpdate)
	wantErr(t, err, context.Canceled)
	e.nothingSent(t)
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 0 || time.Since(start) > time.Second {
		t.Fatal(got, time.Since(start))
	}
}

// otherSigner is the message of u signed by the next key.
func otherSigner(u SignedUpdate) SignedUpdate {
	return signed(u.Kind, u.Message, signerKeys(2)[1:])
}

// ---------------------------------------------------------------- the gas limit

// allGas checks the limit of everything the sources were offered.
func (e pendingEnv) allGas(t *testing.T, gas uint64) {
	t.Helper()
	all := append(slices.Clone(e.a.sent), e.b.sent...)
	if len(all) == 0 {
		t.Fatal("nothing sent")
	}
	for _, tx := range all {
		if tx.Gas() != gas {
			t.Fatal("limit", tx.Gas(), "want", gas)
		}
	}
}

// P-1: a source with a low estimate and a high price, sharing the mempool. No
// estimate counts, so no copy of its displaces a good one with a small one.
func TestLaneNoSmallCopyWhileAChangeIsPending(t *testing.T) {
	for _, state := range []struct {
		at  uint64
		gas uint64
	}{{t0 - 60, maxPauseGas}, {0, minPauseGas}} {
		e := newPendingEnv(t)
		e.pendingWhitelist(t, state.at)
		p := newTxPool(e.a, e.b)
		e.a.gas, e.b.gas = 200_000, 2_800_000
		e.a.price = gwei(500)
		e.submit(t, pauseUpdate)
		// the price may be any: every copy has the limit, so every one is good
		if tx := p.held[7]; len(p.held) != 1 || tx.Gas() != state.gas || tx.GasPrice().Cmp(gwei(600)) < 0 {
			t.Fatal(tx.Gas(), tx.GasPrice())
		}
		e.allGas(t, state.gas)
		if len(e.a.estimates)+len(e.b.estimates) != 0 {
			t.Fatal("asked for an estimate")
		}
	}
}

// A source that says "insufficient funds" gets no smaller copy either.
func TestLaneInsufficientFundsTakesNoSmallerCopy(t *testing.T) {
	e := newPendingEnv(t)
	e.pendingWhitelist(t, t0)
	p := newTxPool(e.b)
	e.a.sendFn = func(*types.Transaction) error { return ErrInsufficientFunds }
	e.a.price = gwei(500)
	lanes, _, err := e.s.(PauseSubmitter).SubmitPause(ctx, pauseUpdate)
	if err != nil || lanes[0].Gas != maxPauseGas || lanes[1].Gas != maxPauseGas {
		t.Fatal(err, lanes)
	}
	wantErr(t, lanes[0].Err, ErrInsufficientFunds)
	p.is(t, 60, maxPauseGas)
	e.allGas(t, maxPauseGas)
}

func TestLaneStateUnknown(t *testing.T) {
	// never read
	e := newPendingEnv(t)
	s, err := NewSubmitter([]Source{e.a, e.b}, testChainID, vaultAddr, e.key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	e.allGas(t, maxPauseGas)
	// read only by sources that disagree: still unknown
	e.a.set("pendingWhitelist", []common.Address{}, uint64(0))
	e.b.set("pendingWhitelist", []common.Address{}, uint64(1))
	full, err := s.(PauseSubmitter).RefreshPauseState(ctx)
	wantErr(t, err, ErrDisagree)
	if !full {
		t.Fatal("not full")
	}
}

func TestLaneStateChangesBetweenCalls(t *testing.T) {
	e := newPendingEnv(t)
	p := newTxPool(e.a, e.b)
	e.submit(t, pauseUpdate)
	p.is(t, 60, minPauseGas)
	// a change that matures within two hours: signed anew at once, not the
	// small bytes again
	e.pendingWhitelist(t, t0+3600)
	e.submit(t, pauseUpdate)
	p.is(t, 72, maxPauseGas)
	// applied: the large copy is still a good one and is offered again
	e.pendingWhitelist(t, 0)
	e.submit(t, pauseUpdate)
	p.is(t, 72, maxPauseGas)
}

// The last answer holds as long as nothing it does not show can have matured:
// a change is scheduled 7 days ahead.
func TestLaneStaleState(t *testing.T) {
	const week = 7 * 24 * 3600
	read := uint64(t0 + 300) // the time of the block the fakes call finalized
	for name, c := range map[string]struct {
		at       uint64 // of the pending whitelist
		now      uint64
		deadline uint64
		gas      uint64
	}{
		"matures later":              {t0 + 3*3600, t0, t0, minPauseGas},
		"and now soon":               {t0 + 3*3600, t0 + 3600, t0, maxPauseGas},
		"before the deadline":        {t0 + 3*3600, t0, t0 + 4*3600, maxPauseGas},
		"old answer":                 {0, read + week - 2*3600 - 1, t0, minPauseGas},
		"too old":                    {0, read + week - 2*3600, t0, maxPauseGas},
		"deadline past what is read": {0, t0, read + week, maxPauseGas},
	} {
		e := newPendingEnv(t)
		e.pendingWhitelist(t, c.at)
		*e.now = time.Unix(int64(c.now), 0)
		e.submit(t, otherPause(1, c.deadline))
		if got := e.a.sent[0].Gas(); got != c.gas {
			t.Fatal(name, got)
		}
	}
	// a source that lags does not take the answer back to an older block
	e := newPendingEnv(t)
	e.pendingWhitelist(t, t0)
	e.a.finalized, e.b.finalized = 50, 50
	e.pendingWhitelist(t, 0)
	e.submit(t, pauseUpdate)
	e.allGas(t, maxPauseGas)
}

// p-1: two lanes refused over a pending update of another kind leave its record.
func TestLaneRefusedPausesKeepTheRecordUnder(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, capUpdate)
	e.a.price = gwei(80) // the lanes sign different transactions
	signed := make(chan struct{})
	var once sync.Once
	refuse := func(release bool) func(*types.Transaction) error {
		return func(*types.Transaction) error {
			if release {
				<-signed
			} else {
				once.Do(func() { time.AfterFunc(50*time.Millisecond, func() { close(signed) }) })
			}
			return ErrInsufficientFunds
		}
	}
	// whichever signs first and whichever is refused first
	for i := range 20 {
		order := [2]bool{i%2 == 0, i%2 == 1}
		signed, once = make(chan struct{}), sync.Once{}
		e.a.sendFn, e.b.sendFn = refuse(order[0]), refuse(order[1])
		_, err := e.s.Submit(ctx, pauseUpdate)
		wantErr(t, err, ErrInsufficientFunds)
		got, _ := e.s.(*submitter).log.Load()
		if len(got) != 1 || got[0].Kind != "cap" || got[0].Tx.Hash() != first.Hash() || len(got[0].Hashes) != 1 {
			t.Fatalf("%+v", got)
		}
	}
}

// p-3: identical bytes stay recorded while any lane is still sending them.
func TestLaneIdenticalBytesInFlightStayRecorded(t *testing.T) {
	e := newPendingEnv(t)
	release := make(chan struct{})
	refused := make(chan struct{})
	e.a.sendFn = func(*types.Transaction) error { close(refused); return ErrInsufficientFunds }
	e.b.sendFn = func(*types.Transaction) error { <-release; return ErrInsufficientFunds }
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.s.Submit(ctx, pauseUpdate)
	}()
	<-refused
	time.Sleep(100 * time.Millisecond) // lane 1 is through
	got, _ := e.s.(*submitter).log.Load()
	close(release)
	<-done
	if len(got) != 1 {
		t.Fatal("dropped while in flight")
	}
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}
