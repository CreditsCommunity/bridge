package loops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// AlarmBandRatchet is a computed band that Exchange's hard ratchet would refuse: nothing is signed.
	AlarmBandRatchet = "band-ratchet"
	// AlarmBandParams is a band parameter whose value at the start of the day this relayer never saw.
	AlarmBandParams = "band-params-unknown"

	dayMillis = 86_400_000
	weekDays  = 7
	// wholeShare is 1 in the units of bandDown and bandUp.
	wholeShare = 1_000_000
	// maxBandPrice is Exchange's highest price, 10^6 csUSDC.
	maxBandPrice = 1_000_000_000_000
	// Exchange's hard caps on a band, in parts of wholeShare.
	ratchetDown, ratchetUp = 200_000, 1_000_000
	bandHistoryKept        = 16
	bandParamsReport       = "bandParams"
)

// bandThresholds are the fill sizes Exchange sums apart, in csUSDC units.
var bandThresholds = [4]int64{10_000_000, 100_000_000, 1_000_000_000, 10_000_000_000}

// bandHistory is what was seen of Gov's four band parameters (bandDown, bandUp, bandMinTrade, bandIdleDays), oldest
// first. getBandParams shows only the present values, and a risk-raising one counts 7 days later.
type bandHistory [4][]contracts.BandParam

func (h *bandHistory) observe(p contracts.BandParams) (changed bool) {
	for i, v := range []contracts.BandParam{p.BandDown, p.BandUp, p.BandMinTrade, p.BandIdleDays} {
		if n := len(h[i]); n == 0 || h[i][n-1] != v {
			h[i] = append(h[i], v)
			if len(h[i]) > bandHistoryKept {
				h[i] = slices.Delete(h[i], 0, 1)
			}
			changed = true
		}
	}
	return changed
}

// at is the parameters as they count at t0 (certs.band_params): the change executed last by t0, a risk-raising one only
// if executed 7 days before. ok is false when the value that counted 7 days before t0 was never seen.
func (h *bandHistory) at(t0 int64) (out contracts.BandParams, ok bool) {
	for i, dst := range []*contracts.BandParam{&out.BandDown, &out.BandUp, &out.BandMinTrade, &out.BandIdleDays} {
		week := t0 - weekDays*dayMillis
		base := -1
		for j, v := range h[i] {
			if v.ExecutedAtMs <= week {
				base = j
			}
		}
		if base < 0 {
			return contracts.BandParams{}, false
		}
		eff := h[i][base]
		for _, v := range h[i][base+1:] {
			// bandDown and bandUp raise the risk when larger, bandMinTrade and bandIdleDays when smaller
			raises := v.Value > eff.Value
			if i >= 2 {
				raises = v.Value < eff.Value
			}
			if v.ExecutedAtMs <= t0 && !raises {
				eff = v
			}
		}
		*dst = eff
	}
	return out, true
}

// BandDayOf is certs.band_day (spec 5.7.3): the BandDay of day from Exchange's held band, its sums of day - 1, the
// parameters as they count at 00:00 UTC of day and Gov's block flag then, in integers of 10^-6. ok is false for inputs
// out of range or a result that Exchange's ratchet would refuse.
func BandDayOf(held contracts.Market, sums contracts.BandDaySums, params contracts.BandParams, blocked bool,
	day uint64) (cert.Fact, bool) {
	down, up := params.BandDown.Value, params.BandUp.Value
	idle := params.BandIdleDays.Value
	i := slices.Index(bandThresholds[:], params.BandMinTrade.Value)
	heldRef := int64(held.Ref)
	if i < 0 || down < 0 || down >= wholeShare || up < 0 || up > ratchetUp || idle < 1 || idle > 1000 ||
		held.Day < 0 || day > 1<<32 || int64(day) <= held.Day || heldRef < 1 || heldRef > maxBandPrice {
		return cert.Fact{}, false
	}
	s := sums.ByThreshold[i]
	if s.CS < 0 || s.Usdc < 0 || s.LastDay < -1 || s.LastDay > 1<<32 {
		return cert.Fact{}, false
	}
	n := int64(day) - held.Day
	ref := heldRef
	switch {
	case blocked:
	case s.CS > 0:
		v := new(big.Int).Mul(big.NewInt(int64(s.Usdc)), big.NewInt(wholeShare))
		v.Quo(v, big.NewInt(int64(s.CS)))
		if !v.IsInt64() {
			return cert.Fact{}, false
		}
		ref = v.Int64()
	default:
		decay := min(n, max(0, int64(day)-1-s.LastDay-idle+1))
		for d := int64(0); d < decay && ref > 0; d++ {
			ref = ref * (wholeShare - down) / wholeShare // at most 10^18
		}
		ref = max(1, ref)
	}
	ref = min(ref, maxBandPrice)
	floor := (ref*(wholeShare-down) + wholeShare - 1) / wholeShare
	ceil := max(ref*(wholeShare+up)/wholeShare, ref+1)

	lo, hi := heldRef, heldRef
	for d := int64(0); d < n && lo > 1; d++ {
		lo = lo * (wholeShare - ratchetDown) / wholeShare
	}
	for d := int64(0); d < n && hi < maxBandPrice; d++ {
		hi = min(maxBandPrice, hi*(wholeShare+ratchetUp)/wholeShare)
	}
	if ref < max(1, lo) || ref > hi || floor < (ref*(wholeShare-ratchetDown)+wholeShare-1)/wholeShare || floor > ref ||
		ceil < ref+1 || ceil > ref*(wholeShare+ratchetUp)/wholeShare {
		return cert.Fact{}, false
	}
	f, err := cert.NewBandDay(day, units.Price(ref), units.Price(floor), units.Price(ceil))
	return f, err == nil
}

