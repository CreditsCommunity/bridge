package sim_test

import (
	"errors"
	"math/big"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func multi(t *testing.T, w *sim.World) *evm.Multi {
	t.Helper()
	m, err := evm.NewMulti([]evm.Source{w.Source(0), w.Source(1)})
	must(t, err)
	return m
}

func TestFinalizedLagsAndReorgAboveFinalized(t *testing.T) {
	w := world(3, 0)
	m := multi(t, w)
	before, err := m.CommonFinalized(ctx)
	must(t, err)
	w.Deposit(user(1), 100*usd, 0)
	// the deposit is in the head block: not finalized yet
	h, err := m.CommonFinalized(ctx)
	must(t, err)
	v, err := w.VaultReader().Values(ctx, h.Number.Uint64())
	must(t, err)
	if h.Hash() != before.Hash() || v.NextDepositID != 0 {
		t.Fatalf("finalized %v, values %+v", h.Number, v)
	}
	head := h.Number.Uint64() + 3
	old, err := w.Source(0).HeaderByNumber(ctx, new(big.Int).SetUint64(head))
	must(t, err)
	if err := w.PolygonReorg(4); err == nil {
		t.Fatal("reorged the finalized block")
	}
	must(t, w.PolygonReorg(3))
	now, err := w.Source(0).HeaderByNumber(ctx, new(big.Int).SetUint64(head))
	must(t, err)
	same, err := m.CommonFinalized(ctx)
	must(t, err)
	if now.Hash() == old.Hash() || same.Hash() != before.Hash() {
		t.Fatal("reorg")
	}
	w.Advance(10 * time.Second)
	h, err = m.CommonFinalized(ctx)
	must(t, err)
	ds, err := m.Deposits(ctx, w.VaultAddress(), before.Number.Uint64(), h.Number.Uint64(), 100)
	must(t, err)
	if len(ds) != 1 || ds[0].ID != 0 || ds[0].Amount.Int64() != int64(100*usd) || ds[0].CreditsTo != user(1) {
		t.Fatalf("deposits %+v", ds)
	}
	v, err = w.VaultReader().Values(ctx, h.Number.Uint64())
	must(t, err)
	if v.NextDepositID != 1 || v.UserUsdc != 100*usd {
		t.Fatalf("values %+v", v)
	}
	at, err := m.HeaderAtOrBefore(ctx, h.Time-60, h)
	must(t, err)
	if at.Time > h.Time-60 {
		t.Fatal("header by time")
	}

	// faults of one source stop the cycle
	n := ds[0].Block
	for _, f := range []sim.Fault{{GapAt: n}, {ForkLogAt: n}, {HashDisagreeAt: n}} {
		w.SourceFault(1, f)
		if _, err := m.Deposits(ctx, w.VaultAddress(), before.Number.Uint64(), h.Number.Uint64(), 100); !errors.Is(err, evm.ErrDisagree) {
			t.Errorf("%+v: %v", f, err)
		}
	}
	// both sources lack the block: the deposit after it shows the gap
	w.Deposit(user(2), 100*usd, 0)
	w.Advance(10 * time.Second)
	h, err = m.CommonFinalized(ctx)
	must(t, err)
	w.SourceFault(0, sim.Fault{GapAt: n})
	w.SourceFault(1, sim.Fault{GapAt: n})
	ds, err = m.Deposits(ctx, w.VaultAddress(), before.Number.Uint64(), h.Number.Uint64(), 100)
	must(t, err)
	if _, err := evm.ContiguousFrom(ds, 0); !errors.Is(err, evm.ErrGap) {
		t.Fatalf("gap: %v", err)
	}
}

func TestDepositRefusesPriceAboveMax(t *testing.T) {
	w := world(3, 0)
	if _, err := w.TryDeposit(user(1), 100*usd, 1_000_000_000_001); !errors.Is(err, evm.ErrReverted) {
		t.Fatalf("%v", err)
	}
	id := w.DepositOld(user(1), 100*usd, ^uint64(0))
	f := w.MintFact(id)
	if f.Fields[3] != "1000000000000" {
		t.Fatalf("price %s", f.Fields[3])
	}
}

// A new store signs at once after PrimeStore; a replaced block makes it wait.
func TestPrimedWatchSignsAndReplacedBlockStops(t *testing.T) {
	w := world(3, 0)
	s, err := store.Open(filepath.Join(t.TempDir(), "db", "relayer.db"), store.Identity{ChainID: w.ChainID(),
		Registry: w.Bridge(), NodeWallet: w.Identities[0].NodeWallet})
	must(t, err)
	defer s.Close()
	must(t, w.PrimeStore(s, 120))
	watch := credits.NewWatch(w.Chain(), s, 10, 100, w.Clock.Now)
	h, err := watch.Update(ctx)
	must(t, err)
	if !h.SafeToSign(h.Head - 10) {
		t.Fatalf("not safe: %+v", h)
	}
	w.AdvanceCreditsBlocks(5)
	w.ReplaceCreditsBlock(h.Head - 3)
	h, err = watch.Update(ctx)
	must(t, err)
	if h.SafeToSign(h.Head-10) || h.LastUncertain == 0 {
		t.Fatalf("safe after a replaced block: %+v", h)
	}
}

func TestMonthsPassQuickly(t *testing.T) {
	w := world(3, 0)
	start := time.Now()
	head, err := w.Chain().Sync(ctx)
	must(t, err)
	w.Advance(400 * 24 * time.Hour)
	after, err := w.Chain().Sync(ctx)
	must(t, err)
	if after.LastBlock-head.LastBlock < 27_000_000 || time.Since(start) > time.Second {
		t.Fatalf("%d blocks in %v", after.LastBlock-head.LastBlock, time.Since(start))
	}
}

// Without the genesis every contract takes it by relay, and Bonds locks only the signers.
func TestGenesisByRelay(t *testing.T) {
	w := sim.NewWorld(sim.Options{Relayers: 3, NoGenesis: true})
	view, err := cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})
	must(t, err)
	_, err = w.Token(0).Relay(ctx, w.Sign(view, 0, 1))
	refusedWith(t, w, err, "state")
	g := w.GenesisFact()
	ten := w.Ten(0)
	for _, c := range []contracts.Common{ten.Token, ten.Mint, ten.Custody, ten.Bonds, ten.Exchange} {
		_, err = c.Relay(ctx, w.Sign(g, 0))
		refusedWith(t, w, err, "signature")
		r, err := c.Relay(ctx, w.Sign(g, 0, 1))
		applied(t, w, r, err)
		if _, ok, _ := c.Genesis(ctx); !ok {
			t.Fatal("no genesis")
		}
	}
	for i := range 3 {
		b, ok, err := ten.Bonds.Bond(ctx, w.Identities[i].NodeWallet)
		must(t, err)
		if !ok || b.Locked != (i < 2) {
			t.Fatalf("bond %d: %+v", i, b)
		}
	}
	// Registry has no set 0 before activateBootstrap
	_, err = ten.Registry.Relay(ctx, w.Sign(g, 0, 1))
	refusedWith(t, w, err, "state")
}

