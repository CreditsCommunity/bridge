package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// counted is the submitter, noting each update sent.
type counted struct {
	evm.Submitter
	sent *[]evm.SignedUpdate
}

func (s counted) Submit(ctx context.Context, u evm.SignedUpdate) (common.Hash, error) {
	*s.sent = append(*s.sent, u)
	return s.Submitter.Submit(ctx, u)
}

// sends counts what each relayer's submitter sends.
func (c *cluster) sends() *[]evm.SignedUpdate {
	sent := &[]evm.SignedUpdate{}
	for _, e := range c.Envs {
		e.L.Submitter = counted{e.L.Submitter, sent}
	}
	return sent
}

// fund gives every submitter 10 POL.
func (c *cluster) fund() {
	for _, id := range c.W.Identities {
		c.W.SetPOL(id.Submitter.Address(), new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)))
	}
}

// submitRounds runs SubmitterStep of envs, lets the 0-120 s pass and runs it again, then lets the chain settle.
func (c *cluster) submitRounds(t *testing.T, envs ...*env) {
	t.Helper()
	if len(envs) == 0 {
		envs = c.Envs
	}
	for range 2 {
		for _, e := range envs {
			e.refresh(t)
			must(t, loops.SubmitterStep(ctx, e.L))
		}
		c.jump(t, 121*time.Second)
	}
}

func (c *cluster) vaultNonce(t *testing.T, kind uint8) uint64 {
	t.Helper()
	e := c.Envs[0]
	e.refresh(t)
	n, err := e.L.Vault.Nonce(ctx, kind, e.L.Finalized.Number.Uint64())
	must(t, err)
	return n
}

func (c *cluster) vaultValues(t *testing.T) cert.VaultValues {
	t.Helper()
	e := c.Envs[0]
	e.refresh(t)
	v, err := e.L.Vault.Values(ctx, e.L.Finalized.Number.Uint64())
	must(t, err)
	return v
}

func (c *cluster) update(t *testing.T, envs ...*env) {
	t.Helper()
	if len(envs) == 0 {
		envs = c.Envs
	}
	for _, e := range envs {
		e.refresh(t)
		must(t, loops.UpdatesStep(ctx, e.L))
	}
}

func signedVault(t *testing.T, e *env, kind string, nonce uint64) bool {
	t.Helper()
	_, _, ok, err := e.Store.VaultSig(kind, nonce)
	must(t, err)
	return ok
}

func capValue(cap, daily units.CsUSDC) string { return cap.String() + "|" + daily.String() }

func TestVaultActionsInSeqOrder(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	v := c.vaultValues(t)
	c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
	c.govern(t, "cap", "", capValue(v.Cap/4, v.DailyCap/4))
	start := c.vaultNonce(t, evm.KindCap)
	c.update(t)
	if !signedVault(t, c.Envs[0], "cap", start+1) || signedVault(t, c.Envs[0], "cap", start+2) {
		t.Fatal("want the first seq alone")
	}
	c.submitRounds(t)
	if got := c.vaultValues(t).Cap; got != v.Cap/2 || c.vaultNonce(t, evm.KindCap) != start+1 {
		t.Fatal("first cap not applied", got)
	}
	c.update(t)
	c.submitRounds(t)
	if got := c.vaultValues(t).Cap; got != v.Cap/4 || c.vaultNonce(t, evm.KindCap) != start+2 {
		t.Fatal("second cap not applied", got)
	}
}

func TestFounderRemovalCancelUsesNonce8(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	founder := c.W.Identities[2].Signer.Address()
	for _, e := range c.Envs[:2] {
		e.refresh(t)
		must(t, loops.SignAndPublish(e.L, "founderremoval", 1, eip712.FounderRemoval{Nonce: 1, Founder: founder}))
	}
	c.submitRounds(t)
	if c.vaultNonce(t, evm.KindFounderRemoval) != 1 {
		t.Fatal("removal not requested:", c.W.LastRefusal())
	}
	for _, e := range c.Envs[:2] {
		e.refresh(t)
		must(t, loops.SignAndPublish(e.L, "founderremovalcancel", 1,
			eip712.FounderRemovalCancel{Nonce: 1, Founder: founder}))
	}
	c.submitRounds(t)
	if c.vaultNonce(t, evm.KindFounderRemovalCancel) != 1 {
		t.Fatal("cancel not applied:", c.W.LastRefusal())
	}
}

