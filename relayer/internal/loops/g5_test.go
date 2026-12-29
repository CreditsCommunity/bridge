package loops_test

// The findings of review gate G5: C-1 (one payee list for an epoch, whenever it is read), I-1 (a silent or slow peer
// does not stop the vault updates), I-2 (no claim a signer made stands in the way of a proof), I-3 (a cut of the cap
// does not wait behind a withheld raise), and the watchdog's way out with the node's head unknown.

import (
	"context"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// ---- C-1: payees ---------------------------------------------------------------------------------------------

// deleteEnded does what the node does at each block: a delegation whose end the block time has passed is gone.
func deleteEnded(ds []credits.Delegation, nowMs int64) []credits.Delegation {
	return slices.DeleteFunc(slices.Clone(ds), func(d credits.Delegation) bool { return d.ValidUntil < nowMs/1000 })
}

func TestPayeesOneListWhateverTheReadingTime(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 7)
	donors(c)
	victim := c.W.Identities[1].NodeWallet
	advanceTo(t, c.W, 0, time.Minute)
	t0 := genesisT0(t, c.W) / 1000
	ds, err := c.W.Chain().Delegations(ctx, victim)
	must(t, err)
	// delegations of one year that end between two readings
	for i := range 7 {
		ds = append(ds, delegation(byte(100+i), 3000, t0+int64(3*i+2)*3600))
	}
	lists := map[string]bool{}
	for i, e := range c.Envs {
		advanceTo(t, c.W, 0, time.Duration(3*i+1)*time.Hour)
		// and one more of 1 CS, made after the epoch began
		late := delegation(19, 1, t0+366*86400)
		late.FromTime = c.W.NowMs() / 1000
		ds = append(ds, late)
		c.W.SetDelegations(victim, deleteEnded(ds, c.W.NowMs()))
		e.run(t, loops.PayeesStep)
		p, ok := c.signed(t, i, cert.Payees, payeesKey(c, 0, 1))
		if !ok {
			t.Fatal("not signed", i)
		}
		lists[p] = true
	}
	if len(lists) != 1 {
		t.Fatalf("%d different lists of 7 relayers", len(lists))
	}
	advanceTo(t, c.W, 1, time.Minute)
	c.pipe(t)
	advanceTo(t, c.W, 1, 49*time.Hour)
	c.pipe(t)
	if n := len(c.W.Relays(cert.Payees)); n < 7 {
		t.Fatalf("payees relayed for %d of 7 members", n)
	}
}

func payeesOf(t *testing.T, list ...credits.Delegation) string {
	t.Helper()
	ps := []cert.Payee{}
	for _, d := range list {
		ps = append(ps, cert.Payee{Wallet: d.From, WholeCS: int64(d.Sum) / 1_000_000})
	}
	f, err := cert.NewPayees(1, [32]byte{1}, ps)
	must(t, err)
	return f.Payload
}

// The boundaries, to the second: made before the epoch began, and ending after the whole signing window.
func TestPayeesBoundaries(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	advanceTo(t, c.W, 1, time.Hour)
	start := (genesisT0(t, c.W) + week.Milliseconds()) / 1000
	window := start + 25*3600
	year := start + 366*86400
	before, at := delegation(1, 40, year), delegation(2, 30, year)
	before.FromTime, at.FromTime = start-1, start
	short, long := delegation(3, 20, window), delegation(4, 10, window+1)
	quarter := credits.Delegation{From: [32]byte{31: 9}, Sum: 5_000_000, ValidUntil: year, Coeff: 1}
	noTime := delegation(5, 50, year)
	noTime.FromTime = 0
	c.W.SetDelegations(c.W.Identities[0].NodeWallet, []credits.Delegation{before, at, short, long, quarter})
	c.W.SetDelegations(c.W.Identities[1].NodeWallet, []credits.Delegation{before, noTime})
	e := c.Envs[0]
	e.freshEpoch(t)
	err := loops.PayeesStep(ctx, e.L)
	if err == nil || !strings.Contains(err.Error(), "without a start") {
		t.Errorf("a counted delegation without FromTime: %v", err)
	}
	if p, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 1, 0)); !ok || p != payeesOf(t, before, long) {
		t.Errorf("signed %v %q, want %q", ok, p, payeesOf(t, before, long))
	}
	if p, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 1, 1)); ok {
		t.Errorf("signed %q over a delegation without FromTime", p)
	}
	if _, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 1, 2)); !ok {
		t.Error("one member's error stopped another's list")
	}
}

