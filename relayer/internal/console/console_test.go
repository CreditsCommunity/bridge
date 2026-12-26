package console_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const hostile = `<script>alert(1)</script>"'><img src=x onerror=alert(2)>`

func TestDashboardRendersStatus(t *testing.T) {
	x := newBox(t)
	x.fake.StatusV = control.Status{
		Warnings: []string{"the signing key of the record: set polygon.signer_key_file and restart now", hostile},
		Relayer:  &control.RelayerStatus{ID: 7, Status: "Active", Version: hostile},
		Watchdog: "failing", Alarms: []string{"own-index-unread", "relay-refused:Mint"},
		Waits:             []loops.Wait{{Check: "i1", Why: "no block"}},
		Bond:              &control.BondStatus{BondCS: "1000000", Clear: "blocked", ClearWhy: "a slash is open", SlashID: -1},
		LeavingBonds:      []loops.ClearWait{{NodeWallet: "Leaver111", Why: "unpaid claims", SinceMs: 1}},
		WalletHeldUntilMs: 1_800_000_000_000,
		Unread:            []string{"vault: timeout"},
	}
	x.fake.PendingV = control.Pending{Certificates: []control.PendingCert{{Type: "Burn", Key: "120\u202e",
		Targets: []control.PendingTarget{{Target: "Custody", Signers: 2, Need: 5, State: "collecting"}}}}}
	c := x.login(t)
	c.read(t)
	w := c.get("/")
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	body := w.Body.String()
	for _, want := range []string{"restart now", "relayer 7: Active", "watchdog failing", "own-index-unread",
		"claim index was not read", "relay-refused:Mint", "i1 waits since", "a slash is open", "Leaver111",
		"unpaid claims", "node wallet held until", "vault: timeout", "Burn", "2/5", "collecting"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	for _, bad := range []string{"<script>alert", "<img src=x", "\u202e"} {
		if strings.Contains(body, bad) {
			t.Errorf("unescaped %q", bad)
		}
	}
}

func TestEveryPageAnswers(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit"} {
		if w := c.get(p); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatal(p, w.Code)
		}
	}
	if w := c.get("/nothing"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code)
	}
	for _, name := range []string{"bond", "apply", "lock-bond", "genesis-sign", "keygen"} {
		if !strings.Contains(c.get("/exit").Body.String(), "<code>relayer "+name) &&
			!strings.Contains(c.get("/exit").Body.String(), "<code>relayer ctl "+name) {
			t.Error("the page does not say that the CLI alone does", name)
		}
	}
	if len(x.fake.Prepared)+len(x.fake.Executed) != 0 {
		t.Fatal("a page prepared or executed something")
	}
}

// The status is cached: an open page does not add reads of the node.
func TestStatusIsCached(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	for range 5 {
		c.get("/")
	}
	if x.api.statuses() != 1 {
		t.Fatal(x.api.statuses())
	}
	x.clk.Advance(cacheStep)
	c.get("/")
	if x.api.statuses() != 2 {
		t.Fatal(x.api.statuses())
	}
}

