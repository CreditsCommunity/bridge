package control_test

// What is asked again when a plan runs, and what one chain that does not answer leaves working.

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// altered is a relayer whose Env the test changes: a source or a contract that does not answer.
type altered struct {
	*relayer.Relayer
	change func(*loops.Env)
}

func (a *altered) ControlEnv() *loops.Env {
	e := a.Relayer.ControlEnv()
	if a.change != nil {
		a.change(e)
	}
	return e
}

func (g *rig) altered() (operator, *altered) {
	a := &altered{Relayer: g.Nodes[0].r}
	return operator{control.NewService(a, control.Options{}), g.Nodes[0]}, a
}

type deadSource struct{ evm.Source }

func (deadSource) FinalizedHeader(context.Context) (*types.Header, error) {
	return nil, errors.New("source down")
}

// polygonDown is an Env of a cycle that got no finalized block, and still gets none.
func polygonDown(t testing.TB, g *rig) func(*loops.Env) {
	t.Helper()
	m, err := evm.NewMulti([]evm.Source{deadSource{g.W.Source(0)}, deadSource{g.W.Source(1)}})
	must(t, err)
	return func(e *loops.Env) { e.Finalized, e.Polygon = nil, m }
}

type deadToken struct{ contracts.Token }

func (deadToken) Pause(context.Context) (contracts.PauseState, error) {
	return contracts.PauseState{}, errors.New("node down")
}

func (deadToken) PauseCall(context.Context, string) error { return errors.New("node down") }

func pauseAll() control.Op {
	return control.Op{Kind: "pause", Contract: "all", Evidence: json.RawMessage(`{}`)}
}

func (g *rig) vaultPaused(t testing.TB) (paused bool) {
	t.Helper()
	g.jump(t, 60e9)
	must(t, g.Nodes[0].r.Locked(func() error {
		b, err := g.Nodes[0].r.ControlEnv().Polygon.CommonFinalized(ctx)
		if err != nil {
			return err
		}
		paused, _, err = g.W.VaultReader().Paused(ctx, b.Number.Uint64())
		return err
	}))
	return paused
}

func outcome(t testing.TB, r control.Result, i int, contract, want, detail string) {
	t.Helper()
	if len(r.Sent) <= i || r.Sent[i].Contract != contract || r.Sent[i].Outcome != want ||
		!strings.Contains(r.Sent[i].Detail, detail) {
		t.Fatalf("leg %d of %+v, want %s %s %q", i, r.Sent, contract, want, detail)
	}
}

func TestPauseWithThePolygonDownPausesToken(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	a.change = polygonDown(t, g)
	p, err := s.Prepare(ctx, pauseAll())
	must(t, err)
	wants(t, p, "Token.pause", "vault.pause")
	if !warned(p, "cannot be signed now") {
		t.Fatal(p.Warnings)
	}
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 0, "Token", control.Sent, "")
	outcome(t, r, 1, "vault", control.Failed, "cannot be signed now")
	if g.W.PauseState().Kind == 0 {
		t.Fatal("Token is not paused")
	}
}

func TestPauseWithTokenNotAnsweringPausesTheVault(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	a.change = func(e *loops.Env) { e.Ten.Token = deadToken{e.Ten.Token} }
	p, err := s.Prepare(ctx, pauseAll())
	must(t, err)
	wants(t, p, "Token.pause", "vault.pause")
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 0, "Token", control.Failed, "node down")
	outcome(t, r, 1, "vault", control.Sent, "")
	if !g.vaultPaused(t) {
		t.Fatal("the vault is not paused")
	}
}

func TestPauseThatArrivesBetweenPrepareAndExecute(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, pauseAll())
	must(t, g.W.Token(1).PauseCall(ctx, "another relayer"))
	g.run(t, 1)
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	if len(r.Sent) != 2 {
		t.Fatalf("%+v", r)
	}
	outcome(t, r, 1, "vault", control.Sent, "")
}

