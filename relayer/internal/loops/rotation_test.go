package loops_test

// The final review, I-1: what the loops signed before the relayer changed its key.

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// restartWith starts relayer i's loops again with a new signing key.
func (c *cluster) restartWith(t *testing.T, i int) common.Address {
	t.Helper()
	key := newKey(t)
	c.W.Identities[i].Signer = key
	c.Envs[i].start(t)
	return key.Address()
}

// signerOf is who signed the published claim file of id.
func (e *env) signerOf(t *testing.T, id uint64) common.Address {
	t.Helper()
	w, _ := e.W.Record(id)
	f, ok, err := e.Pub.GetClaim(id)
	must(t, err)
	if !ok {
		t.Fatal("no claim file")
	}
	a, err := eip712.Recover(eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(e.W.ChainID()),
		e.W.VaultAddress()), w.Claim()), [65]byte(hexutil.MustDecode(f.Signature)))
	must(t, err)
	return a
}

// A claim is signed again under the rules of a first signature: not while a pause holds it back.
func TestClaimIsSignedAgainOnlyWhenItMayBeSigned(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 5000*usd)
	small, big := c.burn(t, 5*usd), c.burn(t, 2000*usd)
	c.record(t, small, big)
	e := c.Envs[0]
	c.sign(t, e)
	c.sign(t, e)
	old := e.signerOf(t, big)
	key := c.restartWith(t, 0)
	e.refresh(t)
	e.L.WatchdogOK = false
	must(t, loops.WithdrawalStep(ctx, e.L))
	if e.signerOf(t, small) != old {
		t.Fatal("signed while the watchdog fails")
	}
	e.refresh(t)
	e.L.View.TokenPause.Kind = 1
	must(t, loops.WithdrawalStep(ctx, e.L))
	if e.signerOf(t, small) != key || e.signerOf(t, big) != old {
		t.Fatalf("in a single pause: %s %s", e.signerOf(t, small), e.signerOf(t, big))
	}
	e.withdraw(t)
	if e.signerOf(t, big) != key {
		t.Fatal("not signed after the pause", e.L.Alarms)
	}
	want, _ := c.W.Record(big)
	if s, _, err := e.Store.SignedWithdrawal(big); err != nil || s.ClaimHash != want.Hash {
		t.Fatal("another claim", err)
	}
}

// Claims whose records Custody has compacted are signed again too.
func TestCompactedClaimIsSignedAgain(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 6000*usd)
	first, large := c.burn(t, 5*usd), c.burn(t, 2000*usd)
	c.record(t, first, large)
	e := c.Envs[0]
	c.sign(t, e)
	for i := range 520 {
		c.record(t, c.burn(t, 5*usd+50_000))
		if i%100 == 99 {
			c.deep(t)
		}
	}
	c.deep(t)
	if _, ok := c.W.Record(first); ok || !e.claimed(t, first) {
		t.Fatal("not compacted, or not signed")
	}
	before, _, err := e.Pub.GetClaim(first)
	must(t, err)
	key := c.restartWith(t, 0)
	// a pause by one relayer holds the large one back, compacted or not
	e.refresh(t)
	e.L.View.TokenPause.Kind = 1
	must(t, loops.WithdrawalStep(ctx, e.L))
	big, _, err := e.Pub.GetClaim(large)
	must(t, err)
	if common.HexToAddress(big.Signer) == key {
		t.Fatal("the large one is signed in a single pause")
	}
	e.withdraw(t)
	if big, _, err = e.Pub.GetClaim(large); err != nil || common.HexToAddress(big.Signer) != key {
		t.Fatal("the large one is not signed after the pause", err)
	}
	f, _, err := e.Pub.GetClaim(first)
	must(t, err)
	if common.HexToAddress(f.Signer) != key || f.ClaimHash != before.ClaimHash || f.Signature == before.Signature {
		t.Fatalf("%+v %v", f, e.L.Alarms)
	}
}

