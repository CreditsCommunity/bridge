package loops_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// record relays the Burn of each id to Custody, outside the loops.
func (c *wcluster) record(t *testing.T, ids ...uint64) {
	t.Helper()
	for _, id := range ids {
		b, ok, err := c.W.Token(0).Burn(ctx, id)
		must(t, err)
		if !ok {
			t.Fatalf("no request %d", id)
		}
		if _, err := c.W.Custody(0).Relay(ctx, c.W.Sign(b.Fact(), 0, 1, 2)); err != nil {
			t.Fatalf("relay burn %d: %v (%s)", id, err, c.W.LastRefusal())
		}
	}
}

func (e *env) withdraw(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.WithdrawalStep(ctx, e.L))
}

// sign is two runs of the step, 10 blocks apart.
func (c *wcluster) sign(t *testing.T, e *env) {
	t.Helper()
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.withdraw(t)
}

func (e *env) claimed(t *testing.T, id uint64) bool {
	t.Helper()
	_, ok, err := e.Pub.GetClaim(id)
	must(t, err)
	return ok
}

func TestSignsAfterTenBlocks(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 200*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(9)
	e.withdraw(t)
	if e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != 0 {
		t.Fatal("signed before 10 blocks")
	}
	c.W.AdvanceCreditsBlocks(1)
	e.withdraw(t)
	f, ok, err := e.Pub.GetClaim(id)
	must(t, err)
	if !ok || f.Amount != "199000000" || f.Kind != 0 || f.WithdrawalID != "0" || f.ChainID != "31337" ||
		f.Vault != c.W.VaultAddress().Hex() || f.To != evmUser.Hex() || f.Signer != e.W.Identities[0].Signer.Address().Hex() {
		t.Fatalf("%v %+v", ok, f)
	}
	record, _ := c.W.Record(id)
	digest := eip712.Digest(eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), record.Claim())
	var sig [65]byte
	copy(sig[:], hexutil.MustDecode(f.Signature))
	signer, err := eip712.Recover(digest, sig)
	must(t, err)
	if signer != e.W.Identities[0].Signer.Address() || f.ClaimHash != hexutil.Encode(record.Hash[:]) {
		t.Fatalf("signer %s", signer)
	}
	// the store holds the claim and the block it was read at, whose hash the file carries
	s, ok, err := e.Store.SignedWithdrawal(id)
	must(t, err)
	b, err := c.W.Chain().Block(ctx, f.CreditsBlock)
	must(t, err)
	if !ok || s.ClaimHash != record.Hash || s.Seq != f.CreditsBlock || f.CreditsBlockHash != hexutil.Encode(b.Hash) {
		t.Fatalf("%+v %+v", s, f)
	}
	w, ok, err := e.Pub.GetWithdrawal(id)
	must(t, err)
	if !ok || w.ClaimHash != f.ClaimHash || w.Amount != f.Amount {
		t.Fatalf("withdrawal file %+v", w)
	}
	if ids, err := e.Pub.ClaimIndex(); err != nil || !slices.Equal(ids, []uint64{id}) {
		t.Fatalf("index %v %v", ids, err)
	}
	if e.cursor(t, store.CurNextWithdrawalToSign) != 1 {
		t.Fatal("cursor")
	}
}

// Records seen together are dated together: a row of withdrawals does not take 10 blocks each.
func TestRecordsSeenTogetherSignTogether(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	for range 3 {
		c.record(t, c.burn(t, 10*usd))
	}
	e := c.Envs[0]
	c.sign(t, e)
	if e.cursor(t, store.CurNextWithdrawalToSign) != 3 {
		t.Fatal(e.cursor(t, store.CurNextWithdrawalToSign))
	}
}

