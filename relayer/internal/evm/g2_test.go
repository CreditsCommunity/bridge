package evm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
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

// Hook 3: no estimate and no answer to a send takes a pause below the floor,
// which an ordinary pause fits.
func TestG2PauseGasNeverBelowTheFloor(t *testing.T) {
	e := newPendingEnv(t)
	e.a.gas, e.b.gas = 21_000, 270_000
	if tx := e.submit(t, pauseUpdate); tx.Gas() != minPauseGas {
		t.Fatal(tx.Gas())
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
	}{
		"honest":                    {270_000, false},
		"one estimate high":         {3_400_000, false},
		"and its yes to everything": {3_400_000, true},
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
			return tx.Gas() == minPauseGas && tx.GasPrice().Cmp(maxPauseGasPrice) == 0 && (c.dropping || tx.Hash() == hash)
		})
		if !ok {
			t.Fatal(name, e.b.sent[len(e.b.sent)-1].Gas())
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
	e.submit(t, capUpdate)
	if got, _ := e.s.(*submitter).log.Load(); len(got) != 2 || got[0].Nonce != 8 {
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

// ---------------------------------------------------------------- I-4

func TestG2OneSourceCannotRefuseAPause(t *testing.T) {
	for liar := range 2 {
		e := newPendingEnv(t)
		bad := []*vaultSource{e.a, e.b}[liar]
		bad.estErr, bad.price = ErrReverted, gwei(100_000)
		if tx := e.submit(t, pauseUpdate); tx.GasPrice().Cmp(gwei(60)) != 0 || tx.Gas() != minPauseGas {
			t.Fatal(liar, tx.GasPrice(), tx.Gas())
		}
		// an absurd estimate from one source does not count either
		e = newPendingEnv(t)
		bad = []*vaultSource{e.a, e.b}[liar]
		bad.gas = 30_000_000
		honest := newTxPool([]*vaultSource{e.a, e.b}[1-liar])
		bad.sendFn = drops
		if _, err := e.s.Submit(ctx, pauseUpdate); err != nil {
			t.Fatal(liar, err)
		}
		honest.is(t, 60, minPauseGas)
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
	}{{capUpdate, replaceAfter}} {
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
	lanes, _, err := e.s.(PauseSubmitter).SubmitPause(ctx, pauseUpdate)
	if err != nil || len(lanes) != 2 || lanes[0].Err != nil || lanes[1].Err != nil {
		t.Fatal(err, lanes)
	}
	// source 2 climbed to what it takes: 60, 120, 240
	if i := slices.IndexFunc(e.b.sent, func(tx *types.Transaction) bool { return tx.Hash() == lanes[1].Hash }); i < 0 ||
		e.b.sent[i].GasPrice().Cmp(gwei(240)) != 0 {
		t.Fatal(i)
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

// One source saying a nonce is used does not end the other's climb.
func TestG2OneNonceTooLowDoesNotStopTheClimb(t *testing.T) {
	e := newPendingEnv(t)
	e.a.sendErr = ErrNonceTooLow
	e.b.sendFn = func(tx *types.Transaction) error {
		if tx.GasPrice().Cmp(gwei(200)) < 0 {
			return ErrUnderpriced
		}
		return nil
	}
	if _, err := e.s.Submit(ctx, pauseUpdate); err != nil || len(e.b.sent) != 3 {
		t.Fatal(err, len(e.b.sent))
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
	// one lane breaks, the other climbs to the cap and is refused
	if !errors.Is(err, ErrRejected) || !errors.Is(err, ErrSendUnknown) {
		t.Fatal(err)
	}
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
	want := vaultABI.Methods["pause"].ID
	for _, tx := range e.a.sent {
		if tx.Nonce() != 7 || !bytes.Equal(tx.Data()[:4], want) {
			t.Fatal("the cap update was signed", len(e.a.sent))
		}
	}
}
