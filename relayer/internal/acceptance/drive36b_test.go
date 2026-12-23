//go:build faults && acceptance

// What the attacks and the worked scenarios of spec §16 need beyond the harness: the vault as anyone reads and calls
// it, claims signed or collected by hand, and the certificates and messages a coalition signs with its own keys.
package acceptance_test

import (
	"bytes"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// micro is one CS or one csUSDC, both of 6 decimals.
const micro = 1_000_000

// colluders are R4 to R7, the four of seven that are not founders: T = 4.
var colluders = []int{3, 4, 5, 6}

// ---- the vault ----------------------------------------------------------------------------------

// finalBlock lets what was just sent become final and answers the finalized block.
func (c *cluster) finalBlock() (number, at uint64) {
	c.t.Helper()
	c.W.Advance(10 * time.Second)
	h, err := c.W.Source(0).FinalizedHeader(ctx)
	must(c.t, err)
	return h.Number.Uint64(), h.Time
}

// userUsdc is what the vault holds of its users.
func (c *cluster) userUsdc() int64 {
	c.t.Helper()
	n, _ := c.finalBlock()
	v, err := c.W.VaultReader().Values(ctx, n)
	must(c.t, err)
	return int64(v.UserUsdc)
}

func (c *cluster) vaultPaused() (paused, full bool) {
	c.t.Helper()
	n, _ := c.finalBlock()
	paused, full, err := c.W.VaultReader().Paused(ctx, n)
	must(c.t, err)
	return paused, full
}

// bySigner are the identities ids in the order of their signer addresses, as the vault takes signatures.
func (c *cluster) bySigner(ids []int) []int {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b int) int {
		x, y := c.W.Identities[a].Signer.Address(), c.W.Identities[b].Signer.Address()
		return bytes.Compare(x[:], y[:])
	})
	return ids
}

// vaultSend sends a vault message signed by ids, from the submitter account of the first of them.
func (c *cluster) vaultSend(kind string, m eip712.Message, ids ...int) error {
	c.t.Helper()
	digest := eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(c.W.ChainID()), c.W.VaultAddress()), m)
	u := evm.SignedUpdate{Kind: kind, Message: m}
	for _, i := range c.bySigner(ids) {
		sig, err := c.W.Identities[i].Signer.SignDigest(digest)
		must(c.t, err)
		u.Sigs = append(u.Sigs, sig)
	}
	_, err := c.W.Submitter(ids[0]).Submit(ctx, u)
	return err
}

// claimOf is a claim of kind 0 that ids sign with their own keys, whether or not Credits records it.
func (c *cluster) claimOf(id uint64, to common.Address, amount int64, ids ...int) error {
	claim := eip712.Claim{WithdrawalID: id, To: to, Amount: big.NewInt(amount)}
	return c.W.Claim(claim, c.W.SignClaim(claim, ids...))
}

// signedClaim is a claim with the signatures the relayers published for it.
type signedClaim struct {
	claim eip712.Claim
	sigs  map[int][65]byte
}

// collect keeps the signatures the running relayers publish for withdrawal id: a claim page does the same, and they
// stay good when a relayer goes away.
func (c *cluster) collect(id uint64) signedClaim {
	c.t.Helper()
	s := signedClaim{sigs: map[int][65]byte{}}
	for _, x := range c.N {
		if !x.up {
			continue
		}
		f, ok, err := x.pub.GetClaim(id)
		must(c.t, err)
		if !ok {
			continue
		}
		amount, ok := new(big.Int).SetString(f.Amount, 10)
		if !ok {
			c.t.Fatalf("withdrawal %d: amount %q", id, f.Amount)
		}
		s.claim = eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
			Fallback: common.HexToAddress(f.Fallback)}
		copy(s.claim.CreditsTo[:], hexutil.MustDecode(f.CreditsTo))
		s.sigs[x.i] = [65]byte(hexutil.MustDecode(f.Signature))
	}
	return s
}

// payWith sends the claim with the signatures of ids only.
func (c *cluster) payWith(s signedClaim, ids ...int) error {
	c.t.Helper()
	var sigs [][65]byte
	for _, i := range c.bySigner(ids) {
		sig, ok := s.sigs[i]
		if !ok {
			c.t.Fatalf("withdrawal %d: no signature of relayer %d", s.claim.WithdrawalID, i)
		}
		sigs = append(sigs, sig)
	}
	return c.W.Claim(s.claim, sigs)
}

