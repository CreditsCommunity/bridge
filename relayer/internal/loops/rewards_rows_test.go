package loops

import (
	"maps"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// reports is a store that keeps reports only.
type reports struct {
	StoreAPI
	m map[string][]byte
}

func (r reports) Report(key string) ([]byte, bool, error) {
	v, ok := r.m[key]
	return v, ok, nil
}

func (r reports) PutReport(key string, data []byte) error {
	r.m[key] = data
	return nil
}

func (r reports) SetReports(set map[string][]byte, drop []string) error {
	maps.Copy(r.m, set)
	for _, key := range drop {
		delete(r.m, key)
	}
	return nil
}

// A replaced block takes a state that read it back to the kept one, or to the start if that read it too.
func TestRewindAfterAReplacedBlock(t *testing.T) {
	at := func(seq int64) rwState {
		s := rwState{Last: rwAnchor{ID: credits.TxID{Seq: seq}}}
		s.init()
		return s
	}
	for u, want := range map[int64]int64{901: 600, 600: 300, 301: 300, 300: 0, 200: 0} {
		e := &Env{Store: reports{m: map[string][]byte{}}}
		kept := rwStored{Now: at(300)}
		kept.Now.push(rwCall{ID: credits.TxID{Seq: 290}})
		e.checkpoint("k", &kept)
		st := rwStored{Now: at(600), CheckSeq: kept.CheckSeq}
		st.Now.Tail, st.Now.Head = 7, 7
		if err := e.replaced("k", &st, u); err != nil {
			t.Fatal(err)
		}
		calls := 0
		if want == 300 {
			calls = 1
		}
		if st.Now.Last.ID.Seq != want || st.Now.Uncertain != u || len(st.Now.open) != calls || st.Now.Head != 7 {
			t.Errorf("block %d: at %d with %d calls from %d", u, st.Now.Last.ID.Seq, len(st.Now.open), st.Now.Head)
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
