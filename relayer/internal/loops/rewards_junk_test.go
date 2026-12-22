package loops_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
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
	if len(raw) > 600<<10 {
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
	sets := junkParams()
	for k := range 10 {
		for i, params := range sets {
			for j, method := range []string{"mint", "reportMintSigs", "relay", "closeAccounting", strings.Repeat("m", 100<<10)} {
				call, outcome := junk((k*len(sets)+i)*5+j, seqs[1], seqs[3], method, params...)
				rows = append(rows, call, outcome)
			}
		}
	}
	e.L.Chain = junkChain{e.L.Chain, c.W.Address(cert.TargetMint), rows}
	most := 0
	payload, _ := c.signMintInSteps(t, e, func(int) { most = max(most, e.openCalls(t)) })
	if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || most < 20 || all != 5 {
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
		call, outcome := junk(i, seqs[1], seqs[3], "relay", shortRelay()...)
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

// shortRelay is a relay of the right shape that no contract takes.
func shortRelay() []*general.Variant {
	x := "x"
	return []*general.Variant{{VString: &x}, {VString: &x}, {VString: &x}, {VString: &x}}
}

// countedChain counts the pages read of the history of contract at.
type countedChain struct {
	credits.Chain
	at    [32]byte
	pages *int
}

func (c countedChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if contract == c.at {
		*c.pages++
	}
	return c.Chain.ContractTxs(ctx, contract, offset, limit)
}

// Thousands of calls whose outcomes all come late: the reading goes on once over them, whatever their order, also
// when fewer outcomes are kept than there are calls.
func TestMintHistoryWithThousandsOfLateOutcomes(t *testing.T) {
	const calls = 3000
	for name, x := range map[string]struct {
		state       func(i int) int
		kept, pages int
	}{
		"in the order of the calls": {func(i int) int { return i }, 0, 300},
		"in the reverse order":      {func(i int) int { return calls - i }, 0, 300},
		"more than are kept":        {func(i int) int { return i }, 100, 900},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, source := mintedEpoch(t)
			e := c.Envs[0]
			e.L.HistoryOutcomes = x.kept
			seqs := mintRows(t, c)
			var rows []credits.ContractTx
			for i := range calls {
				call, outcome := junk(i, seqs[1], seqs[3], "relay", shortRelay()...)
				outcome.ID.Index = int32(10_000 + x.state(i))
				rows = append(rows, call, outcome)
			}
			pages := 0
			address := c.W.Address(cert.TargetMint)
			e.L.Chain = countedChain{junkChain{e.L.Chain, address, rows}, address, &pages}
			payload, steps := c.signMintInSteps(t, e, func(int) { e.openCalls(t) })
			if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || all != 5 || pages > x.pages {
				t.Fatalf("%d pages in %d steps, %d mints, %q of %q", pages, steps, all, payload, source)
			}
			t.Log(pages, "pages in", steps, "steps")
		})
	}
}

// rowsChain shows each row of the history as edit leaves it.
type rowsChain struct {
	credits.Chain
	edit func(*credits.ContractTx)
}

func (c rowsChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	rows, err := c.Chain.ContractTxs(ctx, contract, offset, limit)
	for i := range rows {
		rows[i].Params = slices.Clone(rows[i].Params)
		c.edit(&rows[i])
	}
	return rows, err
}

// decimalArg replaces parameter i of a mint call with what write makes of its text.
func decimalArg(r *credits.ContractTx, i int, write func(string) string) {
	text := write(*r.Params[i].VBigDecimal)
	r.Params[i] = &general.Variant{VBigDecimal: &text}
}

