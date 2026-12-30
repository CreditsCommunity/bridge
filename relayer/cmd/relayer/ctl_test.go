package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// runCtl runs "relayer ctl args" against f with stdin.
func runCtl(t *testing.T, f *controltest.Fake, stdin string, args ...string) (out, errOut string, code int) {
	t.Helper()
	var o, e bytes.Buffer
	code = ctl(ctx, args, strings.NewReader(stdin), &o, &e, func(string) (control.API, error) { return f, nil })
	return o.String(), e.String(), code
}

func has(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Fatalf("no %q in:\n%s", p, text)
		}
	}
}

func TestStatusHumanAndJSON(t *testing.T) {
	f := &controltest.Fake{StatusV: control.Status{
		Warnings:  []string{"the store is marked lost"},
		Relayer:   &control.RelayerStatus{ID: 7, Status: "Active"},
		Watchdog:  "ok",
		OpenMints: []uint64{12},
		LeavingBonds: []loops.ClearWait{{NodeWallet: "WaLLet", Why: "not due: 30 days have not passed",
			SinceMs: 1_700_000_000_000}},
	}}
	out, _, code := runCtl(t, f, "", "status")
	if code != 0 {
		t.Fatal(code)
	}
	has(t, out, "the store is marked lost", "Active", "7", "open mints", "12",
		"BondClear of WaLLet waits since 2023-11-14", "not due: 30 days have not passed")
	if strings.Index(out, "marked lost") > strings.Index(out, "Active") {
		t.Fatalf("the store's warning is not first:\n%s", out)
	}
	out, _, code = runCtl(t, f, "", "--json", "status")
	var got control.Status
	must(t, json.Unmarshal([]byte(out), &got))
	if code != 0 || got.Relayer.ID != 7 || got.Watchdog != "ok" {
		t.Fatalf("%d %s", code, out)
	}
}

func TestPendingShowsCertSigners(t *testing.T) {
	f := &controltest.Fake{PendingV: control.Pending{Certificates: []control.PendingCert{{Type: "Burn", Key: "3",
		Targets: []control.PendingTarget{{Target: "Custody", Signers: 1, Need: 2, State: "collecting"}}}}}}
	out, _, code := runCtl(t, f, "", "pending")
	if code != 0 {
		t.Fatal(code)
	}
	has(t, out, "Burn", "3", "Custody", "1/2", "collecting")
}

func TestAlignmentTable(t *testing.T) {
	yes, no := true, false
	var missing []string
	for i := range 12 {
		missing = append(missing, "k"+string(rune('a'+i)))
	}
	rows := []loops.Alignment{
		{Channel: "burns", Source: "Token", Target: "Custody", SourceCounter: 4, TargetCounter: 4, AccMatch: &yes},
		{Channel: "credits", Source: "Token", Target: "Exchange", SourceCounter: 2, TargetCounter: 2, AccMatch: &no},
		{Channel: "slashes", Source: "Bonds", Target: "Registry", SourceCounter: 20, TargetCounter: 8, Lag: 12, Missing: missing},
	}
	f := &controltest.Fake{AlignmentV: rows}
	out, _, code := runCtl(t, f, "", "alignment")
	if code != 0 {
		t.Fatal(code)
	}
	lines := map[string][]string{}
	for _, l := range strings.Split(out, "\n") {
		if w := strings.Fields(l); len(w) > 0 {
			lines[w[0]] = w
		}
	}
	// channel source counter target counter lag acc missing
	if got := lines["burns"]; len(got) < 7 || got[6] != "yes" {
		t.Fatal(out)
	}
	if got := lines["credits"]; len(got) < 7 || got[6] != "NO" {
		t.Fatal(out)
	}
	if got := lines["slashes"]; len(got) < 7 || got[6] != "-" || got[5] != "12" {
		t.Fatal(out)
	}
	has(t, out, "ka", "kj", "2 more")
	if strings.Contains(out, "kk") {
		t.Fatal("more than 10 missing keys:", out)
	}
	out, _, _ = runCtl(t, f, "", "alignment", "--json")
	var back []loops.Alignment
	must(t, json.Unmarshal([]byte(out), &back))
	if !reflect.DeepEqual(back, rows) {
		t.Fatalf("round trip: %s", out)
	}
}

