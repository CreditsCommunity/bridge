package loops_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// junkChain adds rows to the history of contract at, newest first like the node's own.
type junkChain struct {
	credits.Chain
	at   [32]byte
	rows []credits.ContractTx
}

func (c junkChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract != c.at {
		return c.Chain.ContractTxs(ctx, contract, offset, limit)
	}
	all := slices.Clone(c.rows)
	for off := int64(0); ; off += 100 {
		rows, err := c.Chain.ContractTxs(ctx, contract, off, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < 100 {
			break
		}
	}
	slices.SortStableFunc(all, func(a, b credits.ContractTx) int {
		return cmp.Or(cmp.Compare(b.ID.Seq, a.ID.Seq), cmp.Compare(b.ID.Index, a.ID.Index))
	})
	from := min(offset, int64(len(all)))
	return all[from:min(from+limit, int64(len(all)))], nil
}

// junk is a failed call of anyone's at block seq, and its state row at block state.
func junk(i int, seq, state int64, method string, params ...*general.Variant) (call, outcome credits.ContractTx) {
	call = credits.ContractTx{ID: credits.TxID{Seq: seq, Index: int32(1000 + i)}, Kind: credits.KindCall, Method: method,
		Params: params, TimeMs: 1, State: credits.StatePending}
	outcome = credits.ContractTx{ID: credits.TxID{Seq: state, Index: int32(5000 - i)}, Kind: credits.KindState,
		StartTx: call.ID}
	return call, outcome
}

// junkParams are parameters no store could keep, or should.
func junkParams() [][]*general.Variant {
	nan, long, word := math.NaN(), strings.Repeat("A", 100<<10), "x"
	i := int64(1)
	str := func(s string) *general.Variant { return &general.Variant{VString: &s} }
	double := &general.Variant{VDouble: &nan}
	table := &general.Variant{VMap: map[*general.Variant]*general.Variant{str(word): double}}
	nested := &general.Variant{VList: []*general.Variant{{VList: []*general.Variant{double, table}}}}
	return [][]*general.Variant{
		{double}, {table}, {nested}, {str(long)},
		{double, table, nested, str(long), double, table},
		{str("Participation"), str(long), str(long), str(long)},
		{{VLong: &i}, str(long), {VBigDecimal: &long}, {VBigDecimal: &long}, str(long), str(long)},
		{str("Payees"), table, nested, double},
	}
}

// mintRows are the blocks of the mint calls, oldest first.
func mintRows(t *testing.T, c *cluster) (seqs []int64) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "mint" {
			seqs = append(seqs, r.ID.Seq)
		}
	}
	slices.Reverse(seqs)
	return seqs
}

// openCalls are the calls kept in the stored history of Mint while their outcome is not read.
func (e *env) openCalls(t *testing.T) int {
	t.Helper()
	raw, _, err := e.Store.Report("rewards-inputs/mint")
	must(t, err)
	var s struct {
		Now struct{ Open []json.RawMessage }
	}
	if len(raw) > 0 {
		must(t, json.Unmarshal(raw, &s))
	}
	if len(raw) > 100<<10 {
		t.Fatalf("%d bytes stored", len(raw))
	}
	return len(s.Now.Open)
}

// Calls with a NaN, a map, nested lists and very large strings stay open across steps and restarts: nothing of them
// is kept, and the payload signed is the same as without them.
func TestMintHistoryWithParametersNobodyCanStore(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 4, 3
	seqs := mintRows(t, c)
	var rows []credits.ContractTx
	for i, params := range junkParams() {
		for j, method := range []string{"mint", "reportMintSigs", "relay", "closeAccounting", strings.Repeat("m", 100<<10)} {
			call, outcome := junk(i*5+j, seqs[1], seqs[3], method, params...)
			rows = append(rows, call, outcome)
		}
	}
	e.L.Chain = junkChain{e.L.Chain, c.W.Address(cert.TargetMint), rows}
	most := 0
	payload, _ := c.signMintInSteps(t, e, func(int) { most = max(most, e.openCalls(t)) })
	if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || most < 40 || all != 5 {
		t.Fatalf("%d open, %d mints, %q of %q", most, all, payload, source)
	}
}

// More calls wait for their outcome than are kept: none is dropped, and the reading goes on as they settle, even when
// the outcome of the first is the last of all.
func TestMintHistoryWithMoreOpenCallsThanKept(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 50, 6
	seqs := mintRows(t, c)
	var rows []credits.ContractTx
	for i := range 600 {
		call, outcome := junk(i, seqs[1], seqs[3], "nothing")
		rows = append(rows, call, outcome)
	}
	e.L.Chain = junkChain{e.L.Chain, c.W.Address(cert.TargetMint), rows}
	most, steps := 0, 0
	payload, _ := c.signMintInSteps(t, e, func(step int) { most, steps = max(most, e.openCalls(t)), step })
	if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || most != 256 || all != 5 || steps < 2 {
		t.Fatalf("%d open after %d steps, %d mints, %q of %q", most, steps, all, payload, source)
	}
}

// fullStore does not take one report.
type fullStore struct {
	loops.StoreAPI
	key string
}

func (s fullStore) PutReport(key string, data []byte) error {
	if key == s.key {
		return errors.New("full")
	}
	return s.StoreAPI.PutReport(key, data)
}

// A history that cannot be stored is read again each step: what follows from it is still signed.
func TestPayoutWhileTheHistoryCannotBeStored(t *testing.T) {
	t.Parallel()
	c := closed(t)
	e := c.Envs[1]
	e.L.Store = fullStore{e.Store, "rewards-inputs/rewards"}
	want, _, err := c.W.Rewards(0).Payout(ctx, 0, 0)
	must(t, err)
	e.twice(t, loops.PayoutStep)
	if got, _ := c.signed(t, 1, cert.Payout, "0:0"); got != want {
		t.Fatalf("signed %q, Rewards %q, alarms %v", got, want, e.L.Alarms)
	}
}
