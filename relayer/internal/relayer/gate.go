// The gate (spec 7.5, "The money lane and its gate"): it holds the verdict of the last finished run of the guard and
// is the only way to a signature of a certificate, a claim or a vault update. A pause is not asked: it lowers risk
// and follows a revocation at once.
package relayer

import (
	"context"
	"errors"
	"slices"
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
var ErrRefused = loops.ErrRefused

// verdict is what one finished run of the guard leaves. It is never changed once published.
type verdict struct {
	id uint64
	// began is the start of the reading, by the monotonic clock of the gate.
	began time.Duration
	// env are the values read, copied; its head is H and its Finalized the finalized Polygon block.
	env *loops.Env
	ok  bool // the watchdog passed
	// broke is gate.broke when it was published.
	broke uint64
}

func (v *verdict) head() int64 { return v.env.Health.Head }

type gate struct {
	// mu is held for reading while a signature is made: only the check and the ECDSA signature run under it.
	mu  sync.RWMutex
	cur *verdict
	ids uint64
	// revoked counts the revocations, which void the run of the guard under way; broke the revocations and drops,
	// after which no earlier verdict is signed under.
	revoked, broke uint64
	// recent are the verdicts published that are young enough to sign under; lastFail is the last one that did not
	// pass.
	recent   []*verdict
	lastFail uint64
	now      func() time.Duration
	// lastBegan is that of the last verdict published; late counts the runs in a row during which it ran out.
	lastBegan time.Duration
	published bool
	late      int
	// seen is the highest block seen uncertain that a verdict was published with or a revocation made for.
	seen int64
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
	v.id, v.broke, g.cur = g.ids, g.broke, v
	if !v.ok {
		g.lastFail = v.id
	}
	if v.env != nil {
		g.seen = max(g.seen, v.env.Health.LastUncertain)
	}
	g.recent = append(slices.DeleteFunc(g.recent, func(x *verdict) bool { return !g.fresh(x) }), v)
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
	g.broke++
}

// uncertain is the highest block seen uncertain that the gate knows of.
func (g *gate) uncertain() int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.seen
}

// know records that the revocation just made was for block u.
func (g *gate) know(u int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seen = max(g.seen, u)
}

// drop ends the verdict and leaves the run under way its own: the watchdog's first failure, after which the run
// publishes its verdict as failed, and what the guard's own reading finds of the verdict before it.
func (g *gate) drop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cur = nil
	g.broke++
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

// brokeAt is the count of revocations and drops that verdict id was published at; false: it is not held.
func (g *gate) brokeAt(id uint64) (uint64, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	i := slices.IndexFunc(g.recent, func(v *verdict) bool { return v.id == id })
	if i < 0 {
		return 0, false
	}
	return g.recent[i].broke, true
}

// currentSince is current, and none when something was revoked or dropped since the count broke, or when the verdict
// in force was read on a node not in sync.
func (g *gate) currentSince(broke uint64) (*verdict, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.cur == nil || !g.fresh(g.cur) || g.broke != broke || !g.cur.env.Health.Synced {
		return nil, false
	}
	return g.cur, true
}