func TestChannelsPageResend(t *testing.T) {
	x := newBox(t)
	no := false
	x.fake.AlignmentV = []loops.Alignment{
		{Channel: "burns", Source: "Token", Target: "Custody", SourceCounter: 9, TargetCounter: 7, Lag: 2,
			Missing: []string{"8", "9"}},
		{Channel: "mints", Source: "Mint", Target: "Token", SourceCounter: 3, TargetCounter: 3, AccMatch: &no},
	}
	c := x.login(t)
	body := c.get("/channels").Body.String()
	for _, want := range []string{"burns", "8,9", "NO"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	// a button by the lagging channel only; the other form of resend names no channel
	var forms []map[string]string
	for _, f := range formsOf(body, "resend") {
		if f["channel"] != "" {
			forms = append(forms, f)
		}
	}
	if len(forms) != 1 || forms[0]["channel"] != "burns" {
		t.Fatal(forms)
	}
	plan := c.prepare(t, "resend", forms[0], nil)
	if op, _ := x.fake.LastOp(); op.Kind != "resend" || op.Channel != "burns" || len(x.fake.Executed) != 0 {
		t.Fatal(op, x.fake.Executed)
	}
	if w := c.execute(plan.ID, "", ""); w.Code != http.StatusOK || len(x.fake.Executed) != 1 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestVoteButtonPreparesThenExecutes(t *testing.T) {
	x := newBox(t)
	x.fake.PendingV = control.Pending{Applications: []control.Application{{ID: 4}}}
	c := x.login(t)
	c.read(t)
	forms := formsOf(c.get("/governance").Body.String(), "vote-application")
	if len(forms) != 2 || forms[0]["id"] != "4" || forms[0]["vote"] != "yes" || forms[1]["vote"] != "no" {
		t.Fatal(forms)
	}
	plan := c.prepare(t, "vote-application", forms[0], nil)
	if op, _ := x.fake.LastOp(); op.Kind != "vote-application" || op.ID != 4 || !op.Yes {
		t.Fatal(op)
	}
	if len(x.fake.Executed) != 0 {
		t.Fatal("prepare executed")
	}
	if w := c.execute(plan.ID, "", ""); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if len(x.fake.Executed) != 1 || x.fake.Executed[0].PlanID != plan.ID || x.fake.Executed[0].Sig != nil {
		t.Fatal(x.fake.Executed)
	}
}

func TestPlanIsExecutedOnceByItsSessionBeforeItExpires(t *testing.T) {
	x := newBox(t)
	a, b := x.login(t), x.login(t)
	plan := a.prepare(t, "wallet-release", nil, nil)
	if w := b.execute(plan.ID, "", ""); w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
		t.Fatal("another session ran it", w.Code)
	}
	if w := a.execute("p2", "", ""); w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
		t.Fatal("an id of no prepare ran", w.Code)
	}
	a.execute(plan.ID, "", "")
	if w := a.execute(plan.ID, "", ""); w.Code == http.StatusOK || len(x.fake.Executed) != 1 {
		t.Fatal("it ran twice", w.Code, x.fake.Executed)
	}
	plan = a.prepare(t, "wallet-release", nil, nil)
	x.clk.Advance(planStep)
	if w := a.execute(plan.ID, "", ""); w.Code == http.StatusOK || len(x.fake.Executed) != 1 {
		t.Fatal("an expired plan ran", w.Code)
	}
}

// Execute takes the id of a plan, never a plan the browser sends back.
func TestExecuteTakesNoPlanFromTheBrowser(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	plan := c.prepare(t, "wallet-release", nil, nil)
	w := c.api("/api/execute", `{"PlanID":"`+plan.ID+`","Plan":{"Op":{"Kind":"leave"}}}`)
	if w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
		t.Fatal(w.Code, w.Body)
	}
	w = c.api("/api/prepare", `{"Kind":"wallet-release","Op":{"Kind":"leave"}}`)
	if w.Code == http.StatusOK || len(x.fake.Prepared) != 1 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestExecutePassesWalletSig(t *testing.T) {
	x := newBox(t)
	x.fake.Plan = func(op control.Op) (control.Plan, error) {
		return control.Plan{ID: "p9", Op: op, TypedData: json.RawMessage(`{"a":"1"}`), ExpectedSigner: "0xAb"}, nil
	}
	c := x.login(t)
	plan := c.prepare(t, "leave", nil, nil)
	if plan.ExpectedSigner != "0xAb" || string(plan.TypedData) != `{"a":"1"}` {
		t.Fatal(plan)
	}
	for _, bad := range []string{"", "0x12", "nothex"} {
		if w := c.execute(plan.ID, bad, ""); w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
			t.Fatal(bad, w.Code)
		}
	}
	sig := make([]byte, 65)
	sig[0], sig[64] = 1, 27
	if w := c.execute(plan.ID, hexutil.Encode(sig), ""); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if string(x.fake.Executed[0].Sig) != string(sig) {
		t.Fatal(x.fake.Executed[0].Sig)
	}
}

func TestAcceptIncidentNeedsTheIDTyped(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	plan := c.prepare(t, "accept-incident", map[string]string{"check": "mint-hash", "id": "41", "reason": "read"}, nil)
	for _, typed := range []string{"", "4", "yes"} {
		if w := c.execute(plan.ID, "", typed); w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
			t.Fatal(typed, w.Code)
		}
	}
	if w := c.execute(plan.ID, "", "41"); w.Code != http.StatusOK || len(x.fake.Executed) != 1 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestWhyIsNotExecuted(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	plan := c.prepare(t, "why", map[string]string{"type": "Burn", "key": "1", "target": "Custody"}, nil)
	if w := c.execute(plan.ID, "", ""); w.Code == http.StatusOK || len(x.fake.Executed) != 0 {
		t.Fatal(w.Code)
	}
}