func TestRecordMustEqualTokenRequest(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*contracts.BurnRecord){
		"to":       func(b *contracts.BurnRecord) { b.To = common.Address{19: 9} },
		"amount":   func(b *contracts.BurnRecord) { b.Amount++ },
		"from":     func(b *contracts.BurnRecord) { b.From = user(9) },
		"kind":     func(b *contracts.BurnRecord) { b.Kind = 1 },
		"credits":  func(b *contracts.BurnRecord) { b.CreditsTo = user(9) },
		"fallback": func(b *contracts.BurnRecord) { b.Fallback = common.Address{19: 9} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newWithdrawals(t, 3, 1000*usd)
			first, second := c.burn(t, 10*usd), c.burn(t, 10*usd)
			c.record(t, first, second)
			e := c.Envs[0]
			e.L.Ten.Token = otherToken{e.L.Ten.Token, map[uint64]func(*contracts.BurnRecord){first: change}}
			c.sign(t, e)
			if !e.alarm("burn-record-differs") || e.claimed(t, first) || e.claimed(t, second) ||
				e.cursor(t, store.CurNextWithdrawalToSign) != 0 {
				t.Fatalf("%v", e.L.Alarms)
			}
		})
	}
}

// otherCustody shows other data for some records.
type otherCustody struct {
	contracts.Custody
	change map[uint64]func(*contracts.Withdrawal)
}

func (o otherCustody) WithdrawalsFrom(ctx context.Context, id uint64, n int) ([]contracts.Withdrawal, error) {
	l, err := o.Custody.WithdrawalsFrom(ctx, id, n)
	for i := range l {
		if f := o.change[l[i].ID]; f != nil {
			f(&l[i])
		}
	}
	return l, err
}

func TestStoredHashMismatchNotSigned(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.L.Ten.Custody = otherCustody{e.L.Ten.Custody, map[uint64]func(*contracts.Withdrawal){
		id: func(w *contracts.Withdrawal) { w.Hash[0] ^= 1 }}}
	c.sign(t, e)
	if !e.alarm("stored-hash") || e.claimed(t, id) {
		t.Fatalf("%v", e.L.Alarms)
	}
	if _, ok, err := e.Store.SignedWithdrawal(id); err != nil || ok {
		t.Fatal("recorded", err)
	}
}

func TestNoSignWhenNotSyncedOrUncertain(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	e.L.Health = credits.Health{}
	must(t, loops.WithdrawalStep(ctx, e.L))
	if e.claimed(t, id) {
		t.Fatal("signed while not in sync")
	}
	e.refresh(t)
	c.W.ReplaceCreditsBlock(e.L.Health.Head - 3)
	e.withdraw(t)
	if e.claimed(t, id) {
		t.Fatal("signed after an uncertain block")
	}
	// in two halves: more than proofDepth blocks that nobody watched are uncertain too
	for range 2 {
		c.W.AdvanceCreditsBlocks(60)
		e.withdraw(t)
	}
	c.W.AdvanceCreditsBlocks(10)
	e.withdraw(t)
	if !e.claimed(t, id) {
		t.Fatal("not signed once certain again")
	}
}

func TestNeverSignsDifferentData(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	c.sign(t, e)
	before, ok, err := e.Pub.GetClaim(id)
	must(t, err)
	if !ok {
		t.Fatal("not signed")
	}
	// Token and Custody now agree on another recipient for the id
	to := common.Address{19: 9}
	e.L.Ten.Token = otherToken{e.L.Ten.Token, map[uint64]func(*contracts.BurnRecord){
		id: func(b *contracts.BurnRecord) { b.To = to }}}
	e.L.Ten.Custody = otherCustody{e.L.Ten.Custody, map[uint64]func(*contracts.Withdrawal){
		id: func(w *contracts.Withdrawal) { w.To = to; w.Hash = eip712.HashStruct(w.Claim()) }}}
	must(t, e.Store.SetCursor(store.CurNextWithdrawalToSign, 0))
	c.sign(t, e)
	after, _, err := e.Pub.GetClaim(id)
	must(t, err)
	if !e.alarm("cert-conflict") || after != before {
		t.Fatalf("%v %+v", e.L.Alarms, after)
	}
}

