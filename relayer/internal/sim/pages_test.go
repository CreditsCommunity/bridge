package sim

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// The page getters of the model answer as its single getters do.
func TestPagesAnswerAsSingleReads(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	mint := w.Mint(0)
	for range 4 {
		w.Deposit([32]byte{1}, 10_000_000, 0)
	}
	w.Advance(3600e9)
	signed := w.Sign(w.MintFact(2), 0, 1) // the third deposit: the others stay unminted
	if err := mint.Mint(ctx, signed.Fact, signed.Sigs); err != nil {
		t.Fatalf("%v (%s)", err, w.LastRefusal())
	}
	page, err := mint.MintsFrom(ctx, 0, 100)
	if err != nil || len(page) != 3 {
		t.Fatal(len(page), err)
	}
	for i, r := range page {
		one, err := mint.MintRecord(ctx, uint64(i))
		if err != nil || r != one {
			t.Fatal(i, r, one, err)
		}
	}
	for _, c := range []struct {
		c    contracts.Common
		ty   cert.Type
		keys []string
	}{{mint, cert.Mint, []string{"0", "2", "3"}}, {w.Token(0), cert.MintOrder, []string{"2", "1"}}} {
		list, err := c.c.CertsDone(ctx, c.ty, c.keys)
		if err != nil || len(list) != len(c.keys) {
			t.Fatal(list, err)
		}
		for i, k := range c.keys {
			one, err := c.c.CertDone(ctx, c.ty, k)
			if err != nil || list[i] != one {
				t.Fatal(k, list[i], one, err)
			}
		}
	}
	if _, err := w.Exchange(0).CertsDone(ctx, cert.BandDay, []string{"1"}); err == nil {
		t.Fatal("BandDay has no page")
	}
}
