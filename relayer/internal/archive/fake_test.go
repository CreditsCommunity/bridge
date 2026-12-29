package archive

// A small stand-in for a source contract, the engine that runs it and the node that holds its history, with
// the row shapes of a real node (credits.ContractTx: newest first, a call joined with its state row only on
// the same page).

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	kept   = 512
	hourMs = 3_600_000
	baseMs = 1_700_000_000_000
)

type fakeState struct {
	Burns                           []contracts.BurnRecord
	Credits                         []contracts.CreditRecord
	Debits                          []contracts.DebitRecord
	Orders                          []contracts.OrderRecord
	Claims                          []contracts.FalseClaimRec
	NextBurn, NextCredit, NextDebit uint64
	NextOrder, NextClaim            uint64
	Open                            []uint64 // credits that stay open: Token keeps them however old
	Acc                             uint64   // the accumulator of the channels: the records as emitted
	LastMs                          int64    // the contract's clock: the latest block time it has seen
	Periods                         []uint64
	Words                           [][]uint64
	// Parked are the buckets made: one for each "park" call, its rows of the wallet of the bucket's number
	Parked int
}

func (s *fakeState) keep() {
	if n := len(s.Burns) - kept; n > 0 {
		s.Burns = s.Burns[n:]
	}
	// a credit is kept while open, and among the last 512 ids (Ledger)
	s.Credits = slices.DeleteFunc(s.Credits, func(c contracts.CreditRecord) bool {
		return c.ID+kept < s.NextCredit && !slices.Contains(s.Open, c.ID)
	})
	if n := len(s.Debits) - kept; n > 0 {
		s.Debits = s.Debits[n:]
	}
	// Mint drops the order of the lowest deposit id, not the oldest one (Orders.add)
	if n := len(s.Orders) - 1024; n > 0 {
		s.Orders = slices.Clone(s.Orders)
		slices.SortStableFunc(s.Orders, func(a, b contracts.OrderRecord) int { return cmp.Compare(a.DepositID, b.DepositID) })
		s.Orders = s.Orders[n:]
	}
	if n := len(s.Claims) - 256; n > 0 {
		s.Claims = s.Claims[n:]
	}
}

// run is one call: an error leaves the state as it was.
func (s *fakeState) run(caller [32]byte, method string, params []*general.Variant, timeMs int64) error {
	// the contract's time never goes back, whatever the block time does
	timeMs = max(timeMs, s.LastMs)
	s.LastMs = timeMs
	// the snapshot of an hour is taken at its first call, before the call
	if p := uint64(timeMs / hourMs); len(s.Periods) == 0 || s.Periods[len(s.Periods)-1] != p {
		s.Periods = append(s.Periods, p)
		s.Words = append(s.Words, []uint64{s.NextBurn, s.NextCredit, s.NextDebit, s.NextOrder, s.NextClaim, s.Acc})
		if len(s.Periods) > 2 {
			s.Periods, s.Words = s.Periods[1:], s.Words[1:]
		}
	}
	arg := func(i int) string {
		p := params[i]
		switch {
		case p.VString != nil:
			return *p.VString
		case p.VBigDecimal != nil:
			return *p.VBigDecimal
		}
		return string(p.VByteArray)
	}
	switch method {
	case "park":
		s.Parked++
	case "burnForEvm", "burnMany":
		n := 1
		if method == "burnMany" {
			n, _ = strconv.Atoi(arg(0))
		} else if arg(0) == "fail" {
			return errors.New("balance")
		}
		for range n {
			s.Burns = append(s.Burns, contracts.BurnRecord{ID: s.NextBurn, From: caller,
				To: common.Address{19: 7}, Amount: units.CsUSDC(1000 + s.NextBurn), TimeMs: timeMs})
			s.Acc += 1000 + s.NextBurn
			s.NextBurn++
		}
	case "toExchange", "relayOrder", "slice", "toExchangeMany", "toExchangeOpen":
		n := 1
		if method == "toExchangeMany" {
			n, _ = strconv.Atoi(arg(0))
		} else if len(params) > 0 && arg(0) == "fail" {
			return errors.New("limit")
		}
		kind := map[string]uint8{"relayOrder": 1, "slice": 2}[method]
		for range n {
			s.Credits = append(s.Credits, contracts.CreditRecord{ID: s.NextCredit, Kind: kind, Wallet: caller,
				Amount: units.CsUSDC(2000 + s.NextCredit), Price: 5, TimeMs: timeMs, Residual: units.CsUSDC(s.NextCredit)})
			if method == "toExchangeOpen" {
				s.Open = append(slices.Clone(s.Open), s.NextCredit)
			}
			s.NextCredit++
		}
	case "debit":
		n, _ := strconv.Atoi(arg(0))
		for range n {
			s.Debits = append(s.Debits, contracts.DebitRecord{ID: s.NextDebit, CreditID: s.NextDebit / 2, Wallet: caller,
				Amount: units.CsUSDC(3000 + s.NextDebit), TimeMs: timeMs})
			s.NextDebit++
		}
	case "mint":
		id, err := strconv.ParseUint(strings.Split(arg(0), "|")[0], 10, 64)
		if err != nil {
			return err
		}
		s.Orders = append(s.Orders, contracts.OrderRecord{DepositID: id, To: caller, Net: units.CsUSDC(4000 + id)})
		s.NextOrder = max(s.NextOrder, id+1)
	case "proveFalseSignature":
		s.Claims = append(s.Claims, contracts.FalseClaimRec{FalseID: s.NextClaim, Signer: common.Address{19: 9},
			WithdrawalID: s.NextClaim + 5, Prover: caller, ProvedAt: uint64(timeMs)})
		s.NextClaim++
	case "payable":
		if arg(1) != "bond" || !strings.Contains(arg(0), ".") {
			return errors.New("state")
		}
	case "tick":
	default:
		return fmt.Errorf("no method %s", method)
	}
	s.keep()
	return nil
}

