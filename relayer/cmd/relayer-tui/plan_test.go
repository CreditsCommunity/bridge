package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

func withPlan(p control.Plan) *fake {
	f := newFake()
	f.Plan = func(op control.Op) (control.Plan, error) {
		p := p
		p.ID, p.Op = "p1", op
		return p, nil
	}
	return f
}

func TestThePlanIsShownAsCtlShowsItAndTheDefaultIsNo(t *testing.T) {
	f := withPlan(control.Plan{Summary: "pause Token and vault and publish the evidence",
		Calls: []control.PlannedCall{{Chain: "Credits", Contract: "Token", Method: "pause", Args: []string{"operator"},
			MaxFee: "0.1"}, {Chain: "Polygon", Contract: "vault", Method: "pause"}},
		Published: []string{"unpause 1: x, signed by 0xab"}, Warnings: []string{"the watchdog finds nothing"}})
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.has("pause Token and vault and publish the evidence", "Credits Token.pause(operator), max fee 0.1 CS",
		"Polygon vault.pause()", "signed and published so far:", "unpause 1: x, signed by 0xab",
		"WARNING: the watchdog finds nothing", "proceed? [y/N]")
	x.press("enter")
	x.has("not confirmed: nothing was sent")
	for _, no := range []string{"n", "esc", "Y"} {
		x.press("ctrl+p", no)
		if x.executed() != 0 {
			t.Fatal(no, "executed")
		}
		x.press("esc")
	}
	// a paste is not an answer
	x.press("ctrl+p")
	x.paste("y")
	if x.executed() != 0 {
		t.Fatal("a paste confirmed")
	}
	x.yes()
	x.press("y", "enter", "y")
	if x.executed() != 1 {
		t.Fatal("executed", x.executed())
	}
}

func TestALongPlanIsReadToItsEndBeforeYes(t *testing.T) {
	p := control.Plan{Summary: "many"}
	for i := range 60 {
		p.Calls = append(p.Calls, control.PlannedCall{Chain: "Credits", Contract: "Bonds", Method: "payReserve",
			Args: []string{fmt.Sprint(i)}})
	}
	p.Warnings = []string{"the last line"}
	f := withPlan(p)
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	if x.executed() != 0 {
		t.Fatal("confirmed without reading to the end")
	}
	x.has("scroll to the end")
	// a jump to the end has not shown what is between
	x.press("end")
	x.has("WARNING: the last line")
	x.yes()
	if x.executed() != 0 {
		t.Fatal("a jump counted as read")
	}
	x.press("home")
	for range 10 {
		x.press("pgdown")
	}
	x.yes()
	if x.executed() != 1 {
		t.Fatal("not executed")
	}
}

func TestProveFalseClaimNeedsTheWordTyped(t *testing.T) {
	dir := t.TempDir()
	claim, sigs := dir+"/claim.json", dir+"/sigs.txt"
	for name, data := range map[string]string{claim: "{}", sigs: "0x01\n0x02\n"} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("i", "f")
	x.typ(claim)
	x.press("enter")
	x.typ(sigs)
	x.press("enter")
	op, _ := f.LastOp()
	if op.Kind != "prove-false-claim" || op.Payload != "{}" || len(op.Members) != 2 {
		t.Fatalf("%+v", op)
	}
	x.has("type yes")
	x.press("y", "enter")
	if x.executed() != 0 {
		t.Fatal("y alone confirmed a proof")
	}
	x.press("ctrl+s") // the form is still there
	x.typ("yes")
	x.press("enter")
	if x.executed() != 1 {
		t.Fatal("not executed", x.view())
	}
}

func TestAcceptingAnIncidentNeedsItsNumberTyped(t *testing.T) {
	f := newFake()
	x := start(t, f, 80, 24)
	x.press("i", "a")
	x.typ("why")
	x.press("ctrl+s")
	x.has("type the id 41")
	x.press("y", "enter")
	if x.executed() != 0 {
		t.Fatal("y accepted an incident")
	}
	x.press("ctrl+s")
	x.typ("41")
	x.press("enter")
	if x.executed() != 1 {
		t.Fatal("not executed")
	}
}

func TestAnExpiredPlanIsNotSent(t *testing.T) {
	f := withPlan(control.Plan{Summary: "s", ExpiresAtMs: t0.Add(10 * time.Minute).UnixMilli()})
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.advance(11 * time.Minute)
	x.has("the plan expired") // without a key: the question is gone
	x.lacks("proceed?")
	x.press("y")
	x.has("the plan expired", "nothing was sent")
	if x.executed() != 0 || len(f.Prepared) != 1 {
		t.Fatal("sent or prepared again", x.executed(), len(f.Prepared))
	}
}

