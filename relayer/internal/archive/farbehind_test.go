package archive

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The contracts' list getters show the kept records among 100 ids. A store whose cursor is more than 100 ids below
// the oldest record the contract keeps (a new member, a lost store, a long absence) must still find the gap.

type farCase struct {
	src    Source
	target cert.Target
	method string
}

var farCases = []farCase{
	{Burns, cert.TargetToken, "burnForEvm"},
	{Credits, cert.TargetToken, "toExchange"},
	{Debits, cert.TargetExchange, "debit"},
}

func (c farCase) make(w *world, n int) {
	for range n {
		w.call(c.method, str("1"))
	}
}

func (c farCase) run(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Run(string(c.src), func(t *testing.T) { f(t, newRig(t, c.target)) })
}

// archiveAll steps until every record below n is final, the head growing as on a chain.
func archiveAll(t *testing.T, r *rig, src Source, n uint64) {
	t.Helper()
	for range 60 {
		r.step()
		r.w.deepen(10)
		if cur, err := r.st.Cursor(cursorName(src)); err == nil && cur >= n {
			return
		}
	}
	cur, _ := r.st.Cursor(cursorName(src))
	t.Fatalf("%s: the cursor stays at %d of %d; alarms %v %v", src, cur, n, r.alarms, r.details)
}

func TestNewStoreFarBehindArchivesEveryRecord(t *testing.T) {
	for _, c := range farCases {
		c.run(t, func(t *testing.T, r *rig) {
			c.make(r.w, 1300) // 612 and more ids below the oldest kept one
			r.w.nextHour()
			n := map[Source]uint64{Burns: r.w.state.NextBurn, Credits: r.w.state.NextCredit, Debits: r.w.state.NextDebit}[c.src]
			archiveAll(t, r, c.src, n)
			for _, id := range []uint64{0, 99, 100, 611, 612, 787, 788, n - 1} {
				if rec := r.get(c.src, id); rec.ID != id {
					t.Errorf("%s %d: %+v", c.src, id, rec)
				}
			}
			if len(r.alarms) != 0 {
				t.Errorf("alarms %v %v", r.alarms, r.details)
			}
		})
	}
}

// A relayer that was away: its cursor is where it stopped, more than 612 records ago.
func TestStoreBehindAfterAnAbsence(t *testing.T) {
	for _, c := range farCases {
		c.run(t, func(t *testing.T, r *rig) {
			c.make(r.w, 40)
			r.w.nextHour()
			r.settle()
			c.make(r.w, 1000)
			r.w.nextHour()
			n := map[Source]uint64{Burns: r.w.state.NextBurn, Credits: r.w.state.NextCredit, Debits: r.w.state.NextDebit}[c.src]
			archiveAll(t, r, c.src, n)
			if rec := r.get(c.src, 300); rec.ID != 300 {
				t.Errorf("%+v", rec)
			}
		})
	}
}

// Get tells a record the contract made and dropped (replayed) from one it never made.
func TestGetOfADroppedRecordIsNotUnknown(t *testing.T) {
	for _, c := range farCases {
		c.run(t, func(t *testing.T, r *rig) {
			c.make(r.w, 1300)
			r.w.nextHour()
			_, err := r.a.Get(context.Background(), c.src, 5)
			if !errors.Is(err, ErrReplaying) {
				t.Errorf("a dropped record: %v", err)
			}
			r.a.wg.Wait()
			if _, err := r.a.Get(context.Background(), c.src, 5000); !errors.Is(err, ErrNotFound) {
				t.Errorf("a record never made: %v", err)
			}
		})
	}
}

