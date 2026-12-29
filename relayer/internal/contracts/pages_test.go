package contracts

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

func TestCertsDone(t *testing.T) {
	ctx := context.Background()
	h, n := newStub(t)
	token := NewToken(n, signer, address0, maxFee())
	exchange := NewExchange(n, signer, address0, maxFee())
	answerGetter(h, "none\napplied\npending\nlate\nreceived\nstale\npending 123")
	keys := []string{"0", "1", "2", "3", "4", "5", "6"}
	got, err := token.CertsDone(ctx, cert.MintOrder, keys)
	want := []CertDone{{State: "none"}, {State: "applied"}, {State: "pending"}, {State: "late"}, {State: "received"},
		{State: "stale"}, {State: "pending", UntilMs: 123}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	wantParams(t, h.lastRead(t), "getCertsDone", str("MintOrder"), str("0,1,2,3,4,5,6"))

	// a line too few, a line too many, an unknown or empty word: an error for all of them, never "none"
	for _, bad := range []string{"", "none", "none\nnone\nnone", "none\n", "\nnone", "none\nwhat", "none\napplied ",
		"applied\npending x", "none\nnone\n"} {
		answerGetter(h, bad)
		if got, err := token.CertsDone(ctx, cert.MintOrder, []string{"1", "2"}); !errors.Is(err, ErrAnswer) || got != nil {
			t.Fatalf("%q: %v %v", bad, got, err)
		}
	}

	// refused before the call
	before := h.allReads()
	many := make([]string, 101)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	for _, bad := range [][]string{nil, {}, many, {"1", ""}, {"1,2"}, {"1\n2"}} {
		if _, err := token.CertsDone(ctx, cert.MintOrder, bad); err == nil {
			t.Fatal("asked", len(bad), bad)
		}
	}
	if _, err := exchange.CertsDone(ctx, cert.BandDay, []string{"1"}); err == nil {
		t.Fatal("BandDay asked")
	}
	for name, c := range map[string]Common{"bonds": NewBonds(n, signer, address0, maxFee()),
		"registry": NewRegistry(n, signer, address0, maxFee())} {
		if _, err := c.CertsDone(ctx, cert.Decision, []string{"1"}); err == nil {
			t.Fatal(name, "has no getCertsDone")
		}
	}
	if h.allReads() != before {
		t.Fatal("a call was made")
	}
	answerGetter(h, strings.Repeat("applied\n", 99)+"applied")
	if got, err := token.CertsDone(ctx, cert.MintOrder, many[:100]); err != nil || len(got) != 100 {
		t.Fatal(len(got), err)
	}
}

func TestMintsFrom(t *testing.T) {
	ctx := context.Background()
	h, n := newStub(t)
	mint := NewMint(n, signer, address0, maxFee())
	// 5 is minted, 6 is not (a gap), 7 is minted and evicted
	line5 := "5|1|" + hw(2) + "|3|4||"
	line6 := "6|0|||0||"
	line7 := "7|2|||0||"
	answerGetter(h, line5+"\n"+line6+"\n"+line7)
	got, err := mint.MintsFrom(ctx, 5, 100) // shorter than asked: nothing from 8 on is minted
	want := []MintRecord{{ID: 5, Status: 1, Hash: kw(2), Mask: 3, TimeMs: 4}, {ID: 6}, {ID: 7, Status: 2}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	wantParams(t, h.lastRead(t), "getMintsFrom", num(5), credits.VInt(100))
	answerGetter(h, "")
	if got, err := mint.MintsFrom(ctx, 5, 100); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, bad := range []string{
		line6,                       // does not start at the id asked
		line5 + "\n" + line7,        // an id left out
		line5 + "\n" + line5,        // twice
		line5 + "\n" + line6 + "\n", // a broken tail
		"5|1|||0||",                 // a minted id with no hash
		"5|3|||0||",
	} {
		answerGetter(h, bad)
		if got, err := mint.MintsFrom(ctx, 5, 100); !errors.Is(err, ErrAnswer) || got != nil {
			t.Fatalf("%q: %v %v", bad, got, err)
		}
	}
	answerGetter(h, line5+"\n"+line6+"\n"+line7)
	if _, err := mint.MintsFrom(ctx, 5, 2); !errors.Is(err, ErrAnswer) {
		t.Fatal("more than asked:", err)
	}
	for _, n := range []int{0, 101, -1} {
		if _, err := mint.MintsFrom(ctx, 5, n); err == nil {
			t.Fatal(n, "asked")
		}
	}
}

func (s *stub) allReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.read)
}