func TestPayeesReadOnceTheDeepBlockIsPastTheStart(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	e := c.Envs[0]
	advanceTo(t, c.W, 1, -20*time.Minute)
	e.freshEpoch(t)
	start := genesisT0(t, c.W) + week.Milliseconds()
	// block by block, so that the watch misses none and the head stays certain
	cycle := func(toMs int64) {
		for c.W.NowMs() < toMs {
			c.W.AdvanceCreditsBlocks(1)
			must(t, e.L.Refresh(ctx))
		}
		e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, c.W))}
		e.L.WatchdogOK = true
		if !e.L.Health.SafeToSign(e.L.Health.Head - e.L.Cfg.Credits.Confirmations) {
			t.Fatal("the head is not certain")
		}
		must(t, loops.PayeesStep(ctx, e.L))
	}
	cycle(start + 2000)
	if p, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 1, 0)); ok {
		t.Fatalf("signed %q with the deep block before the epoch", p)
	}
	cycle(start + 40_000)
	if _, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 1, 0)); !ok {
		t.Fatal("not signed once the deep block is past the start")
	}
}

func TestPayeesOfALateRelayerAreTheSame(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	victim := c.W.Identities[1].NodeWallet
	advanceTo(t, c.W, 0, time.Hour)
	first, late := c.Envs[0], c.Envs[1]
	first.run(t, loops.PayeesStep)
	late.freshEpoch(t)
	late.L.WatchdogOK = false
	must(t, loops.PayeesStep(ctx, late.L))
	advanceTo(t, c.W, 0, 20*time.Hour)
	ds, err := c.W.Chain().Delegations(ctx, victim)
	must(t, err)
	more := delegation(19, 500, c.W.NowMs()/1000+366*86400)
	more.FromTime = c.W.NowMs() / 1000
	c.W.SetDelegations(victim, append(ds, more))
	late.run(t, loops.PayeesStep)
	a, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 0, 1))
	b, ok2 := c.signed(t, 1, cert.Payees, payeesKey(c, 0, 1))
	if !ok || !ok2 || a != b {
		t.Fatalf("%v %q, %v %q", ok, a, ok2, b)
	}
}

// ---- I-1: the vault updates ----------------------------------------------------------------------------------

// quietPeers are members whose hosts do not answer: a request ends after one second.
type quietPeers struct {
	publish.PeerFetcher
	quiet map[string]bool
}

func (p quietPeers) Update(ctx context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	if !p.quiet[base] {
		return p.PeerFetcher.Update(ctx, base, kind, nonce)
	}
	one, done := context.WithTimeout(ctx, time.Second)
	defer done()
	<-one.Done()
	return publish.UpdateFile{}, publish.ErrPeer
}

// capSubmitted runs SubmitterStep of e, each step bounded as the cycle's, until the vault took a cap; steps at most.
func (c *cluster) capSubmitted(t *testing.T, e *env, steps int, bound time.Duration) bool {
	t.Helper()
	for range steps {
		e.refresh(t)
		bounded, cancel := context.WithTimeout(ctx, bound)
		err := loops.SubmitterStep(bounded, e.L)
		cancel()
		if err != nil {
			t.Log(err)
		}
		c.W.Advance(3 * time.Minute)
		if c.vaultNonce(t, evm.KindCap) == 1 {
			return true
		}
	}
	return false
}

func TestSubmitterWithSilentMembers(t *testing.T) {
	for name, quiet := range map[string]map[string]bool{"one": {"6": true}, "two": {"5": true, "6": true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 7)
			c.fund()
			c.approveCap(t)
			me := c.Envs[0]
			me.L.Peers = quietPeers{me.L.Peers, quiet}
			if !c.capSubmitted(t, me, 3, 3500*time.Millisecond) {
				t.Fatal("the signed cut of the cap was not submitted")
			}
		})
	}
}

// slowKind takes the whole step for the requests of one kind.
type slowKind struct {
	publish.PeerFetcher
	kind string
}

func (p slowKind) Update(ctx context.Context, base, kind string, nonce uint64) (publish.UpdateFile, error) {
	if kind == p.kind && base == "1" {
		<-ctx.Done()
		return publish.UpdateFile{}, ctx.Err()
	}
	return p.PeerFetcher.Update(ctx, base, kind, nonce)
}

