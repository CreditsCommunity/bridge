//go:build faults && acceptance

// The queue payments of the relayers under the storm (spec 6.3, 7.10): the submitter's calls answer as the weather and
// the process allow, a low daily cap has claims queued, and at the end every queued claim is paid, once.
package acceptance_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// lateQueue is a queue payment taken by the network and mined later.
type lateQueue struct {
	i   int
	at  int64 // ms
	run func()
}

var _ evm.QueuePayer = flakySubmitter{}

// SimulateQueued implements evm.QueuePayer.
func (s flakySubmitter) SimulateQueued(ctx context.Context, call evm.QueueCall) (uint64, error) {
	if err := s.p.call("submitter", "SimulateQueued", ""); err != nil {
		return 0, err
	}
	return s.Submitter.(evm.QueuePayer).SimulateQueued(ctx, call)
}

// SubmitQueued implements evm.QueuePayer: the payment is mined, mined with its answer lost, taken and never mined,
// mined late, after other relayers have sent theirs (two at once), or not taken at all. A signed transaction is mined
// once, so there is no sim.LandTwice.
func (s flakySubmitter) SubmitQueued(ctx context.Context, call evm.QueueCall) (common.Hash, error) {
	h, i := s.h, s.p.x.i
	if err := s.p.call("submitter", "SubmitQueued", ""); err != nil {
		return common.Hash{}, err
	}
	h.qmu.Lock()
	if at, ok := h.unsent[i]; ok && (at.round == h.round || at.kind == heldKind && h.round < h.holding) {
		h.fail("relayer %d sent a queue payment while its %s waits to be sent", i, at.kind)
	}
	h.qmu.Unlock()
	inner := s.Submitter.(evm.QueuePayer)
	fate := s.p.fateOf("executeQueued")
	// payments are few in a run, and most are made while the queue drains: half of them go wrong in any weather
	if fate.Kind == sim.Land {
		switch v := s.p.chance("queue fate"); {
		case v < 0.15:
			fate = sim.Fate{Kind: sim.LandUnknown}
		case v < 0.3:
			fate = sim.Fate{Kind: sim.Lose}
		case v < 0.5:
			fate = sim.Fate{Kind: sim.Late, After: time.Duration(s.p.chance("queue late")*300) * time.Second}
		}
	}
	unknown := &evm.SendUnknownError{}
	note := func(what string) {
		h.qmu.Lock()
		h.events["queue payment "+what]++
		h.qmu.Unlock()
	}
	switch fate.Kind {
	case sim.LandUnknown:
		note("answer lost")
		_, _ = inner.SubmitQueued(ctx, call)
		return common.Hash{}, unknown
	case sim.Lose:
		note("never mined")
		return common.Hash{}, unknown
	case sim.Late:
		note("late")
		h.qmu.Lock()
		h.late = append(h.late, lateQueue{i, h.W.NowMs() + fate.After.Milliseconds(), func() {
			_, _ = inner.SubmitQueued(context.Background(), call)
		}})
		h.qmu.Unlock()
		return common.Hash{}, unknown
	case sim.RefuseUnsent:
		note("refused")
		return common.Hash{}, fmt.Errorf("%w: chaos: not taken", evm.ErrRejected)
	}
	note("mined")
	return inner.SubmitQueued(ctx, call)
}

// waitingSend is an update or a pause of a relayer that was not taken.
type waitingSend struct {
	kind  string
	round int
}

// heldKind is the vault update the run has the operators pass before the queue drains, and holds back: queue payments
// are then due while an update waits.
const heldKind, heldRounds = "mindeposit", 40

// holds says that the send of an update of this kind is not taken now.
func (h *chaos) holds(kind string) bool {
	h.qmu.Lock()
	defer h.qmu.Unlock()
	if kind != heldKind || h.round >= h.holding {
		return false
	}
	h.events["update held"]++
	return true
}

// sent follows the updates and pauses of relayer i. As the real submitter does, one takes the nonce of a queue payment
// that is not mined, which then never is.
func (h *chaos) sent(i int, kind string, err error) {
	if kind == "claim" {
		return
	}
	h.qmu.Lock()
	defer h.qmu.Unlock()
	switch {
	case err == nil || errors.Is(err, evm.ErrSendUnknown):
		kept := h.late[:0]
		for _, l := range h.late {
			if l.i != i {
				kept = append(kept, l)
			}
		}
		h.late = kept
		delete(h.unsent, i)
	case errors.Is(err, evm.ErrReverted):
		delete(h.unsent, i)
	default:
		h.unsent[i] = waitingSend{kind, h.round}
	}
}

