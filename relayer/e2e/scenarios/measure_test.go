package scenarios

import (
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

func TestAHopGivesMedianNinetiethAndSlowest(t *testing.T) {
	var took []float64
	for i := 20; i >= 1; i-- {
		took = append(took, float64(i))
	}
	s := statOf(took, 22)
	if s.N != 20 || s.Missing != 2 || s.Median != 11 || s.P90 != 19 || s.Max != 20 {
		t.Fatalf("%+v", s)
	}
	if e := statOf(nil, 3); e.N != 0 || e.Missing != 3 || e.Max != 0 {
		t.Fatalf("%+v", e)
	}
}

func text(v string) *general.Variant { return &general.Variant{VString: &v} }

// called is a successful call and its state row, sealed at ms.
func called(seq int64, ms int64, method, answer string, params ...string) []credits.ContractTx {
	call := credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Method: method,
		State: credits.StateSuccess, StateTx: credits.TxID{Seq: seq + 1}, Source: [32]byte{1}, TimeMs: ms - 100}
	for _, p := range params {
		call.Params = append(call.Params, text(p))
	}
	return []credits.ContractTx{call, {ID: credits.TxID{Seq: seq + 1}, Kind: credits.KindState,
		StartTx: call.ID, Return: answer, TimeMs: ms}}
}

func TestEveryHopIsFromTheStartOfTheUsersRequest(t *testing.T) {
	exchange, buyer := [32]byte{9}, [32]byte{5}
	mintRows := called(10, 11_000, "relay", "applied", "Mint", "7|x", "", "s")
	token := called(20, 13_000, "relayMany", "applied", "MintOrder", "7|x#s")
	token = append(token, called(30, 40_000, "relay", "applied", "ExchangeDebits", "0|1|h", "0:3:0:w:1,1:4:0:w:1", "s")...)
	token = append(token, called(32, 50_000, "relay", "applied", "ExchangeDebits", "2|2|h", "2:3:0:w:1", "s")...)
	custody := called(40, 25_000, "relayMany", "applied", "Burn", "2|x#s")
	ex := called(50, 22_000, "relayMany", "applied", "ExchangeCredit", "3|x#s")
	// CS from Exchange: one before the request is not its delivery
	ex = append(ex, credits.ContractTx{Kind: credits.KindTransfer, Source: exchange, Target: buyer, TimeMs: 500},
		credits.ContractTx{Kind: credits.KindTransfer, Source: exchange, Target: buyer, TimeMs: 61_000},
		credits.ContractTx{Kind: credits.KindTransfer, Source: exchange, Target: buyer, TimeMs: 90_000})
	got, err := hopReport(hopRows{mint: mintRows, token: token, custody: custody, exchange: ex, exchangeKey: exchange},
		hopItems{
			deposits:  []item{{id: 7, startMs: 1000, wallet: [32]byte{4}}},
			burns:     []item{{id: 2, startMs: 5000}, {id: 99, startMs: 5000}},
			purchases: []item{{id: 3, startMs: 2000, wallet: buyer}},
		})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]float64{"deposit.minted": 10, "deposit.credited": 12, "withdrawal.recorded": 20,
		"purchase.inExchange": 20, "purchase.settled": 48, "purchase.csDelivered": 59} {
		if s := got[name]; s.N != 1 || s.Median != want || s.Max != want {
			t.Errorf("%s: %+v, want %v", name, s, want)
		}
	}
	if got["withdrawal.recorded"].Missing != 1 || got["deposit.csDelivered"].Missing != 1 {
		t.Errorf("%+v", got)
	}
}

func TestCallsAreCountedByMethodWithTheirCertificates(t *testing.T) {
	log := strings.NewReader("flow A relayMany:MintOrder 0 1\nflow A relayMany:MintOrder 1 2\nflow B attest 0 3\n" +
		"flow X relayMany:MintOrder 0 4\nnoise\n")
	rows := called(20, 13_000, "relayMany", "applied\napplied", "MintOrder", "7|x#s\n8|x#s")
	rows = append(rows, called(30, 14_000, "relay", "applied", "MintOrder", "9|x", "", "s")...)
	// before the window
	rows = append(rows, called(40, 5_000, "relay", "applied", "MintOrder", "1|x", "", "s")...)
	got, err := callReport(log, map[string]bool{"A": true, "B": true}, rows, map[[32]byte]bool{{1}: true}, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	many := got["relayMany:MintOrder"]
	if many != (callCount{Sent: 2, Refused: 1, OnChain: 1, Certificates: 2}) {
		t.Fatalf("%+v", many)
	}
	if got["relay:MintOrder"] != (callCount{OnChain: 1, Certificates: 1}) || got["attest"] != (callCount{Sent: 1}) {
		t.Fatalf("%+v", got)
	}
}