// refused fails unless err is a refusal that names word: the vault's is in the error, a Credits contract's is only in
// the node's last refusal.
func (c *cluster) refused(err error, word string) {
	c.t.Helper()
	if err == nil || !strings.Contains(err.Error()+" / "+c.W.LastRefusal(), word) {
		c.t.Fatalf("refusal %q expected, got: %v (%s)", word, err, c.W.LastRefusal())
	}
}

// ---- Credits ------------------------------------------------------------------------------------

// burn is a user's burnForEvm that runs until at least sigs relayers publish its claim.
func (c *cluster) burn(wallet [32]byte, amt int64, to common.Address, sigs int) signedClaim {
	c.t.Helper()
	id, err := c.W.BurnForEvm(wallet, units.CsUSDC(amt), to)
	must(c.t, err)
	c.until("claim signed", 30, func() bool { return len(c.claimFiles(id)) >= sigs })
	return c.collect(id)
}

// forge relays the fact f, signed by ids with their own keys, from the node of the first of them.
func (c *cluster) forge(to contracts.Common, f cert.Fact, ids ...int) error {
	res, err := to.Relay(ctx, c.W.Sign(f, ids...))
	if err == nil && res.Answer != "applied" {
		c.t.Logf("%s answered %s %s", f.Type.Name(), res.Answer, res.Detail)
	}
	return err
}

func (c *cluster) claimableCS(wallet [32]byte) int64 {
	c.t.Helper()
	v, err := c.W.Exchange(0).CsClaimable(ctx, wallet)
	must(c.t, err)
	return int64(v)
}

// failedCheck says whether relayer i's watchdog has failed the check.
func (c *cluster) failedCheck(i int, check string) bool {
	b := c.N[i].logs
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Contains(b.b.String(), "check="+check+" ")
}

// simOptions are a world of n relayers with f founders, a vault of 10,000 USDC and 2,000 a day; price is Exchange's
// conservative price, 0 the sim's default.
func simOptions(n, f int, price units.Price) sim.Options {
	return sim.Options{Relayers: n, Founders: f, Cap: 10_000 * micro, DailyCap: 2_000 * micro, ConservativePrice: price}
}

// bindArgs is a Bind of node to signer and csReturn-unchanged data, signed by wallet as the Polygon wallet and by key.
func bindArgs(c *cluster, node [32]byte, evmWallet common.Address, key *keys.ECKey, ret [32]byte, nonce uint64,
	wallet *keys.ECKey) contracts.BindArgs {
	c.t.Helper()
	chain := new(big.Int).SetUint64(c.W.ChainID())
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: node, EvmWallet: evmWallet,
		EvmSigner: key.Address(), CsReturn: ret, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: nonce})
	ws, err := wallet.SignDigest(d)
	must(c.t, err)
	ss, err := key.SignDigest(d)
	must(c.t, err)
	return contracts.BindArgs{NodeWallet: node, EvmWallet: evmWallet, EvmSigner: key.Address(), CsReturn: ret,
		Nonce: nonce, WalletSig: ws, SignerSig: ss[:]}
}

// genesisFiles gives every relayer the file of the genesis, which a real one has of its own signature or from a member:
// this harness's genesis is relayed by the world. BandStep and the rewards need its T0.
func (c *cluster) genesisFiles() {
	c.t.Helper()
	for _, x := range c.N {
		c.genesisFile(x.i)
	}
}

// genesisFile gives relayer i that file.
func (c *cluster) genesisFile(i int) {
	c.t.Helper()
	f := c.W.GenesisFact()
	hash, sig := f.StructHash(c.W.Bridge()), c.W.Sign(f, i).Sigs[0]
	must(c.t, c.N[i].pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: c.W.Identities[i].Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:])}))
}

// checks are the checks relayer i's watchdog found failed, for a failure's message.
func (c *cluster) checks(i int) (out []string) {
	c.t.Helper()
	b := c.N[i].logs
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, l := range strings.Split(b.b.String(), "\n") {
		if _, x, ok := strings.Cut(l, " check="); ok {
			name, _, _ := strings.Cut(x, " ")
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}