func TestResendArgs(t *testing.T) {
	f := &controltest.Fake{}
	_, _, code := runCtl(t, f, "", "resend", "burns", "--key", "120", "--key", "122", "--yes")
	op, err := f.LastOp()
	must(t, err)
	if code != 0 || op.Kind != "resend" || op.Channel != "burns" || !reflect.DeepEqual(op.Keys, []string{"120", "122"}) {
		t.Fatalf("%d %+v", code, op)
	}
	runCtl(t, f, "", "--yes", "resend", "burns")
	op, _ = f.LastOp()
	if op.Channel != "burns" || len(op.Keys) != 0 {
		t.Fatalf("%+v", op)
	}
}

func TestPauseShowsPlanAndAsks(t *testing.T) {
	ev := filepath.Join(t.TempDir(), "ev.json")
	must(t, os.WriteFile(ev, []byte(`{"why":"x"}`), 0o600))
	f := &controltest.Fake{Plan: func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p9", Op: op, Summary: "pause Token and the vault", Warnings: []string{"careful"},
			Calls: []control.PlannedCall{{Chain: "Credits", Contract: "Token", Method: "pause", MaxFee: "0.1"}}}, nil
	}}
	out, _, code := runCtl(t, f, "n\n", "pause", "--evidence", ev)
	if code != 3 || len(f.Executed) != 0 {
		t.Fatalf("%d %v", code, f.Executed)
	}
	has(t, out, "pause Token and the vault", "careful", "Token", "pause", "0.1")
	op, _ := f.LastOp()
	if op.Kind != "pause" || op.Contract != "all" || string(op.Evidence) != `{"why":"x"}` {
		t.Fatalf("%+v", op)
	}
	_, _, code = runCtl(t, f, "y\n", "pause", "--evidence", "auto", "--contract", "vault")
	op, _ = f.LastOp()
	if code != 0 || len(f.Executed) != 1 || f.Executed[0].PlanID != "p9" || op.Contract != "vault" || op.Evidence != nil {
		t.Fatalf("%d %v %+v", code, f.Executed, op)
	}
	if _, _, code = runCtl(t, f, "", "pause"); code != 1 {
		t.Fatal("pause without evidence:", code)
	}
}

// What the members signed is on the screen before the question.
func TestUnpauseShowsThePublishedMessages(t *testing.T) {
	f := &controltest.Fake{Plan: func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p1", Op: op, Summary: "sign", Published: []string{"unfounded true, signed by 0xaa"}}, nil
	}}
	out, _, code := runCtl(t, f, "n\n", "unpause")
	if code != 3 {
		t.Fatal(code)
	}
	at, ask := strings.Index(out, "unfounded true, signed by 0xaa"), strings.Index(out, "[y/N]")
	if at < 0 || ask < at {
		t.Fatal(out)
	}
}

func TestYesSkipsPrompt(t *testing.T) {
	f := &controltest.Fake{}
	out, _, code := runCtl(t, f, "", "--yes", "lock-bond")
	if code != 0 || len(f.Executed) != 1 || strings.Contains(out, "[y/N]") {
		t.Fatalf("%d %v %s", code, f.Executed, out)
	}
}

func TestVoteArgs(t *testing.T) {
	f := &controltest.Fake{}
	runCtl(t, f, "", "--yes", "vote", "application", "4", "yes")
	op, _ := f.LastOp()
	if op.Kind != "vote-application" || op.ID != 4 || !op.Yes {
		t.Fatalf("%+v", op)
	}
	runCtl(t, f, "", "--yes", "vote", "proposal", "5", "no")
	op, _ = f.LastOp()
	if op.Kind != "vote-proposal" || op.ID != 5 || op.Yes {
		t.Fatalf("%+v", op)
	}
	for _, bad := range [][]string{{"vote", "proposal", "5", "maybe"}, {"vote", "x", "5", "yes"}, {"vote", "proposal", "-1", "yes"}} {
		if _, _, code := runCtl(t, f, "", bad...); code != 1 {
			t.Fatal(bad, code)
		}
	}
}

func TestProposeExecuteArgs(t *testing.T) {
	f := &controltest.Fake{}
	runCtl(t, f, "", "--yes", "propose", "cap", "", "30000|6000")
	op, _ := f.LastOp()
	if op.Kind != "propose" || op.ProposalKind != "cap" || op.Key != "" || op.Value != "30000|6000" {
		t.Fatalf("%+v", op)
	}
	runCtl(t, f, "", "--yes", "execute", "8")
	op, _ = f.LastOp()
	if op.Kind != "execute" || op.ID != 8 {
		t.Fatalf("%+v", op)
	}
}

