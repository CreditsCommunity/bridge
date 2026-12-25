package loops

// The calls read and not applied yet wait in history order for their state rows, each stored under its own key, so
// that a step writes only what it changed. A step keeps a state to go back to after a replaced block, with its calls,
// under one more key.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// rwOpen is a waiting call; changed since it was loaded.
type rwOpen struct {
	rwCall
	changed bool
}

// rwCheck is a state to go back to.
type rwCheck struct {
	State rwState
	Open  []rwCall
}

func rwOpenKey(key string, n uint64) string { return key + "/open/" + strconv.FormatUint(n, 10) }

func rwCheckKey(key string) string { return key + "/check" }

// push puts a call at the end of the queue.
func (s *rwState) push(c rwCall) {
	o := &rwOpen{c, true}
	s.open = append(s.open, o)
	s.byID[c.ID] = o
	s.Tail++
}

// pop takes the first call off the queue.
func (s *rwState) pop() {
	delete(s.byID, s.open[0].ID)
	s.open = s.open[1:]
	s.Head++
}

// settle gives a waiting call the outcome of its state row.
func (s *rwState) settle(row credits.ContractTx) {
	if o := s.byID[row.StartTx]; o != nil {
		o.State, o.StateTx, o.Answer, o.changed = credits.StateFailed, row.ID, answerOf(row.Return), true
		if row.Success {
			o.State = credits.StateSuccess
		}
		if o.batch() {
			o.Lines = row.Return
		}
	}
}

// loadValue reads the report under key into v; ok is false if there is none.
func (e *Env) loadValue(key string, v any) (bool, error) {
	raw, ok, err := e.Store.Report(key)
	if err != nil || !ok {
		return false, err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("%s: %w", key, errors.Join(store.ErrCorrupt, err))
	}
	return true, nil
}

// loadQueue reads the waiting calls of the stored state s of key.
func (e *Env) loadQueue(key string, s *rwState) error {
	head, tail := s.Head, s.Tail
	s.Tail = head
	for n := head; n < tail; n++ {
		var c rwCall
		ok, err := e.loadValue(rwOpenKey(key, n), &c)
		if err == nil && !ok {
			err = fmt.Errorf("%s: %w", rwOpenKey(key, n), store.ErrCorrupt)
		}
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		s.push(c)
		s.open[len(s.open)-1].changed = false
	}
	return nil
}

// keep stores the state with the calls that changed and drops the calls applied since it was loaded with the calls
// head to tail, in one transaction: the stored state never holds more than was read up to its place.
func (e *Env) keep(key string, st rwStored, head, tail uint64) error {
	set := map[string]any{key: st}
	for i, o := range st.Now.open {
		if o.changed {
			set[rwOpenKey(key, st.Now.Head+uint64(i))] = o.rwCall
		}
	}
	raw := make(map[string][]byte, len(set))
	for k, v := range set {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		raw[k] = b
	}
	var drop []string
	for n := head; n < min(tail, st.Now.Head); n++ {
		drop = append(drop, rwOpenKey(key, n))
	}
	if err := e.Store.SetReports(raw, drop); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// checkpoint keeps the state as it is, to go back to. The history must have shown its place in this step: a state
// gone back to and then not found there would otherwise be kept again, and gone back to for ever.
func (e *Env) checkpoint(key string, st *rwStored) {
	check := rwCheck{State: st.Now}
	for _, o := range st.Now.open {
		check.Open = append(check.Open, o.rwCall)
	}
	if err := e.saveState(rwCheckKey(key), check); err != nil {
		e.log().Error("history checkpoint not stored", "history", key, "error", err)
		return
	}
	st.CheckSeq = st.Now.Last.ID.Seq
}

// rewind goes back to the kept state if it was read below the block u (math.MaxInt64: any), else to the start. The
// calls of the new state are numbered after those of the old one.
func (e *Env) rewind(key string, st *rwStored, u int64) error {
	var check rwCheck
	ok := false
	if st.CheckSeq > 0 {
		var err error
		if ok, err = e.loadValue(rwCheckKey(key), &check); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	if !ok || u != math.MaxInt64 && check.State.Last.ID.Seq >= u {
		check = rwCheck{}
	}
	next, tail := check.State, st.Now.Tail
	next.Head, next.Tail, next.Uncertain = tail, tail, st.Now.Uncertain
	next.open, next.byID = nil, nil
	next.init()
	for _, c := range check.Open {
		next.push(c)
	}
	st.Now, st.CheckSeq = next, 0
	return nil
}

// replaced takes the newest replaced block u: a state that read it or a later one goes back.
func (e *Env) replaced(key string, st *rwStored, u int64) error {
	if st.Now.Last != (rwAnchor{}) && u <= st.Now.Last.ID.Seq {
		if err := e.rewind(key, st, u); err != nil {
			return err
		}
	}
	st.Now.Uncertain = u
	return nil
}
