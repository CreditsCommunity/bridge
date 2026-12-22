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

// clock moves a submitter's time.
func clock(s *submitter) func(time.Duration) {
	at := time.Unix(t0, 0)
	s.now = func() time.Time { return at }
	return func(d time.Duration) { at = at.Add(d) }
}

func unpaused(sources ...*vaultSource) {
	for _, s := range sources {
		s.set("paused", false)
	}
}

// pause offers pauseUpdate and returns the lanes; some source accepts.
func pauseOnce(t *testing.T, s *submitter) []PauseLane {
	t.Helper()
	lanes, _, err := s.SubmitPause(ctx, pauseUpdate)
	if err != nil {
		t.Fatal(err)
	}
	return lanes
}

// lowFunds is a source that takes and drops the full limit, and one whose pool can pay the small limit only.
func lowFunds(t *testing.T, refusal string) (sendEnv, *txPool) {
	e := submitEnv(t)
	pool := newTxPool(e.b)
	e.a.sendFn = drops
	e.a.price, e.b.price = gwei(100), gwei(100)
	if refusal == "funds" {
		pool.balance = pol(1) // 0.1 POL: the full limit costs 0.48, the small one 0.048
	} else {
		pool.feeCap = pol(1)
	}
	unpaused(e.a, e.b)
	return e, pool
}

// A source that takes the full limit and drops it delays the small offer by pauseReplaceAfter, and no more.
func TestPauseUnknownStateLowFunds(t *testing.T) {
	for _, refusal := range []string{"funds", "cap"} {
		e, pool := lowFunds(t, refusal)
		s := e.restarted(t, NewMemorySentLog())
		later := clock(s)
		for range 3 { // the full one had a source to take it: it gets time to be mined
			if lanes := pauseOnce(t, s); len(pool.held) != 0 || lanes[1].Gas != maxPauseGas {
				t.Fatalf("%s: %+v", refusal, lanes)
			}
			later(9 * time.Second)
		}
		later(4 * time.Second)
		lanes := pauseOnce(t, s)
		pool.is(t, 120, minPauseGas)
		if refusal == "funds" && !lanes[1].ShortOfFunds || lanes[1].Err != nil || lanes[1].Gas != minPauseGas {
			t.Fatalf("%s: %+v", refusal, lanes[1])
		}
		// offered again, the price does not climb on every call
		pauseOnce(t, s)
		pool.is(t, 120, minPauseGas)
	}
	// no source takes the full limit: the small one in the same round
	e := submitEnv(t)
	a, b := newTxPool(e.a), newTxPool(e.b)
	e.a.price, e.b.price = gwei(100), gwei(100)
	a.balance, b.balance = pol(1), pol(1)
	unpaused(e.a, e.b)
	pauseOnce(t, e.restarted(t, NewMemorySentLog()))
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

// The small transaction never outbids the full one that is out, which no node then replaces with it.
func TestPauseSmallNeverOutbidsTheFullOne(t *testing.T) {
	e, pool := lowFunds(t, "funds")
	s := e.restarted(t, NewMemorySentLog())
	later := clock(s)
	pauseOnce(t, s) // taken at 120 gwei
	e.b.price = gwei(400)
	later(pauseReplaceAfter)
	pauseOnce(t, s)
	pool.is(t, 120, minPauseGas)
}

// The time of the first acceptance outlasts a restart.
func TestPauseWaitSurvivesRestart(t *testing.T) {
	e, pool := lowFunds(t, "funds")
	log := NewMemorySentLog()
	pauseOnce(t, e.restarted(t, log))
	s := e.restarted(t, log)
	clock(s)(pauseReplaceAfter)
	pauseOnce(t, s)
	pool.is(t, 120, minPauseGas)
}

// The small limit is not offered for a vault every answering source shows paused; one source saying so alone does
// not hold it back.
func TestPauseSmallNotForAPausedVault(t *testing.T) {
	for _, c := range []struct {
		a, b  bool
		small bool
	}{{true, true, false}, {true, false, true}} {
		e, pool := lowFunds(t, "funds")
		e.a.set("paused", c.a)
		e.b.set("paused", c.b)
		s := e.restarted(t, NewMemorySentLog())
		later := clock(s)
		pauseOnce(t, s)
		later(pauseReplaceAfter)
		pauseOnce(t, s)
		if got := len(pool.held) == 1; got != c.small {
			t.Fatal(c.a, c.b, got)
		}
	}
}