// The contract takes the amounts in any form of a BigDecimal: another relayer's mint written with more zeros or an
// exponent counts like ours.
func TestMintHistoryWithOtherNumberForms(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	forms := []func(string) string{
		func(string) string { return "1E+2" },
		func(s string) string { return s + "0" },
		func(string) string { return "+1000000000e-7" },
		func(string) string { return "0.1E3" },
		func(string) string { return "100." },
	}
	n := 0
	written := map[credits.TxID]int{}
	e.L.Chain = rowsChain{e.L.Chain, func(r *credits.ContractTx) {
		if r.Method != "mint" {
			return
		}
		i, ok := written[r.ID]
		if !ok {
			i, written[r.ID] = n, n
			n++
		}
		decimalArg(r, 2, forms[i%len(forms)])
		decimalArg(r, 3, func(s string) string { return s + "000" })
	}}
	payload, _ := c.signMintInSteps(t, e, func(int) {})
	if !strings.HasSuffix(source, "|"+payload) || n != 5 || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("%d rewritten, %q of %q", n, payload, source)
	}
}

// unreadForms are amounts of 100 that the contract takes and this relayer does not read.
func unreadForms() []func(string) string {
	return []func(string) string{
		func(string) string { return "\u0661\u0660\u0660" }, // Java takes these digits
		func(string) string { return "1E+00000000002" },
		func(string) string { return "100." + strings.Repeat("0", 1100) },
	}
}

// oddAmounts writes the amounts of method in forms this relayer does not read.
func oddAmounts(method string) func(r *credits.ContractTx) {
	forms := unreadForms()
	return func(r *credits.ContractTx) {
		if r.Method == method {
			decimalArg(r, 2, forms[int(r.ID.Seq+int64(r.ID.Index))%len(forms)])
		}
	}
}

// reportedEpoch is an epoch 0 of five mints of two signatures each, to which the third member adds its own by report,
// and then a stranger repeats every report.
func reportedEpoch(t *testing.T) (c *cluster, source string) {
	t.Helper()
	c = newCluster(t, 3)
	var ids []uint64
	for range 5 {
		ids = append(ids, c.mint(t, 100_000_000))
	}
	for range 2 {
		for _, id := range ids {
			signed := c.W.Sign(c.W.MintFact(id), 0, 1, 2)
			_, err := c.W.Mint(0).ReportMintSigs(ctx, signed.Fact, signed.Sigs)
			must(t, err)
		}
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	signed := c.W.Sign(c.W.MintFact(ids[4]), 0, 1, 2)
	_, err := c.W.Mint(0).ReportMintSigs(ctx, signed.Fact, signed.Sigs)
	must(t, err)
	source, err = c.W.Mint(0).Participation(ctx, 0)
	must(t, err)
	if source == "" || strings.Contains(source, ":0:5") {
		t.Fatalf("not closed, or a member without its reports: %q", source)
	}
	deepen(c.W)
	return c, source
}

// Anyone can call reportMintSigs: amounts in forms nobody here reads change nothing, and the signatures count.
func TestMintHistoryWithReportsInFormsNotRead(t *testing.T) {
	t.Parallel()
	c, source := reportedEpoch(t)
	e := c.Envs[0]
	e.L.Chain = rowsChain{e.L.Chain, oddAmounts("reportMintSigs")}
	payload, _ := c.signMintInSteps(t, e, func(int) {})
	if !strings.HasSuffix(source, "|"+payload) || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("%q of %q", payload, source)
	}
}

// evictedMint is a Mint that keeps no record any more.
type evictedMint struct{ mintContract }

func (m evictedMint) MintRecord(_ context.Context, id uint64) (contracts.MintRecord, error) {
	return contracts.MintRecord{ID: id, Status: 2}, nil
}