type failingStore struct{ loops.StoreAPI }

func (failingStore) RecordWithdrawal(store.Signed) error { return errors.New("disk full") }

func TestWithdrawalNotSignedWhenStoreFails(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.L.Store = failingStore{e.L.Store}
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	if err := loops.WithdrawalStep(ctx, e.L); err == nil {
		t.Fatal("no error")
	}
	if e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != 0 {
		t.Fatal("signed without its record")
	}
}

func TestSinglePauseSignsOnlySmallKind0(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3900*usd)
	large := c.burn(t, 1200*usd)
	small := c.burn(t, 300*usd)
	migration := c.burn(t, 20*usd)
	// the largest net amount still allowed, and the first one not
	under := c.burn(t, 1_005_025_125-1) // net 999.999999 after the 0.5 % fee
	at := c.burn(t, 1_005_025_125)      // net 1,000.000000
	c.record(t, large, small, migration, under, at)
	e := c.Envs[0]
	kind1 := func(kind *uint8, creditsTo *[32]byte, fallback *common.Address) {
		*kind, *creditsTo, *fallback = 1, user(2), evmUser
	}
	token, custody := e.L.Ten.Token, e.L.Ten.Custody
	e.L.Ten.Token = otherToken{token, map[uint64]func(*contracts.BurnRecord){
		migration: func(b *contracts.BurnRecord) { kind1(&b.Kind, &b.CreditsTo, &b.Fallback) }}}
	e.L.Ten.Custody = otherCustody{custody, map[uint64]func(*contracts.Withdrawal){
		migration: func(w *contracts.Withdrawal) {
			kind1(&w.Kind, &w.CreditsTo, &w.Fallback)
			w.Hash = eip712.HashStruct(w.Claim())
		}}}
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	c.sign(t, e)
	for id, want := range map[uint64]bool{large: false, small: true, migration: false, under: true, at: false} {
		if e.claimed(t, id) != want {
			t.Fatalf("during the pause, %d signed %v", id, !want)
		}
	}
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 0 {
		t.Fatalf("cursor %d", got)
	}
	nonce := c.W.PauseState().Nonce
	for i := range 2 {
		must(t, c.W.Token(i).ApproveUnpause(ctx, nonce, false))
	}
	if c.W.PauseState().Kind != 0 {
		t.Fatal("still paused")
	}
	c.W.AdvanceCreditsBlocks(2) // the approvals take effect in the next block
	e.withdraw(t)
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 5 {
		t.Fatalf("cursor %d", got)
	}
}

func TestFullOrMismatchPauseSignsNothing(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	e.L.View.MintMismatch = &contracts.Mismatch{}
	must(t, loops.WithdrawalStep(ctx, e.L))
	if e.claimed(t, id) {
		t.Fatal("signed during a mismatch")
	}
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	must(t, c.W.Token(1).PauseCall(ctx, "test"))
	c.W.AdvanceCreditsBlocks(2)
	e.withdraw(t)
	if e.L.View.TokenPause.Kind != 2 || e.claimed(t, id) {
		t.Fatalf("signed during a full pause (%+v)", e.L.View.TokenPause)
	}
}

func TestWatchdogFailingSignsNothing(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.withdraw(t)
	c.W.AdvanceCreditsBlocks(10)
	e.refresh(t)
	e.L.WatchdogOK = false
	must(t, loops.WithdrawalStep(ctx, e.L))
	if e.claimed(t, id) {
		t.Fatal("signed")
	}
}