// A refused call changes nothing: not the lazy work, not the channels, not the balances.
func TestRefusedCallChangesNothing(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	ch, err := w.Token(0).Channels(ctx)
	must(t, err)
	// the next epoch: a buyback slice (the fund's 1/168) and a snapshot are due
	w.Advance(8 * 24 * time.Hour)
	supply, _ := w.Token(0).TotalSupply(ctx)
	credit, _ := w.Token(0).CreditsFrom(ctx, 0, 100)
	if _, err := w.BurnForEvm(user(1), 100_000*usd, evmUser); !errors.Is(err, contracts.ErrRefused) {
		t.Fatalf("%v", err)
	}
	after, _ := w.Token(0).Channels(ctx)
	supply2, _ := w.Token(0).TotalSupply(ctx)
	credit2, _ := w.Token(0).CreditsFrom(ctx, 0, 100)
	if !reflect.DeepEqual(ch, after) || supply != supply2 || len(credit) != len(credit2) {
		t.Fatal("a refused call changed Token")
	}
	// the slice goes with the next call that succeeds
	must(t, w.Token(0).Register(ctx))
	credit3, _ := w.Token(0).CreditsFrom(ctx, 0, 100)
	if len(credit3) != len(credit)+1 || credit3[len(credit3)-1].Kind != 2 {
		t.Fatalf("slice: %+v", credit3)
	}
}

