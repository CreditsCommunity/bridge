package evm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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
	e := newPendingEnv(t)
	e.s.(*submitter).timeout = 200 * time.Millisecond
	// source 1 never answers anything
	for _, m := range []string{"estimate", "price", "latest", "nonce", "finalized"} {
		e.a.err[m] = errDown
	}
	e.a.hang = "send"
	e.b.sendFn = func(*types.Transaction) error { time.Sleep(50 * time.Millisecond); return nil }
	start := time.Now()
	hash, err := e.s.Submit(ctx, pauseUpdate)
	if err != nil || len(e.b.sent) != 1 || e.b.sent[0].Hash() != hash || time.Since(start) > 2*time.Second {
		t.Fatal(err, len(e.b.sent), time.Since(start))
	}
	// another kind waits for every source
	_, err = e.s.Submit(ctx, capUpdate)
	wantErr(t, err, errDown)
	if len(e.b.sent) != 1 {
		t.Fatal("sent")
	}
	// and when the slow one fails too, the outcome is unknown
	e.b.sendFn, e.b.sendErr = nil, errDown
	*e.now = e.now.Add(time.Hour)
	_, err = e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrSendUnknown)
}

func TestG2SourcesWithDifferentErrors(t *testing.T) {
	// a source that fails to answer and one that reverts: a pause goes out all
	// the same, another kind is told of the revert
	e := newPendingEnv(t)
	e.a.err["estimate"], e.b.estErr = errDown, ErrReverted
	e.submit(t, pauseUpdate)
	e = newPendingEnv(t)
	e.a.err["estimate"], e.b.estErr = errDown, ErrReverted
	_, err := e.s.Submit(ctx, capUpdate)
	wantErr(t, err, ErrReverted)
	e.nothingSent(t)
	// every source says the pause reverts: it does
	e = newPendingEnv(t)
	e.a.estErr, e.b.estErr = ErrReverted, ErrReverted
	_, err = e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrReverted)
	e.nothingSent(t)
	// two sources down for different reasons: both are told
	e = newPendingEnv(t)
	other := errors.New("timed out")
	e.a.err["estimate"], e.b.err["estimate"] = errDown, other
	_, err = e.s.Submit(ctx, capUpdate)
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

// refused checks that u is not signed because the sources disagree, and that
// the operator is told which source says what.
func (e pendingEnv) refused(t *testing.T, u SignedUpdate) {
	t.Helper()
	before := len(e.a.sent) + len(e.b.sent)
	_, err := e.s.Submit(ctx, u)
	alarm := e.s.(NonceAlarmer).NonceAlarm()
	if !errors.Is(err, ErrDisagree) || !errors.Is(alarm, ErrDisagree) || !strings.Contains(alarm.Error(), "source 2") {
		t.Fatal(err, alarm)
	}
	if len(e.a.sent)+len(e.b.sent) != before {
		t.Fatal("sent")
	}
}

// Every kind but pause: agreement or nothing, for as long as a lie lasts, and
// nothing of it remains afterwards.
func TestG2NothingSignedWhileTheNoncesDisagree(t *testing.T) {
	for name, lies := range map[string]func(*vaultSource){
		"latest high":     func(s *vaultSource) { s.latest = lie },
		"latest by a few": func(s *vaultSource) { s.latest, s.nonce = 12, 12 },
		"latest low":      func(s *vaultSource) { s.latest = 0 },
		"pending high":    func(s *vaultSource) { s.nonce = lie },
		"pending low":     func(s *vaultSource) { s.nonce = 0 },
		"pending by one":  func(s *vaultSource) { s.nonce++ },
		"silent":          func(s *vaultSource) { s.err["nonce"] = errDown },
	} {
		e := newPendingEnv(t)
		lies(e.b)
		for range 3 {
			*e.now = e.now.Add(time.Hour)
			e.refused(t, capUpdate)
		}
		e.b.latest, e.b.nonce = 7, 7
		delete(e.b.err, "nonce")
		if tx := e.submit(t, capUpdate); tx.Nonce() != 7 {
			t.Fatal(name, tx.Nonce())
		}
		if err := e.s.(NonceAlarmer).NonceAlarm(); err != nil {
			t.Fatal(name, "alarm stays", err)
		}
	}
}

