package console_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/control/controltest"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

const (
	host      = "127.0.0.1:8547"
	origin    = "http://" + host
	cacheStep = 31 * time.Second
	planStep  = 10 * time.Minute
)

var token = strings.Repeat("5a", 32)

// counting is the fake with its reads counted.
type counting struct {
	*controltest.Fake
	mu          sync.Mutex
	n           int
	statusPanic bool
	pendings    int
	// onStatus runs in each read of the status, before it answers
	onStatus func(n int)
	// onPending runs in each read of what is pending
	onPending func()
}

func (c *counting) Pending(ctx context.Context) (control.Pending, error) {
	c.mu.Lock()
	c.pendings++
	on := c.onPending
	c.mu.Unlock()
	if on != nil {
		on()
	}
	return c.Fake.Pending(ctx)
}

func (c *counting) paid() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pendings
}

func (c *counting) Status(ctx context.Context) (control.Status, error) {
	c.mu.Lock()
	c.n++
	n, on := c.n, c.onStatus
	c.mu.Unlock()
	if on != nil {
		v, err := c.Fake.Status(ctx)
		on(n)
		return v, err
	}
	if c.statusPanic {
		c.statusPanic = false
		panic("status")
	}
	return c.Fake.Status(ctx)
}

func (c *counting) statuses() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

type box struct {
	s         *console.Server
	fake      *controltest.Fake
	api       *counting
	clk       *clock.Fake
	tokenFile string
	logs      bytes.Buffer
	bodies    []string
}

