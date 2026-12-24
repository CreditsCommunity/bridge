package loops_test

// Attest and Tally take calls only from a relayer their mirror of Registry's records holds, which follows the copy's
// membership by one RelayerStatus: until then nothing paid is sent, and no wait is started.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// mirror scripts what a contract says of this relayer's RelayerStatus, and counts the paid calls made to it.
type mirror struct {
	state string // of getCertDone; "" for a read that fails
	calls int
}

func (m *mirror) certDone(t cert.Type) (contracts.CertDone, bool, error) {
	if t != cert.RelayerStatus {
		return contracts.CertDone{}, false, nil
	}
	if m.state == "" {
		return contracts.CertDone{}, true, errors.New("no answer")
	}
	return contracts.CertDone{State: m.state}, true, nil
}

type mirrorAttest struct {
	attestAPI
	m *mirror
}

func (a mirrorAttest) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if cd, ours, err := a.m.certDone(t); ours {
		return cd, err
	}
	return a.attestAPI.CertDone(ctx, t, key)
}

func (a mirrorAttest) Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error) {
	a.m.calls++
	return a.attestAPI.Attest(ctx, period, kind, payload, version)
}

type mirrorTally struct {
	contracts.Tally
	m *mirror
}

func (a mirrorTally) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if cd, ours, err := a.m.certDone(t); ours {
		return cd, err
	}
	return a.Tally.CertDone(ctx, t, key)
}

func (a mirrorTally) SubmitVoters(ctx context.Context, day uint64, chunk int, payload, version string) (string, error) {
	a.m.calls++
	return a.Tally.SubmitVoters(ctx, day, chunk, payload, version)
}

func (a mirrorTally) SubmitDigest(ctx context.Context, period uint64, digest [32]byte, version string) error {
	a.m.calls++
	return a.Tally.SubmitDigest(ctx, period, digest, version)
}

// waitsForTheMirror runs step while the mirror has no record, then with one: the call goes out at once.
func waitsForTheMirror(t *testing.T, m *mirror, step func()) {
	t.Helper()
	m.state = "none"
	step()
	step()
	if m.calls != 0 {
		t.Fatalf("%d paid calls before the mirror holds the relayer", m.calls)
	}
	m.state = "applied"
	step()
	if m.calls == 0 {
		t.Fatal("nothing sent once the mirror holds the relayer: a wait was started")
	}
}

func TestReportsWaitForAttestsMirror(t *testing.T) {
	for name, state := range map[string]string{"not held": "none", "unreadable": ""} {
		t.Run(name, func(t *testing.T) {
			c := attestCluster(t, 4)
			c.atDayTime(t, 10*time.Minute)
			e := c.Envs[0]
			m := &mirror{state: state}
			e.L.Ten.Attest = mirrorAttest{e.L.Ten.Attest, m}
			if state == "" {
				e.reports(t, 1)
				if m.calls == 0 {
					t.Fatal("a mirror that cannot be read stops the reports")
				}
				return
			}
			waitsForTheMirror(t, m, func() { e.reports(t, 1) })
		})
	}
}

func TestConditionsWaitForAttestsMirror(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	m := &mirror{}
	e.L.Ten.Attest = mirrorAttest{e.L.Ten.Attest, m}
	waitsForTheMirror(t, m, func() { e.conditions(t) })
}

func TestVotersWaitForTallysMirror(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	a := [32]byte{0xaa}
	_, err := c.W.RegisterVoter(a)
	must(t, err)
	c.delegations(a, 400_000, 200_000)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	m := &mirror{}
	e.L.Ten.Tally = mirrorTally{e.L.Ten.Tally, m}
	waitsForTheMirror(t, m, func() {
		e.refresh(t)
		must(t, e.L.VotersStep(ctx))
	})
}

func TestDigestWaitsForTallysMirror(t *testing.T) {
	c := newCluster(t, 3)
	c.firstHourPast(t)
	c.atOffset(t, time.Minute)
	e := c.Envs[0]
	m := &mirror{}
	e.L.Ten.Tally = mirrorTally{e.L.Ten.Tally, m}
	waitsForTheMirror(t, m, func() { e.digest(t) })
}

// A mirror that never gets this status does not stop the calls for good: the contract takes a relayer whose record of
// any sequence it holds.
func TestMirrorIsNotWaitedForMoreThanAnHour(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	m := &mirror{state: "none"}
	e.L.Ten.Attest = mirrorAttest{e.L.Ten.Attest, m}
	e.reports(t, 1)
	c.advance(t, 59*time.Minute)
	e.reports(t, 1)
	if m.calls != 0 {
		t.Fatal(m.calls)
	}
	c.advance(t, 2*time.Minute)
	e.reports(t, 1)
	if m.calls == 0 {
		t.Fatal("still waiting after an hour")
	}
}
