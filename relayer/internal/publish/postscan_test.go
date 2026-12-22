package publish

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// history is Registry's transactions, oldest first; a page of them is newest first.
type history struct {
	credits.Chain
	rows  []credits.ContractTx
	calls int
	err   error
}

func (h *history) ContractTxs(_ context.Context, c [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	h.calls++
	if h.err != nil {
		return nil, h.err
	}
	if c != testReg || offset < 0 || limit < 1 || limit > 100 {
		return nil, errors.New("bad page")
	}
	n := int64(len(h.rows))
	out := slices.Clone(h.rows[n-min(offset+limit, n) : n-min(offset, n)])
	slices.Reverse(out)
	return out, nil
}

func (h *history) add(t credits.ContractTx) { h.rows = append(h.rows, t) }

func str(s string) *general.Variant { return &general.Variant{VString: &s} }

func post(seq int64, typ, key, sig string) credits.ContractTx {
	return credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindCall, Method: "post", Source: node,
		Target: testReg, Params: []*general.Variant{str(typ), str(key), str(sig)},
		State: credits.StateSuccess, StateTx: credits.TxID{Seq: seq + 1}}
}

func keys(sigs []PostedSig) (out []string) {
	for _, s := range sigs {
		out = append(out, s.Key)
	}
	return out
}

func TestPostScanParsesAndSkipsGarbage(t *testing.T) {
	h := &history{}
	h.add(post(1, "Mint", "7", testSig))
	h.add(post(3, "Nope", "7", testSig))
	h.add(post(5, "Mint", "8", testSig[:130])) // 64 bytes
	h.add(post(7, "Burn", "2", testSig))
	h.add(post(9, "Mint", "../x", testSig))
	bad := post(11, "Mint", "9", testSig)
	bad.Params = bad.Params[:2]
	h.add(bad)
	failed := post(13, "Mint", "10", testSig)
	failed.State = credits.StateFailed
	h.add(failed)
	notString := post(15, "Mint", "11", testSig)
	notString.Params[2] = &general.Variant{}
	h.add(notString)
	nilParam := post(17, "Mint", "12", testSig)
	nilParam.Params[0] = nil
	h.add(nilParam)
	h.add(credits.ContractTx{ID: credits.TxID{Seq: 19}, Kind: credits.KindUnknown, Malformed: true})
	other := post(21, "Mint", "13", testSig)
	other.Method = "relay"
	h.add(other)

	s := &PostScan{Chain: h, Registry: testReg}
	got, cur, err := s.Since(ctx, 0)
	must(t, err)
	if len(got) != 2 || got[0].Type != cert.Mint || got[0].Key != "7" || got[1].Type != cert.Burn || got[1].Key != "2" ||
		got[0].From != node || got[0].TxID != (credits.TxID{Seq: 1}) || got[0].Sig[0] != 7 {
		t.Fatal(got)
	}
	// the cursor passed every row: nothing again, and only the new post after it
	got, cur2, err := s.Since(ctx, cur)
	must(t, err)
	if len(got) != 0 || cur2 != cur {
		t.Fatal(got, cur2, cur)
	}
	h.add(post(23, "Mint", "14", testSig))
	got, cur3, err := s.Since(ctx, cur)
	must(t, err)
	if !slices.Equal(keys(got), []string{"14"}) || cur3 <= cur {
		t.Fatal(got, cur3)
	}
}

// Rows of one block are told apart by their index.
func TestPostScanSameBlock(t *testing.T) {
	h := &history{}
	a := post(5, "Mint", "1", testSig)
	h.add(a)
	s := &PostScan{Chain: h, Registry: testReg}
	_, cur, err := s.Since(ctx, 0)
	must(t, err)
	b := post(5, "Mint", "2", testSig)
	b.ID.Index = 1
	h.add(b)
	got, _, err := s.Since(ctx, cur)
	must(t, err)
	if !slices.Equal(keys(got), []string{"2"}) {
		t.Fatal(keys(got))
	}
}