func writeToken(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	os.Remove(path)
	if err := os.WriteFile(path, []byte(text+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func newBox(t *testing.T) *box {
	t.Helper()
	x := &box{fake: &controltest.Fake{}, clk: &clock.Fake{T: time.UnixMilli(1_790_000_000_000)},
		tokenFile: filepath.Join(t.TempDir(), "console.token")}
	x.api = &counting{Fake: x.fake}
	writeToken(t, x.tokenFile, token, 0o600)
	s, err := console.New(x.api, "127.0.0.1:0", x.tokenFile, x.clk)
	if err != nil {
		t.Fatal(err)
	}
	s.Log = slog.New(slog.NewTextHandler(&x.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { s.Close() })
	x.s = s
	return x
}

type response = *httptest.ResponseRecorder

// do sends a request as a browser at origin would, header replacing or, when "", removing one.
func (x *box) do(method, path, body string, header map[string]string) response {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = host
	if method == "POST" {
		r.Header.Set("Origin", origin)
	}
	for k, v := range header {
		switch {
		case k == "Host":
			r.Host = v
		case v == "":
			r.Header.Del(k)
		default:
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	x.s.Handler().ServeHTTP(w, r)
	x.bodies = append(x.bodies, w.Body.String())
	return w
}

func (x *box) logIn(tok string, header map[string]string) response {
	h := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range header {
		h[k] = v
	}
	return x.do("POST", "/login", url.Values{"token": {tok}}.Encode(), h)
}

type client struct {
	x              *box
	cookie, secret string
}

var secretRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// signInAs signs in as console.js does: with the answer as JSON, which holds the tab's secret.
func (x *box) signInAs(t *testing.T, header map[string]string) *client {
	t.Helper()
	h := map[string]string{"Accept": "application/json"}
	for k, v := range header {
		h[k] = v
	}
	w := x.logIn(token, h)
	var in struct{ Secret string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &in) != nil || !secretRE.MatchString(in.Secret) {
		t.Fatal("sign in", w.Code, w.Body)
	}
	c := &client{x: x, secret: in.Secret}
	if k := w.Result().Cookies(); len(k) == 1 {
		c.cookie = k[0].Name + "=" + k[0].Value
	} else {
		c.cookie = h["Cookie"]
	}
	if c.cookie == "" {
		t.Fatal("no session")
	}
	return c
}

func (x *box) login(t *testing.T) *client {
	t.Helper()
	return x.signInAs(t, nil)
}

func (c *client) get(path string) response {
	return c.x.do("GET", path, "", map[string]string{"Cookie": c.cookie})
}

// mac is what console.js computes: HMAC-SHA256 under the tab's secret, which itself is never sent.
func mac(secret string, parts ...string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

func digest(b string) string {
	sum := sha256.Sum256([]byte(b))
	return hex.EncodeToString(sum[:])
}

var nonces atomic.Uint64

// api posts JSON as console.js does; header as in do.
func (c *client) apiWith(path, body string, header map[string]string) response {
	nonce := fmt.Sprintf("%032x", nonces.Add(1))
	h := map[string]string{"Cookie": c.cookie, "Content-Type": "application/json", "X-Console-Nonce": nonce,
		"X-Console-Proof": mac(c.secret, "request", path, nonce, digest(body))}
	for k, v := range header {
		h[k] = v
	}
	return c.x.do("POST", path, body, h)
}

func (c *client) api(path, body string) response { return c.apiWith(path, body, nil) }

// read presses "Read again (paid)".
func (c *client) read(t *testing.T) {
	t.Helper()
	if w := c.api("/api/pending", "{}"); w.Code != http.StatusOK {
		t.Fatal("read", w.Code, w.Body)
	}
}

func (c *client) prepare(t *testing.T, kind string, fields map[string]string, files map[string][]byte) control.Plan {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"Kind": kind, "Fields": fields, "Files": files})
	w := c.api("/api/prepare", string(body))
	var plan control.Plan
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal("prepare", w.Code, w.Body)
	}
	return plan
}

func (c *client) execute(id, sig, typed string) response {
	body, _ := json.Marshal(map[string]string{"PlanID": id, "WalletSig": sig, "Typed": typed})
	return c.api("/api/execute", string(body))
}

var (
	formRE  = regexp.MustCompile(`(?s)<form[^>]*data-op="([a-z-]+)"[^>]*>(.*?)</form>`)
	inputRE = regexp.MustCompile(`<input type="hidden" name="([a-z-]+)" value="([^"]*)">`)
)

// formsOf are the hidden fields of each form of an operation.
func formsOf(body, op string) (out []map[string]string) {
	for _, f := range formRE.FindAllStringSubmatch(body, -1) {
		if f[1] != op {
			continue
		}
		m := map[string]string{}
		for _, in := range inputRE.FindAllStringSubmatch(f[2], -1) {
			m[in[1]] = in[2]
		}
		out = append(out, m)
	}
	return out
}

// full gives every page something of each kind to show.
func full(x *box) {
	x.fake.StatusV = control.Status{Bond: &control.BondStatus{BondCS: "1", SlashID: -1}}
	x.fake.AlignmentV = []loops.Alignment{{Channel: "burns", Lag: 1}}
	x.fake.IncidentsV = []loops.Incident{{Check: "mint-hash", ID: 41},
		{Check: "mint-hash", ID: 40, Accepted: true, AcceptedAtMs: 1}}
	x.fake.PendingV = control.Pending{Applications: []control.Application{{ID: 4}},
		Proposals: []control.Proposal{{ID: 12, Kind: "cap"}},
		Claims:    []control.ClaimToDeliver{{Wallet: "W1", CS: "3"}}}
}

func TestRefusesNonLoopbackListen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	writeToken(t, file, token, 0o600)
	for _, listen := range []string{"0.0.0.0:8547", ":8547", "localhost:8547", "192.168.1.2:8547", "[::]:8547",
		"127.0.0.1", "example.org:80", "[::1%lo]:8547", "[::ffff:10.0.0.1]:80", ""} {
		s, err := console.New(&controltest.Fake{}, listen, file, clock.System{})
		if err == nil {
			s.Close()
			t.Error("listens on", listen)
		}
	}
}

func TestRefusesABadTokenFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	writeToken(t, good, token, 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(dir, "open")
	writeToken(t, open, token, 0o640)
	short := filepath.Join(dir, "short")
	writeToken(t, short, "abc", 0o600)
	for _, f := range []string{filepath.Join(dir, "none"), link, open, short, dir, ""} {
		if s, err := console.New(&controltest.Fake{}, "127.0.0.1:0", f, clock.System{}); err == nil {
			s.Close()
			t.Error("takes", f)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if s, err := console.New(&controltest.Fake{}, l.Addr().String(), good, clock.System{}); err == nil {
		s.Close()
		t.Error("a taken port")
	}
}

func TestLoginRequired(t *testing.T) {
	x := newBox(t)
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit"} {
		w := x.do("GET", p, "", nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatal(p, w.Code)
		}
		w = x.do("GET", p, "", map[string]string{"Cookie": "console_0=" + strings.Repeat("0", 64)})
		if w.Code != http.StatusSeeOther {
			t.Fatal(p, w.Code)
		}
	}
	for _, p := range []string{"/api/prepare", "/api/execute", "/api/pending"} {
		w := x.do("POST", p, `{"Kind":"wallet-release","PlanID":"p1"}`,
			map[string]string{"Content-Type": "application/json", "X-Console-Proof": strings.Repeat("0", 64)})
		if w.Code != http.StatusUnauthorized {
			t.Fatal(p, w.Code)
		}
	}
	if x.api.statuses() != 0 || len(x.fake.Prepared)+len(x.fake.Executed) != 0 {
		t.Fatal("something was read or done without a session")
	}
}

func TestLoginTokenConstantTimeAndRateLimit(t *testing.T) {
	x := newBox(t)
	// constant time: the tokens are compared by crypto/subtle over their hashes
	src, err := os.ReadFile("auth.go")
	if err != nil || !strings.Contains(string(src), "subtle.ConstantTimeCompare") {
		t.Fatal("the token is not compared in constant time", err)
	}
	for _, bad := range []string{"", "x", token[:63], token + "0", strings.Repeat("0", 64)} {
		if w := x.logIn(bad, nil); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
			t.Fatal(bad, w.Code)
		}
	}
	if w := x.logIn("wrong", nil); w.Code != http.StatusTooManyRequests {
		t.Fatal("the 6th failure", w.Code)
	}
	// the right token is compared first: no local program can keep the operator out
	w := x.logIn(token, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	k := w.Result().Cookies()[0]
	if !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.Path != "/" || len(k.Value) != 64 {
		t.Fatalf("%+v", k)
	}
}

func TestSessionExpires(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	x.clk.Advance(12*time.Hour - time.Second)
	if w := c.get("/"); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	x.clk.Advance(time.Second)
	if w := c.get("/"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := c.api("/api/prepare", `{"Kind":"wallet-release"}`); w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
}

func TestSessionsAreBounded(t *testing.T) {
	x := newBox(t)
	first := x.login(t)
	for range 8 {
		x.clk.Advance(time.Second)
		x.login(t)
	}
	if w := first.get("/"); w.Code != http.StatusSeeOther {
		t.Fatal("the oldest of 9 sessions still works", w.Code)
	}
}

func TestLogout(t *testing.T) {
	x := newBox(t)
	c, other := x.login(t), x.login(t)
	for _, bad := range []string{"", "x", other.secret} {
		w := (&client{x: x, cookie: c.cookie, secret: bad}).api("/logout", "")
		if w.Code != http.StatusForbidden || c.get("/").Code != http.StatusOK {
			t.Fatal("logout with secret", bad, w.Code)
		}
	}
	if w := c.api("/logout", ""); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if w := c.get("/"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if other.get("/").Code != http.StatusOK {
		t.Fatal("another session ended too")
	}
}

func TestAChangedTokenFileEndsAllSessions(t *testing.T) {
	x := newBox(t)
	a, b := x.login(t), x.login(t)
	plan := a.prepare(t, "wallet-release", nil, nil)
	writeToken(t, x.tokenFile, strings.Repeat("c3", 32), 0o600)
	if w := a.execute(plan.ID, "", ""); w.Code != http.StatusUnauthorized || len(x.fake.Executed) != 0 {
		t.Fatal(w.Code)
	}
	// and it does not come back with the old token
	writeToken(t, x.tokenFile, token, 0o600)
	if a.get("/").Code != http.StatusSeeOther || b.get("/").Code != http.StatusSeeOther {
		t.Fatal("a session outlived the token")
	}
	c := x.login(t)
	writeToken(t, x.tokenFile, token, 0o644)
	if c.get("/").Code != http.StatusSeeOther || x.logIn(token, nil).Code == http.StatusSeeOther {
		t.Fatal("a token file others can read")
	}
}

// A cookie is not bound to a port, so another service on 127.0.0.1 gets it: alone it changes nothing.
func TestTheCookieAloneChangesNothing(t *testing.T) {
	x := newBox(t)
	c, other := x.login(t), x.login(t)
	plan := c.prepare(t, "wallet-release", nil, nil)
	n := len(x.fake.Prepared)
	paths := []string{"/api/prepare", "/api/execute", "/api/pending", "/logout"}
	body := `{"Kind":"wallet-release","PlanID":"` + plan.ID + `"}`
	for _, bad := range []string{"", "x", strings.Repeat("0", 64), other.secret, strings.ToUpper(c.secret)} {
		for _, p := range paths {
			w := (&client{x: x, cookie: c.cookie, secret: bad}).api(p, body)
			if w.Code != http.StatusForbidden || w.Header().Get("X-Console-Proof") != "" {
				t.Fatal(p, bad, w.Code)
			}
		}
	}
	for _, p := range paths {
		// no proof at all, and the secret sent as it is, prove nothing
		for _, h := range []map[string]string{{"X-Console-Proof": ""}, {"X-Console-Proof": "", "X-Console-Secret": c.secret},
			{"X-Console-Nonce": ""}} {
			if w := c.apiWith(p, body, h); w.Code != http.StatusForbidden {
				t.Fatal(p, h, w.Code)
			}
		}
	}
	// the proof of one request is not that of another: of another body, or of another path
	nonce := strings.Repeat("ab", 16)
	for _, proof := range []string{mac(c.secret, "request", "/api/execute", nonce, digest(body+" ")),
		mac(c.secret, "request", "/api/prepare", nonce, digest(body))} {
		w := c.apiWith("/api/execute", body, map[string]string{"X-Console-Nonce": nonce, "X-Console-Proof": proof})
		if w.Code != http.StatusForbidden {
			t.Fatal(w.Code)
		}
	}
	// nor does the secret without its cookie, or with another session's
	for _, cookie := range []string{"", other.cookie} {
		w := c.apiWith("/api/execute", `{"PlanID":"`+plan.ID+`"}`, map[string]string{"Cookie": cookie})
		if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Fatal(cookie, w.Code)
		}
	}
	// a form of another site cannot send JSON
	w := c.apiWith("/api/prepare", `{"Kind":"wallet-release"}`, map[string]string{"Content-Type": "text/plain"})
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatal(w.Code)
	}
	if len(x.fake.Prepared) != n || len(x.fake.Executed) != 0 || x.api.paid() != 0 {
		t.Fatal("something was done")
	}
	if w := c.get("/api/execute"); w.Code == http.StatusOK {
		t.Fatal("a GET executes")
	}
}

// What a program that takes the port receives is worth nothing again.
func TestARequestIsTakenOnce(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	nonce := strings.Repeat("cd", 16)
	body := `{"Kind":"wallet-release"}`
	h := map[string]string{"X-Console-Nonce": nonce,
		"X-Console-Proof": mac(c.secret, "request", "/api/prepare", nonce, digest(body))}
	if w := c.apiWith("/api/prepare", body, h); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := c.apiWith("/api/prepare", body, h); w.Code != http.StatusForbidden || len(x.fake.Prepared) != 1 {
		t.Fatal("replayed", w.Code, len(x.fake.Prepared))
	}
}

// The console proves that it is itself: its answers, and a page asked with a challenge, are signed with the secret.
func TestTheConsoleProvesItself(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	nonce := strings.Repeat("ef", 16)
	for _, body := range []string{`{"Kind":"wallet-release"}`, `{"Kind":"no-such"}`} {
		w := c.apiWith("/api/prepare", body, map[string]string{"X-Console-Nonce": nonce,
			"X-Console-Proof": mac(c.secret, "request", "/api/prepare", nonce, digest(body))})
		want := mac(c.secret, "response", nonce, fmt.Sprint(w.Code), digest(w.Body.String()))
		if got := w.Header().Get("X-Console-Proof"); got != want {
			t.Fatal(w.Code, got)
		}
		nonce = strings.Repeat("12", 16)
	}
	other := x.signInAs(t, map[string]string{"Cookie": c.cookie})
	challenge := strings.Repeat("34", 16)
	for _, p := range []string{"/", "/governance"} {
		w := x.do("GET", p, "", map[string]string{"Cookie": c.cookie, "X-Console-Challenge": challenge})
		proofs := strings.Split(w.Header().Get("X-Console-Proof"), ",")
		for _, s := range []string{c.secret, other.secret} {
			if !slices.Contains(proofs, mac(s, "page", p, challenge, digest(w.Body.String()))) {
				t.Fatal("not proved", p, proofs)
			}
		}
	}
	if w := c.get("/"); w.Header().Get("X-Console-Proof") != "" {
		t.Fatal("a proof with no challenge")
	}
}

func TestATabSecretIdlesOut(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	for range 3 {
		x.clk.Advance(29 * time.Minute)
		c.prepare(t, "wallet-release", nil, nil)
	}
	for range 40 { // the pages refreshing are not the operator
		x.clk.Advance(time.Minute)
		w := x.do("GET", "/", "", map[string]string{"Cookie": c.cookie, "X-Console-Challenge": strings.Repeat("56", 16)})
		if w.Code != http.StatusOK || w.Header().Get("X-Console-Proof") == "" {
			t.Fatal("the page is not proved", w.Code)
		}
	}
	if w := c.api("/api/prepare", `{"Kind":"wallet-release"}`); w.Code != http.StatusForbidden {
		t.Fatal("an idle tab still prepares", w.Code)
	}
}

// Nothing on the pages pays: Pending is read by its button alone.
func TestNoPageMakesAPaidRead(t *testing.T) {
	x := newBox(t)
	full(x)
	c := x.login(t)
	for i := range 2880 { // a day of a page open
		x.clk.Advance(30 * time.Second)
		if i%1400 == 0 {
			c = x.login(t)
		}
		if w := c.get("/"); w.Code != http.StatusOK {
			t.Fatal(i, w.Code)
		}
	}
	for range 200 { // a reload loop, with the cookie alone
		for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit"} {
			x.do("GET", p, "", map[string]string{"Cookie": c.cookie, "X-Console-Challenge": strings.Repeat("78", 16)})
		}
	}
	if x.api.paid() != 0 {
		t.Fatal("paid reads by pages", x.api.paid())
	}
	if !strings.Contains(c.get("/governance").Body.String(), "Read again (paid)") {
		t.Fatal("no button")
	}
}

func TestReadAgainIsOnceInTenMinutes(t *testing.T) {
	x := newBox(t)
	full(x)
	c := x.login(t)
	c.read(t)
	for _, p := range []string{"/", "/governance", "/cs"} {
		if !strings.Contains(c.get(p).Body.String(), "paid read of ") {
			t.Fatal("no age on", p)
		}
	}
	x.clk.Advance(10*time.Minute - time.Second)
	if w := c.api("/api/pending", "{}"); w.Code != http.StatusTooManyRequests || x.api.paid() != 1 {
		t.Fatal(w.Code, x.api.paid())
	}
	x.clk.Advance(time.Second)
	c.read(t)
	// an operation makes it old and reads nothing, nor shortens the ten minutes
	plan := c.prepare(t, "wallet-release", nil, nil)
	c.execute(plan.ID, "", "")
	body := c.get("/governance").Body.String()
	if x.api.paid() != 2 || !strings.Contains(body, "an operation has run since") || !strings.Contains(body, "cap") {
		t.Fatal(x.api.paid(), body)
	}
	if w := c.api("/api/pending", "{}"); w.Code != http.StatusTooManyRequests {
		t.Fatal(w.Code)
	}
}

// A page that arrives while a read from before an operation runs waits for a new one.
func TestAPageAfterAnOperationIsReadAfterIt(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	held, release := make(chan struct{}), make(chan struct{})
	x.fake.StatusV.Watchdog = "before"
	x.api.onStatus = func(n int) {
		if n == 1 {
			close(held)
			<-release
		}
	}
	first := make(chan string)
	go func() { first <- c.quietGet("/") }()
	<-held
	plan := c.prepare(t, "wallet-release", nil, nil)
	c.execute(plan.ID, "", "")
	x.fake.StatusV.Watchdog = "after"
	second := make(chan string)
	go func() { second <- c.quietGet("/") }()
	time.Sleep(100 * time.Millisecond)
	close(release)
	<-first
	if body := <-second; !strings.Contains(body, "watchdog after") {
		t.Fatal(body)
	}
}

// quietGet is get for a goroutine: it keeps no body for the box.
func (c *client) quietGet(path string) string {
	r := httptest.NewRequest("GET", path, nil)
	r.Host = host
	r.Header.Set("Cookie", c.cookie)
	w := httptest.NewRecorder()
	c.x.s.Handler().ServeHTTP(w, r)
	return w.Body.String()
}

func TestFailedSignInsDoNotFloodTheLog(t *testing.T) {
	x := newBox(t)
	for range 1000 {
		x.logIn("wrong", nil)
	}
	if n := strings.Count(x.logs.String(), "sign-in"); n != 1 {
		t.Fatal(n, "lines")
	}
	x.clk.Advance(61 * time.Second)
	x.logIn("wrong", nil)
	if n := strings.Count(x.logs.String(), "sign-in"); n != 2 || !strings.Contains(x.logs.String(), "failures=1000") {
		t.Fatal(n, x.logs.String())
	}
}

func TestTheSecretIsInNoGetPage(t *testing.T) {
	x := newBox(t)
	full(x)
	c := x.login(t)
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit", "/login", "/console.js",
		"/console.css", "/nothing"} {
		w := c.get(p)
		body := w.Body.String() + fmt.Sprint(w.Header())
		if strings.Contains(body, c.secret) || strings.Contains(body, `name="csrf`) {
			t.Fatal("the secret, or a token of the page, is on", p)
		}
	}
	if strings.Contains(x.logs.String(), c.secret) || strings.Contains(c.cookie, c.secret) {
		t.Fatal("the secret is in the log or in the cookie")
	}
	// the form of a browser without script gets the cookie only: the pages, read-only
	w := x.logIn(token, nil)
	if w.Code != http.StatusSeeOther || secretRE.MatchString(strings.TrimSpace(w.Body.String())) {
		t.Fatal(w.Code, w.Body)
	}
}

// A new tab has the cookie and no secret: the token again gives it one, in the same session, and the other tabs keep
// theirs.
func TestAnotherTabSignsInAgain(t *testing.T) {
	x := newBox(t)
	first := x.login(t)
	for range 9 { // more than the sessions there may be
		second := x.signInAs(t, map[string]string{"Cookie": first.cookie})
		if second.cookie != first.cookie || second.secret == first.secret {
			t.Fatal("not a secret of the same session")
		}
		second.prepare(t, "wallet-release", nil, nil)
	}
	h := map[string]string{"Cookie": first.cookie, "Accept": "application/json"}
	if w := x.logIn("wrong", h); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "Secret") {
		t.Fatal("a secret for a wrong token", w.Code, w.Body)
	}
	// the secrets of a session are bounded: the oldest tab signs in again
	for range 16 {
		x.signInAs(t, map[string]string{"Cookie": first.cookie})
	}
	if w := first.api("/api/prepare", `{"Kind":"wallet-release"}`); w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
}

func TestOriginAndHostChecked(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	for _, bad := range []string{"", "null", "http://evil.example", "http://127.0.0.1:3000", "https://" + host,
		"http://localhost:8547"} {
		w := c.apiWith("/api/prepare", `{"Kind":"wallet-release"}`, map[string]string{"Origin": bad})
		if w.Code != http.StatusForbidden {
			t.Fatal(bad, w.Code)
		}
		if w := x.logIn(token, map[string]string{"Origin": bad}); w.Code != http.StatusForbidden {
			t.Fatal("login", bad, w.Code)
		}
	}
	w := c.apiWith("/api/prepare", `{"Kind":"wallet-release"}`, map[string]string{"Sec-Fetch-Site": "same-site"})
	if w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	// DNS rebinding: a name of another site that resolves to the loopback address
	for _, bad := range []string{"evil.example:8547", "evil.example", "127.0.0.1.evil.example:8547", "10.0.0.1:8547", ""} {
		w := c.apiWith("/api/prepare", `{"Kind":"wallet-release"}`,
			map[string]string{"Host": bad, "Origin": "http://" + bad})
		if w.Code != http.StatusMisdirectedRequest {
			t.Fatal(bad, w.Code)
		}
		if w := x.do("GET", "/", "", map[string]string{"Host": bad, "Cookie": c.cookie}); w.Code != 421 {
			t.Fatal(bad, w.Code)
		}
	}
	if len(x.fake.Prepared) != 0 {
		t.Fatal(x.fake.Prepared)
	}
	// through a tunnel, also from another local port or by the name localhost
	for _, ok := range []string{"localhost:8547", "127.0.0.1:9000", "[::1]:8547"} {
		h := map[string]string{"Host": ok, "Origin": "http://" + ok, "Sec-Fetch-Site": "same-origin"}
		d := x.signInAs(t, h)
		if w := d.apiWith("/api/prepare", `{"Kind":"wallet-release"}`, h); w.Code != http.StatusOK {
			t.Fatal(ok, w.Code, w.Body)
		}
	}
}

func TestBodiesAreBounded(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	// a request that would be taken but for its size
	w := c.api("/api/prepare", `{"Kind":"wallet-hold","Fields":{"for":"`+strings.Repeat("a", 1<<20)+`"}}`)
	if w.Code == http.StatusOK || len(x.fake.Prepared) != 0 {
		t.Fatal(w.Code)
	}
}

func TestTokenNeverInLogsOrPages(t *testing.T) {
	x := newBox(t)
	full(x)
	x.logIn(token+"x", nil)
	c := x.login(t)
	for _, p := range []string{"/", "/channels", "/governance", "/pause", "/cs", "/exit", "/login"} {
		c.get(p)
	}
	c.execute(c.prepare(t, "wallet-release", nil, nil).ID, "", "")
	x.logIn(token, map[string]string{"Origin": "http://evil.example"})
	writeToken(t, x.tokenFile, token, 0o644)
	c.get("/")
	for _, b := range append(x.bodies, x.logs.String()) {
		if strings.Contains(b, token) {
			t.Fatal("the token is in", b)
		}
	}
	if x.logs.Len() == 0 {
		t.Fatal("nothing was logged")
	}
}
