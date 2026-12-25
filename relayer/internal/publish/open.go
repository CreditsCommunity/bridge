package publish

import (
	"context"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// OpenSig is one signature of open.json.
type OpenSig struct {
	Key  string `json:"key"`
	Hash string `json:"hash"`
	Sig  string `json:"sig"`
}

// PutOpen is not written yet.
func (p *Publisher) PutOpen(t cert.Type, sigs []OpenSig) error { return nil }

// GetOpen is not written yet.
func (p *Publisher) GetOpen(t cert.Type) ([]OpenSig, bool, error) { return nil, false, nil }

// Open is not written yet.
func (p *Peers) Open(ctx context.Context, base string, t cert.Type) ([]OpenSig, error) {
	return nil, ErrPeerNotFound
}
