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
	e := &Env{Chain: c, Cfg: config.Config{}}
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
	sent int
}

func (p *pauseToken) Pause(context.Context) (contracts.PauseState, error) {
	return contracts.PauseState{}, nil
}

func (p *pauseToken) PauseCall(context.Context, string) error { p.sent++; return nil }

func TestStrangersRowsDoNotStopThePauseSearch(t *testing.T) {
	now := int64(1) << 40
	for _, done := range []int64{now - (pauseRetry + time.Hour).Milliseconds(), 0} {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(filepath.Join(dir, "s.db"), store.Identity{ChainID: 1,
			Registry: [32]byte{1}, NodeWallet: [32]byte{2}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		if err := st.SetCursor(curTokenDone, uint64(done)); err != nil {
			t.Fatal(err)
		}
		token := &pauseToken{}
		e := &Env{Chain: &floodedChain{flood: pauseScanPages*wdPage + 500}, Cfg: config.Config{}, Store: st,
			Ten: contracts.Ten{Token: token}, Clock: clock.System{}}
		if _, err := e.pausedWithin(context.Background(), now); !errors.Is(err, errHistoryTooLong) {
			t.Fatal("not read to the end is not the same as not found:", err)
		}
		if err := e.pauseToken(context.Background(), "x", true, false, now); err != nil {
			t.Fatal(err)
		}
		// a success noted is not forgotten; without one the pause goes out
		got, err := st.Cursor(curTokenDone)
		if err != nil {
			t.Fatal(err)
		}
		if done != 0 && (token.sent != 0 || got != uint64(done)) || done == 0 && token.sent != 1 {
			t.Fatal(done, token.sent, got)
		}
	}
}

func TestABackdatedForeignRowEndsNoPauseSearch(t *testing.T) {
	now := int64(1) << 40
	me := [32]byte{2}
	e := &Env{Cfg: config.Config{}, Self: SelfInfo{NodeWallet: me}, Chain: &floodedChain{below: []credits.ContractTx{
		{Source: [32]byte{9: 9}, TimeMs: 1},
		{Source: me, Kind: credits.KindCall, Method: "pause", State: credits.StateSuccess, StateTx: credits.TxID{Seq: 2}, TimeMs: now - 1000}}}}
	if at, err := e.pausedWithin(context.Background(), now); err != nil || at != now-1000 {
		t.Fatal(at, err)
	}
}
