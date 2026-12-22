package pipeline_test

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

// Only a member's post with a signature of a form the contracts take is kept, and each sender has its own bound.
func TestPostCacheTakesOnlyMembersWellFormed(t *testing.T) {
	r := newRig(t, 5, 1)
	n := r.nodes[0]
	good := r.w.Sign(r.burns(1)[0], 1).Sigs[0]
	badV, highS, zeroR := good, good, good
	badV[64] = 29
	s := new(big.Int).Sub(crypto.S256().Params().N, new(big.Int).SetBytes(good[32:64]))
	s.FillBytes(highS[32:64])
	clear(zeroR[:32])
	for _, sig := range [][65]byte{badV, highS, zeroR} {
		r.post(1, cert.Burn, "7", sig)
	}
	r.post(5, cert.Burn, "8", good) // not a member
	n.collect()
	if got := n.p.CachedPosts(); got != 0 {
		t.Fatalf("%d cached", got)
	}
	r.post(1, cert.Burn, "9", good)
	n.collect()
	n.collect()
	if got := n.p.CachedPosts(); got != 1 {
		t.Fatalf("%d cached", got)
	}
	r.flood(4)
	n.collect()
	if got := n.p.CachedPosts(); got > 1+pipeline.MaxPostKeys*pipeline.MaxPostSigs || got < pipeline.MaxPostKeys {
		t.Fatalf("%d cached", got)
	}
}

// postsBy counts the posts of identity i.
func (r *rig) postsBy(i int) (n int) {
	r.t.Helper()
	rows, err := r.w.Chain().ContractTxs(ctx, r.w.Address(cert.TargetRegistry), 0, 100)
	must(r.t, err)
	for _, x := range rows {
		if x.Kind == credits.KindCall && x.Method == "post" && x.Source == r.w.Identities[i].NodeWallet {
			n++
		}
	}
	return n
}

// A relayer whose own files cannot be read from outside posts its signatures, though every peer answers it.
func TestOwnURLDeadPosts(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	for i := range 5 {
		r.cut[[2]int{i, 0}] = true // its server is down, for itself too
	}
	r.sign(burnItem(f), 0, 1, 2)
	n := r.nodes[0]
	step := func(want int) {
		t.Helper()
		n.collect()
		must(t, n.p.PostStep(context.Background()))
		if r.postsBy(0) != want {
			t.Fatalf("%d posts, want %d", r.postsBy(0), want)
		}
	}
	step(0)
	r.w.Advance(119 * time.Second)
	step(0)
	r.w.Advance(time.Second)
	step(1) // complete for itself and yet posted: the others need it
	step(1)
	r.w.AdvanceCreditsBlocks(1) // the post's state row
	r.nodes[1].collect()
	if p := r.nodes[1].p.Pending(); p[0].Targets[0].Signers != 3 {
		t.Fatalf("%+v", p)
	}
}

func TestOwnURLAliveOrRecoveredDoesNotPost(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	r.sign(burnItem(f), 0)
	n := r.nodes[0]
	step := func() {
		t.Helper()
		n.collect()
		must(t, n.p.PostStep(ctx))
		if r.postsBy(0) != 0 {
			t.Fatal("posted")
		}
	}
	step()
	r.w.Advance(time.Hour)
	step()
	r.cut[[2]int{0, 0}] = true
	r.w.Advance(2 * time.Minute)
	step()
	delete(r.cut, [2]int{0, 0})
	r.w.Advance(2 * time.Minute)
	step()
}

func TestNoPublicURLPosts(t *testing.T) {
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	urls := map[common.Address]string{}
	for a, u := range n.urls {
		if a != r.w.Identities[0].Signer.Address() {
			urls[a] = u
		}
	}
	n.urls = urls
	r.sign(burnItem(f), 0)
	n.collect()
	must(t, n.p.PostStep(ctx))
	if r.postsBy(0) != 1 {
		t.Fatalf("%d posts", r.postsBy(0))
	}
}
