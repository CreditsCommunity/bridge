package control_test

// Every operation through the socket does what it does in the process.

import (
	"context"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
)

// socketOps is one operation of each kind; a kind without one fails the test.
func socketOps(t *testing.T, newKey string) map[string]func(g *rig) control.Op {
	plain := func(op control.Op) func(*rig) control.Op { return func(*rig) control.Op { return op } }
	signers := func(kind string, n int) func(*rig) control.Op {
		return func(g *rig) control.Op {
			op := control.Op{Kind: kind}
			for i := range n {
				op.Members = append(op.Members, g.W.Identities[i+1].Signer.Address().Hex())
			}
			return op
		}
	}
	to := [32]byte{31: 9}
	return map[string]func(*rig) control.Op{
		"pause":                 plain(control.Op{Contract: "all"}),
		"unpause":               plain(control.Op{Contract: "all"}),
		"vote-application":      plain(control.Op{ID: 99, Yes: true}),
		"vote-proposal":         plain(control.Op{ID: 99, Yes: true}),
		"propose":               plain(control.Op{ProposalKind: "cap", Value: "19000|3000"}),
		"execute":               plain(control.Op{ID: 99}),
		"attach-reserve-list":   plain(control.Op{ID: 99, Payload: "x"}),
		"deliver-cs":            plain(control.Op{}),
		"leave":                 plain(control.Op{}),
		"withdraw-bond":         plain(control.Op{}),
		"withdraw-bond-deposit": plain(control.Op{}),
		"release-excess-bond":   plain(control.Op{}),
		"lock-bond":             plain(control.Op{}),
		"set-return":            plain(control.Op{CsReturn: base58.Encode(to[:])}),
		"rotate-signer": func(g *rig) control.Op {
			// the isolation check wants the key in the relayer's own key directory
			path := filepath.Join(g.Nodes[0].keys, "next.key")
			raw, err := os.ReadFile(newKey)
			must(t, err)
			must(t, os.WriteFile(path, raw, 0o600))
			return control.Op{NewSignerKeyFile: path}
		},
		"set-signature-url":           plain(control.Op{URL: "https://new.example/sig"}),
		"cancel-application":          plain(control.Op{}),
		"appeal":                      plain(control.Op{ID: 5, Value: "0x" + strings.Repeat("22", 32)}),
		"return-slash":                plain(control.Op{ID: 5}),
		"pay-reserve":                 plain(control.Op{ID: 99}),
		"sign-whitelist":              signers("sign-whitelist", 2),
		"sign-founder-removal":        signers("sign-founder-removal", 1),
		"sign-founder-removal-cancel": signers("sign-founder-removal-cancel", 1),
		"resend":                      plain(control.Op{Channel: "burns"}),
		"why":                         plain(control.Op{ProposalKind: "Burn", Key: "0", Value: "Custody"}),
		"prove-false-claim": func(g *rig) control.Op {
			c := eip712.Claim{WithdrawalID: 1000, To: common.HexToAddress("0xaa"), Amount: big.NewInt(5_000_000)}
			sig := g.W.SignClaim(c, 1)[0]
			return control.Op{Payload: claimFile(c), Members: []string{hexutil.Encode(sig[:])}}
		},
		"accept-incident": plain(acceptOp("burn-record-differs", 0)),
		"undo-incident":   plain(control.Op{Check: "burn-record-differs"}),
		"wallet-hold":     plain(control.Op{Value: "1h"}),
		"wallet-release":  plain(control.Op{}),
	}
}

// socketSetups are the states an operation needs to be planned at all. A pause without evidence of its own is refused
// here, the watchdog finding nothing: that refusal is what "null" in place of nil evidence would not give.
var socketSetups = map[string]func(*testing.T) *rig{
	"unpause": func(t *testing.T) *rig {
		g := three(t)
		g.do(t, control.Op{Kind: "pause", Contract: "all", Evidence: json.RawMessage(`{"why":"test"}`)})
		g.run(t, 1)
		return g
	},
	// a pause without evidence of its own needs a failure for the watchdog to find, on contracts that run
	// a certificate that waits for its target: a relay the target lost, queued again
	"why": func(t *testing.T) *rig {
		g := three(t)
		burns(t, g, true)
		g.do(t, control.Op{Kind: "resend", Channel: "burns"})
		return g
	},
	"accept-incident": incident,
	"undo-incident": func(t *testing.T) *rig {
		g := incident(t)
		g.do(t, acceptOp("burn-record-differs", 0))
		return g
	},
	"resend": func(t *testing.T) *rig {
		g := three(t)
		burns(t, g, true)
		return g
	},
}

// outcome is what an operator sees of an operation, without what differs from one plan to the next.
type socketOutcome struct {
	Plan             control.Plan
	Result           control.Result
	Prepare, Execute string
}