func TestSubmitterStartsAtAnotherKindEachStep(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	c.approveCap(t)
	me := c.Envs[0]
	me.L.Peers = slowKind{me.L.Peers, "signerset"}
	if !c.capSubmitted(t, me, 4, 1500*time.Millisecond) {
		t.Fatal("a slow kind starved the later ones")
	}
}

// ---- I-2: the prover -----------------------------------------------------------------------------------------

func TestProvePastAClaimCustodyCannotTake(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*eip712.Claim){
		"zero to":        func(c *eip712.Claim) { c.To = common.Address{} },
		"zero creditsTo": func(c *eip712.Claim) { c.Kind, c.Fallback = 1, evmUser },
		"zero fallback":  func(c *eip712.Claim) { c.Kind, c.CreditsTo = 1, [32]byte{1} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newProver(t, 3)
			c.serve(t, 1, claimOf(200, 1*int64(usd)))
			// one on each side, whatever order the files are read in
			for _, id := range []uint64{100, 1000} {
				decoy := claimOf(id, 1)
				spoil(&decoy)
				c.serve(t, 1, decoy)
			}
			asked := c.Envs[0].refuse(func(uint64) bool { return false })
			c.Envs[0].prove(t)
			if _, ok := c.falseOf(t, 1); !ok || !slices.Equal(*asked, []uint64{200}) {
				t.Fatal("not proved at the first paid call", *asked, c.W.LastRefusal())
			}
		})
	}
}

// refusing is Custody refusing the proofs that no says, and noting the ids it was asked to prove.
type refusing struct {
	contracts.Custody
	no    func(id uint64) bool
	asked *[]uint64
}

func (r refusing) ProveFalseSignature(ctx context.Context, p contracts.Proof) (uint64, error) {
	*r.asked = append(*r.asked, p.ID)
	if r.no(p.ID) {
		return 0, contracts.ErrRefused
	}
	return r.Custody.ProveFalseSignature(ctx, p)
}

func (e *env) refuse(no func(uint64) bool) *[]uint64 {
	asked := &[]uint64{}
	e.L.Ten.Custody = refusing{e.L.Ten.Custody, no, asked}
	return asked
}

func TestProveTheNextClaimAfterARefusal(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	e := c.Envs[0]
	asked := e.refuse(func(id uint64) bool { return id == 200 })
	c.vaultClaim(t, claimOf(200, 1*int64(usd)), 0, 1, 2)
	c.vaultClaim(t, claimOf(201, 2*int64(usd)), 0, 1, 2)
	for range 4 {
		e.prove(t)
		c.jump(t, 2*time.Minute)
	}
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatalf("not proved: asked %v", *asked)
	}
}

// A refused claim is paid for again only after its back-off.
func TestRefusedProofBacksOffByClaim(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	e := c.Envs[0]
	asked := e.refuse(func(uint64) bool { return true })
	c.serve(t, 1, claimOf(64, 1*int64(usd)))
	c.serve(t, 1, claimOf(65, 1*int64(usd)))
	for range 5 {
		e.prove(t)
		c.jump(t, 10*time.Second)
	}
	if !slices.Equal(*asked, []uint64{64, 65}) {
		t.Fatalf("asked %v", *asked)
	}
}

func TestProveTheLedgersSignaturesBeforeAHint(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	e := c.Envs[3]
	e.L.Vault = first200{c.W.VaultReader()}
	one := eip712.Claim{WithdrawalID: 200, Kind: 1, To: evmUser, Amount: big.NewInt(int64(usd)),
		CreditsTo: [32]byte{1}, Fallback: evmUser}
	c.vaultClaim(t, one, 0, 1, 2)
	e.L.ClaimCalls = input(append([]byte{1, 2, 3, 4}, claimCall(t, one, c.W.SignClaim(one, 0, 1, 2))...))
	c.vaultClaim(t, claimOf(201, 5*int64(usd)), 0, 1, 2)
	asked := e.refuse(func(uint64) bool { return false })
	e.prove(t)
	c.jump(t, time.Minute)
	e.prove(t)
	if len(*asked) == 0 || (*asked)[0] != 201 {
		t.Fatalf("asked %v, the ledger's own signatures come first", *asked)
	}
}

// first200 hides, as a wrapper contract does, the call of claim 200 only.
type first200 struct{ evm.VaultReader }

