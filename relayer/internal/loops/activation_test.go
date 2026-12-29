package loops_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// scriptedBoot is Registry with the conditions the test says: the applicants of ready are qualified, the others lack the
// trusted and the full-node condition. activateBootstrap is counted and not made.
type scriptedBoot struct {
	contracts.Registry
	ready map[uint64]bool
	sent  *int
}

func (s scriptedBoot) Bootstrap(ctx context.Context, _ uint64) ([]cert.BootEntry, error) {
	list, err := s.Registry.Relayers(ctx)
	var out []cert.BootEntry
	for _, r := range list {
		x := cert.BootEntry{RelayerID: r.ID, D: cert.True, T: cert.True, F: cert.True, B: cert.True}
		if !s.ready[r.ID] {
			x.T, x.F = cert.False, cert.Unknown
		}
		out = append(out, x)
	}
	return out, err
}

func (s scriptedBoot) ActivateBootstrap(context.Context) error {
	*s.sent++
	return nil
}

// founderList is relayer.founders naming the node wallets of the first n identities.
func founderList(c *cluster, n int) []string {
	var out []string
	for _, id := range c.W.Identities[:n] {
		out = append(out, base58.Encode(id.NodeWallet[:]))
	}
	return out
}

// activation is one relayer's BootstrapStep over scripted conditions.
type activation struct {
	c      *cluster
	e      *env
	listed int // the identities on the founders' list
	ready  map[uint64]bool
	sent   int
}

// newActivation is the first relayer of 7, with listed founders on its list and the first applied identities applied.
func newActivation(t *testing.T, listed, applied int) *activation {
	t.Helper()
	a := &activation{c: bootWorld(t, 7), listed: listed, ready: map[uint64]bool{}}
	a.e = a.c.Envs[0]
	for i := range applied {
		a.c.applyBoot(t, i)
	}
	a.script()
	return a
}

func (a *activation) script() {
	a.e.L.Ten.Registry = scriptedBoot{a.e.Ten.Registry, a.ready, &a.sent}
	a.e.L.Cfg.Relayer.Founders = founderList(a.c, a.listed)
}

// qualify makes the first n applicants qualified and no other.
func (a *activation) qualify(n int) {
	clear(a.ready)
	for i := range n {
		a.ready[a.id(i)] = true
	}
}

// id is the Registry id of the i-th applicant.
func (a *activation) id(i int) uint64 {
	list, err := a.c.W.Registry(0).Relayers(ctx)
	if err != nil {
		panic(err)
	}
	return list[i].ID
}

// after moves on by d and runs the step long enough for the random delay to pass.
func (a *activation) after(t *testing.T, d time.Duration) {
	t.Helper()
	a.c.jump(t, d)
	a.c.bootstrap(t, 3, a.e)
	a.e.refresh(t)
	must(t, a.e.L.BootstrapStep(ctx))
}

// waits fails unless nothing was sent and the alarm is on; it is what the relayer says it waits for.
func (a *activation) waits(t *testing.T) loops.BootWaiting {
	t.Helper()
	w, err := loops.BootstrapWaiting(a.e.L)
	must(t, err)
	if a.sent != 0 || w == nil || !a.e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatalf("sent %d, waiting %+v, alarms %v", a.sent, w, a.e.L.Alarms)
	}
	return *w
}

func (a *activation) goes(t *testing.T) {
	t.Helper()
	w, err := loops.BootstrapWaiting(a.e.L)
	must(t, err)
	if a.sent == 0 || w != nil || a.e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatalf("sent %d, waiting %+v, alarms %v", a.sent, w, a.e.L.Alarms)
	}
}

