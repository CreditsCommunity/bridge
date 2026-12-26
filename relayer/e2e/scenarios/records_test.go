package scenarios

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

type custodyContract = contracts.Custody

// prunedCustody has recorded the ids below next and keeps the last 256 of them.
type prunedCustody struct {
	custodyContract
	next uint64
	err  error
}

func (c prunedCustody) NextWithdrawalID(context.Context) (uint64, error) { return c.next, c.err }

func (c prunedCustody) Withdrawal(_ context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	if c.err != nil || id >= c.next || id+256 < c.next {
		return contracts.Withdrawal{}, false, c.err
	}
	return contracts.Withdrawal{ID: id}, true, nil
}

// Run 51942309721: 400 withdrawals in a wave, all recorded, 71 read as missing because Custody keeps no record of them.
func TestAWithdrawalOlderThanCustodysRecordsIsRecorded(t *testing.T) {
	s := &stress{e: &harness.Env{}}
	s.e.Ten.Custody = prunedCustody{next: 400}
	for _, c := range []struct {
		id             uint64
		kept, recorded bool
	}{{0, false, true}, {143, false, true}, {144, true, true}, {399, true, true}, {400, false, false}} {
		w, kept, recorded, err := s.withdrawn(context.Background(), c.id)
		if err != nil || kept != c.kept || recorded != c.recorded || kept && w.ID != c.id {
			t.Error(c.id, w.ID, kept, recorded, err)
		}
	}
	s.e.Ten.Custody = prunedCustody{err: errors.New("node unreachable")}
	if _, _, _, err := s.withdrawn(context.Background(), 1); err == nil {
		t.Error("a failed read is one")
	}
}