func (b first200) ClaimEvents(ctx context.Context, from, to uint64) ([]evm.ClaimEvent, error) {
	out, err := b.VaultReader.ClaimEvents(ctx, from, to)
	for i := range out {
		if out[i].ID == 200 {
			out[i].Sigs, out[i].Claim = nil, nil
		}
	}
	return out, err
}

// pendingIDs are the claim ids kept from the peers' files, of one signer.
func (c *wcluster) pendingIDs(t *testing.T, e *env, signer int) (ids []uint64) {
	t.Helper()
	raw, _, err := e.Store.Report("prover-pending")
	must(t, err)
	var kept map[common.Address][]struct{ Claim struct{ ID uint64 } }
	if len(raw) > 0 {
		must(t, json.Unmarshal(raw, &kept))
	}
	for _, x := range kept[c.W.Identities[signer].Signer.Address()] {
		ids = append(ids, x.Claim.ID)
	}
	return ids
}

func TestPeerFileNeverReplacesAPendingClaim(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	e := c.Envs[0]
	e.refuse(func(uint64) bool { return true })
	for id := range uint64(12) {
		c.serve(t, 1, claimOf(64+id, 1*int64(usd)))
	}
	e.prove(t)
	ids := c.pendingIDs(t, e, 1)
	if len(ids) != 4 || !slices.Contains(ids, 64) {
		t.Fatalf("kept %v", ids)
	}
	// one that was refused gives way to one not tried yet: the ids held are read again and find a place
	for range 4 {
		c.jump(t, time.Minute)
		e.prove(t)
	}
	if ids := c.pendingIDs(t, e, 1); len(ids) != 4 || !slices.ContainsFunc(ids, func(id uint64) bool { return id >= 68 }) {
		t.Fatalf("kept %v", ids)
	}
}

// Claims nothing can be said of yet do not keep a false one out.
func TestUndecidedClaimsDoNotLockOutAFalseOne(t *testing.T) {
	t.Parallel()
	c := newProver(t, 3)
	e := c.Envs[0]
	next, err := e.L.Ten.Custody.NextWithdrawalID(ctx)
	must(t, err)
	for i := range uint64(4) {
		c.serve(t, 1, claimOf(next+i, 1*int64(usd)))
	}
	c.serve(t, 1, claimOf(next+1000, 1*int64(usd)))
	e.prove(t)
	if _, ok := c.falseOf(t, 1); !ok {
		t.Fatal("not proved", c.pendingIDs(t, e, 1))
	}
}

// ---- I-3: the cut behind the raise ---------------------------------------------------------------------------

// signedCap says whether the message this relayer signed at the vault's cap nonce is want.
func (c *cluster) signedCap(t *testing.T, e *env, nonce uint64, want eip712.Cap) bool {
	t.Helper()
	hash, _, ok, err := e.Store.VaultSig("cap", nonce)
	must(t, err)
	return ok && hash == eip712.HashStruct(want)
}

func TestCutSignedBehindAWithheldRaise(t *testing.T) {
	t.Parallel()
	for name, hold := range map[string]func(*env){
		"watchdog failing": func(e *env) { e.L.WatchdogOK = false },
		"open suspicion":   func(e *env) { e.L.SetOpenSuspicion(true) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			c.fund()
			w := c.vaultValues(t)
			c.govern(t, "cap", "", capValue(w.Cap/2, w.DailyCap/2))
			c.update(t)
			c.submitRounds(t)
			v := c.vaultValues(t)
			c.govern(t, "cap", "", capValue(v.Cap+v.Cap/10, v.DailyCap))
			c.govern(t, "cap", "", capValue(v.Cap/2, v.DailyCap/2))
			nonce := c.vaultNonce(t, evm.KindCap) + 1
			cut := eip712.Cap{Nonce: nonce, Cap: big.NewInt(int64(v.Cap / 2)), DailyCap: big.NewInt(int64(v.DailyCap / 2))}
			up := eip712.Cap{Nonce: nonce, Cap: big.NewInt(int64(v.Cap + v.Cap/10)), DailyCap: big.NewInt(int64(v.DailyCap))}
			c.W.AdvanceCreditsBlocks(40)
			e := c.Envs[0]
			e.refresh(t)
			hold(e)
			must(t, loops.UpdatesStep(ctx, e.L))
			if !c.signedCap(t, e, nonce, cut) || !e.alarm("vault-action-held") {
				t.Fatalf("the cut is not signed, alarms %v", e.L.Alarms)
			}
			// with the watchdog well again, the first usable one
			e.refresh(t)
			e.L.SetOpenSuspicion(false)
			e.L.Alarms = nil
			must(t, loops.UpdatesStep(ctx, e.L))
			if !c.signedCap(t, e, nonce, up) || e.alarm("vault-action-held") {
				t.Fatalf("ruling A, alarms %v", e.L.Alarms)
			}
		})
	}
}

