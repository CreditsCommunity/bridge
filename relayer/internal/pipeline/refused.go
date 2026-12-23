package pipeline

import (
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// Refused is the queued certificate (t, key) with the signatures of members, as it is relayed to target, and the
// record of that relay. found is false when it is not queued for that target.
func (p *Pipeline) Refused(t cert.Type, key string, target cert.Target, members []cert.Member) (s cert.Signed,
	rec store.RelayRec, found bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.q[id{t, key}]
	if e == nil {
		return s, rec, false, nil
	}
	if rec, _, err = p.d.Store.RelayState(t, key, target); err != nil {
		return s, rec, false, err
	}
	s.Fact = e.Fact
	for _, sig := range e.of(members) {
		s.Sigs = append(s.Sigs, sig.sig)
	}
	return s, rec, true, nil
}