func TestARefusedPlanSaysSoAndIsNotSentAgain(t *testing.T) {
	f := newFake()
	f.execErr = errors.New("control: the state the plan was built on changed: prepare it again")
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	x.has("the state the plan was built on changed", "Nothing is sent again by itself")
	x.lacks("UNKNOWN")
	x.press("y", "enter")
	for range 100 {
		x.advance(time.Second)
	}
	if x.executed() != 1 || len(f.Prepared) != 1 {
		t.Fatal(x.executed(), len(f.Prepared))
	}
}

func TestARefusalOfAContract(t *testing.T) {
	f := newFake()
	f.Result = control.Result{Sent: []control.SentCall{{Contract: "Token", Method: "pause", Outcome: control.Refused,
		Detail: "too soon"}}, Refusal: &contractRefusal}
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	x.has("Token.pause: refused too soon", "refused by the contract: too soon", "reason word: soon")
}

func TestAnUnknownOutcomeIsShownAsUnknown(t *testing.T) {
	f := newFake()
	f.Result = control.Result{Sent: []control.SentCall{
		{Contract: "Token", Method: "pause", Outcome: control.Sent},
		{Contract: "vault", Method: "pause", Outcome: control.Unknown, Detail: "no answer"}},
		Note: "the outcome is not known: read the chain before sending it again"}
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	x.has("OUTCOME NOT KNOWN", "vault.pause: unknown no answer", "Token.pause: sent")
	x.lacks("done", "failed")
}

func TestALostAnswerOfAnExecuteIsUnknown(t *testing.T) {
	f := newFake()
	f.execErr = transportError()
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	x.has("OUTCOME NOT KNOWN", "read the chain before sending it again")
	x.lacks("done", "failed", "not executed")
}

func TestTheWalletSignature(t *testing.T) {
	f := withPlan(control.Plan{Summary: "leave", TypedData: []byte(`{"primaryType":"Leave"}`),
		ExpectedSigner: "0xCold"})
	x := start(t, f, 80, 24)
	x.press("m")
	x.press("a")
	x.typ("Leave")
	x.press("enter", "ctrl+s")
	x.has("0xCold", "eth_signTypedData_v4", `"primaryType"`, "signature (0x..., empty to stop)")
	path := regexp.MustCompile(`written to\s+(\S+)`).FindStringSubmatch(x.view())
	if path == nil {
		t.Fatal("no path shown:", x.view())
	}
	data, err := os.ReadFile(path[1])
	if err != nil || string(data) != `{"primaryType":"Leave"}` {
		t.Fatal(string(data), err)
	}
	if info, err := os.Stat(path[1]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("mode", err)
	}
	x.paste("0x1234")
	x.press("enter")
	x.has("65 bytes in 0x hex")
	x.press("y")
	if x.executed() != 0 {
		t.Fatal("executed without a signature")
	}
	for range 10 {
		x.press("backspace")
	}
	sig := make([]byte, 65)
	sig[64] = 27
	x.paste(hexutil.Encode(sig) + "\n")
	x.press("enter")
	x.has("proceed? [y/N]")
	x.yes()
	if x.executed() != 1 || len(f.Executed[0].Sig) != 65 {
		t.Fatal("not executed with the signature")
	}
}

func TestNoSignatureSendsNothing(t *testing.T) {
	f := withPlan(control.Plan{Summary: "leave", TypedData: []byte(`{}`), ExpectedSigner: "0xCold"})
	x := start(t, f, 80, 24)
	x.press("ctrl+p", "enter")
	x.has("not signed: nothing was sent")
	if x.executed() != 0 {
		t.Fatal("executed")
	}
}