// A pool that lags for a moment is asked again.
func TestG2NoncesAskedAgain(t *testing.T) {
	e := newPendingEnv(t)
	e.b.lag = 2
	if tx := e.submit(t, capUpdate); tx.Nonce() != 7 {
		t.Fatal(tx.Nonce())
	}
}

// A pause is signed at every mined nonce a source gives, the true one among them.
func TestG2PauseAtEveryCandidate(t *testing.T) {
	for _, wrong := range []uint64{0, 8, lie} {
		e := newPendingEnv(t)
		e.b.latest = wrong
		for range 3 { // a lie that lasts
			*e.now = e.now.Add(time.Hour)
			e.a.sent = nil
			if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
				t.Fatal(wrong, err)
			}
			if got := sentNonces(e.a); !slices.Contains(got, 7) || !slices.Contains(got, wrong) || len(got) > maxCandidates {
				t.Fatal(wrong, got)
			}
		}
		if err := e.s.(NonceAlarmer).NonceAlarm(); !errors.Is(err, ErrDisagree) {
			t.Fatal(err)
		}
	}
}

// Hook 1: one source picks the finalized block, or is its only voter.
func TestG2FinalizedNonceCannotHideAPause(t *testing.T) {
	e := newPendingEnv(t)
	old := uint64(0)
	e.a.final, e.b.final = &old, &old // an old block picked by one source
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || !slices.Contains(sentNonces(e.a), 7) {
		t.Fatal(err, sentNonces(e.a))
	}
	e = newPendingEnv(t)
	wrong := lie
	e.a.err["finalized"], e.b.final = errDown, &wrong
	if tx := e.submit(t, pauseUpdate); tx.Nonce() != 7 {
		t.Fatal(tx.Nonce())
	}
	// and one voter alone makes no record go
	e.submit(t, pauseUpdate)
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 1 {
		t.Fatal(got)
	}
}

// Hook 3: no estimate and no answer to a send takes a pause below the floor,
// which an ordinary pause fits.
func TestG2PauseGasNeverBelowTheFloor(t *testing.T) {
	e := newPendingEnv(t)
	e.a.gas, e.b.gas = 21_000, 270_000
	if tx := e.submit(t, pauseUpdate); tx.Gas() != minPauseGas {
		t.Fatal(tx.Gas())
	}
	e = newPendingEnv(t)
	e.a.gas, e.b.err["estimate"] = 21_000, errDown
	e.b.sendErr = fmt.Errorf("%w", ErrInsufficientFunds)
	for range 3 {
		*e.now = e.now.Add(time.Hour)
		if tx := e.submit(t, pauseUpdate); tx.Gas() != minPauseGas {
			t.Fatal(tx.Gas())
		}
	}
	// no estimate at all: the cap, for a pause that has more to do
	e = newPendingEnv(t)
	e.a.err["estimate"], e.b.err["estimate"] = errDown, errDown
	if tx := e.submit(t, pauseUpdate); tx.Gas() != maxPauseGas {
		t.Fatal(tx.Gas())
	}
}

// pool makes a source refuse what the account cannot cover.
func pool(s *vaultSource, balance *big.Int) {
	s.sendFn = func(tx *types.Transaction) error {
		if new(big.Int).Mul(tx.GasPrice(), new(big.Int).SetUint64(tx.Gas())).Cmp(balance) > 0 {
			return ErrInsufficientFunds
		}
		return nil
	}
}

