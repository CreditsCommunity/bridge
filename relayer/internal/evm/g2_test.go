package evm

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// Gate G2: no single source may stop a pause, block later updates, or make the
// relayer believe something was sent.

var (
	errDown = errors.New("down")
	lie     = uint64(1_000_000)
)

func sentNonces(s *vaultSource) (out []uint64) {
	for _, tx := range s.sent {
		out = append(out, tx.Nonce())
	}
	return out
}

func otherPause(nonce, deadline uint64) SignedUpdate {
	return signed("pause", eip712.Pause{Nonce: nonce, Deadline: deadline}, signerKeys(1))
}

// ---------------------------------------------------------------- I-1

func TestG2EverySourceGetsTheTransaction(t *testing.T) {
	// source 1 says yes and drops it, four times over
	e := newPendingEnv(t)
	for i := range 4 {
		hash, err := e.s.Submit(ctx, pauseUpdate)
		if err != nil || len(e.b.sent) != i+1 || e.b.sent[i].Hash() != hash {
			t.Fatal(i, err, len(e.a.sent), len(e.b.sent))
		}
		*e.now = e.now.Add(10 * time.Second)
	}
}

func TestG2OneSourceDownTheOtherSlow(t *testing.T) {
	for _, u := range []SignedUpdate{pauseUpdate, capUpdate} {
		e := newPendingEnv(t)
		e.s.(*submitter).timeout = 200 * time.Millisecond
		// source 1 never answers anything
		for _, m := range []string{"estimate", "price", "latest", "nonce", "send", "finalized"} {
			if m == "send" {
				e.a.hang = m
			} else {
				e.a.err[m] = errDown
			}
		}
		e.b.sendFn = func(*types.Transaction) error { time.Sleep(50 * time.Millisecond); return nil }
		start := time.Now()
		hash, err := e.s.Submit(ctx, u)
		if err != nil || len(e.b.sent) != 1 || e.b.sent[0].Hash() != hash || time.Since(start) > 2*time.Second {
			t.Fatal(u.Kind, err, len(e.b.sent), time.Since(start))
		}
		// and when the slow one fails too, the outcome is unknown
		e.b.sendFn, e.b.sendErr = nil, errDown
		*e.now = e.now.Add(time.Hour)
		_, err = e.s.Submit(ctx, u)
		wantErr(t, err, ErrSendUnknown)
	}
}

