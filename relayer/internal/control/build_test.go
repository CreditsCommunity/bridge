package control_test

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// noVersions is a Registry whose admitted versions cannot be read.
type noVersions struct{ contracts.Registry }

func (noVersions) Versions(context.Context) ([]string, error) {
	return nil, errors.New("node unreachable")
}

// status tells the running build from the version Registry holds of the relayer: an operator who has updated, or has
// not, must see which of the two is admitted.
func TestStatusShowsTheRunningBuild(t *testing.T) {
	t.Parallel()
	warns := func(w []string, part string) bool {
		return slices.ContainsFunc(w, func(s string) bool { return strings.Contains(s, part) })
	}
	run := func(t *testing.T, alter func(*node)) *rig {
		t.Helper()
		g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3, alter)
		g.run(t, 2)
		return g
	}
	t.Run("admitted, as Registry holds it", func(t *testing.T) {
		t.Parallel()
		g := run(t, func(x *node) { x.version = "0.1.0" })
		st, err := g.S.Status(ctx)
		must(t, err)
		if st.Build.Version != "0.1.0" || st.Build.Admitted == nil || !*st.Build.Admitted ||
			warns(st.Warnings, "running build") || slices.Contains(st.Alarms, loops.AlarmVersionUnadmitted) {
			t.Fatal(marshal(t, st))
		}
	})
	t.Run("not admitted", func(t *testing.T) {
		t.Parallel()
		g := run(t, func(x *node) { x.version = "0.2.0" })
		st, err := g.S.Status(ctx)
		must(t, err)
		if st.Build.Version != "0.2.0" || st.Build.Admitted == nil || *st.Build.Admitted ||
			st.Relayer == nil || st.Relayer.Version != "0.1.0" || !st.Relayer.VersionAdmitted ||
			!warns(st.Warnings, "running build 0.2.0 is not admitted") || !warns(st.Warnings, "Registry holds 0.1.0") ||
			!slices.Contains(st.Alarms, loops.AlarmVersionUnadmitted) {
			t.Fatal(marshal(t, st))
		}
	})
	t.Run("unknown", func(t *testing.T) {
		t.Parallel()
		g := run(t, func(x *node) {
			x.version = "0.2.0"
			x.ten = func(ten contracts.Ten) contracts.Ten {
				ten.Registry = noVersions{ten.Registry}
				return ten
			}
		})
		st, err := g.S.Status(ctx)
		must(t, err)
		if st.Build.Admitted != nil || !strings.Contains(marshal(t, st), `"Admitted":null`) ||
			warns(st.Warnings, "not admitted") || slices.Contains(st.Alarms, loops.AlarmVersionUnadmitted) {
			t.Fatal(marshal(t, st))
		}
	})
}

// status says how many queued claims of the vault wait, and their sum.
func TestStatusShowsTheVaultQueue(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3, DailyCap: 2_000_000_000}, 3)
	g.W.Deposit([32]byte{31: 1}, 10_000_000_000, 0)
	g.jump(t, time.Minute)
	for i, amount := range []int64{2_000_000_000, 600_000_000} {
		id := uint64(i + 1)
		c := eip712.Claim{WithdrawalID: id, To: common.Address{19: byte(id)}, Amount: big.NewInt(amount)}
		must(t, g.W.Claim(c, g.W.SignClaim(c, 0, 1)))
	}
	g.jump(t, time.Minute)
	g.run(t, 3)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.Queue == nil || st.Queue.Waiting != 1 || st.Queue.USDC != "600" {
		t.Fatal(marshal(t, st))
	}
}

// status says how many withdrawals this relayer has signed and not seen claimed.
func TestStatusShowsTheWithdrawalsNotClaimed(t *testing.T) {
	t.Parallel()
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3)
	must(t, g.Nodes[0].st.RecordWithdrawal(store.Signed{ID: 7, ClaimHash: [32]byte{1}}))
	g.run(t, 3)
	st, err := g.S.Status(ctx)
	must(t, err)
	if st.ClaimsWaiting != 1 {
		t.Fatal(marshal(t, st))
	}
}
