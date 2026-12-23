package loops_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// debitChecks is the watchdog of relayer 0 run until a verdict at depth: the checks that fail.
func (x *xcluster) debitChecks(t *testing.T) []string {
	t.Helper()
	x.settle(t)
	e := x.Envs[0]
	checksOf(t, e)
	x.W.AdvanceCreditsBlocks(deepBlocks)
	x.settle(t)
	return checksOf(t, e)
}

// falseDebit relays to Token a debit of id that every relayer of the test signs: Exchange's record of it, or one of
// credit where Exchange has none, paid to another wallet.
func (x *xcluster) falseDebit(t *testing.T, id, credit uint64) {
	t.Helper()
	d, ok, err := x.W.Exchange(0).Debit(ctx, id)
	must(t, err)
	if !ok {
		rec, ok, err := x.W.Token(0).Credit(ctx, credit)
		must(t, err)
		if !ok {
			t.Fatal("no credit", credit)
		}
		d.ID, d.CreditID, d.Amount = id, credit, rec.Amount
	}
	d.Kind, d.Wallet = 1, wallet(9)
	f, err := cert.NewExchangeDebits(id, id, []cert.Debit{{ID: id, CreditID: d.CreditID, Kind: d.Kind, Wallet: d.Wallet,
		Amount: d.Amount}})
	must(t, err)
	if _, err := x.W.Token(0).Relay(ctx, x.W.Sign(f, x.all()...)); err != nil {
		t.Fatal(err, x.W.LastRefusal())
	}
	if x.tokenDebits(t).Next != id+1 {
		t.Fatal("not applied", x.W.LastRefusal())
	}
}

// I23: a debit Token applied under an id for which Exchange recorded another one is a critical failure and pauses.
func TestDebitThatDiffersFromExchangeIsFound(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 2)
	x.settle(t)
	if got := x.debitChecks(t); slices.Contains(got, "debit-record-differs") {
		t.Fatal(got)
	}
	x.falseDebit(t, 0, 0)
	got := x.debitChecks(t)
	if !slices.Contains(got, "debit-record-differs") {
		t.Fatal("not found", got)
	}
	e := x.Envs[0]
	e.refresh(t)
	must(t, loops.WatchdogStep(ctx, e.L))
	if e.L.WatchdogOK || x.pauseKind() == 0 {
		t.Fatal("no pause", e.L.WatchdogOK, x.pauseKind())
	}
	// it does not go away with the honest debit after it
	x.rounds(t, 3)
	if x.tokenDebits(t).Next != 2 || !slices.Contains(x.debitChecks(t), "debit-record-differs") {
		t.Fatal(x.tokenDebits(t), checksOf(t, e))
	}
}

// The same for an id Exchange never recorded.
func TestDebitExchangeDoesNotHaveIsFound(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	id := x.toExchange(t, wallet(1), 5*usd)
	x.settle(t)
	x.falseDebit(t, 0, id)
	if got := x.debitChecks(t); !slices.Contains(got, "debit-record-differs") {
		t.Fatal("not found", got)
	}
}

// Honest debits, void ones included, are what Exchange recorded.
func TestHonestDebitsAreAsRecorded(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 70)
	x.settle(t)
	for range 4 {
		x.rounds(t, 1)
		if got := x.debitChecks(t); slices.Contains(got, "debit-record-differs") {
			t.Fatal(x.tokenDebits(t), got)
		}
	}
	if x.tokenDebits(t).Next != 70 {
		t.Fatal(x.tokenDebits(t))
	}
}

// servedBelow is an archive that has the debits below *n as final, and no later one yet.
type servedBelow struct {
	loops.Records
	n *uint64
}

func (s servedBelow) Get(ctx context.Context, src archive.Source, id uint64) (archive.Record, error) {
	if src == archive.Debits && id >= *s.n {
		return archive.Record{}, archive.ErrNotFinal
	}
	return s.Records.Get(ctx, src, id)
}

// debitsEnd is a Token whose `debits` end is what end makes of the true one; nil: it names none.
type debitsEnd struct {
	contracts.Token
	end func(contracts.ChannelEnd) *contracts.ChannelEnd
}

func (d debitsEnd) Channels(ctx context.Context) (out []contracts.ChannelEnd, err error) {
	ends, err := d.Token.Channels(ctx)
	for _, x := range ends {
		if x.Channel != "debits" {
			out = append(out, x)
		} else if y := d.end(x); y != nil {
			out = append(out, *y)
		}
	}
	return out, err
}

// badDebits are the first ids of the ranges the watchdog of relayer 0 lists as differing.
func (x *xcluster) badDebits(t *testing.T) string {
	t.Helper()
	x.settle(t)
	e := x.Envs[0]
	for range 2 {
		found, _ := loops.RunWatchdog(ctx, e.L) // a run waiting for depth is not complete
		for _, f := range found {
			if f.Check == "debit-record-differs" {
				return f.Details["ids"]
			}
		}
		x.W.AdvanceCreditsBlocks(deepBlocks)
		x.settle(t)
	}
	return ""
}