func TestEveryCommandMakesItsOp(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	must(t, os.WriteFile(file, []byte("abc"), 0o600))
	claim := filepath.Join(dir, "claim.json")
	must(t, os.WriteFile(claim, []byte(`{"withdrawalId":"1"}`), 0o600))
	sigs := filepath.Join(dir, "sigs")
	must(t, os.WriteFile(sigs, []byte("0x01\n0x02\n"), 0o600))
	a := "0x1111111111111111111111111111111111111111"
	b := "0x2222222222222222222222222222222222222222"
	for _, c := range []struct {
		args []string
		want control.Op
	}{
		{[]string{"unpause", "--unfounded", "--contract", "token"}, control.Op{Kind: "unpause", Unfounded: true, Contract: "token"}},
		{[]string{"unpause", "--replace"}, control.Op{Kind: "unpause", Replace: true, Contract: "all"}},
		{[]string{"attach-reserve-list", "3", file}, control.Op{Kind: "attach-reserve-list", ID: 3, Payload: "abc"}},
		{[]string{"deliver-cs"}, control.Op{Kind: "deliver-cs"}},
		{[]string{"deliver-cs", "w"}, control.Op{Kind: "deliver-cs", Wallet: "w"}},
		{[]string{"leave", "--no-wallet-sig"}, control.Op{Kind: "leave", NoWalletSig: true}},
		{[]string{"leave", "--give-up-epoch"}, control.Op{Kind: "leave", GiveUpEpoch: true}},
		{[]string{"withdraw-bond"}, control.Op{Kind: "withdraw-bond"}},
		{[]string{"withdraw-bond-deposit"}, control.Op{Kind: "withdraw-bond-deposit"}},
		{[]string{"release-excess-bond"}, control.Op{Kind: "release-excess-bond"}},
		{[]string{"set-signature-url", "https://x/y"}, control.Op{Kind: "set-signature-url", URL: "https://x/y"}},
		{[]string{"cancel-application"}, control.Op{Kind: "cancel-application"}},
		{[]string{"appeal", "2", "--evidence", file}, control.Op{Kind: "appeal", ID: 2,
			Value: hexutil.Encode(crypto.Keccak256([]byte("abc")))}},
		{[]string{"return-slash", "2"}, control.Op{Kind: "return-slash", ID: 2}},
		{[]string{"sign-whitelist", a + "," + b}, control.Op{Kind: "sign-whitelist", Members: []string{a, b}}},
		{[]string{"sign-whitelist", a, "--replace"}, control.Op{Kind: "sign-whitelist", Members: []string{a}, Replace: true}},
		{[]string{"sign-founder-removal", a, "--replace"}, control.Op{Kind: "sign-founder-removal", Members: []string{a},
			Replace: true}},
		{[]string{"sign-founder-removal-cancel", a, "--replace"}, control.Op{Kind: "sign-founder-removal-cancel",
			Members: []string{a}, Replace: true}},
		{[]string{"sign-founder-removal", a}, control.Op{Kind: "sign-founder-removal", Members: []string{a}}},
		{[]string{"sign-founder-removal-cancel", a}, control.Op{Kind: "sign-founder-removal-cancel", Members: []string{a}}},
		{[]string{"why", "Burn", "3", "Custody"}, control.Op{Kind: "why", ProposalKind: "Burn", Key: "3", Value: "Custody"}},
		{[]string{"prove-false-claim", claim, "--signatures", sigs}, control.Op{Kind: "prove-false-claim",
			Payload: `{"withdrawalId":"1"}`, Members: []string{"0x01", "0x02"}}},
	} {
		f := &controltest.Fake{}
		in := ""
		if c.args[0] == "prove-false-claim" {
			in = "y\n"
		}
		_, errOut, code := runCtl(t, f, in, append([]string{"--yes"}, c.args...)...)
		op, err := f.LastOp()
		if code != 0 || err != nil || !reflect.DeepEqual(op, c.want) {
			t.Errorf("%v: %d %s %+v", c.args, code, errOut, op)
		}
	}
}

func TestProveFalseClaimAlwaysAsks(t *testing.T) {
	dir := t.TempDir()
	claim, sigs := filepath.Join(dir, "claim.json"), filepath.Join(dir, "sigs")
	must(t, os.WriteFile(claim, []byte(`{}`), 0o600))
	must(t, os.WriteFile(sigs, []byte("0x01\n"), 0o600))
	f := &controltest.Fake{}
	_, _, code := runCtl(t, f, "", "--yes", "prove-false-claim", claim, "--signatures", sigs)
	if code != 3 || len(f.Executed) != 0 {
		t.Fatal(code, f.Executed)
	}
}

// signing is the plan of a command that needs the Polygon wallet's signature.
func signing(op control.Op) (control.Plan, error) {
	return control.Plan{ID: "p1", Op: op, Summary: op.Kind, TypedData: json.RawMessage(`{"primaryType":"Leave"}`),
		ExpectedSigner: common.HexToAddress("0x33").Hex()}, nil
}

