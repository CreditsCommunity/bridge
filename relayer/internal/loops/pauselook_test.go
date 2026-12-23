package loops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// slowChain takes every to answer a page.
type slowChain struct {
	*floodedChain
	every time.Duration
}

func (c slowChain) ContractTxs(ctx context.Context, k [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	select {
	case <-time.After(c.every):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.floodedChain.ContractTxs(ctx, k, offset, limit)
}

// watchedToken reads Token's pause as the real one does, from its history; the state it reads shows none.
type watchedToken struct {
	pauseToken
	chain credits.Chain
	watch contracts.PauseWatch
	scan  time.Duration
	// read, when not nil, is the paid getPause
	read  func(context.Context) (contracts.PauseState, error)
	mu    sync.Mutex
	reads int
}

func (w *watchedToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	return w.watch.State(ctx, contracts.PauseSource{History: w.chain, ScanLimit: w.scan,
		Members: func(context.Context) ([][32]byte, error) { return nil, nil },
		Read: func(ctx context.Context) (contracts.PauseState, error) {
			w.mu.Lock()
			w.reads++
			read := w.read
			w.mu.Unlock()
			if read == nil {
				return contracts.PauseState{}, nil
			}
			return read(ctx)
		},
		Now: func(context.Context) (int64, error) { return 1 << 40, nil }})
}

func TestACriticalPauseDoesNotWaitForTheHistory(t *testing.T) {
	now := int64(1) << 40
	noted := now - (pauseRetry + time.Hour).Milliseconds()
	me := [32]byte{2}
	landed := []credits.ContractTx{{Source: me, Kind: credits.KindCall, Method: "pause", State: credits.StateSuccess,
		StateTx: credits.TxID{Seq: 2}, TimeMs: noted}}
	const limit = time.Second
	defer func(d time.Duration) { pauseLook = d }(pauseLook)
	pauseLook = limit
	defer func(d time.Duration) { pauseStateWait = d }(pauseStateWait)
	pauseStateWait = limit
	for _, c := range []struct {
		name     string
		critical bool
		done     int64
		chain    slowChain
		sent     int
	}{
		{"flooded, a pause noted", true, noted, slowChain{&floodedChain{flood: 1 << 30}, 200 * time.Millisecond}, 1},
		{"flooded, none noted", true, 0, slowChain{&floodedChain{flood: 1 << 30}, 200 * time.Millisecond}, 1},
		{"landed, on the first page", true, noted, slowChain{&floodedChain{below: landed}, 200 * time.Millisecond}, 0},
		{"not critical reads on", false, noted, slowChain{&floodedChain{flood: (pauseScanPages - 1) * wdPage,
			below: landed}, 10 * time.Millisecond}, 0},
	} {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(filepath.Join(dir, "s.db"), store.Identity{ChainID: 1, Registry: [32]byte{1},
			NodeWallet: me})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		if err := st.SetCursor(curTokenDone, uint64(c.done)); err != nil {
			t.Fatal(err)
		}
		// more than a page takes, so that the newest rows are in when the scan is cut off
		token := &watchedToken{chain: c.chain, scan: limit / 2}
		e := &Env{Chain: c.chain, Cfg: config.Config{}, Store: st, Self: SelfInfo{NodeWallet: me},
			Ten: contracts.Ten{Token: token}, Clock: clock.System{}}
		start := time.Now()
		if err := e.pauseToken(context.Background(), "x", c.critical, false, now); err != nil {
			t.Fatal(c.name, err)
		}
		took := time.Since(start)
		if token.sent != c.sent {
			t.Fatal(c.name, "sent", token.sent)
		}
		// each of the history and the state has its limit; the rest is slack for a busy machine
		if c.critical && took > 3*limit {
			t.Fatal(c.name, "took", took)
		}
	}
	// ctl pause and ctl status have the same limit
	e := &Env{Chain: slowChain{&floodedChain{flood: 1 << 30}, 200 * time.Millisecond}, Cfg: config.Config{},
		Clock: clock.System{}}
	start := time.Now()
	if next, err := TokenPauseNext(context.Background(), e); err == nil || next != 0 || time.Since(start) > 2*limit {
		t.Fatal("ctl pause:", next, err, time.Since(start))
	}
}

// pauseEnv is a relayer about to pause Token, with done noted as the last pause that succeeded.
func pauseEnv(t *testing.T, chain credits.Chain, token contracts.Token, done int64) *Env {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	me := [32]byte{2}
	st, err := store.Open(filepath.Join(dir, "s.db"), store.Identity{ChainID: 1, Registry: [32]byte{1}, NodeWallet: me})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetCursor(curTokenDone, uint64(done)); err != nil {
		t.Fatal(err)
	}
	return &Env{Chain: chain, Cfg: config.Config{}, Store: st, Self: SelfInfo{NodeWallet: me},
		Ten: contracts.Ten{Token: token}, Clock: clock.System{}}
}

// shortLimits are the limits of a pause, scaled down: 200 ms for 2 s, 1 s for 10 s, 2 s for 60 s.
func shortLimits(t *testing.T) {
	look, wait, end := pauseLook, pauseStateWait, pauseReadEnd
	pauseLook, pauseStateWait, pauseReadEnd = 200*time.Millisecond, time.Second, 2*time.Second
	t.Cleanup(func() { pauseLook, pauseStateWait, pauseReadEnd = look, wait, end })
}

// otherPause is a full pause of somebody else, which this relayer adds nothing to.
var otherPause = contracts.PauseState{Kind: 2, By: [32]byte{7: 7}, HasBy: true, FullUntilMs: -1}

// after answers p after d, unless ctx ends first: the call may have cost its fee then.
func after(d time.Duration, p contracts.PauseState) func(context.Context) (contracts.PauseState, error) {
	return func(ctx context.Context) (contracts.PauseState, error) {
		select {
		case <-time.After(d):
			return p, nil
		case <-ctx.Done():
			return contracts.PauseState{}, fmt.Errorf("%w: %w", credits.ErrOutcomeUnknown, ctx.Err())
		}
	}
}

func TestASlowStateReadOfACriticalPause(t *testing.T) {
	shortLimits(t)
	now := int64(1) << 40
	chain := &floodedChain{}

	// slower than the history's limit: it is waited for, and it decides
	token := &watchedToken{chain: chain, read: after(400*time.Millisecond, otherPause)}
	e := pauseEnv(t, chain, token, 0)
	if err := e.pauseToken(context.Background(), "x", true, false, now); err != nil || token.sent != 0 {
		t.Fatal("sent needlessly:", token.sent, err)
	}

	// one that never answers: sent after its limit, one read at a time, and no back-off from it
	token = &watchedToken{chain: chain, read: after(time.Hour, otherPause)}
	e = pauseEnv(t, chain, token, 0)
	start := time.Now()
	err := e.pauseToken(context.Background(), "x", true, false, now)
	if token.sent != 1 || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) < time.Second ||
		time.Since(start) > 2*time.Second {
		t.Fatal(token.sent, err, time.Since(start))
	}
	_ = e.pauseToken(context.Background(), "x", true, false, now+1)
	token.mu.Lock()
	reads := token.reads
	token.read = nil
	token.mu.Unlock()
	if reads != 1 {
		t.Fatal("reads at once:", reads)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := token.Pause(context.Background()); err != nil {
		t.Fatal("in back-off after a read that was given up:", err)
	}
}

func TestAFailedStateReadHoldsNoCriticalPauseBack(t *testing.T) {
	now := int64(1) << 40
	noted := now - (pauseRetry + time.Hour).Milliseconds()
	token := &pauseToken{readErr: contracts.ErrPauseBackoff}
	e := pauseEnv(t, &floodedChain{}, token, noted)
	err := e.pauseToken(context.Background(), "x", true, false, now)
	if token.sent != 1 || !errors.Is(err, contracts.ErrPauseBackoff) {
		t.Fatal("the noted pause was lost:", token.sent, err)
	}
	// curTokenTry bounds the tries
	_ = e.pauseToken(context.Background(), "x", true, false, now+1000)
	if token.sent != 1 {
		t.Fatal(token.sent)
	}
}

func TestTheStateDecidesUnderAFlood(t *testing.T) {
	shortLimits(t)
	now := int64(1) << 40
	chain := slowChain{&floodedChain{flood: 1 << 30}, 50 * time.Millisecond}
	token := &watchedToken{chain: chain, scan: 200 * time.Millisecond, read: after(0, otherPause)}
	e := pauseEnv(t, chain, token, 0)
	start := time.Now()
	if err := e.pauseToken(context.Background(), "x", true, false, now); err != nil || token.sent != 0 ||
		time.Since(start) > time.Second {
		t.Fatal(token.sent, err, time.Since(start))
	}
}

func TestAStateReadEndsWithTheRelayer(t *testing.T) {
	shortLimits(t)
	pauseStateWait, pauseReadEnd = 50*time.Millisecond, time.Hour
	base, stop := context.WithCancel(context.Background())
	defer stop()
	token := &watchedToken{chain: &floodedChain{}, read: after(time.Hour, otherPause)}
	e := pauseEnv(t, &floodedChain{}, token, 0)
	e.Reads = NewPauseReads(base)
	_ = e.pauseToken(context.Background(), "x", true, false, 1<<40)
	stop()
	done := make(chan struct{})
	go func() { e.Reads.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the read outlives the relayer")
	}
}
