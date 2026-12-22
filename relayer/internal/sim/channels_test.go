package sim

import (
	"context"
	"encoding/json"
	"os"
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
