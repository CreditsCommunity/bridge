// The gate (spec 7.5, "The money lane and its gate"): it holds the verdict of the last finished run of the guard and
// is the only way to a signature of a certificate, a claim or a vault update. A pause is not asked: it lowers risk
// and follows a revocation at once.
package relayer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// verdictLife is how long a verdict is good for, from the start of its reading.
const verdictLife = 60 * time.Second

// operatorRead bounds the reading of the head before an operator's signature.
const operatorRead = 10 * time.Second

// ErrRefused is a signature the gate does not allow now. A step that gets it has not failed: its next run takes the
// new values.
var ErrRefused = errors.New("relayer: no verdict allows this signature now")

// verdict is what one finished run of the guard leaves. It is never changed once published.
type verdict struct {
	id uint64
	// began is the start of the reading, by the monotonic clock of the gate.
	began time.Duration
	// env are the values read, copied; its head is H and its Finalized the finalized Polygon block.
	env *loops.Env
	ok  bool // the watchdog passed
}

func (v *verdict) head() int64 { return v.env.Health.Head }

type gate struct {
	// mu is held for reading while a signature is made: only the check and the ECDSA signature run under it.
	mu      sync.RWMutex
	cur     *verdict
	ids     uint64
	revoked uint64
	now     func() time.Duration
	// lastBegan is that of the last verdict published; late counts the runs in a row during which it ran out.
	lastBegan time.Duration
	published bool
	late      int
	// before, when set, runs before each signature asks the gate (tests).
	before atomic.Pointer[func()]
}

// monotonic is the time since the gate was made, which a change of the wall clock does not move: by the clock's own
// monotonic reading where it has one, else by Sub, which uses the monotonic part of time.Now.
func monotonic(c clock.Clock) func() time.Duration {
	if m, ok := c.(interface{ Mono() time.Duration }); ok {
		return m.Mono
	}
	start := c.Now()
	return func() time.Duration { return c.Now().Sub(start) }
}

// lateRuns is how many runs of the guard in a row make AlarmVerdictLate.
const lateRuns = 3

// AlarmVerdictLate stands while the runs of the guard take so long that the verdict runs out before the next one:
// nothing is signed in between.
const AlarmVerdictLate = "verdict-late"

func (g *gate) lateRuns() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.late
}

// revocations counts the revocations made; a run of the guard takes it at its start and gives it to publish.
func (g *gate) revocations() uint64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.revoked
}

// publish makes v the verdict, unless a revocation was made since the run that read it began.
func (g *gate) publish(v *verdict, since uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.revoked != since {
		return false
	}
	g.ids++
	v.id, g.cur = g.ids, v
	// late: the run took longer than a verdict lasts, or the one before ran out while it was under way
	now, out := g.now(), g.lastBegan+verdictLife
	if now-v.began > verdictLife || g.published && out >= v.began && out < now {
		g.late++
	} else {
		g.late = 0
	}
	g.lastBegan, g.published = v.began, true
	return true
}

// revoke ends the verdict, and that of a run of the guard that is under way. It returns only when no signature is
// being made.
func (g *gate) revoke(string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cur = nil
	g.revoked++
}

// drop ends the verdict and leaves the run under way its own: the watchdog's first failure, after which the run
// publishes its verdict as failed.
func (g *gate) drop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cur = nil
}

func (g *gate) fresh(v *verdict) bool {
	age := g.now() - v.began
	return age >= 0 && age <= verdictLife
}

// current is the verdict; false: there is none, it is revoked, or it is older than verdictLife.
func (g *gate) current() (*verdict, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.cur == nil || !g.fresh(g.cur) {
		return nil, false
	}
	return g.cur, true
}

