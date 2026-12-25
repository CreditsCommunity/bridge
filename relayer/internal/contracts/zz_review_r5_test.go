package contracts_test

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// Cert.many bounds the text by characters (Java's length), not bytes, and never reads the signatures of a skipped entry.
func TestReviewR5BatchBoundIsInCharacters(t *testing.T) {
	text := "7|a#" + strings.Repeat("s", 2*132) + "\n0|b#" + strings.Repeat("\u20ac", 62*132)
	if n := len([]rune(text)); n > 20_480 {
		t.Fatal("the contract refuses it", n)
	}
	row := callRow(credits.StateSuccess, "mintMany", credits.VString(text))
	if got := contracts.AppliedEntries(cert.TargetMint, row, "applied\ndone"); len(got) != 1 || got[0].ID != "7" {
		t.Fatalf("an applied mint is not seen: %d entries, text of %d bytes", len(got), len(text))
	}
}