// sign runs f under the read lock, only if the verdict id may still be signed under and allows says so of it and of
// the one in force. A step may finish under the verdict it began with after a newer one was published: while that
// verdict is at most verdictLife old, nothing was revoked or dropped since, and none published since allows less.
func (g *gate) sign(id uint64, allows func(*verdict) bool, f func() error) error {
	if h := g.before.Load(); h != nil {
		(*h)()
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	cur := g.cur
	i := slices.IndexFunc(g.recent, func(v *verdict) bool { return v.id == id })
	if cur == nil || i < 0 {
		return ErrRefused
	}
	own := g.recent[i]
	if !g.fresh(own) || own.broke != g.broke || own.ok && g.lastFail > own.id || !allows(own) || !allows(cur) {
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

// allows says of a verdict whether a signature for p may be made under it (spec 7.5 condition 4).
func (r *Relayer) allows(p loops.Purpose) func(*verdict) bool {
	return func(v *verdict) bool {
		switch p {
		case loops.ForClaim:
			return v.ok && v.env.ReleaseAllowed()
		case loops.ForDelayedClaim:
			return v.ok && v.env.ReleaseAllowed() && !v.env.SinglePause()
		case loops.ForRelease:
			return v.ok && !v.env.SuspicionOpen()
		case loops.ForSignerSet, loops.ForLowering, loops.ForWitness, loops.ForOperator:
			return true
		case loops.ForBootstrap:
			return v.ok || r.firstWave
		}
		return v.ok
	}
}

// operatorSigner is the signer of an operator's command: it reads the node's head when it signs, as the guard's own
// reading does not stand once its next run has begun.
type operatorSigner struct {
	r    *Relayer
	e    *loops.Env
	id   uint64
	head int64
	p    loops.Purpose
}

// For implements loops.PurposeSigner.
func (s operatorSigner) For(p loops.Purpose) loops.Signer { s.p = p; return s }

func (s operatorSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s operatorSigner) SignDigest(d [32]byte) ([65]byte, error) {
	ctx, cancel := context.WithTimeout(s.r.base, operatorRead)
	defer cancel()
	before, _ := s.r.gate.last()
	if err := s.e.Rehead(ctx, s.head); err != nil {
		return [65]byte{}, errors.Join(ErrRefused, err)
	}
	s.r.revokeIfBack(before, s.e.Seen)
	return s.r.gated(s.id, &s.e.Health, s.r.allows(s.p), d)
}

// envSigner is the signer of one step's Env: it signs under the verdict the step began with.
type envSigner struct {
	r  *Relayer
	e  *loops.Env
	id uint64
	p  loops.Purpose
}

// For implements loops.PurposeSigner.
func (s envSigner) For(p loops.Purpose) loops.Signer { s.p = p; return s }

func (s envSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s envSigner) SignDigest(d [32]byte) ([65]byte, error) {
	return s.r.gated(s.id, &s.e.Health, s.r.allows(s.p), d)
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

// Bind implements pipeline.Binder. Under a verdict that did not pass only Burn and SignerSet are signed, and a
// Decision, a Slashed or a FalseClaim that the step which asks has judged to lower risk (spec 7.5).
func (s signer) Bind(ctx context.Context, t cert.Type) pipeline.Signer {
	st, _ := ctx.Value(stampKey{}).(stamp)
	return boundSigner{s.r, st, t, pipeline.Lowering(ctx)}
}

type boundSigner struct {
	r        *Relayer
	st       stamp
	t        cert.Type
	lowering bool
}

func (s boundSigner) Address() common.Address { return s.r.d.Signer.Address() }

func (s boundSigner) SignDigest(d [32]byte) ([65]byte, error) {
	var health *credits.Health
	if s.st.e != nil {
		health = &s.st.e.Health
	}
	return s.r.gated(s.st.id, health, byType(s.t, s.lowering), d)
}

// byType says of a verdict whether a certificate of type t may be signed under it (spec 7.5 condition 4).
func byType(t cert.Type, lowering bool) func(*verdict) bool {
	return func(v *verdict) bool {
		switch t {
		case cert.Burn, cert.SignerSet:
			return true
		case cert.Decision, cert.Slashed, cert.FalseClaim:
			return v.ok || lowering
		}
		return v.ok
	}
}

// ---- the verdict of this relayer ----------------------------------------------------------------

// last is the published verdict, also when it is too old to sign under.
func (g *gate) last() (*verdict, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.cur, g.cur != nil
}

// back says whether a reading h finds blocks gone that a verdict may name: a head below the H of before, the verdict
// published when the reading began, or a block seen uncertain that the gate does not know of yet, whether a verdict
// stands or not: a run of the guard may have read its head before. The head is the one the node gave, not one bounded
// by a verdict.
func (r *Relayer) back(before *verdict, h credits.Health) bool {
	if h.Head == 0 {
		return false
	}
	gone := before != nil && h.Head < before.head() || h.LastUncertain > r.gate.uncertain()
	if gone {
		r.log.Warn("the verdict is revoked: the head went back or a block is uncertain", "head", h.Head,
			"uncertain", h.LastUncertain)
	}
	return gone
}

// revokeIfBack revokes the verdict, and that of a run of the guard under way, when back says so.
func (r *Relayer) revokeIfBack(before *verdict, h credits.Health) {
	if r.back(before, h) {
		r.gate.revoke("head")
		r.gate.know(h.LastUncertain)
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
