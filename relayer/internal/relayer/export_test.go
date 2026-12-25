package relayer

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

// InForceSafe is whether the health of the verdict in force still stands (releaseNow asks it).
func (r *Relayer) InForceSafe() bool {
	e, ok := r.current()
	return ok && e.Health.SafeToSign(e.Health.Head-r.d.Cfg.Credits.Confirmations)
}
