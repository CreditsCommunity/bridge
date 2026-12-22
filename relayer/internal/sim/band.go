package sim

import (
	"math/big"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Exchange's held band and the fill accumulators (exchange/Band.java).

const (
	bandDownMax  = 20
	bandUpMax    = 100
	bandDaysKept = 3
	volumeDays   = 8
)

var bandThresholds = [4]int64{10_000_000, 100_000_000, 1_000_000_000, 10_000_000_000}

type daySum struct{ cs, usdc, n, last int64 }

type daySlot struct {
	day int64
	sum [4]daySum
}

type volSlot struct{ day, cs, usdc int64 }

type bandState struct {
	day              int64
	ref, floor, ceil int64
	acc              [bandDaysKept]daySlot // newest first, day -1 never written
	lastPrice        int64
	appliedDays      uint64 // bit i: day-i had its BandDay
	vol              [volumeDays]volSlot
}

func newBand() bandState {
	b := bandState{day: -1}
	for i := range b.acc {
		b.acc[i].day = -1
		for t := range b.acc[i].sum {
			b.acc[i].sum[t].last = -1
		}
	}
	for i := range b.vol {
		b.vol[i].day = -1
	}
	return b
}

func (b *bandState) rollVol(d int64) {
	if b.vol[0].day == d {
		return
	}
	shift := int64(volumeDays)
	if b.vol[0].day >= 0 {
		shift = min(volumeDays, d-b.vol[0].day)
	}
	for i := volumeDays - 1; i >= 0; i-- {
		if src := int64(i) - shift; src < 0 {
			b.vol[i] = volSlot{day: -1}
		} else {
			b.vol[i] = b.vol[src]
		}
	}
	b.vol[0].day = d
}

func (b *bandState) rollAcc(d int64) {
	top := b.acc[0].day
	if top == d {
		return
	}
	carry := b.acc[0].sum
	shift := int64(bandDaysKept)
	if top >= 0 {
		shift = min(bandDaysKept, d-top)
	}
	for i := bandDaysKept - 1; i >= 0; i-- {
		if src := int64(i) - shift; src >= 0 {
			b.acc[i] = b.acc[src]
			continue
		}
		s := daySlot{day: d - int64(i)}
		for t := range s.sum {
			s.sum[t].last = carry[t].last
		}
		b.acc[i] = s
	}
}

func (b *bandState) addFill(d int64, taker, maker [32]byte, cs, usdc int64) {
	b.rollVol(d)
	b.vol[0].cs += cs
	b.vol[0].usdc += usdc
	if cs > 0 {
		b.lastPrice = usdc * 1_000_000 / cs
	}
	b.rollAcc(d)
	if taker == maker {
		return
	}
	for t, threshold := range bandThresholds {
		if usdc >= threshold {
			x := &b.acc[0].sum[t]
			x.cs += cs
			x.usdc += usdc
			x.n++
			x.last = d
		}
	}
}

// certify is relay BandDay: a newer day, today or yesterday, inside the ratchet from the held band.
func (b *bandState) certify(d, today, r, f, c int64) {
	if d <= b.day {
		throw("done", "band day")
	}
	if d > today || d < today-1 {
		throw("time", "band day")
	}
	n := d - b.day
	lo, hi := b.ref, b.ref
	for i := int64(0); i < n && lo > 1; i++ {
		lo = lo * (100 - bandDownMax) / 100
	}
	for i := int64(0); i < n && hi < maxPrice; i++ {
		hi = min(maxPrice, hi*(100+bandUpMax)/100)
	}
	if r < max(1, lo) || r > hi || f < (r*(100-bandDownMax)+99)/100 || f > r || c < r+1 || c > r*(100+bandUpMax)/100 {
		throw("cap", "band ratchet")
	}
	if n >= 64 {
		b.appliedDays = 1
	} else {
		b.appliedDays = b.appliedDays<<n | 1
	}
	b.day, b.ref, b.floor, b.ceil = d, r, f, c
}

func (b *bandState) done(d, today int64) string {
	if d > b.day {
		if d >= today-1 {
			return "none"
		}
		return "stale"
	}
	if b.day-d < 64 && b.appliedDays>>(b.day-d)&1 != 0 {
		return "applied"
	}
	return "stale"
}

// sums is getBandDay(d) for d in [today-2, today].
func (b *bandState) sums(d, today int64) (out contracts.BandDaySums, ok bool) {
	if d < 0 || d < today-2 || d > today {
		return out, false
	}
	out.Day = uint64(d)
	k := 0
	for k < bandDaysKept && b.acc[k].day != d {
		k++
	}
	for t := range out.ByThreshold {
		x := &out.ByThreshold[t]
		x.LastDay = -1
		switch {
		case k < bandDaysKept:
			s := b.acc[k].sum[t]
			x.CS, x.Usdc, x.N, x.LastDay = units.CS(s.cs), units.CsUSDC(s.usdc), uint64(s.n), s.last
		case b.acc[0].day >= 0 && b.acc[0].day < d:
			x.LastDay = b.acc[0].sum[t].last
		}
	}
	return out, true
}

func (b *bandState) vwap7(today int64) int64 {
	cs, usdc := new(big.Int), new(big.Int)
	for _, v := range b.vol {
		if v.day >= 0 && v.day < today && v.day >= today-7 {
			cs.Add(cs, big.NewInt(v.cs))
			usdc.Add(usdc, big.NewInt(v.usdc))
		}
	}
	if cs.Sign() == 0 {
		return 0
	}
	return usdc.Quo(usdc.Mul(usdc, big.NewInt(1_000_000)), cs).Int64()
}
