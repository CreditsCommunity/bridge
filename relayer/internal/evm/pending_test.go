package evm

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

var (
	pauseUpdate = signed("pause", eip712.Pause{Nonce: 1, Deadline: t0}, signerKeys(1))
	capUpdate   = signed("cap", capMsg, signerKeys(2))
	blockUpdate = signed("block", eip712.Block{Nonce: 1}, signerKeys(2))
)

// pendingEnv is a submitter with a clock the test moves.
type pendingEnv struct {
	sendEnv
	now *time.Time
}

func newPendingEnv(t *testing.T) pendingEnv {
	e := pendingEnv{submitEnv(t), new(time.Time)}
	*e.now = time.Unix(t0, 0)
	e.s.(*submitter).now = func() time.Time { return *e.now }
	e.s.(*submitter).retryDelay = 0
	// no change pending in the vault: a pause takes minPauseGas
	e.pendingWhitelist(t, 0)
	return e
}

// pendingWhitelist makes the vault hold a pending whitelist maturing at at, none
// if 0, and the submitter read it.
func (e pendingEnv) pendingWhitelist(t *testing.T, at uint64) {
	t.Helper()
	both(e.a, e.b, "pendingWhitelist", []common.Address{}, at)
	if _, err := e.s.(PauseSubmitter).RefreshPauseState(ctx); err != nil {
		t.Fatal(err)
	}
}

// inFlight makes the sources count n transactions not yet mined.
func (e pendingEnv) inFlight(n uint64) {
	for _, s := range []*vaultSource{e.a, e.b} {
		s.nonce = s.latest + n
	}
}

func (e pendingEnv) price(p *big.Int) { e.a.price, e.b.price = p, p }

func (e pendingEnv) submit(t *testing.T, u SignedUpdate) *types.Transaction {
	t.Helper()
	before, beforeB := len(e.a.sent), len(e.b.sent)
	hash, err := e.s.Submit(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	// among others maybe: transactions of other nonces go out with it
	for _, tx := range append(slices.Clone(e.a.sent[before:]), e.b.sent[beforeB:]...) {
		if tx.Hash() == hash {
			return tx
		}
	}
	t.Fatal("not sent", hash, len(e.a.sent)-before)
	return nil
}

// raised checks that new would replace old: same nonce, price at least 10 % up.
func raised(t *testing.T, old, new_ *types.Transaction) {
	t.Helper()
	least := new(big.Int).Mul(old.GasPrice(), big.NewInt(110))
	if new_.Nonce() != old.Nonce() || new(big.Int).Mul(new_.GasPrice(), big.NewInt(100)).Cmp(least) < 0 ||
		new_.GasTipCap().Cmp(new_.GasPrice()) != 0 || new_.GasFeeCap().Cmp(new_.GasPrice()) != 0 {
		t.Fatal(old.Nonce(), old.GasPrice(), "->", new_.Nonce(), new_.GasPrice())
	}
}

func TestPauseHasItsOwnPriceCap(t *testing.T) {
	e := newPendingEnv(t)
	e.price(gwei(1200))
	_, err := e.s.Submit(ctx, capUpdate)
	wantErr(t, err, ErrTooExpensive)
	e.nothingSent(t)
	if tx := e.submit(t, pauseUpdate); tx.GasPrice().Cmp(gwei(1440)) != 0 {
		t.Fatal(tx.GasPrice())
	}

	e = newPendingEnv(t)
	e.price(new(big.Int).Add(maxPauseGasPrice, big.NewInt(1)))
	_, err = e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrTooExpensive)
	e.nothingSent(t)
	e = newPendingEnv(t)
	e.price(maxPauseGasPrice)
	if tx := e.submit(t, pauseUpdate); tx.Gas() != minPauseGas || tx.GasPrice().Cmp(maxPauseGasPrice) != 0 {
		t.Fatal(tx.Gas(), tx.GasPrice())
	}
}