// What the operator signed for the vault is signed again with the new key: the same message.
func TestOperatorsVaultMessageIsSignedAgain(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.SignAndPublish(e.L, "unpause", 1, eip712.Unpause{Nonce: 1, Unfounded: true}))
	before, _, err := e.Pub.GetUpdate("unpause", 1)
	must(t, err)
	key := c.restartWith(t, 0)
	c.update(t, e)
	f, _, err := e.Pub.GetUpdate("unpause", 1)
	must(t, err)
	d := eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(c.W.ChainID()), c.W.VaultAddress()),
		eip712.Unpause{Nonce: 1, Unfounded: true})
	a, err := eip712.Recover(d, [65]byte(hexutil.MustDecode(f.Signature)))
	must(t, err)
	hash, sig, _, err := e.Store.VaultSig("unpause", 1)
	must(t, err)
	if a != key || common.HexToAddress(f.Signer) != key || f.MessageHash != before.MessageHash ||
		hexutil.Encode(hash[:]) != f.MessageHash || hexutil.Encode(sig[:]) != f.Signature {
		t.Fatalf("%+v signed by %s, the key is %s", f, a, key)
	}
}

// An own file that is not the message the store holds is not signed again.
func TestAnotherVaultMessageIsNotSignedAgain(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.SignAndPublish(e.L, "unpause", 1, eip712.Unpause{Nonce: 1, Unfounded: true}))
	f, _, err := e.Pub.GetUpdate("unpause", 1)
	must(t, err)
	domain := eip712.VaultDomain(new(big.Int).SetUint64(c.W.ChainID()), c.W.VaultAddress())
	if f.Message, err = eip712.TypedDataJSON(domain, eip712.Unpause{Nonce: 1}); err != nil {
		t.Fatal(err)
	}
	must(t, e.Pub.PutUpdate(f))
	key := c.restartWith(t, 0)
	c.update(t, e)
	if f, _, err = e.Pub.GetUpdate("unpause", 1); err != nil || common.HexToAddress(f.Signer) == key {
		t.Fatal("signed", err)
	}
	if !e.alarm(loops.AlarmCertConflict) {
		t.Fatal("no alarm", e.L.Alarms)
	}
}

type reported struct {
	mintAPI
	sigs *[][65]byte
}

func (m reported) ReportMintSigs(ctx context.Context, f cert.Fact, sigs [][65]byte) (string, error) {
	*m.sigs = append(*m.sigs, sigs...)
	return "", nil
}

// The signature a relayer reports for its participation is one of its present key.
func TestReportedMintSignatureIsOfThePresentKey(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.cycle(t)
	s := c.W.Sign(c.W.MintFact(id), 1, 2)
	must(t, c.W.Mint(1).Mint(ctx, s.Fact, s.Sigs))
	key := c.restartWith(t, 0)
	var sigs [][65]byte
	e.L.Ten.Mint = reported{mintAPI: e.L.Ten.Mint, sigs: &sigs}
	e.refresh(t)
	e.L.Self.MemberIndex[cert.TargetMint] = 0 // as once Mint's copy holds the new key
	rec, err := e.Ten.Mint.MintRecord(ctx, id)
	must(t, err)
	if rec.Mask&1 != 0 {
		e.L.Self.MemberIndex[cert.TargetMint] = 3
	}
	must(t, loops.ReportMintStep(ctx, e.L))
	if len(sigs) != 1 {
		t.Fatal("reported", len(sigs))
	}
	a, err := eip712.Recover(cert.Digest(c.W.ChainID(), s.Fact, c.W.Bridge(), c.W.VaultAddress()), sigs[0])
	must(t, err)
	if a != key {
		t.Fatalf("signed by %s, the key is %s", a, key)
	}
}

// custodyWithout is a Custody that has no withdrawal from id on.
type custodyWithout struct {
	contracts.Custody
	id uint64
}

func (c custodyWithout) Withdrawal(ctx context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	if id >= c.id {
		return contracts.Withdrawal{}, false, nil
	}
	return c.Custody.Withdrawal(ctx, id)
}

func (c custodyWithout) NextWithdrawalID(context.Context) (uint64, error) { return c.id, nil }

// A claim whose withdrawal Custody no longer has, with a watchdog that has not seen it, is not signed again.
func TestClaimOfALostWithdrawalIsNotSignedAgain(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 5000*usd)
	id := c.burn(t, 5*usd)
	c.record(t, id)
	e := c.Envs[0]
	c.sign(t, e)
	c.sign(t, e)
	old := e.signerOf(t, id)
	c.restartWith(t, 0)
	e.L.Ten.Custody = custodyWithout{e.L.Ten.Custody, id}
	e.withdraw(t)
	if e.signerOf(t, id) != old || !e.alarm(loops.AlarmCertConflict) {
		t.Fatal("signed again, or no alarm", e.L.Alarms)
	}
}
