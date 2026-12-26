package pipeline_test

// Review of R4. Each test fails on 4600238.

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// A certificate that is alone in its batch goes though the reading ended meanwhile, as two of them do: a queue that no
// step reads to its end, in front and behind, does not leave it for ever.
func TestReviewR4LoneCertificateInALongQueue(t *testing.T) {
	t.Parallel()
	for name, ready := range map[string]int{"one ready": 1, "control: two ready": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, 3, 0)
			n := r.nodes[0]
			var clock *stepTime
			n.hook = func(ten contracts.Ten) contracts.Ten {
				ten.Bonds = slowBonds{ten.Bonds, 10 * time.Millisecond, clock}
				return ten
			}
			n.build()
			clock, step := n.stepTime()
			for seq := range uint64(60) { // short of signatures: read in every step and never sent
				f, err := cert.NewRelayerStatus(cert.StatusValues{Seq: seq + 1, RelayerID: 2,
					NodeWallet: r.w.Identities[2].NodeWallet, Status: 2, CsReturn: r.w.Identities[2].CsReturn})
				must(t, err)
				front := pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}
				r.sign(front, 0)
			}
			for _, f := range orders(t, ready, -1) {
				r.sign(pipeline.Item{Fact: f}, 0, 1, 2)
			}
			for i := range uint64(60) { // the rest behind the orders, as slow
				r.sign(slowRest(t, i), 0)
			}
			// and one more order behind it all, short of signatures: the call of the ready ones waits for it
			r.sign(pipeline.Item{Fact: orders(t, ready+1, -1)[ready]}, 0)
			n.collect()
			for range 25 {
				step(300 * time.Millisecond)
				r.w.Advance(61 * time.Second)
			}
			if !r.w.Credited(0) {
				t.Fatal("25 steps, and the order was never sent")
			}
		})
	}
}

func slowRest(t *testing.T, i uint64) pipeline.Item {
	t.Helper()
	f, err := cert.NewFalseClaim(i, common.Address{19: 1}, i, [32]byte{31: 1}, user(2), 1)
	must(t, err)
	return pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetBonds}}
}

// late is Token whose single relays land once every relayer has had its step: they all act in the same moment.
type late struct {
	contracts.Token
	calls *[]func()
}

func (l late) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	*l.calls = append(*l.calls, func() { _, _ = l.Token.Relay(ctx, s) })
	return contracts.RelayResult{Answer: "applied"}, nil
}

// Orders that come one after the other, one every ten seconds: one relayer pays for each, not all.
func TestReviewR4SteadyOrdersArePaidOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, 5, 0)
	var calls []func()
	for _, n := range r.nodes {
		n.turn = 15 * time.Second
		n.hook = func(ten contracts.Ten) contracts.Ten {
			ten.Token = late{ten.Token, &calls}
			return ten
		}
		n.build()
	}
	total := 0
	var each []int
	for i, f := range orders(t, 16, -1) {
		for _, n := range r.nodes {
			must(t, n.p.Sign(ctx, pipeline.Item{Fact: f}))
		}
		for _, n := range r.nodes {
			n.collect()
		}
		for _, n := range r.nodes {
			n.submit()
		}
		for _, c := range calls {
			c()
		}
		each, total, calls = append(each, len(calls)), total+len(calls), nil
		if i < 15 {
			r.w.Advance(10 * time.Second)
		}
	}
	if total > 24 {
		t.Fatalf("%d relays of 16 orders, by order: %v", total, each)
	}
}

type blockedMint struct {
	mintInner
	blocked *bool
	sends   *int
}

func (m blockedMint) MintMany(ctx context.Context, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	*m.sends++
	if !*m.blocked {
		return m.mintInner.MintMany(ctx, list)
	}
	out := make([]contracts.EntryAnswer, len(list))
	for i := range out {
		out[i].Word = "blocked"
	}
	return out, nil
}

// Spec 7.10 "After a batch": `blocked` is sent again when it can be taken.
func TestReviewR4BlockedMintsGoWhenUnblocked(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	blocked, sends := true, 0
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Mint = blockedMint{ten.Mint, &blocked, &sends}
		return ten
	}
	n.build()
	facts := r.mints(3)
	for range 30 { // two and a half hours of block
		n.submit()
		r.w.Advance(5 * time.Minute)
	}
	paid := sends
	blocked = false
	for m := 0; m < 26*60; m += 10 {
		n.submit()
		if cd, err := r.w.Mint(0).CertDone(ctx, cert.Mint, facts[0].Key()); err == nil && cd.State == "applied" {
			if m > 60 {
				t.Fatalf("minted %d minutes after the block ended, %d refused calls before", m, paid)
			}
			return
		}
		r.w.Advance(10 * time.Minute)
	}
	t.Fatal("not minted within 26 hours")
}

// A certificate refused by itself does not go into a batch again: it would fail the others with it at every retry.
func TestReviewR4ARefusedOneStaysAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	all := orders(t, 12, 0)
	r.signAll(orderItems(all[:4])...)
	n.submit() // the batch is refused
	n.submit() // one at a time
	r.w.Advance(11 * time.Minute)
	r.signAll(orderItems(all[4:])...)
	n.submit()
	if _, refused := r.calls(cert.TargetToken, "relayMany MintOrder"); refused != 1 || !r.w.Credited(4) {
		t.Fatal(refused, "batches refused for the same certificate")
	}
}