// applied is a cluster whose Token has applied three debits.
func applied(t *testing.T) *xcluster {
	t.Helper()
	x := newExchange(t, 3)
	x.debits(t, 3)
	x.settle(t)
	x.rounds(t, 2)
	x.settle(t)
	if x.tokenDebits(t).Next != 3 {
		t.Fatal(x.tokenDebits(t))
	}
	return x
}

// An archive that stays behind does not switch the check off unseen: within ten minutes it is lag, after that the run
// is not complete and says where it stands.
func TestDebitsThatCannotBeComparedAreSaid(t *testing.T) {
	t.Parallel()
	x := applied(t)
	e := x.Envs[0]
	served := uint64(0)
	e.L.Records = servedBelow{e.L.Records, &served}
	stuck := func() string {
		e.refresh(t)
		if _, err := loops.RunWatchdog(ctx, e.L); err != nil && strings.Contains(err.Error(), "debits at") {
			return err.Error()
		}
		return ""
	}
	if said := stuck(); said != "" {
		t.Fatal("said at once", said)
	}
	x.jump(t, 11*time.Minute)
	if said := stuck(); !strings.Contains(said, "debits at 0 of 3") {
		t.Fatal("not said", said)
	}
	served = 3
	if said := stuck(); said != "" {
		t.Fatal("still said", said)
	}
}

// Under steady traffic an archive some records behind still compares: at Token's counter of an earlier run.
func TestDebitsComparedBehindSteadyTraffic(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.settle(t)
	x.falseDebit(t, 0, 0)
	e := x.Envs[0]
	served := uint64(0)
	records := e.L.Records
	e.L.Records = servedBelow{records, &served}
	checksOf(t, e) // Token is at 1: nothing to compare yet

	e.L.Records = records
	x.debits(t, 2)
	x.settle(t)
	x.rounds(t, 2)
	if x.tokenDebits(t).Next != 3 {
		t.Fatal(x.tokenDebits(t))
	}
	e.L.Records = servedBelow{records, &served}
	served = 1
	if got := x.badDebits(t); got != "0" {
		t.Fatal("never compared", got)
	}
}

// An id beyond Exchange's next is found at once, however far behind the fold is.
func TestDebitBeyondExchangeNeedsNoArchive(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	id := x.toExchange(t, wallet(1), 5*usd)
	x.settle(t)
	x.falseDebit(t, 0, id)
	e := x.Envs[0]
	served := uint64(0)
	e.L.Records = servedBelow{e.L.Records, &served}
	if got := x.badDebits(t); got != "0" {
		t.Fatal("not found", got)
	}
}

// The fold goes on from Token's end of a difference, so that a second false debit is a range of its own.
func TestSecondFalseDebitIsARangeOfItsOwn(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 3)
	x.settle(t)
	x.falseDebit(t, 0, 0)
	if got := x.badDebits(t); got != "0" {
		t.Fatal(got)
	}
	x.rounds(t, 2)
	if got := x.badDebits(t); got != "0" || x.tokenDebits(t).Next != 3 {
		t.Fatal("after the honest ones", got, x.tokenDebits(t))
	}
	x.debits(t, 2)
	x.settle(t)
	x.falseDebit(t, 3, 0)
	if got := x.badDebits(t); got != "0,3" {
		t.Fatal(got)
	}
}

func TestDebitsEndMissingIsAnError(t *testing.T) {
	t.Parallel()
	x := applied(t)
	e := x.Envs[0]
	e.L.Ten.Token = debitsEnd{e.L.Ten.Token, func(contracts.ChannelEnd) *contracts.ChannelEnd { return nil }}
	e.refresh(t)
	if _, err := loops.RunWatchdog(ctx, e.L); err == nil || !strings.Contains(err.Error(), "no channel debits") {
		t.Fatal(err)
	}
}

// theft is a cluster whose relayer 0 has found a false debit.
func theft(t *testing.T) *xcluster {
	t.Helper()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.settle(t)
	x.falseDebit(t, 0, 0)
	if got := x.badDebits(t); got != "0" {
		t.Fatal("not found", got)
	}
	return x
}

// watch is one run of relayer 0's watchdog, after a replaced block where replaced: whether it lists a difference, and
// its error.
func (x *xcluster) watch(t *testing.T, replaced bool) (bool, error) {
	t.Helper()
	e := x.Envs[0]
	e.refresh(t)
	if replaced {
		e.L.Health.LastUncertain = e.L.Health.Head
	}
	found, err := loops.RunWatchdog(ctx, e.L)
	return slices.ContainsFunc(found, func(f loops.Failure) bool { return f.Check == "debit-record-differs" }), err
}

