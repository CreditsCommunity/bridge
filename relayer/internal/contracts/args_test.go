package contracts

// G2 I-6: every argument of a call with more than one lands in its place; all values differ.

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

func (h *stub) lastRead(t *testing.T) *api.Transaction {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.read) == 0 {
		t.Fatal("nothing read")
	}
	return h.read[len(h.read)-1]
}

func TestArgumentOrder(t *testing.T) {
	p := newPart2(t)
	h := p.h
	part1 := newPart1(t)
	vi := func(v int32) *general.Variant { return credits.VInt(v) }

	get := func(h *stub, method string, call func(context.Context) error, want ...*general.Variant) {
		t.Helper()
		answerGetter(h, "")
		_ = call(ctx) // the empty answer may be refused; only the arguments matter
		wantParams(t, h.lastRead(t), method, want...)
	}
	send := func(h *stub, method string, call func(context.Context) error, want ...*general.Variant) {
		t.Helper()
		answerGetter(h, "")
		_ = call(ctx)
		wantParams(t, lastCall(t, h), method, want...)
	}
	h1 := part1.h
	get(h1, "getBurnsFrom", func(c context.Context) error { _, e := part1.token.BurnsFrom(c, 3, 4); return e }, num(3), vi(4))
	get(h1, "getCreditsFrom", func(c context.Context) error { _, e := part1.token.CreditsFrom(c, 5, 6); return e }, num(5), vi(6))
	get(h1, "getFlag", func(c context.Context) error { _, e := part1.token.Flag(c, kw(1), 16); return e }, str(ks(1)), vi(16))
	get(h1, "getOrdersFrom", func(c context.Context) error { _, e := part1.mint.OrdersFrom(c, 7, 8); return e }, num(7), vi(8))
	get(h1, "getWithdrawalsFrom", func(c context.Context) error { _, e := part1.custody.WithdrawalsFrom(c, 9, 10); return e }, num(9), vi(10))
	get(h1, "getSignerHistory", func(c context.Context) error { _, e := part1.custody.SignerHistory(c, 11, 12); return e }, vi(11), vi(12))
	get(h1, "getDebitsFrom", func(c context.Context) error { _, e := part1.exchange.DebitsFrom(c, 13, 14); return e }, num(13), vi(14))
	get(h1, "getClaims", func(c context.Context) error { _, e := part1.exchange.Claims(c, 15, 16); return e }, vi(15), vi(16))
	get(h1, "getCertDone", func(c context.Context) error { _, e := part1.token.CertDone(c, cert.Burn, "17"); return e }, str("Burn"), str("17"))

	get(h, "getBind", func(c context.Context) error { _, _, e := p.registry.Bind(c, 1, 2); return e }, num(1), vi(2))
	get(h, "getAttestation", func(c context.Context) error { _, e := p.attest.Attestation(c, "conditions", 3, 4); return e }, str("conditions"), num(3), vi(4))
	get(h, "getVoters", func(c context.Context) error { _, e := p.tally.Voters(c, 5, 6); return e }, vi(5), vi(6))
	get(h, "getPayout", func(c context.Context) error { _, _, e := p.rewards.Payout(c, 7, 8); return e }, num(7), vi(8))
	get(h, "getFlag", func(c context.Context) error { _, e := p.attest.Flag(c, kw(9), 2); return e }, str(ks(9)), vi(2))

	send(h1, "approveUnpause", func(c context.Context) error { return part1.token.ApproveUnpause(c, 18, true) }, num(18), credits.VBool(true))
	send(h1, "payReserve", func(c context.Context) error { return part1.bonds.PayReserve(c, 19, 20) }, num(19), vi(20))
	send(h1, "appeal", func(c context.Context) error { return part1.bonds.Appeal(c, 21, kw(22)) }, num(21), str(hw(22)))
	send(h1, "leaveBond", func(c context.Context) error { return part1.bonds.LeaveBond(c, kw(23), 24, sigN(25)) }, str(ks(23)), num(24), str(hex65(25)))
	a := BindArgs{NodeWallet: kw(1), EvmWallet: ea(2), EvmSigner: ea(3), CsReturn: kw(4), Nonce: 5, WalletSig: sigN(6)}
	s := sigN(7)
	a.SignerSig = s[:]
	send(h1, "bindBond", func(c context.Context) error { return part1.bonds.BindBond(c, a) },
		str(ks(1)), str(es(2)), str(es(3)), str(ks(4)), num(5), str(hex65(6)), str(hex65(7)))
	send(h1, "bindUpdate", func(c context.Context) error { return part1.bonds.BindUpdate(c, a) },
		str(ks(1)), str(es(3)), str(ks(4)), num(5), str(hex65(6)), str(hex65(7)))
	send(h1, "proveFalseSignature", func(c context.Context) error {
		_, e := part1.custody.ProveFalseSignature(c, Proof{ID: 1, Kind: 1, To: ea(2), Amount: 3_000_004, CreditsTo: kw(5),
			Fallback: ea(6), Sig: sigN(7), MerklePath: []byte{8, 9}})
		return e
	}, num(1), vi(1), str(es(2)), dec("3.000004"), str(ks(5)), str(es(6)), str(hex65(7)), str("0x0809"))

	send(h, "attest", func(c context.Context) error { _, e := p.attest.Attest(c, 1, "k", "pl", "v"); return e }, num(1), str("k"), str("pl"), str("v"))
	send(h, "submitVoters", func(c context.Context) error { _, e := p.tally.SubmitVoters(c, 2, 3, "pl", "v"); return e }, num(2), vi(3), str("pl"), str("v"))
	send(h, "submitDigest", func(c context.Context) error { return p.tally.SubmitDigest(c, 4, kw(5), "v") }, num(4), str(hw(5)), str("v"))
	send(h, "voteApplication", func(c context.Context) error { return p.tally.VoteApplication(c, 6, false) }, num(6), credits.VBool(false))
	send(h, "propose", func(c context.Context) error { _, e := p.gov.Propose(c, "k", "key", "val"); return e }, str("k"), str("key"), str("val"))
	send(h, "vote", func(c context.Context) error { _, e := p.gov.Vote(c, 7, true); return e }, num(7), credits.VBool(true))
	send(h, "attachReserveList", func(c context.Context) error { return p.gov.AttachReserveList(c, 8, "list") }, num(8), str("list"))
	send(h, "applyRelayer", func(c context.Context) error {
		_, e := p.registry.ApplyRelayer(c, Application{EvmWallet: ea(1), EvmSigner: ea(2), CsReturn: kw(3), SignatureURL: "u",
			NodeAPI: "n", Version: "v", WalletSig: sigN(4), SignerSig: sigN(5)})
		return e
	}, str(es(1)), str(es(2)), str(ks(3)), str("u"), str("n"), str("v"), str(hex65(4)), str(hex65(5)))
	send(h, "setRelayerReturn", func(c context.Context) error { return p.registry.SetRelayerReturn(c, kw(9), sigN(10)) }, str(ks(9)), str(hex65(10)))
	send(h, "rotateSigner", func(c context.Context) error { return p.registry.RotateSigner(c, ea(11), sigN(12), sigN(13)) }, str(es(11)), str(hex65(12)), str(hex65(13)))
	send(h, "post", func(c context.Context) error { return p.registry.Post(c, cert.Mint, "7", sigN(14)) }, str("Mint"), str("7"), str(hex65(14)))
}

// part1 is the five adapters of part 1 on one stub.
type ten1 struct {
	h        *stub
	token    Token
	mint     Mint
	custody  Custody
	bonds    Bonds
	exchange Exchange
}

func newPart1(t *testing.T) ten1 {
	t.Helper()
	h, n := newStub(t)
	return ten1{h: h, token: NewToken(n, signer, address0, maxFee()), mint: NewMint(n, signer, address0, maxFee()),
		custody: NewCustody(n, signer, address0, maxFee()), bonds: NewBonds(n, signer, address0, maxFee()),
		exchange: NewExchange(n, signer, address0, maxFee())}
}
