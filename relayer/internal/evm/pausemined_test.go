package evm

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
)

// A lane that finds this pause mined and not final signs no second transaction for it (final review M-1).

// mine puts tx in the latest block of both sources, not final.
func (e pendingEnv) mine(tx *types.Transaction) {
	for _, s := range []*vaultSource{e.a, e.b} {
		final := tx.Nonce()
		s.latest, s.nonce, s.final = tx.Nonce()+1, tx.Nonce()+1, &final
		s.txs[tx.Hash()] = tx
	}
}

// newPauses submits the pause and gives how many new transactions the sources got.
func (e pendingEnv) newPauses(t *testing.T, u SignedUpdate) int {
	t.Helper()
	before := len(e.a.sent) + len(e.b.sent)
	if _, err := e.s.Submit(ctx, u); err != nil {
		t.Fatal(err)
	}
	return len(e.a.sent) + len(e.b.sent) - before
}

func minedPause(t *testing.T) (pendingEnv, *types.Transaction) {
	t.Helper()
	e := newPendingEnv(t)
	tx := e.submit(t, pauseUpdate)
	e.mine(tx)
	return e, tx
}

func TestLaneMinedPauseIsNotSignedAgain(t *testing.T) {
	e, tx := minedPause(t)
	for range 3 {
		lanes, hash, err := e.s.(PauseSubmitter).SubmitPause(ctx, pauseUpdate)
		if err != nil || hash != tx.Hash() || lanes[0].Nonce != 7 || lanes[1].Hash != tx.Hash() {
			t.Fatal(lanes, hash, err)
		}
	}
	if len(e.a.sent) != 1 || len(e.b.sent) != 1 {
		t.Fatal("signed again:", len(e.a.sent), len(e.b.sent))
	}
}

// What is not this pause mined and waiting holds nothing back.
func TestLaneMinedPauseHoldsNoOther(t *testing.T) {
	for name, change := range map[string]func(*testing.T, pendingEnv, *types.Transaction) SignedUpdate{
		"final and without effect": func(_ *testing.T, e pendingEnv, _ *types.Transaction) SignedUpdate {
			e.a.final, e.b.final = nil, nil
			return pauseUpdate
		},
		"5 minutes": func(_ *testing.T, e pendingEnv, _ *types.Transaction) SignedUpdate {
			*e.now = e.now.Add(5*time.Minute + time.Second)
			return pauseUpdate
		},
		"another pause": func(*testing.T, pendingEnv, *types.Transaction) SignedUpdate { return otherSigner(pauseUpdate) },
		"another transaction took the nonce": func(_ *testing.T, e pendingEnv, tx *types.Transaction) SignedUpdate {
			delete(e.a.txs, tx.Hash())
			delete(e.b.txs, tx.Hash())
			return pauseUpdate
		},
		"no answer on the transaction": func(_ *testing.T, e pendingEnv, _ *types.Transaction) SignedUpdate {
			e.s.(*submitter).timeout = 100 * time.Millisecond
			e.a.hang, e.b.hang = "tx", "tx"
			return pauseUpdate
		},
		"no answer on the finalized block": func(_ *testing.T, e pendingEnv, _ *types.Transaction) SignedUpdate {
			e.s.(*submitter).timeout = 100 * time.Millisecond
			e.a.hang, e.b.hang = "finalized", "finalized"
			return pauseUpdate
		},
		"it needs more gas now": func(t *testing.T, e pendingEnv, _ *types.Transaction) SignedUpdate {
			e.pendingWhitelist(t, t0+60)
			return pauseUpdate
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, tx := minedPause(t)
			if n := e.newPauses(t, change(t, e, tx)); n != 2 {
				t.Fatal("new transactions:", n)
			}
			if got := e.a.sent[len(e.a.sent)-1].Nonce(); got != 8 {
				t.Fatal("nonce", got)
			}
		})
	}
}

// Each lane asks its own source: one that hides the mined pause makes only its own lane sign.
func TestLaneMinedPauseIsPerSource(t *testing.T) {
	e, tx := minedPause(t)
	delete(e.a.txs, tx.Hash())
	if n := e.newPauses(t, pauseUpdate); n != 1 || len(e.b.sent) != 1 {
		t.Fatal(n, len(e.b.sent))
	}
}

// The pause is mined while a lane offers other bytes of it: "nonce too low" does not make it sign at the next nonce.
func TestLaneMinedMeanwhileIsNotSignedAgain(t *testing.T) {
	e := newPendingEnv(t)
	tx := e.submit(t, pauseUpdate)
	*e.now = e.now.Add(time.Minute) // stuck: replaced at the same nonce
	for _, s := range []*vaultSource{e.a, e.b} {
		s.sendFn = func(*types.Transaction) error {
			final := uint64(7)
			s.latest, s.final = 8, &final // only this lane's goroutine reads them
			s.txs[tx.Hash()] = tx
			return ErrNonceTooLow
		}
	}
	if n := e.newPauses(t, pauseUpdate); n != 2 {
		t.Fatal("a second pause at the next nonce:", n)
	}
}