// endBefore is a Token end as it stood before any debit.
func endBefore(end contracts.ChannelEnd) *contracts.ChannelEnd {
	return &contracts.ChannelEnd{Channel: end.Channel, Role: end.Role}
}

// A node that lags, with no replaced block, takes nothing back.
func TestLaggingAnswerKeepsTheTheft(t *testing.T) {
	t.Parallel()
	x := theft(t)
	e := x.Envs[0]
	token := e.L.Ten.Token
	e.L.Ten.Token = debitsEnd{token, endBefore}
	if found, err := x.watch(t, false); !found || err == nil || !strings.Contains(err.Error(), "went back") {
		t.Fatal("after the lagging answer", found, err)
	}
	e.L.Ten.Token = token
	if found, _ := x.watch(t, false); !found {
		t.Fatal("gone")
	}
}

// The block of the theft is replaced by an honest one: the range leaves once a new fold of its ids agrees, at depth.
func TestTheftReplacedByACleanBlockClears(t *testing.T) {
	t.Parallel()
	x := theft(t)
	e := x.Envs[0]
	token := e.L.Ten.Token
	ends, err := x.W.Exchange(0).Channels(ctx)
	must(t, err)
	e.L.Ten.Token = debitsEnd{token, func(end contracts.ChannelEnd) *contracts.ChannelEnd {
		for _, s := range ends {
			if s.Channel == "debits" {
				end.Counter, end.Acc = s.Counter, s.Acc
			}
		}
		return &end
	}}
	x.watch(t, true)
	if x.ledgerBad(t) != 1 {
		t.Fatal("cleared before the depth")
	}
	x.W.AdvanceCreditsBlocks(deepBlocks)
	if got := x.badDebits(t); got != "" || x.ledgerBad(t) != 0 {
		t.Fatal("not cleared", got)
	}
	x.Envs[0].healthyDebits(t)
}

// healthyDebits is a run with no error of the debit comparison.
func (e *env) healthyDebits(t *testing.T) {
	t.Helper()
	e.refresh(t)
	if _, err := loops.RunWatchdog(ctx, e.L); err != nil && strings.Contains(err.Error(), "debit") {
		t.Fatal(err)
	}
}

// The block is replaced, the chain first shorter, by one with the same theft: the range is listed all along.
func TestTheftReplacedByTheSameNeverClears(t *testing.T) {
	t.Parallel()
	x := theft(t)
	e := x.Envs[0]
	token := e.L.Ten.Token
	e.L.Ten.Token = debitsEnd{token, endBefore}
	if found, _ := x.watch(t, true); !found && x.ledgerBad(t) == 0 {
		t.Fatal("forgotten when the chain was shorter")
	}
	e.L.Ten.Token = token
	for range 3 {
		x.watch(t, false)
		if x.ledgerBad(t) == 0 {
			t.Fatal("forgotten")
		}
		x.W.AdvanceCreditsBlocks(deepBlocks)
	}
	if got := x.badDebits(t); got != "0" {
		t.Fatal(got)
	}
}

// ledgerBad is how many ranges relayer 0's ledger lists.
func (x *xcluster) ledgerBad(t *testing.T) int {
	t.Helper()
	raw, ok, err := x.Envs[0].Store.Report("watchdog/ledger")
	must(t, err)
	var l struct {
		BadDebits map[string]json.RawMessage `json:"badDebits"`
	}
	if ok {
		must(t, json.Unmarshal(raw, &l))
	}
	return len(l.BadDebits)
}

// Every range that differed is kept; what goes out names the first of them and how many there are.
func TestEveryListedRangeIsKept(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.debits(t, 1)
	x.settle(t)
	e := x.Envs[0]
	bad := make([]string, 20)
	for i := range bad {
		bad[i] = fmt.Sprintf(`"%d":{"to":0,"why":"seeded"}`, 100+i)
	}
	// debitFrom above the ids: no new comparison covers them
	must(t, e.Store.PutReport("watchdog/ledger",
		[]byte(`{"debitFrom":1000,"badDebits":{`+strings.Join(bad, ",")+`}}`)))
	x.falseDebit(t, x.tokenDebits(t).Next, 0)
	x.badDebits(t)
	if got := x.ledgerBad(t); got != 21 {
		t.Fatal("kept", got)
	}
	e.refresh(t)
	found, _ := loops.RunWatchdog(ctx, e.L)
	for _, f := range found {
		if f.Check != "debit-record-differs" {
			continue
		}
		if ids := strings.Split(f.Details["ids"], ","); len(ids) != 16 || f.Details["count"] != "21" ||
			len(f.Details) != 16+3 {
			t.Fatal(len(ids), f.Details["count"], len(f.Details))
		}
		return
	}
	t.Fatal("not found")
}
