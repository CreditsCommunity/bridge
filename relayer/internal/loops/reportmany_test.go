package loops_test

// The witness reports of several mints go in one reportMany, up to 16 ids a call (spec 7.10 "Signatures sent").

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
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
