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

// limits stands for the clock of the limits before a pause: none runs out until a test says so.
type limits struct {
	mu   sync.Mutex
	open map[time.Duration][]context.CancelFunc
	over map[time.Duration]bool // a limit of this length is over as soon as it is made
}

type limitKey struct{}

// running is one limit: a stepChain answers its pages under it, then ends it.
type running struct {
	answered int
	up       context.CancelFunc
}

func (l *limits) limit(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open = map[time.Duration][]context.CancelFunc{}
	}
	l.open[d] = append(l.open[d], cancel)
	if l.over[d] {
		cancel()
	}
	return context.WithValue(ctx, limitKey{}, &running{up: cancel}), cancel
}

// up ends the limits of length d, and those made from now until reset.
func (l *limits) up(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.over == nil {
		l.over = map[time.Duration]bool{}
	}
	l.over[d] = true
	for _, cancel := range l.open[d] {
		cancel()
	}
}

func (l *limits) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.over, l.open = nil, nil
}

// stepChain answers pages pages under each limit, then that limit's time is up. Without a limit it answers all.
type stepChain struct {
	*floodedChain
	pages int
	read  *int // pages answered
}

func (c stepChain) ContractTxs(ctx context.Context, k [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if b, ok := ctx.Value(limitKey{}).(*running); ok {
		if b.answered == c.pages {
			b.up()
		}
		b.answered++
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.read != nil {
		*c.read++
	}
	return c.floodedChain.ContractTxs(ctx, k, offset, limit)
}

// scanTime names the limit of Token's watch among limits; it is not one of loops'.
const scanTime = time.Millisecond

// watchedToken reads Token's pause as the real one does, from its history; the state it reads shows none.
type watchedToken struct {
	pauseToken
	chain credits.Chain
	watch contracts.PauseWatch
	lim   *limits // of the history's scan
	// read, when not nil, is the paid getPause
	read  func(context.Context) (contracts.PauseState, error)
	mu    sync.Mutex
	reads int
}

func (w *watchedToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	var scan func(context.Context) (context.Context, context.CancelFunc)
	if w.lim != nil {
		scan = func(ctx context.Context) (context.Context, context.CancelFunc) { return w.lim.limit(ctx, scanTime) }
	}
	return w.watch.State(ctx, contracts.PauseSource{History: w.chain, Limit: scan,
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
		Head: func(context.Context) (int64, error) { return 1 << 62, nil },
		Now:  func(context.Context) (int64, error) { return 1 << 40, nil }})
}

func TestACriticalPauseDoesNotWaitForTheHistory(t *testing.T) {
	now := int64(1) << 40
	noted := now - (pauseRetry + time.Hour).Milliseconds()
	me := [32]byte{2}
	landed := []credits.ContractTx{{Source: me, Kind: credits.KindCall, Method: "pause", State: credits.StateSuccess,
		StateTx: credits.TxID{Seq: 2}, TimeMs: noted}}
	for _, c := range []struct {
		name     string
		critical bool
		done     int64
		chain    stepChain
		sent     int
	}{
		{"flooded, a pause noted", true, noted, stepChain{floodedChain: &floodedChain{flood: 1 << 30}, pages: 1}, 1},
		{"flooded, none noted", true, 0, stepChain{floodedChain: &floodedChain{flood: 1 << 30}, pages: 1}, 1},
		{"nothing in time", true, noted, stepChain{floodedChain: &floodedChain{flood: 1 << 30}}, 1},
		{"landed, on the first page", true, noted, stepChain{floodedChain: &floodedChain{below: landed}, pages: 1}, 0},
		{"not critical reads on", false, noted, stepChain{floodedChain: &floodedChain{
			flood: (pauseScanPages - 1) * wdPage, below: landed}, pages: 1}, 0},
	} {
		lim := &limits{}
		c.chain.read = new(int)
		token := &watchedToken{chain: c.chain, lim: lim}
		e := pauseEnv(t, c.chain, token, c.done)
		e.Limit = lim.limit
		err := e.pauseToken(context.Background(), "x", c.critical, false, now)
		// a state that could not be read is reported; the pause goes out all the same
		if failed := c.chain.pages == 0; failed != (err != nil) {
			t.Fatal(c.name, err)
		}
		if token.sent != c.sent {
			t.Fatal(c.name, "sent", token.sent)
		}
		// a critical pause reads what each limit gives, of the watch's scan and of one look, and no more
		if c.critical && *c.chain.read > 2*c.chain.pages {
			t.Fatal(c.name, "read on:", *c.chain.read)
		}
		if !c.critical && *c.chain.read < pauseScanPages {
			t.Fatal(c.name, "read only", *c.chain.read)
		}
	}
	// ctl pause and ctl status have the same limit
	lim := &limits{}
	e := &Env{Chain: stepChain{floodedChain: &floodedChain{flood: 1 << 30}, pages: 3}, Cfg: config.Config{},
		Clock: clock.System{}, Limit: lim.limit}
	if next, err := TokenPauseNext(context.Background(), e); !errors.Is(err, context.Canceled) || next != 0 {
		t.Fatal("ctl pause:", next, err)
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
		Ten: contracts.Ten{Token: token}, Clock: clock.System{}, Limit: (&limits{}).limit}
}

// otherPause is a full pause of somebody else, which this relayer adds nothing to.
var otherPause = contracts.PauseState{Kind: 2, By: [32]byte{7: 7}, HasBy: true, FullUntilMs: -1}

// answers is a getPause that gives p once the limit of the history's look is over, so that it is not what cuts it.
func answers(lim *limits, p contracts.PauseState) func(context.Context) (contracts.PauseState, error) {
	return func(ctx context.Context) (contracts.PauseState, error) {
		lim.up(pauseLook)
		if err := ctx.Err(); err != nil {
			return contracts.PauseState{}, err
		}
		return p, nil
	}
}

// hangs is a getPause that the critical pause stops waiting for, and that ends only when ctx does: it may have cost
// its fee.
func hangs(lim *limits) func(context.Context) (contracts.PauseState, error) {
	return func(ctx context.Context) (contracts.PauseState, error) {
		lim.up(pauseStateWait)
		<-ctx.Done()
		return contracts.PauseState{}, fmt.Errorf("%w: %w", credits.ErrOutcomeUnknown, ctx.Err())
	}
}

func TestASlowStateReadOfACriticalPause(t *testing.T) {
	now := int64(1) << 40
	chain := &floodedChain{}

	// slower than the history's limit: it is waited for, and it decides
	lim := &limits{}
	token := &watchedToken{chain: chain, read: answers(lim, otherPause)}
	e := pauseEnv(t, chain, token, 0)
	e.Limit = lim.limit
	if err := e.pauseToken(context.Background(), "x", true, false, now); err != nil || token.sent != 0 {
		t.Fatal("sent needlessly:", token.sent, err)
	}

	// one that never answers: sent after its limit, one read at a time, and no back-off from it
	lim = &limits{}
	token = &watchedToken{chain: chain, read: hangs(lim)}
	e = pauseEnv(t, chain, token, 0)
	e.Limit = lim.limit
	err := e.pauseToken(context.Background(), "x", true, false, now)
	if token.sent != 1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(token.sent, err)
	}
	_ = e.pauseToken(context.Background(), "x", true, false, now+1)
	token.mu.Lock()
	reads := token.reads
	token.read = nil
	token.mu.Unlock()
	if reads != 1 {
		t.Fatal("reads at once:", reads)
	}
	lim.up(pauseReadEnd)
	e.Reads.Wait()
	lim.reset()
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
	now := int64(1) << 40
	lim := &limits{}
	chain := stepChain{floodedChain: &floodedChain{flood: 1 << 30}, pages: 1}
	token := &watchedToken{chain: chain, lim: lim, read: answers(lim, otherPause)}
	e := pauseEnv(t, chain, token, 0)
	e.Limit = lim.limit
	if err := e.pauseToken(context.Background(), "x", true, false, now); err != nil || token.sent != 0 {
		t.Fatal(token.sent, err)
	}
}

func TestAStateReadEndsWithTheRelayer(t *testing.T) {
	lim := &limits{}
	base, stop := context.WithCancel(context.Background())
	defer stop()
	token := &watchedToken{chain: &floodedChain{}, read: hangs(lim)}
	e := pauseEnv(t, &floodedChain{}, token, 0)
	e.Limit, e.Reads = lim.limit, NewPauseReads(base)
	_ = e.pauseToken(context.Background(), "x", true, false, 1<<40)
	stop()
	e.Reads.Wait() // a read that outlives the relayer hangs the test here
}
