//go:build replay

package archive

// The replayer on the real contracts and a real executor. The histories come from
// relayer/scripts/gen_replay_history.py; CI job `replay` runs both (never on a machine with a node's keys).
//
//	REPLAY_HISTORY=dir REPLAY_JAR=contract-executor.jar REPLAY_JDK=jdk11 go test -tags replay ./internal/archive

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

type history struct {
	Name, Address, Deployer, Sha256Classes string
	Classes                                []struct{ Name, Code string }
	Txs                                    []struct {
		Caller, Method string
		Params         []map[string]any
		Time           int64
		Ok             bool
	}
	Expect map[string]string
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	must(t, err)
	return b
}

func param(t *testing.T, m map[string]any) *general.Variant {
	t.Helper()
	for kind, v := range m {
		switch kind {
		case "s":
			return credits.VString(v.(string))
		case "d":
			return credits.VDecimal(v.(string))
		case "b":
			return &general.Variant{VByteArray: unhex(t, v.(string))}
		case "l":
			return credits.VLong(int64(v.(float64)))
		case "i":
			return credits.VInt(int32(v.(float64)))
		case "z":
			return credits.VBool(v.(bool))
		}
	}
	t.Fatalf("parameter %v", m)
	return nil
}

// amount is a decimal as the node's transaction carries it.
func amount(t *testing.T, s string) general.Amount {
	t.Helper()
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		t.Fatalf("amount %q", s)
	}
	whole := new(big.Int).Quo(r.Num(), r.Denom())
	frac := r.Sub(r, new(big.Rat).SetInt(whole))
	frac.Mul(frac, big.NewRat(1_000_000_000_000_000_000, 1))
	return general.Amount{Integral: int32(whole.Int64()), Fraction: frac.Num().Int64()}
}

// chainOf is the history as a node holds it.
func chainOf(t *testing.T, h history, target cert.Target) *world {
	t.Helper()
	w := newWorld(target)
	w.contract, w.deployer = [32]byte(unhex(t, h.Address)), [32]byte(unhex(t, h.Deployer))
	w.code, w.rows = nil, nil
	for _, c := range h.Classes {
		w.code = append(w.code, &general.ByteCodeObject{Name: c.Name, ByteCode: unhex(t, c.Code)})
	}
	for i, tx := range h.Txs {
		seq := w.block(tx.Time)
		w.times[seq] = tx.Time
		row0 := credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall,
			Source: [32]byte(unhex(t, tx.Caller)), Target: w.contract, Method: tx.Method, TimeMs: tx.Time}
		for _, p := range tx.Params {
			row0.Params = append(row0.Params, param(t, p))
		}
		switch {
		case i == 0:
			row0.Kind, row0.Method, row0.Params = credits.KindDeploy, "", nil
		case tx.Method == "payable":
			row0.Kind, row0.Method = credits.KindTransfer, ""
			row0.Amount, row0.UserFields = amount(t, *row0.Params[0].VBigDecimal), row0.Params[1].VByteArray
			row0.Params = nil
		}
		stateSeq := w.block(tx.Time)
		w.times[stateSeq] = tx.Time
		w.rows = append(w.rows, row{row0}, row{credits.ContractTx{ID: credits.TxID{Seq: stateSeq},
			Kind: credits.KindState, Source: w.contract, Target: w.contract, Success: tx.Ok, StartTx: row0.ID}})
	}
	return w
}

func parsed[T any](t *testing.T, parse func(string) ([]T, error), text string) []T {
	t.Helper()
	l, err := parse(text)
	must(t, err)
	return l
}

// The JVM and the community executor run under the confinement and the seccomp filter. It needs no history:
// CI runs it first.
func TestRealExecutorStartsConfined(t *testing.T) {
	jar, jdk := os.Getenv("REPLAY_JAR"), os.Getenv("REPLAY_JDK")
	if jar == "" || jdk == "" {
		if os.Getenv("REPLAY_REQUIRE") != "" {
			t.Fatal("REPLAY_JAR and REPLAY_JDK are needed")
		}
		t.Skip("no executor jar: set REPLAY_JAR and REPLAY_JDK (CI job replay)")
	}
	var alarms []string
	e, err := startExecutor(context.Background(), config.ReplayCfg{ExecutorJar: jar, JDK: jdk}, protected(t),
		func(name string, _ bool, details string) { alarms = append(alarms, name+": "+details) }, [32]byte{7}, nil)
	must(t, err)
	e.Close()
	if len(alarms) != 0 {
		t.Errorf("less isolation than expected: %v", alarms)
	}
}