func hex32(w [32]byte) string { return "0x" + hex.EncodeToString(w[:]) }

func dec(v units.CsUSDC) string { return strconv.FormatInt(int64(v), 10) }

func burnLine(b contracts.BurnRecord) string {
	return fmt.Sprintf("%d|%d|%s|%s|%s|%s|%s|%d", b.ID, b.Kind, hex32(b.From), "0x"+hex.EncodeToString(b.To[:]),
		dec(b.Amount), hex32(b.CreditsTo), "0x"+hex.EncodeToString(b.Fallback[:]), b.TimeMs)
}

func creditLine(c contracts.CreditRecord) string {
	return fmt.Sprintf("%d|%d|%s|%s|%d|%d|%s", c.ID, c.Kind, hex32(c.Wallet), dec(c.Amount), c.Price, c.TimeMs, dec(c.Residual))
}

func debitLine(d contracts.DebitRecord) string {
	return fmt.Sprintf("%d|%d|%d|%s|%s|%d", d.ID, d.CreditID, d.Kind, base58.Encode(d.Wallet[:]), d.Amount.String(), d.TimeMs)
}

func orderLine(o contracts.OrderRecord) string {
	return fmt.Sprintf("%d|%s|%s|%s|%s|%d", o.DepositID, hex32(o.To), dec(o.Net), dec(o.Fee), dec(o.Conversion), o.MaxCsPrice)
}

func claimLine(c contracts.FalseClaimRec) string {
	return fmt.Sprintf("%d|%s|%d|%s|%s|%d", c.FalseID, "0x"+hex.EncodeToString(c.Signer[:]), c.WithdrawalID,
		hex32(c.ClaimHash), hex32(c.Prover), c.ProvedAt)
}

// words of a snapshot of the contract of target
var fakeWords = map[cert.Target]int{cert.TargetToken: 21, cert.TargetMint: 16, cert.TargetCustody: 12,
	cert.TargetExchange: 15}

// listFrom is a list getter as the contracts answer it: the kept records among the ids id to id+n-1 (n at most 100).
func listFrom[T any](all []T, id uint64, n int, idOf func(T) uint64, line func(T) string) string {
	var out []string
	for _, r := range all {
		if idOf(r) >= id && idOf(r)-id < uint64(min(n, 100)) {
			out = append(out, line(r))
		}
	}
	return strings.Join(out, "\n")
}

