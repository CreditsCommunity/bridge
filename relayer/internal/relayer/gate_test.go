package relayer

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// bench is a gate with a clock of its own, and the verdicts published in it.
type bench struct {
	r   *Relayer
	now time.Duration
}

func newBench() *bench {
	b := &bench{r: &Relayer{}}
	b.r.gate.now = func() time.Duration { return b.now }
	return b
}

// publish publishes a verdict of a reading that begins now; change may hold back the release of USDC.
func (b *bench) publish(t *testing.T, ok bool, change func(*loops.Env)) uint64 {
	t.Helper()
	e := &loops.Env{WatchdogOK: ok}
	if change != nil {
		change(e)
	}
	if !b.r.gate.publish(&verdict{began: b.now, env: e, ok: ok}, b.r.gate.revocations()) {
		t.Fatal("not published")
	}
	v, _ := b.r.gate.last()
	return v.id
}

func (b *bench) signs(id uint64, allows func(*verdict) bool) bool {
	return b.r.gate.sign(id, allows, func() error { return nil }) == nil
}

var holdBack = map[string]func(*loops.Env){
	// NoVerdict opens a suspicion; the watchdog of this one passed all the same
	"suspicion":     func(e *loops.Env) { e.NoVerdict(); e.WatchdogOK = true },
	"full pause":    func(e *loops.Env) { e.View.TokenPause = contracts.PauseState{Kind: 2} },
	"mint mismatch": func(e *loops.Env) { e.View.MintMismatch = &contracts.Mismatch{} },
	"single pause":  func(e *loops.Env) { e.View.TokenPause = contracts.PauseState{Kind: 1} },
}

// A step may finish under the verdict it began with, after a newer one was published, only when all of these hold.
func TestAnEarlierVerdictIsSignedUnder(t *testing.T) {
	t.Parallel()
	type check struct {
		p    loops.Purpose
		want bool
	}
	for name, c := range map[string]struct {
		after  func(t *testing.T, b *bench)
		checks []check
	}{
		"a newer one passed": {func(t *testing.T, b *bench) { b.publish(t, true, nil) },
			[]check{{loops.ForNothing, true}, {loops.ForClaim, true}}},
		"its own at 60 s": {func(t *testing.T, b *bench) { b.now = 60 * time.Second; b.publish(t, true, nil) },
			[]check{{loops.ForNothing, true}}},
		"its own at 61 s": {func(t *testing.T, b *bench) { b.now = 61 * time.Second; b.publish(t, true, nil) },
			[]check{{loops.ForNothing, false}, {loops.ForSignerSet, false}}},
		"a revocation between": {func(t *testing.T, b *bench) { b.r.gate.revoke("test"); b.publish(t, true, nil) },
			[]check{{loops.ForNothing, false}, {loops.ForSignerSet, false}}},
		"a drop between": {func(t *testing.T, b *bench) { b.r.gate.drop(); b.publish(t, true, nil) },
			[]check{{loops.ForNothing, false}, {loops.ForSignerSet, false}}},
		"passed then failed": {func(t *testing.T, b *bench) { b.publish(t, false, nil) },
			[]check{{loops.ForNothing, false}, {loops.ForSignerSet, false}}},
		"passed, failed, passed": {func(t *testing.T, b *bench) { b.publish(t, false, nil); b.publish(t, true, nil) },
			[]check{{loops.ForNothing, false}, {loops.ForLowering, false}}},
		"newer with a suspicion": {func(t *testing.T, b *bench) { b.publish(t, true, holdBack["suspicion"]) },
			[]check{{loops.ForClaim, false}, {loops.ForNothing, true}}},
		"newer with a full pause": {func(t *testing.T, b *bench) { b.publish(t, true, holdBack["full pause"]) },
			[]check{{loops.ForClaim, false}, {loops.ForNothing, true}}},
		"newer with a mismatch": {func(t *testing.T, b *bench) { b.publish(t, true, holdBack["mint mismatch"]) },
			[]check{{loops.ForClaim, false}, {loops.ForNothing, true}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench()
			own := b.publish(t, true, nil)
			c.after(t, b)
			for _, x := range c.checks {
				if got := b.signs(own, b.r.allows(x.p)); got != x.want {
					t.Errorf("purpose %d: signed %v, want %v", x.p, got, x.want)
				}
			}
		})
	}
	// a raise of the cap and a migration let USDC leave: no suspicion may be open, in either verdict; Token's pause
	// and a mismatch of Mint hold back no vault message
	for name, c := range map[string]struct {
		own, newer func(*loops.Env)
		want       bool
	}{
		"release, a newer one passed":     {nil, nil, true},
		"release, newer with a suspicion": {nil, holdBack["suspicion"], false},
		"release, own with a suspicion":   {holdBack["suspicion"], nil, false},
		"release, newer with full pause":  {nil, holdBack["full pause"], true},
		"release, newer with a mismatch":  {nil, holdBack["mint mismatch"], true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench()
			own := b.publish(t, true, c.own)
			b.publish(t, true, c.newer)
			if got := b.signs(own, b.r.allows(loops.ForRelease)); got != c.want {
				t.Error("signed", got)
			}
		})
	}
	// a claim that a single pause holds back asks for no pause in either verdict; a small one goes on
	for name, c := range map[string]struct {
		own, newer     func(*loops.Env)
		delayed, small bool
	}{
		"a claim, no pause":                {nil, nil, true, true},
		"a claim, newer with single pause": {nil, holdBack["single pause"], false, true},
		"a claim, own with single pause":   {holdBack["single pause"], nil, false, true},
		"a claim, newer with a full pause": {nil, holdBack["full pause"], false, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench()
			own := b.publish(t, true, c.own)
			b.publish(t, true, c.newer)
			if got := b.signs(own, b.r.allows(loops.ForDelayedClaim)); got != c.delayed {
				t.Error("delayed claim signed", got)
			}
			if got := b.signs(own, b.r.allows(loops.ForClaim)); got != c.small {
				t.Error("small claim signed", got)
			}
		})
	}
	t.Run("its own at 61 s, the newer one published before that", func(t *testing.T) {
		b := newBench()
		own := b.publish(t, true, nil)
		b.now = 30 * time.Second
		b.publish(t, true, nil)
		b.now = 61 * time.Second
		if b.signs(own, b.r.allows(loops.ForNothing)) || b.signs(own, b.r.allows(loops.ForSignerSet)) {
			t.Error("signed")
		}
	})
	t.Run("its own had a suspicion", func(t *testing.T) {
		b := newBench()
		own := b.publish(t, true, holdBack["suspicion"])
		b.publish(t, true, nil)
		if b.signs(own, b.r.allows(loops.ForClaim)) {
			t.Error("claim signed")
		}
	})
	t.Run("its own failed", func(t *testing.T) {
		b := newBench()
		own := b.publish(t, false, nil)
		b.publish(t, true, nil)
		if b.signs(own, b.r.allows(loops.ForNothing)) || !b.signs(own, b.r.allows(loops.ForSignerSet)) {
			t.Error("not by the rules of its own verdict")
		}
	})
}

