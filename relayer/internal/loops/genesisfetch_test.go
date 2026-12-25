package loops_test

// Review of the night's fixes, M-5: the genesis file a member gives is kept only if the signature in it is by the signer
// it names. A member could else name the fetching relayer and have it find, at its next start, an own file that does
// not fit.

import (
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

func TestAGenesisFileUnderAnotherSignersNameIsNotKept(t *testing.T) {
	t.Parallel()
	// both orders, whatever order the members are asked in; 0: nobody has a good file
	for name, at := range map[string][2]int{"relayer 2 has the good file": {1, 2}, "relayer 1 has it": {2, 1},
		"the only file": {1, 0}} {
		liar, good := at[0], at[1]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			f := c.W.GenesisFact()
			hash := f.StructHash(c.W.Bridge())
			file := func(signer int, sig []byte) publish.CertFile {
				return publish.CertFile{Type: cert.Genesis.Name(), Key: f.Key(), Fields: f.FieldsText(), Payload: f.Payload,
					StructHash: hexutil.Encode(hash[:]), Signer: c.W.Identities[signer].Signer.Address().Hex(),
					Signature: hexutil.Encode(sig), Version: "test"}
			}
			junk := make([]byte, 65)
			junk[0], junk[32], junk[64] = 1, 1, 27
			must(t, c.Envs[liar].Pub.PutCert(file(0, junk))) // the victim's name, nobody's signature
			sig, err := c.W.Identities[max(good, 1)].Signer.SignDigest(cert.Digest(c.W.ChainID(), f, c.W.Bridge(), c.W.VaultAddress()))
			must(t, err)
			if good != 0 {
				must(t, c.Envs[good].Pub.PutCert(file(good, sig[:])))
			}
			e := c.Envs[0]
			e.refresh(t)
			must(t, e.L.GenesisStep(ctx))
			if e.L.View.Genesis == nil {
				t.Fatal("the values of the genesis are not taken") // they are Registry's, whoever serves them
			}
			got, ok, err := e.Pub.GetCert(cert.Genesis, "0")
			must(t, err)
			if ok != (good != 0) || ok && got.Signature != hexutil.Encode(sig[:]) {
				t.Errorf("kept %t: signer %s, signature %s", ok, got.Signer, got.Signature)
			}
		})
	}
}