func TestG2SourcesWithDifferentErrors(t *testing.T) {
	// a source that fails to answer and one that reverts: the revert is told
	for _, u := range []SignedUpdate{pauseUpdate, capUpdate} {
		e := newPendingEnv(t)
		e.a.err["estimate"] = errDown
		e.b.estErr = ErrReverted
		_, err := e.s.Submit(ctx, u)
		wantErr(t, err, ErrReverted)
		e.nothingSent(t)
	}
	// two sources down for different reasons: both are told
	e := newPendingEnv(t)
	other := errors.New("timed out")
	e.a.err["estimate"], e.b.err["estimate"] = errDown, other
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, errDown)
	wantErr(t, err, other)
	// one refuses the send, one does not answer: unknown
	e = newPendingEnv(t)
	e.a.sendErr, e.b.sendErr = fmt.Errorf("%w: invalid sender", ErrRejected), errDown
	_, err = e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrSendUnknown)
	if len(e.a.sent) != 1 || len(e.b.sent) != 1 {
		t.Fatal(len(e.a.sent), len(e.b.sent))
	}
	// one refuses, one takes it: sent
	e = newPendingEnv(t)
	e.a.sendErr = fmt.Errorf("%w: invalid sender", ErrRejected)
	e.b.err["estimate"] = errDown
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || len(e.b.sent) != 1 {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------- I-2

func TestG2HighMinedNonceIsNotBelieved(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	final := uint64(7) // the finalized block is agreed, the latest one lied about
	e.a.final, e.b.final = &final, &final
	e.b.latest = lie
	pause := e.submit(t, pauseUpdate)
	raised(t, first, pause)
	if err := e.s.(NonceAlarmer).NonceAlarm(); !errors.Is(err, ErrDisagree) {
		t.Fatal("no alarm", err)
	}
	// the records of live transactions are kept
	log := e.s.(*submitter).log
	if got, _ := log.Load(); len(got) != 1 || got[0].Nonce != 7 || len(got[0].Hashes) != 2 {
		t.Fatal(got)
	}
	e.b.latest = e.a.latest
	e.submit(t, blockUpdate)
	if err := e.s.(NonceAlarmer).NonceAlarm(); err != nil {
		t.Fatal("alarm stays", err)
	}
}

func TestG2HighPendingNonceIsNotBelieved(t *testing.T) {
	e := newPendingEnv(t)
	e.b.nonce = lie
	first := e.submit(t, capUpdate)
	e.b.nonce = 7
	e.inFlight(1)
	second := e.submit(t, blockUpdate)
	if first.Nonce() != 7 || second.Nonce() != 8 {
		t.Fatal(first.Nonce(), second.Nonce())
	}
}

// A lie small enough to be believed leaves a hole only while it lasts.
func TestG2SmallLieHeals(t *testing.T) {
	e := newPendingEnv(t)
	e.b.nonce = 12
	if tx := e.submit(t, capUpdate); tx.Nonce() != 12 {
		t.Fatal(tx.Nonce())
	}
	e.b.nonce = 7
	if tx := e.submit(t, capUpdate); tx.Nonce() != 7 {
		t.Fatal("the hole stays", tx.Nonce())
	}
}

func TestG2LieAtTheFinalizedBlock(t *testing.T) {
	for _, wrong := range []uint64{lie, 0} {
		e := newPendingEnv(t)
		e.b.final, e.b.latest, e.b.nonce = &wrong, wrong, wrong
		// a pause goes at every nonce a source gives, the true one among them
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || !slices.Contains(sentNonces(e.a), 7) {
			t.Fatal(wrong, err, sentNonces(e.a))
		}
		// nothing else is signed while the sources disagree
		before := len(e.a.sent)
		_, err := e.s.Submit(ctx, capUpdate)
		wantErr(t, err, ErrDisagree)
		if len(e.a.sent) != before {
			t.Fatal("sent")
		}
		// honest again: the record of the lie does not remain in the way
		e.b.final, e.b.latest, e.b.nonce = nil, 7, 7
		if tx := e.submit(t, capUpdate); tx.Nonce() != 8 {
			t.Fatal(wrong, tx.Nonce())
		}
		got, _ := e.s.(*submitter).log.Load()
		if len(got) != 2 || got[0].Nonce != 7 || got[1].Nonce != 8 {
			t.Fatal(wrong, got)
		}
	}
}

func TestG2RecordsForgottenOnlyWhenFinalized(t *testing.T) {
	e := newPendingEnv(t)
	e.submit(t, capUpdate)
	final := uint64(7)
	e.a.final, e.b.final = &final, &final
	e.a.latest, e.a.nonce, e.b.latest, e.b.nonce = 8, 8, 8, 8 // mined, not finalized
	e.submit(t, blockUpdate)
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 2 {
		t.Fatal(got)
	}
	final = 8
	e.inFlight(1)
	e.submit(t, pauseUpdate)
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 1 || got[0].Nonce != 8 {
		t.Fatal(got)
	}
}

// ---------------------------------------------------------------- I-3

func TestG2AtTheCapTheSameBytesAreOfferedAgain(t *testing.T) {
	for _, c := range []struct {
		u     SignedUpdate
		asked int64
	}{{pauseUpdate, 1700}, {capUpdate, 417}} {
		e := newPendingEnv(t)
		e.price(gwei(c.asked))
		first := e.submit(t, c.u)
		e.price(gwei(100)) // the pools dropped it, the price is back
		for range 2 {
			*e.now = e.now.Add(replaceAfter)
			if again := e.submit(t, c.u); again.Hash() != first.Hash() {
				t.Fatal(c.u.Kind, again.GasPrice())
			}
		}
		// also while the network asks more than the cap
		e.price(gwei(5000))
		if again := e.submit(t, c.u); again.Hash() != first.Hash() {
			t.Fatal(c.u.Kind)
		}
	}
}

func TestG2AnotherPauseAtTheCap(t *testing.T) {
	// the stuck one is still inside its deadline: it is offered again
	e := newPendingEnv(t)
	e.price(maxPauseGasPrice)
	first := e.submit(t, otherPause(1, t0+600))
	_, err := e.s.Submit(ctx, otherPause(2, t0+900))
	var unknown *SendUnknownError
	if !errors.As(err, &unknown) || !slices.Equal(unknown.Hashes, []common.Hash{first.Hash()}) ||
		len(e.a.sent) != 2 || e.a.sent[1].Hash() != first.Hash() {
		t.Fatal(err, len(e.a.sent))
	}

	// past its deadline it cannot pause any more: offered again to use up its
	// nonce, and the new pause goes behind it
	*e.now = e.now.Add(20 * time.Minute)
	fresh := otherPause(2, t0+1800)
	second := e.submit(t, fresh)
	if second.Nonce() != 8 || len(e.a.sent) != 4 || e.a.sent[2].Hash() != first.Hash() {
		t.Fatal(second.Nonce(), len(e.a.sent))
	}
	// and the next call does the same, with the same bytes
	if third := e.submit(t, fresh); third.Hash() != second.Hash() {
		t.Fatal("signed anew")
	}
}

// ---------------------------------------------------------------- I-4

func TestG2OneSourceCannotRefuseAPause(t *testing.T) {
	for liar := range 2 {
		e := newPendingEnv(t)
		bad := []*vaultSource{e.a, e.b}[liar]
		bad.estErr, bad.price = ErrReverted, gwei(100_000)
		if tx := e.submit(t, pauseUpdate); tx.GasPrice().Cmp(gwei(60)) != 0 {
			t.Fatal(liar, tx.GasPrice())
		}
		// an absurd estimate from one source does not count either
		e = newPendingEnv(t)
		bad = []*vaultSource{e.a, e.b}[liar]
		bad.gas = 30_000_000
		if tx := e.submit(t, pauseUpdate); tx.Gas() != 270_000 {
			t.Fatal(liar, tx.Gas())
		}
	}
}

func TestG2OtherKindsStopOnAnyRevert(t *testing.T) {
	for liar := range 2 {
		e := newPendingEnv(t)
		[]*vaultSource{e.a, e.b}[liar].estErr = ErrReverted
		_, err := e.s.Submit(ctx, capUpdate)
		wantErr(t, err, ErrReverted)
		e.nothingSent(t)
		// an absurd price from one source stops nothing
		e = newPendingEnv(t)
		[]*vaultSource{e.a, e.b}[liar].price = gwei(100_000)
		if tx := e.submit(t, capUpdate); tx.GasPrice().Cmp(gwei(60)) != 0 {
			t.Fatal(liar, tx.GasPrice())
		}
	}
}

// A source that gives a price of nothing must not keep the update pending.
func TestG2StuckTakesTheHighestPrice(t *testing.T) {
	for _, c := range []struct {
		u    SignedUpdate
		wait time.Duration
	}{{pauseUpdate, pauseReplaceAfter}, {capUpdate, replaceAfter}} {
		e := newPendingEnv(t)
		e.a.price, e.b.price = big.NewInt(1), gwei(300)
		first := e.submit(t, c.u)
		if first.GasPrice().Cmp(minGasPrice) != 0 {
			t.Fatal(first.GasPrice())
		}
		e.inFlight(1)
		*e.now = e.now.Add(c.wait)
		second := e.submit(t, c.u)
		raised(t, first, second)
		if second.GasPrice().Cmp(gwei(360)) != 0 {
			t.Fatal(c.u.Kind, second.GasPrice())
		}
	}
}

// A source that takes everything must not hide another's "underpriced".
func TestG2PauseClimbsDespiteAYes(t *testing.T) {
	e := newPendingEnv(t)
	e.b.sendFn = func(tx *types.Transaction) error {
		if tx.GasPrice().Cmp(gwei(200)) < 0 {
			return ErrUnderpriced
		}
		return nil
	}
	hash, err := e.s.Submit(ctx, pauseUpdate)
	last := e.b.sent[len(e.b.sent)-1]
	if err != nil || last.GasPrice().Cmp(gwei(240)) != 0 || hash != last.Hash() {
		t.Fatal(err, last.GasPrice())
	}
}

func TestG2CostForABudget(t *testing.T) {
	e := newPendingEnv(t)
	tx := e.submit(t, capUpdate)
	got, _ := e.s.(*submitter).log.Load()
	want := new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas()))
	if got[0].MaxCost().Cmp(want) != 0 {
		t.Fatal(got[0].MaxCost(), want)
	}
	pol := big.NewInt(1e18)
	if MaxCost("pause").Cmp(new(big.Int).Mul(big.NewInt(7), pol)) != 0 ||
		MaxCost("cap").Cmp(new(big.Int).Mul(big.NewInt(8), pol)) != 0 {
		t.Fatal(MaxCost("pause"), MaxCost("cap"))
	}
}

