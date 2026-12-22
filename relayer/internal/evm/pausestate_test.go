package evm

import (
	"bytes"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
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

// A source that takes the full limit and drops it delays the small offer by one round, and no more.
func TestPauseUnknownStateLowFunds(t *testing.T) {
	for _, refusal := range []string{"funds", "cap"} {
		e := submitEnv(t)
		pool := newTxPool(e.b)
		e.a.sendFn = drops
		e.a.price, e.b.price = gwei(100), gwei(100)
		if refusal == "funds" {
			pool.balance = pol(1) // 0.1 POL: the full limit costs 0.48, the small one 0.048
		} else {
			pool.feeCap = pol(1)
		}
		s := e.restarted(t, NewMemorySentLog())
		// the first round: the full limit had a source to take it
		lanes, _, err := s.SubmitPause(ctx, pauseUpdate)
		if err != nil || len(pool.held) != 0 || lanes[1].Gas != maxPauseGas {
			t.Fatalf("%s: %v %+v", refusal, err, lanes)
		}
		// the vault still does not show it: the refusing source gets the small one
		if lanes, _, err = s.SubmitPause(ctx, pauseUpdate); err != nil {
			t.Fatal(refusal, err)
		}
		pool.is(t, 120, minPauseGas)
		if refusal == "funds" && !lanes[1].ShortOfFunds || lanes[1].Err != nil || lanes[1].Gas != minPauseGas {
			t.Fatalf("%s: %+v", refusal, lanes[1])
		}
		// offered again, the price does not climb on every call
		if _, _, err := s.SubmitPause(ctx, pauseUpdate); err != nil {
			t.Fatal(refusal, err)
		}
		pool.is(t, 120, minPauseGas)
	}
	// no source takes the full limit: the small one in the same round
	e := submitEnv(t)
	a, b := newTxPool(e.a), newTxPool(e.b)
	e.a.price, e.b.price = gwei(100), gwei(100)
	a.balance, b.balance = pol(1), pol(1)
	if _, _, err := e.restarted(t, NewMemorySentLog()).SubmitPause(ctx, pauseUpdate); err != nil {
		t.Fatal(err)
	}
	b.is(t, 120, minPauseGas)
	// a whitelist known to mature needs the full limit: no smaller offer
	e = submitEnv(t)
	pool := newTxPool(e.b)
	e.a.sendFn = drops
	e.a.price, e.b.price = gwei(100), gwei(100)
	pool.balance = pol(1)
	s := e.restarted(t, NewMemorySentLog())
	both(e.a, e.b, "pendingWhitelist", []common.Address{}, uint64(t0+60))
	if _, err := s.RefreshPauseState(ctx); err != nil {
		t.Fatal(err)
	}
	lanes, _, _ := s.SubmitPause(ctx, pauseUpdate)
	lanes, _, _ = s.SubmitPause(ctx, pauseUpdate)
	if len(pool.held) != 0 || !lanes[1].ShortOfFunds || lanes[1].Gas != maxPauseGas {
		t.Fatalf("%+v %v", lanes[1], pool.held)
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
