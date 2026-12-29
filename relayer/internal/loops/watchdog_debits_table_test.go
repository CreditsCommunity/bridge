package loops_test

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// debitCase drives relayer 0's debit check: what its archive serves, what Token answers and what the chain did.
type debitCase struct {
	t        *testing.T
	x        *xcluster
	token    contracts.Token
	served   uint64 // the archive has the debits below it
	replaced bool   // a replaced block is seen before the next run
}

// state is what the ledger of the check says.
func (d *debitCase) state() string {
	d.t.Helper()
	raw, ok, err := d.x.Envs[0].Store.Report("watchdog/ledger")
	must(d.t, err)
	var l struct {
		DebitFrom uint64                     `json:"debitFrom"`
		DebitAim  *json.RawMessage           `json:"debitAim"`
		BadDebits map[uint64]json.RawMessage `json:"badDebits"`
	}
	if ok {
		must(d.t, json.Unmarshal(raw, &l))
	}
	for first := range l.BadDebits {
		if first >= l.DebitFrom {
			return "suspected"
		}
	}
	switch {
	case len(l.BadDebits) > 0:
		return "listed"
	case l.DebitAim != nil:
		return "lagging"
	}
	return "nothing"
}

// run is one watchdog run: the state after it, whether it left the debit check complete and whether it failed.
func (d *debitCase) run(state string, complete, failure bool) {
	d.t.Helper()
	d.x.see(d.t) // no block passes: depth is deep()'s
	e := d.x.Envs[0]
	e.refresh(d.t)
	if d.replaced {
		e.L.Health.LastUncertain, d.replaced = e.L.Health.Head, false
	}
	found, err := loops.RunWatchdog(ctx, e.L)
	gotFailure := slices.ContainsFunc(found, func(f loops.Failure) bool { return f.Check == "debit-record-differs" })
	gotComplete := err == nil || !strings.Contains(err.Error(), "debit")
	if got := d.state(); got != state || gotFailure != failure || !failure && gotComplete != complete {
		d.t.Helper()
		d.t.Fatalf("state %s (want %s), complete %v (want %v), failure %v (want %v): %v", got, state, gotComplete,
			complete, gotFailure, failure, err)
	}
}

func (d *debitCase) deep() { d.x.settle(d.t) }
func (d *debitCase) honest() {
	d.x.rounds(d.t, 2)
	d.x.settle(d.t)
}
func (d *debitCase) theft()  { d.x.falseDebit(d.t, d.x.tokenDebits(d.t).Next, 0) }
func (d *debitCase) stuck()  { d.served = 0 }
func (d *debitCase) serves() { d.served = 1 << 62 }
func (d *debitCase) real()   { d.x.Envs[0].L.Ten.Token = d.token }

func (d *debitCase) shorter() { d.x.Envs[0].L.Ten.Token = debitsEnd{d.token, endBefore} }

// clean makes Token answer what it would had it applied Exchange's own debits.
func (d *debitCase) clean() {
	ends, err := d.x.W.Exchange(0).Channels(ctx)
	must(d.t, err)
	d.x.Envs[0].L.Ten.Token = debitsEnd{d.token, func(end contracts.ChannelEnd) *contracts.ChannelEnd {
		for _, s := range ends {
			if s.Channel == "debits" {
				end.Counter, end.Acc = s.Counter, s.Acc
			}
		}
		return &end
	}}
}

// end is Token's true `debits` end now.
func (d *debitCase) end() contracts.ChannelEnd {
	ends, err := d.token.Channels(ctx)
	must(d.t, err)
	i := slices.IndexFunc(ends, func(e contracts.ChannelEnd) bool { return e.Channel == "debits" && e.Role == "target" })
	return ends[i]
}

// answers makes Token answer with this end.
func (d *debitCase) answers(old contracts.ChannelEnd) {
	d.x.Envs[0].L.Ten.Token = debitsEnd{d.token, func(contracts.ChannelEnd) *contracts.ChannelEnd { return &old }}
}

// otherAt makes Token answer its true counter with another accumulator.
func (d *debitCase) otherAt() {
	old := d.end()
	old.Acc[0] ^= 1
	d.answers(old)
}

// checked makes the present end the checkpoint: compared, then found at depth.
func (d *debitCase) checked() {
	d.honest()
	d.run("nothing", true, false)
	d.deep()
	d.run("nothing", true, false)
}

// toListed is the way to a listed theft, which other cases start from.
func toListed(d *debitCase) {
	d.theft()
	d.run("suspected", false, false)
	d.deep()
	d.run("listed", false, true)
}

