package sim

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// An evicted withdrawal is proven against its bucket root: the path of its own claim is not a false one, the same
// path under another signed claim is.
func TestEvictedWithdrawalIsProvenUnderItsRoot(t *testing.T) {
	w := NewWorld(Options{})
	m := w.custody()
	c := &callCtx{w: w, now: w.headTimeMs()}
	var leaves [][32]byte
	for id := uint64(0); id < 2*bucketSize; id++ {
		f := mustFact(cert.NewBurn(id, 0, [32]byte{1}, w.depositor, 1_000_000, [32]byte{}, [20]byte{}))
		m.add(c, f)
		r, _ := m.record(m.next - 1)
		leaves = append(leaves, r.Hash)
	}
	if _, kept := m.record(5); kept || m.firstKept != bucketSize || len(m.buckets) != 2 {
		t.Fatalf("first kept %d, %d buckets", m.firstKept, len(m.buckets))
	}
	level, index := leaves[:bucketSize], 5
	path := append([]byte(nil), leaves[5][:]...)
	for len(level) > 1 {
		path = append(path, level[index^1][:]...)
		up := make([][32]byte, len(level)/2)
		for i := range up {
			up[i] = merkle(level[2*i : 2*i+2])
		}
		level, index = up, index/2
	}
	if m.isFalse(5, leaves[5], c.now, path) {
		t.Fatal("the true claim is false")
	}
	if !m.isFalse(5, leaves[6], c.now, path) {
		t.Fatal("another claim is not false")
	}
}

// A buyback slice fills an ask, forms the epoch's pot and a Payout of that epoch credits the claims.
func TestPayoutSharesThePot(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	relay := func(c contracts.Common, f cert.Fact) contracts.RelayResult {
		t.Helper()
		r, err := c.Relay(ctx, w.Sign(f, 0, 1))
		if err != nil {
			t.Fatalf("%v (%s)", err, w.LastRefusal())
		}
		return r
	}
	maker := [32]byte{9}
	w.SetBalance(maker, 100_000_000)
	_, _, ceil := w.Band()
	if _, err := w.Ask(maker, 100_000_000, ceil); err != nil {
		t.Fatal(err)
	}
	relay(w.Exchange(0), mustFact(cert.NewExchangeCredit(0, 2, [32]byte{}, 1_000_000, 0)))
	a, b := w.Identities[0].NodeWallet, w.Identities[1].NodeWallet
	payout := mustFact(cert.NewPayout(0, 0, []cert.Share{{Wallet: a, Ppb: 750_000_000}, {Wallet: b, Ppb: 250_000_000}}))
	if _, err := w.Exchange(0).Relay(ctx, w.Sign(payout, 0, 1)); err == nil {
		t.Fatal("paid before the epoch ended")
	}
	w.Advance(7*24*time.Hour + time.Minute)
	if r := relay(w.Exchange(0), payout); r.Answer != "applied" {
		t.Fatalf("%+v", r)
	}
	pot, err := w.Exchange(0).Pot(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := w.Exchange(0).CsClaimable(ctx, a)
	cb, _ := w.Exchange(0).CsClaimable(ctx, b)
	if pot.Pot == 0 || !pot.Closed || ca != pot.Pot*3/4 || cb != pot.Pot/4 {
		t.Fatalf("pot %+v, claims %v %v", pot, ca, cb)
	}
	d, err := w.Exchange(0).CertDone(ctx, cert.Payout, payout.Key())
	if err != nil || d.State != "stale" {
		t.Fatalf("%+v %v", d, err)
	}
}

// 1,024 buckets of 256 withdrawals fold into one root, and a claim under it is still proven.
func TestBucketsFoldIntoARoot(t *testing.T) {
	w := NewWorld(Options{})
	m := w.custody()
	c := &callCtx{w: w, now: w.headTimeMs()}
	// the first 1,023 buckets as if they had been filled
	m.buckets = make([][32]byte, foldSize-1)
	m.next, m.firstKept = (foldSize-1)*bucketSize, (foldSize-1)*bucketSize
	var leaves [][32]byte
	for id := m.next; id < foldSize*bucketSize; id++ {
		f := mustFact(cert.NewBurn(id, 0, [32]byte{1}, w.depositor, 1_000_000, [32]byte{}, [20]byte{}))
		m.add(c, f)
		r, _ := m.record(id)
		leaves = append(leaves, r.Hash)
	}
	if len(m.folds) != 1 || len(m.buckets) != 0 {
		t.Fatalf("%d folds, %d buckets", len(m.folds), len(m.buckets))
	}
	all := make([][32]byte, foldSize)
	all[foldSize-1] = merkle(leaves)
	if merkle(all) != m.folds[0] {
		t.Fatal("fold root")
	}
	// the path of leaf 5 of the last bucket: 8 levels in the bucket, 10 in the fold
	level, index := leaves, 5
	path := append([]byte(nil), leaves[5][:]...)
	for _, above := range [][][32]byte{nil, all} {
		if above != nil {
			level, index = above, foldSize-1
		}
		for len(level) > 1 {
			path = append(path, level[index^1][:]...)
			up := make([][32]byte, len(level)/2)
			for i := range up {
				up[i] = merkle(level[2*i : 2*i+2])
			}
			level, index = up, index/2
		}
	}
	m.recs, m.firstKept = nil, m.next // the records are evicted
	id := uint64((foldSize-1)*bucketSize + 5)
	if m.isFalse(id, leaves[5], c.now, path) || !m.isFalse(id, leaves[6], c.now, path) {
		t.Fatal("proof under the fold root")
	}
}