func (s *fakeState) get(target cert.Target, method string, params []*general.Variant) (*general.Variant, error) {
	var id uint64
	n := 1
	if len(params) > 0 {
		id = uint64(*params[0].VLong)
	}
	if len(params) > 1 {
		n = int(*params[1].VInt)
	}
	var out string
	switch method {
	case "getParkedInfo":
		out = fmt.Sprintf("%d|8192|%d|0.000000", s.Parked, max(0, s.Parked-4))
	case "getParked":
		if int(id) < s.Parked {
			out = "0x" + strings.Repeat("ab", 32)
			if int(id) >= s.Parked-4 {
				for i := range 256 {
					k := [32]byte{0: byte(id), 31: byte(i)}
					out += "\n" + base58.Encode(k[:]) + "|0.020000"
				}
			}
		}
	case "getBurnsFrom":
		out = listFrom(s.Burns, id, n, func(r contracts.BurnRecord) uint64 { return r.ID }, burnLine)
	case "getCreditsFrom":
		out = listFrom(s.Credits, id, n, func(r contracts.CreditRecord) uint64 { return r.ID }, creditLine)
	case "getDebitsFrom":
		out = listFrom(s.Debits, id, n, func(r contracts.DebitRecord) uint64 { return r.ID }, debitLine)
	case "getOrdersFrom":
		var lines []string
		for _, o := range s.Orders {
			if o.DepositID >= id && o.DepositID < id+uint64(n) {
				lines = append(lines, orderLine(o))
			}
		}
		out = strings.Join(lines, "\n")
	case "getOrder":
		for _, o := range s.Orders {
			if o.DepositID == id {
				out = orderLine(o)
			}
		}
	case "getFalseClaim":
		for _, c := range s.Claims {
			if c.FalseID == id {
				out = claimLine(c)
			}
		}
	case "getNextWithdrawalId":
		return credits.VLong(int64(s.NextBurn)), nil
	case "getNextCreditId":
		return credits.VLong(int64(s.NextCredit)), nil
	case "getNextDebitId":
		return credits.VLong(int64(s.NextDebit)), nil
	case "getMintedBelow":
		out = fmt.Sprintf("0|%d", s.NextOrder)
	case "getSnapshot":
		var lines []string
		for i, p := range s.Periods {
			f := []string{strconv.FormatUint(p, 10)}
			for j := range fakeWords[target] {
				w := uint64(0)
				if j < len(s.Words[i]) {
					w = s.Words[i][j]
				}
				f = append(f, strconv.FormatUint(w, 10))
			}
			lines = append(lines, strings.Join(f, "|"))
		}
		out = strings.Join(lines, "\n")
	default:
		return nil, fmt.Errorf("no getter %s", method)
	}
	return credits.VString(out), nil
}

// ---- the engine --------------------------------------------------------------------------------------------

type fakeEngine struct {
	w      *world
	closed bool
}

// The fake state bytes are the key of a state the world holds.
func (w *world) load(b []byte) *fakeState {
	s, ok := w.states[string(b)]
	if !ok {
		panic("unknown state " + string(b))
	}
	return s
}

func (w *world) save(s *fakeState) []byte {
	k := strconv.Itoa(len(w.states))
	w.states[k] = s
	return []byte(k)
}

func (s *fakeState) clone() *fakeState {
	c := *s
	c.Burns, c.Credits, c.Debits = slices.Clone(s.Burns), slices.Clone(s.Credits), slices.Clone(s.Debits)
	c.Orders, c.Claims, c.Periods = slices.Clone(s.Orders), slices.Clone(s.Claims), slices.Clone(s.Periods)
	c.Words = nil
	for _, w := range s.Words {
		c.Words = append(c.Words, slices.Clone(w))
	}
	return &c
}

func (e *fakeEngine) Deploy(_ context.Context, _ [32]byte, _ int64) (outcome, error) {
	return outcome{OK: true, State: e.w.save(&fakeState{})}, nil
}