// bandInputs are the two paid reads of a day.
type bandInputs struct {
	Held contracts.Market
	Sums contracts.BandDaySums
}

// BandStep signs the BandDays Exchange still takes, yesterday's and today's, and has them relayed (spec 5.7.3). It
// observes Gov's parameters every cycle; the held band and a day's sums are paid reads, made once and kept.
//
// Yesterday's goes first: while it can land, the band today's is computed from is not fixed, and two relayers could
// sign different structs for today. The cursor is the last day whose band Exchange holds, or a later one, at depth.
func BandStep(ctx context.Context, e *Env) error {
	if e.Ten.Exchange == nil || e.Ten.Gov == nil || e.Ten.Mint == nil || e.View.NowMs == 0 {
		return nil
	}
	history, err := e.observeBand(ctx)
	if err != nil {
		return err
	}
	today := uint64(e.View.NowMs / dayMillis)
	done, err := e.Store.Cursor(store.CurBandDay)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if done >= today || !e.CanSign(cert.BandDay, false) {
		return nil
	}
	// until today's start is deep, a BandDay of the day before yesterday may still change the held band, and the sums
	// of yesterday are not final
	deepMs, ok, err := e.deepTimeMs(ctx)
	if err != nil || !ok || deepMs < int64(today)*dayMillis {
		return err
	}
	for day := max(done+1, today-1); day <= today; day++ {
		if passed, err := e.bandDay(ctx, history, day, today); err != nil || !passed {
			return err
		}
	}
	return nil
}

