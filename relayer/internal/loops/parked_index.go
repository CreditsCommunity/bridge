package loops

// The index of the parked lists. What each part holds is stored beside the lists and changed with them in one write,
// so that one change rewrites the parts of its leaves alone and no map of all wallets is held. The parts to publish
// are marked in the same write and stay marked until they are written, so that a stop between the two is repaired.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

const (
	// parkedPartKey + xyz are the wallets of a part; parkedServed the ranges of the served buckets; parkedDirty what
	// is to be published; parkedBuilt is set once the parts hold the lists stored before there were parts.
	parkedPartKey = "parked/part/"
	parkedServed  = "parked/served"
	parkedDirty   = "parked/dirty"
	parkedBuilt   = "parked/built"
)

type parkedDirt struct {
	Head  bool            `json:"head,omitempty"`
	Parts map[string]bool `json:"parts,omitempty"`
}

// stillParked is, by index, the wallet of each leaf of the served list f that is not taken; nil if f is not served.
func stillParked(l parkedList) []string {
	if !l.Served {
		return nil
	}
	out := make([]string, len(l.File.Rows))
	for i, r := range l.File.Rows {
		if _, gone := slices.BinarySearch(l.File.Taken, i); !gone {
			out[i] = r.Wallet
		}
	}
	return out
}

// keepParked stores the list of bucket b, which was indexed with the wallets before, and with it what changes in the
// index.
func (e *Env) keepParked(b uint64, before []string, stored parkedList) error {
	after := stillParked(stored)
	type change struct {
		wallet string
		index  uint64
		add    bool
	}
	changes := map[string][]change{}
	for i := range publish.ParkedRows {
		var was, is string
		if i < len(before) {
			was = before[i]
		}
		if i < len(after) {
			is = after[i]
		}
		if was == is {
			continue
		}
		for _, c := range []change{{was, uint64(i), false}, {is, uint64(i), true}} {
			if c.wallet != "" {
				part := publish.ParkedPart(key32(c.wallet))
				changes[part] = append(changes[part], c)
			}
		}
	}
	served := (before == nil) != (after == nil)
	if len(changes) == 0 && !served {
		return e.save(parkedListKey(b), stored)
	}
	set := map[string][]byte{}
	put := func(key string, v any) error {
		raw, err := json.Marshal(v)
		set[key] = raw
		return err
	}
	var dirt parkedDirt
	if err := e.load(parkedDirty, &dirt); err != nil {
		return err
	}
	if dirt.Parts == nil {
		dirt.Parts = map[string]bool{}
	}
	for part, list := range changes {
		wallets := map[string][][2]uint64{}
		if err := e.load(parkedPartKey+part, &wallets); err != nil {
			return err
		}
		for _, c := range list {
			at := [2]uint64{b, c.index}
			held := wallets[c.wallet]
			n, found := slices.BinarySearchFunc(held, at, func(x, y [2]uint64) int { return slices.Compare(x[:], y[:]) })
			switch {
			case c.add && !found:
				held = slices.Insert(held, n, at)
			case !c.add && found:
				held = slices.Delete(held, n, n+1)
			}
			if len(held) == 0 {
				delete(wallets, c.wallet)
			} else {
				wallets[c.wallet] = held
			}
		}
		if err := put(parkedPartKey+part, wallets); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		dirt.Parts[part] = true
	}
	if served {
		var ranges [][2]uint64
		if err := e.load(parkedServed, &ranges); err != nil {
			return err
		}
		if err := put(parkedServed, setRange(ranges, b, after != nil)); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		dirt.Head = true
	}
	if err := put(parkedDirty, dirt); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := put(parkedListKey(b), stored); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.SetReports(set, nil); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// setRange puts b in the ascending ranges, or takes it out.
func setRange(ranges [][2]uint64, b uint64, in bool) [][2]uint64 {
	out := [][2]uint64{}
	add := func(lo, hi uint64) {
		if n := len(out); n > 0 && out[n-1][1]+1 >= lo {
			out[n-1][1] = max(out[n-1][1], hi)
			return
		}
		out = append(out, [2]uint64{lo, hi})
	}
	placed := !in
	for _, r := range ranges {
		if !placed && b < r[0] {
			add(b, b)
			placed = true
		}
		if in || b < r[0] || b > r[1] {
			add(r[0], r[1])
			continue
		}
		if r[0] < b {
			add(r[0], b-1)
		}
		if b < r[1] {
			add(b+1, r[1])
		}
	}
	if !placed {
		add(b, b)
	}
	return out
}

// startParkedIndex marks, once after a start, every part for publishing: those that are right are left as they are.
// Lists stored before there were parts are taken into them first; lists are those of the buckets below most.
func (e *Env) startParkedIndex(most uint64) error {
	if e.parkedStarted {
		return nil
	}
	var built bool
	if err := e.load(parkedBuilt, &built); err != nil {
		return err
	}
	if !built {
		for b := range most {
			var stored parkedList
			if err := e.load(parkedListKey(b), &stored); err != nil {
				return err
			}
			if err := e.keepParked(b, nil, stored); err != nil {
				return err
			}
		}
		if err := e.save(parkedBuilt, true); err != nil {
			return err
		}
	}
	var dirt parkedDirt
	if err := e.load(parkedDirty, &dirt); err != nil {
		return err
	}
	if dirt.Parts == nil {
		dirt.Parts = map[string]bool{}
	}
	for i := range publish.ParkedParts {
		part := fmt.Sprintf("%03s", strconv.FormatUint(uint64(i), 16))
		_, ok, err := e.Store.Report(parkedPartKey + part)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		if ok {
			dirt.Parts[part] = true
		}
	}
	dirt.Head = true
	if err := e.save(parkedDirty, dirt); err != nil {
		return err
	}
	e.parkedStarted = true
	return nil
}

// publishParkedIndex publishes what is marked. The head loses a bucket before the parts do, and gains one after.
func (e *Env) publishParkedIndex() error {
	var dirt parkedDirt
	if err := e.load(parkedDirty, &dirt); err != nil {
		return err
	}
	if !dirt.Head && len(dirt.Parts) == 0 {
		return nil
	}
	ranges := [][2]uint64{}
	if err := e.load(parkedServed, &ranges); err != nil {
		return err
	}
	if dirt.Head {
		// one that cannot be read is written again, after the parts
		if old, ok, err := e.Pub.GetParkedHead(); err == nil && ok {
			if both := intersect(old.Buckets, ranges); !slices.Equal(both, old.Buckets) {
				if err := e.Pub.PutParkedHead(both); err != nil {
					return fmt.Errorf("loops: %w", err)
				}
			}
		}
	}
	for _, part := range parkedKeys(dirt.Parts) {
		wallets := map[string][][2]uint64{}
		if err := e.load(parkedPartKey+part, &wallets); err != nil {
			return err
		}
		if err := e.Pub.PutParkedPart(part, wallets); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	if dirt.Head {
		if err := e.Pub.PutParkedHead(ranges); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	return e.save(parkedDirty, parkedDirt{})
}

// intersect are the ranges in both a and b, each ascending.
func intersect(a, b [][2]uint64) [][2]uint64 {
	out := [][2]uint64{}
	for i, j := 0, 0; i < len(a) && j < len(b); {
		if lo, hi := max(a[i][0], b[j][0]), min(a[i][1], b[j][1]); lo <= hi {
			out = append(out, [2]uint64{lo, hi})
		}
		if a[i][1] < b[j][1] {
			i++
		} else {
			j++
		}
	}
	return out
}