func TestRefusalsAndResultsReachThePage(t *testing.T) {
	x := newBox(t)
	x.fake.Plan = func(control.Op) (control.Plan, error) { return control.Plan{}, errors.New("control: refused: no") }
	c := x.login(t)
	w := c.api("/api/prepare", `{"Kind":"withdraw-bond"}`)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "control: refused: no") {
		t.Fatal(w.Code, w.Body)
	}
	x.fake.Plan, x.fake.ExecErr = nil, errors.New("control: the state the plan was built on changed")
	plan := c.prepare(t, "withdraw-bond", nil, nil)
	if w := c.execute(plan.ID, "", ""); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(w.Body.String(), "changed") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestOperationsAreBuiltAsTheCLIBuildsThem(t *testing.T) {
	file := func(s string) []byte { return []byte(s) }
	for _, x := range []struct {
		kind   string
		fields map[string]string
		files  map[string][]byte
		want   control.Op
	}{
		{"pause", map[string]string{"source": "auto", "contract": "all"}, nil, control.Op{Kind: "pause", Contract: "all"}},
		{"pause", map[string]string{"source": "file", "contract": "vault"}, map[string][]byte{"evidence": file("why")},
			control.Op{Kind: "pause", Contract: "vault", Evidence: json.RawMessage(`"why"`)}},
		{"unpause", map[string]string{"contract": "token"}, nil, control.Op{Kind: "unpause", Contract: "token"}},
		{"unpause", map[string]string{"contract": "all", "unfounded": "true", "replace": "true"}, nil,
			control.Op{Kind: "unpause", Contract: "all", Unfounded: true, Replace: true}},
		{"leave", map[string]string{}, nil, control.Op{Kind: "leave"}},
		{"leave", map[string]string{"no-wallet-sig": "true", "give-up-epoch": "true"}, nil,
			control.Op{Kind: "leave", NoWalletSig: true, GiveUpEpoch: true}},
		{"appeal", map[string]string{"id": "3"}, map[string][]byte{"evidence": file("x\r\n")},
			control.Op{Kind: "appeal", ID: 3, Value: hexutil.Encode(crypto.Keccak256([]byte("x\r\n")))}},
		{"sign-whitelist", map[string]string{"members": "0x11, 0x22"}, nil,
			control.Op{Kind: "sign-whitelist", Members: []string{"0x11", "0x22"}}},
		{"resend", map[string]string{"channel": "burns", "keys": "1 2"}, nil,
			control.Op{Kind: "resend", Channel: "burns", Keys: []string{"1", "2"}}},
		{"prove-false-claim", nil, map[string][]byte{"claim": file("{}"), "signatures": file("0x1\n0x2\n")},
			control.Op{Kind: "prove-false-claim", Payload: "{}", Members: []string{"0x1", "0x2"}}},
		{"rotate-signer", map[string]string{"new-key": "/k/s2.key"}, nil,
			control.Op{Kind: "rotate-signer", NewSignerKeyFile: "/k/s2.key"}},
	} {
		got, err := console.OpOf(x.kind, x.fields, x.files)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(x.want)
		if err != nil || string(a) != string(b) {
			t.Errorf("%s: %s %v, want %s", x.kind, a, err, b)
		}
	}
	for _, bad := range []struct {
		kind   string
		fields map[string]string
	}{
		{"no-such", nil}, {"lock-bond", nil}, {"pause", map[string]string{"contract": "all"}},
		{"pause", map[string]string{"source": "file", "contract": "all"}},
		{"vote-proposal", map[string]string{"id": "1"}}, {"vote-proposal", map[string]string{"id": "1", "vote": "maybe"}},
		{"execute", map[string]string{"id": "-1"}}, {"withdraw-bond", map[string]string{"replace": "true"}},
		{"accept-incident", map[string]string{"check": "queue", "id": "1", "reason": " "}},
		{"appeal", map[string]string{"id": "1"}}, {"rotate-signer", map[string]string{"new-key": "s2.key"}},
	} {
		if op, err := console.OpOf(bad.kind, bad.fields, nil); err == nil {
			t.Errorf("%s %v gave %+v", bad.kind, bad.fields, op)
		}
	}
	if _, err := console.OpOf("appeal", map[string]string{"id": "1"},
		map[string][]byte{"evidence": make([]byte, 64<<10+1)}); err == nil {
		t.Error("a file too large was taken")
	}
}

