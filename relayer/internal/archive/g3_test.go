package archive

// Regression tests of review G3 (I-3, I-4, M-2 and the orders cursor).

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// I-3: a record first seen at S, S replaced, the same record there again much later.
func TestSeeDatesAgainAfterAnUncertainBlock(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 1)
	r.step()
	first := r.w.head
	kept := r.w.state.Burns
	r.w.uncertain = first
	r.w.state.Burns = nil
	r.w.deepen(105)
	r.step()
	r.w.state.Burns = kept // made again in this block
	made := r.w.head
	r.step()
	_, seq, final, ok, err := r.st.Record("burns", 0)
	must(t, err)
	if !ok || final || seq < made {
		t.Fatalf("made again at %d: stored seq %d, final %v", made, seq, final)
	}
	r.w.deepen(10)
	r.step()
	if _, _, final, _, err = r.st.Record("burns", 0); err != nil || !final {
		t.Fatal("never final", err)
	}
}

// snapshotOf is the newest snapshot the contract serves: its period, its words as stored, and a wrong copy.
func snapshotOf(t *testing.T, r *rig) (period uint64, right, wrong []byte) {
	t.Helper()
	snaps, err := snapshotsOf(r.w)
	must(t, err)
	if len(snaps) == 0 {
		t.Fatal("no snapshot")
	}
	s := snaps[len(snaps)-1]
	for _, w := range s.Words {
		right = append(right, w[:]...)
	}
	wrong = slices.Clone(right)
	wrong[31] ^= 1
	return s.Period, right, wrong
}

// I-4: the hour's snapshot read at the head came from a block that was then replaced.
func TestSnapshotOverwrittenWhileServed(t *testing.T) {
	for name, deep := range map[string]bool{"before it was trusted": false, "after it was trusted": true} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, cert.TargetToken)
			burns(r.w, 3)
			r.step()
			if deep {
				r.w.deepen(10)
				r.step()
			}
			period, right, wrong := snapshotOf(t, r)
			key := snapshotKey(cert.TargetToken, period)
			must(t, r.st.PutReport(key, wrong))
			r.w.deepen(10)
			r.step()
			got, _, err := r.st.Report(key)
			must(t, err)
			if string(got) != string(right) {
				t.Fatal("the wrong words stay although the contract still shows the right ones")
			}
		})
	}
}

// A stored snapshot is used only once it was read again at depth; until then the contract's own is, if it has it.
func TestSnapshotTrustedOnlyAtDepth(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 3)
	r.step()
	period, right, _ := snapshotOf(t, r)
	trusted := func() bool {
		words, ok, err := r.a.snapshot(context.Background(), cert.TargetToken, period)
		must(t, err)
		var b []byte
		for _, w := range words {
			b = append(b, w[:]...)
		}
		if ok && string(b) != string(right) {
			t.Fatal("other words")
		}
		return ok
	}
	periods, words := r.w.state.Periods, r.w.state.Words
	gone := func() { r.w.state.Periods, r.w.state.Words = nil, nil }
	gone()
	if trusted() {
		t.Fatal("trusted at first sight")
	}
	r.w.state.Periods, r.w.state.Words = periods, words
	r.w.deepen(10)
	r.step()
	gone()
	if !trusted() {
		t.Fatal("not trusted at depth")
	}
}

// M-2: a peer proves nothing against a replay that the snapshots of the own node confirm.
func TestRebuildRefusesAPeersCopyAndKeepsItsOwn(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(int) { burns(r.w, 100) })
	rec := *r.get(Burns, 3).Burn
	amount := rec.Amount
	rec.Amount++
	r.urls = []string{"https://bad.example"}
	r.peers.serve(t, r.urls[0], Burns, 3, rec)
	r.alarms, r.details = nil, nil
	got, err := r.a.Rebuild(context.Background(), Burns, 0, 100)
	if err != nil || len(got) != 101 || got[3].Burn.Amount != amount {
		t.Fatalf("got %d records, %v", len(got), err)
	}
	if !slices.Contains(r.alarms, AlarmPeerRecord) || slices.Contains(r.alarms, AlarmRebuildMismatch) ||
		!slices.ContainsFunc(r.details, func(d string) bool { return strings.Contains(d, r.urls[0]) }) {
		t.Fatalf("alarms %v %v", r.alarms, r.details)
	}
}

// The orders cursor passes what Mint shows as minted only once that reading is deep.
func TestOrdersCursorWaitsForDepth(t *testing.T) {
	r := newRig(t, cert.TargetMint)
	cursor := func() uint64 {
		v, err := r.st.Cursor(cursorName(Orders))
		must(t, err)
		return v
	}
	r.w.state.NextOrder = 5 // of a block that is replaced
	r.step()
	if v := cursor(); v != 0 {
		t.Fatal("cursor moved on a head read:", v)
	}
	r.w.uncertain = r.w.head
	r.w.state.NextOrder = 0
	r.w.deepen(105)
	r.step()
	if v := cursor(); v != 0 {
		t.Fatal("cursor", v)
	}
	r.w.state.NextOrder = 3
	r.step()
	r.w.deepen(10)
	r.step()
	if v := cursor(); v != 3 {
		t.Fatal("cursor", v)
	}
}
