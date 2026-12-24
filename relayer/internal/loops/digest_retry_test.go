package loops_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// retryRig is relayer i of a cluster early in an hour, with the submissions counted and the log kept.
type retryRig struct {
	c     *cluster
	e     *env
	calls *digestCalls
	log   bytes.Buffer
	h     uint64
}

func newRetryRig(t *testing.T) *retryRig {
	t.Helper()
	c := newCluster(t, 3)
	c.firstHourPast(t)
	r := &retryRig{c: c, e: c.Envs[0], h: c.atOffset(t, time.Minute)}
	r.calls = c.countDigests(r.e)
	return r
}

// step is one DigestStep d later.
func (r *retryRig) step(t *testing.T, d time.Duration) error {
	t.Helper()
	r.c.jump(t, d)
	r.e.digestEnv(t)
	r.e.L.Log = slog.New(slog.NewTextHandler(&r.log, nil))
	err := loops.DigestStep(ctx, r.e.L)
	if len(r.e.L.Alarms) != 0 {
		t.Fatalf("alarms %v", r.e.L.Alarms)
	}
	return err
}

func (r *retryRig) gaveUp() int { return strings.Count(r.log.String(), "digest given up") }

// counted is how many slots Tally counts for the relayer's published digest of the period.
func (r *retryRig) counted(t *testing.T, period uint64) int {
	t.Helper()
	got, err := r.c.W.Tally(0).Digests(ctx)
	must(t, err)
	want := r.e.digestFile(t, period).Digest
	for _, p := range got.Periods {
		for _, h := range p.Hashes {
			if p.Period == period && hexutil.Encode(h.Hash[:]) == want {
				return h.Count
			}
		}
	}
	return 0
}

func TestDigestUnknownAndNotLandedIsSentAgain(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.calls.err = credits.ErrOutcomeUnknown
	if err := r.step(t, 0); !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	r.calls.err = nil
	must(t, r.step(t, 9*time.Minute))
	if r.calls.n != 1 {
		t.Fatalf("%d sends before 10 minutes", r.calls.n)
	}
	must(t, r.step(t, 2*time.Minute))
	// confirmed: never again
	must(t, r.step(t, 11*time.Minute))
	if r.calls.n != 2 || r.counted(t, r.h-1) != 1 || r.gaveUp() != 0 {
		t.Fatalf("%d sends, counted %d", r.calls.n, r.counted(t, r.h-1))
	}
}

// Our slot cannot be read from Tally: with other submitters missing the same hash is sent again, which changes
// nothing.
func TestDigestUnknownButLandedRepeatIsHarmless(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.c.W.OutcomeUnknown(0, 1)
	if err := r.step(t, 0); !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	must(t, r.step(t, 11*time.Minute))
	must(t, r.step(t, 11*time.Minute))
	if r.calls.n != 2 || r.counted(t, r.h-1) != 1 {
		t.Fatalf("%d sends, counted %d", r.calls.n, r.counted(t, r.h-1))
	}
}

// With every member of the copy counted for our hash, ours is among them: no second send.
func TestDigestUnknownButLandedAndAllCounted(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	for _, o := range r.c.Envs[1:] {
		o.digest(t)
	}
	r.c.W.OutcomeUnknown(0, 1)
	if err := r.step(t, 0); !errors.Is(err, credits.ErrOutcomeUnknown) {
		t.Fatal(err)
	}
	must(t, r.step(t, 11*time.Minute))
	must(t, r.step(t, 11*time.Minute))
	if r.calls.n != 1 || r.counted(t, r.h-1) != 3 || r.gaveUp() != 0 {
		t.Fatalf("%d sends, counted %d", r.calls.n, r.counted(t, r.h-1))
	}
}

func TestDigestAlwaysRefusedThreeSends(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.calls.err = contracts.ErrRefused
	for _, d := range []time.Duration{0, 11 * time.Minute, 11 * time.Minute} {
		if err := r.step(t, d); !errors.Is(err, contracts.ErrRefused) {
			t.Fatal(err)
		}
	}
	must(t, r.step(t, 11*time.Minute))
	must(t, r.step(t, time.Minute))
	if r.calls.n != 3 || r.gaveUp() != 1 {
		t.Fatalf("%d sends, %d warnings", r.calls.n, r.gaveUp())
	}
	// the next period is as any other
	r.calls.err = nil
	r.c.atOffset(t, time.Minute)
	must(t, r.step(t, 0))
	if r.calls.n != 4 || r.counted(t, r.h) != 1 || r.gaveUp() != 1 {
		t.Fatalf("%d sends, %d warnings", r.calls.n, r.gaveUp())
	}
}

func TestDigestSendsCountedAcrossRestarts(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	refused := func(d time.Duration) {
		t.Helper()
		r.calls.err = contracts.ErrRefused
		if err := r.step(t, d); !errors.Is(err, contracts.ErrRefused) {
			t.Fatal(err)
		}
	}
	restart := func() {
		t.Helper()
		n := r.calls.n
		r.e.start(t)
		r.calls = r.c.countDigests(r.e)
		r.calls.n = n
		r.calls.err = contracts.ErrRefused
	}
	refused(0)
	restart()
	must(t, r.step(t, time.Minute)) // too early, restart or not
	refused(10 * time.Minute)
	restart()
	refused(11 * time.Minute)
	restart()
	must(t, r.step(t, 11*time.Minute))
	if r.calls.n != 3 || r.gaveUp() != 1 {
		t.Fatalf("%d sends, %d warnings", r.calls.n, r.gaveUp())
	}
}

// A period that ends while its digest is still open is given up with one warning.
func TestDigestOpenAtTheEndOfItsHour(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.calls.err = contracts.ErrRefused
	if err := r.step(t, 0); !errors.Is(err, contracts.ErrRefused) {
		t.Fatal(err)
	}
	r.calls.err = nil
	r.c.atOffset(t, time.Minute)
	must(t, r.step(t, 0))
	must(t, r.step(t, time.Minute))
	if r.calls.n != 2 || r.gaveUp() != 1 || r.counted(t, r.h) != 1 {
		t.Fatalf("%d sends, %d warnings", r.calls.n, r.gaveUp())
	}
}