// sign runs f under the read lock, only if the verdict id is the current one and not too old and allows says so.
func (g *gate) sign(id uint64, allows func(*verdict) bool, f func() error) error {
	if h := g.before.Load(); h != nil {
		(*h)()
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if v := g.cur; v == nil || v.id != id || !g.fresh(v) || allows != nil && !allows(v) {
		return ErrRefused
	}
	return f()
}

// ---- the signers --------------------------------------------------------------------------------

// gated signs d under verdict id, with the health of the reading of the step that asks: the node in sync and no block
// uncertain within proofDepth (spec 7.5 condition 3).
func (r *Relayer) gated(id uint64, health *credits.Health, allows func(*verdict) bool, d [32]byte) (sig [65]byte,
	err error) {
	if r.watchOnly.Load() || health == nil {
		return sig, ErrRefused
	}
	err = r.gate.sign(id, allows, func() error {
		if !health.SafeToSign(health.Head - r.d.Cfg.Credits.Confirmations) {
			return ErrRefused
		}
		sig, err = r.d.Signer.SignDigest(d)
		return err
	})
	return sig, err
}

// operatorSigner is the signer of an operator's command: it reads the node's head when it signs, as the guard's own
// reading does not stand once its next run has begun.
type operatorSigner struct {
	r    *Relayer
	e    *loops.Env
	id   uint64
	head int64
}

func (s operatorSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s operatorSigner) SignDigest(d [32]byte) ([65]byte, error) {
	ctx, cancel := context.WithTimeout(s.r.base, operatorRead)
	defer cancel()
	if err := s.e.Rehead(ctx, s.head); err != nil {
		return [65]byte{}, errors.Join(ErrRefused, err)
	}
	s.r.revokeIfBack(s.e.Health)
	return s.r.gated(s.id, &s.e.Health, nil, d)
}

// envSigner is the signer of one step's Env: it signs under the verdict the step began with.
type envSigner struct {
	r  *Relayer
	e  *loops.Env
	id uint64
}

func (s envSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s envSigner) SignDigest(d [32]byte) ([65]byte, error) {
	return s.r.gated(s.id, &s.e.Health, nil, d)
}

// stamp is the verdict a step's context carries to the pipeline, and the step's Env.
type stamp struct {
	id uint64
	e  *loops.Env
}

type stampKey struct{}

func withStamp(ctx context.Context, id uint64, e *loops.Env) context.Context {
	return context.WithValue(ctx, stampKey{}, stamp{id, e})
}

// signer is the pipeline's: it signs only as bound to the context of a step.
type signer struct{ r *Relayer }

func (s signer) Address() common.Address { return s.r.d.Signer.Address() }

func (s signer) SignDigest([32]byte) ([65]byte, error) { return [65]byte{}, ErrRefused }

// Bind implements pipeline.Binder. Under a verdict that did not pass only Burn, SignerSet and what may lower risk
// are signed (the steps judge the risk; spec 7.5).
func (s signer) Bind(ctx context.Context, t cert.Type) pipeline.Signer {
	st, _ := ctx.Value(stampKey{}).(stamp)
	return boundSigner{s.r, st, t}
}

type boundSigner struct {
	r  *Relayer
	st stamp
	t  cert.Type
}

func (s boundSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s boundSigner) SignDigest(d [32]byte) ([65]byte, error) {
	var health *credits.Health
	if s.st.e != nil {
		health = &s.st.e.Health
	}
	return s.r.gated(s.st.id, health, func(v *verdict) bool {
		switch s.t {
		case cert.Burn, cert.SignerSet, cert.Decision, cert.Slashed:
			return true
		}
		return v.ok
	}, d)
}

// ---- the verdict of this relayer ----------------------------------------------------------------

// last is the published verdict, also when it is too old to sign under.
func (g *gate) last() (*verdict, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cur, g.cur != nil
}

// revokeIfBack revokes the verdict when a reading h says that blocks it may name are gone: a head below its H, or a
// block seen uncertain since.
func (r *Relayer) revokeIfBack(h credits.Health) {
	v, ok := r.gate.last()
	if !ok || h.Head == 0 {
		return
	}
	if h.Head < v.head() || h.LastUncertain > v.env.Health.LastUncertain {
		r.log.Warn("the verdict is revoked: the head went back or a block is uncertain", "head", h.Head,
			"of", v.head(), "uncertain", h.LastUncertain)
		r.gate.revoke("head")
	}
}

// onlyLater reports that every error of err is the pipeline's full queue or a signature the gate refused: what they
// are about is queued later.
func onlyLater(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			if !onlyLater(e) {
				return false
			}
		}
		return true
	}
	return errors.Is(err, pipeline.ErrQueueFull) || errors.Is(err, ErrRefused)
}
