package sim

import "testing"

// A bare "pending" reads as the adapters read it: a Payout that waits for a claim slot.
func TestBarePendingAsTheAdapters(t *testing.T) {
	r, err := relayAnswer("pending")
	if err != nil || !r.Waiting() {
		t.Fatalf("%+v %v", r, err)
	}
	d, err := certDoneAnswer("pending")
	if err != nil || !d.Waiting() {
		t.Fatalf("%+v %v", d, err)
	}
	if r, err := relayAnswer("pending 5"); err != nil || r.Waiting() || r.PendingUntilMs != 5 {
		t.Fatalf("%+v %v", r, err)
	}
}