// A mint in a form not read is the mint of its deposit: its data is taken from Mint's record, else from the archived
// one, else from the deposit in the vault; with none of them the epoch is not at hand.
func TestMintHistoryWithMintsInFormsNotRead(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		evicted, archived, deposits, signed bool
	}{
		"Mint's record":       {signed: true},
		"the archived record": {evicted: true, archived: true, signed: true},
		"the vault's deposit": {evicted: true, deposits: true, signed: true},
		"nowhere":             {evicted: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, source := reportedEpoch(t)
			e := c.Envs[0]
			if x.deposits {
				e.run(t, loops.DepositStep)
			}
			for id := range uint64(5) {
				rec, err := c.W.Mint(0).MintRecord(ctx, id)
				must(t, err)
				if x.archived {
					data, err := json.Marshal(rec)
					must(t, err)
					must(t, e.Store.PutRecord("mints", id, data, 0, true))
				}
				if !x.deposits {
					must(t, e.Store.DeleteReport("deposit/"+strconv.FormatUint(id, 10)))
				}
			}
			if x.evicted {
				e.L.Ten.Mint = evictedMint{e.L.Ten.Mint}
			}
			e.L.Chain = rowsChain{e.L.Chain, oddAmounts("mint")}
			for range 5 {
				e.twice(t, loops.ParticipationStep)
				c.W.AdvanceCreditsBlocks(12)
			}
			payload, ok := c.signed(t, e.I, cert.Participation, "0:9")
			if ok != x.signed || ok && !strings.HasSuffix(source, "|"+payload) || alarmed(e, loops.AlarmParticipationDiffers) {
				t.Fatalf("signed %v %q of %q, alarms %v", ok, payload, source, e.L.Alarms)
			}
		})
	}
}

// With no room for the outcomes read ahead, a later call whose outcome was not kept is not given up because the search
// has gone far past it.
func TestMintHistoryWithAnOutcomeNotKept(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryOutcomes, e.L.HistoryRows = 1, 50
	seqs := mintRows(t, c)
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	far := rows[0].ID.Seq // the closing call, days later
	var added []credits.ContractTx
	call := func(seq, state int64, i, stateIndex int) {
		junkCall, outcome := junk(i, seq, state, "relay", shortRelay()...)
		outcome.ID.Index = int32(stateIndex)
		added = append(added, junkCall)
		if state != 0 {
			added = append(added, outcome)
		}
	}
	// calls with no outcome ever fill the open ones; a few have theirs just after the third mint's, so that the search
	// stops there with a little room
	for i := range 256 {
		if i < 10 {
			call(seqs[1], seqs[2]+1, i, 21_000+i)
		} else {
			call(seqs[1], 0, i, 0)
		}
	}
	call(seqs[1], seqs[2], 300, 300) // its outcome takes the only place: the third mint's is not kept
	for i := range 300 {
		call(seqs[2], 0, 400+i, 0) // and as many after it as fill the open calls again
	}
	// state rows of nobody's: enough after those for that search to stop before the far rows, and after the far ones for
	// the next to go on over
	pad := func(n int, seq int64, from int32) {
		for i := range n {
			id := credits.TxID{Seq: seq, Index: from + int32(i)}
			added = append(added, credits.ContractTx{ID: id, Kind: credits.KindState, StartTx: id})
		}
	}
	pad(100, seqs[2]+2, 9000)
	pad(200, far+1, 9000)
	// the third mint's outcome comes after all of these calls
	third := rows[slices.IndexFunc(rows, func(r credits.ContractTx) bool { return r.Method == "mint" && r.ID.Seq == seqs[2] })]
	e.L.Chain = junkChain{rowsChain{e.L.Chain, func(r *credits.ContractTx) {
		if r.Kind == credits.KindState && r.StartTx == third.ID {
			r.ID.Index = 20_000
		}
	}}, c.W.Address(cert.TargetMint), added}
	deepen(c.W)
	payload, _ := c.signMintInSteps(t, e, func(int) {})
	if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || all != 5 {
		t.Fatalf("%d mints, %q of %q", all, payload, source)
	}
}