// signSet signs set 1 of ids in each of envs, as SetsStep does.
func (c *cluster) signSet(t *testing.T, envs []*env, ids []int) {
	t.Helper()
	f := c.W.SignerSetFact(1, ids, false)
	for _, e := range envs {
		e.refresh(t)
		must(t, e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetToken}}))
		rec, ok, err := e.Store.Cert(cert.SignerSet, f.Key())
		must(t, err)
		if !ok {
			t.Fatal("not signed")
		}
		must(t, e.Store.RecordVaultSig("signerset", 1, rec.Hash, rec.Sig))
	}
}

func TestSignerSetSubmittedToVault(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 14)
	c.fund()
	for range 5 { // the deposits fill the gas pool
		c.W.Deposit([32]byte{31: 1}, 100_000_000, 0)
	}
	for i := range c.Envs {
		must(t, c.W.SetSubmitter(i))
	}
	sent := c.sends()
	ids := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	c.signSet(t, c.Envs[:7], ids)
	c.update(t, c.Envs[:7]...)
	c.submitRounds(t)
	if len(*sent) != 0 || c.vaultValues(t).SignerNonce != 0 {
		t.Fatal("submitted with 7 of 14")
	}
	c.signSet(t, c.Envs[7:8], ids)
	c.update(t, c.Envs[:8]...)
	// nothing goes before the random delay has been drawn and has passed
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.SubmitterStep(ctx, e.L))
	if len(*sent) != 0 {
		t.Fatal("sent with no delay")
	}
	c.submitRounds(t)
	if c.vaultValues(t).SignerNonce != 1 {
		t.Fatal("set not applied:", c.W.LastRefusal())
	}
	refunded := 0
	for _, id := range c.W.Identities {
		if c.W.Refunds(id.Submitter.Address()).Sign() > 0 {
			refunded++
		}
	}
	if refunded != 1 || len((*sent)[0].Sigs) != 8 {
		t.Fatalf("%d refunded, %d signatures", refunded, len((*sent)[0].Sigs))
	}
}

// approveCap has Gov approve a halved cap and envs sign it.
func (c *cluster) approveCap(t *testing.T, envs ...*env) cert.VaultValues {
	t.Helper()
	v := c.vaultValues(t)
	c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
	c.update(t, envs...)
	return v
}

func TestSubmitterSkipsAppliedUpdate(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	sent := c.sends()
	c.approveCap(t)
	c.submitRounds(t)
	n := len(*sent)
	if n == 0 || c.vaultNonce(t, evm.KindCap) != 1 {
		t.Fatal("not applied")
	}
	c.jump(t, 10*time.Minute)
	c.submitRounds(t)
	if len(*sent) != n {
		t.Fatal("an applied update sent again")
	}
}

// hostilePeers answer the update of two peers with files no one should take.
type hostilePeers struct {
	publish.PeerFetcher
	bad map[string]func(publish.UpdateFile) publish.UpdateFile
}

func (p hostilePeers) Update(ctx context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	f, err := p.PeerFetcher.Update(ctx, base, kind, nonce)
	if bad := p.bad[base]; err == nil && bad != nil {
		f = bad(f)
	}
	return f, err
}

