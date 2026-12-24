package pipeline_test

// The final review, I-1: certificates signed before the relayer changed its key.

import (
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func (r *rig) signerOf(f cert.Fact, sig string) common.Address {
	r.t.Helper()
	a, err := eip712.Recover(cert.Digest(r.w.ChainID(), f, r.w.Bridge(), r.w.VaultAddress()),
		[65]byte(hexutil.MustDecode(sig)))
	must(r.t, err)
	return a
}

// A certificate that waits is signed again over the same fact, and posted again if the old signature was; one that is
// settled everywhere is not, and its file names the key that signed it.
func TestRestoreAfterARotation(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	facts := r.burns(2)
	n := r.nodes[0]
	n.urls = map[common.Address]string{} // no URL of its own: it posts
	n.build()
	r.sign(burnItem(facts[0]), 0)
	r.sign(burnItem(facts[1]), 0)
	must(t, n.p.PostStep(ctx))
	posts := r.posts()
	n.collect()
	n.collect()
	must(t, n.p.PostStep(ctx))
	if posts != 2 || r.posts() != 2 {
		t.Fatalf("%d posts, then %d", posts, r.posts())
	}
	must(t, n.st.SetRelayState(cert.Burn, facts[0].Key(), cert.TargetCustody,
		store.RelayRec{State: store.RelayFinal, Answer: "applied"}))

	old := r.w.Identities[0].Signer.Address()
	key, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	n.signer = &countingSigner{Signer: key}
	n.open()
	must(t, n.p.Restore(ctx))
	for i, want := range []common.Address{old, key.Address()} {
		f, _, err := n.pub.GetCert(cert.Burn, facts[i].Key())
		must(t, err)
		if a := r.signerOf(facts[i], f.Signature); a != want || common.HexToAddress(f.Signer) != want {
			t.Errorf("burn %d: the file names %s and is signed by %s, want %s", i, f.Signer, a, want)
		}
		rec, _, err := n.st.Cert(cert.Burn, facts[i].Key())
		must(t, err)
		if hexutil.Encode(rec.Sig[:]) != f.Signature || rec.Hash != facts[i].StructHash(r.w.Bridge()) {
			t.Errorf("burn %d: the store and the file differ", i)
		}
	}
	if n.signer.n != 1 {
		t.Errorf("%d signatures", n.signer.n)
	}
	n.collect()
	must(t, n.p.PostStep(ctx))
	if r.posts() != 3 {
		t.Errorf("%d posts: the new signature is not posted", r.posts())
	}
	// the next start signs nothing
	n.open()
	must(t, n.p.Restore(ctx))
	if n.signer.n != 1 {
		t.Errorf("signed again: %d", n.signer.n)
	}
}