// Token keeps an open credit however old: the kept ids are then not neighbours.
func TestOldOpenCreditsAmongDroppedOnes(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	for i := range 1300 {
		method := "toExchange"
		if i == 5 || i == 60 || i == 640 {
			method = "toExchangeOpen"
		}
		r.w.call(method, str("1"))
	}
	r.w.nextHour()
	n := r.w.state.NextCredit
	archiveAll(t, r, Credits, n)
	for _, id := range []uint64{0, 5, 6, 60, 61, 640, 641, n - 1} {
		if rec := r.get(Credits, id); rec.ID != id || uint64(rec.Credit.Amount) != 2000+id {
			t.Errorf("credit %d: %+v", id, rec)
		}
	}
	if len(r.alarms) != 0 {
		t.Errorf("alarms %v %v", r.alarms, r.details)
	}
}

// A checkpoint of a state in which the records have already left the contract is not one "before the records".
func TestRebuildDoesNotStartAtACheckpointAfterTheRecordsLeft(t *testing.T) {
	for _, c := range farCases {
		c.run(t, func(t *testing.T, r *rig) {
			r.a.replayer.every = 100
			for range 8 {
				r.w.hours(1)
				c.make(r.w, 100)
				r.step()
			}
			r.w.nextHour()
			r.settle()
			// one replay to the end leaves checkpoints all the way
			if _, err := r.a.Rebuild(context.Background(), c.src, 700, 790); err != nil {
				t.Fatal(err)
			}
			got, err := r.a.Rebuild(context.Background(), c.src, 200, 280)
			if err != nil || len(got) != 81 {
				t.Fatalf("%d records: %v; alarms %v %v", len(got), err, r.alarms, r.details)
			}
		})
	}
}

// A replay that cannot be confirmed leaves the archive standing: the alarm says which records and why.
func TestReplayLateNamesTheRecordsAndTheCause(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 1300) // and no call in a later hour: no snapshot confirms the replay
	now := time.Unix(1000, 0)
	r.a.o.Now = func() time.Time { return now }
	r.a.o.SLA = time.Hour
	r.step()
	now = now.Add(2 * time.Hour)
	r.step()
	i := slices.Index(r.alarms, AlarmReplayLate)
	if i < 0 {
		t.Fatalf("alarms %v", r.alarms)
	}
	d := r.details[i]
	if !strings.Contains(d, "burns: waiting for a replay of token") || !strings.Contains(d, "records 0 to 787") ||
		!strings.Contains(d, "no snapshot of an hour after theirs") {
		t.Errorf("%s", d)
	}
	// What the loop that calls register() reads: this replay waits for a snapshot, and no other source's does.
	if !r.a.AwaitsSnapshot(Burns) || r.a.AwaitsSnapshot(Credits) || r.a.AwaitsSnapshot(Debits) {
		t.Errorf("awaits a snapshot: burns %v, credits %v, debits %v", r.a.AwaitsSnapshot(Burns),
			r.a.AwaitsSnapshot(Credits), r.a.AwaitsSnapshot(Debits))
	}
}

// lateBurn is Token on which a burn is made just after it was asked for, once.
type lateBurn struct {
	contracts.Token
	then *func()
}

func (l lateBurn) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	v, ok, err := l.Token.Burn(ctx, id)
	if f := *l.then; f != nil {
		*l.then = nil
		f()
	}
	return v, ok, err
}

// Review of the night's fixes, M-4: a record made while Get looks for it is not one that has left the contract.
func TestGetOfARecordMadeMeanwhileStartsNoReplay(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	for range 3 {
		r.w.call("burnForEvm", str("1"))
	}
	then := func() { r.w.call("burnForEvm", str("1")) }
	ten := contracts.Ten{Token: lateBurn{liveToken{w: r.w}, &then}}
	r.a = New(r.st, r.pub, r.peers, func() contracts.Ten { return ten }, Options{Chain: r.w, Replayer: r.w.replayer(),
		Bridge: bridgeKey, Contracts: map[cert.Target][32]byte{r.w.target: r.w.contract}})
	_, err := r.a.Get(context.Background(), Burns, r.w.state.NextBurn)
	r.a.wg.Wait()
	if then != nil || !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNotFinal) {
		t.Errorf("a record made meanwhile: %v", err)
	}
}