// What a signature is for decides under a failed verdict; a request that says nothing needs one that passed.
func TestWhatIsSignedUnderAFailedVerdict(t *testing.T) {
	t.Parallel()
	b := newBench()
	id := b.publish(t, false, nil)
	for p, want := range map[loops.Purpose]bool{loops.ForNothing: false, loops.ForClaim: false,
		loops.ForSignerSet: true, loops.ForLowering: true, loops.ForWitness: true, loops.ForOperator: true,
		loops.ForBootstrap: false, loops.ForRelease: false, loops.ForDelayedClaim: false} {
		if got := b.signs(id, b.r.allows(p)); got != want {
			t.Errorf("purpose %d: %v, want %v", p, got, want)
		}
	}
	for ty := range cert.TypeStrings {
		c := cert.Type(ty)
		always := c == cert.Burn || c == cert.SignerSet
		lowering := c == cert.Decision || c == cert.Slashed || c == cert.FalseClaim
		if got := b.signs(id, byType(c, false)); got != always {
			t.Errorf("%s: %v", c.Name(), got)
		}
		if got := b.signs(id, byType(c, true)); got != (always || lowering) {
			t.Errorf("%s, lowering: %v", c.Name(), got)
		}
	}
	b.r.firstWave = true
	if !b.signs(id, b.r.allows(loops.ForBootstrap)) {
		t.Error("the first wave signs nothing")
	}
}

// What a step asks before it sends USDC is the verdict in force, or none when since the verdict it began with one was
// revoked or dropped, or when the one in force was read on a node not in sync (spec 7.5).
func TestCurrentOfAStep(t *testing.T) {
	t.Parallel()
	synced := func(e *loops.Env) { e.Health.Synced = true }
	for name, c := range map[string]struct {
		after func(t *testing.T, b *bench)
		want  bool
	}{
		"the same one":    {func(*testing.T, *bench) {}, true},
		"a newer one":     {func(t *testing.T, b *bench) { b.publish(t, true, synced) }, true},
		"revoked, again":  {func(t *testing.T, b *bench) { b.r.gate.revoke("test"); b.publish(t, true, synced) }, false},
		"dropped, again":  {func(t *testing.T, b *bench) { b.r.gate.drop(); b.publish(t, true, synced) }, false},
		"not in sync":     {func(t *testing.T, b *bench) { b.publish(t, true, nil) }, false},
		"older than 60 s": {func(_ *testing.T, b *bench) { b.now = 61 * time.Second }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench()
			own := b.publish(t, true, synced)
			step := &loops.Env{}
			b.r.adopt(step, &loops.Env{}, own)
			c.after(t, b)
			if _, ok := step.Current(); ok != c.want {
				t.Error("in force", ok)
			}
		})
	}
}