// Three of seven founders are enough for Registry and not for this relayer, whether the others lack a condition or have
// not applied: it waits, however long, and says for whom and why.
func TestActivationWaitsForEveryFounder(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7, 7)
	a.qualify(3)
	a.after(t, 0)
	a.after(t, 48*time.Hour)
	w := a.waits(t)
	if len(w.Applicants) != 4 || w.Applicants[0].ID != a.id(3) ||
		!slices.Equal(w.Applicants[0].Missing, []string{"trusted", "full node"}) || len(w.NotApplied) != 0 {
		t.Fatalf("%+v", w)
	}

	b := newActivation(t, 7, 3)
	b.qualify(3)
	b.after(t, 0)
	if w := b.waits(t); !slices.Equal(w.NotApplied, founderList(b.c, 7)[3:]) || len(w.Applicants) != 0 {
		t.Fatalf("%+v", w)
	}
}

func TestActivationSentOnceEveryFounderQualifies(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7, 7)
	a.qualify(7)
	a.after(t, 0)
	a.goes(t)
}

// A stranger that Registry would make a founder holds the activation; one that it would not does not.
func TestActivationAndAStranger(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 6, 7)
	a.qualify(7)
	a.after(t, 0)
	if w := a.waits(t); !slices.Equal(w.Strangers, []uint64{a.id(6)}) || w.Unlisted != 1 {
		t.Fatalf("%+v", w)
	}
	a.qualify(6)
	a.after(t, 0)
	a.goes(t)
}

// Registry holds 8 applications: six of strangers leave room for two of seven founders.
func TestActivationWithTheApplicationsFullRaisesTheAlarm(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 13)
	n := 0
	for _, i := range []int{7, 8, 9, 10, 11, 12, 0, 1} {
		c.applyBoot(t, i)
	}
	e := c.Envs[0]
	e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
	e.L.Cfg.Relayer.Founders = founderList(c, 7)
	e.refresh(t)
	must(t, e.L.BootstrapStep(ctx))
	w, err := loops.BootstrapWaiting(e.L)
	must(t, err)
	if n != 0 || w == nil || w.Unlisted != 6 || len(w.NotApplied) != 5 || len(w.Applicants) != 2 ||
		!e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatalf("%d activations, %+v, %v", n, w, e.L.Alarms)
	}
}

// Two stranger applications that never vote against three founders: Registry takes no founder's values (spec 5.14),
// so none qualifies, and the alarm says how many applications are not on the list.
func TestActivationBlockedByStrangersRaisesTheAlarm(t *testing.T) {
	t.Parallel()
	c := bootWorld(t, 5)
	n := 0
	for _, e := range c.Envs {
		c.applyBoot(t, e.I)
		e.L.Ten.Registry = activations{e.L.Ten.Registry, &n}
		e.L.Cfg.Relayer.Founders = founderList(c, 3)
	}
	c.bootstrap(t, 2, c.Envs[:3]...)
	c.W.Advance(time.Hour)
	c.bootstrap(t, 3, c.Envs[:3]...)
	e := c.Envs[0]
	e.refresh(t)
	must(t, e.L.BootstrapStep(ctx))
	w, err := loops.BootstrapWaiting(e.L)
	must(t, err)
	if n != 0 || w == nil || w.Unlisted != 2 || len(w.Applicants) != 3 || !e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatalf("%d activations, %+v, %v", n, w, e.L.Alarms)
	}
}

func TestActivationNeverSentWithoutAList(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 0, 7)
	a.qualify(7)
	a.after(t, 0)
	a.after(t, 48*time.Hour)
	if !a.waits(t).NoList {
		t.Fatal(a.waits(t))
	}
}

// The alarm does not wait for this relayer's own application, nor for any.
func TestActivationAlarmBeforeAnyApplication(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7, 0)
	a.after(t, 0)
	if w := a.waits(t); len(w.NotApplied) != 7 {
		t.Fatalf("%+v", w)
	}
}

// The operators change the set by changing the list: it is read from the configuration of the running process.
func TestActivationFollowsTheListAfterARestart(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7, 7)
	a.qualify(6)
	a.after(t, 0)
	a.waits(t)
	a.listed = 6
	a.e.start(t)
	a.script()
	a.after(t, 0)
	a.goes(t)
}