// Every operation of ctl is in the searchable list, with a form that makes it.
func TestEveryOperationIsReachable(t *testing.T) {
	dir := t.TempDir()
	in := dir + "/in"
	if err := os.WriteFile(in, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	kinds := append(console.Operations(), "lock-bond")
	// what ctl accepts
	for _, k := range strings.Fields("pause unpause vote-application vote-proposal propose execute attach-reserve-list " +
		"prove-false-claim deliver-cs leave withdraw-bond withdraw-bond-deposit release-excess-bond lock-bond " +
		"set-return rotate-signer set-signature-url cancel-application appeal return-slash pay-reserve " +
		"sign-whitelist sign-founder-removal sign-founder-removal-cancel wallet-hold wallet-release " +
		"accept-incident undo-incident resend why") {
		found := false
		for _, o := range operations() {
			found = found || o.Op == k
		}
		if !found {
			t.Error("ctl's", k, "is not in the list")
		}
	}
	if len(operations()) != len(kinds) {
		t.Fatal(len(operations()), "operations for", len(kinds))
	}
	for _, o := range operations() {
		f := newFake()
		x := start(t, f, 80, 24)
		x.press("a")
		x.typ(o.Op)
		x.press("enter")
		// fill what each field takes: a choice, a path or a number
		for _, fd := range o.Fields {
			switch {
			case fd.Type == "select":
				x.press("right")
				if fd.Name == "source" { // back to "auto", the first choice
					x.press("left")
				}
			case fd.Type == "check":
			case fd.Type == "file" || fd.Name == "new-key":
				if o.Op != "pause" {
					x.typ(in)
				}
			case fd.Name == "id":
				x.typ("4")
			case fd.Name == "reason" && o.Op == "pause":
			default:
				x.typ("v")
			}
			x.press("tab")
		}
		if len(o.Fields) > 0 {
			x.press("ctrl+s")
		}
		op, err := f.LastOp()
		if err != nil || op.Kind != o.Op {
			t.Errorf("%s: %+v %v\n%s", o.Op, op, err, x.view())
		}
	}
}

func TestAnExecuteThatNeverLeftSaysSo(t *testing.T) {
	f := newFake()
	f.execErr = notSent{errors.New("no relayer answers")}
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	x.yes()
	x.has("NOT SENT", "no relayer answers")
	x.lacks("NOT KNOWN", "ANSWERED")
}

// What is confirmed is shown whole: a value longer than the line is wrapped, never cut.
func TestALongValueOfAPlanIsShownWhole(t *testing.T) {
	long := ""
	for i := range 80 {
		long += fmt.Sprintf("%03d.", i)
	}
	f := withPlan(control.Plan{Summary: long, Calls: []control.PlannedCall{{Chain: "Credits", Contract: "Gov",
		Method: "propose", Args: []string{long}}}, Warnings: []string{long}})
	x := start(t, f, 80, 24)
	x.press("ctrl+p")
	var shown strings.Builder
	for _, l := range strings.Split(x.view(), "\n") {
		shown.WriteString(strings.TrimSpace(l))
	}
	if n := strings.Count(shown.String(), long); n != 3 {
		t.Fatalf("shown whole %d times of 3:\n%s", n, x.view())
	}
}

func TestAPlanThatComesAfterEscWritesNothing(t *testing.T) {
	f := withPlan(control.Plan{Summary: "leave", TypedData: []byte(`{}`), ExpectedSigner: "0xCold"})
	x := start(t, f, 80, 24)
	loading := x.hold("ctrl+p")
	x.press("esc")
	x.run(loading)
	files, err := os.ReadDir(x.a.o.typedDir)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

// The status carries no level: the interface counts the alarms that the relayer always raises as critical, and the
// watchdog's failure. This reads them from the relayer's sources.
func TestTheCriticalAlarmsAreThoseOfTheRelayer(t *testing.T) {
	names, levels := map[string]string{}, map[string]map[bool]bool{}
	var sources []string
	for _, dir := range []string{"loops", "archive", "relayer", "contracts"} {
		list, err := filepath.Glob("../../internal/" + dir + "/*.go")
		if err != nil || len(list) == 0 {
			t.Fatal(dir, err)
		}
		for _, path := range list {
			if !strings.HasSuffix(path, "_test.go") {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				sources = append(sources, string(data))
			}
		}
	}
	for _, text := range sources {
		for _, m := range regexp.MustCompile(`(Alarm\w+)\s*=\s*"([^"]+)"`).FindAllStringSubmatch(text, -1) {
			names[m[1]] = m[2]
		}
	}
	call := regexp.MustCompile(`(?:(?:\balarm|\braise)\((?:\w+\.)?(Alarm\w+), (?:append\(\[\]any\{)?(?:"critical", )?` +
		`|"alarm "\+(Alarm\w+), "critical", )(true\b|[^,)]+)`)
	for _, text := range sources {
		for _, m := range call.FindAllStringSubmatch(text, -1) {
			name := names[m[1]+m[2]]
			if levels[name] == nil {
				levels[name] = map[bool]bool{}
			}
			levels[name][strings.HasPrefix(m[3], "true")] = true
		}
	}
	want := []string{"watchdog-failure"}
	for name, l := range levels {
		if name != "" && l[true] && !l[false] {
			want = append(want, name)
		}
	}
	var got []string
	for name := range criticalAlarms {
		got = append(got, name)
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) < 10 || !slices.Equal(want, got) {
		t.Fatalf("critical alarms:\n%q\nthe list:\n%q", want, got)
	}
}
