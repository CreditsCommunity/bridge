package loops

// The geneses the other founders have published, which genesis-sign compares with its own before it signs one for good
// (final review M-6). What they serve is a stranger's text: a genesis counts only with its founder's signature.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// GenesisPeers is where the other founders' geneses are read from.
type GenesisPeers struct {
	Registry contracts.Registry
	Peers    publish.PeerFetcher
	ChainID  uint64
	Bridge   [32]byte
	Self     [32]byte // this relayer's node wallet
	// Founders are the node wallets the operators agreed on (relayer.founders); none: the members of set 0.
	Founders []string
}

// FounderGenesis is what another founder has published. Err says why there is no genesis of it to compare;
// publish.ErrPeerNotFound is one that has published none yet.
type FounderGenesis struct {
	NodeWallet [32]byte
	URL        string
	Hash       [32]byte
	Values     cert.GenesisValues
	Set0       []cert.Member
	Versions   string
	Err        error
}

// ErrNotItsGenesis is a file that is not a genesis signed by the founder that serves it.
var ErrNotItsGenesis = errors.New("not a genesis signed by it")

// ReadGenesisPeers asks every other founder at once for its genesis, each at the URL of its record in Registry.
func ReadGenesisPeers(ctx context.Context, p GenesisPeers) ([]FounderGenesis, error) {
	set, ok, err := p.Registry.SignerSetRecord(ctx, 0)
	if err != nil {
		return nil, fmt.Errorf("genesis: Registry's set 0: %w", err)
	}
	signers := map[[32]byte][]common.Address{}
	var founders [][32]byte
	if ok {
		for _, m := range set.Members {
			signers[m.NodeWallet] = append(signers[m.NodeWallet], m.Signer)
			founders = append(founders, m.NodeWallet)
		}
	}
	if len(p.Founders) > 0 {
		founders = nil
		for _, f := range p.Founders {
			founders = append(founders, key32(f))
		}
	}
	records, err := p.Registry.Relayers(ctx)
	if err != nil {
		return nil, fmt.Errorf("genesis: Registry's relayers: %w", err)
	}
	// the last application of a node wallet is the one that stands
	last := map[[32]byte]contracts.Relayer{}
	for _, r := range records {
		if old, ok := last[r.NodeWallet]; !ok || r.ID > old.ID {
			last[r.NodeWallet] = r
		}
	}
	founders = slices.DeleteFunc(founders, func(n [32]byte) bool { return n == p.Self })
	out := make([]FounderGenesis, len(founders))
	bounded, cancel := context.WithTimeout(ctx, 2*peerWait)
	defer cancel()
	var all sync.WaitGroup
	for i, node := range founders {
		out[i].NodeWallet = node
		r, ok := last[node]
		if !ok || r.SignatureURL == "" {
			out[i].Err = errors.New("Registry holds no URL of it")
			continue
		}
		out[i].URL = r.SignatureURL
		all.Add(1)
		go func() {
			defer all.Done()
			file, err := p.Peers.Cert(bounded, r.SignatureURL, cert.Genesis, "0")
			if err != nil {
				out[i].Err = err
				return
			}
			out[i].read(file, p, append(slices.Clone(signers[node]), r.EvmSigner))
		}()
	}
	all.Wait()
	return out, nil
}

// read takes a file that one of signers, the founder's keys, has signed.
func (g *FounderGenesis) read(file publish.CertFile, p GenesisPeers, signers []common.Address) {
	g.Err = ErrNotItsGenesis
	f, err := cert.Parse(cert.Genesis, file.Fields, file.Payload)
	if err != nil {
		return
	}
	v, set0, err := DecodeGenesis(f)
	if err != nil {
		return
	}
	sig, err := hexutil.Decode(file.Signature)
	if err != nil || len(sig) != 65 {
		return
	}
	who, err := eip712.Recover(cert.Digest(p.ChainID, f, p.Bridge, v.Vault), [65]byte(sig))
	if err != nil || !slices.Contains(signers, who) {
		return
	}
	_, versions, _ := strings.Cut(f.Payload, "|")
	g.Hash, g.Values, g.Set0, g.Versions, g.Err = f.StructHash(p.Bridge), v, set0, versions, nil
}

// PeerT0 is the t0 to take from the founders' geneses: that of the genesis named, else of the one most of them signed.
// One whose t0 no genesis can have at now is left aside. ok is false when there is none.
func PeerT0(list []FounderGenesis, named [32]byte, now time.Time) (from FounderGenesis, ok bool) {
	hour := uint64(now.UnixMilli()/hourMillis) * hourMillis
	most := 0
	for _, g := range list {
		t0 := g.Values.T0
		if g.Err != nil || t0 == 0 || t0%hourMillis != 0 || t0 > hour || hour-t0 > uint64(maxT0AgeMs) {
			continue
		}
		n := 0
		for _, x := range list {
			if x.Err == nil && x.Hash == g.Hash {
				n++
			}
		}
		if g.Hash == named {
			return g, true
		}
		if n > most {
			from, ok, most = g, true, n
		}
	}
	return from, ok
}

// Differences are the fields in which the founder's genesis is not doc: "field: doc's here, the founder's there".
func (g FounderGenesis) Differences(doc GenesisDoc) (out []string) {
	b := func(k [32]byte) string { return base58.Encode(k[:]) }
	members := func(list []cert.Member) string {
		var text []string
		for _, m := range list {
			text = append(text, m.Signer.Hex()+" "+b(m.NodeWallet)+" "+m.EvmWallet.Hex())
		}
		return "[" + strings.Join(text, ", ") + "]"
	}
	ours, theirs := doc.Values, g.Values
	for _, x := range []struct{ name, ours, theirs string }{
		{"Token", b(ours.Token), b(theirs.Token)}, {"Mint", b(ours.Mint), b(theirs.Mint)},
		{"Custody", b(ours.Custody), b(theirs.Custody)}, {"Bonds", b(ours.Bonds), b(theirs.Bonds)},
		{"Exchange", b(ours.Exchange), b(theirs.Exchange)}, {"Attest", b(ours.Attest), b(theirs.Attest)},
		{"Tally", b(ours.Tally), b(theirs.Tally)}, {"Rewards", b(ours.Rewards), b(theirs.Rewards)},
		{"Gov", b(ours.Gov), b(theirs.Gov)}, {"vault", ours.Vault.Hex(), theirs.Vault.Hex()},
		{"set 0", members(doc.Set0), members(g.Set0)}, {"cap", ours.Cap.String(), theirs.Cap.String()},
		{"daily cap", ours.DailyCap.String(), theirs.DailyCap.String()},
		{"conservative price", ours.ConservativePrice.String(), theirs.ConservativePrice.String()},
		{"t0", fmt.Sprint(ours.T0), fmt.Sprint(theirs.T0)},
		{"versions", strings.Join(doc.Versions, ","), g.Versions},
	} {
		if x.ours != x.theirs {
			out = append(out, fmt.Sprintf("%s: %s here, %s there", x.name, x.ours, x.theirs))
		}
	}
	return out
}
