package control_test

// The vault's one-per-nonce messages an operator signs: what the peers signed is shown, and another message takes the
// place of a signed one only with --replace (final review I-2).

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// pausedVault is n founders whose vault is paused, and the control service of each.
func pausedVault(t *testing.T, n int) (*rig, []*control.Service) {
	t.Helper()
	g := newRig(t, sim.Options{Relayers: n, Founders: n}, n)
	g.run(t, 2)
	g.do(t, pauseAll())
	g.run(t, 2)
	if !g.vaultPaused(t) {
		t.Fatal("not paused", g.W.LastRefusal())
	}
	var all []*control.Service
	for _, x := range g.Nodes {
		all = append(all, control.NewService(x.r, control.Options{}))
	}
	g.run(t, 1)
	return g, all
}

func vaultUnpause(unfounded, replace bool) control.Op {
	return control.Op{Kind: "unpause", Contract: "vault", Unfounded: unfounded, Replace: replace}
}

// shown says whether a line of what the members published holds all the parts.
func shown(p control.Plan, parts ...string) bool {
	return slices.ContainsFunc(p.Published, func(line string) bool {
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(line, part) })
	})
}

func execute(t *testing.T, s *control.Service, op control.Op) {
	t.Helper()
	p, err := s.Prepare(ctx, op)
	must(t, err)
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	if len(r.Sent) != 1 || r.Sent[0].Outcome != control.Published {
		t.Fatalf("%+v", r)
	}
}

// N = 4, U = 3: two members sign one flag and two the other. One --replace unpauses the vault.
func TestTwoFlagsEndInAnUnpausedVault(t *testing.T) {
	t.Parallel()
	g, s := pausedVault(t, 4)
	for i, x := range s {
		execute(t, x, vaultUnpause(i < 2, false))
	}
	g.run(t, 5)
	if !g.vaultPaused(t) {
		t.Fatal("unpaused below U")
	}
	g.run(t, 1)
	_, err := s[2].Prepare(ctx, vaultUnpause(true, false))
	if err == nil {
		t.Fatal("another message without --replace")
	}
	for _, part := range []string{"unfounded false", "unfounded true", "--replace"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("%q does not say %q", err, part)
		}
	}
	// the same message again is no replacement
	execute(t, s[2], vaultUnpause(false, false))
	p, err := s[2].Prepare(ctx, vaultUnpause(true, true))
	must(t, err)
	if !warned(p, "unfounded false") || !warned(p, "unfounded true") {
		t.Fatal(p.Warnings)
	}
	execute(t, s[2], vaultUnpause(true, true))
	g.run(t, 8)
	if g.vaultPaused(t) {
		t.Fatal("still paused", g.W.LastRefusal())
	}
}

// Before the question: what the members have signed for this nonce, and by whom. Of a peer's file only a member's own
// signature counts.
func TestUnpauseShowsWhatTheMembersSigned(t *testing.T) {
	t.Parallel()
	g, s := pausedVault(t, 4)
	if p, err := s[0].Prepare(ctx, vaultUnpause(false, false)); err != nil || len(p.Published) != 0 {
		t.Fatal(p.Published, err)
	}
	signer := func(i int) string { return g.W.Identities[i].Signer.Address().Hex() }
	execute(t, s[1], vaultUnpause(true, false))
	execute(t, s[2], vaultUnpause(true, false))
	// a stranger's signature, published by a member under its own name
	outsider, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	f, ok, err := g.Nodes[1].pub.GetUpdate("unpause", 1)
	must(t, err)
	if !ok {
		t.Fatal("nothing published")
	}
	domain := eip712.VaultDomain(hexutil.MustDecodeBig(hexutil.EncodeUint64(g.W.ChainID())), g.W.VaultAddress())
	false_ := eip712.Unpause{Nonce: 1}
	sig, err := outsider.SignDigest(eip712.Digest(domain, false_))
	must(t, err)
	hash := eip712.HashStruct(false_)
	data, err := eip712.TypedDataJSON(domain, false_)
	must(t, err)
	must(t, g.Nodes[3].pub.PutUpdate(publish.UpdateFile{Kind: f.Kind, Nonce: 1, Message: data,
		MessageHash: hexutil.Encode(hash[:]), Signer: signer(3), Signature: hexutil.Encode(sig[:])}))

	p, err := s[0].Prepare(ctx, vaultUnpause(false, false))
	must(t, err)
	if len(p.Published) != 1 || !shown(p, "unfounded true", signer(1), signer(2)) {
		t.Fatal(p.Published)
	}
	if !warned(p, "differ") {
		t.Fatal(p.Warnings)
	}
	if p, err = s[0].Prepare(ctx, vaultUnpause(true, false)); err != nil || warned(p, "differ") || len(p.Published) != 1 {
		t.Fatal(p.Warnings, p.Published, err)
	}
}

// What was signed after the plan was shown refuses it: the operator confirmed something else.
func TestReplaceIsOfTheMessageShown(t *testing.T) {
	t.Parallel()
	_, s := pausedVault(t, 3)
	p, err := s[0].Prepare(ctx, vaultUnpause(true, true))
	must(t, err)
	execute(t, s[0], vaultUnpause(false, false))
	if _, err := s[0].Execute(ctx, p.ID, nil); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
}

func TestFounderMessagesAreReplacedOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	a, b := "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"
	for op, kind := range map[string]string{"sign-whitelist": "whitelist", "sign-founder-removal": "founderremoval",
		"sign-founder-removal-cancel": "founderremovalcancel"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			peer := control.NewService(g.Nodes[1].r, control.Options{})
			execute(t, g.S, control.Op{Kind: op, Members: []string{a}})
			execute(t, peer, control.Op{Kind: op, Members: []string{a}})
			_, err := g.S.Prepare(ctx, control.Op{Kind: op, Members: []string{b}})
			if err == nil || !strings.Contains(err.Error(), a) || !strings.Contains(err.Error(), b) ||
				!strings.Contains(err.Error(), "--replace") {
				t.Fatal(err)
			}
			again := control.Op{Kind: op, Members: []string{b}, Replace: true}
			p, err := g.S.Prepare(ctx, again)
			must(t, err)
			if !warned(p, a) || !warned(p, b) || !warned(p, "differ") ||
				!shown(p, a, g.W.Identities[1].Signer.Address().Hex()) {
				t.Fatal(p.Warnings, p.Published)
			}
			execute(t, g.S, again)
			f, ok, err := g.Nodes[0].pub.GetUpdate(kind, 1)
			must(t, err)
			if !ok || !strings.Contains(strings.ToLower(string(f.Message)), strings.ToLower(common.HexToAddress(b).Hex())) {
				t.Fatalf("%s", f.Message)
			}
		})
	}
}