// Custody keeps 256 to 511 records and Token 512 requests: a withdrawal that left both is still signed, checked
// against Custody's bucket root.
func TestWithdrawalSignedAfterCompaction(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 3000*usd)
	for i := range 520 {
		c.record(t, c.burn(t, 5*usd+50_000))
		if i%100 == 99 {
			c.deep(t)
		}
	}
	c.deep(t)
	if _, ok := c.W.Record(0); ok {
		t.Fatal("record 0 is still kept")
	}
	// a request that is not the one of the bucket root: nothing is signed
	bad := c.Envs[1]
	token := bad.L.Ten.Token
	bad.L.Ten.Token = otherToken{token, map[uint64]func(*contracts.BurnRecord){
		100: func(b *contracts.BurnRecord) { b.Amount++ }}}
	c.sign(t, bad)
	if !bad.alarm("burn-record-differs") || bad.claimed(t, 9) || bad.cursor(t, store.CurNextWithdrawalToSign) != 0 {
		t.Fatalf("%v", bad.L.Alarms)
	}
	e := c.Envs[0]
	c.sign(t, e)
	c.sign(t, e)
	if got := e.cursor(t, store.CurNextWithdrawalToSign); got != 520 {
		t.Fatalf("cursor %d %v", got, e.L.Alarms)
	}
	for _, id := range []uint64{0, 7, 255, 256, 519} {
		if !e.claimed(t, id) {
			t.Fatalf("claim %d", id)
		}
	}
}

// ---- migration claims -----------------------------------------------------------------------------------------

// submits counts the claims sent through the submitter, and can fail them.
type submits struct {
	evm.Submitter
	sent []evm.SignedUpdate
	err  error
}

func (s *submits) Submit(ctx context.Context, u evm.SignedUpdate) (common.Hash, error) {
	s.sent = append(s.sent, u)
	if s.err != nil {
		return common.Hash{}, s.err
	}
	return s.Submitter.Submit(ctx, u)
}

// vaultUpdate applies a vault message signed by relayers 0 and 1.
func (c *wcluster) vaultUpdate(t *testing.T, kind string, m eip712.Message) {
	t.Helper()
	digest := eip712.Digest(eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), m)
	ids := []int{0, 1}
	slices.SortFunc(ids, func(a, b int) int {
		x, y := c.W.Identities[a].Signer.Address(), c.W.Identities[b].Signer.Address()
		return bytes.Compare(x[:], y[:])
	})
	u := evm.SignedUpdate{Kind: kind, Message: m}
	for _, i := range ids {
		sig, err := c.W.Identities[i].Signer.SignDigest(digest)
		must(t, err)
		u.Sigs = append(u.Sigs, sig)
	}
	if _, err := c.W.Submitter(0).Submit(ctx, u); err != nil {
		t.Fatalf("%s: %v (%s)", kind, err, c.W.LastRefusal())
	}
}

// decide passes a Gov proposal and relays its decision to Token.
func (c *wcluster) propose(t *testing.T, kind, key, value string) uint64 {
	t.Helper()
	p, err := c.W.Gov(0).Propose(ctx, kind, key, value)
	must(t, err)
	for i := range 3 {
		_, err := c.W.Gov(i).Vote(ctx, p, true)
		must(t, err)
	}
	return p
}

func (c *wcluster) execute(t *testing.T, p uint64) cert.Fact {
	t.Helper()
	_, err := c.W.Gov(0).Execute(ctx, p)
	must(t, err)
	d, ok, err := c.W.Gov(0).Decision(ctx, p)
	must(t, err)
	if !ok {
		t.Fatal("no decision")
	}
	return d.Fact()
}

