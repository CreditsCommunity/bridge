package credits_test

import (
	"context"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// moving is a chain whose head grows while it is read, and answers each call after a random wait.
type moving struct {
	credits.Chain
	mu sync.Mutex
	c  *chain
}

func wait() { time.Sleep(time.Duration(rand.Intn(200)) * time.Microsecond) }

func (m *moving) Sync(ctx context.Context) (credits.SyncInfo, error) {
	wait()
	m.mu.Lock()
	if rand.Intn(3) == 0 {
		m.c.head++
	}
	s, err := m.c.Sync(ctx)
	m.mu.Unlock()
	wait() // the answer is on its way while the other watch reads a newer head
	return s, err
}

func (m *moving) Blocks(ctx context.Context, from int64, n int) ([]credits.Block, error) {
	wait()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.c.Blocks(ctx, from, n)
}

// locked is a hash store that two goroutines may use.
type locked struct {
	mu sync.Mutex
	s  *mem
}

func (l *locked) BlockHash(seq int64) ([]byte, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s.BlockHash(seq)
}

func (l *locked) PutBlockHash(seq int64, h []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s.PutBlockHash(seq, h)
}

func (l *locked) PruneBelow(seq int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s.PruneBelow(seq)
}

func (l *locked) UncertainSeq() (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s.UncertainSeq()
}

func (l *locked) SetUncertainSeq(seq int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s.SetUncertainSeq(seq)
}

// T15: two watches of one store, 1,000 updates at random times: no false uncertain block, and a real replacement is
// seen by both.
func TestTwoWatchesShareTheStoredHashes(t *testing.T) {
	c, s := newChain(400), newMem()
	seed(t, s, c)
	m, st := &moving{c: c}, &locked{s: s}
	now := func() time.Time {
		m.mu.Lock()
		defer m.mu.Unlock()
		return time.UnixMilli(c.timeMs(c.head))
	}
	a, b := credits.NewWatch(m, st, conf, depth, now), credits.NewWatch(m, st, conf, depth, now)
	b.Share(a)
	var wg sync.WaitGroup
	for _, w := range []*credits.Watch{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				h, err := w.Update(context.Background())
				if err != nil {
					t.Error(err)
					return
				}
				if h.LastUncertain != 0 {
					t.Error("a false uncertain block", h.LastUncertain, "at", h.Head)
					return
				}
				wait()
			}
		}()
	}
	wg.Wait()
	m.mu.Lock()
	at := c.head - 3
	c.replaced[at] = 1
	m.mu.Unlock()
	for _, w := range []*credits.Watch{a, b} {
		h := update(t, w)
		if h.LastUncertain < at {
			t.Fatal("the replacement was not seen", h.LastUncertain, at)
		}
	}
}
