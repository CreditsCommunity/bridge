package scenarios

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

func TestStressParameters(t *testing.T) {
	p, err := parseStress("n=20+100+300, seed=7,minutes=5,jump=0,burns=9,spammers=2")
	want := stressParams{Seed: 7, N: []int{20, 100, 300}, Jump: 0, Minutes: 5, Burns: 9, Spammers: 2}
	if err != nil || !reflect.DeepEqual(p, want) {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err := parseStress(""); err != nil || len(p.N) != 1 || p.Seed != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []string{"n=", "n=0", "n=20+x", "sede=1", "minutes=-1", "seed"} {
		if _, err := parseStress(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestSpread(t *testing.T) {
	s := spreadOf([]float64{4, 1, 3, 2}, []int64{60_000, 0, 30_000, 10_000})
	if s != (spread{N: 4, Median: 3, P95: 4, Max: 4, PerMinute: 3}) {
		t.Fatalf("%+v", s)
	}
	if s := spreadOf(nil, nil); s.N != 0 {
		t.Fatalf("%+v", s)
	}
}

func relayRow(seq int64, kind, fields string, state credits.TxState) []credits.ContractTx {
	call, st := credits.TxID{Seq: seq}, credits.TxID{Seq: seq + 1}
	return []credits.ContractTx{{ID: call, Kind: credits.KindCall, Method: "relay", State: state, StateTx: st,
		Params: []*general.Variant{credits.VString(kind), credits.VString(fields)}},
		{ID: st, Kind: credits.KindState, TimeMs: seq * 10, StartTx: call}}
}

func TestAPaymentMadeTwiceIsSeen(t *testing.T) {
	rows := append(relayRow(1, "Burn", "5|0|a", credits.StateSuccess), relayRow(4, "Burn", "6|0|a", credits.StateSuccess)...)
	rows = append(rows, relayRow(7, "Burn", "5|0|a", credits.StateFailed)...)
	got, err := landed(rows)
	if err != nil || got["Burn"]["5"] != 10 || got["Burn"]["6"] != 40 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := landed(append(rows, relayRow(10, "Burn", "5|0|a", credits.StateSuccess)...)); err == nil ||
		!strings.Contains(err.Error(), "twice") {
		t.Fatalf("a second record of one burn: %v", err)
	}
}

func TestTogetherCountsEveryFailure(t *testing.T) {
	bad := func(context.Context) error { return errors.New("no") }
	good := func(context.Context) error { return nil }
	err := together(context.Background(), 2, []func(context.Context) error{bad, good, bad, bad, bad})
	if err == nil || !strings.Contains(err.Error(), "4 of 5 failed") {
		t.Fatal(err)
	}
}

// A batch call is as many certificates as entries answered applied.
func TestLandedReadsBatches(t *testing.T) {
	v := credits.VString
	call, st := credits.TxID{Seq: 1}, credits.TxID{Seq: 2}
	rows := []credits.ContractTx{{ID: call, Kind: credits.KindCall, Method: "relayMany", State: credits.StateSuccess,
		StateTx: st, Params: []*general.Variant{v("Burn"), v("5|0|a#s\n6|0|a#s")}},
		{ID: st, Kind: credits.KindState, TimeMs: 20, StartTx: call, Return: "applied\norder"}}
	got, err := landed(rows)
	if err != nil || len(got["Burn"]) != 1 || got["Burn"]["5"] != 20 {
		t.Fatalf("%v %v", got, err)
	}
	rows = append(rows, relayRow(4, "Burn", "5|0|a", credits.StateSuccess)...)
	if _, err := landed(rows); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("a second record of one burn: %v", err)
	}
}
