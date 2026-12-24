package pipeline_test

// The Payees of a member that left Rewards' copy before they could be relayed: Rewards refuses them as long as it is
// no member (`not relayer`), and each try would cost a fee.

import (
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
)

func TestPayeesOfANonMemberAreNotRelayed(t *testing.T) {
	const epoch = 7 * 24 * time.Hour
	r := newRig(t, 3, 1)
	n := r.nodes[0]
	left := r.w.Identities[3].NodeWallet // in no copy
	r.w.Advance(epoch + time.Hour)
	f, err := cert.NewPayees(0, left, nil)
	must(t, err)
	r.sign(pipeline.Item{Fact: f, NotBefore: r.w.NowMs() - time.Hour.Milliseconds()}, 0, 1, 2)
	n.collect()
	for range 4 {
		n.run()
		r.w.Advance(25 * time.Hour) // past every back-off
	}
	if got := r.relays(cert.Payees); got != 0 {
		t.Fatalf("%d relays that Rewards must refuse, each at a fee", got)
	}
	if n.alarm("relay-refused:Payees") {
		t.Fatal(n.p.Alarms())
	}
	if c := strings.Count(n.logs.String(), "not relayed: not a member of Rewards' copy"); c != 1 {
		t.Fatalf("%d notices:\n%s", c, n.logs.String())
	}
	// its epoch moves on: no alarm either, for nothing was missed
	r.w.Advance(epoch)
	n.run()
	if n.alarm(pipeline.AlarmEpochExpired) {
		t.Fatal(n.p.Alarms())
	}
}
