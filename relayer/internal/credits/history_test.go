package credits

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

var stranger = [32]byte{9: 9}

// histRow is a history row of source's transaction id in block seq, made at.
func histRow(source [32]byte, id, seq int64, at time.Time) *api.SealedTransaction {
	r := walletRow(source, id)
	r.ID.PoolSeq, r.Trxn.TimeCreation = seq, api.Time(at.UnixMilli())
	return r
}

// flood are n transfers of a stranger to the wallet, in the blocks from seq down.
func flood(n int, seq int64, at time.Time) (out []*api.SealedTransaction) {
	for i := range n {
		out = append(out, histRow(stranger, int64(i+1), seq-int64(i/10), at))
	}
	return out
}

// history serves rows, newest first, in pages as the node does, with the count of all.
type history struct {
	h    *chainStub
	rows []*api.SealedTransaction
}

func paged(h *chainStub, rows []*api.SealedTransaction) *history {
	x := &history{h, rows}
	h.stub.mu.Lock()
	defer h.stub.mu.Unlock()
	h.pages = func(_ context.Context, offset, limit int64) *api.TransactionsGetResult_ {
		h.stub.mu.Lock()
		defer h.stub.mu.Unlock()
		a := min(offset, int64(len(x.rows)))
		b := min(a+limit, int64(len(x.rows)))
		return &api.TransactionsGetResult_{Status: ok(), Transactions: x.rows[a:b], TotalTrxnsCount: int32(len(x.rows))}
	}
	return x
}

func (x *history) push(rows []*api.SealedTransaction) {
	x.h.stub.mu.Lock()
	defer x.h.stub.mu.Unlock()
	x.rows = append(slices.Clone(rows), x.rows...)
}

// unknown leaves the outcome of an approve with inner id 16 unknown, and moves the chain's last id past it.
func unknownApprove(t *testing.T, h *chainStub, n *Node) {
	t.Helper()
	inner := h.decider()
	h.setDecide(nil)
	h.disconnectNext()
	_, err := n.Send(ctx, key, call("approve"))
	wantUnknown(t, err)
	h.setDecide(inner)
	h.setLast(40)
}

func TestOnlyOwnRowsEndTheSearch(t *testing.T) {
	now, old := time.Now(), time.Now().Add(-48*time.Hour)
	own := key.Public()
	for name, above := range map[string][]*api.SealedTransaction{
		"a stranger's row from long ago": {histRow(stranger, 3, 100, old)},
		"a stranger's row with our id":   {histRow(stranger, 16, 100, now)},
		"an own row with a lower id":     {histRow(own, 5, 100, now)},
	} {
		h := newChain(t)
		n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
		unknownApprove(t, h, n)
		rows := slices.Clone(above)
		if name != "a stranger's row with our id" {
			rows = append(rows, histRow(own, 16, 99, now))
		}
		paged(h, rows)
		r, err := n.Send(ctx, key, call("approve"))
		landed(t, r, err)
		want := int64(48) // it landed: a new id
		if name == "a stranger's row with our id" {
			want = 16
		}
		if got := h.ids(); got[len(got)-1] != want {
			t.Fatal(name, got)
		}
	}
	// an own row from before the id was given out ends it: ours is not below
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	unknownApprove(t, h, n)
	paged(h, append([]*api.SealedTransaction{histRow(own, 2, 100, old)}, flood(5000, 99, old)...))
	before := h.countCalls("TransactionsGet")
	r, err := n.Send(ctx, key, call("approve"))
	landed(t, r, err)
	if got := h.ids(); got[len(got)-1] != 16 || h.countCalls("TransactionsGet") != before+1 {
		t.Fatal(got)
	}
}

func TestAFloodDelaysTheSearchButDoesNotBlock(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	unknownApprove(t, h, n)
	now := time.Now()
	x := paged(h, append(flood(4500, 1000, now), histRow(key.Public(), 16, 10, now)))
	sent := len(h.sent())
	attempts := 0
	for ; ; attempts++ {
		if attempts == 10 {
			t.Fatal("blocked")
		}
		r, err := n.Send(ctx, key, call("approve"))
		if err == nil {
			landed(t, r, err)
			break
		}
		if len(h.sent()) != sent {
			t.Fatal("sent without knowing:", h.ids())
		}
		// more arrive between the attempts, as many as almost one attempt reads
		x.push(flood(1500, 2000+int64(attempts), now))
	}
	if got := h.ids(); got[len(got)-1] != 48 || attempts == 0 {
		t.Fatal(attempts, got)
	}
}

func TestUrgentCallsDoNotWaitForTheHistory(t *testing.T) {
	for _, hangs := range []bool{true, false} {
		h := newChain(t)
		n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
		n.urgentLook = 100 * time.Millisecond
		unknownApprove(t, h, n)
		release := make(chan struct{})
		open := sync.OnceFunc(func() { close(release) })
		t.Cleanup(open) // before the stub's: its handlers must end
		h.stub.mu.Lock()
		h.pages = func(context.Context, int64, int64) *api.TransactionsGetResult_ {
			if hangs {
				<-release
			}
			return &api.TransactionsGetResult_{Status: &general.APIResponse{Code: 1}}
		}
		h.stub.mu.Unlock()
		within(t, func() {
			r, err := n.Send(Urgent(ctx), key, call("approve"))
			if err != nil || r.Code != 0 {
				t.Error(r, err)
			}
		})
		open()
		if got := h.ids(); got[len(got)-1] != 48 {
			t.Fatal(hangs, got)
		}
	}
}
