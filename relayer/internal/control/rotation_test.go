package control_test

// The final review, I-1 (when to restart with a new key) and M-5 (a rotation Registry would refuse).

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// alteredRegistry shows Registry otherwise than it is, and can lose a rotation.
type alteredRegistry struct {
	contracts.Registry
	a *alter
}

type alter struct {
	relayers func([]contracts.Relayer)
	state    func(string) string
	lost     int // the rotations to lose
}

func (r alteredRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	if r.a.relayers != nil {
		r.a.relayers(list)
	}
	return list, err
}

func (r alteredRegistry) StateRaw(ctx context.Context) (string, error) {
	s, err := r.Registry.StateRaw(ctx)
	if r.a.state != nil {
		s = r.a.state(s)
	}
	return s, err
}

func (r alteredRegistry) RotateSigner(ctx context.Context, signer common.Address, walletSig, signerSig [65]byte) error {
	if r.a.lost > 0 {
		r.a.lost--
		return errors.New("connection refused")
	}
	return r.Registry.RotateSigner(ctx, signer, walletSig, signerSig)
}

// refusingRig is three with the Registry of relayer 0 seen through a.
func refusingRig(t *testing.T) (*rig, *alter) {
	t.Helper()
	a := &alter{}
	g := newRig(t, sim.Options{Relayers: 3, Founders: 3}, 3, func(x *node) {
		if x.i == 0 {
			x.ten = func(ten contracts.Ten) contracts.Ten {
				ten.Registry = alteredRegistry{ten.Registry, a}
				return ten
			}
		}
	})
	g.run(t, 2)
	return g, a
}

func (g *rig) newKey(t *testing.T, name string) (string, common.Address) {
	t.Helper()
	file := filepath.Join(g.Nodes[0].keys, name)
	_, err := keys.GenerateECKey(file)
	must(t, err)
	k, err := keys.LoadECKey(file)
	must(t, err)
	return file, k.Address()
}

func (g *rig) bound(t *testing.T, key common.Address) bool {
	t.Helper()
	_, ok, err := g.W.Bonds(0).Key(ctx, key)
	must(t, err)
	return ok
}

func inState(n string) func(string) string {
	return func(s string) string { return strings.Replace(s, `"state":3`, `"state":`+n, 1) }
}

// Each rotation Registry would refuse is refused before Bonds is called, with the reason.
func TestRotationRegistryWouldRefuseIsNotBegun(t *testing.T) {
	t.Parallel()
	g, a := refusingRig(t)
	file, key := g.newKey(t, "next.key")
	own := func(f func(*contracts.Relayer)) func([]contracts.Relayer) {
		return func(list []contracts.Relayer) {
			for i := range list {
				if list[i].NodeWallet == g.W.Identities[0].NodeWallet {
					f(&list[i])
				}
			}
		}
	}
	status := func(s uint8) func([]contracts.Relayer) {
		return own(func(r *contracts.Relayer) { r.Status = s })
	}
	cases := []struct {
		name, want string
		alter      alter
	}{
		{"an applicant", "Applied", alter{relayers: status(contracts.RelayerApplied)}},
		{"a leaver", "Exiting", alter{relayers: status(contracts.RelayerExiting)}},
		{"Bootstrap", "Bootstrap", alter{state: inState("1")}},
		{"AwaitingVault", "AwaitingVault", alter{state: inState("2")}},
		{"one member", "2 members", alter{relayers: func(list []contracts.Relayer) {
			for i := range list {
				if list[i].NodeWallet != g.W.Identities[0].NodeWallet {
					list[i].Status = contracts.RelayerExited
				}
			}
		}}},
		{"a full record", "16 keys", alter{relayers: own(func(r *contracts.Relayer) { r.Keys = 16 })}},
		{"a full history", "2048", alter{state: func(s string) string {
			return strings.Replace(s, `"signerKeys":3`, `"signerKeys":2048`, 1)
		}}},
		{"the key is a relayer's Polygon wallet", "Polygon wallet", alter{relayers: func(list []contracts.Relayer) {
			list[len(list)-1].EvmWallet = key
		}}},
	}
	for _, c := range cases {
		*a = c.alter
		_, err := g.S.Prepare(ctx, control.Op{Kind: "rotate-signer", NewSignerKeyFile: file})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		// what changed after the plan was made is seen before the first call
		*a = alter{}
		p := g.prepare(t, control.Op{Kind: "rotate-signer", NewSignerKeyFile: file})
		sig := g.wallet(t, p, 0)
		*a = c.alter
		if r, err := g.S.Execute(ctx, p.ID, sig); err == nil || g.bound(t, key) {
			t.Fatalf("%s: begun: %+v", c.name, r)
		}
	}
	// a key that another relayer registered
	*a = alter{relayers: own(func(r *contracts.Relayer) { r.EvmSigner = common.Address{1} })}
	other := filepath.Join(g.Nodes[0].keys, "other.key")
	must(t, crypto.SaveECDSA(other, g.W.Identities[1].Signer.Private()))
	if _, err := g.S.Prepare(ctx, control.Op{Kind: "rotate-signer", NewSignerKeyFile: other}); err == nil ||
		!strings.Contains(err.Error(), "registered before") {
		t.Error("another relayer's key:", err)
	}
}

