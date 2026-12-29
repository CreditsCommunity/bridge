package sim

// Registry's post in the simulator: the type names it takes, and the drift check against the real contract's answers
// (testdata/common/post.json of internal/contracts, written by scripts/gen_fixtures.py).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// postAnswer posts typ and key and returns the refusal's reason, "" when the post is taken.
func postAnswer(t *testing.T, w *World, typ, key string) string {
	t.Helper()
	if err := w.PostRaw(0, typ, key, [65]byte{1}); err != nil {
		return w.lastRefusal
	}
	return ""
}

func TestPostTypeNames(t *testing.T) {
	w := NewWorld(Options{})
	names := []string{"Nonsense", "x", strings.Repeat("A", 32)}
	for i := range cert.TypeStrings {
		names = append(names, cert.Type(i).Name())
	}
	for _, typ := range names {
		if got := postAnswer(t, w, typ, "7"); got != "" {
			t.Errorf("%q refused: %s", typ, got)
		}
	}
	for _, typ := range []string{"", strings.Repeat("A", 33), "Mint1", "Mint ", " Mint", "Mint(", "M\u00efnt"} {
		if got := postAnswer(t, w, typ, "7"); got != "state: type" {
			t.Errorf("%q: %q", typ, got)
		}
	}
}

func TestPostDrift(t *testing.T) {
	raw, err := os.ReadFile("../contracts/testdata/common/post.json")
	if err != nil {
		t.Fatal(err)
	}
	var calls []struct {
		Type, Key, Error string
		OK               bool
	}
	if err := json.Unmarshal(raw, &calls); err != nil {
		t.Fatal(err)
	}
	w := NewWorld(Options{})
	taken := map[string]bool{}
	for _, c := range calls {
		_, want, _ := strings.Cut(c.Error, "IllegalStateException: ")
		if c.OK != (c.Error == "") || !c.OK && want == "" {
			t.Fatalf("%+v: not an answer of the contract", c)
		}
		if got := postAnswer(t, w, c.Type, c.Key); got != want {
			t.Errorf("post(%q, %q): simulator %q, contract %q", c.Type, c.Key, got, want)
		}
		taken[c.Type] = taken[c.Type] || c.OK
	}
	for i := range cert.TypeStrings {
		if name := cert.Type(i).Name(); !taken[name] {
			t.Errorf("the contract's answers have no post of %s taken", name)
		}
	}
}