func TestFilesAreSentAsBytes(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	body, _ := json.Marshal(map[string]any{"Kind": "attach-reserve-list", "Fields": map[string]string{"id": "12"},
		"Files": map[string]string{"list": base64.StdEncoding.EncodeToString([]byte("a b\n"))}})
	if w := c.api("/api/prepare", string(body)); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if op, _ := x.fake.LastOp(); op.ID != 12 || op.Payload != "a b\n" {
		t.Fatal(op)
	}
}

// every form of every page names an operation the console takes, and an override is never on
func TestForms(t *testing.T) {
	x := newBox(t)
	full(x)
	c := x.login(t)
	c.read(t)
	seen := map[string]bool{}
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit"} {
		body := c.get(p).Body.String()
		for _, m := range regexp.MustCompile(`data-op="([a-z-]+)"`).FindAllStringSubmatch(body, -1) {
			seen[m[1]] = true
		}
		if strings.Contains(body, "checked") {
			t.Error("something is on by default on", p)
		}
		// nor may a browser fill a form again after a reload
		if n := strings.Count(body, `class="op"`); n != strings.Count(body, `class="op" method="post" action="#" autocomplete="off"`) {
			t.Error("a form that a browser may fill on", p)
		}
	}
	for _, kind := range console.Operations() {
		if !seen[kind] {
			t.Error("no form for", kind)
		}
		delete(seen, kind)
	}
	if len(seen) != 0 {
		t.Error("forms of no operation", seen)
	}
}

func TestSecurityHeaders(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	for _, w := range []response{c.get("/"), x.do("GET", "/login", "", nil), x.do("GET", "/", "", nil),
		x.do("GET", "/console.js", "", nil), x.do("GET", "/", "", map[string]string{"Host": "evil.example"})} {
		h := w.Header()
		csp := h.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "base-uri 'none'",
			"form-action 'self'"} {
			if !strings.Contains(csp, want) {
				t.Fatal(csp)
			}
		}
		if strings.Contains(csp, "unsafe") || h.Get("X-Frame-Options") != "DENY" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" ||
			h.Get("Cache-Control") != "no-store" || h.Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(h)
		}
	}
	for _, name := range []string{"/console.js", "/console.css"} {
		if w := x.do("GET", name, "", nil); w.Code != http.StatusOK {
			t.Fatal(name, w.Code)
		}
	}
	if w := x.do("GET", "/console.test.mjs", "", nil); w.Code == http.StatusOK {
		t.Fatal("the tests are served")
	}
	// no external URL in any asset, no inline script or style
	external := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9]`)
	inline := regexp.MustCompile(`(?i)<script[^>]*>[^<]|<style|\sstyle=|\son[a-z]+=|javascript:`)
	err := fs.WalkDir(os.DirFS("assets"), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".mjs") {
			return err
		}
		data, err := os.ReadFile(filepath.Join("assets", path))
		if err != nil {
			return err
		}
		if m := external.Find(data); m != nil {
			t.Errorf("%s: %s", path, m)
		}
		if strings.HasSuffix(path, ".html") {
			if m := inline.Find(data); m != nil {
				t.Errorf("%s: inline %s", path, m)
			}
		}
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "document.write"} {
			if strings.Contains(string(data), bad) {
				t.Errorf("%s: %s", path, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAPanicIsTheRequestsOnly(t *testing.T) {
	x := newBox(t)
	var panics []string
	x.s.OnPanic = func(what string) { panics = append(panics, what) }
	x.fake.Plan = func(control.Op) (control.Plan, error) { panic("boom") }
	c := x.login(t)
	if w := c.api("/api/prepare", `{"Kind":"wallet-release"}`); w.Code != http.StatusInternalServerError {
		t.Fatal(w.Code)
	}
	x.api.statusPanic = true
	x.clk.Advance(cacheStep)
	if w := c.get("/"); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if len(panics) != 2 {
		t.Fatal(panics)
	}
}

// the alarms of the README's table all have their text
func TestEveryAlarmHasItsText(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, ok := strings.Cut(string(readme), "### Alarms")
	table, _, _ = strings.Cut(table, "\n## ")
	n := 0
	for _, line := range strings.Split(table, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		for _, m := range regexp.MustCompile("`([a-z0-9-]+)(?::<target>)?`").FindAllStringSubmatch(cells[1], -1) {
			n++
			if console.AlarmText(m[1]) == "" {
				t.Error("no text for", m[1])
			}
		}
	}
	if !ok || n < 50 {
		t.Fatal("the table was not read", n)
	}
}

// The parked balances are one line of the dashboard: the buckets, the sum and the alarms of them.
func TestDashboardShowsParked(t *testing.T) {
	x := newBox(t)
	x.fake.StatusV = control.Status{
		Parked: &control.ParkedStatus{Buckets: 3, Max: 8192, CsUSDC: "12.345678"},
		Alarms: []string{"cs-low", loops.AlarmParkedListDiffers, loops.AlarmParkedTable},
	}
	c := x.login(t)
	body := c.get("/").Body.String()
	for _, want := range []string{"parked balances: 3 buckets of 8192, 12.345678 csUSDC; alarm " +
		"parked-list-differs, parked-table", "history", "heap"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in the page", want)
		}
	}
	x.fake.StatusV = control.Status{Parked: &control.ParkedStatus{Max: 8192, CsUSDC: "0.000000"}}
	x.clk.T = x.clk.T.Add(time.Minute) // the status is read again
	if body = c.get("/").Body.String(); !strings.Contains(body, "parked balances: 0 buckets of 8192, 0.000000 csUSDC") ||
		strings.Contains(body, "; alarm") {
		t.Error("the line without an alarm", body)
	}
}

func TestServeStopsWithItsContext(t *testing.T) {
	x := newBox(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- x.s.Serve(ctx) }()
	resp, err := http.Get("http://" + x.s.Addr() + "/login")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal(resp, err)
	}
	resp.Body.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The pages may be read with the cookie alone: no address of an RPC, which may carry an API key, is on them.
func TestPagesHideAddressesOfErrors(t *testing.T) {
	x := newBox(t)
	full(x)
	const err = `Post "https://polygon.example/v3/SECRETKEY": dial tcp: refused, wss://user:SECRETKEY@ws.example`
	x.fake.StatusV.Unread = []string{"vault: " + err}
	x.fake.StatusV.Warnings = []string{err}
	x.fake.StatusV.Waits = []loops.Wait{{Check: "i1", Why: err}}
	x.fake.PendingV.Unread = []string{err}
	x.fake.PendingV.Certificates = []control.PendingCert{{Type: "Burn", Targets: []control.PendingTarget{{State: err}}}}
	c := x.login(t)
	c.read(t)
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit"} {
		body := c.get(p).Body.String()
		if strings.Contains(body, "SECRETKEY") {
			t.Fatal("the key is on", p)
		}
	}
	if body := c.get("/").Body.String(); !strings.Contains(body, "dial tcp: refused") {
		t.Fatal("the rest of the error is gone")
	}
}

