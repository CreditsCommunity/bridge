package pipeline_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// flood posts, as identity from, many signatures for one key and one for each of many keys. They are well formed
// (they recover) but sign something else.
func (r *rig) flood(from int) {
	r.t.Helper()
	junk := func(n int) [65]byte {
		sig, err := r.w.Identities[from].Signer.SignDigest([32]byte(crypto.Keccak256([]byte("junk " + strconv.Itoa(n)))))
		must(r.t, err)
		return sig
	}
	for n := range 200 {
		r.post(from, cert.Burn, "0", junk(n))
	}
	one := junk(-1)
	for n := range 4500 {
		r.post(from, cert.Burn, strconv.Itoa(1000+n), one)
	}
}

// Relayer 0 reaches no peer: relayers 1 and 2 post, then another sender floods Registry. The honest signatures must
// complete the certificate, whether relayer 0 built the fact before or after reading the posts.
func floodedBy(t *testing.T, spares, sender int) {
	for _, signFirst := range []bool{false, true} {
		t.Run("signFirst="+strconv.FormatBool(signFirst), func(t *testing.T) {
			r := newRig(t, 5, spares)
			f := r.burns(1)[0]
			n := r.nodes[0]
			for _, j := range []int{1, 2, 3, 4} {
				r.cut[[2]int{0, j}] = true
			}
			if signFirst {
				r.sign(burnItem(f), 0)
			}
			for _, i := range []int{1, 2} {
				r.post(i, cert.Burn, "0", r.w.Sign(f, i).Sigs[0])
			}
			r.flood(sender)
			for range 3 {
				n.collect()
			}
			// later traffic moves the history past what is read again behind the cursor
			r.w.Advance(10 * time.Minute)
			r.post(3, cert.Burn, "999", r.w.Sign(f, 3).Sigs[0])
			n.collect()
			r.sign(burnItem(f), 0)
			n.collect()
			if p := n.p.Pending(); len(p) != 1 || p[0].Targets[0].Signers != 3 {
				t.Fatalf("%+v", p)
			}
			n.run()
			if _, ok := r.w.Record(0); !ok {
				t.Fatal("not submitted")
			}
		})
	}
}

func TestStrangerCannotPushOutPosts(t *testing.T) { floodedBy(t, 1, 5) }

func TestHostileMemberCannotPushOutPosts(t *testing.T) { floodedBy(t, 0, 4) }

// A Payout that waits for a claim slot is unpaid: a refusal that finds it waiting keeps it queued with the back-off,
// it is missing for Resend, and only applied settles it, also after a restart.
func TestRefusedThenWaitingPayoutIsNotDone(t *testing.T) {
	r := newRig(t, 5, 0)
	w := r.w
	f, err := cert.NewPayout(1, 0, []cert.Share{{Wallet: user(1), Ppb: 1000}})
	must(t, err)
	state, count := "none", 0
	answer := func() (contracts.RelayResult, error) {
		state = "pending" // a peer was first and its entry waits
		return contracts.RelayResult{}, refused()
	}
	n := r.nodes[0]
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Exchange = exchangeHook{ten.Exchange, hooks{
			relay: func(context.Context, cert.Signed) (contracts.RelayResult, error) {
				count++
				return answer()
			},
			certDone: func(context.Context, cert.Type, string) (contracts.CertDone, error) {
				return contracts.CertDone{State: state}, nil
			}}}
		return ten
	}
	n.build()
	r.sign(pipeline.Item{Fact: f, Targets: []cert.Target{cert.TargetExchange}}, 0, 1, 2)
	n.collect()
	n.run()
	queued := func(relays int) {
		t.Helper()
		rec := n.state(cert.Payout, f.Key(), cert.TargetExchange)
		if count != relays || rec.State != store.RelayPending || len(n.p.Pending()) != 1 {
			t.Fatalf("%d relays, %+v, %+v", count, rec, n.p.Pending())
		}
		missing, err := n.p.MissingKeys(ctx, "payouts")
		must(t, err)
		if len(missing) != 1 || missing[0] != f.Key() {
			t.Fatalf("missing %v", missing)
		}
	}
	queued(1)
	w.Advance(5 * time.Minute)
	n.run()
	queued(1)
	n.open()
	must(t, n.p.Restore(ctx))
	n.collect()
	n.run()
	queued(1)
	w.Advance(time.Hour)
	n.run()
	queued(2)
	// an operator's resend does not wait for the back-off
	k, err := n.p.Resend(ctx, "payouts", nil)
	must(t, err)
	if k != 1 {
		t.Fatalf("resent %d", k)
	}
	n.collect()
	n.run()
	queued(3)
	answer = func() (contracts.RelayResult, error) {
		state = "applied"
		return contracts.RelayResult{Answer: "applied"}, nil
	}
	w.Advance(25 * time.Hour)
	n.run()
	if count != 4 || n.state(cert.Payout, f.Key(), cert.TargetExchange).State != store.RelayDone || len(n.p.Pending()) != 0 {
		t.Fatalf("%d relays, %+v", count, n.p.Pending())
	}
}
