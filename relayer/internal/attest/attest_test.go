package attest_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var ctx = context.Background()

const dayMs = 86_400_000

func key(b byte) (k [32]byte) {
	for i := range k {
		k[i] = b
	}
	return k
}

// fakeChain is a chain of blocks, by sequence from 0.
type fakeChain struct {
	credits.Chain
	blocks []credits.Block
	err    error
}

func (f *fakeChain) Block(_ context.Context, seq int64) (credits.Block, error) {
	if f.err != nil {
		return credits.Block{}, f.err
	}
	if seq < 0 || seq >= int64(len(f.blocks)) {
		return credits.Block{}, fmt.Errorf("%w: block %d", credits.ErrNotFound, seq)
	}
	return f.blocks[seq], nil
}

func (f *fakeChain) Blocks(_ context.Context, from int64, limit int) ([]credits.Block, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []credits.Block
	for s := min(from, int64(len(f.blocks)-1)); s >= 0 && len(out) < limit; s-- {
		out = append(out, f.blocks[s])
	}
	return out, nil
}

func (f *fakeChain) add(timeMs int64, wallets ...[32]byte) {
	seq := int64(len(f.blocks))
	f.blocks = append(f.blocks, credits.Block{Seq: seq, TimeMs: timeMs, Hash: crypto.Keccak256([]byte{byte(seq), byte(seq >> 8)}),
		PrevHash: []byte{byte(seq)}, Confidants: wallets, RealTrusted: 1<<len(wallets) - 1})
}

func TestPayloadsFormat(t *testing.T) {
	u, y, n := cert.Unknown, cert.True, cert.False
	got := attest.ConditionsPayload([]attest.ConditionEntry{{5, y, y, y, y}, {4, y, u, n, y}})
	if got != "4:1u01,5:1111" {
		t.Fatalf("%q", got)
	}
	if got := attest.ConditionsPayload([]attest.ConditionEntry{{RelayerID: 2}}); got != "2:uuuu" {
		t.Fatalf("%q", got)
	}

	var ws [][32]byte
	for i := range 130 {
		ws = append(ws, key(byte(i+1)))
	}
	if _, _, err := attest.ParticipationChunks(7, ws); err == nil {
		t.Fatal("130 wallets taken")
	}
	slices.Reverse(ws)
	chunks, hash, err := attest.ParticipationChunks(20430, ws[:128])
	if err != nil || len(chunks) != 2 {
		t.Fatalf("%d chunks, %v", len(chunks), err)
	}
	sorted := slices.Clone(ws[:128])
	slices.SortFunc(sorted, func(a, b [32]byte) int { return slices.Compare(a[:], b[:]) })
	var all []byte
	for _, k := range sorted {
		all = append(all, k[:]...)
	}
	if want := [32]byte(crypto.Keccak256Hash(all)); hash != want {
		t.Fatal("list hash")
	}
	prefix := fmt.Sprintf("20430|1|2|0x%x|%s,", hash, base58.Encode(sorted[64][:]))
	if !strings.HasPrefix(chunks[1], prefix) || len(chunks[0]) > 4096 || len(chunks[1]) > 4096 {
		t.Fatalf("%q", chunks[1])
	}
	empty, _, err := attest.ParticipationChunks(1, nil)
	if err != nil || len(empty) != 1 || !strings.HasSuffix(empty[0], "|") || !strings.HasPrefix(empty[0], "1|0|1|0x") {
		t.Fatalf("%q %v", empty, err)
	}

	var v []attest.VoterVerdict
	for i := range 70 {
		v = append(v, attest.VoterVerdict{Wallet: key(byte(100 - i)), Eligible: cert.Tri(i % 3)})
	}
	vc := attest.VotersChunks(v)
	if len(vc) != 2 || !strings.HasPrefix(vc[0], "0|2|"+base58.Encode(func() []byte { k := key(31); return k[:] }())+":") ||
		len(vc[0]) > 4096 || strings.Count(vc[0], ",") != 63 || strings.Count(vc[1], ",") != 5 {
		t.Fatalf("%q", vc)
	}
	if attest.VotersChunks(nil) != nil {
		t.Fatal("chunks of no voter")
	}
}

