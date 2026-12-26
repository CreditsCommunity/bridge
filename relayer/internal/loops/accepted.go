package loops

import (
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// A Custody record the operator accepted as false (incident burn-record-differs) is passed by every step: no claim of
// its id is signed. Its hash in Custody stands for its leaf where a bucket or fold root is rebuilt, which is compared
// and never signed. In I1 it counts as what Token's request says, so that a payment of the false record still breaks
// it.

const checkBurnRecord = "burn-record-differs"

// falseRec is what the ledger keeps of a false record besides its text: the hash Custody holds for it, and the amount
// of Token's request, 0 without one.
type falseRec struct {
	Leaf [32]byte `json:"leaf"`
	Own  int64    `json:"own"`
}

// acceptedFalse are the ids whose record is accepted as false, as the watchdog last read it, with Custody's hash of
// each. Everything that signs a claim asks here.
func (e *Env) acceptedFalse() (map[uint64][32]byte, error) {
	s, err := loadIncidents(e.Store)
	if err != nil {
		return nil, err
	}
	out := map[uint64][32]byte{}
	found := false
	for _, a := range s.Accepted {
		found = found || a.Check == checkBurnRecord
	}
	if !found {
		return out, nil
	}
	var l wdLedger
	if err := e.loadReport(watchdogLedger, &l); err != nil {
		return nil, err
	}
	for id, why := range l.BadBurns {
		a, ok := s.Accepted[incidentKey(checkBurnRecord, id)]
		if ok && a.Hash == findingHash(checkBurnRecord, id, burnFinding(id, why).values) {
			out[id] = l.BadRecords[id].Leaf
		}
	}
	return out, nil
}

// signAgain brings the signing back to id, which may have been passed as a false record.
func (e *Env) signAgain(id uint64) error {
	r := e.rewinds()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	cursor, err := e.Store.Cursor(store.CurNextWithdrawalToSign)
	if err == nil && id < cursor {
		err = e.Store.SetCursor(store.CurNextWithdrawalToSign, id)
	}
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}
