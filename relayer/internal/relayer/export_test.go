package relayer

import "time"

import "github.com/CreditsCommunity/bridge/relayer/internal/control"

// ByOperator is the API as the socket and the console serve it.
func ByOperator(api control.API) control.API { return byOperator{api} }

// Background says whether the step of name runs in the background.
func (r *Relayer) Background(name string) bool {
	for _, t := range r.steps {
		if t.name == name {
			return t.background
		}
	}
	return false
}

// OnSign runs f before each signature that goes through the gate, outside its lock.
func (r *Relayer) OnSign(f func()) {
	if f == nil {
		r.gate.before.Store(nil)
		return
	}
	r.gate.before.Store(&f)
}

// InForce is what a queue payment and a claim ask right before USDC is sent.
func (r *Relayer) InForce() bool {
	_, ok := r.current()
	return ok
}

// InForceSafe is what releaseNow asks of the verdict in force: the release conditions. The depth and the node's health
// are the asking step's own reading (review of R2, I-3).
func (r *Relayer) InForceSafe() bool {
	e, ok := r.current()
	return ok && e.ReleaseAllowed()
}

// Settle waits for the steps that a cycle left running in the background.
func (r *Relayer) Settle() {
	for _, t := range r.steps {
		t.mu.Lock()
		done := t.done
		t.mu.Unlock()
		if done != nil {
			<-done
		}
	}
}

// RevokeUnfinished is what the guard does when its watchdog did not finish.
func (r *Relayer) RevokeUnfinished() { r.gate.revoke("the watchdog did not finish") }

// PausedOnce says whether the verdict in force shows a single pause of Token.
func (r *Relayer) PausedOnce() bool {
	v, ok := r.gate.last()
	return ok && v.env.SinglePause()
}

// VerdictBegan is the start of the reading of the verdict in force, on the gate's clock, 0 with none.
func (r *Relayer) VerdictBegan() time.Duration {
	v, ok := r.gate.last()
	if !ok {
		return 0
	}
	return v.began
}

// WaitWarm waits for the reading that follows the restart checks.
func (r *Relayer) WaitWarm() { r.warming.Wait() }
