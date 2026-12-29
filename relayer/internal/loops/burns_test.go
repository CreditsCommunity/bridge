package loops_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var evmUser = common.HexToAddress("0x2222222222222222222222222222222222222222")

// claimPeers is clusterPeers that serves claim files too.
type claimPeers struct{ clusterPeers }

func (p claimPeers) Claim(_ context.Context, base string, n uint64) (publish.ClaimFile, error) {
	i, err := strconv.Atoi(base)
	if err != nil {
		return publish.ClaimFile{}, publish.ErrBadURL
	}
	f, ok, err := p.c.Envs[i].Pub.GetClaim(n)
	if err != nil || !ok {
		return publish.ClaimFile{}, publish.ErrPeerNotFound
	}
	return f, nil
}

// wcluster is a cluster whose relayers also run the withdrawal steps.
type wcluster struct {
	*cluster
	arch []*archive.Archive
}

// outside is what newCluster does not set: the chain id, the archive, the peers' claims and URLs.
func (c *wcluster) wire(e *env) *archive.Archive {
	a := archive.New(e.Store, e.Pub, e.Peers, func() contracts.Ten { return e.Ten },
		archive.Options{Chain: c.W.Chain(), Bridge: c.W.Bridge()})
	e.L.Records = a
	e.L.Cfg.Polygon.ChainID = c.W.ChainID()
	e.L.Peers = claimPeers{clusterPeers{c: c.cluster}}
	urls := e.urls
	e.L.MemberURLs = func() map[common.Address]string { return urls }
	return a
}

// newWithdrawals is n relayers and a user with amount csUSDC on Token.
func newWithdrawals(t *testing.T, n int, amount units.CsUSDC) *wcluster {
	t.Helper()
	c := &wcluster{cluster: newCluster(t, n)}
	for _, e := range c.Envs {
		c.arch = append(c.arch, c.wire(e))
	}
	c.W.Deposit(user(1), amount, 0)
	c.finalize()
	c.run(t, 4)
	if got, err := c.W.Token(0).BalanceOf(ctx, user(1)); err != nil || got == 0 {
		t.Fatalf("not funded: %v %v", got, err)
	}
	return c
}

func (c *wcluster) burn(t *testing.T, amount units.CsUSDC) uint64 {
	t.Helper()
	id, err := c.W.BurnForEvm(user(1), amount, evmUser)
	if err != nil {
		t.Fatalf("burn: %v (%s)", err, c.W.LastRefusal())
	}
	return id
}

// archive is one Step of every relayer's archive, on a fresh view.
func (c *wcluster) archive(t *testing.T) {
	t.Helper()
	for i, e := range c.Envs {
		e.refresh(t)
		must(t, c.arch[i].Step(ctx, e.L.Health))
	}
}

// deep archives the records, lets them get 10 blocks deep and archives them as final.
func (c *wcluster) deep(t *testing.T) {
	t.Helper()
	c.archive(t)
	c.W.AdvanceCreditsBlocks(10)
	c.archive(t)
}

func (c *wcluster) burnStep(t *testing.T) {
	t.Helper()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.BurnStep(ctx, e.L))
	}
}

func (c *wcluster) next(t *testing.T) uint64 {
	t.Helper()
	n, err := c.W.Custody(0).NextWithdrawalID(ctx)
	must(t, err)
	return n
}

// sameAsToken checks that Custody's record is Token's request.
func (c *wcluster) sameAsToken(t *testing.T, id uint64) {
	t.Helper()
	w, ok := c.W.Record(id)
	b, found, err := c.W.Token(0).Burn(ctx, id)
	must(t, err)
	if !ok || !found || w.To != b.To || w.Amount != b.Amount || w.From != b.From || w.Kind != b.Kind {
		t.Fatalf("record %d: %+v, request %+v", id, w, b)
	}
}

func TestBurnCertifiedInOrderEveryState(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 2000*usd)
	for range 4 {
		c.burn(t, 10*usd)
	}
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	c.deep(t)
	for _, e := range c.Envs {
		e.refresh(t)
		e.L.WatchdogOK = false
		if e.L.View.TokenPause.Kind != 1 {
			t.Fatalf("pause %+v", e.L.View.TokenPause)
		}
		must(t, loops.BurnStep(ctx, e.L))
		if got := e.cursor(t, "nextBurnToCertify"); got != 4 {
			t.Fatalf("cursor %d", got)
		}
	}
	c.pipe(t)
	if c.next(t) != 4 {
		t.Fatalf("next %d: %+v", c.next(t), c.W.Relays(cert.Burn))
	}
	var applied []string
	for _, r := range c.W.Relays(cert.Burn) {
		if r.Outcome == "applied" {
			applied = append(applied, r.Key)
		}
	}
	if len(applied) != 4 {
		t.Fatalf("%+v", c.W.Relays(cert.Burn))
	}
	for id := range uint64(4) {
		if applied[id] != strconv.FormatUint(id, 10) {
			t.Fatalf("order %v", applied)
		}
		c.sameAsToken(t, id)
	}
}

func TestBurnWaitsForDepth(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	id := c.burn(t, 10*usd)
	e := c.Envs[0]
	check := func(want bool) {
		t.Helper()
		c.archive(t)
		e.refresh(t)
		must(t, loops.BurnStep(ctx, e.L))
		if _, ok := e.signed(t, cert.Burn, id); ok != want {
			t.Fatalf("signed %v", ok)
		}
	}
	check(false)
	c.W.AdvanceCreditsBlocks(9)
	check(false)
	c.W.AdvanceCreditsBlocks(1)
	check(true)
}

func TestBurnStrictFromCustodyNext(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	for range 4 {
		c.burn(t, 10*usd)
	}
	for id := range uint64(2) {
		b, _, err := c.W.Token(0).Burn(ctx, id)
		must(t, err)
		_, err = c.W.Custody(0).Relay(ctx, c.W.Sign(b.Fact(), 0, 1))
		must(t, err)
	}
	c.deep(t)
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	for id := range uint64(4) {
		if _, ok := e.signed(t, cert.Burn, id); ok != (id >= 2) {
			t.Fatalf("burn %d signed %v", id, ok)
		}
	}
	var keys []string
	for _, p := range e.Pipe.Pending() {
		if p.Type == cert.Burn {
			keys = append(keys, p.Key)
		}
	}
	if len(keys) != 2 || keys[0] != "2" || keys[1] != "3" {
		t.Fatalf("queued %v", keys)
	}
}

// A final archived record that Token now shows otherwise is not signed.
func TestBurnNotSignedWhenTokenShowsAnother(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 3, 100*usd)
	id := c.burn(t, 10*usd)
	c.deep(t)
	e := c.Envs[0]
	e.L.Ten.Token = otherToken{e.L.Ten.Token, map[uint64]func(*contracts.BurnRecord){
		id: func(b *contracts.BurnRecord) { b.To = common.Address{19: 9} }}}
	e.refresh(t)
	must(t, loops.BurnStep(ctx, e.L))
	if _, ok := e.signed(t, cert.Burn, id); ok || !e.alarm("burn-record-differs") || e.cursor(t, "nextBurnToCertify") != 0 {
		t.Fatalf("%v", e.L.Alarms)
	}
}

// otherToken shows other data for some burn requests.
type otherToken struct {
	contracts.Token
	change map[uint64]func(*contracts.BurnRecord)
}

func (o otherToken) Burn(ctx context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	b, ok, err := o.Token.Burn(ctx, id)
	if f := o.change[id]; f != nil && ok {
		f(&b)
	}
	return b, ok, err
}
