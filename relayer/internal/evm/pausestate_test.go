package evm

import (
	"bytes"
	"errors"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type stateLog struct {
	SentLog
	block, at uint64
	ok        bool
}

func (l *stateLog) LoadPauseState() (uint64, uint64, bool, error) { return l.block, l.at, l.ok, nil }

func (l *stateLog) SavePauseState(block, at uint64) error {
	l.block, l.at, l.ok = block, at, true
	return nil
}

// restarted is a submitter over e's sources keeping log, as a started process makes it.
func (e sendEnv) restarted(t *testing.T, log SentLog) *submitter {
	t.Helper()
	s, err := NewSubmitterWithLog([]Source{e.a, e.b}, testChainID, vaultAddr, e.key, log)
	if err != nil {
		t.Fatal(err)
	}
	s.(*submitter).retryDelay = 0
	s.(*submitter).now = func() time.Time { return time.Unix(t0, 0) }
	return s.(*submitter)
}

func TestPauseStateSurvivesRestart(t *testing.T) {
	e := submitEnv(t)
	log := &stateLog{SentLog: NewMemorySentLog()}
	s := e.restarted(t, log)
	if full := s.pauseGas(0); full != maxPauseGas {
		t.Fatal("never read: full limit", full)
	}
	both(e.a, e.b, "pendingWhitelist", []common.Address{}, uint64(0))
	if _, err := s.RefreshPauseState(ctx); err != nil {
		t.Fatal(err)
	}
	if gas := e.restarted(t, log).pauseGas(t0); gas != minPauseGas {
		t.Fatal("the last answer was lost", gas)
	}
}

// Without a reading of the vault the pause takes the full limit and nothing smaller is signed, whatever a source
// answers; one agreed reading gives the small limit, which 2 POL pays.
func TestPauseUnknownStateLowFunds(t *testing.T) {
	e := submitEnv(t)
	pool := newTxPool(e.b)
	e.a.sendFn = func(*types.Transaction) error { return ErrInsufficientFunds }
	e.a.price, e.b.price = gwei(500), gwei(500) // the full limit costs 2.4 POL, the small one 0.24
	pool.balance = pol(20)
	s := e.restarted(t, NewMemorySentLog())
	for range 3 {
		lanes, _, err := s.SubmitPause(ctx, pauseUpdate)
		wantErr(t, err, ErrInsufficientFunds)
		if !lanes[0].ShortOfFunds || !lanes[1].ShortOfFunds || lanes[1].Gas != maxPauseGas {
			t.Fatalf("%+v", lanes)
		}
	}
	for _, tx := range append(e.a.sent, e.b.sent...) {
		if tx.Gas() != maxPauseGas {
			t.Fatal("a smaller pause was signed", tx.Gas())
		}
	}
	if s.PauseStateTime() != 0 {
		t.Fatal("a reading nobody made")
	}
	both(e.a, e.b, "pendingWhitelist", []common.Address{}, uint64(0))
	if _, err := s.RefreshPauseState(ctx); err != nil {
		t.Fatal(err)
	}
	if s.PauseStateTime() == 0 {
		t.Fatal("the reading has no time")
	}
	if _, _, err := s.SubmitPause(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	pool.is(t, 600, minPauseGas)
}

// A source whose fee cap is below the full limit's cost is short of funds too: the alarm says so.
func TestPauseRefusedForTheFeeCap(t *testing.T) {
	e := submitEnv(t)
	pool := newTxPool(e.b)
	e.a.sendFn = drops
	pool.feeCap = pol(1)
	lanes, _, err := e.restarted(t, NewMemorySentLog()).SubmitPause(ctx, pauseUpdate)
	if err != nil || !lanes[1].ShortOfFunds || lanes[1].Gas != maxPauseGas {
		t.Fatal(err, lanes)
	}
}

func TestPokePendingAtMaturity(t *testing.T) {
	e := submitEnv(t)
	s := e.restarted(t, NewMemorySentLog())
	pending := func(at uint64) {
		both(e.a, e.b, "pendingCap", big.NewInt(0), uint64(0))
		both(e.a, e.b, "pendingDailyCap", big.NewInt(0), uint64(0))
		both(e.a, e.b, "pendingWhitelist", []common.Address{}, at)
	}
	pending(t0 + 3600*24*7)
	if poked, err := s.PokeMatured(ctx); err != nil || poked {
		t.Fatal("poked before maturity", poked, err)
	}
	e.nothingSent(t)
	pending(1)
	poked, err := s.PokeMatured(ctx)
	if err != nil || !poked {
		t.Fatal(poked, err)
	}
	data, err := vaultABI.Pack("pokePending")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.a.sent) == 0 || !bytes.Equal(e.a.sent[0].Data(), data) {
		t.Fatal("no pokePending sent")
	}
}

// A pause recorded before a restart may be held by a source: a refusal of the same bytes afterwards does not forget it.
func TestPauseRecordOfAProcessBeforeIsKept(t *testing.T) {
	e := submitEnv(t)
	e.a.sendFn, e.b.sendFn = drops, drops
	log := NewMemorySentLog()
	if _, _, err := e.restarted(t, log).SubmitPause(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	before, err := log.Load()
	if err != nil || len(before) != 1 {
		t.Fatal(err, before)
	}
	e.a.err = map[string]error{"latest": errors.New("down")}
	e.b.sendFn = func(*types.Transaction) error { return ErrInsufficientFunds }
	_, _, err = e.restarted(t, log).SubmitPause(ctx, pauseUpdate)
	wantErr(t, err, ErrSendUnknown)
	after, err := log.Load()
	if err != nil || len(after) != 1 || !slices.Equal(after[0].Hashes, before[0].Hashes) {
		t.Fatal(err, after)
	}
}
