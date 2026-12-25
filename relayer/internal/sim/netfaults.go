package sim

import (
	"context"
	"fmt"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// What a real network does to the transactions and the node of one relayer, for the stress tests: a transaction that is
// lost, late, applied twice or whose answer is lost, and a node that is behind.

// FateKind is what becomes of one transaction of a relayer.
type FateKind int

const (
	Land         FateKind = iota // applied, with its answer
	LandUnknown                  // applied, the answer is lost
	Lose                         // never applied, the answer is credits.ErrOutcomeUnknown
	Late                         // applied after Fate.After, the answer is credits.ErrOutcomeUnknown
	LandTwice                    // a relay or mint that is applied twice; the second answer is not seen
	RefuseUnsent                 // never sent: the node does not take it (an error that is no unknown outcome)
)

// Fate is the outcome of one send.
type Fate struct {
	Kind  FateKind
	After time.Duration
}

type lateTx struct {
	at  time.Time
	run func()
}

type nodeLag struct {
	models map[cert.Target]model
	at     time.Time
	// told: the node knows the round the network is at
	told bool
}

// SetFate has fn decide what becomes of every transaction a relayer sends (nil: all land). It runs under the world's
// lock and must not call the world.
func (w *World) SetFate(fn func(i int, method string) Fate) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.fate = fn
}

// LagNode stops the node of identity i where it is: it answers the state and the head of now until UnlagNode, while
// its transactions reach the network. told: it says the network's round, as a node that is catching up.
func (w *World) LagNode(i int, told bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lag == nil {
		w.lag = map[int]*nodeLag{}
	}
	l := &nodeLag{models: map[cert.Target]model{}, at: w.Clock.Now(), told: told}
	for t, m := range w.models {
		l.models[t] = cloneModel(m)
	}
	w.lag[i] = l
}

// UnlagNode has the node of identity i follow the network again.
func (w *World) UnlagNode(i int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.lag, i)
}

// enter shows the world as the node of identity i has it, until the returned function runs. The caller holds the lock.
func (w *World) enter(i int) (leave func()) {
	l := w.lag[i]
	if l == nil {
		return func() {}
	}
	models := w.models
	w.models, w.frozen = l.models, &l.at
	return func() { w.models, w.frozen = models, nil }
}

// live shows the network itself to a transaction of a node that is behind.
func (w *World) live(i int) (leave func()) {
	l := w.lag[i]
	if l == nil || w.frozen == nil {
		return func() {}
	}
	// the network's models are those enter put aside
	lagged, at := w.models, w.frozen
	w.models, w.frozen = w.real, nil
	return func() { w.models, w.frozen = lagged, at }
}

// after runs what is due up to now, in order; the clock stands at each one's time.
func (w *World) after(d time.Duration) {
	end := w.Clock.Now().Add(d)
	for {
		w.mu.Lock()
		next := -1
		for k, x := range w.late {
			if !x.at.After(end) && (next < 0 || x.at.Before(w.late[next].at)) {
				next = k
			}
		}
		if next < 0 {
			w.mu.Unlock()
			w.Clock.Advance(end.Sub(w.Clock.Now()))
			return
		}
		x := w.late[next]
		w.late = append(w.late[:next:next], w.late[next+1:]...)
		w.Clock.Advance(max(0, x.at.Sub(w.Clock.Now())))
		x.run()
		w.mu.Unlock()
	}
}

// chainOf is the node of one identity: it is behind when LagNode says so.
type chainOf struct {
	chain
	i int
}

// ChainOf is the node of identity i, Chain that of everyone.
func (w *World) ChainOf(i int) credits.Chain { return chainOf{chain{w}, i} }

func (c chainOf) Sync(context.Context) (credits.SyncInfo, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	round := c.w.headSeq()
	leave := c.w.enter(c.i)
	defer leave()
	h := c.w.headSeq()
	if l := c.w.lag[c.i]; l == nil || !l.told {
		round = h
	}
	return credits.SyncInfo{LastBlock: h, CurrRound: round}, nil
}

func (c chainOf) Block(_ context.Context, seq int64) (credits.Block, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	defer c.w.enter(c.i)()
	if seq < 0 || seq > c.w.headSeq() {
		return credits.Block{}, fmt.Errorf("%w: block %d", credits.ErrNotFound, seq)
	}
	return c.w.block(seq), nil
}

func (c chainOf) Blocks(_ context.Context, from int64, limit int) ([]credits.Block, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	defer c.w.enter(c.i)()
	return c.w.blocks(from, limit)
}

func (c chainOf) ContractTxs(_ context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	defer c.w.enter(c.i)()
	return c.w.contractTxs(contract, offset, limit)
}