func TestLeavePrintsTypedDataThenTakesSig(t *testing.T) {
	sig := "0x" + strings.Repeat("ab", 65)
	f := &controltest.Fake{Plan: signing}
	out, _, code := runCtl(t, f, sig+"\ny\n", "leave")
	if code != 0 || len(f.Executed) != 1 || hexutil.Encode(f.Executed[0].Sig) != sig {
		t.Fatalf("%d %v %s", code, f.Executed, out)
	}
	has(t, out, `"primaryType":"Leave"`, common.HexToAddress("0x33").Hex(), "eth_signTypedData_v4")
	// with the signature given, and to a file
	file := filepath.Join(t.TempDir(), "typed.json")
	_, _, code = runCtl(t, f, "", "--yes", "leave", "--wallet-sig", sig, "--typed-data-out", file)
	data, err := os.ReadFile(file)
	if code != 0 || err != nil || string(data) != `{"primaryType":"Leave"}` || len(f.Executed) != 2 {
		t.Fatal(code, err, string(data))
	}
	// --yes does not make a signature up
	out, _, code = runCtl(t, f, "", "--yes", "leave")
	if code != 3 || len(f.Executed) != 2 {
		t.Fatal(code, out)
	}
	if _, _, code = runCtl(t, f, "", "--yes", "leave", "--wallet-sig", "0x12"); code != 1 {
		t.Fatal("short signature:", code)
	}
}

func TestSetReturnAndRotateTypedData(t *testing.T) {
	sig := "0x" + strings.Repeat("cd", 65)
	f := &controltest.Fake{Plan: signing}
	out, _, code := runCtl(t, f, "\n", "set-return", "Abc")
	op, _ := f.LastOp()
	if code != 3 || op.Kind != "set-return" || op.CsReturn != "Abc" || len(f.Executed) != 0 {
		t.Fatalf("%d %+v", code, op)
	}
	has(t, out, `"primaryType":"Leave"`)
	_, _, code = runCtl(t, f, "", "--yes", "rotate-signer", "--new-key", "/k/new", "--wallet-sig", sig)
	op, _ = f.LastOp()
	if code != 0 || op.Kind != "rotate-signer" || op.NewSignerKeyFile != "/k/new" || len(f.Executed) != 1 {
		t.Fatalf("%d %+v", code, op)
	}
}

func TestRefusalExitCode2(t *testing.T) {
	f := &controltest.Fake{Result: control.Result{Refusal: &contracts.CallError{Prefix: "time", Message: "time: 7 days"},
		Sent: []control.SentCall{{Contract: "Registry", Method: "cancelApplication", Outcome: "refused"}}}}
	out, errOut, code := runCtl(t, f, "", "--yes", "cancel-application")
	if code != 2 {
		t.Fatal(code)
	}
	has(t, out+errOut, "time: 7 days", "refused")
	out, _, code = runCtl(t, f, "", "--yes", "--json", "cancel-application")
	var r control.Result
	must(t, json.Unmarshal([]byte(out), &r))
	if code != 2 || r.Refusal == nil || r.Refusal.Prefix != "time" {
		t.Fatal(code, out)
	}
	f = &controltest.Fake{ExecErr: errors.New("control: the state changed")}
	if _, _, code = runCtl(t, f, "", "--yes", "lock-bond"); code != 1 {
		t.Fatal(code)
	}
}

func TestTextFromOutsideLosesControlCharacters(t *testing.T) {
	f := &controltest.Fake{Plan: func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p", Op: op, Summary: "a\x1b[2Jb", Warnings: []string{"x\nDONE: y‮z"}}, nil
	}}
	out, _, _ := runCtl(t, f, "n\n", "lock-bond")
	if strings.ContainsAny(out, "\x1b‮") || strings.Contains(out, "\nDONE") {
		t.Fatalf("%q", out)
	}
}

func TestStatusSaysWhichCheckWaits(t *testing.T) {
	f := &controltest.Fake{StatusV: control.Status{Watchdog: "unknown",
		Waits: []loops.Wait{{Check: "mints", SinceMs: 1_700_000_000_000, Why: "mint records at 7 of 9"}}}}
	out, _, code := runCtl(t, f, "", "status")
	if code != 0 {
		t.Fatal(code)
	}
	has(t, out, "mints", "mint records at 7 of 9")
}

