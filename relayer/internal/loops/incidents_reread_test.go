package loops

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// countedCustody shows no record, and counts who was asked for.
type countedCustody struct {
	contracts.Custody
	asked map[uint64]int
}

func (c countedCustody) NextWithdrawalID(context.Context) (uint64, error) { return 1 << 20, nil }

func (c countedCustody) Withdrawal(_ context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	c.asked[id]++
	return contracts.Withdrawal{}, false, nil
}

// However many are listed, the bounded re-reads of a run go on where the last one stopped.
func TestEveryListedEntryIsReadAgain(t *testing.T) {
	const n = 2*wdPerRun + 100
	for name, reread := range map[string]func(*wdRun) error{
		"burns":  func(r *wdRun) error { return r.rereadBurns(context.Background()) },
		"claims": func(r *wdRun) error { return r.rereadClaims(context.Background()) },
	} {
		c := countedCustody{asked: map[uint64]int{}}
		e := &Env{}
		e.Ten.Custody = c
		var l wdLedger
		l.init()
		for id := range uint64(n) {
			l.BadBurns[id], l.BadClaims[id] = "x", claimBad{Hash: [32]byte{1}}
		}
		for range 3 {
			if err := reread(&wdRun{e: e, l: l}); err != nil {
				t.Fatal(name, err)
			}
		}
		if len(c.asked) != n {
			t.Fatal(name, len(c.asked), "of", n, "read again")
		}
	}
}
