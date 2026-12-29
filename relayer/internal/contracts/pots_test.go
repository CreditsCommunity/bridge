package contracts

import (
	"os"
	"strings"
	"testing"
)

// The exact text Exchange's contract answers for a Payout that waits for a claim slot: read from its source, so that
// a change there fails here.
func TestBarePendingIsPotsText(t *testing.T) {
	src, err := os.ReadFile("../../../contracts/credits/src/exchange/Pots.java")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`return pend.containsKey(key) ? "pending" : "applied";`,
		`return pend.containsKey(epoch * MAX_PARTS + part) ? "pending" : "applied";`,
	} {
		if !strings.Contains(string(src), line) {
			t.Fatalf("Pots.java no longer holds %q", line)
		}
	}
	r, err := relayResult("pending")
	if err != nil || !r.Waiting() {
		t.Fatalf("relay: %+v %v", r, err)
	}
	d, err := certDone("pending")
	if err != nil || !d.Waiting() {
		t.Fatalf("getCertDone: %+v %v", d, err)
	}
}
