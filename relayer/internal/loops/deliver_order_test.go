package loops_test

// Sends nobody else sees yet: a call is not to be read before it is sealed, so relayers that work through the same
// due claims in the same order pay for each other's (spec 7.6). Each sends first what has been due for it the longest.

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// inFlight is an Exchange whose deliveries are sent and not yet sealed: they change nothing another can read.
type inFlight struct {
	contracts.Exchange
	sent *[]string
}

func (f inFlight) DeliverCs(_ context.Context, wallet [32]byte) error {
	*f.sent = append(*f.sent, base58.Encode(wallet[:]))
	return nil
}

type bookEntry struct {
	NotBeforeMs int64
	Refusals    int
}

func (x *xcluster) book(t *testing.T, i int) (b struct{ Depositors, Swept map[string]bookEntry }) {
	t.Helper()
	raw, ok, err := x.Envs[i].Store.Report("deliveries")
	must(t, err)
	if ok {
		must(t, json.Unmarshal(raw, &b))
	}
	return b
}

// atOnce has every relayer draw its turns, lets them all pass and has each step once with its sends in flight. own
// are the claims whose turn each had first.
func (x *pressure) atOnce(t *testing.T, of func(b int) map[string]bookEntry) (sent, own [][]string) {
	t.Helper()
	for i := range x.Envs {
		x.deliver(t, i)
	}
	sent, own = make([][]string, len(x.Envs)), make([][]string, len(x.Envs))
	for i, e := range x.Envs {
		first := e.L.View.NowMs + 1
		for k, d := range of(i) {
			if d.NotBeforeMs == first {
				own[i] = append(own[i], k)
			}
		}
		if len(own[i]) == 0 {
			t.Fatal("no claim of its own", i)
		}
		e.L.Ten.Exchange = inFlight{e.L.Ten.Exchange, &sent[i]}
	}
	x.W.Advance(3 * time.Minute)
	for i := range x.Envs {
		x.deliver(t, i)
	}
	return sent, own
}

func ownFirst(t *testing.T, claims int, sent, own [][]string) {
	t.Helper()
	distinct := map[string]bool{}
	total := 0
	for i := range sent {
		if len(sent[i]) != 16 {
			t.Fatal("sent", i, len(sent[i]))
		}
		missing := 0
		for _, k := range own[i] {
			if !slices.Contains(sent[i], k) {
				missing++
			}
		}
		if missing > max(0, len(own[i])-16) {
			t.Fatal("relayer", i, "left claims of its own turn for others'", missing, len(own[i]))
		}
		for _, k := range sent[i] {
			distinct[k], total = true, total+1
		}
	}
	t.Log("claims", claims, "sent", total, "distinct", len(distinct))
	if len(distinct) < total*3/4 {
		t.Fatal("the same claims sent by several", len(distinct), total)
	}
}

// TestSweptClaimsGoByTheirTurnNotByAge: 112 claims of 30 days, all due to all.
func TestSweptClaimsGoByTheirTurnNotByAge(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 7)
	x.fill(t, 2000, 112, time.Second)
	x.jump(t, 31*dayDur)
	sent, own := x.atOnce(t, func(i int) map[string]bookEntry { return x.book(t, i).Swept })
	ownFirst(t, 112, sent, own)
}

// TestDepositorsGoByTheirTurnNotByWallet: 112 depositors, all due to all.
func TestDepositorsGoByTheirTurnNotByWallet(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 7)
	var queue []string
	for i := range 112 {
		w := wallet(2000 + i)
		credit, got := x.convert(t, w)
		if got == 0 {
			t.Fatal("no claim")
		}
		queue = append(queue, `"`+base58.Encode(w[:])+`":{"Credit":`+strconv.FormatUint(credit, 10)+`}`)
	}
	for _, e := range x.Envs {
		must(t, e.Store.PutReport("deliveries", []byte(`{"Depositors":{`+strings.Join(queue, ",")+`}}`)))
	}
	x.jump(t, time.Hour)
	sent, own := x.atOnce(t, func(i int) map[string]bookEntry { return x.book(t, i).Depositors })
	ownFirst(t, 112, sent, own)
}

// TestClaimsOfARelayerThatIsDownAreSent: with one of seven down, the others send all of them.
func TestClaimsOfARelayerThatIsDownAreSent(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 7)
	old := x.fill(t, 2000, 112, time.Second)
	x.jump(t, 31*dayDur)
	for range 30 {
		x.step(t, testTurn, 1, 2, 3, 4, 5, 6)
	}
	m := x.delivered(t)
	for _, w := range old {
		if m[w] != 1 {
			t.Fatal("calls for a claim", m[w])
		}
	}
}

// TestRefusedClaimsStayBehindUnderPressure: a claim never tried goes before the refused ones whose back-off ended
// before its turn came.
func TestRefusedClaimsStayBehindUnderPressure(t *testing.T) {
	t.Parallel()
	x := newPressure(t, 3)
	for _, w := range x.fill(t, 2000, 300, 0) {
		x.W.MarkContract(w)
	}
	x.jump(t, time.Hour)
	// 19 steps of 16 try them all, 61 s apart: the first refused are due again
	for range 21 {
		x.step(t, 61*time.Second, 0)
	}
	honest := x.fill(t, 3000, 16, 0)
	x.step(t, 61*time.Second, 0) // draws
	x.step(t, 0, 0)
	m, gone := x.delivered(t), 0
	for _, w := range honest {
		gone += m[w]
	}
	if gone != len(honest) {
		t.Fatal("never tried, and waiting behind the refused", gone)
	}
}
