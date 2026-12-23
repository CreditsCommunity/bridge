package loops_test

import (
	"context"
	"errors"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

type noBinds struct{ contracts.Registry }

func (noBinds) Bind(context.Context, uint64, int) (contracts.BindRec, bool, error) {
	return contracts.BindRec{}, false, errors.New("the Bind does not read")
}

// A coalition binds its own key to its own wallet and certifies a set that gives an honest member that key. The honest
// member signed no Bind for it: nothing slashes it from this relayer.
func TestFramedMemberIsNotSlashed(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	r, ok, err := c.W.Registry(0).SignerSetRecord(ctx, 0)
	must(t, err)
	if !ok {
		t.Fatal("no set")
	}
	r.Members[1].Signer = bad.Address()
	f, err := cert.NewSignerSet(1, r.Members, true)
	must(t, err)
	s := c.W.Sign(f, 0, 2, 3)
	for _, x := range []cert.Target{cert.TargetCustody, cert.TargetBonds} {
		if _, err := c.Envs[0].Ten.Target(x).Relay(ctx, s); err != nil {
			t.Fatalf("set to %s: %v (%s)", x, err, c.W.LastRefusal())
		}
	}
	e := c.Envs[0]
	c.unbound(t, e)
	c.jump(t, 8*day)
	c.unbound(t, e)
	c.unbound(t, e)
	if c.calls(t, "slashUnbound") != 0 || c.slashID(t, 1) >= 0 || !e.alarm(loops.AlarmFramedMember) {
		t.Fatal(c.calls(t, "slashUnbound"), e.L.Alarms, c.W.LastRefusal())
	}
}

func TestUnreadableBindSlashesNobody(t *testing.T) {
	t.Parallel()
	c := newProver(t, 4)
	bad := newKey(t)
	c.bindInBondsOnly(t, 3, bad)
	c.rotate(t, 1, bad)
	c.relaySet(t, 1, []cert.Target{cert.TargetCustody, cert.TargetBonds}, 0, 2, 3)
	e := c.Envs[0]
	c.unbound(t, e)
	c.jump(t, 8*day)
	e.refresh(t)
	e.L.Ten.Registry = noBinds{e.L.Ten.Registry}
	if err := loops.SlashUnboundStep(ctx, e.L); err == nil || c.calls(t, "slashUnbound") != 0 {
		t.Fatal(err, c.calls(t, "slashUnbound"))
	}
}