// When Registry's half failed, the same command sends that half alone; another key is refused until then.
func TestHalfDoneRotationIsCompleted(t *testing.T) {
	t.Parallel()
	g, a := refusingRig(t)
	file, key := g.newKey(t, "next.key")
	op := control.Op{Kind: "rotate-signer", NewSignerKeyFile: file}
	a.lost = 1
	p := g.prepare(t, op)
	wants(t, p, "Bonds.bindUpdate", "Registry.rotateSigner")
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	if !g.bound(t, key) || len(r.Sent) != 2 || r.Sent[1].Outcome != control.Failed ||
		!strings.Contains(r.Note, "run the same command again") {
		t.Fatalf("%+v", r)
	}
	third, key3 := g.newKey(t, "third.key")
	_, err = g.S.Prepare(ctx, control.Op{Kind: "rotate-signer", NewSignerKeyFile: third})
	if err == nil || !strings.Contains(err.Error(), "set-return") {
		t.Fatal("a third key would not become the current one:", err)
	}
	p = g.prepare(t, op)
	wants(t, p, "Registry.rotateSigner")
	r, err = g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	rec, err := g.W.Registry(0).Relayer(ctx, g.W.Identities[0].RelayerID)
	must(t, err)
	if len(r.Sent) != 1 || r.Refusal != nil || rec.EvmSigner != key || g.bound(t, key3) {
		t.Fatalf("%+v %s", r, rec.EvmSigner)
	}
}

// With the key of a half-done rotation lost, set-return of the same wallet moves the nonce on, and another key goes.
func TestLostKeyOfAHalfDoneRotation(t *testing.T) {
	t.Parallel()
	g, a := refusingRig(t)
	file, _ := g.newKey(t, "next.key")
	a.lost = 1
	p := g.prepare(t, control.Op{Kind: "rotate-signer", NewSignerKeyFile: file})
	_, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	rec, err := g.W.Registry(0).Relayer(ctx, g.W.Identities[0].RelayerID)
	must(t, err)
	file, key := g.newKey(t, "third.key")
	for _, op := range []control.Op{{Kind: "set-return", CsReturn: base58.Encode(rec.CsReturn[:])},
		{Kind: "rotate-signer", NewSignerKeyFile: file}} {
		p = g.prepare(t, op)
		r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
		must(t, err)
		if r.Refusal != nil || r.Sent[len(r.Sent)-1].Outcome != control.Sent {
			t.Fatalf("%s: %+v", op.Kind, r)
		}
	}
	rec, err = g.W.Registry(0).Relayer(ctx, rec.ID)
	must(t, err)
	k, ok, err := g.W.Bonds(0).Key(ctx, key)
	must(t, err)
	if rec.EvmSigner != key || !ok || k.Until != 0 {
		t.Fatalf("%s %+v", rec.EvmSigner, k)
	}
}

// The answer of the rotation and the status name who still holds the old key, and say when to restart.
func TestStatusSaysWhenToRestartWithTheNewKey(t *testing.T) {
	t.Parallel()
	g := three(t)
	about := func() (out []string) {
		t.Helper()
		s, err := g.S.Status(ctx)
		must(t, err)
		for _, w := range s.Warnings {
			if strings.Contains(w, "signing key") {
				out = append(out, w)
			}
		}
		return out
	}
	if w := about(); len(w) != 0 {
		t.Fatal(w)
	}
	file, _ := g.newKey(t, "next.key")
	p := g.prepare(t, control.Op{Kind: "rotate-signer", NewSignerKeyFile: file})
	r, err := g.S.Execute(ctx, p.ID, g.wallet(t, p, 0))
	must(t, err)
	names := []string{"vault"}
	for _, target := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
		names = append(names, target.String())
	}
	w := about()
	if len(w) != 1 {
		t.Fatal(w)
	}
	for _, name := range names {
		if !strings.Contains(r.Note, name) || !strings.Contains(w[0], name) {
			t.Fatalf("%s is not named:\n%s\n%s", name, r.Note, w[0])
		}
	}
	if strings.Contains(r.Note+w[0], "restart now") {
		t.Fatal("too early:", r.Note, w)
	}
	for range 40 {
		g.run(t, 1)
		w = about()
		missing := false
		for _, target := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			missing = missing || g.W.CopyNonce(target) < 1
		}
		if len(w) == 1 && strings.Contains(w[0], "restart now") {
			if missing {
				t.Fatal("too early:", w)
			}
			return
		}
	}
	t.Fatal("never said to restart:", w)
}