func TestWalletHoldArgs(t *testing.T) {
	for _, x := range []struct {
		args []string
		want control.Op
	}{
		{[]string{"--yes", "wallet-hold"}, control.Op{Kind: "wallet-hold"}},
		{[]string{"--yes", "wallet-hold", "--for", "45m"}, control.Op{Kind: "wallet-hold", Value: "45m"}},
		{[]string{"--yes", "wallet-release"}, control.Op{Kind: "wallet-release"}},
	} {
		f := &controltest.Fake{}
		_, errOut, code := runCtl(t, f, "", x.args...)
		if code != 0 || len(f.Prepared) != 1 || !reflect.DeepEqual(f.Prepared[0], x.want) {
			t.Fatal(x.args, code, errOut, f.Prepared)
		}
	}
	f := &controltest.Fake{StatusV: control.Status{WalletHeldUntilMs: 1_900_000_000_000, ClaimsWaiting: 5,
		Queue: &control.QueueStatus{Waiting: 3, USDC: "1250.5"}}}
	out, _, code := runCtl(t, f, "", "status")
	if code != 0 {
		t.Fatal(code)
	}
	has(t, out, "node wallet held", "2030-03-17 17:46 UTC", "wallet-release",
		"vault queue: 3 claims waiting, 1250.5 USDC", "withdrawals signed and not claimed: 5")
}

func TestAcceptIncidentAsksForTheID(t *testing.T) {
	plan := func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p1", Op: op, Summary: "accept incident"}, nil
	}
	args := []string{"accept-incident", "burn-record-differs", "41", "--reason", "colluders removed"}
	for _, c := range []struct {
		extra []string
		input string
		code  int
	}{{nil, "41\n", 0}, {nil, "y\n", 3}, {[]string{"--yes"}, "", 3}, {[]string{"--yes"}, "4\n", 3},
		{[]string{"--yes"}, "41\n", 0}} {
		f := &controltest.Fake{Plan: plan}
		_, _, code := runCtl(t, f, c.input, append(c.extra, args...)...)
		if code != c.code || (len(f.Executed) == 1) != (c.code == 0) {
			t.Fatal(c, code, f.Executed)
		}
		op, err := f.LastOp()
		if err != nil || op.Check != "burn-record-differs" || op.ID != 41 || op.Reason != "colluders removed" {
			t.Fatal(op, err)
		}
	}
	f := &controltest.Fake{}
	if _, _, code := runCtl(t, f, "", "accept-incident", "mint-hash", "3"); code != 1 || len(f.Prepared) != 0 {
		t.Fatal("without a reason", f.Prepared)
	}
	if _, _, code := runCtl(t, f, "", "--yes", "accept-incident", "mint-hash", "3", "--undo"); code != 0 ||
		f.Prepared[0].Kind != "undo-incident" {
		t.Fatal("undo", f.Prepared)
	}
}

func TestIncidentsList(t *testing.T) {
	f := &controltest.Fake{IncidentsV: []loops.Incident{{Check: "mint-hash", ID: 3, Accepted: true,
		Reason: "paid\x1b[2Jback", AcceptedAtMs: 1, FirstSeenMs: 1, Values: map[string]string{"minted": "0x01"}}}}
	out, _, code := runCtl(t, f, "", "incidents")
	if code != 0 || !strings.Contains(out, "mint-hash 3") || !strings.Contains(out, "0x01") ||
		strings.Contains(out, "\x1b") {
		t.Fatal(code, out)
	}
}

// Why activateBootstrap is not sent is said by status and by pending.
func TestStatusAndPendingSayWhomTheActivationWaitsFor(t *testing.T) {
	wait := &loops.BootWaiting{NotApplied: []string{"WaLLet5"}, Strangers: []uint64{9}, Unlisted: 2,
		Applicants: []loops.BootMissing{{ID: 4, Missing: []string{"trusted", "full node"}}}}
	for _, command := range []string{"status", "pending"} {
		for _, c := range []struct {
			wait *loops.BootWaiting
			says []string
		}{
			{wait, []string{"activateBootstrap is not sent", "founder WaLLet5 has not applied",
				"applicant 4: trusted, full node", "applicant 9 is qualified and not on the list", "not on the list: 2"}},
			{&loops.BootWaiting{NoList: true}, []string{"activateBootstrap is not sent", "relayer.founders is empty"}},
		} {
			f := &controltest.Fake{StatusV: control.Status{Bootstrap: c.wait}, PendingV: control.Pending{Bootstrap: c.wait}}
			out, _, code := runCtl(t, f, "", command)
			if code != 0 {
				t.Fatal(command, code)
			}
			has(t, out, c.says...)
		}
	}
}
