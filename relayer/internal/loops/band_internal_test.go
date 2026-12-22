package loops

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type vectorParams struct {
	BandDown     string
	BandUp       string
	BandMinTrade int64
	BandIdleDays int64
}

func micros(t *testing.T, s string) int64 {
	t.Helper()
	v, err := units.ParseCsUSDC(s)
	if err != nil {
		t.Fatal(err)
	}
	return int64(v)
}

func (v vectorParams) params(t *testing.T, at int64) contracts.BandParams {
	p := func(x int64) contracts.BandParam { return contracts.BandParam{Value: x, ExecutedAtMs: at} }
	return contracts.BandParams{BandDown: p(micros(t, v.BandDown)), BandUp: p(micros(t, v.BandUp)),
		BandMinTrade: p(v.BandMinTrade), BandIdleDays: p(v.BandIdleDays)}
}

// TestBandDayVectors: certs.band_day of the Credits plan, the parameters resolved from what was observed.
func TestBandDayVectors(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../../testvectors/certs.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		BandDays []struct {
			Name           string
			Held, DaySums  []int64
			LastQualifying int64
			Params         struct {
				Previous, Current vectorParams
				ExecutedAt        int64
			}
			Blocked bool
			BandDay []int64
		}
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.BandDays) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range file.BandDays {
		var h bandHistory
		h.observe(v.Params.Previous.params(t, 0))
		cur := v.Params.Current.params(t, v.Params.ExecutedAt)
		// a parameter the change left as it was keeps its own execution time
		if v.Params.Current == v.Params.Previous {
			cur = v.Params.Previous.params(t, 0)
		}
		h.observe(cur)
		day := uint64(v.DaySums[0])
		p, ok := h.at(int64(day) * dayMillis)
		if !ok {
			t.Fatal(v.Name, "parameters unknown")
		}
		sums := contracts.BandDaySums{Day: day - 1}
		for i := range sums.ByThreshold {
			x := &sums.ByThreshold[i]
			x.CS, x.Usdc, x.LastDay = units.CS(v.DaySums[1]), units.CsUSDC(v.DaySums[2]), v.LastQualifying
		}
		f, ok := BandDayOf(contracts.Market{Day: v.Held[0], Ref: units.Price(v.Held[1])}, sums, p, v.Blocked, day)
		if !ok {
			t.Fatal(v.Name, "not signed")
		}
		for i, s := range f.Fields[len(f.Fields)-4:] {
			if s != strconv.FormatInt(v.BandDay[i], 10) {
				t.Fatal(v.Name, f.Fields, v.BandDay)
			}
		}
	}
}

// TestBandParamsUnknownAfterAChangeNotSeen: with no value known to have counted, nothing is resolved.
func TestBandParamsUnknownAfterAChangeNotSeen(t *testing.T) {
	t.Parallel()
	p := func(v, at int64) contracts.BandParam { return contracts.BandParam{Value: v, ExecutedAtMs: at} }
	var h bandHistory
	h.observe(contracts.BandParams{BandDown: p(50_000, 0), BandUp: p(200_000, 10*dayMillis),
		BandMinTrade: p(100_000_000, 0), BandIdleDays: p(3, 0)})
	if _, ok := h.at(12 * dayMillis); ok {
		t.Fatal("a change 2 days old, what was before never seen")
	}
	if got, ok := h.at(17 * dayMillis); !ok || got.BandUp.Value != 200_000 {
		t.Fatal(ok, got.BandUp)
	}
}