// ---------------------------------------------------------------- M-2

func TestG2UndecodableClaimIsSaid(t *testing.T) {
	c := eip712.Claim{WithdrawalID: 4, To: user, Amount: big.NewInt(500)}
	selector := vaultABI.Methods["claim"].ID
	for name, call := range map[string]struct {
		to      common.Address
		data    []byte
		unknown bool
	}{
		"claim that does not decode": {vaultAddr, append(slices.Clone(selector), 1, 2, 3), true},
		"claim of another":           {vaultAddr, claimData(t, eip712.Claim{WithdrawalID: 5, To: user, Amount: big.NewInt(1)}, fakeSig), true},
		"readable claim":             {vaultAddr, claimData(t, c, fakeSig), false},
		"another function":           {vaultAddr, []byte{1, 2, 3, 4}, false},
		"through a contract":         {wrapper, append(slices.Clone(selector), 1), false},
	} {
		a, b, m := vaultPair(t)
		claimedLog(a, b, addTx(a, b, call.to, call.data), 4, 0, user, 500)
		if e := oneEvent(t, m); e.Undecoded != call.unknown {
			t.Fatal(name, e.Undecoded)
		}
		queueViews(a, b, 0, 1, map[int64]queuedTuple{0: {WithdrawalId: 4, To: user, Amount: big.NewInt(500)}})
		a.logs, b.logs = nil, nil
		vaultLog(a, b, 20, addTx(a, b, call.to, call.data), []common.Hash{vaultABI.Events["ClaimQueued"].ID, uintTopic(4)},
			uintWord(0), uintWord(t0), uintWord(0))
		if e := oneEvent(t, m); e.Undecoded != call.unknown {
			t.Fatal(name, "queued", e.Undecoded)
		}
	}
}