// bandDay has the BandDay of day, which is yesterday or today, signed if Exchange does not hold it; passed is true when
// it is held at depth. A day after yesterday is asked only once yesterday is passed.
func (e *Env) bandDay(ctx context.Context, history *bandHistory, day, today uint64) (passed bool, err error) {
	key := strconv.FormatUint(day, 10)
	cd, err := e.Ten.Exchange.CertDone(ctx, cert.BandDay, key)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if cd.State != "none" {
		// applied, as the head shows it: the day is passed once that is deep
		if deep, err := e.deepMark(ctx, store.CurBandDay, day); err != nil || deep < day {
			return false, err
		}
		return true, e.bandDone(day)
	}
	if _, signed, err := e.signed(cert.BandDay, key); err != nil || signed {
		return false, err
	}
	// before the genesis Exchange has no band: nothing is read, nothing to compare
	if _, opened, err := e.Ten.Exchange.Genesis(ctx); err != nil {
		return false, fmt.Errorf("loops: %w", err)
	} else if !opened {
		return false, nil
	}
	genesis := e.View.Genesis
	if genesis == nil {
		return false, nil // the file of the genesis is not at hand yet: its T0 is not known
	}
	in, err := e.bandInputsOf(ctx, day, today)
	if err != nil {
		return false, err
	}
	if day == today && in.Held.Day < int64(today-1) {
		return false, nil // a state behind the one that showed yesterday's: nothing to compute today's from
	}
	params, ok := history.at(int64(day) * dayMillis)
	if !ok {
		if history, err = e.rebuildBand(ctx, history); err != nil {
			return false, err
		}
		params, ok = history.at(int64(day) * dayMillis)
	}
	if !ok {
		e.alarm(AlarmBandParams, "day", day)
		return false, nil
	}
	raw, err := e.Ten.Mint.StateRaw(ctx)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	mint, err := contracts.ParseMintState(raw)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	// Mint keeps the time at which Gov executed the block
	blocked := mint.Blocked && mint.BlockedAtMs <= int64(day)*dayMillis
	if !blocked {
		// Gov's block counts from its execution, whether or not Mint has it yet
		approved, err := e.Ten.Gov.Approved(ctx)
		if err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		blocked = slices.ContainsFunc(approved, func(a contracts.VaultAction) bool {
			return a.Kind == "block" && a.ExecutedAtMs <= int64(day)*dayMillis
		})
	}
	// A market just opened has its bandIdleDays too (D17): the day of the genesis T0 stands for the last qualifying day
	// until a trade is later. certs.band_day takes Exchange's value as last_qualifying, -1 with no trade yet; the
	// difference is here, at the caller. T0 is the certificate's, the same for every relayer.
	sums := in.Sums
	for i := range sums.ByThreshold {
		sums.ByThreshold[i].LastDay = max(sums.ByThreshold[i].LastDay, int64(genesis.T0/dayMillis))
	}
	f, ok := BandDayOf(in.Held, sums, params, blocked, day)
	if !ok {
		// a peer's BandDay may have landed between the CertDone above and the Market read: ask again
		if cd, err = e.Ten.Exchange.CertDone(ctx, cert.BandDay, key); err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
		if cd.State != "none" {
			return false, nil // the next cycle passes the day, once it is deep
		}
		e.alarm(AlarmBandRatchet, "critical", true, "day", day, "held", in.Held.Ref, "heldDay", in.Held.Day)
		return false, nil
	}
	if e.Faults.Arg(faults.FalseCert) == cert.BandDay.Name() {
		if f, err = falseBandDay(day, int64(in.Held.Ref)); err != nil {
			return false, fmt.Errorf("loops: %w", err)
		}
	}
	seq, _ := e.deepSeq()
	err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: seq, Targets: []cert.Target{cert.TargetExchange}})
	switch {
	case errors.Is(err, store.ErrConflict):
		e.alarm(AlarmCertConflict, "day", day, "error", err)
		return false, nil
	case errors.Is(err, pipeline.ErrQueueFull):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("loops: band of day %d: %w", day, err)
	}
	return false, nil
}

// falseBandDay is the fault false-cert=BandDay: the held reference up by a half, inside the ratchet, whatever traded.
func falseBandDay(day uint64, held int64) (cert.Fact, error) {
	ref := min(held+held/2, maxBandPrice)
	floor := (ref*(wholeShare-ratchetDown) + wholeShare - 1) / wholeShare
	return cert.NewBandDay(day, units.Price(ref), units.Price(floor), units.Price(ref*(wholeShare+ratchetUp)/wholeShare))
}

func (e *Env) bandDone(day uint64) error {
	if err := e.Store.SetCursor(store.CurBandDay, day); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

func (e *Env) observeBand(ctx context.Context) (*bandHistory, error) {
	h := &bandHistory{}
	raw, ok, err := e.Store.Report(bandParamsReport)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, h); err != nil {
			return nil, fmt.Errorf("loops: band parameters: %w", errors.Join(store.ErrCorrupt, err))
		}
	}
	p, err := e.Ten.Gov.BandParams(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if !h.observe(p) {
		return h, nil
	}
	raw, err = json.Marshal(h)
	if err == nil {
		err = e.Store.PutReport(bandParamsReport, raw)
	}
	if err != nil {
		return nil, fmt.Errorf("loops: band parameters: %w", err)
	}
	return h, nil
}

