package archive

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// underAFlow is a rig on Mint where more than the 1,024 orders it keeps are minted every hour, and the flow of n
// mints; next is the id the next mint takes.
func underAFlow(t *testing.T) (r *rig, flow func(n int), align func(), next *int) {
	t.Helper()
	r = newRig(t, cert.TargetMint)
	next = new(int)
	flow = func(n int) {
		for range n {
			r.w.call("mint", str(strconv.Itoa(*next)+"|x"))
			*next++
		}
	}
	r.a.o.Now = func() time.Time { return time.UnixMilli(r.w.now()) }
	// 2 s into the next hour, before Mint's first call of it, as a 2 s cycle asks
	align = func() { r.w.block((r.w.now()/hourMs+1)*hourMs + 2000) }
	align()
	flow(1100)
	align()
	flow(1100)
	align()
	return r, flow, align, next
}

func given(err error) bool { return err == nil || errors.Is(err, ErrNotFinal) }

// An order of hours ago is recovered at the first try, whatever was minted since: it does not wait for a younger one.
func TestOldOrderUnderAFlowOfMints(t *testing.T) {
	r, _, _, _ := underAFlow(t)
	if _, err := r.try(Orders, 30); !given(err) {
		t.Fatal("an order of hours ago is not recovered:", err)
	}
}

// Its control: a replay of that one order is confirmed at the same moment.
func TestOldOrderAloneUnderAFlowOfMints(t *testing.T) {
	r, _, _, _ := underAFlow(t)
	if _, err := r.a.Rebuild(context.Background(), Orders, 30, 30); err != nil {
		t.Fatal(err)
	}
}

// A relayer that misses every order Mint dropped has those a snapshot confirms from one replay; the youngest are not
// given until a later snapshot, and do not hold the others.
func TestManyMissingOrdersUnderAFlow(t *testing.T) {
	r, flow, align, next := underAFlow(t)
	jobs := map[*job]bool{}
	ask := func(id uint64) error {
		_, err := r.try(Orders, id)
		r.a.mu.Lock()
		jobs[r.a.jobs[cert.TargetMint]] = true
		r.a.mu.Unlock()
		return err
	}
	// the orders of the first hour
	for id := range uint64(1100) {
		if err := ask(id); !given(err) {
			t.Fatal(id, err)
		}
	}
	if len(jobs) != 1 {
		t.Fatal(len(jobs), "replays for the orders of one hour")
	}
	// the newest dropped was minted in the last hour, which has no later snapshot yet
	young := uint64(*next - 1024 - 1)
	if err := ask(young); !errors.Is(err, ErrUnverified) {
		t.Fatal("an order nothing confirms is given:", err)
	}
	if _, ok, err := r.a.stored(Orders, young); err != nil || ok {
		t.Fatal("kept:", ok, err)
	}
	if !r.a.AwaitsSnapshot(Orders) {
		t.Fatal("it waits for a snapshot")
	}
	// while that stands, a Get reads no page of Mint's orders
	pages, ten := 0, r.a.ten
	r.a.ten = func() contracts.Ten {
		x := ten()
		x.Mint = countedMint{x.Mint, &pages}
		return x
	}
	if err := ask(young); !errors.Is(err, ErrUnverified) || pages != 0 {
		t.Fatal(pages, "pages read for a refusal:", err)
	}
	r.a.ten = ten
	if len(jobs) != 1 {
		t.Fatal(len(jobs), "replays: the refusal of one not confirmed stands for the hour")
	}
	// Mint's calls of the hour take a snapshot; in the next one the order is confirmed
	flow(10)
	align()
	if err := ask(young); !given(err) {
		t.Fatal("still not confirmed:", err)
	}
	t.Logf("%d replays for %d missing orders", len(jobs), young+1)
	if len(jobs) > 2 {
		t.Fatal(len(jobs), "replays")
	}
}

// mintContract is contracts.Mint, which has a method of its own name.
type mintContract = contracts.Mint

// countedMint counts the pages of orders read.
type countedMint struct {
	mintContract
	pages *int
}

func (m countedMint) OrdersFrom(ctx context.Context, id uint64, n int) ([]contracts.OrderRecord, error) {
	*m.pages++
	return m.mintContract.OrdersFrom(ctx, id, n)
}