// mineLate mines the late queue payments that are due.
func (h *chaos) mineLate() {
	h.qmu.Lock()
	var due, kept []lateQueue
	for _, l := range h.late {
		if l.at <= h.W.NowMs() {
			due = append(due, l)
		} else {
			kept = append(kept, l)
		}
	}
	h.late = kept
	h.qmu.Unlock()
	for _, l := range due {
		l.run()
	}
}

// queue is the vault's queue in its latest finalized block.
func (h *chaos) queue() []evm.QueuedClaim {
	f, err := h.W.Source(0).FinalizedHeader(ctx)
	must(h.t, err)
	all, _, err := h.W.VaultReader().QueueRange(ctx, 0, 1<<20, f.Number.Uint64())
	must(h.t, err)
	return all
}

func (h *chaos) queueOpen() (open []evm.QueuedClaim) {
	for _, q := range h.queue() {
		if !q.Paid {
			open = append(open, q)
		}
	}
	return open
}

func (h *chaos) queued(id uint64) bool {
	for _, q := range h.queueOpen() {
		if q.ID == id {
			return true
		}
	}
	return false
}

// drain runs on, a quarter of a day at a time, until the relayers have paid the queue. Every burn is above
// queue_min_usdc and nothing refuses a payout, so every entry is one to pay once the daily window has room.
func (h *chaos) drain(rounds int) {
	start := h.round
	h.quiet = true // no new burn: the queue only gets shorter
	if len(h.queueOpen()) > 0 {
		for _, p := range h.procs { // nothing dies any more
			p.killSend, p.killWrite = 0, 0
		}
		for _, x := range h.N { // one that died in the last round is needed to vote, and nothing else starts it now
			if !x.up {
				x.start()
			}
		}
		h.holding = math.MaxInt
		id := h.proposedWith("minDeposit", "", "3")
		// a passed proposal is an approved vault action once somebody executes it
		_, err := h.W.Gov(0).Execute(ctx, id)
		must(h.t, err)
		h.holding = h.round + heldRounds
		h.proposed = h.round
	}
	for len(h.queueOpen()) > 0 && h.round-start < rounds {
		h.step()
		if (h.round-start)%4 == 0 {
			h.W.Advance(6 * time.Hour)
		}
		if h.stopped() && h.round%3 == 0 {
			h.unpause(false)
		}
	}
	h.t.Logf("queue drained %d rounds after settling", h.round-start)
	// a queue that was paid before the relayers came to send the update never stood beside one
	h.beside = h.proposed > 0 && h.round-h.proposed > 2
	h.quiet = false
	if open := h.queueOpen(); len(open) > 0 {
		h.dump()
		var list []string
		for _, q := range open[:min(len(open), 5)] {
			list = append(list, fmt.Sprintf("index %d withdrawal %d amount %s unlock %d", q.Index, q.ID, q.Amount,
				q.UnlockTime))
		}
		h.fail("%d queued claims not paid: %v", len(open), list)
	}
}

// checkQueue holds that no claim was paid twice and that the relayers paid what was queued (a replaced Polygon block
// can take a payment back, so they may have paid more often than there are claims).
func (h *chaos) checkQueue() {
	h.W.Advance(time.Minute) // past finality
	f, err := h.W.Source(0).FinalizedHeader(ctx)
	must(h.t, err)
	events, err := h.W.VaultReader().ClaimEvents(ctx, 0, f.Number.Uint64())
	must(h.t, err)
	paid, total := map[uint64]int{}, new(big.Int)
	for _, e := range events {
		if !e.Queued {
			paid[e.ID]++
			total.Add(total, e.Amount)
		}
	}
	for id, n := range paid {
		if n != 1 {
			h.fail("withdrawal %d paid %d times", id, n)
		}
	}
	queued := h.queue()
	for _, q := range queued {
		if q.Paid && paid[q.ID] != 1 {
			h.fail("queued claim %d is marked paid and has %d payments", q.Index, paid[q.ID])
		}
	}
	var entries, empty uint64
	for _, u := range h.W.QueuePays() {
		entries += u.Paid
		if u.Paid == 0 {
			empty++
		}
	}
	h.t.Logf("updates held: %d", h.events["update held"])
	if h.beside && h.events["update held"] == 0 {
		h.fail("no update was held back: the run did not see a payment beside a waiting update")
	}
	h.t.Logf("queue: %d claims queued, %d paid by %d relayer payments, %d of which found nothing to pay", len(queued),
		entries, len(h.W.QueuePays()), empty)
	if h.drains && len(queued) > 0 && entries < uint64(len(queued)) {
		h.fail("%d claims queued, the relayers paid %d", len(queued), entries)
	}
}
