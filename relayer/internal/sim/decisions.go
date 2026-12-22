package sim

import (
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// lib/Decisions.java: Gov's decisions in a target.
const (
	riskLower = iota
	riskRaise
	riskNow
)

const (
	kindParam         = 1
	kindMinDeposit    = 7
	kindBond          = 8
	kindBlock         = 9
	kindMigration     = 10
	kindConflict      = 11
	kindReserve       = 12
	kindVoidShortfall = 13
	kindBondRelease   = 14

	decisionDelayMs  = 7 * dayMs
	maxPending       = 16
	maxSubjects      = 256
	skewMs           = hourMs
	decisionExpireMs = 14 * dayMs
)

// decisionTarget is what a contract supplies; risk is -1 for a key it does not hold and may throw.
type decisionTarget interface {
	risk(c *callCtx, kind uint8, key, value string) int
	threshold(c *callCtx, kind uint8, key string, n int) int
	apply(c *callCtx, kind uint8, key, value string, proposalID uint64, executedAt int64)
}

type pendingDecision struct {
	kind       uint8
	risk       int
	sk         string
	key, value string
	proposalID uint64
	executedAt int64
	due        int64
}

type subject struct {
	seq uint64
	at  int64 // of the last application, maxInt while pending
}

const never = int64(1<<63 - 1)

type decisions struct {
	pending []pendingDecision
	seqs    map[string]*subject
}

func allowedPaused(kind uint8, risk int) bool {
	return risk == riskLower || kind == kindBlock || kind == kindConflict
}

func (d *decisions) room(now int64) {
	if len(d.seqs) < maxSubjects {
		return
	}
	v, low := "", int64(0)
	for _, k := range sortedKeys(d.seqs) {
		if a := d.seqs[k].at; a <= now-(decisionExpireMs+skewMs) && (v == "" || a < low) {
			v, low = k, a
		}
	}
	if v == "" {
		throw("limit", "too many subjects")
	}
	delete(d.seqs, v)
}

func (d *decisions) receive(c *callCtx, f cert.Fact, signed uint64, n int, paused bool, t decisionTarget) string {
	key, value, _ := strings.Cut(f.Payload, "|")
	kind := uint8(num(f, 1))
	seq := num(f, 2)
	executedAt := int64(num(f, 5))
	if executedAt > c.now+skewMs {
		throw("time", "executedAt")
	}
	need(signed, t.threshold(c, kind, key, n))
	sk := strconv.Itoa(int(kind)) + ":" + key
	known := d.seqs[sk]
	if known == nil && c.now >= decisionExpireMs && executedAt <= c.now-decisionExpireMs ||
		known != nil && seq <= known.seq {
		throw("done", "decision seq not newer")
	}
	risk := t.risk(c, kind, key, value)
	if risk < riskLower || risk > riskNow {
		throw("state", "decision key not held")
	}
	if kind == kindBlock {
		risk = riskNow
	}
	i := -1
	for j, p := range d.pending {
		if p.kind == kind && p.key == key {
			i = j
			break
		}
	}
	atOnce := risk != riskRaise && (!paused || allowedPaused(kind, risk))
	if !atOnce && i < 0 && len(d.pending) >= maxPending {
		throw("limit", "too many pending decisions")
	}
	if known == nil {
		d.room(c.now)
		if d.seqs == nil {
			d.seqs = map[string]*subject{}
		}
		known = &subject{}
		d.seqs[sk] = known
	}
	known.seq, known.at = seq, never
	if atOnce {
		known.at = c.now
	}
	if i >= 0 {
		d.pending = append(d.pending[:i], d.pending[i+1:]...)
	}
	if atOnce {
		t.apply(c, kind, key, value, num(f, 0), executedAt)
		return "applied"
	}
	due := c.now
	if risk == riskRaise {
		due += decisionDelayMs
	}
	d.pending = append(d.pending, pendingDecision{kind, risk, sk, key, value, num(f, 0), executedAt, due})
	return "pending " + strconv.FormatInt(due, 10)
}

func (d *decisions) runDue(c *callCtx, paused bool, t decisionTarget) {
	for i := 0; i < len(d.pending); {
		p := d.pending[i]
		if p.due > c.now || paused && !allowedPaused(p.kind, p.risk) {
			i++
			continue
		}
		d.pending = append(d.pending[:i:i], d.pending[i+1:]...)
		d.seqs[p.sk].at = c.now
		t.apply(c, p.kind, p.key, p.value, p.proposalID, p.executedAt)
	}
}