func TestG2PauseWithOnePOLAtTheCapPrice(t *testing.T) {
	pol := big.NewInt(1e18)
	for name, c := range map[string]struct {
		estimate uint64 // of source 1; source 2 says 270,000
		dropping bool   // source 1 takes everything and drops it
		gas      uint64
	}{
		"honest":                    {270_000, false, minPauseGas},
		"one estimate high":         {3_400_000, false, minPauseGas},
		"and its yes to everything": {3_400_000, true, minPauseGas},
	} {
		e := newPendingEnv(t)
		e.price(maxPauseGasPrice)
		e.a.gas, e.b.gas = c.estimate, 270_000
		pool(e.b, pol)
		if !c.dropping {
			pool(e.a, pol)
		}
		hash, err := e.s.Submit(ctx, pauseUpdate)
		if err != nil {
			t.Fatal(name, err)
		}
		ok := slices.ContainsFunc(e.b.sent, func(tx *types.Transaction) bool {
			return tx.Gas() == c.gas && tx.GasPrice().Cmp(maxPauseGasPrice) == 0 && (c.dropping || tx.Hash() == hash)
		})
		if !ok {
			t.Fatal(name, e.b.sent[len(e.b.sent)-1].Gas())
		}
	}
}

// Every nonce a source reports as mined gets the whole limit, since any of
// them may be the lie; the extras get the floor.
func TestG2GasPerCandidate(t *testing.T) {
	const full = 3_390_000 // 2.8M with headroom
	for name, c := range map[string]struct {
		latest uint64 // of source 2; source 1 says 7
		want   map[uint64]uint64
	}{
		"finalized below latest":         {7, map[uint64]uint64{5: minPauseGas, 7: full}},
		"a source reporting a low nonce": {3, map[uint64]uint64{3: full, 5: minPauseGas, 7: full}},
	} {
		e := newPendingEnv(t)
		e.a.gas, e.b.gas = 2_800_000, 2_800_000
		e.b.latest = c.latest
		final := uint64(5)
		e.a.final, e.b.final = &final, &final
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
			t.Fatal(name, err)
		}
		got := map[uint64]uint64{}
		for _, tx := range e.a.sent {
			got[tx.Nonce()] = tx.Gas()
		}
		if !maps.Equal(got, c.want) {
			t.Fatal(name, got)
		}
	}
}

// Hook 4: a source that hides a pending pause gets no other update onto its nonce.
func TestG2PendingPauseKeepsItsNonce(t *testing.T) {
	e := newPendingEnv(t)
	pause := e.submit(t, pauseUpdate)
	e.inFlight(1)
	for _, lies := range []func(){
		func() { e.b.nonce = 7 },
		func() { e.b.nonce, e.b.latest = 7, 0 },
		func() { e.a.nonce, e.b.nonce, e.b.latest = 7, 7, 7 }, // nobody counts it
	} {
		e.inFlight(1)
		e.b.latest = 7
		lies()
		*e.now = e.now.Add(time.Hour)
		e.s.Submit(ctx, capUpdate)
		e.s.Submit(ctx, blockUpdate)
	}
	for _, tx := range append(e.a.sent, e.b.sent...) {
		if tx.Nonce() == pause.Nonce() && tx.Hash() != pause.Hash() {
			t.Fatal("pause replaced by", hexutil.Encode(tx.Data()[:4]))
		}
	}
}

// Nor after a restart, when the pause is in no record: one source hiding it is
// a disagreement, however long it lasts.
func TestG2UnrecordedPauseKeepsItsNonce(t *testing.T) {
	e := newPendingEnv(t)
	e.inFlight(1) // at 7: a pause sent before the restart
	e.b.nonce = 7
	for range 3 {
		e.s.Submit(ctx, capUpdate)
		*e.now = e.now.Add(time.Hour)
	}
	if got := append(sentNonces(e.a), sentNonces(e.b)...); slices.Contains(got, 7) {
		t.Fatal(got)
	}
}