func (e *fakeEngine) Call(_ context.Context, caller [32]byte, state []byte, method string,
	params []*general.Variant, timeMs int64) (outcome, error) {
	e.w.executed = append(e.w.executed, method)
	if e.w.onCall != nil {
		e.w.onCall()
	}
	s := e.w.load(state).clone()
	if method == e.w.replayOnlyFails {
		return outcome{Err: "replay differs"}, nil
	}
	if err := s.run(caller, method, params, timeMs); err != nil {
		return outcome{Err: err.Error()}, nil
	}
	if e.w.tamperReplay != nil {
		e.w.tamperReplay(s)
	}
	return outcome{OK: true, State: e.w.save(s)}, nil
}

func (e *fakeEngine) Get(_ context.Context, state []byte, method string, params ...*general.Variant) (*general.Variant, error) {
	return e.w.load(state).get(e.w.target, method, params)
}

func (e *fakeEngine) Check() error { return e.w.checkFails }

func (e *fakeEngine) Close() {
	e.closed = true
	e.w.engineClosed.Store(true)
}

// ---- the node ----------------------------------------------------------------------------------------------

type row struct {
	credits.ContractTx
}

type world struct {
	credits.Chain // the methods the archive does not use panic

	target   cert.Target
	contract [32]byte
	deployer [32]byte
	rows     []row // oldest first
	state    *fakeState
	states   map[string]*fakeState // those of the fake engines
	head     int64
	times    map[int64]int64
	code     []*general.ByteCodeObject

	executed        []string
	checkFails      error // of the engine's Check
	engines         int
	replayOnlyFails string
	tamperReplay    func(*fakeState)
	txsErr, codeErr error
	pruned          int // rows the node no longer has, the oldest
	onPage          func(page int)
	pages           int
	onCall          func()         // run by the executor at each call
	uncertain       int64          // the last uncertain block the watch saw
	chainMu         sync.Mutex     // over head, times and forks: a test adds blocks while a replay reads them
	forks           map[int64]byte // blocks replaced
	stepBack        int64          // the block time of the next call is this much earlier
	engineClosed    atomic.Bool    // a replay has ended
	hang            chan struct{}  // when set, block reads after a replay wait until it is closed
	hung            chan struct{}  // and say so here
	stuck           map[int64]bool // blocks whose read is never answered
	gate            chan struct{}  // when set, an executor starts once it is closed
}

func newWorld(target cert.Target) *world {
	w := &world{target: target, contract: [32]byte{31: byte(target)}, deployer: [32]byte{1: 1}, state: &fakeState{}, states: map[string]*fakeState{},
		times: map[int64]int64{}, head: 100,
		code: []*general.ByteCodeObject{{Name: "Outer", ByteCode: []byte{byte(target), 1, 2}}}}
	seq := w.block(baseMs)
	stateSeq := w.block(baseMs + 1000)
	w.rows = append(w.rows,
		row{credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindDeploy, Source: w.deployer,
			Target: w.contract, TimeMs: w.times[seq]}},
		row{credits.ContractTx{ID: credits.TxID{Seq: stateSeq}, Kind: credits.KindState, Source: w.contract,
			Target: w.contract, Success: true, StartTx: credits.TxID{Seq: seq}, TimeMs: w.times[stateSeq]}})
	return w
}

// nextHour is a call in a later hour: the contract takes a snapshot, which covers all before it.
func (w *world) nextHour() {
	w.hours(1)
	w.call("tick")
}

// block adds a block of time ms (never before the last one).
func (w *world) block(ms int64) int64 {
	w.chainMu.Lock()
	defer w.chainMu.Unlock()
	w.head++
	ms = max(ms, w.times[w.head-1])
	w.times[w.head] = ms
	return w.head
}

func (w *world) now() int64 { return w.times[w.head] }

// call makes the network execute one call: the call row, then the state row in the next block.
func (w *world) call(method string, args ...*general.Variant) bool {
	return w.callKind(credits.KindCall, method, args)
}

func (w *world) pay(amount, data string) bool {
	return w.callKind(credits.KindTransfer, "payable", []*general.Variant{credits.VDecimal(amount),
		{VByteArray: []byte(data)}})
}

var walletA = [32]byte{2: 2}

