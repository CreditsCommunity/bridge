package loops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// floodedChain is a history in which strangers' rows, as many as they like, lie above those of the test.
type floodedChain struct {
	credits.Chain
	flood int64
	below []credits.ContractTx
}

func (c *floodedChain) ContractTxs(_ context.Context, _ [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	var out []credits.ContractTx
	for i := offset; i < offset+limit && i < c.flood+int64(len(c.below)); i++ {
		if i >= c.flood {
			out = append(out, c.below[i-c.flood])
			continue
		}
		out = append(out, credits.ContractTx{ID: credits.TxID{Seq: 1 << 30}, Source: [32]byte{9: 9}, TimeMs: 1 << 50})
	}
	return out, nil
}

func TestStrangersRowsDoNotHideAMint(t *testing.T) {
	id := int64(7)
	c := &floodedChain{flood: historyPages*orderPage + 500, below: []credits.ContractTx{{Kind: credits.KindCall,
		Method: "mint", State: credits.StateSuccess, StateTx: credits.TxID{Seq: 55},
		Params: []*general.Variant{{VLong: &id}}}}}
	e := &Env{Chain: c, Cfg: config.Config{}, Limit: (&limits{}).limit}
	for step := 0; step < 3; step++ {
		got, err := e.mintBlocks(context.Background(), []uint64{7})
		if err != nil {
			t.Fatal(err)
		}
		if got[7] == 55 {
			return
		}
		c.flood += 100 // more arrive between the steps
	}
	t.Fatal("the mint is never found")
}

type pauseToken struct {
	contracts.Token
	sent         int
	err, readErr error
	ctx          context.Context // of the last PauseCall
}

func (p *pauseToken) Pause(context.Context) (contracts.PauseState, error) {
	return contracts.PauseState{}, p.readErr
}

func (p *pauseToken) PauseCall(ctx context.Context, _ string) error {
	p.sent++
	p.ctx = ctx
	return p.err
}

func TestStrangersRowsDoNotStopThePauseSearch(t *testing.T) {
	now := int64(1) << 40
	noted := now - (pauseRetry + time.Hour).Milliseconds()
	me := [32]byte{2}
	landed := []credits.ContractTx{{Source: me, Kind: credits.KindCall, Method: "pause", State: credits.StateSuccess,
		StateTx: credits.TxID{Seq: 2}, TimeMs: noted}}
	flooded := &floodedChain{flood: pauseScanPages*wdPage + 500}
	for _, c := range []struct {
		name  string
		done  int64
		chain *floodedChain
		// sent after the first step, another within pauseRetry and another after it
		sent [3]int
	}{
		{"noted, its block replaced, flooded", noted, flooded, [3]int{1, 1, 2}},
		{"nothing noted, flooded", 0, flooded, [3]int{1, 1, 2}},
		{"noted and landed", noted, &floodedChain{below: landed}, [3]int{0, 0, 0}},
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
		token := &pauseToken{err: contracts.ErrRefused}
		e := &Env{Chain: c.chain, Cfg: config.Config{}, Store: st, Self: SelfInfo{NodeWallet: me},
			Ten: contracts.Ten{Token: token}, Clock: clock.System{}, Limit: (&limits{}).limit}
		for i, at := range []int64{now, now + 1000, now + pauseRetry.Milliseconds() + 1000} {
			err := e.pauseToken(context.Background(), "x", true, false, at)
			if err != nil && !errors.Is(err, contracts.ErrRefused) {
				t.Fatal(c.name, err)
			}
			if token.sent != c.sent[i] {
				t.Fatal(c.name, "step", i, "sent", token.sent)
			}
		}
		// the refused calls note no success and forget none
		got, err := st.Cursor(curTokenDone)
		if err != nil || got != uint64(c.done) {
			t.Fatal(c.name, got, err)
		}
		if _, err := e.pausedWithin(context.Background(), now); c.chain == flooded && !errors.Is(err, errHistoryTooLong) {
			t.Fatal("not read to the end is not the same as not found:", err)
		}
	}
}

func TestABackdatedForeignRowEndsNoPauseSearch(t *testing.T) {
	now := int64(1) << 40
	me := [32]byte{2}
	e := &Env{Cfg: config.Config{}, Limit: (&limits{}).limit, Self: SelfInfo{NodeWallet: me}, Chain: &floodedChain{below: []credits.ContractTx{
		{Source: [32]byte{9: 9}, TimeMs: 1},
		{Source: me, Kind: credits.KindCall, Method: "pause", State: credits.StateSuccess, StateTx: credits.TxID{Seq: 2}, TimeMs: now - 1000}}}}
	if at, err := e.pausedWithin(context.Background(), now); err != nil || at != now-1000 {
		t.Fatal(at, err)
	}
}
