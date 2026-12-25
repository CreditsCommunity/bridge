package pipeline

// open.json (spec 7.10, revision 9.19): this relayer's signatures of the certificates it still works on, one file for
// each type, written after the single files of those it holds.

import (
	"slices"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// reopen has the file of type t written again by the next writeOpen; p.mu is held.
func (p *Pipeline) reopen(t cert.Type) {
	if p.stale == nil {
		p.stale = map[cert.Type]bool{}
	}
	p.stale[t] = true
}

// writeOpen writes the files that changed. A failure costs only speed, as the single files are there: it is logged and
// the file is written again the next time. p.mu is held.
func (p *Pipeline) writeOpen() {
	if len(p.stale) == 0 || p.d.Faults.Has(faults.NoHTTPS) {
		return
	}
	sigs := map[cert.Type][]publish.OpenSig{}
	for _, k := range p.ids { // in the order first signed: the newest last
		e := p.q[k]
		if p.stale[k.t] && e.mine != ([65]byte{}) {
			sigs[k.t] = append(sigs[k.t], publish.OpenSig{Key: k.key, Hash: hexutil.Encode(e.hash[:]),
				Sig: hexutil.Encode(e.mine[:])})
		}
	}
	types := make([]cert.Type, 0, len(p.stale))
	for t := range p.stale {
		types = append(types, t)
	}
	slices.Sort(types)
	for _, t := range types {
		if err := p.d.Pub.PutOpen(t, sigs[t]); err != nil {
			p.log.Warn("pipeline: open.json", "type", t.Name(), "error", err)
			continue
		}
		delete(p.stale, t)
	}
}
