package contracts

// G2 I-6: every getter's fields land in the field they are named for. The expected values are written by hand, from
// lines in which all fields differ (typed where the fixtures hold equal or zero values), in the formats the fixtures of
// testdata show.

import (
	"context"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func kw(n byte) [32]byte       { return [32]byte{n, n} }
func ks(n byte) string         { return b58(kw(n)) }
func hw(n byte) string         { return hexWordText(kw(n)) }
func ea(n byte) common.Address { return common.Address{19: n} }
func es(n byte) string         { a := ea(n); return hexutil.Encode(a[:]) }

type valueCase struct {
	name, answer string
	get          func() (any, error)
	want         any
}

func runValues(t *testing.T, h *stub, cases []valueCase) {
	t.Helper()
	for _, c := range cases {
		answerGetter(h, c.answer)
		got, err := c.get()
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

// only the value of a getter that also says whether there was one
func first[T any](v T, _ bool, err error) (any, error) { return v, err }
func both[T any](v T, err error) (any, error)          { return v, err }

func TestValuesPart1(t *testing.T) {
	h, n := newStub(t)
	timed := WithTimed(NewTimedReader(n, signer, maxFee(), &memStore{}, 1000, nil))
	token := NewToken(n, signer, address0, maxFee(), timed)
	mint := NewMint(n, signer, address0, maxFee())
	custody := NewCustody(n, signer, address0, maxFee())
	bonds := NewBonds(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee(), timed)

	burn := BurnRecord{ID: 11, Kind: 1, From: kw(2), To: ea(3), Amount: 4_000_005, CreditsTo: kw(6), Fallback: ea(7),
		TimeMs: 8}
	burnLine := "11|1|" + hw(2) + "|" + es(3) + "|4000005|" + hw(6) + "|" + es(7) + "|8"
	credit := CreditRecord{ID: 21, Kind: 2, Wallet: kw(3), Amount: 4, Price: 5, TimeMs: 6, Residual: 7}
	creditLine := "21|2|" + hw(3) + "|4|5|6|7"
	order := OrderRecord{DepositID: 31, To: kw(2), Net: 3, Fee: 4, Conversion: 5, MaxCsPrice: 6}
	orderLine := "31|" + hw(2) + "|3|4|5|6"
	withdrawal := Withdrawal{ID: 41, Kind: 1, From: kw(2), To: ea(3), CreditsTo: kw(4), Fallback: ea(5),
		Amount: 6_000_007, TimeMs: 8, Hash: kw(9)}
	withdrawalLine := "41|1|" + ks(2) + "|" + es(3) + "|" + ks(4) + "|" + es(5) + "|6.000007|8|" + hw(9)
	debit := DebitRecord{ID: 51, CreditID: 2, Kind: 1, Wallet: kw(3), Amount: 4_000_005, TimeMs: 6}
	debitLine := "51|2|1|" + ks(3) + "|4.000005|6"
	view := cert.VaultValues{UserUsdc: 2, NextDepositID: 3, Cap: 4, DailyCap: 5, SignerNonce: 6, WithdrawOnly: true,
		BlockedDepositID: 7}
	viewLine := "1|2|3|4|5|6|1|7|8"
	vaultView := func(f func(context.Context) (cert.VaultValues, uint64, error)) func() (any, error) {
		return func() (any, error) {
			v, hour, err := f(ctx)
			return []any{v, hour}, err
		}
	}
	snap := func(p uint64, words int, from byte) Snapshot {
		s := Snapshot{Period: p, Words: make([][32]byte, words)}
		for i := range s.Words {
			s.Words[i] = [32]byte{31: from + byte(i)}
		}
		return s
	}
	snapLine := func(s Snapshot) string {
		out := big.NewInt(int64(s.Period)).String()
		for _, w := range s.Words {
			out += "|" + new(big.Int).SetBytes(w[:]).String()
		}
		return out
	}
	runValues(t, h, []valueCase{
		{"token getOrdersApplied", "3|4", func() (any, error) { return both(token.OrdersApplied(ctx)) },
			Window{MintedBelow: 3, MintedAbove: 4}},
		{"token getBurn", burnLine, func() (any, error) { return first(token.Burn(ctx, 11)) }, burn},
		{"token getBurnsFrom", burnLine, func() (any, error) { return both(token.BurnsFrom(ctx, 11, 5)) },
			[]BurnRecord{burn}},
		{"token getCredit", creditLine, func() (any, error) { return first(token.Credit(ctx, 21)) }, credit},
		{"token getCreditsFrom", creditLine, func() (any, error) { return both(token.CreditsFrom(ctx, 21, 5)) },
			[]CreditRecord{credit}},
		{"token getOpenCredits", "1|2|3", func() (any, error) { return both(token.OpenCredits(ctx)) },
			OpenCredits{Open: 1, ReservedFree: 2, PerWallet: 3}},
		{"token getDebits", "1|2|3", func() (any, error) { return both(token.Debits(ctx)) },
			DebitsState{Next: 1, Void: 2, Paid: 3}},
		{"token getShortfalls", "1|2|3|4,5|6.000007", func() (any, error) { return both(token.Shortfalls(ctx)) },
			Shortfalls{Count: 1, FromID: 2, DebitID: 3, Voided: []uint64{4, 5}, WrittenOff: 6_000_007}},
		{"token getEpoch", "1|2|3.000004|5.000006", func() (any, error) { return both(token.Epoch(ctx)) },
			TokenEpoch{Epoch: 1, Slot: 2, SliceBudget: 3_000_004, Fund: 5_000_006}},
		{"token getFlag", "7|1|9", func() (any, error) { return both(token.Flag(ctx, kw(1), 16)) },
			Flag{Seq: 7, On: true, AtMs: 9}},
		{"token getPause", "2|3|" + hw(4) + "|" + hw(5) + "|6|7", func() (any, error) {
			return both(pauseState("2|3|" + hw(4) + "|" + hw(5) + "|6|7"))
		}, PauseState{Kind: 2, Nonce: 3, By: kw(4), HasBy: true, Second: kw(5), HasSecond: true, SinceMs: 6,
			FullUntilMs: 7}},
		{"token getVaultView", viewLine, vaultView(token.VaultView), []any{view, uint64(1)}},
		{"mint getVaultView", viewLine, vaultView(mint.VaultView), []any{view, uint64(1)}},
		{"bonds getVaultView", viewLine, vaultView(bonds.VaultView), []any{view, uint64(1)}},
		{"mint getMint", "61|1|" + hw(2) + "|3|4|" + hw(5) + "|6",
			func() (any, error) { return both(mint.MintRecord(ctx, 61)) },
			MintRecord{ID: 61, Status: 1, Hash: kw(2), Mask: 3, TimeMs: 4, Other: kw(5), OtherMask: 6}},
		{"mint getMintedBelow", "3|4", func() (any, error) { return both(mint.MintedBelow(ctx)) }, uint64(3)},
		{"mint getOrder", orderLine, func() (any, error) { return first(mint.Order(ctx, 31)) }, order},
		{"mint getOrdersFrom", orderLine, func() (any, error) { return both(mint.OrdersFrom(ctx, 31, 5)) },
			[]OrderRecord{order}},
		{"mint getMismatch", "1|" + hw(2) + "|" + hw(3) + "|4", func() (any, error) { return first(mint.Mismatch(ctx)) },
			Mismatch{DepositID: 1, HashA: kw(2), HashB: kw(3), SinceMs: 4}},
		{"custody getWithdrawal", withdrawalLine, func() (any, error) { return first(custody.Withdrawal(ctx, 41)) },
			withdrawal},
		{"custody getWithdrawalsFrom", withdrawalLine,
			func() (any, error) { return both(custody.WithdrawalsFrom(ctx, 41, 5)) }, []Withdrawal{withdrawal}},
		{"custody getFalseClaim", "71|" + es(2) + "|3|" + hw(4) + "|" + hw(5) + "|6",
			func() (any, error) { return first(custody.FalseClaim(ctx, 71)) },
			FalseClaimRec{FalseID: 71, Signer: ea(2), WithdrawalID: 3, ClaimHash: kw(4), Prover: kw(5), ProvedAt: 6}},
		{"custody getSignerHistory", es(1) + "|" + ks(2) + "|1",
			func() (any, error) { return both(custody.SignerHistory(ctx, 0, 5)) },
			[]HistoryRec{{Signer: ea(1), NodeWallet: kw(2), Marked: true}}},
		{"bonds getBond", ks(1) + "|" + es(2) + "|" + ks(3) + "|4|5.000006|7|8|1|9|10|11|12|13|14",
			func() (any, error) { return first(bonds.Bond(ctx, kw(1))) },
			Bond{NodeWallet: kw(1), EvmWallet: ea(2), CsReturn: kw(3), BindNonce: 4, BondCS: 5_000_006, Status: 7,
				StatusSeq: 8, Locked: true, ExitNonce: 9, ExitAtMs: 10, RemovedFromVaultAt: 11, ClearedExitNonce: 12,
				ExcessReleaseAtMs: 13, SlashID: 14}},
		{"bonds getKey", ks(1) + "|2|3|4", func() (any, error) { return first(bonds.Key(ctx, ea(9))) },
			KeyRec{NodeWallet: kw(1), From: 2, Until: 3, LifeIndex: 4}},
		{"bonds getSlash", "81|" + ks(2) + "|" + es(3) + "|4|" + ks(5) + "|6.000000|7.000000|8.000000|1|9|10|" + hw(11) + "|0",
			func() (any, error) { return first(bonds.Slash(ctx, 81)) },
			SlashRec{SlashID: 81, NodeWallet: kw(2), Signer: ea(3), SlashedAt: 4, Prover: kw(5), ReserveCS: 6_000_000,
				ReserveLeft: 7_000_000, ProverShare: 8_000_000, ProverPaid: true, FalseID: 9, AppealAt: 10,
				EvidenceHash: kw(11)}},
		{"bonds getReserve", "1.000002|3.000004|5:6/7,8:9/10", func() (any, error) { return both(bonds.Reserve(ctx)) },
			ReserveState{Total: 1_000_002, UnpaidProverShares: 3_000_004,
				Payouts: []ReservePayout{{ProposalID: 5, Paid: 6, Entries: 7}, {ProposalID: 8, Paid: 9, Entries: 10}}}},
		{"bonds getState health", "3|0|1|2|3|" + ks(4) + "," + ks(5) + "|" + ks(6),
			func() (any, error) { return both(bonds.Health(ctx)) },
			BondsHealth{Unbonded: [][32]byte{kw(4), kw(5)}, UnboundKeys: [][32]byte{kw(6)}}},
		{"exchange getDebit", debitLine, func() (any, error) { return first(exchange.Debit(ctx, 51)) }, debit},
		{"exchange getDebitsFrom", debitLine, func() (any, error) { return both(exchange.DebitsFrom(ctx, 51, 5)) },
			[]DebitRecord{debit}},
		{"exchange getCreditApplied", "1.000002|3.000004|5|6",
			func() (any, error) { return both(exchange.CreditApplied(ctx, 1)) },
			CreditApplied{Amount: 1_000_002, Spent: 3_000_004, FromDebit: 5, ToDebit: 6}},
		{"exchange getCreditWindow", "1.000002|3.000004",
			func() (any, error) { return both(exchange.CreditWindow(ctx)) },
			CreditWindow{Applied24h: 1_000_002, Room: 3_000_004}},
		{"exchange getClaims", ks(1) + "|2.000003|4", func() (any, error) { return both(exchange.Claims(ctx, 0, 5)) },
			[]Claim{{Wallet: kw(1), CS: 2_000_003, UntouchedSinceMs: 4}}},
		{"exchange getPot", "1|2.000000|3.000000|4|1", func() (any, error) { return both(exchange.Pot(ctx, 1)) },
			Pot{Epoch: 1, Pot: 2_000_000, Paid: 3_000_000, Parts: 4, Closed: true}},
		{"exchange getBand", "4|1.000000|2.000000|3.000000",
			func() (any, error) { return both(exchange.HeldBand(ctx)) },
			HeldBand{Day: 4, Ref: 1_000_000, Floor: 2_000_000, Ceil: 3_000_000}},
		{"exchange getBand before the genesis", "-1|0.000000|0.000000|0.000000",
			func() (any, error) { return both(exchange.HeldBand(ctx)) }, HeldBand{Day: -1}},
		{"exchange getMarket", "1.000000|2.000000|3.000000|4|5.000000|6.000000",
			func() (any, error) { return both(exchange.Market(ctx)) },
			Market{Ref: 1_000_000, Floor: 2_000_000, Ceil: 3_000_000, Day: 4, LastPrice: 5_000_000, VWAP7: 6_000_000}},
		{"exchange getBandDay",
			"91|1.000000|2.000000|3|4|5.000000|6.000000|7|8|9.000000|10.000000|11|12|13.000000|14.000000|15|16",
			func() (any, error) { return both(exchange.BandDay(ctx, 91)) },
			bandDaySums(91)},
		{"token getSignerSet", "5|6|" + es(1) + ":" + ks(2) + ":" + es(3),
			func() (any, error) { return both(token.CopySet(ctx, -1)) },
			CopySet{Nonce: 5, AppliedAtMs: 6, Members: []cert.Member{{Signer: ea(1), NodeWallet: kw(2), EvmWallet: ea(3)}}}},
		{"token getChannels", "a|source|3|" + hw(4) + "\nb|target|5|" + hw(6),
			func() (any, error) { return both(token.Channels(ctx)) },
			[]ChannelEnd{{Channel: "a", Role: "source", Counter: 3, Acc: kw(4)},
				{Channel: "b", Role: "target", Counter: 5, Acc: kw(6)}}},
		{"token getSnapshot", snapLine(snap(100, 21, 1)) + "\n" + snapLine(snap(101, 21, 40)),
			func() (any, error) { return both(token.Snapshot(ctx)) }, []Snapshot{snap(100, 21, 1), snap(101, 21, 40)}},
		{"token getParams", "1.000000|2.000000|3.000000|4.000000|5.000000",
			func() (any, error) { return both(token.Params(ctx)) },
			map[string]string{"bridgeFee": "1.000000", "minWithdrawal": "2.000000", "swapFee": "3.000000",
				"delayThreshold": "4.000000", "bridgeFeeRate": "5.000000"}},
		{"mint getParams", "1|2|3|4|5|6|7", func() (any, error) { return both(mint.Params(ctx)) },
			map[string]string{"bridgeFee": "1", "minDeposit": "2", "conversionRate": "3", "conversionMin": "4",
				"conversionMax": "5", "swapFee": "6", "bridgeFeeRate": "7"}},
		{"custody getParams", "1|2", func() (any, error) { return both(custody.Params(ctx)) },
			map[string]string{"creditsConfirmations": "1", "proofDepthMs": "2"}},
		{"bonds getParams", "1|2", func() (any, error) { return both(bonds.Params(ctx)) },
			map[string]string{"bondAmount": "1", "MIN_BOND": "2"}},
		{"exchange getParams", "1|2|3|4|5", func() (any, error) { return both(exchange.Params(ctx)) },
			map[string]string{"MAX_CREDIT": "1", "SLICE_MAX": "2", "CONVERSION_MAX_HARD": "3", "BAND_DOWN_MAX": "4",
				"BAND_UP_MAX": "5"}},
		{"exchange getState bandDay", "3|1|2|3|4|20", func() (any, error) {
			a, err := exchange.CertDone(ctx, cert.BandDay, "20")
			b, err2 := exchange.CertDone(ctx, cert.BandDay, "21")
			if err == nil {
				err = err2
			}
			return []string{a.State, b.State}, err
		}, []string{"applied", "none"}},
	})
}

func bandDaySums(day uint64) BandDaySums {
	v := BandDaySums{Day: day}
	for i := range v.ByThreshold {
		base := int64(4 * i)
		t := &v.ByThreshold[i]
		t.CS, t.Usdc = units.CS((base+1)*1_000_000), units.CsUSDC((base+2)*1_000_000)
		t.N, t.LastDay = uint64(base+3), base+4
	}
	return v
}

func relayerJSON(id int, listed bool) string {
	s := `{"id":` + big.NewInt(int64(id)).String() + `,"nodeWallet":"` + ks(1) + `","evmWallet":"` + es(2) + `","evmSigner":"` + es(3) +
		`","csReturn":"` + ks(4) + `","signatureUrl":"https://u","nodeApi":"https://n","status":"Exiting","appliedAt":5,` +
		`"bindNonce":6,"inactiveReasons":7,"version":"9.9","exitAt":8,"exitNonce":9,"voteStart":10,"voteEnd":11,` +
		`"inactiveSince":12,"keys":13,"slashId":14`
	if listed {
		s += `,"listed":1`
	}
	return s + "}"
}

func TestValuesPart2(t *testing.T) {
	p := newPart2(t)
	rel := Relayer{ID: 100, NodeWallet: kw(1), EvmWallet: ea(2), EvmSigner: ea(3), CsReturn: kw(4),
		SignatureURL: "https://u", NodeAPI: "https://n", Status: RelayerExiting, AppliedAtMs: 5, BindNonce: 6,
		InactiveReasons: 7, Version: "9.9", ExitAtMs: 8, ExitNonce: 9, VoteStartMs: 10, VoteEndMs: 11,
		InactiveSinceMs: 12, Keys: 13, SlashID: 14, HasListed: true, Listed: true}
	sig := func(n byte) string { return hex65(n) }
	payload := "a:1:2"
	h := crypto.Keccak256Hash([]byte(payload))
	payloadHash := hexutil.Encode(h[:])
	runValues(t, p.h, []valueCase{
		{"registry getRelayer", relayerJSON(100, true), func() (any, error) { return both(p.registry.Relayer(ctx, 100)) }, rel},
		{"registry getRelayers", "[" + relayerJSON(100, true) + "]",
			func() (any, error) { return both(p.registry.Relayers(ctx)) }, []Relayer{rel}},
		{"registry getRelayerStatus", `{"seq":1,"relayerId":2,"nodeWallet":"` + ks(3) + `","status":4,"csReturn":"` + ks(5) +
			`","voteStart":6,"voteEnd":7}`,
			func() (any, error) { return first(p.registry.RelayerStatus(ctx, kw(3))) },
			cert.StatusValues{Seq: 1, RelayerID: 2, NodeWallet: kw(3), Status: 4, CsReturn: kw(5), VoteStart: 6, VoteEnd: 7}},
		{"registry getBind", `{"nodeWallet":"` + ks(1) + `","evmWallet":"` + es(2) + `","evmSigner":"` + es(3) +
			`","csReturn":"` + ks(4) + `","nonce":5,"walletSig":"` + sig(6) + `","signerSig":"` + sig(7) +
			`","update":{"csReturn":"` + ks(8) + `","nonce":9,"walletSig":"` + sig(10) + `"}}`,
			func() (any, error) { return first(p.registry.Bind(ctx, 1, 0)) },
			BindRec{NodeWallet: kw(1), EvmWallet: ea(2), EvmSigner: ea(3), CsReturn: kw(4), Nonce: 5, WalletSig: sigN(6),
				SignerSig: sigN(7), HasSignerSig: true, Update: &BindUpdate{CsReturn: kw(8), Nonce: 9, WalletSig: sigN(10)}}},
		{"registry getSignerSet", `{"nonce":3,"signers":["` + es(1) + `"],"nodeWallets":["` + ks(2) + `"],"evmWallets":["` +
			es(3) + `"],"foundersToAdd":[],"freezeFounders":true,"hash":"` + hw(4) + `","recordedAt":5}`,
			func() (any, error) { return first(p.registry.SignerSetRecord(ctx, 3)) },
			SetRecord{Nonce: 3, Hash: kw(4), Kept: true, Members: []cert.Member{{Signer: ea(1), NodeWallet: kw(2), EvmWallet: ea(3)}},
				FreezeFounders: true, RecordedAtMs: 5}},
		{"registry getVersions", `[{"version":"a","retiresAt":1},{"version":"b","retiresAt":-1}]`,
			func() (any, error) { return both(p.registry.Versions(ctx)) }, []string{"a", "b"}},
		{"registry getBootstrap", `[{"id":1,"D":"1","T":"0","F":"u","B":"0"},{"id":2,"D":"u","T":"1","F":"0","B":"u"}]`,
			func() (any, error) { return both(p.registry.Bootstrap(ctx, 1)) },
			[]BootValue{{RelayerID: 1, D: cert.True, T: cert.False, F: cert.Unknown, B: cert.False},
				{RelayerID: 2, D: cert.Unknown, T: cert.True, F: cert.False, B: cert.Unknown}}},
		{"attest getAttestation", "conditions|2|3|4,5\n" + hw(6) + "|7|8,9|accepted",
			func() (any, error) { return both(p.attest.Attestation(ctx, "conditions", 2, 3)) },
			AttestationState{Kind: "conditions", Period: 2, Chunk: 3, Evicted: []uint8{4, 5},
				Hashes: []AttestationHash{{Hash: kw(6), Count: 7, Slots: []uint8{8, 9}, State: "accepted"}}}},
		{"attest getConditions", "1|2|3|4|10u1|u010|5|6|2|" + ks(7),
			func() (any, error) { return both(p.attest.Conditions(ctx, 1)) },
			ConditionsState{ID: 1, OkSinceMs: 2, FailSinceMs: 3, AcceptedDay: 4,
				Today:       [4]cert.Tri{cert.True, cert.False, cert.Unknown, cert.True},
				Yesterday:   [4]cert.Tri{cert.Unknown, cert.False, cert.True, cert.False},
				Divergences: 5, Slot: 6, Status: 2, NodeWallet: kw(7)}},
		{"attest getTrust", ks(1) + "|1|2|3", func() (any, error) { return both(p.attest.Trust(ctx, kw(1))) },
			TrustState{Wallet: kw(1), Trusted: 1, TrustedDays: 2, ReportDays: 3}},
		{"attest getReportDays", "9|4,5", func() (any, error) { return both(p.attest.ReportDays(ctx)) }, []uint64{4, 5}},
		{"attest getConditionsDay", "5|" + payloadHash + "|" + payload,
			func() (any, error) { v, _, err := p.attest.ConditionsDay(ctx, 5); return v, err }, "5|" + payloadHash + "|" + payload},
		{"attest getParticipation", "2|5|" + payloadHash + "|" + payload,
			func() (any, error) { return both(p.attest.Participation(ctx, 2)) }, "2|5|" + payloadHash + "|" + payload},
		{"tally getParticipation", "2|6|" + payloadHash + "|" + payload,
			func() (any, error) { return both(p.tally.Participation(ctx, 2)) }, "2|6|" + payloadHash + "|" + payload},
		{"attest getFlag", "7|1|9", func() (any, error) { return both(p.attest.Flag(ctx, kw(1), 2)) }, Flag{Seq: 7, On: true, AtMs: 9}},
		{"tally getVoter", "1|" + ks(2) + "|3|1|4", func() (any, error) { return both(p.tally.Voter(ctx, kw(2))) },
			VoterState{Slot: 1, Wallet: kw(2), RegisteredAtMs: 3, Eligible: 1, LastPositiveDay: 4}},
		{"tally getVoters", "1|" + ks(2) + "|3|0", func() (any, error) { return both(p.tally.Voters(ctx, 0, 5)) },
			[]VoterState{{Slot: 1, Wallet: kw(2), RegisteredAtMs: 3, Eligible: 0, LastPositiveDay: -1}}},
		{"tally getApplication", "1|2|3|4|5|1|6|7|8|9|10|11|12|13|1",
			func() (any, error) { return first(p.tally.Application(ctx, 1)) },
			ApplicationVotes{ID: 1, Status: 2, VoteStartMs: 3, VoteEndMs: 4, PassedAtMs: 5, Decided: 1, YesVoters: 6, No: 7,
				YesRelayers: 8, N: 9, YesTotal: 10, E: 11, NeedRelayers: 12, NeedTotal: 13, Passes: true}},
		{"tally getVoteOutcome", "3|4|1|5", func() (any, error) {
			f, _, err := p.tally.VoteOutcome(ctx, 3)
			return f.FieldsText(), err
		}, "3|4|1|5"},
		{"tally getDigests", "5|" + hw(6) + "|1.2|" + hw(7) + "/3/4.5",
			func() (any, error) { return both(p.tally.Digests(ctx)) },
			DigestsState{Periods: []DigestPeriod{{Period: 5, Accepted: kw(6), HasAccepted: true, Marked: []uint8{1, 2},
				Hashes: []DigestHash{{Hash: kw(7), Count: 3, Slots: []uint8{4, 5}}}}}}},
		{"rewards getAccounting", `{"epoch":1,"sources":3,"closed":1,"parts":4,"eligible":5}`,
			func() (any, error) { return both(p.rewards.Accounting(ctx, 1)) },
			Accounting{Epoch: 1, Sources: 3, Closed: true, Parts: 4, Eligible: 5}},
		{"rewards getPayout", `{"epoch":1,"part":2,"payloadHash":"` + payloadHash + `","payload":"` + payload + `"}`,
			func() (any, error) { v, _, err := p.rewards.Payout(ctx, 1, 2); return v, err }, payload},
		{"gov getProposal", `{"id":1,"kind":"cap","key":"k","value":"v","creator":"` + ks(2) +
			`","created":3,"votingEnd":4,"passedAt":5,"executedAt":6,"status":"passed","yes":7,"no":8,"twoThirds":true,` +
			`"lowering":false,"list":true,"seq":9,"start":10,"end":11}`,
			func() (any, error) { return first(p.gov.Proposal(ctx, 1)) },
			Proposal{ID: 1, Kind: "cap", Key: "k", Value: "v", Creator: kw(2), CreatedMs: 3, VotingEndMs: 4, PassedAtMs: 5,
				ExecutedAtMs: 6, Status: "passed", Yes: 7, No: 8, TwoThirds: true, Lowering: false, HasList: true, Seq: 9,
				StartMs: 10, EndMs: 11}},
		{"gov getDecision", decisionJSON(1, "swapFee", "0.003", `"Token","Mint"`),
			func() (any, error) { return first(p.gov.Decision(ctx, 3)) },
			DecisionRec{ProposalID: 3, Kind: 1, Seq: 1, Key: "swapFee", Value: "0.003", ExecutedAt: 1700000000000,
				Targets: []cert.Target{cert.TargetToken, cert.TargetMint}}},
		{"gov getApproved", "[" + strings.Join([]string{
			approvedJSON("cap", 1, `"cap":"2.000000","dailyCap":"3.000000"`),
			approvedJSON("gasParams", 4, `"gasFee":"5","gasPoolTarget":"6","maxRefundPerTx":"7","maxRefundGasPrice":"8","maxRefundPerHour":"9"`),
			approvedJSON("minDeposit", 10, `"minDeposit":"11"`),
			approvedJSON("migration", 12, `"target":"`+es(13)+`"`),
		}, ",") + "]", func() (any, error) { return both(p.gov.Approved(ctx)) },
			[]VaultAction{
				{ProposalID: 1, Seq: 101, Kind: "cap", Cap: 2_000_000, DailyCap: 3_000_000, ExecutedAtMs: 201},
				{ProposalID: 4, Seq: 104, Kind: "gasParams", ExecutedAtMs: 204, Gas: eip712.GasParams{GasFee: big.NewInt(5),
					GasPoolTarget: big.NewInt(6), MaxRefundPerTx: big.NewInt(7), MaxRefundGasPrice: big.NewInt(8),
					MaxRefundPerHour: big.NewInt(9)}},
				{ProposalID: 10, Seq: 110, Kind: "minDeposit", MinDeposit: big.NewInt(11), ExecutedAtMs: 210},
				{ProposalID: 12, Seq: 112, Kind: "migration", Target: ea(13), NewVault: ea(13), ExecutedAtMs: 212},
			}},
		{"gov getBandParams", `{"bandDown":{"value":"0.000001","executedAt":2},"bandUp":{"value":"0.000003","executedAt":4},` +
			`"bandMinTrade":{"value":"0.000005","executedAt":6},"bandIdleDays":{"value":"7","executedAt":8},` +
			`"price":{"value":"0.000009","executedAt":10}}`,
			func() (any, error) { return both(p.gov.BandParams(ctx)) },
			BandParams{BandDown: BandParam{1, 2}, BandUp: BandParam{3, 4}, BandMinTrade: BandParam{5, 6},
				BandIdleDays: BandParam{7, 8}, Price: BandParam{9, 10}}},
		{"gov getSlash", `{"slashId":1,"nodeWallet":"` + ks(2) + `","signer":"` + es(3) + `","slashedAt":4,"prover":"` + ks(5) +
			`","reserveCs":"6.000000","arrivedAt":7,"pooled":true}`,
			func() (any, error) { return first(p.gov.Slash(ctx, 1)) },
			GovSlash{SlashID: 1, NodeWallet: kw(2), Signer: ea(3), SlashedAtMs: 4, Prover: kw(5), ReserveCS: 6_000_000,
				ArrivedAtMs: 7, Pooled: true}},
	})
}

// approvedJSON is an approved action of proposal id with seq 100+id, executed at 200+id.
func approvedJSON(kind string, id int, fields string) string {
	s := `{"proposalId":` + big.NewInt(int64(id)).String() + `,"kind":"` + kind + `","seq":` + big.NewInt(int64(100+id)).String()
	for _, f := range approvedFields {
		if !strings.Contains(fields, `"`+f+`":`) {
			s += `,"` + f + `":""`
		}
	}
	return s + "," + fields + `,"executedAt":` + big.NewInt(int64(200+id)).String() + "}"
}
