package loops

import (
	"fmt"
	"sync"

	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// Rewind is shared by the Envs of a relayer. The withdrawal step moves the cursor of the next withdrawal to sign on;
// the watchdog, which runs beside it, moves it back to a record it wants signed again. A step that began before a
// move back must not write its own, higher cursor over it.
type Rewind struct {
	mu sync.Mutex
	n  uint64 // the moves back so far
}

func (e *Env) rewinds() *Rewind {
	if e.Rewinds == nil {
		e.Rewinds = &Rewind{}
	}
	return e.Rewinds
}

// noteRewinds is called by a step before it reads the cursor.
func (e *Env) noteRewinds() {
	r := e.rewinds()
	r.mu.Lock()
	defer r.mu.Unlock()
	e.rewound = r.n
}

// advanceWithdrawals moves the cursor past id, unless it was moved back since noteRewinds; moved says which.
func (e *Env) advanceWithdrawals(id uint64) (moved bool, err error) {
	r := e.rewinds()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.n != e.rewound {
		return false, nil
	}
	if err := e.Store.SetCursor(store.CurNextWithdrawalToSign, id+1); err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	return true, nil
}