func TestPauseReplacesStuckCap(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	e.price(gwei(100))
	stuck := e.submit(t, capUpdate)
	e.inFlight(1)
	pause := e.submit(t, pauseUpdate) // at once, without any wait
	raised(t, stuck, pause)
	if pause.Data()[0] == stuck.Data()[0] && slices.Equal(pause.Data(), stuck.Data()) {
		t.Fatal("same call")
	}
}

// With several in flight the pause takes the next nonce to be mined.
func TestPauseTakesTheFirstNonceInFlight(t *testing.T) {
	e := newPendingEnv(t)
	newTxPool(e.a, e.b)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	second := e.submit(t, blockUpdate)
	if second.Nonce() != first.Nonce()+1 {
		t.Fatal(second.Nonce())
	}
	e.inFlight(2)
	raised(t, first, e.submit(t, pauseUpdate))
}

func TestCapNeverReplacesPendingPause(t *testing.T) {
	e := newPendingEnv(t)
	pause := e.submit(t, pauseUpdate)
	// whether the sources already count it or not
	for _, counted := range []uint64{0, 1} {
		e.inFlight(counted)
		*e.now = e.now.Add(time.Hour)
		tx := e.submit(t, capUpdate)
		if tx.Nonce() != pause.Nonce()+1 {
			t.Fatal(counted, tx.Nonce())
		}
		// a pause the sources do not count is offered again, the same bytes,
		// or the cap update would wait behind a hole
		if counted == 0 {
			if again := e.a.sent[len(e.a.sent)-2]; again.Hash() != pause.Hash() {
				t.Fatal("pause not offered again", again.Nonce())
			}
		}
		e = newPendingEnv(t)
		pause = e.submit(t, pauseUpdate)
	}
}

func TestSameUpdateReplacedOnlyAfterTheWait(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	*e.now = e.now.Add(replaceAfter - time.Second)
	again := e.submit(t, capUpdate)
	if again.Hash() != first.Hash() {
		t.Fatal("signed anew before the wait")
	}
	*e.now = e.now.Add(time.Second)
	raised(t, first, e.submit(t, capUpdate))
	// another update of the same kind queues behind, it replaces nothing
	other := signed("cap", eip712.Cap{Nonce: 4, Cap: big.NewInt(5), DailyCap: big.NewInt(1)}, signerKeys(2))
	*e.now = e.now.Add(time.Hour)
	if tx := e.submit(t, other); tx.Nonce() != first.Nonce()+1 {
		t.Fatal(tx.Nonce())
	}
}

// Calling Submit again and again must not raise the price of a pause each time.
func TestSamePauseRaisedOnlyWhenNeeded(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, pauseUpdate)
	e.inFlight(1)
	for range 3 {
		if again := e.submit(t, pauseUpdate); again.Hash() != first.Hash() {
			t.Fatal("price raised with no reason", again.GasPrice())
		}
	}
	e.price(gwei(400)) // the network asks more than it pays: at once
	second := e.submit(t, pauseUpdate)
	raised(t, first, second)
	*e.now = e.now.Add(replaceAfter)
	raised(t, second, e.submit(t, pauseUpdate))
}

// At the cap the price cannot rise: the recorded bytes are offered again.
func TestReplacementAboveTheCapIsNotSigned(t *testing.T) {
	e := newPendingEnv(t)
	e.price(maxGasPrice)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	*e.now = e.now.Add(replaceAfter)
	if again := e.submit(t, capUpdate); again.Hash() != first.Hash() || len(e.a.sent) != 2 {
		t.Fatal(again.GasPrice(), len(e.a.sent))
	}
}