func TestWithheldRaiseAlarms(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.fund()
	w := c.vaultValues(t)
	// below FOUNDER_CAP first, so that the raise is one the vault takes
	c.govern(t, "cap", "", capValue(w.Cap/2, w.DailyCap/2))
	c.update(t)
	c.submitRounds(t)
	v := c.vaultValues(t)
	c.govern(t, "cap", "", capValue(v.Cap+v.Cap/10, v.DailyCap))
	c.W.AdvanceCreditsBlocks(40)
	e := c.Envs[0]
	e.refresh(t)
	e.L.WatchdogOK = false
	must(t, loops.UpdatesStep(ctx, e.L))
	if !e.alarm("vault-action-held") {
		t.Fatal(e.L.Alarms)
	}
}

// ---- the way out of a shortfall with the node's head unknown ------------------------------------------------

func TestUnknownHeadInTheWayOutKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	c := due(t)
	e := c.Envs[0]
	c.unpause(t)
	c.jump(t, 20*time.Second)
	watch(t, e) // unpaused: the 6 hours start
	mayUnpause(t, e, true)
	c.jump(t, time.Minute)
	must(t, e.L.Refresh(ctx))
	e.L.Health, e.L.Watch = credits.Health{}, nil // neither Refresh nor the watch read it
	if err := loops.WatchdogStep(ctx, e.L); err != nil {
		t.Log(err)
	}
	if c.pauseKind() != 0 {
		t.Fatal("paused again inside the 6 h", e.L.Alarms, checksOf(t, e))
	}
	mayUnpause(t, e, true)
}

// Review F3-2: a relayer whose watchdog does not pass in the first day of an epoch still reads the lists in that day,
// keeps them, and signs them when it may again, also after the day in which they can be read: before, it signed none
// for the whole epoch, and with too few signatures every delegator of a member lost the epoch.
func TestPayeesAreReadInTheirDayAndSignedWhenSigningIsAllowed(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	victim := c.W.Identities[1].NodeWallet
	advanceTo(t, c.W, 0, time.Hour)
	first, late := c.Envs[0], c.Envs[1]
	first.run(t, loops.PayeesStep)
	want, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 0, 1))
	if !ok {
		t.Fatal("the first relayer did not sign")
	}
	blind := func(steps ...func(context.Context, *loops.Env) error) {
		t.Helper()
		late.freshEpoch(t)
		late.L.WatchdogOK = false
		for _, step := range steps {
			must(t, step(ctx, late.L))
		}
	}
	blind(loops.PayeesStep, loops.PayeesReadStep)
	if _, ok := c.signed(t, 1, cert.Payees, payeesKey(c, 0, 1)); ok {
		t.Fatal("signed without the watchdog")
	}
	if late.alarm(loops.AlarmPayeesUnsigned) {
		t.Fatal("an alarm in the first hour")
	}
	advanceTo(t, c.W, 0, 3*time.Hour)
	blind(loops.PayeesStep, loops.PayeesReadStep)
	if !late.alarm(loops.AlarmPayeesUnsigned) {
		t.Fatalf("lists kept unsigned for two hours and no alarm: %v", late.L.Alarms)
	}
	// the day passes: the node no longer shows the delegations the lists were made of
	advanceTo(t, c.W, 0, 30*time.Hour)
	c.W.SetDelegations(victim, nil)
	blind(loops.PayeesStep, loops.PayeesReadStep)
	late.run(t, loops.PayeesStep, loops.PayeesReadStep)
	got, ok := c.signed(t, 1, cert.Payees, payeesKey(c, 0, 1))
	if !ok || got != want {
		t.Fatalf("after the day: signed %v %q, want the list read in the day %q", ok, got, want)
	}
	if late.alarm(loops.AlarmPayeesUnsigned) {
		t.Fatalf("still an alarm once all is signed: %v", late.L.Alarms)
	}
}