func (w *world) callKind(kind credits.TxKind, method string, args []*general.Variant) bool {
	seq := w.block(w.now() + 1000)
	w.times[seq] -= w.stepBack
	w.stepBack = 0
	next := w.state.clone()
	ok := next.run(walletA, method, args, w.times[seq]) == nil
	if ok {
		w.state = next
	}
	t := credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: kind, Source: walletA, Target: w.contract,
		TimeMs: w.times[seq]}
	if kind == credits.KindCall {
		t.Method, t.Params = method, args
	} else {
		t.Amount = general.Amount{Integral: 5}
		t.UserFields = args[1].VByteArray
	}
	stateSeq := w.block(w.now() + 1000)
	w.rows = append(w.rows, row{t}, row{credits.ContractTx{ID: credits.TxID{Seq: stateSeq}, Kind: credits.KindState,
		Source: w.contract, Target: w.contract, Success: ok, StartTx: t.ID, TimeMs: w.times[stateSeq]}})
	return ok
}

// emit is a transfer the contract sends: no input of a replay.
func (w *world) emit() {
	seq := w.block(w.now() + 1000)
	w.rows = append(w.rows, row{credits.ContractTx{ID: credits.TxID{Seq: seq}, Kind: credits.KindTransfer,
		Source: w.contract, Target: walletA, TimeMs: w.times[seq]}})
}

// hours moves the clock on.
func (w *world) hours(n int) { w.block(w.now() + int64(n)*hourMs) }

// deepen adds n empty blocks.
func (w *world) deepen(n int) {
	for range n {
		w.block(w.now() + 1000)
	}
}

func (w *world) Sync(context.Context) (credits.SyncInfo, error) {
	w.chainMu.Lock()
	defer w.chainMu.Unlock()
	return credits.SyncInfo{LastBlock: w.head, CurrRound: w.head + 1}, nil
}

func (w *world) Block(ctx context.Context, seq int64) (credits.Block, error) {
	if w.hang != nil && w.engineClosed.Load() {
		select {
		case w.hung <- struct{}{}:
		default:
		}
		select {
		case <-w.hang:
		case <-ctx.Done():
			return credits.Block{}, ctx.Err()
		}
	}
	if w.stuck[seq] {
		<-ctx.Done()
		return credits.Block{}, ctx.Err()
	}
	w.chainMu.Lock()
	defer w.chainMu.Unlock()
	ms, ok := w.times[seq]
	if !ok {
		return credits.Block{}, credits.ErrNotFound
	}
	return credits.Block{Seq: seq, TimeMs: ms, Hash: []byte{byte(seq), byte(seq >> 8), w.forks[seq]}}, nil
}

func (w *world) ContractTxs(_ context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if w.txsErr != nil {
		return nil, w.txsErr
	}
	if w.onPage != nil {
		w.pages++
		w.onPage(w.pages)
	}
	if contract != w.contract {
		return nil, nil
	}
	all := w.rows[w.pruned:]
	var page []credits.ContractTx
	for i := len(all) - 1 - int(offset); i >= 0 && len(page) < int(limit); i-- {
		page = append(page, all[i].ContractTx)
	}
	for i := range page {
		for _, st := range page {
			if st.Kind == credits.KindState && st.StartTx == page[i].ID && page[i].Kind != credits.KindState {
				page[i].State, page[i].StateTx = credits.StateFailed, st.ID
				if st.Success {
					page[i].State = credits.StateSuccess
				}
			}
		}
	}
	return page, nil
}

func (w *world) SmartContractCode(context.Context, [32]byte) ([]*general.ByteCodeObject, error) {
	if w.codeErr != nil {
		return nil, w.codeErr
	}
	return w.code, nil
}

// replayer is a Replayer on the fake engine.
func (w *world) replayer(opts ...ReplayerOption) *Replayer {
	sum := classesSum(w.code)
	name := map[cert.Target]string{cert.TargetToken: "token", cert.TargetMint: "mint", cert.TargetCustody: "custody",
		cert.TargetExchange: "exchange"}[w.target]
	r := NewReplayer(config.ReplayCfg{Classes: map[string]string{name: sum}}, w,
		append([]ReplayerOption{WithTargets(map[cert.Target][32]byte{w.target: w.contract})}, opts...)...)
	r.start = func(ctx context.Context, _ [32]byte, _ []*general.ByteCodeObject) (engine, error) {
		if w.gate != nil {
			select {
			case <-w.gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		w.engines++
		return &fakeEngine{w: w}, nil
	}
	return r
}