// An outcome read ahead of the place reached is in doubt when its block is replaced, like any row read.
func TestMintHistoryReplacedBetweenTheReadingAndTheOutcomes(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	e.freshEpoch(t) // the watch starts before the rows
	for range 3 {
		c.mint(t, 100_000_000)
		e.freshEpoch(t) // and follows the chain
	}
	e.L.HistoryRows, e.L.HistoryPages = 50, 8
	c.W.AdvanceCreditsBlocks(20)
	seqs := mintRows(t, c)
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	third := rows[slices.IndexFunc(rows, func(r credits.ContractTx) bool { return r.Method == "mint" })]
	// calls made before the third mint, whose outcomes come after it, the first one's last
	var junkRows []credits.ContractTx
	for i := range 300 {
		call, outcome := junk(i, seqs[1], seqs[2]+5, "relay", shortRelay()...)
		junkRows = append(junkRows, call, outcome)
	}
	failed := true // the node first shows the third mint as failed
	e.L.Chain = junkChain{rowsChain{e.L.Chain, func(r *credits.ContractTx) {
		if failed && r.Kind == credits.KindState && r.StartTx == third.ID {
			r.Success = false
		}
	}}, c.W.Address(cert.TargetMint), junkRows}
	for i := 0; i < 5 && e.ahead(t) <= third.ID.Seq+1; i++ {
		e.run(t, loops.ParticipationStep)
	}
	last, ahead := e.readTo(t, "rewards-inputs/mint"), e.ahead(t)
	if last >= third.ID.Seq || ahead <= third.ID.Seq+1 {
		t.Fatalf("read to %d, searched to %d, the mint in %d", last, ahead, third.ID.Seq)
	}
	failed = false
	c.W.ReplaceCreditsBlock(third.ID.Seq + 1)
	for range 4 {
		c.W.AdvanceCreditsBlocks(1)
		e.run(t, loops.ParticipationStep)
	}
	if all, epoch := e.mintCounts(t); all != 3 || epoch != 3 {
		t.Fatalf("%d mints, %d of the epoch: the outcome read ahead was kept", all, epoch)
	}
}

// ahead is the block the outcomes of Mint's calls were searched up to.
func (e *env) ahead(t *testing.T) int64 {
	t.Helper()
	raw, _, err := e.Store.Report("rewards-inputs/mint")
	must(t, err)
	var s struct {
		Now struct {
			Ahead struct{ Row struct{ ID credits.TxID } }
		}
	}
	if len(raw) > 0 {
		must(t, json.Unmarshal(raw, &s))
	}
	return s.Now.Ahead.Row.ID.Seq
}

// An epoch closed by a call the replay has no use for is closed for it too: that the call succeeded is enough.
func TestMintEpochClosedByAnyCall(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.Chain = rowsChain{e.L.Chain, func(r *credits.ContractTx) {
		if r.Method == "reportMintSigs" { // the call that closed the epoch
			r.Method, r.Params = "payable", nil
		}
	}}
	payload, _ := c.signMintInSteps(t, e, func(int) {})
	if !strings.HasSuffix(source, "|"+payload) {
		t.Fatalf("%q of %q", payload, source)
	}
}

// answers rewrites what each call of Mint's history answered, as edit says.
type answers struct {
	credits.Chain
	edit func(call credits.ContractTx, answer string) string
}

func (c answers) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	rows, err := c.Chain.ContractTxs(ctx, contract, offset, limit)
	if err != nil {
		return nil, err
	}
	calls := map[credits.TxID]credits.ContractTx{}
	for off := int64(0); ; off += 100 {
		all, err := c.Chain.ContractTxs(ctx, contract, off, 100)
		if err != nil {
			return nil, err
		}
		for _, r := range all {
			calls[r.ID] = r
		}
		if len(all) < 100 {
			break
		}
	}
	for i, r := range rows {
		if r.Kind == credits.KindState {
			rows[i].Return = c.edit(calls[r.StartTx], r.Return)
		}
	}
	return rows, nil
}

// noAnswers takes the answers of method's calls away.
func noAnswers(method string) func(credits.ContractTx, string) string {
	return func(call credits.ContractTx, answer string) string {
		if call.Method == method {
			return ""
		}
		return answer
	}
}

// answered are what the calls of method answered, newest first.
func answered(t *testing.T, c *cluster, method string) (out []string) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method != method {
			continue
		}
		for _, s := range rows {
			if s.Kind == credits.KindState && s.StartTx == r.ID {
				out = append(out, s.Return)
			}
		}
	}
	return out
}

