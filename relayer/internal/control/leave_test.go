package control_test

// A leave must not throw away the share of an epoch the member served in full: Rewards splits the pot among the members
// of its copy at the close.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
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
	g.run(t, 2)
	return g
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
	g.later(t, week-7*time.Minute)
	p := g.prepare(t, control.Op{Kind: "leave"})
	g.later(t, 6*time.Minute)
	before := g.sent(t)
	_, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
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
