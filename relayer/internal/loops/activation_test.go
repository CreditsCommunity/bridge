package loops_test

import (
	"context"
	"slices"
	"testing"
	"time"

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

// activation is one applicant's BootstrapStep over scripted conditions.
type activation struct {
	c     *cluster
	e     *env
	ready map[uint64]bool
	sent  int
}

func newActivation(t *testing.T, applicants int) *activation {
	t.Helper()
	a := &activation{c: bootWorld(t, 7), ready: map[uint64]bool{}}
	a.e = a.c.Envs[0]
	for i := range applicants {
		a.c.applyBoot(t, i)
	}
	a.script()
	return a
}

func (a *activation) script() {
	a.e.L.Ten.Registry = scriptedBoot{a.e.Ten.Registry, a.ready, &a.sent}
}

// qualify makes the first n applicants qualified and no other.
func (a *activation) qualify(n int) {
	clear(a.ready)
	for id := range n {
		a.ready[a.id(id)] = true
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

func (a *activation) waiting(t *testing.T) []uint64 {
	t.Helper()
	w, err := loops.BootstrapWaiting(a.e.L)
	must(t, err)
	var ids []uint64
	if w != nil {
		for _, x := range w.Applicants {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// Three of seven applicants are enough for Registry and not for this relayer: it waits, and says for whom and why.
func TestActivationWaitsForEveryApplicant(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7)
	a.qualify(3)
	a.after(t, 0)
	if a.sent != 0 || !a.e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatal(a.sent, a.e.L.Alarms)
	}
	w, err := loops.BootstrapWaiting(a.e.L)
	must(t, err)
	if w == nil || len(w.Applicants) != 4 || w.Applicants[0].ID != a.id(3) ||
		!slices.Equal(w.Applicants[0].Missing, []string{"trusted", "full node"}) || w.SendsAtMs-w.SinceMs != 24*3_600_000 {
		t.Fatalf("%+v", w)
	}
}

func TestActivationSentOnceEveryApplicantQualifies(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7)
	a.qualify(7)
	a.after(t, 0)
	if a.sent != 1 || a.e.alarm(loops.AlarmBootstrapWaiting) || a.waiting(t) != nil {
		t.Fatal(a.sent, a.e.L.Alarms, a.waiting(t))
	}
}

// One applicant that never qualifies holds the activation for 24 h and no longer.
func TestActivationSentAfterADayWithoutOne(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7)
	a.qualify(6)
	a.after(t, 0)
	a.after(t, 23*time.Hour)
	if a.sent != 0 {
		t.Fatal("sent within the day")
	}
	a.after(t, time.Hour)
	if a.sent == 0 {
		t.Fatal("not sent after the day", a.e.L.Alarms)
	}
}

func TestActivationWaitSurvivesARestart(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7)
	a.qualify(6)
	a.after(t, 0)
	a.after(t, 23*time.Hour)
	a.e.start(t)
	a.script()
	a.after(t, time.Hour)
	if a.sent == 0 {
		t.Fatal("the restart began the day again")
	}
}

func TestActivationWaitNotBegunAgainByANewApplicant(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 6)
	a.qualify(5)
	a.after(t, 0)
	a.after(t, 23*time.Hour)
	a.c.applyBoot(t, 6)
	a.after(t, 0)
	a.after(t, time.Hour)
	if a.sent == 0 {
		t.Fatal("the new applicant began the day again")
	}
}

// With fewer than three qualified the day starts over.
func TestActivationWaitBeginsAgainBelowThree(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7)
	a.qualify(6)
	a.after(t, 0)
	a.after(t, 20*time.Hour)
	a.qualify(2)
	a.after(t, 0)
	if a.waiting(t) != nil || a.e.alarm(loops.AlarmBootstrapWaiting) {
		t.Fatal("waiting with two qualified")
	}
	a.qualify(6)
	a.after(t, 0)
	a.after(t, 5*time.Hour)
	if a.sent != 0 {
		t.Fatal("sent", a.sent, "times: the day did not start over")
	}
}