func TestSubmitterSkipsBadPeers(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7) // threshold 4
	c.fund()
	sent := c.sends()
	c.approveCap(t)
	outsider, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	me := c.Envs[0]
	me.L.Peers = hostilePeers{me.L.Peers, map[string]func(publish.UpdateFile) publish.UpdateFile{
		"1": func(f publish.UpdateFile) publish.UpdateFile { // oversized
			f.Message = json.RawMessage(`{"message":{"nonce":"1","cap":"` + strings.Repeat("0", 1<<17) + `1"}}`)
			return f
		},
		"2": func(f publish.UpdateFile) publish.UpdateFile { // a key outside the set
			m := eip712.Cap{Nonce: 1, Cap: big.NewInt(1), DailyCap: big.NewInt(1)}
			digest := eip712.Digest(eip712.VaultDomain(new(big.Int).SetUint64(c.W.ChainID()), c.W.VaultAddress()), m)
			sig, err := outsider.SignDigest(digest)
			must(t, err)
			f.Signature = hexutil.Encode(sig[:])
			return f
		},
		"3": func(f publish.UpdateFile) publish.UpdateFile { // another message than its hash
			f.Message = json.RawMessage(`{"message":{"nonce":"1","cap":"1","dailyCap":"1"}}`)
			return f
		},
	}}
	c.submitRounds(t, me)
	if len(*sent) == 0 || len((*sent)[0].Sigs) != 4 || c.vaultNonce(t, evm.KindCap) != 1 {
		t.Fatalf("own and the good ones not submitted: %d, %s", len(*sent), c.W.LastRefusal())
	}
}

func TestSubmitterLowPOLAlarmAndSkip(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	sent := c.sends()
	c.approveCap(t)
	e := c.Envs[0]
	e.L.Cfg.Polygon.MinSubmitterPOL = "2"
	c.W.SetPOL(c.W.Identities[0].Submitter.Address(), big.NewInt(1e16)) // 0.01 POL
	c.submitRounds(t, e)
	e.refresh(t)
	must(t, loops.SubmitterStep(ctx, e.L))
	if !e.alarm(loops.AlarmPolLow) || len(*sent) != 0 {
		t.Fatal("want pol-low and nothing sent", e.L.Alarms, len(*sent))
	}
	c.W.SetPOL(c.W.Identities[0].Submitter.Address(), big.NewInt(1e18)) // 1 POL: low, but it pays
	c.jump(t, 10*time.Minute)
	c.submitRounds(t, e)
	if len(*sent) == 0 {
		t.Fatal("not sent")
	}
}

// pauser is the pause path of a submitter: it drops the first drop submits and keeps what it was offered.
type pauser struct {
	evm.Submitter
	drop    *int
	offered *[]evm.SignedUpdate
	full    bool
	short   bool
}

func (p pauser) SubmitPause(ctx context.Context, u evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	*p.offered = append(*p.offered, u)
	if p.short {
		return []evm.PauseLane{{Source: 1, ShortOfFunds: true, Err: evm.ErrInsufficientFunds}}, common.Hash{},
			evm.ErrInsufficientFunds
	}
	if *p.drop > 0 {
		*p.drop--
		return nil, common.Hash{}, evm.ErrSendUnknown
	}
	h, err := p.Submitter.Submit(ctx, u)
	return nil, h, err
}

func (p pauser) RefreshPauseState(context.Context) (bool, error) { return p.full, nil }

func (e *env) paused(t *testing.T) bool {
	t.Helper()
	e.refresh(t)
	p, _, err := e.L.Vault.Paused(ctx, e.L.Finalized.Number.Uint64())
	must(t, err)
	return p
}

func (e *env) pause(t *testing.T) {
	t.Helper()
	e.refresh(t)
	// offered and not known to have landed, or nothing left to sign, is for the caller to see in what follows
	err := loops.PauseStep(ctx, e.L, true)
	if !errors.Is(err, evm.ErrSendUnknown) && !errors.Is(err, loops.ErrPauseNotSigned) {
		must(t, err)
	}
}

