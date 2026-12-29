package scenarios

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
)

// walletCall is one call of a burst, as the node answered it.
type walletCall struct {
	Contract string
	Inner    uint64
	Call     credits.TxID // where the call is
	State    credits.TxID // where the contract's new state is
	Result   string
	TookMs   int64

	sent, done time.Time
}

// peak is the most calls that were in flight at once.
func peak(calls []walletCall) (most int) {
	for _, a := range calls {
		n := 0
		for _, b := range calls {
			if !b.sent.After(a.sent) && b.done.After(a.sent) {
				n++
			}
		}
		most = max(most, n)
	}
	return most
}

// blockOrder is, of the pairs of calls in one block, how many sit in it, and how many changed the state, in the order
// of their inner ids.
type blockOrder struct{ SameBlockPairs, CallsByInner, StatesByInner int }

func before(a, b credits.TxID) bool { return a.Seq < b.Seq || a.Seq == b.Seq && a.Index < b.Index }

func order(calls []walletCall) (o blockOrder) {
	for _, a := range calls {
		for _, b := range calls {
			if a.Inner >= b.Inner || a.Call.Seq != b.Call.Seq {
				continue
			}
			o.SameBlockPairs++
			if before(a.Call, b.Call) {
				o.CallsByInner++
			}
			if before(a.State, b.State) {
				o.StatesByInner++
			}
		}
	}
	return o
}

// burst sends getState from user to each contract at once, through a client of its own that keeps them all in flight,
// and returns them by inner id.
func burst(ctx context.Context, e *harness.Env, user harness.Wallet, contracts []string) ([]walletCall, error) {
	node := credits.Dial(e.Credits.Addr, 2*time.Minute)
	if err := node.SetWallet(credits.WalletOptions{MaxInFlight: len(contracts)}); err != nil {
		return nil, err
	}
	calls := make([]walletCall, len(contracts))
	var wg sync.WaitGroup
	for i, contract := range contracts {
		to, err := harness.Key(contract)
		if err != nil {
			return nil, err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &calls[i]
			c.Contract = contract
			// a subject of its own: equal calls of one content would otherwise take each other's inner id
			res, err := node.Send(credits.WithSubject(ctx, fmt.Sprintf("burst %d", i)), user,
				func(id uint64) (*api.Transaction, error) {
					if id != 0 {
						c.Inner, c.sent = id, time.Now()
					}
					return credits.NewCall(user, id, to, "getState", nil, credits.EncodeMaxFee(1), time.Now())
				})
			c.done = time.Now()
			c.TookMs = c.done.Sub(c.sent).Milliseconds()
			c.Call, c.State, c.Result = res.ID, res.StateID, fmt.Sprintf("%d %s", res.Code, res.Message)
			if err != nil {
				c.Result = err.Error()
			} else if res.Code == 0 {
				c.Result = "ok"
			}
		}()
	}
	wg.Wait()
	slices.SortFunc(calls, func(a, b walletCall) int { return int(a.Inner) - int(b.Inner) })
	for _, c := range calls {
		if c.Result != "ok" || c.Call == (credits.TxID{}) || c.State == (credits.TxID{}) {
			return calls, fmt.Errorf("of %d calls of one wallet at once, inner id %d: %s, call %v, state %v",
				len(calls), c.Inner, c.Result, c.Call, c.State)
		}
	}
	return calls, nil
}

// bursts is 8 calls of one wallet at once to one contract, then to 8 contracts.
func bursts(ctx context.Context, e *harness.Env, user harness.Wallet) (map[string]any, string, error) {
	got, said, t := map[string]any{}, "", e.Contracts.Token
	for _, b := range []struct {
		name      string
		contracts []string
	}{
		{"one-contract", []string{t, t, t, t, t, t, t, t}},
		{"eight-contracts", e.Contracts10()[:8]},
	} {
		start := time.Now()
		calls, err := burst(ctx, e, user, b.contracts)
		took := time.Since(start).Round(time.Millisecond)
		blocks, states := map[int64]int{}, map[int64]int{}
		for _, c := range calls {
			blocks[c.Call.Seq]++
			states[c.State.Seq]++
		}
		got[b.name] = map[string]any{"calls": calls, "took": took.String(), "inFlight": peak(calls),
			"callsPerBlock": blocks, "statesPerBlock": states, "order": order(calls)}
		if err != nil {
			return got, said, err
		}
		// a serial burst measures the harness and not the node
		if peak(calls) < 2 {
			return got, said, fmt.Errorf("%s: the calls were sent one after the other", b.name)
		}
		said += fmt.Sprintf("%s: %d calls in %s, %d in flight, calls per block %v, states per block %v, order %+v; ",
			b.name, len(calls), took, peak(calls), blocks, states, order(calls))
	}
	return got, said, nil
}