// A source that goes on lying about the pending nonce delays an update, it does
// not stop it.
func TestG2LastingLieHeals(t *testing.T) {
	e := newPendingEnv(t)
	e.b.nonce = 12
	first := e.submit(t, capUpdate)
	*e.now = e.now.Add(replaceAfter)
	second := e.submit(t, capUpdate)
	if first.Nonce() != 12 || second.Nonce() != 7 {
		t.Fatal(first.Nonce(), second.Nonce())
	}
	// and from there on the usual rules: offered again, then raised
	if again := e.submit(t, capUpdate); again.Hash() != second.Hash() {
		t.Fatal(again.Nonce())
	}
}

// A large estimate of one source asks for more POL than the account holds: the
// pause goes out with the smallest one.
func TestG2OneEstimateCannotPriceOutAPause(t *testing.T) {
	e := newPendingEnv(t)
	e.a.gas = maxPauseGas
	balance := gwei(100_000_000) // 0.1 POL
	for _, s := range []*vaultSource{e.a, e.b} {
		s.sendFn = func(tx *types.Transaction) error {
			if new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas())).Cmp(balance) > 0 {
				return ErrInsufficientFunds
			}
			return nil
		}
	}
	hash, err := e.s.Submit(ctx, pauseUpdate)
	if err != nil {
		t.Fatal(err)
	}
	if last := e.b.sent[len(e.b.sent)-1]; last.Hash() != hash || last.Gas() != 270_000 {
		t.Fatal(last.Gas())
	}
}
