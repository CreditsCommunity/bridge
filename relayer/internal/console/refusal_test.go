package console_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A refusal of a tab the console knows is its own answer, and it proves it: the page then says "sign in again" and not
// that another program holds the port. The secret is ended all the same, and nothing was prepared.
func TestARefusalOfAKnownTabIsProved(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	body := `{"Kind":"wallet-release"}`
	proved := func(w response, nonce string) {
		t.Helper()
		want := mac(c.secret, "response", nonce, fmt.Sprint(http.StatusForbidden), digest(w.Body.String()))
		if w.Code != http.StatusForbidden || w.Header().Get("X-Console-Proof") != want {
			t.Fatalf("status %d, proof %q, body %s", w.Code, w.Header().Get("X-Console-Proof"), w.Body)
		}
		if !strings.Contains(w.Body.String(), `"SignIn":true`) || len(x.fake.Prepared) != 0 {
			t.Fatalf("body %s, prepared %d", w.Body, len(x.fake.Prepared))
		}
	}
	// idle for 30 minutes
	x.clk.Advance(31 * time.Minute)
	nonce := strings.Repeat("a1", 16)
	h := map[string]string{"X-Console-Nonce": nonce,
		"X-Console-Proof": mac(c.secret, "request", "/api/prepare", nonce, digest(body))}
	proved(c.apiWith("/api/prepare", body, h), nonce)
	// the idle secret is gone: the same tab again is a stranger, and gets no proof
	if w := c.api("/api/prepare", body); w.Code != http.StatusForbidden || w.Header().Get("X-Console-Proof") != "" {
		t.Fatal("an ended secret is still answered with a proof", w.Code)
	}
	// a proof made with another secret gets none either
	other := &client{x: x, cookie: c.cookie, secret: strings.Repeat("00", 32)}
	if w := other.api("/api/prepare", body); w.Code != http.StatusForbidden || w.Header().Get("X-Console-Proof") != "" {
		t.Fatal("a stranger is answered with a proof", w.Code)
	}
}

// A request sent twice is refused with a proof too, and is not run.
func TestAReplayedRequestIsRefusedWithAProof(t *testing.T) {
	x := newBox(t)
	c := x.login(t)
	nonce, body := strings.Repeat("b2", 16), `{"Kind":"wallet-release"}`
	h := map[string]string{"X-Console-Nonce": nonce,
		"X-Console-Proof": mac(c.secret, "request", "/api/prepare", nonce, digest(body))}
	if w := c.apiWith("/api/prepare", body, h); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	w := c.apiWith("/api/prepare", body, h)
	want := mac(c.secret, "response", nonce, fmt.Sprint(http.StatusForbidden), digest(w.Body.String()))
	if w.Code != http.StatusForbidden || w.Header().Get("X-Console-Proof") != want || len(x.fake.Prepared) != 1 {
		t.Fatal("replayed", w.Code, len(x.fake.Prepared), w.Header().Get("X-Console-Proof"))
	}
}
