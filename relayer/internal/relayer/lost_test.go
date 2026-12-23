package relayer_test

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func TestStoreRolledBackByADaySignsNothingTwice(t *testing.T) {
	t.Parallel()
	g := three(t)
	first, _ := claimed(t, g)
	x := g.Nodes[0]
	x.r.Close()
	must(t, x.st.Close())
	old, err := os.ReadFile(x.storePath())
	must(t, err)
	g.W.Restart(x.i)
	x.open(t)
	x.start(t)
	d := g.W.Deposit(user(2), 100_000_000, 0)
	g.run(t, 8)
	second := g.burn(t)
	g.run(t, 12)
	mint, ok, err := x.st.Cert(cert.Mint, strconv.FormatUint(d, 10))
	must(t, err)
	var claims []store.Signed
	for _, id := range []uint64{first, second} {
		w, have, err := x.st.SignedWithdrawal(id)
		must(t, err)
		ok = ok && have
		claims = append(claims, w)
	}
	if !ok {
		t.Fatal("not signed before the rollback", x.r.Alarms())
	}
	before := files(t, x.tree())

	x.r.Close()
	must(t, x.st.Close())
	must(t, os.WriteFile(x.storePath(), old, 0o600))
	g.W.Restart(x.i)
	x.open(t)
	x.start(t)
	g.jump(t, 24*time.Hour)
	g.run(t, 8)
	if !x.alarm("store-lost") || x.alarm(loops.AlarmCertConflict) {
		t.Fatal(x.r.Alarms(), x.logs.String())
	}
	got, ok, err := x.st.Cert(cert.Mint, mint.Key)
	must(t, err)
	if !ok || got.Hash != mint.Hash || got.Sig != mint.Sig {
		t.Fatal("another Mint", ok)
	}
	for _, want := range claims {
		w, ok, err := x.st.SignedWithdrawal(want.ID)
		must(t, err)
		if !ok || w.ClaimHash != want.ClaimHash {
			t.Fatal("another claim", want.ID, ok)
		}
	}
	after := files(t, x.tree())
	for p, data := range before {
		if len(p) > 6 && (p[:6] == "certs/" || p[:6] == "claims") && p != "claims/index.json" && after[p] != data {
			t.Errorf("%s was signed again differently", p)
		}
	}
}

// hangs is a peer that never answers for a file.
type hangs struct {
	publish.PeerFetcher
	url   string
	asked *atomic.Int32
}

func (h hangs) Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error) {
	if base == h.url {
		h.asked.Add(1)
		<-ctx.Done()
		return publish.CertFile{}, ctx.Err()
	}
	return h.PeerFetcher.Cert(ctx, base, t, key)
}

func (h hangs) Claim(ctx context.Context, base string, id uint64) (publish.ClaimFile, error) {
	if base == h.url {
		h.asked.Add(1)
		<-ctx.Done()
		return publish.ClaimFile{}, ctx.Err()
	}
	return h.PeerFetcher.Claim(ctx, base, id)
}

func TestHostilePeerDelaysNeitherTheStartNorTheOtherSubjects(t *testing.T) {
	t.Parallel()
	g := three(t)
	x := g.Nodes[0]
	asked := new(atomic.Int32)
	x.change = func(d *relayer.Deps) { d.Peers = hangs{d.Peers, url(1), asked} }
	must(t, x.st.SetFlag(relayer.FlagStoreLost, true))
	x.restart(t)
	for i := range 6 {
		g.W.Deposit(user(byte(i+1)), 100_000_000, 0)
	}
	g.jump(t, 30*time.Second)
	must(t, x.r.Recover(ctx))
	if asked.Load() != 0 {
		t.Fatal("the start reads peers")
	}
	x.cycles(t, 2)
	if n := signedRecords(t, x); n < 6 {
		t.Fatal("signed", n, x.r.Alarms())
	}
}

// A store that is not empty and carries no mark, with its own URL down at the start: what the index lists is unknown,
// so nothing new is signed until it is read, and the reading is made again in the cycles.
func TestIndexNotReadYetIsAsTheMark(t *testing.T) {
	t.Parallel()
	g := three(t)
	claimed(t, g)
	x := g.Nodes[0]
	own := x.withOwn()
	own.down.Store(true)
	x.restart(t)
	d := g.W.Deposit(user(2), 100_000_000, 0)
	g.jump(t, 30*time.Second)
	x.cycles(t, 3)
	key := strconv.FormatUint(d, 10)
	if rec, ok, err := x.st.Cert(cert.Mint, key); err != nil || ok && rec.Sig != ([65]byte{}) {
		t.Fatal("signed with the index not read", err, x.r.Alarms())
	}
	own.down.Store(false)
	g.jump(t, time.Minute)
	x.cycles(t, 3)
	rec, ok, err := x.st.Cert(cert.Mint, key)
	must(t, err)
	if !ok || rec.Sig == ([65]byte{}) || x.alarm("store-lost") {
		t.Fatal("not signed once it answers", x.r.Alarms())
	}
}