// A record that no source counts and that is not a pause is written over.
func TestG2DroppedTransactionLeavesNoHole(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, capUpdate)
	second := e.submit(t, blockUpdate) // the pools dropped the first one
	if second.Nonce() != first.Nonce() {
		t.Fatal(second.Nonce())
	}
	got, _ := e.s.(*submitter).log.Load()
	if len(got) != 1 || !slices.Equal(got[0].Hashes, []common.Hash{first.Hash(), second.Hash()}) {
		t.Fatal(got)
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

// Another pause cannot replace one at the cap: that one is offered again, and
// the new one is signed behind it. The vault applies one of them.
func TestG2AnotherPauseAtTheCap(t *testing.T) {
	for _, late := range []time.Duration{0, time.Hour} { // inside its deadline and past it
		e := newPendingEnv(t)
		e.price(maxPauseGasPrice)
		first := e.submit(t, otherPause(1, t0+600))
		*e.now = e.now.Add(late)
		fresh := otherPause(1, t0+7200)
		second := e.submit(t, fresh)
		offered := slices.ContainsFunc(e.a.sent[1:], func(tx *types.Transaction) bool { return tx.Hash() == first.Hash() })
		if second.Nonce() != 8 || len(e.a.sent) != 3 || !offered {
			t.Fatal(late, second.Nonce(), len(e.a.sent))
		}
		if third := e.submit(t, fresh); third.Hash() != second.Hash() {
			t.Fatal("signed anew")
		}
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
		if tx := e.submit(t, pauseUpdate); tx.Gas() != minPauseGas {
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

// ---------------------------------------------------------------- one does not hold up another

// Source 1 hangs on everything for its whole time limit, and the true nonce is
// the highest of the candidates.
func TestG2HangingSourceDelaysNoCandidate(t *testing.T) {
	e := newPendingEnv(t)
	e.submit(t, pauseUpdate) // recorded at 7
	e.a.latest, e.a.nonce, e.b.latest, e.b.nonce = 8, 8, 8, 8
	e.submit(t, otherPause(2, t0+600)) // recorded at 8
	const limit = 300 * time.Millisecond
	e.s.(*submitter).timeout = limit
	for _, m := range []string{"estimate", "price", "latest", "nonce", "finalized"} {
		e.a.err[m] = errDown
	}
	e.a.hang = "send"
	e.b.latest, e.b.nonce = 11, 11
	start := time.Now()
	var reached atomic.Int64
	e.b.sendFn = func(tx *types.Transaction) error {
		if tx.Nonce() == 11 {
			reached.CompareAndSwap(0, int64(time.Since(start)))
		}
		return nil
	}
	*e.now = e.now.Add(time.Hour)
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(reached.Load()); got == 0 || got > limit/2 {
		t.Fatal("the true nonce was reached after", got)
	}
}

// Climbing at one nonce does not delay the first offer at another.
func TestG2ClimbingDelaysNoCandidate(t *testing.T) {
	e := newPendingEnv(t)
	e.a.latest, e.b.latest = 7, 9
	release := make(chan struct{})
	var once sync.Once
	e.b.sendFn = func(tx *types.Transaction) error {
		switch {
		case tx.Nonce() == 9:
			once.Do(func() { close(release) })
		case tx.GasPrice().Cmp(gwei(60)) > 0: // a climb at 7 waits for 9
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				return errDown
			}
		default:
			return ErrUnderpriced
		}
		return nil
	}
	start := time.Now()
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || time.Since(start) > time.Second {
		t.Fatal(err, time.Since(start))
	}
}

// Only every source together says a nonce is used: one alone does not end the
// climb while another says the price is too low.
func TestG2OneNonceTooLowDoesNotStopTheClimb(t *testing.T) {
	used := fmt.Errorf("%w: nonce too low", ErrRejected)
	e := newPendingEnv(t)
	e.a.sendErr = used
	e.b.sendFn = func(tx *types.Transaction) error {
		if tx.GasPrice().Cmp(gwei(200)) < 0 {
			return ErrUnderpriced
		}
		return nil
	}
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || len(e.b.sent) != 3 {
		t.Fatal(err, len(e.b.sent))
	}
	e = newPendingEnv(t)
	e.a.sendErr, e.b.sendErr = used, used
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrRejected)
	if len(e.b.sent) != 1 {
		t.Fatal(len(e.b.sent))
	}
}

// ---------------------------------------------------------------- records

// Two pauses write the same nonce and both are refused: nothing of them stays,
// and the first one does not come back without its hash.
func TestG2TwoRefusedPausesLeaveNoRecord(t *testing.T) {
	e := newPendingEnv(t)
	first, second := otherPause(1, t0+600), otherPause(1, t0+900)
	data, _, err := e.s.(*submitter).calldata(first)
	if err != nil {
		t.Fatal(err)
	}
	arrived, release := [2]chan struct{}{}, [2]chan struct{}{}
	var once [2]sync.Once
	for i := range 2 {
		arrived[i], release[i] = make(chan struct{}), make(chan struct{})
	}
	e.b.sendFn = func(tx *types.Transaction) error {
		i := 1
		if bytes.Equal(tx.Data(), data) {
			i = 0
		}
		once[i].Do(func() { close(arrived[i]) })
		<-release[i]
		return ErrRejected
	}
	e.a.sendFn = e.b.sendFn
	var done [2]chan error
	for i, u := range []SignedUpdate{first, second} {
		done[i] = make(chan error, 1)
		go func() {
			_, err := e.s.Submit(ctx, u)
			done[i] <- err
		}()
		<-arrived[i]
	}
	for i := range 2 {
		close(release[i])
		wantErr(t, <-done[i], ErrRejected)
	}
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	_, err = e.s.Submit(ctx, first)
	wantErr(t, err, ErrRejected)
}

// A record without a hash, however it came about, breaks nothing.
func TestG2RecordWithoutHashes(t *testing.T) {
	e := newPendingEnv(t)
	e.submit(t, pauseUpdate)
	log := e.s.(*submitter).log
	got, _ := log.Load()
	got[0].Hashes = nil
	log.Save(got[0])
	e.a.sendErr, e.b.sendErr = ErrRejected, ErrRejected
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrSendUnknown)
}

// panicking is a log that panics at the second Save: the one of a climb, inside
// a delivery.
type panicking struct {
	SentLog
	saves *int
}

func (p panicking) Save(t SentTx) error {
	if *p.saves++; *p.saves == 2 {
		panic("log broke")
	}
	return p.SentLog.Save(t)
}

func TestG2PanicInADeliveryIsAnError(t *testing.T) {
	e := newPendingEnv(t)
	s := e.s.(*submitter)
	s.log = panicking{s.log, new(int)}
	e.a.sendErr, e.b.sendErr = ErrUnderpriced, ErrUnderpriced
	_, err := s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrSendUnknown) // something was sent before it broke
}

// ---------------------------------------------------------------- the lock

// A cap update waits for the sources to agree; a pause does not wait for it,
// and it then gives way.
func TestG2PauseDoesNotWait(t *testing.T) {
	e := newPendingEnv(t)
	e.s.(*submitter).retryDelay = 500 * time.Millisecond
	e.b.lag = 1
	done := make(chan error, 1)
	go func() {
		_, err := e.s.Submit(ctx, capUpdate)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond) // inside its retry
	// another update waits its turn only as long as its context
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.s.Submit(short, blockUpdate)
	wantErr(t, err, context.DeadlineExceeded)
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || time.Since(start) > 250*time.Millisecond {
		t.Fatal(err, time.Since(start))
	}
	wantErr(t, <-done, ErrPauseFirst)
	for _, tx := range e.a.sent {
		if tx.Nonce() != 7 || len(e.a.sent) != 1 {
			t.Fatal("the cap update was signed", len(e.a.sent))
		}
	}
}