func TestComputeDayUnionOfRealTrusted(t *testing.T) {
	a, b, c, z := key(3), key(1), key(2), key(4)
	const d = 20000
	f := &fakeChain{}
	f.add(int64(d-1)*dayMs, z)
	f.add(int64(d)*dayMs, a, b)
	f.add(int64(d)*dayMs+1000, b, c)
	// a confidant that did not take part is not counted
	f.blocks[2].Confidants = append(f.blocks[2].Confidants, z)
	f.add(int64(d+1)*dayMs, z)
	r, err := attest.ComputeDay(ctx, f, d, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := [][32]byte{b, c, a}
	all := append(append(append([]byte{}, b[:]...), c[:]...), a[:]...)
	if r.Day != d || !reflect.DeepEqual(r.Wallets, want) || r.ListHash != [32]byte(crypto.Keccak256Hash(all)) {
		t.Fatalf("%+v", r)
	}
	if _, err := attest.ComputeDay(ctx, f, d+1, 3); err == nil {
		t.Fatal("a day still going was computed")
	}
	for _, c := range []struct{ ms, want int64 }{{int64(d) * dayMs, 1}, {int64(d)*dayMs + 1, 2}, {int64(d+2) * dayMs, 4}} {
		if got, err := attest.FirstBlockAtOrAfter(ctx, f, c.ms, 3); err != nil || got != c.want {
			t.Fatalf("%d: %d, %v", c.ms, got, err)
		}
	}
}

func cs(s string) units.CS {
	v, err := units.ParseCS(s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestCountDelegations(t *testing.T) {
	now := int64(1_800_000_000)
	self, d1, d2, d3 := key(9), key(1), key(2), key(3)
	year := now + 365*86400
	ds := []credits.Delegation{
		{From: d1, Sum: cs("300000"), ValidUntil: year, Coeff: 4},
		{From: d2, Sum: cs("200000"), ValidUntil: now + 1, Coeff: 4},
		{From: d2, Sum: cs("100000"), ValidUntil: year, Coeff: 3},   // not Anni
		{From: self, Sum: cs("900000"), ValidUntil: year, Coeff: 4}, // own
		{From: d3, Sum: cs("900000"), ValidUntil: now, Coeff: 4},    // expired
	}
	v := attest.CountDelegations(ds, self, now, attest.DefaultRule)
	if !v.OK || v.Total != cs("500000") || v.Donors != 2 || v.MaxShareBps != 6000 {
		t.Fatalf("%+v", v)
	}
	if len(v.ExpiringWithin30d) != 1 || v.ExpiringWithin30d[0].From != d2 {
		t.Fatalf("%+v", v.ExpiringWithin30d)
	}
	ds[0].Sum = cs("400000")
	if v = attest.CountDelegations(ds, self, now, attest.DefaultRule); !v.OK {
		t.Fatalf("66.7 %%: %+v", v)
	}
	ds[1].Sum = cs("150000")
	strict := votedRule(t, "2", "0.700000")
	if v = attest.CountDelegations(ds, self, now, strict); v.OK || v.MaxShareBps != 7272 {
		t.Fatalf("72.7 %%: %+v", v)
	}
	// two delegations of one donor are one donor
	one := []credits.Delegation{ds[0], ds[0]}
	if v = attest.CountDelegations(one, self, now, strict); v.OK || v.Donors != 1 {
		t.Fatalf("%+v", v)
	}
}

// votedRule is the rule of Attest's parameters after a vote to these values.
func votedRule(t *testing.T, donors, share string) attest.DelegationRule {
	t.Helper()
	r, err := attest.RuleFromParams(map[string]string{"delegationMin": "500000.000000", "minDonors": donors, "maxDonorShare": share})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// One donor is enough by default (spec 9.32): one one-year delegation of exactly the minimum meets the rule; the node
// wallet's own one and one of another term do not count. A vote to two donors and 70 % is enforced again.
func TestOneDelegatorMeetsTheRule(t *testing.T) {
	now := int64(1_800_000_000)
	self, donor := key(9), key(1)
	year := now + 365*86400
	one := func(from [32]byte, sum string, coeff int8) []credits.Delegation {
		return []credits.Delegation{{From: from, Sum: cs(sum), ValidUntil: year, Coeff: coeff}}
	}
	v := attest.CountDelegations(one(donor, "500000", 4), self, now, attest.DefaultRule)
	if !v.OK || v.Total != cs("500000") || v.Donors != 1 || v.MaxShareBps != 10_000 {
		t.Fatalf("%+v", v)
	}
	for name, ds := range map[string][]credits.Delegation{"below the minimum": one(donor, "499999.999999", 4),
		"the node wallet's own": one(self, "500000", 4), "not one year": one(donor, "500000", 3)} {
		if v = attest.CountDelegations(ds, self, now, attest.DefaultRule); v.OK {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	if def := votedRule(t, "1", "1.000000"); def != attest.DefaultRule {
		t.Fatalf("%+v", def)
	}
	for _, r := range []attest.DelegationRule{votedRule(t, "2", "1.000000"), votedRule(t, "1", "0.700000")} {
		if v = attest.CountDelegations(one(donor, "500000", 4), self, now, r); v.OK {
			t.Fatalf("%+v: %+v", r, v)
		}
	}
}

func TestRuleFromParams(t *testing.T) {
	r, err := attest.RuleFromParams(map[string]string{"delegationMin": "600000.000000", "minDonors": "3", "maxDonorShare": "0.500000"})
	if err != nil || r != (attest.DelegationRule{MinTotal: cs("600000"), MinDonors: 3, MaxShareBps: 5000, Coeff: 4}) {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []map[string]string{nil, {"delegationMin": "x", "minDonors": "3", "maxDonorShare": "0.5"},
		{"delegationMin": "1", "minDonors": "-1", "maxDonorShare": "0.5"},
		{"delegationMin": "1", "minDonors": "2", "maxDonorShare": "1.5"}} {
		if _, err := attest.RuleFromParams(bad); err == nil {
			t.Fatalf("%v taken", bad)
		}
	}
}

func TestChallengeSeqsDeterministicAndInRange(t *testing.T) {
	h := crypto.Keccak256([]byte("head"))
	a := attest.ChallengeSeqs(20430, 3, h, 2_000_000, 1_000_000)
	b := attest.ChallengeSeqs(20430, 3, h, 2_000_000, 1_000_000)
	if !reflect.DeepEqual(a, b) || len(a) != 5 {
		t.Fatal(a, b)
	}
	for _, s := range a {
		if s < 1 || s > 1_000_000 {
			t.Fatal(s)
		}
	}
	if reflect.DeepEqual(a, attest.ChallengeSeqs(20430, 4, h, 2_000_000, 1_000_000)) {
		t.Fatal("same blocks for two relayers")
	}
	if attest.ChallengeSeqs(20430, 3, h, 900_000, 1_000_000) != nil || attest.ChallengeSeqs(20430, 3, h, 1_000_000, 1_000_000) != nil {
		t.Fatal("empty range must give nil")
	}
}

func TestCheckFullNode(t *testing.T) {
	own := &fakeChain{}
	for i := range 10 {
		own.add(int64(i))
	}
	remote := &fakeChain{blocks: slices.Clone(own.blocks)}
	seqs := []int64{1, 3, 5, 7, 9}
	check := func(want cert.Tri, s []int64) {
		t.Helper()
		if got := attest.CheckFullNode(ctx, own, remote, s); got != want {
			t.Fatalf("%d, want %d", got, want)
		}
	}
	check(cert.True, seqs)
	check(cert.Unknown, nil)
	remote.blocks[5].Hash = []byte("other")
	check(cert.False, seqs)
	remote.blocks[5] = own.blocks[5]
	remote.blocks[7].PrevHash = []byte("other")
	check(cert.False, seqs)
	remote.blocks = own.blocks[:8]
	check(cert.False, seqs) // block 9 is missing
	remote.err = credits.ErrUnreachable
	check(cert.Unknown, seqs)
	remote.err = errors.New("timeout")
	check(cert.Unknown, seqs)
	remote.err, own.err = nil, credits.ErrNotFound
	check(cert.Unknown, seqs) // our own source failed
}

func TestBondTri(t *testing.T) {
	node, signer := key(1), common.HexToAddress("0x01")
	amount := cs("100000")
	b := contracts.Bond{NodeWallet: node, BondCS: amount, Locked: true}
	k := contracts.KeyRec{NodeWallet: node, From: 1}
	if attest.BondTri(b, amount, k, signer) != cert.True {
		t.Fatal("bound and locked")
	}
	for _, change := range []func(*contracts.Bond, *contracts.KeyRec){
		func(b *contracts.Bond, _ *contracts.KeyRec) { b.Locked = false },
		func(b *contracts.Bond, _ *contracts.KeyRec) { b.BondCS = amount - 1 },
		func(_ *contracts.Bond, k *contracts.KeyRec) { k.NodeWallet = key(2) },
		func(_ *contracts.Bond, k *contracts.KeyRec) { k.Until = 5 },
	} {
		bb, kk := b, k
		change(&bb, &kk)
		if attest.BondTri(bb, amount, kk, signer) != cert.False {
			t.Fatalf("%+v %+v", bb, kk)
		}
	}
	if attest.BondTri(b, amount, k, common.Address{}) != cert.False {
		t.Fatal("no registry key")
	}
}