func TestReplayRealContracts(t *testing.T) {
	dir, jar, jdk := os.Getenv("REPLAY_HISTORY"), os.Getenv("REPLAY_JAR"), os.Getenv("REPLAY_JDK")
	if dir == "" || jar == "" || jdk == "" {
		if os.Getenv("REPLAY_REQUIRE") != "" {
			t.Fatal("REPLAY_HISTORY, REPLAY_JAR and REPLAY_JDK are needed")
		}
		t.Skip("no executor jar: set REPLAY_HISTORY, REPLAY_JAR and REPLAY_JDK (CI job replay)")
	}
	sources := map[cert.Target][]Source{cert.TargetToken: {Burns, Credits}, cert.TargetExchange: {Debits},
		cert.TargetMint: {Orders}, cert.TargetCustody: {FalseClaims}}
	for target, list := range sources {
		name := contractNames[target]
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(dir, name+".json"))
			must(t, err)
			var h history
			must(t, json.Unmarshal(data, &h))
			w := chainOf(t, h, target)
			w.state = &fakeState{ // what the contract's getters show
				Burns:   parsed(t, contracts.ParseBurns, h.Expect["getBurnsFrom"]),
				Credits: parsed(t, contracts.ParseCredits, h.Expect["getCreditsFrom"]),
				Debits:  parsed(t, contracts.ParseDebits, h.Expect["getDebitsFrom"]),
				Orders:  parsed(t, contracts.ParseOrders, h.Expect["getOrdersFrom"]),
				Claims:  parsed(t, contracts.ParseFalseClaims, h.Expect["getFalseClaim"]),
			}
			snaps := parsed(t, func(s string) ([]contracts.Snapshot, error) {
				return contracts.ParseSnapshots(s, target)
			}, h.Expect["getSnapshot"])
			if len(snaps) == 0 {
				t.Fatal("no snapshot")
			}
			source := func(_ context.Context, _ cert.Target, period uint64) ([][32]byte, bool, error) {
				for _, s := range snaps {
					if s.Period == period {
						return s.Words, true, nil
					}
				}
				return nil, false, nil
			}
			cfg := config.ReplayCfg{ExecutorJar: jar, JDK: jdk, Classes: map[string]string{name: h.Sha256Classes}}
			st := openStore(t)
			r := NewReplayer(cfg, w, WithTargets(map[cert.Target][32]byte{target: w.contract}),
				WithSnapshots(source), WithCheckpoints(st), WithProtected(protected(t)))
			r.every = 3

			// the whole history, and again from a checkpoint: the getters answer as the contract does, and the
			// snapshot of the last hour is equal (compared inside Replay)
			check := func() ReplayState {
				t.Helper()
				ctx := context.Background()
				got, err := r.Replay(ctx, w.contract, never)
				must(t, err)
				defer got.Close()
				text, err := got.(*replayState).text(ctx, "getSnapshot")
				must(t, err)
				if !reflect.DeepEqual(parsed(t, func(s string) ([]contracts.Snapshot, error) {
					return contracts.ParseSnapshots(s, target)
				}, text), snaps) {
					t.Error("snapshots differ")
				}
				burns, err := got.Burns(ctx, 0, 100)
				same(t, name == "token", burns, w.state.Burns, err)
				claim, ok, err := got.FalseClaim(ctx, 0)
				if name == "custody" {
					must(t, err)
					if !ok || claim != w.state.Claims[0] {
						t.Errorf("false claim %v %+v", ok, claim)
					}
				}
				return got
			}
			first := check()
			if n := first.Transactions(); int(n) != len(h.Txs) {
				t.Errorf("%d of %d transactions", n, len(h.Txs))
			}
			check()

			// every record, harvested from the replay
			live := map[cert.Target]func(*contracts.Ten){
				cert.TargetToken:    func(ten *contracts.Ten) { ten.Token = liveToken{w: w} },
				cert.TargetExchange: func(ten *contracts.Ten) { ten.Exchange = liveExchange{w: w} },
				cert.TargetMint:     func(ten *contracts.Ten) { ten.Mint = liveMint{w: w} },
				cert.TargetCustody:  func(ten *contracts.Ten) { ten.Custody = liveCustody{w: w} },
			}
			var ten contracts.Ten
			live[target](&ten)
			a := New(openStore(t), nil, nil, func() contracts.Ten { return ten }, Options{Chain: w, Replayer: r,
				Bridge: bridgeKey, Contracts: map[cert.Target][32]byte{target: w.contract}})
			r.snapshots = source // the contract's, not those of the stand-in's getters
			for _, src := range list {
				ids := expectedIDs(w.state, src)
				if len(ids) == 0 {
					t.Fatalf("the scenario made no %s", src)
				}
				// only a snapshot of a later hour than a record's proves it: the records of the newest snapshot's
				// own hour wait for the next one
				newest := snaps[len(snaps)-1].Period
				n := 0
				for n < len(ids) && hourOf(t, h, w.state, src, ids[n]) < newest {
					n++
				}
				if n == 0 {
					t.Fatalf("no %s older than the newest snapshot", src)
				}
				got, err := a.Rebuild(context.Background(), src, ids[0], ids[n-1])
				must(t, err)
				if len(got) != n {
					t.Errorf("%s: %d rebuilt, %d kept by the contract", src, len(got), n)
				}
				if n < len(ids) {
					if _, err := a.Rebuild(context.Background(), src, ids[n], ids[n]); !errors.Is(err, ErrUnverified) {
						t.Errorf("%s %d, with no snapshot after it: %v", src, ids[n], err)
					}
				}
				t.Logf("%s: %d rebuilt, %d in the hour of the newest snapshot", src, n, len(ids)-n)
			}
		})
	}
}

