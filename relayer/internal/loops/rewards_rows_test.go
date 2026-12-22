package loops

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// A replaced block drops every stored state that holds anything learnt from it or above it, not only rows read.
func TestRewindDropsWhatDependsOnAReplacedBlock(t *testing.T) {
	at := func(seq int64) credits.TxID { return credits.TxID{Seq: seq} }
	for name, learnt := range map[string]func(s *rwState){
		"the search ahead": func(s *rwState) { s.Ahead.Row.ID = at(900) },
		"an open call":     func(s *rwState) { s.Open = []rwCall{{StateTx: at(900)}} },
		"a kept outcome":   func(s *rwState) { s.Cached = rwOutcomes{at(100): {StateTx: at(900)}} },
	} {
		state := func(last int64) rwState {
			s := rwState{Last: rwAnchor{ID: at(last)}}
			learnt(&s)
			return s
		}
		older := rwState{Last: rwAnchor{ID: at(50)}}
		check := state(300)
		st := rwStored{Now: state(600), Check: &check}
		st.replaced(800)
		if st.Now.Last != (rwAnchor{}) || st.Check != nil {
			t.Errorf("%s: kept %d, %v", name, st.Now.Last.ID.Seq, st.Check)
		}
		st = rwStored{Now: state(600), Check: &older}
		st.replaced(800)
		if st.Now.Last.ID.Seq != 50 {
			t.Errorf("%s: at %d, not at the older state", name, st.Now.Last.ID.Seq)
		}
		st = rwStored{Now: state(600), Check: &older}
		st.replaced(901)
		if st.Now.Last.ID.Seq != 600 || st.Now.Uncertain != 901 {
			t.Errorf("%s: a block above rewinds to %d", name, st.Now.Last.ID.Seq)
		}
	}
}

// The forms and ranges of an amount as the contract takes them.
func TestDecimalUnitsAsTheContract(t *testing.T) {
	for text, want := range map[string]int64{
		"100.000000": 100_000_000, "1.0000000": 1_000_000, "1E+2": 100_000_000, "1e2": 100_000_000,
		"+1000000000e-7": 100_000_000, "0.1E3": 100_000_000, "100.": 100_000_000, ".5": 500_000, "0.000001": 1,
		"000000000000000000000001": 1_000_000, "1000000": 1_000_000_000_000,
	} {
		if got, ok := decimalUnits(text, rwMaxDeposit, true); !ok || got != want {
			t.Errorf("%q: %d %v", text, got, ok)
		}
	}
	for _, text := range []string{"", ".", "1.0000001", "1E-7", "1000000.000001", "1E+7", "1E+9999999999", "1E-9999999999",
		"-1", "1,5", " 1", "0x10", "NaN", "1_000", "0", "0.000000"} {
		if got, ok := decimalUnits(text, rwMaxDeposit, true); ok {
			t.Errorf("%q: %d", text, got)
		}
	}
	// a price may be zero, however it is written
	for _, text := range []string{"0", "-0", "0.000000", "0E+999999999"} {
		if got, ok := decimalUnits(text, rwMaxPrice, false); !ok || got != 0 {
			t.Errorf("%q: %d %v", text, got, ok)
		}
	}
}
