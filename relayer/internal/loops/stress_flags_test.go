package loops_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// laggingMint is Mint on a node that takes a while for each getter, with 256 minted ids.
type laggingMint struct {
	mintTen
	each time.Duration
	top  *uint64
}

func (s laggingMint) Window(ctx context.Context) (contracts.Window, error) {
	w, err := s.mintTen.Window(ctx)
	w.MintedBelow, w.MintedAbove = 256, 256
	return w, err
}

func (s laggingMint) MintRecord(ctx context.Context, id uint64) (contracts.MintRecord, error) {
	select {
	case <-ctx.Done():
		return contracts.MintRecord{}, ctx.Err()
	case <-time.After(s.each):
	}
	*s.top = max(*s.top, id)
	return contracts.MintRecord{ID: id}, nil
}

// Fault S3-2, found by stress-load (n=100, 7 relayers): FlagStep reads the last 256 Mint records in one pass, one after
// the other, and keeps nothing of a pass its deadline (20 s) cut. On a node that needs more than 78 ms a record it
// never ends: from then on this relayer signs no flag and no status update, and each run begins at the first record.
func TestStressFlagStepGetsOnOnASlowNode(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	var top uint64
	// a hundredth of the real times: 0.2 s for a pass of 256 records at 1 ms
	e.L.Ten.Mint = laggingMint{e.L.Ten.Mint, time.Millisecond, &top}
	for range 10 {
		c.W.Advance(5 * time.Minute)
		must(t, c.W.PrimeStore(e.Store, 200))
		e.refresh(t)
		short, cancel := context.WithTimeout(ctx, loops.StepLimit/100)
		err := loops.FlagStep(short, e.L)
		cancel()
		if err == nil {
			return
		}
	}
	t.Fatalf("ten runs, none ended; the last record ever read is %d of 255", top)
}

// laggingRegistry is Registry on a node that takes a while for each status, and notes whose it was asked for.
type laggingRegistry struct {
	contracts.Registry
	each  time.Duration
	mu    *sync.Mutex
	asked map[[32]byte]bool
}

func (s laggingRegistry) RelayerStatus(ctx context.Context, node [32]byte) (cert.StatusValues, bool, error) {
	select {
	case <-ctx.Done():
		return cert.StatusValues{}, false, ctx.Err()
	case <-time.After(s.each):
	}
	s.mu.Lock()
	s.asked[node] = true
	s.mu.Unlock()
	return s.Registry.RelayerStatus(ctx, node)
}

// Review F3-1: StatusStep kept nothing of a pass its deadline cut, like FlagStep (S3-2): with more former wallets than
// one step visits (128) and a slow node, each run began at the same wallet and the ones behind it were never read.
func TestStressStatusStepGetsThroughFormerWalletsOnASlowNode(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	const former = 300
	var book struct{ Wallets []string }
	for i := range former {
		w := [32]byte{0: 0xfe, 1: byte(i >> 8), 2: byte(i)}
		book.Wallets = append(book.Wallets, base58.Encode(w[:]))
	}
	raw, err := json.Marshal(book)
	must(t, err)
	must(t, e.Store.PutReport("facts/wallets/status", raw))
	asked := map[[32]byte]bool{}
	var mu sync.Mutex
	e.L.Ten.Registry = laggingRegistry{e.L.Ten.Registry, 2 * time.Millisecond, &mu, asked}
	count := func() (n int) {
		mu.Lock()
		defer mu.Unlock()
		for w := range asked {
			if w[0] == 0xfe {
				n++
			}
		}
		return n
	}
	for range 40 {
		c.W.Advance(5 * time.Minute)
		must(t, c.W.PrimeStore(e.Store, 200))
		e.refresh(t)
		short, cancel := context.WithTimeout(ctx, loops.StepLimit/200) // 50 statuses at most
		_ = loops.StatusStep(short, e.L)
		cancel()
		if count() == former {
			return
		}
	}
	t.Fatalf("forty runs, each cut: %d of %d former wallets were ever read", count(), former)
}
