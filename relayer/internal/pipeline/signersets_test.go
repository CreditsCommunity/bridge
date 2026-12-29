package pipeline_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// A full queue never keeps out a signer set: nothing else can be applied by a copy behind until it is there.
func TestSignerSetSignedWhenTheQueueIsFull(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	n := r.nodes[0]
	facts := r.burns(2)
	n.p.SetQueueLimit(1)
	must(t, n.p.Sign(ctx, burnItem(facts[0])))
	if err := n.p.Sign(ctx, burnItem(facts[1])); !errors.Is(err, pipeline.ErrQueueFull) {
		t.Fatal(err)
	}
	must(t, n.p.Sign(ctx, pipeline.Item{Fact: r.w.SignerSetFact(1, seq(3), true)}))
	if got := n.p.Pending(); len(got) != 2 || got[1].Type != cert.SignerSet {
		t.Fatalf("%+v", got)
	}
}

// Signatures counts what is held for a queued certificate, against the members asked about.
func TestSignaturesHeldForMembers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	set := r.w.SignerSetFact(1, seq(3), true)
	rec, _, err := r.w.Registry(0).SignerSetRecord(ctx, 0)
	must(t, err)
	all := rec.Members
	n := r.nodes[0]
	if n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), all) != 0 {
		t.Fatal("not queued")
	}
	for _, x := range r.nodes[:2] {
		must(t, x.p.Sign(ctx, pipeline.Item{Fact: set}))
	}
	if n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), all) != 1 {
		t.Fatal("own")
	}
	must(t, n.p.Collect(ctx))
	if n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), all) != 2 || n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), all[2:]) > 1 ||
		n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), nil) != 0 {
		t.Fatal(n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(3)), all))
	}
	if n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(2)), all) != 0 {
		t.Fatal("counted for another fact")
	}
}

// extraSet is set 1 of relayers 0 to 3 with identities that are in no copy as extra members, and all of them.
func (r *rig) extraSet(spares ...int) (pipeline.Item, []cert.Member) {
	var all []cert.Member
	it := pipeline.Item{Fact: r.w.SignerSetFact(1, seq(4), true)}
	for i, id := range r.w.Identities {
		m := cert.Member{Signer: id.Signer.Address(), NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address()}
		all = append(all, m)
		if slices.Contains(spares, i) {
			it.Extra = append(it.Extra, m)
		}
	}
	return it, all
}

// With extra members, every member of the copy and of the list is asked until it has signed: the copy's majority does
// not end the collection. A target still gets only signatures of its own members, just enough of them.
func TestExtraMembersAreAskedUntilTheySign(t *testing.T) {
	t.Parallel()
	r := newRig(t, 4, 1)
	it, all := r.extraSet(4)
	n := r.nodes[0]
	var sent [][65]byte
	n.hook = func(ten contracts.Ten) contracts.Ten {
		inner := ten.Token
		ten.Token = tokenHook{inner, hooks{relay: func(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
			sent = s.Sigs
			return inner.Relay(ctx, s)
		}}}
		return ten
	}
	n.build()
	r.sign(it, 0, 1, 2)
	n.collect()
	if got := n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(4)), all); got != 3 {
		t.Fatal(got)
	}
	r.sign(it, 3, 4)
	n.collect()
	if got := n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(4)), all); got != 5 {
		t.Fatal(got)
	}
	n.run()
	digest := cert.Digest(r.w.ChainID(), it.Fact, r.w.Bridge(), r.w.VaultAddress())
	if len(sent) != 3 {
		t.Fatal(len(sent))
	}
	for _, sig := range sent {
		if a, err := eip712.Recover(digest, sig); err != nil || a == it.Extra[0].Signer {
			t.Fatal(a, err)
		}
	}
}

// Extra members given for a certificate already queued are asked too.
func TestExtraMembersOfAQueuedCertificate(t *testing.T) {
	t.Parallel()
	r := newRig(t, 4, 1)
	it, all := r.extraSet(4)
	plain := it
	plain.Extra = nil
	n := r.nodes[0]
	r.sign(plain, 0, 1, 2)
	n.collect()
	r.sign(it, 0, 4)
	n.collect()
	if got := n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(4)), all); got != 4 {
		t.Fatal(got)
	}
}

// hostilePeers hangs for one relayer and serves another's signature of something else.
type hostilePeers struct {
	publish.PeerFetcher
	hang, lie string
}

func (h hostilePeers) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	switch base {
	case h.hang:
		<-ctx.Done()
		return publish.CertFile{}, ctx.Err()
	case h.lie:
		return publish.CertFile{Signature: "0x" + strings.Repeat("11", 64) + "1b"}, nil
	}
	return h.PeerFetcher.Cert(ctx, base, t, key)
}

// A hostile extra member pushes nobody out and costs no more than one peer's budget.
func TestHostileExtraMember(t *testing.T) {
	t.Parallel()
	r := newRig(t, 4, 2)
	it, all := r.extraSet(4, 5)
	n := r.nodes[0]
	n.peers = hostilePeers{n.peers, url(4), url(5)}
	n.build()
	n.p.SetPeerBudget(200 * time.Millisecond)
	r.sign(it, 0, 1, 2, 3)
	start := time.Now()
	n.collect()
	n.collect()
	if got := n.p.Signatures(cert.SignerSet, "1", hashOf(r, seq(4)), all); got != 4 || time.Since(start) > 3*time.Second {
		t.Fatal(got, time.Since(start))
	}
}

// A list of extra members is no longer than a signer set.
func TestTooManyExtraMembers(t *testing.T) {
	t.Parallel()
	r := newRig(t, 3, 0)
	it := pipeline.Item{Fact: r.w.SignerSetFact(1, seq(3), true), Extra: make([]cert.Member, 65)}
	if err := r.nodes[0].p.Sign(ctx, it); err == nil {
		t.Fatal("taken")
	}
}

// hashOf is the struct hash of set 1 of the identities ids.
func hashOf(r *rig, ids []int) [32]byte {
	return r.w.SignerSetFact(1, ids, true).StructHash(r.w.Bridge())
}
