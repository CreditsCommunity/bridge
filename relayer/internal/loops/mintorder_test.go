package loops_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// minted is a cluster whose relayers saw one deposit of 100 and whose Mint has its order, at no depth yet.
func minted(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 30_000)
	c.finalize()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	c.mintDirect(t, 0, 0, 1)
	return c
}

func (e *env) orderStep(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.MintOrderStep(ctx, e.L))
}

func TestMintOrderSignedAsMintShowsIt(t *testing.T) {
	t.Parallel()
	c := minted(t)
	c.W.AdvanceCreditsBlocks(20)
	o, ok, err := c.W.Mint(0).Order(ctx, 0)
	must(t, err)
	if !ok || o.Net.String() != "97.951000" || o.Fee.String() != "0.051999" || o.Conversion.String() != "1.997001" {
		t.Fatalf("%+v", o)
	}
	c.run(t, 3)
	for _, e := range c.Envs {
		f, ok := e.signed(t, cert.MintOrder, 0)
		if !ok || f.FieldsText() != o.Fact().FieldsText() {
			t.Fatalf("%v", f.Fields)
		}
		if e.cursor(t, store.CurNextOrderToCertify) != 1 {
			t.Fatal("cursor")
		}
	}
	if !c.W.Credited(0) || len(c.W.Relays(cert.MintOrder)) != 1 {
		t.Fatalf("%+v", c.W.Relays(cert.MintOrder))
	}
}

func TestMintOrderWaitsForDepth(t *testing.T) {
	t.Parallel()
	c := minted(t)
	e := c.Envs[0]
	// the state is one block after the call
	c.W.AdvanceCreditsBlocks(10)
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); ok {
		t.Fatal("signed 9 blocks deep")
	}
	if _, _, _, ok, _ := e.Store.Record("orders", 0); ok {
		t.Fatal("archived before depth")
	}
	c.W.AdvanceCreditsBlocks(1)
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); !ok {
		t.Fatal("not signed 10 blocks deep")
	}
	_, _, final, ok, err := e.Store.Record("orders", 0)
	must(t, err)
	if !ok || !final {
		t.Fatal("not archived")
	}
}

