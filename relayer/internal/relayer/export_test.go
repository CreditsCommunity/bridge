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