// The number to type goes to the browser as text: JavaScript rounds a number above 2^53.
func TestTheNumberToTypeIsText(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	const id = "9223372036854775809"
	body, _ := json.Marshal(map[string]any{"Kind": "accept-incident",
		"Fields": map[string]string{"check": "unknown-claim", "id": id, "reason": "read"}})
	w := c.api("/api/prepare", string(body))
	var in struct{ Typed string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &in) != nil || in.Typed != id {
		t.Fatal(w.Code, w.Body)
	}
}

// Serve ends once the requests under way have ended, so that none goes on with a relayer that is closing: the one here,
// the paid read, goes on although its connection is closed, as an execute does.
func TestServeWaitsForRunningRequests(t *testing.T) {
	x := newBox(t)
	held, release := make(chan struct{}), make(chan struct{})
	x.api.onPending = func() {
		close(held)
		<-release
	}
	c := x.login(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- x.s.Serve(ctx) }()
	addr := x.s.Addr()
	go func() {
		nonce := strings.Repeat("9a", 16)
		r, _ := http.NewRequest("POST", "http://"+addr+"/api/pending", strings.NewReader("{}"))
		r.Header.Set("Cookie", strings.Replace(c.cookie, "console_8547", "console_"+addr[strings.LastIndex(addr, ":")+1:], 1))
		r.Header.Set("Origin", "http://"+addr)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Console-Nonce", nonce)
		r.Header.Set("X-Console-Proof", mac(c.secret, "request", "/api/pending", nonce, digest("{}")))
		if resp, err := http.DefaultClient.Do(r); err == nil {
			resp.Body.Close()
		}
	}()
	<-held
	cancel()
	select {
	case <-done:
		t.Fatal("ended with a request under way")
	case <-time.After(6 * time.Second): // longer than the shutdown gives the connections
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not end")
	}
}
