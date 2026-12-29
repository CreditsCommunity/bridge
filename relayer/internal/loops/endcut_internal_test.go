package loops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// Review of the night's fixes, M-3: a pass whose context ended drops what it just read, and with it the mark that the
// paid read behind it was made today: it is read again.
func TestACutPassFreesThePaidReadOfWhatItDrops(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db", "store.db"), store.Identity{ChainID: 1, Vault: [20]byte{1}, Registry: [32]byte{2}, NodeWallet: [32]byte{3}})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := &Env{Store: st}
	e.View.NowMs = 10 * dayMillis
	b := &factBook{name: "book", Pending: map[string]pendingFact{"dropped": {Paid: "w1"}, "held": {Paid: "w2"}},
		Tried: map[string]uint64{}, fresh: []string{"dropped"}}
	e.try(b, "w1")
	e.try(b, "w2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = e.endCut(ctx, b)
	stored, err := e.book("book")
	if err != nil {
		t.Fatal(err)
	}
	if e.tried(stored, "w1") || !e.tried(stored, "w2") {
		t.Errorf("tried %v, pending %v", stored.Tried, stored.Pending)
	}
}