func operate(t *testing.T, g *rig, api control.API, op control.Op) (out socketOutcome) {
	t.Helper()
	plan, err := api.Prepare(ctx, op)
	if err != nil {
		out.Prepare = err.Error()
		return out
	}
	var sig []byte
	if plan.TypedData != nil {
		sig = g.wallet(t, plan, 0)
	}
	res, err := api.Execute(ctx, plan.ID, sig)
	if err != nil {
		out.Execute = err.Error()
	}
	plan.ID, plan.ExpiresAtMs = "", 0
	out.Plan, out.Result = plan, res
	return out
}

// socket serves s as the running relayer does, and returns its client.
func socket(t *testing.T, s control.API) control.API {
	t.Helper()
	dir := short(t)
	path, secret := filepath.Join(dir, "control", "ctl.sock"), filepath.Join(dir, "ctl.secret")
	server, err := control.NewServer(path, s, os.Getuid(), secret)
	must(t, err)
	c, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(c) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the server does not stop")
		}
	})
	client, err := control.Dial(path, secret)
	must(t, err)
	return client
}

func TestEveryOperationThroughTheSocket(t *testing.T) {
	t.Parallel()
	newKey := filepath.Join(t.TempDir(), "next.key")
	_, err := keys.GenerateECKey(newKey)
	must(t, err)
	ops := socketOps(t, newKey)
	kinds := control.Kinds()
	for _, kind := range kinds {
		if ops[kind] == nil {
			t.Errorf("no case for the operation %q", kind)
		}
	}
	if len(ops) != len(kinds) {
		t.Errorf("%d cases for %d operations", len(ops), len(kinds))
	}
	evidence := json.RawMessage(`{"why":"test"}`)
	for kind, make := range ops {
		variants := []json.RawMessage{nil}
		if kind == "pause" { // the one that reads it
			variants = append(variants, evidence)
		}
		for _, evidence := range variants {
			name := kind
			if evidence != nil {
				name += " with evidence"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				setup := socketSetups[kind]
				if setup == nil {
					setup = func(t *testing.T) *rig { return three(t) }
				}
				here, there := setup(t), setup(t)
				op := func(g *rig) control.Op {
					o := make(g)
					o.Kind, o.Evidence = kind, evidence
					return o
				}
				// what differs between two rigs is the directory of the keys
				same := func(x socketOutcome, g *rig) socketOutcome {
					here := func(text string) string { return strings.ReplaceAll(text, g.Nodes[0].keys, "KEYS") }
					x.Plan.Summary, x.Plan.Op.NewSignerKeyFile = here(x.Plan.Summary), here(x.Plan.Op.NewSignerKeyFile)
					for i := range x.Plan.Warnings {
						x.Plan.Warnings[i] = here(x.Plan.Warnings[i])
					}
					return x
				}
				want := same(operate(t, here, here.S, op(here)), here)
				got := same(operate(t, there, socket(t, there.S), op(there)), there)
				if !reflect.DeepEqual(got, want) {
					t.Errorf("through the socket\n%s\nin the process\n%s", marshal(t, got), marshal(t, want))
				}
				if want.Prepare != "" || want.Execute != "" {
					t.Logf("prepare %q execute %q", want.Prepare, want.Execute)
				}
			})
		}
	}
}

// What the two ends carry, unset and set: each kind's operation, its plan and its result.
func TestSocketCarriesUnsetAndSet(t *testing.T) {
	t.Parallel()
	path, secret, f := serve(t, os.Getuid())
	c, err := control.Dial(path, secret)
	must(t, err)
	set := json.RawMessage(`{"why":"test"}`)
	for _, kind := range control.Kinds() {
		for _, raw := range []json.RawMessage{nil, set} {
			op := control.Op{Kind: kind, Evidence: raw}
			want := control.Plan{ID: "p1", Op: op, TypedData: raw}
			f.Plan = func(control.Op) (control.Plan, error) { return want, nil }
			got, err := c.Prepare(ctx, op)
			must(t, err)
			sent, err := f.LastOp()
			must(t, err)
			if !reflect.DeepEqual(sent, op) || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: sent %s, got %s", kind, marshal(t, sent), marshal(t, got))
			}
		}
	}
	for _, want := range []control.Result{{}, {Refusal: &contracts.CallError{Message: "m", Prefix: "state"}}} {
		f.Result = want
		got, err := c.Execute(ctx, "p1", nil)
		must(t, err)
		if !reflect.DeepEqual(got, want) || f.Executed[len(f.Executed)-1].Sig != nil {
			t.Fatalf("%+v %+v", got, f.Executed)
		}
	}
	for _, want := range []control.Status{{}, {Relayer: &control.RelayerStatus{ID: 1}, Bond: &control.BondStatus{},
		Participation: &control.Participation{}, Pause: &control.PauseStatus{}, Vault: &control.VaultStatus{},
		Mint: &control.MintStatus{}}} {
		f.StatusV = want
		got, err := c.Status(ctx)
		must(t, err)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s", marshal(t, got))
		}
	}
}