// migrate blocks the bridge, moves Token and then the vault to a new one, and returns a kind 1 withdrawal that
// Custody records. migrationTime is 7 days ahead when it returns.
func (c *wcluster) migrate(t *testing.T) uint64 {
	t.Helper()
	newVault := common.HexToAddress("0x3333333333333333333333333333333333333333")
	toToken := func(f cert.Fact) {
		if _, err := c.W.Token(0).Relay(ctx, c.W.Sign(f, 0, 1)); err != nil {
			t.Fatalf("decision: %v (%s)", err, c.W.LastRefusal())
		}
	}
	p := c.propose(t, "block", "", "")
	c.jump(t, 14*24*time.Hour+time.Hour)
	toToken(c.execute(t, p))
	ct := user(9)
	p = c.propose(t, "migration", base58Of(ct), strings.ToLower(newVault.Hex()))
	c.jump(t, 14*24*time.Hour+time.Hour)
	d := c.execute(t, p)
	c.view(t, cert.VaultValues{WithdrawOnly: true, DailyCap: 4000 * usd, Cap: 20000 * usd}, c.W.Token(0))
	toToken(d)
	c.jump(t, 7*24*time.Hour+time.Hour)
	id, err := c.W.Migrate(user(1), 100*usd, user(2), evmUser)
	if err != nil {
		t.Fatalf("migrate: %v (%s)", err, c.W.LastRefusal())
	}
	c.record(t, id)
	c.vaultUpdate(t, "block", eip712.Block{Nonce: 1})
	c.vaultUpdate(t, "migration", eip712.Migration{Nonce: 1, Target: newVault})
	return id
}

func (e *env) claims(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.MigrationClaimsStep(ctx, e.L))
}

func TestKind1SignedButSubmittedFromMigrationTime(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.migrate(t)
	a, b := c.Envs[0], c.Envs[1]
	rec := &submits{Submitter: a.L.Submitter}
	a.L.Submitter = rec
	c.sign(t, a)
	f, ok, err := a.Pub.GetClaim(id)
	must(t, err)
	if !ok || f.Kind != 1 {
		t.Fatalf("kind 1 claim not signed at once: %v %v", ok, a.L.Alarms)
	}
	c.sign(t, b)
	a.claims(t)
	c.jump(t, 3*24*time.Hour)
	a.claims(t)
	if len(rec.sent) != 0 {
		t.Fatal("submitted before migrationTime")
	}
	c.jump(t, 5*24*time.Hour)
	a.claims(t) // the delay starts
	if len(rec.sent) != 0 {
		t.Fatal("submitted without a delay")
	}
	c.W.Advance(121 * time.Second)
	a.claims(t)
	a.claims(t)
	if len(rec.sent) != 1 || rec.sent[0].Kind != "claim" || len(rec.sent[0].Sigs) != 2 {
		t.Fatalf("%+v", rec.sent)
	}
	if !c.W.Paid(id) {
		t.Fatalf("not paid: %s", c.W.LastRefusal())
	}
	c.finalize()
	a.claims(t)
	if ids, err := a.Store.Unpaid(); err != nil || len(ids) != 0 {
		t.Fatalf("unpaid %v %v", ids, err)
	}
}