// A long history is read over several calls while rows keep arriving: nothing is missed, the reading ends.
func TestPostScanBacklog(t *testing.T) {
	h := &history{}
	const old = 3*pageRows*pagesPerCall/2 + 7
	n := 0
	add := func() { n++; h.add(post(int64(n)*2, "Mint", strconv.Itoa(n), testSig)) }
	for n < old {
		add()
	}
	s := &PostScan{Chain: h, Registry: testReg}
	seen := map[string]bool{}
	cur := int64(0)
	for round := 0; ; round++ {
		h.calls = 0
		got, next, err := s.Since(ctx, cur)
		must(t, err)
		if h.calls > pagesPerCall {
			t.Fatal("unbounded", h.calls)
		}
		for _, k := range keys(got) {
			seen[k] = true
		}
		cur = next
		if cur != 0 {
			break
		}
		for i := 0; i < 150; i++ { // more than a page arrives between two calls
			add()
		}
		if round > 10 {
			t.Fatal("never ends")
		}
	}
	got, _, err := s.Since(ctx, cur)
	must(t, err)
	for _, k := range keys(got) {
		seen[k] = true
	}
	for i := 1; i <= n; i++ {
		if !seen[strconv.Itoa(i)] {
			t.Fatal("missed", i, "of", n)
		}
	}
}

// A history that lost rows under a running reading is read again from the newest one.
func TestPostScanHistoryShrinks(t *testing.T) {
	h := &history{}
	for i := 1; i <= pageRows*pagesPerCall+10; i++ {
		h.add(post(int64(i)*2, "Mint", strconv.Itoa(i), testSig))
	}
	s := &PostScan{Chain: h, Registry: testReg}
	_, cur, err := s.Since(ctx, 0)
	must(t, err)
	if cur != 0 {
		t.Fatal(cur)
	}
	h.rows = h.rows[:len(h.rows)-pageRows*2]
	got, cur, err := s.Since(ctx, cur)
	must(t, err)
	if cur != 0 || len(got) != 0 {
		t.Fatal(cur, len(got))
	}
	for i := 0; i < 3 && cur == 0; i++ {
		got, cur, err = s.Since(ctx, cur)
		must(t, err)
	}
	if cur == 0 || !slices.Contains(keys(got), "1") {
		t.Fatal(cur)
	}
}

// A post whose outcome is not known yet is not passed by the cursor.
func TestPostScanPending(t *testing.T) {
	h := &history{}
	p := post(10, "Mint", "1", testSig)
	p.State, p.StateTx = credits.StatePending, credits.TxID{}
	h.add(p)
	h.add(post(11, "Mint", "2", testSig))
	s := &PostScan{Chain: h, Registry: testReg}
	got, cur, err := s.Since(ctx, 0)
	must(t, err)
	if !slices.Equal(keys(got), []string{"2"}) {
		t.Fatal(keys(got))
	}
	h.rows[0] = post(10, "Mint", "1", testSig)
	got, cur2, err := s.Since(ctx, cur)
	must(t, err)
	if !slices.Contains(keys(got), "1") || cur2 <= cur {
		t.Fatal(keys(got), cur, cur2)
	}
	if got, _, _ := s.Since(ctx, cur2); len(got) != 0 {
		t.Fatal(got)
	}
	// one that stays pending for good is given up
	q := post(20, "Mint", "3", testSig)
	q.State, q.StateTx = credits.StatePending, credits.TxID{}
	h.add(q)
	h.add(post(20+pendingBlocks+1, "Mint", "4", testSig))
	_, cur3, err := s.Since(ctx, cur2)
	must(t, err)
	if got, _, _ := s.Since(ctx, cur3); len(got) != 0 {
		t.Fatal(keys(got))
	}
}

// The state row of a call may be on an earlier page than the call: it wins over the node's memory.
func TestPostScanStateRowAcrossPages(t *testing.T) {
	h := &history{}
	call := post(1, "Mint", "1", testSig)
	call.State, call.StateTx = credits.StateFailed, credits.TxID{}
	h.add(call)
	for i := 0; i < pageRows; i++ {
		h.add(credits.ContractTx{ID: credits.TxID{Seq: int64(2 + i)}, Kind: credits.KindTransfer})
	}
	h.add(credits.ContractTx{ID: credits.TxID{Seq: 500}, Kind: credits.KindState, Success: true, StartTx: credits.TxID{Seq: 1}})
	// move the state row to the first page and the call to the second
	s := &PostScan{Chain: h, Registry: testReg}
	got, _, err := s.Since(ctx, 0)
	must(t, err)
	if !slices.Equal(keys(got), []string{"1"}) {
		t.Fatal(keys(got))
	}
}

func TestPostScanError(t *testing.T) {
	h := &history{err: errors.New("down")}
	s := &PostScan{Chain: h, Registry: testReg}
	if _, cur, err := s.Since(ctx, 5); err == nil || cur != 5 {
		t.Fatal(cur, err)
	}
}