func TestMintOrderNotSignedIfSumDiffers(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.W.Advance(2 * time.Second)
	c.W.Deposit(user(2), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	badVault(t, e, 0, "100000001")
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	c.mintDirect(t, 0, 1, 2)
	c.mintDirect(t, 1, 1, 2)
	c.W.AdvanceCreditsBlocks(20)
	e.orderStep(t)
	_, zero := e.signed(t, cert.MintOrder, 0)
	_, one := e.signed(t, cert.MintOrder, 1)
	if zero || !e.alarm("order-differs") || e.cursor(t, store.CurNextOrderToCertify) != 0 {
		t.Fatal(zero, e.L.Alarms)
	}
	if !one {
		t.Fatal("the order behind it is blocked")
	}
}

func TestMintOrdersAnyOrder(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.deposits(4)
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	for _, id := range []uint64{3, 1} {
		c.mintDirect(t, id, 0, 1)
	}
	c.W.AdvanceCreditsBlocks(20)
	for _, e := range c.Envs {
		e.orderStep(t)
	}
	c.pipe(t)
	if !c.W.Credited(3) || !c.W.Credited(1) || c.W.Credited(0) {
		t.Fatal("not credited out of order")
	}
	if !c.W.Minted(0) || !c.W.Minted(2) {
		t.Fatal("0 and 2 not minted by the pipeline")
	}
	c.run(t, 2)
	for id := range uint64(4) {
		if !c.W.Credited(id) {
			t.Fatal(id)
		}
	}
}

func TestMintOrderWaitsWhileTokenPaused(t *testing.T) {
	t.Parallel()
	c := minted(t)
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	c.W.AdvanceCreditsBlocks(20)
	c.run(t, 3)
	if _, ok := c.Envs[0].signed(t, cert.MintOrder, 0); !ok {
		t.Fatal("not signed while paused")
	}
	if len(c.W.Relays(cert.MintOrder)) != 0 {
		t.Fatalf("sent while paused: %+v", c.W.Relays(cert.MintOrder))
	}
	c.unpause(t)
	c.run(t, 2)
	if !c.W.Credited(0) {
		t.Fatal("not credited")
	}
}

func TestMintOrderBeyondWindowResentLowestFirst(t *testing.T) {
	t.Parallel()
	const n = 300
	c := newCluster(t, 3)
	must(t, c.W.Token(0).PauseCall(ctx, "test"))
	for range n {
		c.W.Deposit(user(1), 5*usd, 0)
	}
	c.jump(t, time.Hour)
	c.view(t, cert.VaultValues{NextDepositID: n}, c.W.Mint(0))
	c.run(t, 4)
	if !c.W.Minted(n-1) || c.W.Credited(0) {
		t.Fatal(c.W.Minted(n-1), c.W.Credited(0))
	}
	c.unpause(t)
	c.run(t, 5)
	for id := range uint64(n) {
		if !c.W.Credited(id) {
			t.Fatal("not credited", id)
		}
	}
	var applied []int
	for _, r := range c.W.Relays(cert.MintOrder) {
		if r.Outcome != "applied" {
			t.Fatalf("a paid refusal: %+v", r)
		}
		k, err := strconv.Atoi(r.Key)
		must(t, err)
		applied = append(applied, k)
	}
	if len(applied) != n || !slices.IsSorted(applied) {
		t.Fatal(len(applied), applied)
	}
}

// Mint keeps 1,024 orders: an older one is signed from the own archive.
func TestMintOrderEvictedSignedFromArchive(t *testing.T) {
	t.Parallel()
	c := minted(t)
	e := c.Envs[0]
	c.W.AdvanceCreditsBlocks(20)
	must(t, e.L.Refresh(ctx))
	must(t, loops.MintOrderStep(ctx, e.L)) // the watchdog fails: archived, not signed
	if _, ok := e.signed(t, cert.MintOrder, 0); ok {
		t.Fatal("signed while the watchdog fails")
	}
	if _, _, final, ok, _ := e.Store.Record("orders", 0); !ok || !final {
		t.Fatal("not archived")
	}
	for i := 1; i <= 1024; i++ {
		if i%200 == 1 {
			c.jump(t, time.Hour)
			c.view(t, cert.VaultValues{NextDepositID: uint64(i + 200)}, c.W.Mint(0))
		}
		c.W.Deposit(user(2), 5*usd, 0)
		c.mintDirect(t, uint64(i), 0, 1)
	}
	if _, ok, _ := c.W.Mint(0).Order(ctx, 0); ok {
		t.Fatal("not evicted")
	}
	c.jump(t, time.Minute)
	e.orderStep(t)
	f, ok := e.signed(t, cert.MintOrder, 0)
	if !ok || f.Fields[2] != "97951000" {
		t.Fatal("not signed from the archive", e.L.Alarms)
	}
}

func TestMintOrderAfterBlockCreditedInFull(t *testing.T) {
	t.Parallel()
	c := minted(t)
	p, err := c.W.Gov(0).Propose(ctx, "block", "", "")
	must(t, err)
	for i := range 3 {
		_, err := c.W.Gov(i).Vote(ctx, p, true)
		must(t, err)
	}
	c.jump(t, 14*24*time.Hour+time.Hour)
	_, err = c.W.Gov(0).Execute(ctx, p)
	must(t, err)
	d, _, err := c.W.Gov(0).Decision(ctx, p)
	must(t, err)
	_, err = c.W.Token(0).Relay(ctx, c.W.Sign(d.Fact(), 0, 1))
	must(t, err)
	c.run(t, 3)
	got, err := c.W.Token(0).BalanceOf(ctx, user(1))
	must(t, err)
	if !c.W.Credited(0) || got != 100*usd {
		t.Fatal(c.W.Credited(0), got)
	}
}

// Depth counts from the successful mint call, not from an earlier failed one.
func TestMintOrderDepthFromSuccessfulCall(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	s := c.W.Sign(c.W.MintFact(0), 0)
	if err := c.W.Mint(0).Mint(ctx, s.Fact, s.Sigs); err == nil {
		t.Fatal("one signature minted")
	}
	c.W.AdvanceCreditsBlocks(20)
	c.mintDirect(t, 0, 0, 1)
	c.W.AdvanceCreditsBlocks(10)
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); ok {
		t.Fatal("signed at the failed call's depth")
	}
	c.W.AdvanceCreditsBlocks(1)
	e.orderStep(t)
	if _, ok := e.signed(t, cert.MintOrder, 0); !ok {
		t.Fatal("not signed")
	}
}