// With its own signature alone, or with a peer's file that signs something else, nothing is sent; an attempt that
// certainly did not send is made again, one that may have sent is not.
func TestMigrationClaimSignaturesAndAttempts(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.migrate(t)
	a, b := c.Envs[0], c.Envs[1]
	rec := &submits{Submitter: a.L.Submitter}
	a.L.Submitter = rec
	c.sign(t, a)
	c.jump(t, 8*24*time.Hour)
	step := func() {
		t.Helper()
		a.claims(t)
		c.jump(t, 121*time.Second)
		a.claims(t)
	}
	step()
	if len(rec.sent) != 0 {
		t.Fatal("sent with one signature")
	}
	// a peer's file with a signature over another claim, and one by no signer
	own, _, err := a.Pub.GetClaim(id)
	must(t, err)
	forged := own
	forged.Signer = b.W.Identities[1].Signer.Address().Hex()
	other := eip712.Claim{WithdrawalID: id, Kind: 0, To: evmUser, Amount: bigInt(5)}
	sig, err := b.W.Identities[1].Signer.SignDigest(eip712.Digest(
		eip712.VaultDomain(bigInt(c.W.ChainID()), c.W.VaultAddress()), other))
	must(t, err)
	forged.Signature = hexutil.Encode(sig[:])
	must(t, b.Pub.PutClaim(forged))
	step()
	if len(rec.sent) != 0 {
		t.Fatal("sent with a signature of another claim")
	}
	c.sign(t, b)
	// b's honest file replaces the forged one
	if _, ok, err := b.Store.SignedWithdrawal(id); err != nil || !ok {
		t.Fatalf("b did not sign: %v %v", err, b.L.Alarms)
	}
	// try is a step that may fail: the refusal or the unknown outcome comes back as its error
	try := func() error {
		t.Helper()
		a.refresh(t)
		return loops.MigrationClaimsStep(ctx, a.L)
	}
	rec.err = evm.ErrRejected
	// the delay chosen before is over
	if err := try(); !errors.Is(err, evm.ErrRejected) || len(rec.sent) != 1 {
		t.Fatalf("%v, %d attempts", err, len(rec.sent))
	}
	rec.err = evm.ErrSendUnknown
	if err := try(); !errors.Is(err, evm.ErrSendUnknown) || len(rec.sent) != 2 {
		t.Fatalf("after a certain refusal: %v, %d attempts", err, len(rec.sent))
	}
	rec.err = nil
	must(t, try())
	if len(rec.sent) != 2 {
		t.Fatalf("%d attempts: retried after an unknown outcome", len(rec.sent))
	}
}

// A kept record with no sender is not Token's request: nothing is taken from the request to fill it in.
func TestRecordWithoutSenderNotSigned(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 1000*usd)
	id := c.burn(t, 10*usd)
	c.record(t, id)
	e := c.Envs[0]
	e.L.Ten.Custody = otherCustody{e.L.Ten.Custody, map[uint64]func(*contracts.Withdrawal){
		id: func(w *contracts.Withdrawal) { w.From = [32]byte{} }}}
	c.sign(t, e)
	if !e.alarm("burn-record-differs") || e.claimed(t, id) {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// noRecords answers every Get with err.
type noRecords struct{ err error }

func (n noRecords) Get(context.Context, archive.Source, uint64) (archive.Record, error) {
	return archive.Record{}, n.err
}

// goneToken no longer shows any request.
type goneToken struct{ contracts.Token }

func (goneToken) Burn(context.Context, uint64) (contracts.BurnRecord, bool, error) {
	return contracts.BurnRecord{}, false, nil
}

func TestRecordWithoutRequestNotSigned(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]struct {
		err   error
		alarm string
	}{
		"not final":  {archive.ErrNotFinal, ""},
		"replaying":  {archive.ErrReplaying, ""},
		"unverified": {archive.ErrUnverified, ""},
		"not found":  {archive.ErrNotFound, "burn-record-differs"},
		"gap":        {archive.ErrArchiveGap, "archive-gap"},
		"mismatch":   {archive.ErrRebuildMismatch, "rebuild-mismatch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newWithdrawals(t, 3, 1000*usd)
			id := c.burn(t, 10*usd)
			c.record(t, id)
			e := c.Envs[0]
			e.L.Ten.Token, e.L.Records = goneToken{e.L.Ten.Token}, noRecords{want.err}
			e.withdraw(t)
			c.W.AdvanceCreditsBlocks(10)
			e.refresh(t)
			err := loops.WithdrawalStep(ctx, e.L)
			failing := want.alarm == "archive-gap" || want.alarm == "rebuild-mismatch"
			if failing != errors.Is(err, want.err) || !failing && err != nil {
				t.Fatal(err)
			}
			if want.alarm != "" && !e.alarm(want.alarm) || want.alarm == "" && len(e.L.Alarms) != 0 ||
				e.claimed(t, id) || e.cursor(t, store.CurNextWithdrawalToSign) != 0 {
				t.Fatalf("%v", e.L.Alarms)
			}
		})
	}
}
