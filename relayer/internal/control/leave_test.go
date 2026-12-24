package control_test

// A leave must not throw away the share of an epoch the member served in full: Rewards splits the pot among the members
// of its copy at the close.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

const week = 7 * 24 * time.Hour

// accountingRewards is Rewards whose getAccounting can be made to show a closed epoch, or to fail.
type accountingRewards struct {
	contracts.Rewards
	closed, down *atomic.Bool
}

func (a accountingRewards) Accounting(ctx context.Context, epoch uint64) (contracts.Accounting, error) {
	if a.down.Load() {
		return contracts.Accounting{}, errors.New("node unreachable")
	}
	v, err := a.Rewards.Accounting(ctx, epoch)
	v.Closed = v.Closed || a.closed.Load()
	return v, err
}

type leaveRig struct {
	*rig
	closed, down atomic.Bool
}

func newLeaveRig(t *testing.T) *leaveRig {
	g := &leaveRig{}
	g.rig = newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3, func(x *node) {
		x.ten = func(ten contracts.Ten) contracts.Ten {
			ten.Rewards = accountingRewards{ten.Rewards, &g.closed, &g.down}
			return ten
		}
	})
	publishGenesis(t, g.rig)
	g.run(t, 2)
	return g
}

// publishGenesis gives every node the file of the world's genesis, from which a relayer knows t0, signed by another
// member.
func publishGenesis(t *testing.T, g *rig) {
	t.Helper()
	f, bridge := g.W.GenesisFact(), g.W.Bridge()
	hash := f.StructHash(bridge)
	for i, x := range g.Nodes {
		id := g.W.Identities[(i+1)%len(g.Nodes)]
		sig, err := id.Signer.SignDigest(cert.Digest(g.W.ChainID(), f, bridge, g.W.VaultAddress()))
		must(t, err)
		must(t, x.pub.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
			Fields: f.FieldsText(), Payload: f.Payload, Signer: id.Signer.Address().Hex(),
			Signature: hexutil.Encode(sig[:])}))
	}
}

// later moves the clock and lets the first relayer read it.
func (g *leaveRig) later(t *testing.T, d time.Duration) {
	t.Helper()
	g.jump(t, d)
	must(t, g.Nodes[0].r.Cycle(ctx))
}

func (g *leaveRig) refused(t *testing.T, parts ...string) {
	t.Helper()
	before := g.sent(t)
	_, err := g.S.Prepare(ctx, control.Op{Kind: "leave"})
	if err == nil {
		t.Fatal("the leave was not refused")
	}
	for _, part := range append(parts, "--give-up-epoch", "middle of an epoch gives up that epoch") {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("%q does not say %q", err, part)
		}
	}
	if g.sent(t) != before {
		t.Fatal("something was sent")
	}
}

func TestLeaveMidEpochIsWarnedOnly(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	p := g.prepare(t, control.Op{Kind: "leave"})
	if !warned(p, "middle of an epoch gives up that epoch") {
		t.Fatal(p.Warnings)
	}
}

func TestLeaveRefusedWhileAServedEpochIsNotClosed(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	g.later(t, week)
	g.refused(t, "epoch 0", "delegators", "not closed", "normally", "getAccounting(0)")

	// the flag of its own lets the operator leave all the same
	p := g.prepare(t, control.Op{Kind: "leave", GiveUpEpoch: true})
	if !warned(p, "epoch 0") {
		t.Fatal(p.Warnings)
	}
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	if r.Refusal != nil || len(r.Sent) != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestLeaveAfterTheCloseIsNotRefused(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	g.later(t, week)
	g.closed.Store(true)
	wants(t, g.prepare(t, control.Op{Kind: "leave"}), "Bonds.leaveBond", "Registry.leave")
}

func TestLeaveRefusedWhenRewardsCannotBeRead(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	g.later(t, week)
	g.down.Store(true)
	g.refused(t, "cannot be read")
	wants(t, g.prepare(t, control.Op{Kind: "leave", GiveUpEpoch: true}), "Bonds.leaveBond", "Registry.leave")
}

// An epoch may end between the plan and its run.
func TestLeaveJudgedAgainWhenItRuns(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	genesis, _, err := loops.DecodeGenesis(g.W.GenesisFact())
	must(t, err)
	end := time.UnixMilli(int64(genesis.T0)).Add(week)
	g.later(t, end.Sub(g.W.Clock.Now())-time.Minute)
	p := g.prepare(t, control.Op{Kind: "leave"})
	g.later(t, 2*time.Minute)
	before := g.sent(t)
	_, err = g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	if err == nil || !strings.Contains(err.Error(), "--give-up-epoch") || g.sent(t) != before {
		t.Fatal(err)
	}
}

// A member that joined during the ended epoch did not serve it in full.
func TestLeaveOfAMemberThatJoinedInTheEpochIsNotRefused(t *testing.T) {
	t.Parallel()
	g := newLeaveRig(t)
	g.later(t, week)
	wallet := base58.Encode(g.W.Identities[0].NodeWallet[:])
	joined := g.W.Clock.Now().Add(-time.Hour - week/2).UnixMilli()
	must(t, g.Nodes[0].st.PutReport("rewards-inputs/rewards",
		[]byte(`{"Now":{"Joined":{"`+wallet+`":`+strconv.FormatInt(joined, 10)+`}}}`)))
	wants(t, g.prepare(t, control.Op{Kind: "leave"}), "Bonds.leaveBond", "Registry.leave")
}

// A relayer that has just started, or whose last cycle read nothing, has no view: the leave reads what it needs itself.
func TestLeaveOfARelayerThatHasRunNoCycle(t *testing.T) {
	t.Parallel()
	for name, ownFile := range map[string]bool{"with its genesis file": true, "with the file of a member only": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newLeaveRig(t)
			if !ownFile {
				dropGenesis(t, g.Nodes[0])
			}
			restart := func() {
				x := g.Nodes[0]
				x.r.Close()
				must(t, x.st.Close())
				x.start(t)
				g.S = control.NewService(x.r, control.Options{})
			}
			restart()
			p := g.prepare(t, control.Op{Kind: "leave"})
			if !warned(p, "middle of an epoch gives up that epoch") {
				t.Fatal(p.Warnings)
			}
			g.jump(t, week)
			restart()
			g.refused(t, "epoch 0", "not closed", "getAccounting(0)")
			g.closed.Store(true)
			wants(t, g.prepare(t, control.Op{Kind: "leave"}), "Bonds.leaveBond", "Registry.leave")
		})
	}
}

// dropGenesis removes x's file of the genesis, as at a relayer that joined later.
func dropGenesis(t *testing.T, x *node) {
	t.Helper()
	found := 0
	must(t, filepath.WalkDir(filepath.Join(x.dir, "pub"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.Contains(path, "genesis") && !strings.Contains(path, "Genesis") {
			return err
		}
		found++
		return os.Remove(path)
	}))
	if found == 0 {
		t.Fatal("no genesis file")
	}
}