func TestPauseSaysAVaultLegThatIsNotSent(t *testing.T) {
	t.Parallel()
	g := three(t)
	p := g.prepare(t, pauseAll())
	// this relayer's own loop pauses the vault first
	must(t, g.Nodes[0].r.Locked(func() error { return loops.PauseStep(ctx, g.Nodes[0].r.ControlEnv(), true) }))
	g.jump(t, 60e9)
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 1, "vault", control.Failed, "not sent: one pause in 7 days")
}

func TestPauseLegHeldByARuleIsNotDone(t *testing.T) {
	t.Parallel()
	g := three(t)
	g.do(t, control.Op{Kind: "pause", Contract: "token", Evidence: json.RawMessage(`{}`)})
	g.run(t, 1)
	p := g.prepare(t, pauseAll())
	wants(t, p, "vault.pause")
	r, err := g.S.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 1, "Token", control.Failed, "7 days")
}

func TestUnpauseAsksTheVerdictAgainAtExecution(t *testing.T) {
	t.Parallel()
	g := three(t)
	exchanged(t, g)
	g.do(t, pauseAll())
	g.run(t, 2)
	p := g.prepare(t, control.Op{Kind: "unpause", Contract: "all"})
	wants(t, p, "Token.approveUnpause", "vault.unpause")
	g.W.ForceShortfall()
	g.run(t, 3)
	r, err := g.S.Execute(ctx, p.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "shortfalls") || len(r.Sent) != 0 {
		t.Fatal(r, err)
	}
	if _, ok, _ := g.Nodes[0].pub.GetUpdate("unpause", 1); ok {
		t.Fatal("the vault's unpause was signed")
	}
}

type behind struct{ contracts.Custody }

func (behind) NextWithdrawalID(context.Context) (uint64, error) { return 999, nil }

func TestProveFalseClaimIsJudgedAgainAtExecution(t *testing.T) {
	t.Parallel()
	g := three(t)
	c := eip712.Claim{WithdrawalID: 1000, To: common.HexToAddress("0xaa"), Amount: big.NewInt(5_000_000)}
	sig := g.W.SignClaim(c, 1)[0]
	s, a := g.altered()
	p, err := s.Prepare(ctx, control.Op{Kind: "prove-false-claim", Payload: claimFile(c),
		Members: []string{hexutil.Encode(sig[:])}})
	must(t, err)
	a.change = func(e *loops.Env) { e.Ten.Custody = behind{e.Ten.Custody} }
	r, err := s.Execute(ctx, p.ID, nil)
	if err == nil || !strings.Contains(err.Error(), "no record yet") || len(r.Sent) != 0 {
		t.Fatal(r, err)
	}
}

func TestStatusWithThePolygonDownSaysSo(t *testing.T) {
	t.Parallel()
	g := three(t)
	s, a := g.altered()
	a.change = polygonDown(t, g)
	st, err := s.Status(ctx)
	must(t, err)
	if st.Relayer == nil || st.Bond == nil || len(st.Sets) == 0 || st.NodeCS == "" ||
		!strings.Contains(strings.Join(st.Unread, "\n"), "no finalized Polygon block") {
		t.Fatalf("%+v", st)
	}
}

func TestSignFounderRemovalReadsTheBlockAgain(t *testing.T) {
	t.Parallel()
	g := three(t)
	op := control.Op{Kind: "sign-founder-removal", Members: []string{g.W.Identities[1].Signer.Address().Hex()}}
	s, a := g.altered()
	// the last cycle got no finalized block, the sources answer now
	a.change = func(e *loops.Env) { e.Finalized = nil }
	p, err := s.Prepare(ctx, op)
	must(t, err)
	r, err := s.Execute(ctx, p.ID, nil)
	must(t, err)
	outcome(t, r, 0, "vault", control.Published, "")
	a.change = polygonDown(t, g)
	if _, err := s.Prepare(ctx, op); err == nil || !strings.Contains(err.Error(), "cannot be signed now") {
		t.Fatal(err)
	}
}
