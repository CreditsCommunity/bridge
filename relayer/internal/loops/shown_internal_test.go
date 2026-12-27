package loops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// goneToken shows no record in its pages and counts the single getters; backwards makes a page that cannot be used.
type goneToken struct {
	contracts.Token
	singles, pages *int
	backwards      bool
}

func (g goneToken) Burn(context.Context, uint64) (contracts.BurnRecord, bool, error) {
	*g.singles++
	return contracts.BurnRecord{}, false, nil
}

func (g goneToken) Credit(context.Context, uint64) (contracts.CreditRecord, bool, error) {
	*g.singles++
	return contracts.CreditRecord{}, false, nil
}

func (g goneToken) BurnsFrom(context.Context, uint64, int) ([]contracts.BurnRecord, error) {
	*g.pages++
	if g.backwards {
		return []contracts.BurnRecord{{ID: 9}, {ID: 8}}, nil
	}
	return nil, nil
}

func (g goneToken) CreditsFrom(context.Context, uint64, int) ([]contracts.CreditRecord, error) {
	return nil, nil
}

// heldRecords holds every id as final.
type heldRecords struct{}

func (heldRecords) Get(context.Context, archive.Source, uint64) (archive.Record, error) {
	return archive.Record{}, archive.ErrNotFound
}

func (heldRecords) Final(src archive.Source, id uint64) (archive.Record, bool, error) {
	return archive.Record{Source: src, ID: id, Final: true, Burn: &contracts.BurnRecord{ID: id, TimeMs: 7},
		Credit: &contracts.CreditRecord{ID: id}}, true, nil
}

type noExchange struct{ contracts.Exchange }

func (noExchange) Applied(context.Context, uint64, int) ([]contracts.AppliedHash, error) {
	return nil, nil
}

func TestArchiveBeforeTheSingleGetter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	singles, pages := 0, 0
	token := goneToken{singles: &singles, pages: &pages}
	e := &Env{Ten: contracts.Ten{Token: token, Exchange: noExchange{}}, Records: heldRecords{}}
	if at, err := e.recordTime(ctx, e.recordPages(), "burns", 3); err != nil || at != 7 || singles != 0 {
		t.Fatal("a record's time:", at, err, singles)
	}
	r := &wdRun{e: e, channels: map[cert.Target]endsRead{cert.TargetToken: {order: 1,
		list: []contracts.ChannelEnd{{Channel: "credits", Role: "source", Counter: 5}}}}}
	if _, ok, err := r.idsOf("credits").issued(ctx, 2); err != nil || !ok || singles != 0 {
		t.Fatal("an issued credit:", ok, err, singles)
	}
	// a page that cannot be used says nothing of what Token keeps: it is asked for the record
	token.backwards = true
	e.Ten.Token = token
	if _, ok, err := e.shownBurn(ctx, e.burnPages(), 3, nil); err != nil || ok || singles != 1 {
		t.Fatal("an unusable page:", ok, err, singles)
	}
}

// fullToken shows a request for every id, with an amount.
type fullToken struct {
	contracts.Token
	pages *int
}

func (f fullToken) BurnsFrom(_ context.Context, from uint64, n int) ([]contracts.BurnRecord, error) {
	*f.pages++
	out := make([]contracts.BurnRecord, n)
	for i := range out {
		out[i] = contracts.BurnRecord{ID: from + uint64(i), Amount: 1}
	}
	return out, nil
}

type foldCustody struct{ contracts.Custody }

func (foldCustody) WithdrawalFoldRoot(context.Context, uint64) ([32]byte, bool, error) {
	return [32]byte{1}, true, nil
}

// A step out of time rebuilds one bucket of a fold and leaves the others to the next.
func TestFoldRootsStopBetweenBuckets(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "db", "s.db"), store.Identity{ChainID: 1,
		Vault: common.Address{1}, Registry: [32]byte{1}, NodeWallet: [32]byte{1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pages := 0
	e := &Env{Ten: contracts.Ten{Token: fullToken{pages: &pages}, Custody: foldCustody{}}, Store: st}
	roots, err := e.foldRoots(context.Background(), 0, 4, func() bool { return true })
	if roots != nil || ignoreWait(err) != nil || pages != 3 {
		t.Fatal(roots, err, pages)
	}
}
