package scenarios

import "testing"

// The node writes its failures and its flows from two streams: a flow of another call may come between a refusal and
// the line of the call that was refused.
func TestShortRefusalsOfAnInterleavedLog(t *testing.T) {
	const refused = "harness node: relay failed: java.lang.IllegalStateException: signature: below the threshold\n"
	log := refused + "flow w getReportDays 0 1104\nflow w relay:BondClear 1 432\n" +
		"flow w relay:BondClear 1 448\n" + refused +
		refused + refused + "flow w relay:BondClear 1 464\n"
	if n := shortRefusals([]byte(log)); n != 4 {
		t.Fatalf("%d refusals, want 4", n)
	}
}