func TestRestartWithUnknownPending(t *testing.T) {
	// a pause takes the nonce in flight, raising its price while the sources
	// say it is too low to replace what they hold
	e := newPendingEnv(t)
	e.inFlight(2)
	e.price(gwei(100))
	low := fmt.Errorf("%w", ErrUnderpriced)
	for _, s := range []*vaultSource{e.a, e.b} {
		s.sendFn = func(tx *types.Transaction) error {
			if tx.GasPrice().Cmp(gwei(900)) < 0 {
				return low
			}
			return nil
		}
	}
	hash, err := e.s.Submit(ctx, pauseUpdate)
	if err != nil {
		t.Fatal(err)
	}
	last := e.a.sent[len(e.a.sent)-1]
	if last.Hash() != hash || last.Nonce() != 7 || last.GasPrice().Cmp(gwei(960)) != 0 { // 120, 240, 480, 960
		t.Fatal(last.Nonce(), last.GasPrice(), len(e.a.sent))
	}

	// never past the cap
	e = newPendingEnv(t)
	e.inFlight(1)
	e.a.sendErr, e.b.sendErr = low, low
	_, err = e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, ErrRejected)
	if last := e.a.sent[len(e.a.sent)-1]; last.GasPrice().Cmp(maxPauseGasPrice) != 0 || len(e.a.sent) > 10 {
		t.Fatal(last.GasPrice(), len(e.a.sent))
	}

	// any other kind queues behind: it may be a pause
	e = newPendingEnv(t)
	e.inFlight(2)
	*e.now = e.now.Add(time.Hour)
	if tx := e.submit(t, capUpdate); tx.Nonce() != 9 {
		t.Fatal(tx.Nonce())
	}
}

func TestUnknownOutcomeCarriesEveryHash(t *testing.T) {
	e := newPendingEnv(t)
	lost := errors.New("connection lost")
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	e.a.sendErr, e.b.sendErr = lost, lost
	check := func(err error, want ...common.Hash) {
		t.Helper()
		var unknown *SendUnknownError
		if !errors.As(err, &unknown) || !slices.Equal(unknown.Hashes, want) || unknown.Hash != want[len(want)-1] ||
			unknown.Nonce != first.Nonce() {
			t.Fatalf("%v %+v", err, unknown)
		}
		for _, h := range want {
			if !strings.Contains(err.Error(), h.Hex()) {
				t.Fatal("hash not named:", err)
			}
		}
	}
	_, err := e.s.Submit(ctx, pauseUpdate)
	second := e.a.sent[len(e.a.sent)-1]
	check(err, first.Hash(), second.Hash())
	// a third one over it
	e.price(gwei(300))
	_, err = e.s.Submit(ctx, pauseUpdate)
	third := e.a.sent[len(e.a.sent)-1]
	check(err, first.Hash(), second.Hash(), third.Hash())
	// the same bytes offered again, still no answer
	_, err = e.s.Submit(ctx, pauseUpdate)
	check(err, first.Hash(), second.Hash(), third.Hash())
}

// A refused replacement leaves the earlier transaction as it was.
func TestRefusedReplacement(t *testing.T) {
	e := newPendingEnv(t)
	first := e.submit(t, capUpdate)
	e.inFlight(1)
	refused := fmt.Errorf("%w: insufficient funds", ErrRejected)
	e.a.sendErr, e.b.sendErr = refused, refused
	_, err := e.s.Submit(ctx, pauseUpdate) // another update: certainly not sent
	wantErr(t, err, ErrRejected)
	if errors.Is(err, ErrSendUnknown) {
		t.Fatal(err)
	}
	// its own replacement refused: the earlier one may still be mined
	*e.now = e.now.Add(replaceAfter)
	_, err = e.s.Submit(ctx, capUpdate)
	var unknown *SendUnknownError
	if !errors.As(err, &unknown) || !slices.Equal(unknown.Hashes, []common.Hash{first.Hash()}) {
		t.Fatal(err)
	}
	e.a.sendErr, e.b.sendErr = nil, nil
	raised(t, first, e.submit(t, capUpdate))
}