func TestCorruptAndDroppedChannels(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	end := func(c contracts.Common, name string) contracts.ChannelEnd {
		t.Helper()
		ends, err := c.Channels(ctx)
		must(t, err)
		for _, e := range ends {
			if e.Channel == name {
				return e
			}
		}
		t.Fatal("no channel " + name)
		return contracts.ChannelEnd{}
	}
	src, dst := end(w.Mint(0), "mintOrders"), end(w.Token(0), "mintOrders")
	if src.Counter != 1 || dst.Counter != 1 || src.Acc != dst.Acc || src.Role != "source" || dst.Role != "target" {
		t.Fatalf("%+v %+v", src, dst)
	}
	w.CorruptChannel("mintOrders")
	bad := end(w.Token(0), "mintOrders")
	if bad.Counter != 1 || bad.Acc == src.Acc {
		t.Fatalf("corrupt %+v", bad)
	}

	id, err := w.BurnForEvm(user(1), 10*usd, evmUser)
	must(t, err)
	b, _, _ := w.Token(0).Burn(ctx, id)
	w.DropRelay("burns", b.Fact().Key())
	r, err := w.Custody(0).Relay(ctx, w.Sign(b.Fact(), 0, 1))
	applied(t, w, r, err)
	if _, ok := w.Record(id); ok || end(w.Custody(0), "burns").Counter != 0 {
		t.Fatal("received")
	}
	cd, err := w.Custody(0).CertDone(ctx, cert.Burn, b.Fact().Key())
	must(t, err)
	if cd.State != "none" {
		t.Fatalf("%+v", cd)
	}
	r, err = w.Custody(0).Relay(ctx, w.Sign(b.Fact(), 0, 1))
	applied(t, w, r, err)
	if end(w.Custody(0), "burns").Acc != end(w.Token(0), "burns").Acc {
		t.Fatal("acc")
	}
	log := w.Relays(cert.Burn)
	if len(log) != 2 || log[0].Target != cert.TargetCustody || log[0].Key != "0" || log[0].Outcome != "applied" ||
		w.RelayFees(0) == 0 {
		t.Fatalf("%+v", log)
	}
}

func TestMintConflictAndForcedMint(t *testing.T) {
	w := world(3, 0)
	id := mintAndOrder(t, w, user(1), 100*usd, seq(2))
	w.ForceMintConflict(id)
	mm, ok, err := w.Mint(0).Mismatch(ctx)
	must(t, err)
	if !ok || mm.DepositID != id || mm.HashA == mm.HashB {
		t.Fatalf("%+v", mm)
	}
	id2 := w.Deposit(user(1), 100*usd, 0)
	f := w.MintFact(id2)
	refusedWith(t, w, w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs), "paused")
	before, _ := w.Token(0).TotalSupply(ctx)
	w.ForceMint(user(3), 5*usd)
	after, _ := w.Token(0).TotalSupply(ctx)
	if after != before+5*usd {
		t.Fatal("force mint")
	}
}

func TestReportMintSigsMasks(t *testing.T) {
	w := world(3, 0)
	id := mintAndOrder(t, w, user(1), 100*usd, seq(2))
	f := w.MintFact(id)
	s, err := w.Mint(0).ReportMintSigs(ctx, f, w.Sign(f, 2).Sigs)
	must(t, err)
	rec, err := w.Mint(0).MintRecord(ctx, id)
	must(t, err)
	if s != "ok 1 0" || rec.Status != 1 || rec.Mask != 7 {
		t.Fatalf("%s %+v", s, rec)
	}
	other := f
	other.Fields = append([]string(nil), f.Fields...)
	other.Fields[2] = "99000000"
	s, err = w.Mint(0).ReportMintSigs(ctx, other, w.Sign(other, 0, 1).Sigs)
	must(t, err)
	if s != "mismatch" {
		t.Fatalf("%s", s)
	}
}

