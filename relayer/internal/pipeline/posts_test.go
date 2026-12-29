package pipeline_test

import (
	"context"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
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

// Anybody may post any type name. A post of an unknown type, or of a known type with a key no queued certificate has,
// is skipped: nothing is kept of it and it takes nothing from the honest posts, from a stranger or from a member.
func TestUnknownTypeAndForeignKeyPostsAreSkipped(t *testing.T) {
	r := newRig(t, 5, 1)
	f := r.burns(1)[0]
	n := r.nodes[0]
	for _, j := range []int{1, 2, 3, 4} {
		r.cut[[2]int{0, j}] = true
	}
	r.sign(burnItem(f), 0)
	for _, i := range []int{1, 2} {
		r.post(i, cert.Burn, "0", r.w.Sign(f, i).Sigs[0])
	}
	// a good signature of member 3 counts under its own type and key only
	good := r.w.Sign(f, 3).Sigs[0]
	must(t, r.w.PostRaw(3, "Nonsense", "0", good))
	must(t, r.w.PostRaw(3, "Burnx", "0", good))
	for _, from := range []int{5, 4} { // a stranger and a member
		for i := range 300 {
			k := strconv.Itoa(1000 + i)
			must(t, r.w.PostRaw(from, "Nonsense", k, good))
			must(t, r.w.PostRaw(from, "Burn", "not-a-key-"+k, good))
		}
	}
	must(t, r.w.PostRaw(5, "Burn", "999", good)) // a key of the right form, of a stranger
	r.w.AdvanceCreditsBlocks(1)
	n.collect()
	n.collect()
	if got := n.p.CachedPosts(); got != 0 {
		t.Fatalf("%d cached", got)
	}
	if p := n.p.Pending(); len(p) != 1 || p[0].Targets[0].Signers != 3 {
		t.Fatalf("%+v", p)
	}
	n.run()
	if _, ok := r.w.Record(0); !ok {
		t.Fatal("not submitted")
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

// postRegistry loses the answer of the first `lose` posts; with land the post reaches the chain all the same.
type postRegistry struct {
	contracts.Registry
	lose  int
	land  bool
	calls *int
}

func (p postRegistry) Post(ctx context.Context, t cert.Type, key string, sig [65]byte) error {
	*p.calls++
	if *p.calls > p.lose {
		return p.Registry.Post(ctx, t, key, sig)
	}
	if p.land {
		if err := p.Registry.Post(ctx, t, key, sig); err != nil {
			return err
		}
	}
	return credits.ErrOutcomeUnknown
}

// postRig is a relayer that cannot reach a member, with a certificate to post and a Registry that loses posts.
func postRig(t *testing.T, lose int, land bool) (*rig, *int, func(time.Duration)) {
	t.Helper()
	r := newRig(t, 5, 0)
	f := r.burns(1)[0]
	n := r.nodes[0]
	calls := new(int)
	n.hook = func(ten contracts.Ten) contracts.Ten {
		ten.Registry = postRegistry{ten.Registry, lose, land, calls}
		return ten
	}
	n.build()
	r.cut[[2]int{0, 1}] = true
	r.sign(burnItem(f), 0)
	// step is a cycle after d
	step := func(d time.Duration) {
		t.Helper()
		r.w.Advance(d)
		n.collect()
		_ = n.p.PostStep(ctx) // a lost post is an error of the step
	}
	step(0)
	step(2 * time.Minute)
	if *calls != 1 {
		t.Fatalf("%d posts", *calls)
	}
	return r, calls, step
}

func TestLostPostIsSentAgain(t *testing.T) {
	r, calls, step := postRig(t, 1, false)
	step(5 * time.Minute)
	if *calls != 1 {
		t.Fatalf("again too soon: %d", *calls)
	}
	step(5 * time.Minute)
	if *calls != 2 || r.posts() != 1 {
		t.Fatalf("%d calls, %d posts", *calls, r.posts())
	}
	for range 6 {
		step(time.Hour)
	}
	if *calls != 2 {
		t.Fatalf("posted again after it landed: %d", *calls)
	}
}

func TestLandedPostIsNotRepeated(t *testing.T) {
	r, calls, step := postRig(t, 1, true)
	for range 6 {
		step(time.Hour)
	}
	if *calls != 1 || r.posts() != 1 {
		t.Fatalf("%d calls, %d posts", *calls, r.posts())
	}
}

func TestPostRepeatsAreBounded(t *testing.T) {
	r, calls, step := postRig(t, 1000, false)
	for range 12 {
		step(time.Hour)
	}
	if *calls != 3 {
		t.Fatalf("%d calls", *calls)
	}
	// the count survives a restart
	n := r.nodes[0]
	n.open()
	must(t, n.p.Restore(ctx))
	for range 6 {
		step(time.Hour)
	}
	if *calls != 3 {
		t.Fatalf("after a restart: %d calls", *calls)
	}
}