// Every transition of the check's states (the comment of checkDebits).
func TestDebitCheckStates(t *testing.T) {
	t.Parallel()
	for name, steps := range map[string]func(d *debitCase){
		"nothing stays while Token is as recorded": func(d *debitCase) {
			d.run("nothing", true, false)
			d.honest()
			d.run("nothing", true, false)
		},
		"nothing, lagging, nothing": func(d *debitCase) {
			d.honest()
			d.stuck()
			d.run("lagging", true, false)
			d.serves()
			d.run("nothing", true, false)
		},
		"lagging past the grace is not complete": func(d *debitCase) {
			d.honest()
			d.stuck()
			d.run("lagging", true, false)
			d.x.jump(d.t, 11*time.Minute)
			d.run("lagging", false, false)
			d.serves()
			d.run("nothing", true, false)
		},
		"a lagging answer changes nothing": func(d *debitCase) {
			d.honest()
			d.run("nothing", true, false)
			d.shorter()
			d.run("nothing", false, false)
			d.real()
			d.run("nothing", true, false)
		},
		"suspected, listed; honest debits after it take nothing back": func(d *debitCase) {
			toListed(d)
			d.honest()
			d.run("listed", false, true)
		},
		"lagging, suspected": func(d *debitCase) {
			d.theft()
			d.stuck()
			d.run("lagging", true, false)
			d.serves()
			d.run("suspected", false, false)
		},
		// forged one id ahead; Exchange records that id next with other data; the archive does not have it final
		"suspected stays while the archive does not answer, and fails at depth from the first sight": func(d *debitCase) {
			d.honest()
			d.run("nothing", true, false)
			d.x.falseDebit(d.t, 2, 0)
			d.run("suspected", false, false)
			d.x.debits(d.t, 1)
			d.x.see(d.t)
			d.stuck()
			d.run("suspected", false, false)
			d.x.jump(d.t, time.Minute)
			d.run("suspected", false, true)
		},
		"suspected, then a clean block: nothing, at depth only": func(d *debitCase) {
			d.theft()
			d.run("suspected", false, false)
			d.clean()
			d.replaced = true
			d.run("suspected", false, false)
			d.deep()
			d.run("nothing", true, false)
		},
		"listed stays over a lagging answer": func(d *debitCase) {
			toListed(d)
			d.shorter()
			d.run("listed", false, true)
			d.real()
			d.run("listed", false, true)
		},
		"listed stays over a shorter chain and the same theft": func(d *debitCase) {
			toListed(d)
			d.shorter()
			d.replaced = true
			d.run("suspected", false, false)
			d.real()
			d.run("suspected", false, false)
			d.deep()
			d.run("listed", false, true)
		},
		"a replaced block goes back to the checkpoint": func(d *debitCase) {
			d.checked()
			d.replaced = true
			d.stuck()
			d.run("nothing", true, false)
		},
		"not to a checkpoint Token differs at": func(d *debitCase) {
			d.checked()
			d.otherAt()
			d.replaced = true
			d.run("lagging", true, false) // no record is safe to fold in the run that sees the block
			d.run("suspected", false, false)
		},
		"not to a checkpoint Token is below": func(d *debitCase) {
			d.checked()
			d.shorter()
			d.replaced = true
			d.stuck()
			d.run("nothing", true, false)
			d.real()
			d.run("lagging", true, false)
		},
		"listed below the checkpoint is not compared again": func(d *debitCase) {
			toListed(d)
			d.honest()
			d.run("listed", false, true)
			d.deep()
			d.run("listed", false, true)
			d.replaced = true
			d.stuck()
			d.run("listed", false, false)
			d.deep()
			d.run("listed", false, true)
		},
		"resets do not renew the grace": func(d *debitCase) {
			d.honest()
			d.stuck()
			d.run("lagging", true, false)
			d.x.jump(d.t, 6*time.Minute)
			d.replaced = true
			d.run("lagging", true, false)
			d.x.jump(d.t, 6*time.Minute)
			d.replaced = true
			d.run("lagging", false, false)
		},
		"a range above Token's end after a replaced block leaves at depth": func(d *debitCase) {
			d.checked()
			before := d.end()
			toListed(d)
			d.answers(before)
			d.replaced = true
			d.run("suspected", false, false)
			d.deep()
			d.run("nothing", true, false)
		},
		"a range partly above Token's end leaves at depth": func(d *debitCase) {
			before := d.end()
			toListed(d)
			d.answers(before)
			d.replaced = true
			d.run("suspected", false, false)
			d.deep()
			d.run("nothing", true, false)
		},
		"listed leaves by a clean block, at depth only": func(d *debitCase) {
			toListed(d)
			d.clean()
			d.replaced = true
			d.run("suspected", false, false)
			d.deep()
			d.run("nothing", true, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newExchange(t, 3)
			x.debits(t, 2)
			x.settle(t)
			e := x.Envs[0]
			d := &debitCase{t: t, x: x, token: e.L.Ten.Token, served: 1 << 62}
			e.L.Records = servedBelow{e.L.Records, &d.served}
			steps(d)
		})
	}
}

// madeDebits is an Exchange and an archive with n debits of the test's own making.
type madeDebits struct {
	contracts.Exchange
	loops.Records
	n uint64
}

func (m madeDebits) NextDebitID(context.Context) (uint64, error) { return m.n, nil }

func (m madeDebits) Get(_ context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if src != archive.Debits || id >= m.n {
		return archive.Record{}, archive.ErrNotFinal
	}
	return archive.Record{Seq: 1, Debit: &contracts.DebitRecord{ID: id}}, nil
}

// An uncertain block does not make a long history be folded again.
func TestLongHistoryAfterAReplacedBlock(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.settle(t)
	e := x.Envs[0]
	m := madeDebits{e.L.Ten.Exchange, e.L.Records, 2000}
	var acc [32]byte
	for id := range m.n {
		acc = loops.FoldChannel(acc, "debits", strconv.FormatUint(id, 10), (&contracts.DebitRecord{ID: id}).Leaf())
	}
	e.L.Ten.Exchange, e.L.Records = m, m
	e.L.Ten.Token = debitsEnd{e.L.Ten.Token, func(end contracts.ChannelEnd) *contracts.ChannelEnd {
		end.Counter, end.Acc = m.n, acc
		return &end
	}}
	d := &debitCase{t: t, x: x}
	for range 3 {
		d.run("lagging", true, false)
	}
	d.run("nothing", true, false)
	d.deep()
	d.run("nothing", true, false)
	d.replaced = true
	d.run("nothing", true, false)
	d.deep()
	d.run("nothing", true, false)
}
