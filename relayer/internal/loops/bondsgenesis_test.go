package loops_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

type genesisOnly struct {
	contracts.Common
	hash [32]byte
	has  bool
	err  error
}

func (g genesisOnly) Genesis(context.Context) ([32]byte, bool, error) { return g.hash, g.has, g.err }

type signedNothing struct{ err error }

func (s signedNothing) Cert(cert.Type, string) (store.CertRecord, bool, error) {
	return store.CertRecord{}, false, s.err
}

func (signedNothing) Report(string) ([]byte, bool, error) { return nil, false, nil }

func TestBondsGenesisCheck(t *testing.T) {
	t.Parallel()
	w := sim.NewWorld(sim.Options{Relayers: 3, Founders: 3})
	real := w.GenesisFact()
	hash := real.StructHash(w.Bridge())
	other := [32]byte{1}
	of := func(h [32]byte) genesisOnly { return genesisOnly{hash: h, has: true} }
	none, broken := genesisOnly{}, genesisOnly{err: errors.New("node down")}
	file := func(f cert.Fact) *publish.Publisher {
		p, err := publish.New(t.TempDir(), w.ChainID(), w.Bridge())
		must(t, err)
		sig, h := w.Sign(f, 0).Sigs[0], f.StructHash(w.Bridge())
		must(t, p.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(h[:]),
			Fields: f.FieldsText(), Payload: f.Payload, Signer: w.Identities[0].Signer.Address().Hex(),
			Signature: hexutil.Encode(sig[:])}))
		return p
	}
	values, set0, err := loops.DecodeGenesis(real)
	must(t, err)
	values.Cap--
	changed, err := cert.NewGenesis(values, set0, []string{"0.1.0"})
	must(t, err)
	for _, x := range []struct {
		name            string
		bonds, registry genesisOnly
		pub             *publish.Publisher
		published       *[32]byte
		signed          error
		lock            bool
		want            string // of the error; "": passes
	}{
		{name: "all agree", bonds: of(hash), registry: of(hash), pub: file(real), published: &hash, lock: true},
		{name: "a payment before the genesis", bonds: none, registry: none},
		{name: "no lock before the genesis", bonds: none, registry: none, lock: true, want: "no genesis yet"},
		{name: "stranger's, Registry's known", bonds: of(other), registry: of(hash), lock: true, want: "Registry's"},
		{name: "stranger's, a payment", bonds: of(other), registry: of(hash), want: "Registry's"},
		{name: "no Registry genesis", bonds: of(hash), registry: none, lock: true, want: "lock-bond -genesis-hash"},
		{name: "the operator's hash alone", bonds: of(hash), registry: none, published: &hash, lock: true},
		{name: "not the operator's", bonds: of(other), registry: none, published: &hash, lock: true, want: "published"},
		{name: "not the file's", bonds: of(hash), registry: of(hash), pub: file(changed), lock: true, want: "genesis file"},
		{name: "Bonds unread", bonds: broken, registry: of(hash), lock: true, want: "node down"},
		{name: "Registry unread", bonds: of(hash), registry: broken, published: &hash, lock: true, want: "node down"},
		{name: "store unread", bonds: of(hash), registry: of(hash), signed: errors.New("disk"), lock: true, want: "disk"},
	} {
		err := loops.BondsGenesis{Bonds: x.bonds, Registry: x.registry, Store: signedNothing{x.signed}, Pub: x.pub,
			Bridge: w.Bridge(), Published: x.published}.Check(ctx, x.lock)
		if x.want == "" && err != nil || x.want != "" && (err == nil || !strings.Contains(err.Error(), x.want)) {
			t.Errorf("%s: %v, want %q", x.name, err, x.want)
		}
	}
}
