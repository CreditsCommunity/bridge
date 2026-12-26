package scenarios

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// A certificate is timed by the state of the last call that applied one, alone or in a batch; a batch's entries that
// were not applied count for nothing.
func TestLoadTimesCountAppliedCertificates(t *testing.T) {
	v := credits.VString
	call := func(seq int64, method, state string, ms int64, answer string, params ...*general.Variant) []credits.ContractTx {
		c, s := credits.TxID{Seq: seq}, credits.TxID{Seq: seq + 1}
		status := credits.StateSuccess
		if state == "failed" {
			status = credits.StateFailed
		}
		return []credits.ContractTx{{ID: c, Kind: credits.KindCall, Method: method, State: status, StateTx: s,
			TimeMs: ms - 1, Params: params}, {ID: s, Kind: credits.KindState, TimeMs: ms, StartTx: c, Return: answer}}
	}
	var rows []credits.ContractTx
	rows = append(rows, call(10, "relayMany", "failed", 100, "", v("MintOrder"), v("0|x#s"))...)
	rows = append(rows, call(20, "relayMany", "ok", 200, "applied\napplied\nlater", v("MintOrder"),
		v("0|x#s\n1|x#s\n2|x#s"))...)
	rows = append(rows, call(30, "relay", "ok", 300, "applied", v("MintOrder"), v("2|x"), v(""), v("s"))...)
	rows = append(rows, call(40, "relayMany", "ok", 400, "done", v("MintOrder"), v("2|x#s"))...)
	got := loadTimes(rows, cert.MintOrder)
	if got.first.seq != 10 || got.first.ms != 99 || got.last.seq != 31 || got.last.ms != 300 || got.certificates != 3 {
		t.Fatalf("%+v", got)
	}
}

// Every transaction of a relayer is counted by the type it carries, a batch once; reports and the rest are other.
func TestLoadCallsCountBatches(t *testing.T) {
	log := strings.Join([]string{
		"flow w mint 0 16", "flow w mintMany 0 32", "flow w mintMany 1 48", "flow w reportMany 0 64",
		"flow w relay:MintOrder 0 80", "flow w relayMany:MintOrder 1 96", "flow w relayMany:ExchangeCredit 0 112",
		"flow other mintMany 0 128", "flow w attest 1 144", "called w mint 0 at x with 1", "nothing",
	}, "\n")
	got, other, err := loadCalls(strings.NewReader(log), map[string]bool{"w": true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]loadSent{"Mint": {3, 1}, "MintOrder": {2, 1}, "ExchangeCredit": {1, 0}}
	for kind, w := range want {
		if got[kind] != w {
			t.Fatal(kind, got[kind], w)
		}
	}
	if len(got) != len(want) || other != (loadSent{2, 1}) {
		t.Fatal(got, other)
	}
}
