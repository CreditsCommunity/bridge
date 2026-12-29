package loops_test

// The witness reports of several mints go in one reportMany, up to 16 ids a call (spec 7.10 "Signatures sent").

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func (c *cluster) calls(method string, identity int) (n int) {
	for call, x := range c.W.Calls(0, c.W.NowMs()+1)[identity] {
		if call.Contract == cert.TargetMint.String() && call.Method == method {
			n += x
		}
	}
	return n
}

func TestReportsGoTogether(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	for range 18 {
		c.W.Deposit(user(1), 100*usd, 0)
	}
	c.finalize()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	for id := range uint64(18) {
		c.mintDirect(t, id, 0, 1)
	}
	c.jump(t, 3*time.Minute)
	e := c.Envs[2]
	report(t, e)
	report(t, e)
	if many, one := c.calls("reportMany", 2), c.calls("reportMintSigs", 2); many != 2 || one != 0 {
		t.Fatal(many, one)
	}
	for id := range uint64(18) {
		rec, err := c.W.Mint(0).MintRecord(ctx, id)
		must(t, err)
		if rec.Mask != 7 {
			t.Fatal(id, rec.Mask)
		}
	}
}

// failingMany answers reportMany with err without sending.
type failingMany struct {
	mintAdapter
	err error
}

func (f failingMany) ReportMany(context.Context, []cert.Signed) ([]contracts.EntryAnswer, error) {
	return nil, f.err
}

// A call of several reports that Mint refuses goes again one report at a time; one that never left is sent again in the
// next cycle.
func TestReportManyFails(t *testing.T) {
	t.Parallel()
	for _, refused := range []bool{true, false} {
		c := newCluster(t, 3)
		for range 3 {
			c.W.Deposit(user(1), 100*usd, 0)
		}
		c.finalize()
		for _, e := range c.Envs {
			e.refresh(t)
			must(t, loops.DepositStep(ctx, e.L))
		}
		for id := range uint64(3) {
			c.mintDirect(t, id, 0, 1)
		}
		c.jump(t, 3*time.Minute)
		e := c.Envs[2]
		mint := e.L.Ten.Mint
		failure := error(&contracts.CallError{Prefix: "cap", Message: "cap: amount"})
		if !refused {
			failure = errors.New("connection refused")
		}
		e.L.Ten.Mint = failingMany{mint, failure}
		e.refresh(t)
		err := loops.ReportMintStep(ctx, e.L)
		if refused {
			must(t, err)
			if n := c.calls("reportMintSigs", 2); n != 3 {
				t.Fatal("one at a time", n)
			}
			continue
		}
		if err == nil || c.calls("reportMintSigs", 2) != 0 {
			t.Fatal(err)
		}
		e.L.Ten.Mint = mint
		report(t, e)
		if n := c.calls("reportMany", 2); n != 1 {
			t.Fatal("not sent again", n)
		}
	}
}

// The witness reports of several differing mints go in one call, and each entry keeps what Mint answered.
func TestWitnessReportsGoTogether(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	c.forge(t, 0, 0, 1)
	c.forge(t, 1, 0, 1)
	e := c.Envs[2]
	must(t, witness(t, e, true))
	if many, one := c.calls("reportMany", 2), c.calls("reportMintSigs", 2); many != 1 || one != 0 {
		t.Fatal(many, one)
	}
	open, err := e.L.OpenMints()
	must(t, err)
	if len(open) != 2 || !open[0].Accepted || !open[1].Accepted || open[0].AcceptedSeq == 0 {
		t.Fatalf("%+v", open)
	}
	c.jump(t, time.Hour)
	must(t, witness(t, e, true))
	if many, one := c.calls("reportMany", 2), c.calls("reportMintSigs", 2); many != 1 || one != 0 {
		t.Fatal("accepted and sent again", many, one)
	}
}
