package sim

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

func TestChannelAccumulatorVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../testvectors/certs.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Channels []struct {
			Channel string
			Records []struct{ Key, RecordHash string }
			Count   uint64
			Acc     string
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Channels) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range v.Channels {
		e := &chanEnd{name: c.Channel}
		for _, r := range c.Records {
			e.add(r.Key, [32]byte(hexutil.MustDecode(r.RecordHash)))
		}
		if e.count != c.Count || hexutil.Encode(e.acc[:]) != c.Acc {
			t.Errorf("%s: count %d acc %x, want %d %s", c.Channel, e.count, e.acc, c.Count, c.Acc)
		}
	}
}

// ret is the last answer of a fixture of the real contracts.
func ret(t *testing.T, contract, getter string) string {
	t.Helper()
	raw, err := os.ReadFile("../contracts/testdata/" + contract + "/" + getter + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	line := lines[len(lines)-1]
	var a struct{ Ret string }
	if err := json.Unmarshal([]byte(line), &a); err != nil {
		t.Fatal(err)
	}
	return a.Ret
}

// The channel ends, the snapshot words and the state fields of each model are those the built contracts answer.
func TestShapesMatchTheFixturesOfTheContracts(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	for name, c := range map[string]contracts.Common{"token": w.Token(0), "mint": w.Mint(0), "custody": w.Custody(0),
		"bonds": w.Bonds(0), "exchange": w.Exchange(0)} {
		ends, err := c.Channels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, e := range ends {
			got = append(got, e.Channel+"|"+e.Role)
		}
		for _, line := range strings.Split(ret(t, name, "getChannels"), "\n") {
			f := strings.Split(line, "|")
			want = append(want, f[0]+"|"+f[1])
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s channels %v, want %v", name, got, want)
		}
		// a call of the hour takes the snapshot
		target := map[string]cert.Target{"token": 1, "custody": 2, "exchange": 3, "bonds": 8, "mint": 9}[name]
		if _, err := c.Relay(ctx, w.Sign(w.GenesisFact(), 0, 1)); err == nil {
			t.Fatal("a second genesis")
		}
		if err := w.userCall(target, w.Identities[0].NodeWallet, txInfo{method: "poke"},
			func(cc *callCtx, m model) { m.begin(cc) }); err != nil {
			t.Fatal(err)
		}
		snaps, err := c.Snapshot(ctx)
		if err != nil || len(snaps) != 1 {
			t.Fatalf("%s: %d snapshots, %v", name, len(snaps), err)
		}
		line, _, _ := strings.Cut(ret(t, name, "getSnapshot"), "\n")
		if words := strings.Count(line, "|"); len(snaps[0].Words) != words {
			t.Errorf("%s: %d snapshot words, want %d (%s)", name, len(snaps[0].Words), words, strconv.Quote(line))
		}
		state, err := c.StateRaw(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := len(strings.Split(state, "|")), len(strings.Split(ret(t, name, "getState"), "|")); got != want {
			t.Errorf("%s state %q: %d fields, want %d", name, state, got, want)
		}
		params, err := c.Params(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := len(params), len(strings.Split(ret(t, name, "getParams"), "|")); got != want {
			t.Errorf("%s params %v: want %d", name, params, want)
		}
	}
}

// The five contracts of part 2: channel ends, snapshot words, state, params and record keys as the built contracts
// answer them.
func TestShapesOfPartTwoMatchTheFixtures(t *testing.T) {
	w := NewWorld(Options{})
	ctx := context.Background()
	for name, c := range map[string]contracts.Common{"registry": w.Registry(0), "attest": w.Attest(0),
		"tally": w.Tally(0), "rewards": w.Rewards(0), "gov": w.Gov(0)} {
		isJSON := name != "attest"
		ends, err := c.Channels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, e := range ends {
			got = append(got, e.Channel+"|"+e.Role)
		}
		if isJSON {
			var rows []struct{ Channel, Role string }
			unmarshal(t, ret(t, name, "getChannels"), &rows)
			for _, r := range rows {
				want = append(want, r.Channel+"|"+r.Role)
			}
		} else {
			for _, line := range strings.Split(ret(t, name, "getChannels"), "\n") {
				f := strings.Split(line, "|")
				want = append(want, f[0]+"|"+f[1])
			}
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s channels %v, want %v", name, got, want)
		}
		target := map[string]cert.Target{"registry": 4, "attest": 5, "tally": 6, "gov": 7, "rewards": 10}[name]
		if err := w.userCall(target, w.Identities[0].NodeWallet, txInfo{method: "poke"},
			func(cc *callCtx, m model) { m.begin(cc) }); err != nil {
			t.Fatal(err)
		}
		snaps, err := c.Snapshot(ctx)
		if err != nil || len(snaps) != 1 {
			t.Fatalf("%s: %d snapshots, %v", name, len(snaps), err)
		}
		words := 0
		if isJSON {
			var rows []struct{ Words []string }
			unmarshal(t, ret(t, name, "getSnapshot"), &rows)
			words = len(rows[0].Words)
		} else {
			line, _, _ := strings.Cut(ret(t, name, "getSnapshot"), "\n")
			words = strings.Count(line, "|")
		}
		if len(snaps[0].Words) != words {
			t.Errorf("%s: %d snapshot words, want %d", name, len(snaps[0].Words), words)
		}
		state, err := c.StateRaw(ctx)
		if err != nil {
			t.Fatal(err)
		}
		fixture := ret(t, name, "getState")
		if got, want := strings.HasPrefix(state, "{"), strings.HasPrefix(fixture, "{"); got != want {
			t.Errorf("%s state %q", name, state)
		}
		if strings.HasPrefix(fixture, "{") {
			keys := func(s string) []string {
				var m map[string]any
				unmarshal(t, s, &m)
				return sortedKeys(m)
			}
			if got, want := keys(state), keys(fixture); !slices.Equal(got, want) {
				t.Errorf("%s state %v, want %v", name, got, want)
			}
		} else if got, want := len(strings.Split(state, "|")), len(strings.Split(fixture, "|")); got != want {
			t.Errorf("%s state %q: %d fields, want %d", name, state, got, want)
		}
		if name == "registry" || name == "gov" {
			continue
		}
		params, err := c.Params(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := len(strings.Split(ret(t, name, "getParams"), "|"))
		if name == "rewards" {
			var m map[string]any
			unmarshal(t, ret(t, name, "getParams"), &m)
			n = len(m)
		}
		if len(params) != n {
			t.Errorf("%s params %v: want %d", name, params, n)
		}
	}
}

func unmarshal(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
}
