// What the scenarios want of what they read, apart from how they read it, so that each can be shown to refuse what a
// missing mechanism would give.

package scenarios

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// lonePause wants one member's pause, by `by`: neither none, nor one that a second relayer joined, nor another's.
func lonePause(p contracts.PauseState, by [32]byte) error {
	if p.Kind != 1 || p.By != by {
		return fmt.Errorf("Token's pause is of kind %d by %x, want one member's, by %x", p.Kind, p.By, by)
	}
	return nil
}

// digestReason is the bit of a relayer's InactiveReasons for a digest that differs.
const digestReason = 4

// onlyDigestFlag wants the digest's reason, alone, on relayer i of reasons and no reason on the others.
func onlyDigestFlag(reasons []uint64, i int) error {
	for n, r := range reasons {
		want := uint64(0)
		if n == i {
			want = digestReason
		}
		if r != want {
			return fmt.Errorf("relayer %d has inactive reasons %d, want %d (all: %v)", n+1, r, want, reasons)
		}
	}
	return nil
}

// lagSeen wants a relayer's copy-lag alarm and the watchdog's failed check `copies`: a pause alone may come from
// anything.
func lagSeen(alarms []string, failed bool) error {
	if !slices.ContainsFunc(alarms, func(a string) bool { return strings.HasPrefix(a, loops.AlarmCopyLag) }) {
		return fmt.Errorf("no %s alarm: %v", loops.AlarmCopyLag, alarms)
	}
	if !failed {
		return fmt.Errorf("the watchdog's check copies has not failed")
	}
	return nil
}

// form says how a record of type T is told apart and compared. timeless drops the record's time: a contract keeps the
// time of its own clock, a replay has the block's.
type form[T comparable] struct {
	id       func(T) uint64
	timeless func(T) T
}

var (
	burnKey = form[contracts.BurnRecord]{func(b contracts.BurnRecord) uint64 { return b.ID },
		func(b contracts.BurnRecord) contracts.BurnRecord { b.TimeMs = 0; return b }}
	creditKey = form[contracts.CreditRecord]{func(c contracts.CreditRecord) uint64 { return c.ID },
		func(c contracts.CreditRecord) contracts.CreditRecord { c.TimeMs = 0; return c }}
	orderKey = form[contracts.OrderRecord]{func(o contracts.OrderRecord) uint64 { return o.DepositID },
		func(o contracts.OrderRecord) contracts.OrderRecord { return o }}
)

// collect reads the records a paged getter keeps: it answers those among the ids from to from+99, until it answers
// none.
func collect[T any](ctx context.Context, page func(context.Context, uint64) ([]T, error),
	id func(T) uint64) (map[uint64]T, error) {
	out := map[uint64]T{}
	for from := uint64(0); ; from += 100 {
		list, err := page(ctx, from)
		if err != nil || len(list) == 0 {
			return out, err
		}
		for _, r := range list {
			out[id(r)] = r
		}
	}
}

// sameRecords compares the rebuilt records with the contract's, read before and after the replay: every record the
// contract held before is rebuilt, and every rebuilt one is, field by field but its time, as the contract held it
// before or after (a credit's residual falls when a debit arrives meanwhile). It returns how many it compared, and
// comparing none is an error.
func sameRecords[T comparable](kind string, replayed, before, after map[uint64]T, f form[T]) (int, error) {
	for id := range before {
		if _, ok := replayed[id]; !ok {
			return 0, fmt.Errorf("%s %d is on the contract and was not rebuilt", kind, id)
		}
	}
	for id, r := range replayed {
		a, ok := after[id]
		if !ok {
			return 0, fmt.Errorf("%s %d was rebuilt and the contract does not hold it", kind, id)
		}
		b, held := before[id]
		if f.timeless(r) != f.timeless(a) && (!held || f.timeless(r) != f.timeless(b)) {
			return 0, fmt.Errorf("%s %d was rebuilt as %+v, the contract holds %+v", kind, id, r, a)
		}
	}
	if len(replayed) == 0 {
		return 0, fmt.Errorf("no %s to compare", kind)
	}
	return len(replayed), nil
}

// executed runs an `execute` of a proposal that the relayers execute by themselves too: refused because the proposal is
// executed already is the wanted state.
func executed(execute func() error, status func() (string, error)) error {
	err := execute()
	if err == nil {
		return nil
	}
	s, unread := status()
	if unread == nil && s == "executed" {
		return nil
	}
	return errors.Join(err, unread)
}

// sameWithdrawals compares every withdrawal Custody holds with the rebuilt burn of its id. It returns how many it
// compared, and comparing none is an error.
func sameWithdrawals(records map[uint64]contracts.Withdrawal, burns map[uint64]contracts.BurnRecord) (int, error) {
	for id, w := range records {
		b, ok := burns[id]
		if !ok {
			return 0, fmt.Errorf("withdrawal %d of Custody is no rebuilt burn", id)
		}
		if w.Kind != b.Kind || w.From != b.From || w.To != b.To || w.Amount != b.Amount || w.CreditsTo != b.CreditsTo ||
			w.Fallback != b.Fallback {
			return 0, fmt.Errorf("Custody holds withdrawal %d as %+v, the rebuilt burn is %+v", id, w, b)
		}
	}
	if len(records) == 0 {
		return 0, fmt.Errorf("no withdrawal to compare")
	}
	return len(records), nil
}
