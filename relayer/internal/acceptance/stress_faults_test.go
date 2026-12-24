//go:build faults && acceptance

// Faults the stress tests found, each as a test that fails until it is fixed. STRESS_FAULTS=1 runs them.
package acceptance_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

func knownFault(t *testing.T) {
	if os.Getenv("STRESS_FAULTS") == "" {
		t.Skip("a fault not fixed yet: STRESS_FAULTS=1 runs it")
	}
}

// S2-1: a relayer that lost its database takes its published Payees back without the time before which Rewards refuses
// them (recover.go, takeCert: no NotBefore), and relays them at once, each a paid refusal, again and again until the epoch ends.
func TestStressLostStoreRelaysPayeesTooEarly(t *testing.T) {
	knownFault(t)
	c := newCluster(t, options{})
	c.donors()
	c.until("the lists of the epoch signed", 30, func() bool {
		list, err := c.N[0].st.CertsAfter(0, 1000)
		must(t, err)
		return slices.ContainsFunc(list, func(r store.SeqCert) bool { return r.Type == cert.Payees })
	})
	c.run(3)
	x := c.N[0]
	x.stop()
	must(t, os.RemoveAll(filepath.Join(x.dir, "db")))
	x.start()
	c.run(200)
	n := 0
	for _, r := range c.W.Relays(cert.Payees) {
		if strings.Contains(r.Outcome, "only the last ended epoch") {
			n++
		}
	}
	if n > 0 {
		t.Fatalf("%d relays of the running epoch's lists, all refused and paid, in %d rounds", n, 200)
	}
}

// S2-2: Gov takes a minDeposit of 1 USDC, the vault applies it from 1, and Mint refuses it below 2 for ever: every relayer
// pays for the refusals and shows decision-undelivered. The operator is told nothing when he prepares it.
func TestStressMinDepositBelowMintsRangeWarns(t *testing.T) {
	knownFault(t)
	c := newCluster(t, options{})
	c.run(5)
	p, err := control.NewService(c.N[0].r, control.Options{}).Prepare(ctx,
		control.Op{Kind: "propose", ProposalKind: "minDeposit", Value: "1"})
	if err != nil {
		return // refused: as good as a warning
	}
	if len(p.Warnings) == 0 {
		t.Fatalf("a minDeposit Mint never takes is prepared without a warning: %+v", p)
	}
}

// S2-4: a relayer that did not sign the genesis never gets it from a peer: Refresh reads its hash into Refresh's Env, and
// GenesisStep, which asks the peers, runs in an Env of its own, where the hash stays zero. So a new member, or one that
// lost its disk, never has T0: it signs no BandDay and nothing of the rewards (Participation, Payees, Close, Payout),
// without a word in its log. When the members that signed the genesis are no majority, the bridge has no band and pays
// nobody. With the file put in place by hand, the same relayers sign.
func TestStressGenesisNeverFetchedFromPeers(t *testing.T) {
	knownFault(t)
	for _, byHand := range []bool{true, false} {
		t.Run(fmt.Sprintf("file put by hand %v", byHand), func(t *testing.T) {
			c := newCluster(t, options{})
			c.backed()
			c.run(10)
			c.noGenesisFile = true // a new store is not signed into again
			for i, x := range c.N[:4] {
				x.stop()
				must(t, os.RemoveAll(filepath.Join(x.dir, "db")))
				must(t, os.RemoveAll(filepath.Join(x.dir, "pub")))
				x.start()
				if byHand {
					c.genesisFile(i)
					x.stop() // the file is looked for once in a process
					x.start()
				}
				c.run(12)
			}
			c.jump(24 * time.Hour)
			c.run(60)
			day := strconv.FormatInt(c.W.NowMs()/86_400_000, 10)
			for i, x := range c.N {
				if _, signed, err := x.st.Cert(cert.BandDay, day); err != nil || !signed {
					t.Errorf("relayer %d did not sign the band of day %s (%v); alarms %v, log %q", i, day, err, x.r.Alarms(), x.logs.tail(5))
				}
			}
			if !slices.ContainsFunc(c.W.Relays(cert.BandDay), func(r sim.RelayCall) bool { return r.Key == day && r.Outcome == "applied" }) {
				t.Errorf("no band of day %s, with 3 of 7 members serving the genesis", day)
			}
		})
	}
}
