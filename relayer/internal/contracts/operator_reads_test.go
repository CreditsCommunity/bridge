package contracts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// days keeps the counts by day, as the store does.
type days map[uint64]int

func (d days) TimedReads(day uint64) (int, units.CS, error) { return d[day], 0, nil }
func (d days) AddTimedRead(day uint64, _ units.CS) (int, error) {
	d[day]++
	return d[day], nil
}

// The operator's commands take at most 100 of the day's 500 paid reads: the relayer's own are never starved.
func TestOperatorsShareOfThePaidReads(t *testing.T) {
	h, n := newStub(t)
	h.setFlow(func(*api.Transaction) *api.TransactionFlowResult_ { return success(str("1|0|0|0|0|0")) })
	for _, x := range []struct{ budget, share int }{{500, 100}, {5000, 100}, {50, 10}} {
		st := days{}
		tr := NewTimedReader(n, signer, maxFee(), st, x.budget, nil)
		read := func(ctx context.Context) error {
			_, err := tr.read(ctx, address0, "getBandDay", false)
			return err
		}
		op := Operator(ctx)
		for i := range x.share {
			if err := read(op); err != nil {
				t.Fatal(x, i, err)
			}
		}
		err := read(op)
		if !errors.Is(err, ErrTimedBudget) || !strings.Contains(err.Error(), "operator's share") {
			t.Fatal(x, err)
		}
		if err := read(ctx); err != nil {
			t.Fatal("the relayer's own read is refused", err)
		}
		// the operator's reads are of the day's budget, and a pause's read is never held back
		day := uint64(0)
		for k := range st {
			if k&(units.EssentialReads|operatorReads) == 0 {
				day = k
			}
		}
		if st[day] != x.share+1 {
			t.Fatal(x, st)
		}
		if _, err := tr.read(op, address0, "getPause", true); err != nil {
			t.Fatal(err)
		}
	}
}
