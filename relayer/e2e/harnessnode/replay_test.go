//go:build e2enode && replay

// A contract history taken from the harness node, replayed by internal/archive on an executor of its own (spec 7.10):
//
//	HARNESS_JAR=... HARNESS_JDK=... CREDITS_NODE=... go test -tags 'e2enode replay' -run TestReplay ./e2e/harnessnode
package harnessnode_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// deployToken deploys Token with deploy10's deployer (a wave-2 contract: any signer set hash will do for its history)
// and returns its address and the hash of its classes.
func deployToken(t *testing.T, addr string, key signer, registry [32]byte) (token [32]byte, classes string) {
	t.Helper()
	const script = `
import contextlib, json, sys, tempfile
sys.path.insert(0, "..")
import deploy10, build
host, port = deploy10.check_api(sys.argv[1])
deploy10.check_test_chain(host, port)
with tempfile.TemporaryDirectory() as tmp, contextlib.redirect_stdout(sys.stderr):
    d = deploy10.Deployer(host, port, deploy10.load_key(sys.argv[2]), build.head_commit(), tmp)
    consts = deploy10.check_consts(["USDC_TOKEN=" + sys.argv[3], "REGISTRY_KEY=" + sys.argv[4], "SET0_HASH=0x" + "11" * 32])
    address = d.deploy("CsUsdcToken", deploy10.contract_consts("CsUsdcToken", consts))
    report = json.load(open(tmp + "/CsUsdcToken/report.json"))
print(json.dumps({"address": address, "classes": report["sha256_classes"]}))
`
	file := filepath.Join(t.TempDir(), "deployer.key")
	if err := os.WriteFile(file, []byte(base58.Encode(key.key)), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	cmd := exec.Command("python3", "-c", script, addr, file, usdc, base58.Encode(registry[:]))
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("deploy of Token: %v", err)
	}
	var out struct{ Address, Classes string }
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("%q: %v", stdout.String(), err)
	}
	b, err := base58.Decode(out.Address)
	if err != nil || len(b) != 32 {
		t.Fatalf("address %q", out.Address)
	}
	return [32]byte(b), out.Classes
}

// protected is a relayer's own files, which the replay executor must be kept from.
func protected(t *testing.T) archive.Protected {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"keys", "db", "public", "control"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var c config.Config
	c.Keys.Dir = filepath.Join(root, "keys")
	c.Store.Path = filepath.Join(root, "db", "store.db")
	c.Publish.Dir = filepath.Join(root, "public")
	c.Control.Socket = filepath.Join(root, "control", "ctl.sock")
	return archive.ProtectedPaths(c)
}

func TestReplayHarnessNodeHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	key := signer{ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, 32))}
	wallet := key.Public()
	addr := startNode(t, wallet)
	registry, _ := deployWave1(t, addr, key)
	token, classes := deployToken(t, addr, key, registry)
	node := credits.Dial(addr, 2*time.Minute)

	maxFee := credits.EncodeMaxFee(0.1)
	send := func(build func(inner uint64) (*api.Transaction, error)) credits.SendResult {
		t.Helper()
		res, err := node.Send(ctx, key, build)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	call := func(method string, params ...*general.Variant) credits.SendResult {
		t.Helper()
		return send(func(inner uint64) (*api.Transaction, error) {
			return credits.NewCall(key, inner, token, method, params, maxFee, time.Now())
		})
	}
	spender := credits.VString(base58.Encode(registry[:]))
	// two calls that change the state, one that throws and a payment Token refuses
	if r := call("register"); r.Code != 0 {
		t.Fatalf("register: %+v", r)
	}
	// 0: an allowance above 0 needs a balance, which only a certificate gives
	approved := call("approve", spender, credits.VDecimal("0"))
	if approved.Code != 0 {
		t.Fatalf("approve: %+v", approved)
	}
	if r := call("burn", credits.VDecimal("1")); r.Code != 1 {
		t.Fatalf("burn: %+v", r)
	}
	if r := send(func(inner uint64) (*api.Transaction, error) {
		return credits.NewTextTransfer(key, inner, token, 3*cs, []byte("bond"), maxFee, time.Now())
	}); r.Code != 1 {
		t.Fatalf("payment to Token: %+v", r)
	}

	snapshot := func() []contracts.Snapshot {
		t.Helper()
		v, err := node.Read(ctx, wallet, token, "getSnapshot")
		if err != nil || v.VString == nil {
			t.Fatalf("getSnapshot: %v, %v", v, err)
		}
		s, err := contracts.ParseSnapshots(*v.VString, cert.TargetToken)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}()
	compared := 0
	known := func(_ context.Context, _ cert.Target, period uint64) ([][32]byte, bool, error) {
		for _, s := range snapshot {
			if s.Period == period {
				compared++
				return s.Words, true, nil
			}
		}
		return nil, false, nil
	}
	cfg := config.ReplayCfg{ExecutorJar: os.Getenv("HARNESS_JAR"), JDK: os.Getenv("HARNESS_JDK"),
		Classes: map[string]string{"token": classes}}
	replayer := archive.NewReplayer(cfg, node, archive.WithTargets(map[cert.Target][32]byte{cert.TargetToken: token}),
		archive.WithSnapshots(known), archive.WithProtected(protected(t)))
	var applied []string
	var stateSeqs []int64
	state, err := replayer.Replay(ctx, token, func(s archive.ReplayState) bool {
		method, _, ok, seq := s.Applied()
		if ok {
			applied, stateSeqs = append(applied, method), append(stateSeqs, seq)
		}
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if state.Transactions() != 5 {
		t.Errorf("%d transactions of the deploy and four others", state.Transactions())
	}
	// the deploy has no method; only what succeeded on chain changes the state, in the block of its state row
	if !reflect.DeepEqual(applied, []string{"", "register", "approve"}) || stateSeqs[len(stateSeqs)-1] != approved.StateID.Seq {
		t.Errorf("applied %q in blocks %v, approve's state in %d", applied, stateSeqs, approved.StateID.Seq)
	}
	if len(snapshot) == 0 || compared == 0 {
		t.Errorf("no snapshot was compared (%d of the contract)", len(snapshot))
	}
}