func TestPauseOfferedUntilShown(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 5)
	c.fund()
	e := c.Envs[0]
	drop, offered := 2, []evm.SignedUpdate{}
	e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: &offered}
	e.refresh(t)
	must(t, loops.PauseStep(ctx, e.L, false))
	if len(offered) != 0 {
		t.Fatal("a pause nobody asked for")
	}
	for range 3 {
		e.pause(t)
		c.jump(t, 20*time.Second)
	}
	if len(offered) != 3 || !e.paused(t) {
		t.Fatal("not offered until shown", len(offered), c.W.LastRefusal())
	}
	first := offered[0].Message.(eip712.Pause)
	for _, u := range offered {
		if u.Message.(eip712.Pause) != first || u.Sigs[0] != offered[0].Sigs[0] {
			t.Fatal("signed again")
		}
	}
	if first.Nonce != 1 {
		t.Fatal("nonce", first.Nonce)
	}
	e.pause(t)
	if len(offered) != 3 {
		t.Fatal("offered again after the vault showed it")
	}
	// a second pauser lifts it to a full pause; the first one does not pause twice
	other := c.Envs[1]
	other.pause(t)
	c.jump(t, 20*time.Second)
	other.refresh(t)
	_, full, err := other.L.Vault.Paused(ctx, other.L.Finalized.Number.Uint64())
	must(t, err)
	if !full {
		t.Fatal("no second pauser", c.W.LastRefusal())
	}
}

func TestPauseShortOfFundsIsCritical(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	drop, offered := 0, []evm.SignedUpdate{}
	e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: &offered, short: true}
	e.refresh(t)
	if err := loops.PauseStep(ctx, e.L, true); err == nil {
		t.Fatal("no error")
	}
	if !e.alarm(loops.AlarmPauseFunds) || len(offered) != 1 {
		t.Fatal(e.L.Alarms)
	}
}

func TestUnpauseUsesU(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7) // T = 4, U = 5
	c.fund()
	sent := c.sends()
	c.Envs[0].pause(t)
	c.jump(t, 20*time.Second)
	if !c.Envs[0].paused(t) {
		t.Fatal("not paused", c.W.LastRefusal())
	}
	*sent = nil
	sign := func(envs []*env) {
		for _, e := range envs {
			e.refresh(t)
			must(t, loops.SignAndPublish(e.L, "unpause", 1, eip712.Unpause{Nonce: 1}))
		}
	}
	sign(c.Envs[:4])
	c.submitRounds(t)
	if len(*sent) != 0 {
		t.Fatal("submitted below U")
	}
	sign(c.Envs[4:5])
	c.submitRounds(t)
	if c.Envs[0].paused(t) {
		t.Fatal("still paused", c.W.LastRefusal())
	}
}

func TestSentLogKept(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	log := loops.NewSentLog(c.Envs[0].Store)
	tx := newTx(7)
	must(t, log.Save(evm.SentTx{Nonce: 7, Kind: "pause", Tx: tx, Hashes: []common.Hash{tx.Hash()}}))
	must(t, log.Save(evm.SentTx{Nonce: 3, Kind: "cap", Tx: tx}))
	got, err := loops.NewSentLog(c.Envs[0].Store).Load()
	must(t, err)
	if len(got) != 2 || got[0].Nonce != 3 || got[1].Tx.Hash() != tx.Hash() || got[1].Hashes[0] != tx.Hash() {
		t.Fatalf("%+v", got)
	}
	must(t, log.Delete(3))
	got, err = log.Load()
	must(t, err)
	if len(got) != 1 || got[0].Nonce != 7 {
		t.Fatalf("%+v", got)
	}
	p := log.(evm.PauseStateStore)
	must(t, p.SavePauseState(11, 22))
	block, at, ok, err := p.LoadPauseState()
	must(t, err)
	if !ok || block != 11 || at != 22 {
		t.Fatal(block, at, ok)
	}
}

func newTx(nonce uint64) *types.Transaction {
	return types.NewTx(&types.LegacyTx{Nonce: nonce, Gas: 21_000, GasPrice: big.NewInt(1)})
}
