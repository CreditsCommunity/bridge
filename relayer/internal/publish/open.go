package publish

// The file of many signatures (spec 7.10, revision 9.19): certs/<Type>/open.json holds one relayer's signatures of
// that type's certificates not yet settled, so that a peer reads them in one fetch. The single files stay.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

const (
	// MaxOpen is the most signatures of one open.json. The file is also no larger than a peer reads (maxPeerBody).
	MaxOpen  = 256
	openName = "open"
)

// OpenSig is one signature of open.json: of the certificate Key, over the fact whose struct hash is Hash.
type OpenSig struct {
	Key  string `json:"key"`
	Hash string `json:"hash"`
	Sig  string `json:"sig"`
}

func (s OpenSig) check(t cert.Type) error {
	if !ValidKey(t, s.Key) || !hexOf(s.Hash, 32) || !hexOf(s.Sig, 65) {
		return errors.New("key, hash or signature")
	}
	return nil
}

// openFile is the file as read: each entry is decoded alone, so that a bad one costs only itself.
type openFile struct {
	Type string            `json:"type"`
	Sigs []json.RawMessage `json:"sigs"`
}

// entries are the newest MaxOpen entries of f that have the format.
func (f openFile) entries(t cert.Type) []OpenSig {
	raw := f.Sigs[max(0, len(f.Sigs)-MaxOpen):]
	out := make([]OpenSig, 0, len(raw))
	for _, r := range raw {
		var s OpenSig
		if strictDecode(r, &s) == nil && s.check(t) == nil {
			out = append(out, s)
		}
	}
	return out
}

func openPath(t cert.Type) []string { return []string{"certs", t.Name(), openName + ".json"} }

// PutOpen replaces open.json of type t with sigs, the newest last; the oldest are left out of what does not fit.
func (p *Publisher) PutOpen(t cert.Type, sigs []OpenSig) error {
	sigs = sigs[max(0, len(sigs)-MaxOpen):]
	f := openFile{Type: t.Name(), Sigs: []json.RawMessage{}}
	size := len(`{"type":"","sigs":[]}`) + len(f.Type)
	first := len(sigs)
	raws := make([]json.RawMessage, len(sigs))
	for i := len(sigs) - 1; i >= 0; i-- {
		if err := sigs[i].check(t); err != nil {
			return invalid(err)
		}
		raw, err := json.Marshal(sigs[i])
		if err != nil {
			return invalid(err)
		}
		if size += len(raw) + 1; size > maxPeerBody {
			break
		}
		raws[i], first = raw, i
	}
	f.Sigs = append(f.Sigs, raws[first:]...)
	return p.put(f, openPath(t)...)
}

// GetOpen reads the published open.json of type t.
func (p *Publisher) GetOpen(t cert.Type) ([]OpenSig, bool, error) {
	f, ok, err := getFile[openFile](p, openPath(t)...)
	if !ok {
		return nil, false, err
	}
	return f.entries(t), true, nil
}

// Open implements PeerFetcher.
func (p *Peers) Open(ctx context.Context, base string, t cert.Type) ([]OpenSig, error) {
	f, err := peerFile(ctx, p, base, func(f openFile) error {
		if f.Type != t.Name() {
			return errOther
		}
		return nil
	}, openPath(t)...)
	if err != nil {
		return nil, err
	}
	return f.entries(t), nil
}
