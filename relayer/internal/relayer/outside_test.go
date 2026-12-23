// A withdrawal this relayer signed and the store does not hold: an index entry whose file is gone, and an id older
// than anything the index or the store knows.
package relayer_test

import (
	"context"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// lostWithFile has relayer 0 sign a claim, then loses its store and the claim's file but not its index.
func lostWithFile(t *testing.T) (g *rig, x *node, id uint64, file publish.ClaimFile) {
	t.Helper()
	g = three(t)
	id, _ = claimed(t, g)
	x = g.Nodes[0]
	file, _, err := x.pub.GetClaim(id)
	must(t, err)
	x.r.Close()
	must(t, x.st.Close())
	must(t, os.RemoveAll(filepath.Dir(x.storePath())))
	must(t, os.Remove(filepath.Join(x.tree(), "claims", strconv.FormatUint(id, 10)+".json")))
	g.W.Restart(x.i)
	x.open(t)
	x.start(t)
	return g, x, id, file
}

func hasWithdrawal(t *testing.T, x *node, id uint64) bool {
	t.Helper()
	_, ok, err := x.st.SignedWithdrawal(id)
	must(t, err)
	return ok
}

func (g *rig) burn(t *testing.T) uint64 {
	t.Helper()
	id, err := g.W.BurnForEvm(user(1), 10_000_000, common.Address{19: 9})
	must(t, err)
	return id
}

func TestIndexEntryWithoutFileIsNotSigned(t *testing.T) {
	t.Parallel()
	g, x, id, file := lostWithFile(t)
	other := g.burn(t)
	g.run(t, 12)
	if hasWithdrawal(t, x, id) || !x.alarm("claim-file-missing") {
		t.Fatal("signed an id whose file is gone", x.r.Alarms())
	}
	if !hasWithdrawal(t, x, other) || signedRecords(t, x) == 0 {
		t.Fatal("the other ids did not go on", x.r.Alarms())
	}
	// the file is back
	must(t, x.pub.PutClaim(file))
	g.jump(t, 11*time.Minute)
	g.run(t, 3)
	if !hasWithdrawal(t, x, id) || x.alarm("claim-file-missing") {
		t.Fatal("not taken back", x.r.Alarms())
	}
}

func TestIndexEntryWithoutFileIsReleasedByItsClaimOnTheVault(t *testing.T) {
	t.Parallel()
	g, x, id, file := lostWithFile(t)
	g.run(t, 2)
	if !x.alarm("claim-file-missing") {
		t.Fatal(x.r.Alarms())
	}
	amount, ok := new(big.Int).SetString(file.Amount, 10)
	if !ok {
		t.Fatal(file.Amount)
	}
	claim := eip712.Claim{WithdrawalID: id, Kind: file.Kind, To: common.HexToAddress(file.To), Amount: amount,
		Fallback: common.HexToAddress(file.Fallback)}
	copy(claim.CreditsTo[:], hexutil.MustDecode(file.CreditsTo))
	var sigs [][65]byte
	others := slices.Clone(g.Nodes[1:])
	slices.SortFunc(others, func(a, b *node) int {
		x, y := g.W.Identities[a.i].Signer.Address(), g.W.Identities[b.i].Signer.Address()
		return x.Cmp(y)
	})
	for _, n := range others {
		f, _, err := n.pub.GetClaim(id)
		must(t, err)
		sigs = append(sigs, [65]byte(hexutil.MustDecode(f.Signature)))
	}
	must(t, g.W.Claim(claim, sigs))
	g.jump(t, 11*time.Minute) // an alarm stands for 10
	g.run(t, 4)
	if x.alarm("claim-file-missing") || hasWithdrawal(t, x, id) {
		t.Fatal("not released", x.r.Alarms())
	}
}

// oldOwnURL serves, under any id, a claim this relayer signed over another subject, and an index that does not list
// it.
type oldOwnURL struct {
	publish.PeerFetcher
	x *node
}

func (o oldOwnURL) ClaimIndex(context.Context, string) ([]uint64, error) {
	return nil, publish.ErrPeerNotFound
}

func (o oldOwnURL) Claim(_ context.Context, _ string, id uint64) (publish.ClaimFile, error) {
	w, me := o.x.rig.W, o.x.rig.W.Identities[o.x.i]
	c := eip712.Claim{WithdrawalID: id, To: common.Address{19: 1}, Amount: big.NewInt(1),
		Fallback: common.Address{19: 1}}
	domain := eip712.VaultDomain(new(big.Int).SetUint64(w.ChainID()), w.VaultAddress())
	sig, err := me.Signer.SignDigest(eip712.Digest(domain, c))
	if err != nil {
		return publish.ClaimFile{}, err
	}
	hash := eip712.HashStruct(c)
	return publish.ClaimFile{ChainID: strconv.FormatUint(w.ChainID(), 10), Vault: w.VaultAddress().Hex(),
		WithdrawalID: strconv.FormatUint(id, 10), To: c.To.Hex(), Amount: "1", CreditsTo: hexutil.Encode(c.CreditsTo[:]),
		Fallback: c.Fallback.Hex(), Signer: me.Signer.Address().Hex(), ClaimHash: hexutil.Encode(hash[:]),
		Signature: hexutil.Encode(sig[:])}, nil
}

func TestIDOlderThanTheIndexSignedOverAnotherHashIsNeverSigned(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	// a store with a history that begins at id 1000, which the operator says is not whole
	f := g.W.MintFact(g.W.Deposit(user(2), 100_000_000, 0))
	must(t, x.st.RecordFact(store.CertRecord{Type: cert.Mint, Key: f.Key(), Hash: f.StructHash(g.W.Bridge()),
		AtMs: g.W.NowMs(), Fields: f.FieldsText(), Payload: f.Payload, Targets: 1 << cert.TargetMint}))
	must(t, x.st.RecordWithdrawal(store.Signed{ID: 1000, ClaimHash: [32]byte{1}}))
	must(t, x.st.SetClaimed(1000))
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.change = func(d *relayer.Deps) { d.Own = oldOwnURL{d.Own, x} }
	x.restart(t)
	g.W.Deposit(user(1), 100_000_000, 0)
	g.run(t, 8)
	id := g.burn(t)
	g.run(t, 12)
	if _, ok, err := g.Nodes[1].pub.GetClaim(id); err != nil || !ok {
		t.Fatal("the others did not sign", err, g.Nodes[1].r.Alarms())
	}
	// what was found signed is taken into the store, and nothing else is signed or published for the id
	theirs, ok, err := g.Nodes[1].pub.GetClaim(id)
	must(t, err)
	if _, published, err := x.pub.GetClaim(id); err != nil || published {
		t.Fatal("published", err, ok)
	}
	got, held, err := x.st.SignedWithdrawal(id)
	must(t, err)
	if !held || hexutil.Encode(got.ClaimHash[:]) == theirs.ClaimHash {
		t.Fatal("signed the chain's claim", held)
	}
	if !strings.Contains(x.logs.String(), "alarm cert-conflict") {
		t.Fatal("no alarm", x.r.Alarms())
	}
}
