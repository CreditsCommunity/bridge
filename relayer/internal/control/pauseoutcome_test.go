package control_test

// `ctl pause` says what became of the vault's pause: accepted by a source, outcome unknown, or nothing signed. Only the
// first is a success (Failed and Unknown give ctl a non-zero exit code).

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// lostSend may have sent the pause: its hash is all that is known.
type lostSend struct{ evm.Submitter }

func (lostSend) SubmitPause(context.Context, evm.SignedUpdate) ([]evm.PauseLane, common.Hash, error) {
	h := common.Hash{31: 0xab}
	return nil, h, &evm.SendUnknownError{Hash: h, Hashes: []common.Hash{h}, Nonce: 7}
}

func (lostSend) RefreshPauseState(context.Context) (bool, error) { return false, nil }

// leftOut is a vault whose set has this signer at the first reading once on, and not after: what the leg's own check
// found may be gone when the pause is signed.
type leftOut struct {
	evm.VaultReader
	on    *bool
	reads *int
}

func (v leftOut) Signers(c context.Context, block uint64) (uint64, []common.Address, error) {
	nonce, set, err := v.VaultReader.Signers(c, block)
	if *v.on {
		if *v.reads++; *v.reads > 1 {
			set = nil
		}
	}
	return nonce, slices.Clone(set), err
}

// thenOn turns on after Token's leg, the one before the vault's.
type thenOn struct {
	contracts.Token
	on *bool
}

func (s thenOn) PauseCall(c context.Context, reason string) error {
	err := s.Token.PauseCall(c, reason)
	*s.on = true
	return err
}

func TestPauseSaysWhatBecameOfTheVaultsPause(t *testing.T) {
	for _, c := range []struct {
		name    string
		change  func(*loops.Env)
		outcome string
		says    []string
	}{
		{"accepted", nil, control.Sent, []string{"a source accepted it"}},
		{"unknown", func(e *loops.Env) { e.Submitter = lostSend{e.Submitter} }, control.Unknown,
			[]string{"outcome", "unknown", common.Hash{31: 0xab}.Hex()}},
		{"nothing signed", func(e *loops.Env) {
			on, reads := new(bool), new(int)
			e.Vault = leftOut{e.Vault, on, reads}
			e.Ten.Token = thenOn{e.Ten.Token, on}
		}, control.Failed, []string{"nothing signed", "not in the vault's set"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			g := three(t)
			s, a := g.altered()
			p, err := s.Prepare(ctx, pauseAll())
			must(t, err)
			a.change = c.change
			r, err := s.Execute(ctx, p.ID, nil)
			must(t, err)
			outcome(t, r, 1, "vault", c.outcome, c.says[0])
			for _, part := range c.says {
				if !strings.Contains(r.Sent[1].Detail, part) {
					t.Fatalf("%q does not say %q", r.Sent[1].Detail, part)
				}
			}
		})
	}
}