func same[T any](t *testing.T, applies bool, got, want []T, err error) {
	t.Helper()
	if !applies {
		return
	}
	must(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("replayed %+v, the contract %+v", got, want)
	}
}

// hourOf is the hour of the record id: its own time, for an order that of the mint of its deposit.
func hourOf(t *testing.T, h history, s *fakeState, src Source, id uint64) uint64 {
	t.Helper()
	var ms int64 = -1
	switch src {
	case Burns:
		v, ok, _ := find(s.Burns, id, burnID)
		if ok {
			ms = v.TimeMs
		}
	case Credits:
		v, ok, _ := find(s.Credits, id, creditID)
		if ok {
			ms = v.TimeMs
		}
	case Debits:
		v, ok, _ := find(s.Debits, id, debitID)
		if ok {
			ms = v.TimeMs
		}
	case FalseClaims:
		v, ok, _ := find(s.Claims, id, claimID)
		if ok {
			ms = int64(v.ProvedAt)
		}
	case Orders:
		for _, tx := range h.Txs {
			if tx.Ok && tx.Method == "mint" && uint64(tx.Params[0]["l"].(float64)) == id {
				ms = tx.Time
			}
		}
	}
	if ms < 0 {
		t.Fatalf("no time for %s %d", src, id)
	}
	return uint64(ms) / hourMillis
}

func expectedIDs(s *fakeState, src Source) (ids []uint64) {
	switch src {
	case Burns:
		for _, r := range s.Burns {
			ids = append(ids, r.ID)
		}
	case Credits:
		for _, r := range s.Credits {
			ids = append(ids, r.ID)
		}
	case Debits:
		for _, r := range s.Debits {
			ids = append(ids, r.ID)
		}
	case Orders:
		for _, r := range s.Orders {
			ids = append(ids, r.DepositID)
		}
	case FalseClaims:
		for _, r := range s.Claims {
			ids = append(ids, r.FalseID)
		}
	}
	return ids
}