func TestOutcomeUnknownLands(t *testing.T) {
	w := world(3, 0)
	w.OutcomeUnknown(0, 1)
	id := w.Deposit(user(1), 100*usd, 0)
	f := w.MintFact(id)
	err := w.Mint(0).Mint(ctx, f, w.Sign(f, 0, 1).Sigs)
	if !errors.Is(err, credits.ErrOutcomeUnknown) || !w.Minted(id) {
		t.Fatalf("%v", err)
	}
}

func TestContractHistoryShowsCalls(t *testing.T) {
	w := world(3, 0)
	mintAndOrder(t, w, user(1), 100*usd, seq(2))
	_, err := w.BurnForEvm(user(1), 10*usd, evmUser)
	must(t, err)
	w.AdvanceCreditsBlocks(1) // the state row of the last call
	all, err := w.Chain().ContractTxs(ctx, w.Address(cert.TargetToken), 0, 10)
	must(t, err)
	var rows []credits.ContractTx
	for _, r := range all {
		if r.Kind == credits.KindCall {
			rows = append(rows, r)
		}
	}
	if len(all) != 4 || len(rows) != 2 || rows[0].Method != "burnForEvm" || rows[0].Source != user(1) || !rows[0].Succeeded() ||
		rows[1].Method != "relay" || *rows[1].Params[0].VString != "MintOrder" ||
		*rows[0].Params[0].VBigDecimal != "10.000000" {
		t.Fatalf("%+v", rows)
	}
}

// Custody, Bonds: a false signature is proven, certified to Bonds, appealed, returned.
func TestProveFalseSignatureSlashAndReturn(t *testing.T) {
	w := world(3, 0)
	c := eip712.Claim{WithdrawalID: 100, To: evmUser, Amount: big.NewInt(1)}
	p := contracts.Proof{ID: 100, To: evmUser, Amount: 1, Sig: w.SignClaim(c, 2)[0]}
	id, err := w.Custody(0).ProveFalseSignature(ctx, p)
	must(t, err)
	rec, ok, err := w.Custody(0).FalseClaim(ctx, id)
	must(t, err)
	if !ok || rec.Signer != w.Identities[2].Signer.Address() || rec.Prover != w.Identities[0].NodeWallet {
		t.Fatalf("%+v", rec)
	}
	_, err = w.Custody(1).ProveFalseSignature(ctx, p)
	refusedWith(t, w, err, "done")
	r, err := w.Bonds(0).Relay(ctx, w.Sign(rec.Fact(), 0, 1))
	applied(t, w, r, err)
	s, ok, err := w.Bonds(0).Slash(ctx, 0)
	must(t, err)
	if !ok || s.ReserveCS == 0 || s.ProverShare != s.ReserveCS/10 {
		t.Fatalf("%+v", s)
	}
	// the slashed key still counts for nothing but a SignerSet
	view, err := cert.NewVaultView(uint64(w.NowMs()/3_600_000), cert.VaultValues{})
	must(t, err)
	_, err = w.Bonds(0).Relay(ctx, w.Sign(view, 0, 2))
	refusedWith(t, w, err, "signature")
	must(t, w.Bonds(2).Appeal(ctx, 0, [32]byte{1}))
	refusedWith(t, w, w.Bonds(0).ReturnSlash(ctx, 0), "time")
	w.Advance(61 * 24 * time.Hour)
	ret := w.Identities[2].CsReturn
	must(t, w.Bonds(0).ReturnSlash(ctx, 0))
	got, err := w.Chain().Balance(ctx, ret)
	must(t, err)
	if got != s.ReserveCS {
		t.Fatalf("returned %v of %v", got, s.ReserveCS)
	}
}