func TestMinedNoncesAreForgotten(t *testing.T) {
	log := NewMemorySentLog()
	a, b := newVaultSource(t), newVaultSource(t)
	s, err := NewSubmitterWithLog([]Source{a, b}, testChainID, vaultAddr, testKey(t), log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, capUpdate); err != nil {
		t.Fatal(err)
	}
	got, err := log.Load()
	if err != nil || len(got) != 1 || got[0].Nonce != 7 || got[0].Kind != "cap" || got[0].Tx.Hash() != a.sent[0].Hash() ||
		!slices.Equal(got[0].Hashes, []common.Hash{a.sent[0].Hash()}) {
		t.Fatal(got, err)
	}
	a.latest, a.nonce, b.latest, b.nonce = 8, 8, 8, 8
	if _, err := s.Submit(ctx, pauseUpdate); err != nil || a.sent[1].Nonce() != 8 || a.sent[1].GasPrice().Cmp(gwei(60)) != 0 {
		t.Fatal(err)
	}
	// a pause forgets nothing: that takes every source, which it does not wait for
	if _, err := s.Submit(ctx, blockUpdate); err != nil {
		t.Fatal(err)
	}
	b.final = nil
	if got, _ := log.Load(); len(got) != 2 || got[0].Nonce != 8 || got[1].Nonce != 9 {
		t.Fatal(got)
	}
}

// The update's own transaction is mined after the estimate was taken and before the nonces are read: no second
// transaction is signed for it at the next nonce (it would revert, and cost its fee).
func TestUpdateMinedBetweenTheEstimateAndTheNoncesIsNotSentAgain(t *testing.T) {
	a, b := newVaultSource(t), newVaultSource(t)
	final := uint64(7)
	a.final, b.final = &final, &final
	s, err := NewSubmitterWithLog([]Source{a, b}, testChainID, vaultAddr, testKey(t), NewMemorySentLog())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, capUpdate); err != nil || len(a.sent) != 1 {
		t.Fatal(err, len(a.sent))
	}
	applied := errors.New("execution reverted: nonce")
	for _, v := range []*vaultSource{a, b} {
		v.afterEst = func() { v.latest, v.nonce, v.estErr = 8, 8, applied } // each source its own, mu held
	}
	if _, err := s.Submit(ctx, capUpdate); err == nil {
		t.Error("sent again")
	}
	if len(a.sent) != 1 || len(b.sent) != 1 {
		t.Fatalf("%d and %d transactions sent for one update", len(a.sent), len(b.sent))
	}
}

type failingLog struct{ SentLog }

func (failingLog) Save(SentTx) error { return errors.New("disk full") }

// What cannot be recorded is not sent.
func TestNothingSentWhenLogFails(t *testing.T) {
	a, b := newVaultSource(t), newVaultSource(t)
	s, err := NewSubmitterWithLog([]Source{a, b}, testChainID, vaultAddr, testKey(t), failingLog{NewMemorySentLog()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, pauseUpdate); err == nil || len(a.sent)+len(b.sent) != 0 {
		t.Fatal(err)
	}
}

func TestMinedNonceFailure(t *testing.T) {
	e := newPendingEnv(t)
	down := errors.New("down")
	for _, m := range []string{"finalized", "latest", "nonce"} {
		e.a.err[m], e.b.err[m] = down, down
	}
	_, err := e.s.Submit(ctx, pauseUpdate)
	wantErr(t, err, down)
	e.nothingSent(t)
}

func TestRPCMinedNonceAndUnderpriced(t *testing.T) {
	s := providerStub(t, map[string]string{
		"eth_getTransactionCount": `"result":"0x5"`,
		"eth_sendRawTransaction":  rpcError(-32000, "replacement transaction underpriced", ""),
	})
	if n, err := s.NonceAt(ctx, user, nil); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	err := s.SendTransaction(ctx, types.NewTx(&types.LegacyTx{GasPrice: big.NewInt(1)}))
	clean(t, err)
	if !errors.Is(err, ErrUnderpriced) || !errors.Is(err, ErrRejected) {
		t.Fatal(err)
	}
	for message, want := range map[string]error{
		"insufficient funds for gas * price + value echo": ErrInsufficientFunds,
		"nonce too low: next nonce 9, tx nonce 7":         ErrNonceTooLow,
	} {
		s = providerStub(t, map[string]string{"eth_sendRawTransaction": rpcError(-32000, message, "")})
		err = s.SendTransaction(ctx, types.NewTx(&types.LegacyTx{GasPrice: big.NewInt(1)}))
		clean(t, err)
		if !errors.Is(err, want) || !errors.Is(err, ErrRejected) {
			t.Fatal(message, err)
		}
	}
}