// mixedEpoch is an epoch 0 in which reports with other data, signed by one member, also carry the other members' own
// signatures over the minted data: Mint counts nobody for them.
func mixedEpoch(t *testing.T) (c *cluster, source string) {
	t.Helper()
	c = newCluster(t, 3)
	var ids []uint64
	for range 5 {
		ids = append(ids, c.mint(t, 100_000_000))
	}
	chain := c.Envs[0].L.Cfg.Polygon.ChainID
	for _, id := range ids {
		f := c.W.MintFact(id)
		other, err := cert.NewMint(id, [32]byte{31: 2}, 1, 0, [32]byte{31: 3})
		must(t, err)
		sigs := append(c.W.Sign(other, 0).Sigs, c.W.Sign(f, 0, 1, 2).Sigs...)
		// Mint wants them sorted by who they recover to over the data sent
		digest := cert.Digest(chain, other, c.W.Bridge(), c.W.VaultAddress())
		slices.SortFunc(sigs, func(a, b [65]byte) int {
			x, _ := eip712.Recover(digest, a)
			y, _ := eip712.Recover(digest, b)
			return x.Cmp(y)
		})
		_, err = c.W.Mint(0).ReportMintSigs(ctx, other, sigs)
		must(t, err)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	signed := c.W.Sign(c.W.MintFact(ids[4]), 0, 1, 2)
	_, err := c.W.Mint(0).ReportMintSigs(ctx, signed.Fact, signed.Sigs)
	must(t, err)
	source, err = c.W.Mint(0).Participation(ctx, 0)
	must(t, err)
	if !strings.Contains(source, ":0:5") {
		t.Fatalf("a member counted: %q", source)
	}
	deepen(c.W)
	return c, source
}

// Mint's own answer says how many members a report added: a genuine signature carried by a report of other data counts
// for nobody, with the answer and without it.
func TestMintHistoryWithReportsOfOtherData(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(credits.ContractTx, string) string{
		"answered":     nil,
		"not answered": noAnswers("reportMintSigs"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, source := mixedEpoch(t)
			e := c.Envs[0]
			if edit != nil {
				e.L.Chain = answers{e.L.Chain, edit}
			}
			payload, _ := c.signMintInSteps(t, e, func(int) {})
			if !strings.HasSuffix(source, "|"+payload) || alarmed(e, loops.AlarmParticipationDiffers) {
				t.Fatalf("%q of %q", payload, source)
			}
		})
	}
}

// Each report, a stranger's repeat of public signatures too, counts as many as Mint answered; without the answer only
// values that can be read say what was reported, and one that does not agree with the signatures is not believed.
func TestMintHistoryByTheAnswers(t *testing.T) {
	t.Parallel()
	odd := oddAmounts("reportMintSigs")
	for name, x := range map[string]struct {
		answer func(credits.ContractTx, string) string
		rows   func(*credits.ContractTx)
		signed bool
	}{
		"a repeat adds nobody":                 {signed: true},
		"no answer, values read":               {answer: noAnswers("reportMintSigs"), signed: true},
		"no answer, values not read":           {answer: noAnswers("reportMintSigs"), rows: odd},
		"no answer to a mint, values read":     {answer: noAnswers("mint"), signed: true},
		"no answer to a mint, values not read": {answer: noAnswers("mint"), rows: oddAmounts("mint")},
		"more added than the signatures give": {answer: func(call credits.ContractTx, answer string) string {
			if answer == "ok 1 0" {
				return "ok 2 0"
			}
			return answer
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, source := reportedEpoch(t)
			got := answered(t, c, "reportMintSigs")
			if !slices.Contains(got, "ok 1 0") || !slices.Contains(got, "ok 0 0") || !slices.Contains(answered(t, c, "mint"), "applied") {
				t.Fatalf("answers %q", got)
			}
			e := c.Envs[0]
			if x.answer != nil {
				e.L.Chain = answers{e.L.Chain, x.answer}
			}
			if x.rows != nil {
				e.L.Chain = rowsChain{e.L.Chain, x.rows}
			}
			for range 5 {
				e.twice(t, loops.ParticipationStep)
				c.W.AdvanceCreditsBlocks(12)
			}
			payload, ok := c.signed(t, e.I, cert.Participation, "0:9")
			if ok != x.signed || ok && !strings.HasSuffix(source, "|"+payload) || alarmed(e, loops.AlarmParticipationDiffers) {
				t.Fatalf("signed %v %q of %q, alarms %v", ok, payload, source, e.L.Alarms)
			}
		})
	}
}