// A bond applicant binds with its own signatures.
func TestBindBondWithSignatures(t *testing.T) {
	w := sim.NewWorld(sim.Options{Relayers: 3, Spares: 1})
	me := w.Identities[3]
	// a second life: the spare leaves its first bond (never listed, 180 days after the lock) and binds again
	b := w.Bonds(3)
	refusedWith(t, w, b.WithdrawBond(ctx), "time")
	w.Advance(181 * 24 * time.Hour)
	must(t, b.WithdrawBond(ctx))
	w.SetBalance(me.NodeWallet, 200_000_000_000)
	must(t, b.PayBond(ctx, 100_000_000_000))
	id := new(big.Int).SetUint64(w.ChainID())
	bind := eip712.Bind{NodeWallet: me.NodeWallet, EvmWallet: me.Wallet.Address(),
		EvmSigner: common.HexToAddress("0x1111111111111111111111111111111111111111"), CsReturn: me.CsReturn,
		ChainID: id, CreditsContract: w.Bridge(), Nonce: 5}
	sig, err := me.Wallet.SignDigest(eip712.Digest(eip712.BindDomain(id), bind))
	must(t, err)
	err = b.BindBond(ctx, contracts.BindArgs{NodeWallet: me.NodeWallet, EvmWallet: bind.EvmWallet,
		EvmSigner: bind.EvmSigner, CsReturn: me.CsReturn, Nonce: 5, WalletSig: sig, SignerSig: sig[:]})
	refusedWith(t, w, err, "signature") // the new key did not sign
	bind.EvmSigner = me.Signer.Address()
	sig, err = me.Wallet.SignDigest(eip712.Digest(eip712.BindDomain(id), bind))
	must(t, err)
	ks, err := me.Signer.SignDigest(eip712.Digest(eip712.BindDomain(id), bind))
	must(t, err)
	err = b.BindBond(ctx, contracts.BindArgs{NodeWallet: me.NodeWallet, EvmWallet: bind.EvmWallet,
		EvmSigner: bind.EvmSigner, CsReturn: me.CsReturn, Nonce: 5, WalletSig: sig, SignerSig: ks[:]})
	must(t, err)
	must(t, b.LockBond(ctx))
}

// Two worlds of the same steps agree on every channel and record.
func TestDeterministic(t *testing.T) {
	run := func() (out []any) {
		w := world(5, 1)
		mintAndOrder(t, w, user(1), 100*usd, seq(3))
		w.SetBalance(user(5), 1_000_000_000)
		_, _, ceil := w.Band()
		_, err := w.Ask(user(5), 100_000_000, ceil)
		must(t, err)
		_, err = w.ToExchange(user(1), 20*usd, 0)
		must(t, err)
		w.Advance(time.Hour)
		must(t, w.Token(0).Register(ctx))
		cs, err := w.Token(0).CreditsFrom(ctx, 0, 100)
		must(t, err)
		for _, c := range cs {
			r, err := w.Exchange(0).Relay(ctx, w.Sign(c.Fact(), 0, 1, 2))
			applied(t, w, r, err)
		}
		ds, err := w.Exchange(0).DebitsFrom(ctx, 0, 64)
		must(t, err)
		var debits []cert.Debit
		for _, d := range ds {
			debits = append(debits, cert.Debit{ID: d.ID, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet, Amount: d.Amount})
		}
		f, err := cert.NewExchangeDebits(0, uint64(len(debits))-1, debits)
		must(t, err)
		r, err := w.Token(0).Relay(ctx, w.Sign(f, 0, 1, 2))
		applied(t, w, r, err)
		for _, c := range []contracts.Common{w.Token(0), w.Exchange(0)} {
			ch, err := c.Channels(ctx)
			must(t, err)
			s, err := c.StateRaw(ctx)
			must(t, err)
			out = append(out, ch, s)
		}
		return append(out, ds, cs)
	}
	if a, b := run(), run(); !reflect.DeepEqual(a, b) {
		t.Fatalf("%v\n%v", a, b)
	}
}
