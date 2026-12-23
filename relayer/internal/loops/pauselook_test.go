package loops

import (
	"context"
	"os"
	"path/filepath"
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
}

func (w *watchedToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	return w.watch.State(ctx, contracts.PauseSource{History: w.chain,
		Members: func(context.Context) ([][32]byte, error) { return nil, nil },
		Read:    func(context.Context) (contracts.PauseState, error) { return contracts.PauseState{}, nil },
		Now:     func(context.Context) (int64, error) { return 1 << 40, nil }})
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
		token := &watchedToken{chain: c.chain}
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
		if c.critical && took > limit+500*time.Millisecond {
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