// bandInputsOf is the held band and the sums of day - 1, read once and kept: each day's accumulator is archived. It is
// kept only if it is of a state the day can be computed from: the held band before the day and, for today's, not before
// yesterday's.
func (e *Env) bandInputsOf(ctx context.Context, day, today uint64) (in bandInputs, err error) {
	name := "band/" + strconv.FormatUint(day, 10)
	raw, ok, err := e.Store.Report(name)
	if err != nil {
		return in, fmt.Errorf("loops: %w", err)
	}
	if ok {
		if err := json.Unmarshal(raw, &in); err != nil {
			return in, fmt.Errorf("loops: band of day %d: %w", day, errors.Join(store.ErrCorrupt, err))
		}
		return in, nil
	}
	if in.Held, err = e.Ten.Exchange.Market(ctx); err != nil {
		return in, fmt.Errorf("loops: %w", err)
	}
	if in.Sums, err = e.Ten.Exchange.BandDay(ctx, day-1); err != nil {
		return in, fmt.Errorf("loops: %w", err)
	}
	if in.Held.Day >= int64(day) || day == today && in.Held.Day < int64(today-1) {
		return in, nil
	}
	if raw, err = json.Marshal(in); err == nil {
		err = e.Store.PutReport(name, raw)
	}
	if err != nil {
		return in, fmt.Errorf("loops: band of day %d: %w", day, err)
	}
	return in, nil
}

// ---- rebuilding from Gov ---------------------------------------------------------------------

const (
	bandGovReport = "band/gov"
	// bandReads bounds the paid getProposal reads of one step.
	bandReads = 8
)

// bandKeys are the band parameters in the order of bandHistory.
var bandKeys = []string{"bandDown", "bandUp", "bandMinTrade", "bandIdleDays"}

// bandInitial are the values before any decision (executedAt 0).
var bandInitial = [4]int64{50_000, 200_000, 100_000_000, 3}

// govRecord is an executed band parameter or price decision as Gov's history shows it.
type govRecord struct {
	Key          string
	Value        int64
	ExecutedAtMs int64
}

type bandGov struct {
	// Next is the first proposal not read.
	Next    uint64
	Records []govRecord
}

// rebuildBand adds to h the executed band decisions of Gov's history, each with its execution time, read a few per
// step and kept: after an outage a value that counted 7 days before was never observed. The initial values are the
// base only while Gov has evicted no record. The result is used only if it ends at the values Gov shows now.
func (e *Env) rebuildBand(ctx context.Context, h *bandHistory) (*bandHistory, error) {
	raw, err := e.Ten.Gov.StateRaw(ctx)
	if err != nil {
		return h, fmt.Errorf("loops: %w", err)
	}
	state, err := contracts.ParseGovState(raw)
	if err != nil {
		return h, fmt.Errorf("loops: %w", err)
	}
	g := &bandGov{}
	if err := e.loadReport(bandGovReport, g); err != nil {
		return h, err
	}
	for n := 0; g.Next < state.NextID && n < bandReads; n++ {
		p, ok, err := e.Ten.Gov.Proposal(ctx, g.Next)
		if err != nil {
			e.log().Warn("band: getProposal", "proposalId", g.Next, "error", err)
			break
		}
		if ok && (p.Status == "open" || p.Status == "passed") {
			break // read again: it may still execute
		}
		if ok && p.Status == "executed" {
			if v, is := bandRecordValue(p.Kind, p.Key, p.Value); is {
				key := p.Key
				if p.Kind == "price" {
					key = "price"
				}
				g.Records = append(g.Records, govRecord{key, v, p.ExecutedAtMs})
			}
		}
		g.Next++
	}
	if err := e.saveReport(bandGovReport, g); err != nil {
		return h, err
	}
	evicted := uint64(state.Records) < state.NextID
	out := &bandHistory{}
	for i, key := range bandKeys {
		var list []contracts.BandParam
		if !evicted {
			list = append(list, contracts.BandParam{Value: bandInitial[i]})
		}
		for _, r := range g.Records {
			if r.Key == key {
				list = append(list, contracts.BandParam{Value: r.Value, ExecutedAtMs: r.ExecutedAtMs})
			}
		}
		slices.SortStableFunc(list, func(a, b contracts.BandParam) int { return cmp.Compare(a.ExecutedAtMs, b.ExecutedAtMs) })
		now := h[i]
		if len(list) == 0 || len(now) == 0 || list[len(list)-1] != now[len(now)-1] {
			return h, nil
		}
		out[i] = list
	}
	return out, nil
}

// bandRecordValue is the value of an executed param of the band, or of a price, in getBandParams' units.
func bandRecordValue(kind, key, value string) (int64, bool) {
	switch {
	case kind == "param" && key == "bandIdleDays":
		v, err := strconv.ParseInt(value, 10, 32)
		return v, err == nil && v > 0
	case kind == "param" && slices.Contains(bandKeys, key), kind == "price":
		v, err := units.ParseCsUSDC(value)
		return int64(v), err == nil && v >= 0
	}
	return 0, false
}
