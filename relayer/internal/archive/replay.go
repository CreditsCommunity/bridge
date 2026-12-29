package archive

// The replayer (spec 7.10 "Replay", plan Decision 30): it runs a source contract's deployed byte code on an
// executor of its own and feeds it every transaction of the contract in chain order. The chain says which calls
// succeeded; anything that leaves the state in doubt stops the replay, it is never guessed.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

var (
	// ErrArchiveGap: the history of the contract cannot be read from the node.
	ErrArchiveGap = errors.New("archive: the contract's history cannot be read")
	// ErrHistory: the history holds a row that leaves the replayed state in doubt.
	ErrHistory = errors.New("archive: the contract's history cannot be replayed")
	// ErrUnresolved: the replay stopped before a call whose outcome the chain does not show yet.
	ErrUnresolved = errors.New("archive: a transaction without an outcome")
	// ErrRebuildMismatch: a replayed value differs from what the chain, the contract or an archive holds.
	ErrRebuildMismatch = errors.New("archive: the replay differs")
	// ErrByteCode: the deployed byte code is not the reproducible build; it is not executed.
	ErrByteCode = errors.New("archive: unexpected byte code")
)

// The alarms of the archive and the replayer.
const (
	AlarmRebuildMismatch = "rebuild-mismatch"
	AlarmArchiveGap      = "archive-gap"
	AlarmMalformedRow    = "replay-malformed-row"
	AlarmPeerRecord      = "archive-peer-refused"
	AlarmUnconfined      = "replay-unconfined" // the executor runs with less isolation than it should
	// AlarmExecutorListener is an executor with a listener or a connection it should not have, a stranger's on
	// replay.port among them: killed, its results dropped.
	AlarmExecutorListener = "replay-executor-listener"
)

const (
	txPage         = 100
	pageOverlap    = 10   // rows read twice, to see that no row left the history between two pages
	failedDepth    = 200  // blocks after which the node's "failed" of a call without state row is taken (it says so after ~100)
	checkpointStep = 1000 // transactions between two checkpoints
	replayTimeout  = time.Hour
	hourMillis     = 3_600_000 // a snapshot's period is the contract's time in hours
)

// outcome is what an executor answers to a deploy or a call.
type outcome struct {
	OK    bool
	State []byte
	Err   string
}

// engine runs one contract. An error is a failure of the executor, never of the contract.
type engine interface {
	Deploy(ctx context.Context, deployer [32]byte, timeMs int64) (outcome, error)
	Call(ctx context.Context, caller [32]byte, state []byte, method string, params []*general.Variant,
		timeMs int64) (outcome, error)
	Get(ctx context.Context, state []byte, method string, params ...*general.Variant) (*general.Variant, error)
	// Check is nil while what the engine answered may be trusted: asked before any of it is accepted.
	Check() error
	Close()
}

type startEngine func(ctx context.Context, contract [32]byte, code []*general.ByteCodeObject) (engine, error)

// codeSource is the node's SmartContractGet; credits.Node implements it.
type codeSource interface {
	SmartContractCode(ctx context.Context, contract [32]byte) ([]*general.ByteCodeObject, error)
}

// CheckpointStore keeps replayed states; store.Store implements it.
type CheckpointStore interface {
	PutCheckpoint(contract [32]byte, txIndex uint64, state []byte) error
	Checkpoint(contract [32]byte, atMost uint64) (txIndex uint64, state []byte, ok bool, err error)
}

// SnapshotSource is the words of the hourly snapshot of period of the contract of target, as the contract
// keeps them or the relayer archived them; false when it knows none.
type SnapshotSource func(ctx context.Context, target cert.Target, period uint64) (words [][32]byte, ok bool, err error)

// Replayer replays contracts. One replay runs at a time: the executor has one port.
type Replayer struct {
	cfg       config.ReplayCfg
	chain     credits.Chain
	targets   map[cert.Target][32]byte
	store     CheckpointStore
	snapshots SnapshotSource
	alarm     func(name string, critical bool, details string)
	protected Protected
	every     uint64
	start     startEngine
	busy      chan struct{}
}

// ReplayerOption configures a Replayer.
type ReplayerOption func(*Replayer)

// WithTargets gives the contracts' keys; a contract that is not among them is not replayed.
func WithTargets(t map[cert.Target][32]byte) ReplayerOption {
	return func(r *Replayer) { r.targets = t }
}

// WithCheckpoints keeps checkpoints in s.
func WithCheckpoints(s CheckpointStore) ReplayerOption { return func(r *Replayer) { r.store = s } }

// WithSnapshots gives the snapshots replayed states are compared with.
func WithSnapshots(s SnapshotSource) ReplayerOption { return func(r *Replayer) { r.snapshots = s } }

// WithAlarm receives the alarms.
func WithAlarm(f func(name string, critical bool, details string)) ReplayerOption {
	return func(r *Replayer) { r.alarm = f }
}

// WithProtected gives the paths the executor must be kept from; without the key directory no executor is
// started.
func WithProtected(p Protected) ReplayerOption { return func(r *Replayer) { r.protected = p } }

// NewReplayer replays the contracts of chain, which must also give their byte code (credits.Node does), on the
// executor of cfg.
func NewReplayer(cfg config.ReplayCfg, chain credits.Chain, opts ...ReplayerOption) *Replayer {
	r := &Replayer{cfg: cfg, chain: chain, every: checkpointStep, busy: make(chan struct{}, 1),
		alarm: func(string, bool, string) {}}
	r.start = func(ctx context.Context, contract [32]byte, code []*general.ByteCodeObject) (engine, error) {
		return startExecutor(ctx, cfg, r.protected, r.alarm, contract, code)
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// ReplayState is the replayed contract after some of its history. Close releases the executor.
type ReplayState interface {
	Burns(ctx context.Context, from uint64, n int) ([]contracts.BurnRecord, error)
	Credits(ctx context.Context, from uint64, n int) ([]contracts.CreditRecord, error)
	Debits(ctx context.Context, from uint64, n int) ([]contracts.DebitRecord, error)
	Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error)
	Orders(ctx context.Context, from uint64, n int) ([]contracts.OrderRecord, error)
	FalseClaim(ctx context.Context, id uint64) (contracts.FalseClaimRec, bool, error)
	NextOrderID(ctx context.Context) (uint64, error)
	// ParkedInfo and Parked are Token's parked balances in the state; Parked is false for a bucket there is not.
	ParkedInfo(ctx context.Context) (contracts.ParkedInfo, error)
	Parked(ctx context.Context, bucket uint64) (contracts.ParkedList, bool, error)
	// NextID is the id the next burn, credit or debit takes in the state.
	NextID(ctx context.Context, src Source) (uint64, error)
	// Transactions is how many transactions of the history, the deploy included, the state has seen.
	Transactions() uint64
	// Applied is the last one: its method and arguments, whether it changed the state and, then, the block in
	// which it did.
	Applied() (method string, params []*general.Variant, ok bool, stateSeq int64)
	// StateBlock is the hash of the block of its state, as it was when the history was read.
	StateBlock() []byte
	// NewestSnapshot is the hour of the newest snapshot in the state, 0 when it has none.
	NewestSnapshot(ctx context.Context) (hour uint64, err error)
	// Verified is the newest hour whose snapshot of the replayed state is one the contract confirms.
	Verified() (hour uint64, ok bool)
	// Stopped reports that until held before the history ended.
	Stopped() bool
	Close()
}

// ReplayOption changes one replay.
type ReplayOption func(*replayOptions)

type replayOptions struct {
	usable func(ctx context.Context, s ReplayState) (bool, error)
	kept   *checkpoint
}

// keptAt resumes from c, a state a stopped replay left in memory, before any stored checkpoint. No snapshot confirmed
// it: only for a replay whose results are checked against the chain.
func keptAt(c *checkpoint) ReplayOption {
	return func(o *replayOptions) { o.kept = c }
}

// stoppedAt is the state as a later replay can resume from it, nil when s is not of a Replayer.
func stoppedAt(s ReplayState) *checkpoint {
	r, ok := s.(*replayState)
	if !ok || r.n == 0 {
		return nil
	}
	return &checkpoint{Code: r.sum, LastTx: r.last, State: r.state, n: r.n}
}

// From resumes only from a checkpoint whose state usable accepts; without it the newest one is taken.
func From(usable func(ctx context.Context, s ReplayState) (bool, error)) ReplayOption {
	return func(o *replayOptions) { o.usable = usable }
}

type replayState struct {
	// sum is that of the byte code, last the last transaction the state has seen
	sum  string
	last credits.TxID

	r       *Replayer
	engine  engine
	target  cert.Target
	state   []byte
	n       uint64
	method  string
	params  []*general.Variant
	ok      bool
	seq     int64
	stopped bool
	closed  bool
	cancel  context.CancelFunc
	handed  bool // to the caller: what is read from it from then on is checked as it is read

	block    []byte
	hour     uint64 // of the last state written
	verified uint64
	proven   bool
}

func (s *replayState) Transactions() uint64     { return s.n }
func (s *replayState) StateBlock() []byte       { return s.block }
func (s *replayState) Verified() (uint64, bool) { return s.verified, s.proven }
func (s *replayState) Stopped() bool            { return s.stopped }

func (s *replayState) Applied() (string, []*general.Variant, bool, int64) {
	return s.method, s.params, s.ok, s.seq
}

func (s *replayState) Close() {
	if !s.closed {
		s.closed = true
		s.engine.Close()
		s.cancel()
		<-s.r.busy
	}
}

func (s *replayState) text(ctx context.Context, method string, params ...*general.Variant) (string, error) {
	v, err := s.engine.Get(ctx, s.state, method, params...)
	if err != nil {
		return "", fmt.Errorf("archive: %s of the replayed state: %w", method, err)
	}
	if v == nil || v.VString == nil {
		return "", fmt.Errorf("archive: %s of the replayed state: not a String", method)
	}
	if s.handed {
		if err := s.engine.Check(); err != nil {
			return "", err
		}
	}
	return *v.VString, nil
}

func listArgs(from uint64, n int) ([]*general.Variant, error) {
	if from > math.MaxInt64 || n < 1 || n > 100 {
		return nil, fmt.Errorf("archive: %d records from %d", n, from)
	}
	return []*general.Variant{credits.VLong(int64(from)), credits.VInt(int32(n))}, nil
}

func replayList[T any](ctx context.Context, s *replayState, method string, from uint64, n int,
	parse func(string) ([]T, error)) ([]T, error) {
	args, err := listArgs(from, n)
	if err != nil {
		return nil, err
	}
	text, err := s.text(ctx, method, args...)
	if err != nil {
		return nil, err
	}
	return parse(text)
}

func replayOne[T any](ctx context.Context, s *replayState, method string, id uint64,
	parse func(string) ([]T, error)) (v T, ok bool, err error) {
	if id > math.MaxInt64 {
		return v, false, fmt.Errorf("archive: id %d", id)
	}
	text, err := s.text(ctx, method, credits.VLong(int64(id)))
	if err != nil || text == "" {
		return v, false, err
	}
	l, err := parse(text)
	if err != nil || len(l) != 1 {
		return v, false, fmt.Errorf("archive: %s: %d records: %w", method, len(l), err)
	}
	return l[0], true, nil
}

func (s *replayState) Burns(ctx context.Context, from uint64, n int) ([]contracts.BurnRecord, error) {
	return replayList(ctx, s, "getBurnsFrom", from, n, contracts.ParseBurns)
}

func (s *replayState) Credits(ctx context.Context, from uint64, n int) ([]contracts.CreditRecord, error) {
	return replayList(ctx, s, "getCreditsFrom", from, n, contracts.ParseCredits)
}

func (s *replayState) Debits(ctx context.Context, from uint64, n int) ([]contracts.DebitRecord, error) {
	return replayList(ctx, s, "getDebitsFrom", from, n, contracts.ParseDebits)
}

func (s *replayState) Orders(ctx context.Context, from uint64, n int) ([]contracts.OrderRecord, error) {
	return replayList(ctx, s, "getOrdersFrom", from, n, contracts.ParseOrders)
}

func (s *replayState) Order(ctx context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	return replayOne(ctx, s, "getOrder", id, contracts.ParseOrders)
}

func (s *replayState) FalseClaim(ctx context.Context, id uint64) (contracts.FalseClaimRec, bool, error) {
	return replayOne(ctx, s, "getFalseClaim", id, contracts.ParseFalseClaims)
}

func (s *replayState) ParkedInfo(ctx context.Context) (contracts.ParkedInfo, error) {
	text, err := s.text(ctx, "getParkedInfo")
	if err != nil {
		return contracts.ParkedInfo{}, err
	}
	return contracts.ParseParkedInfo(text)
}

func (s *replayState) Parked(ctx context.Context, bucket uint64) (contracts.ParkedList, bool, error) {
	if bucket > math.MaxInt64 {
		return contracts.ParkedList{}, false, fmt.Errorf("archive: bucket %d", bucket)
	}
	text, err := s.text(ctx, "getParked", credits.VLong(int64(bucket)))
	if err != nil || text == "" {
		return contracts.ParkedList{}, false, err
	}
	l, err := contracts.ParseParked(text)
	return l, err == nil, err
}

func (s *replayState) NewestSnapshot(ctx context.Context) (uint64, error) {
	l, err := s.snapshots(ctx)
	if err != nil || len(l) == 0 {
		return 0, err
	}
	return l[len(l)-1].Period, nil
}

func (s *replayState) snapshots(ctx context.Context) ([]contracts.Snapshot, error) {
	text, err := s.text(ctx, "getSnapshot")
	if err != nil {
		return nil, err
	}
	l, err := contracts.ParseSnapshots(text, s.target)
	if err != nil {
		return nil, fmt.Errorf("archive: snapshot of the replayed state: %w", err)
	}
	return l, nil
}

var nextGetters = map[Source]string{Burns: "getNextWithdrawalId", Credits: "getNextCreditId", Debits: "getNextDebitId"}

func (s *replayState) NextID(ctx context.Context, src Source) (uint64, error) {
	method, ok := nextGetters[src]
	if !ok {
		return 0, fmt.Errorf("archive: %s has no next id", src)
	}
	v, err := s.engine.Get(ctx, s.state, method)
	if err != nil {
		return 0, fmt.Errorf("archive: %s of the replayed state: %w", method, err)
	}
	if v == nil || v.VLong == nil || *v.VLong < 0 {
		return 0, fmt.Errorf("archive: %s of the replayed state: not an id", method)
	}
	if s.handed {
		if err := s.engine.Check(); err != nil {
			return 0, err
		}
	}
	return uint64(*v.VLong), nil
}

// NextOrderID is the second field of Mint's getMintedBelow: the highest minted deposit id + 1.
func (s *replayState) NextOrderID(ctx context.Context) (uint64, error) {
	text, err := s.text(ctx, "getMintedBelow")
	if err != nil {
		return 0, err
	}
	_, next, ok := strings.Cut(text, "|")
	v, perr := strconv.ParseUint(next, 10, 63)
	if !ok || perr != nil {
		return 0, fmt.Errorf("archive: getMintedBelow answered %q", text)
	}
	return v, nil
}

// ---- the history ----------------------------------------------------------------------------------------------

// input is a transaction to the contract, with its outcome.
type input struct {
	tx           credits.ContractTx
	resolved, ok bool
	stateTx      credits.TxID
	block        []byte // the hash of the block of stateTx, taken as the history was read
}

func before(a, b credits.TxID) int {
	return cmp.Or(cmp.Compare(a.Seq, b.Seq), cmp.Compare(a.Index, b.Index))
}

func gap(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %s: %w", ErrArchiveGap, what, err)
}

// rows reads the whole history, newest first. The pages shift down while new rows arrive, so they overlap; a
// page that shares no row with those read means that rows left the history, and then it is read again.
func (r *Replayer) rows(ctx context.Context, contract [32]byte) ([]credits.ContractTx, error) {
	seen := map[credits.TxID]int{}
	var out []credits.ContractTx
	for offset := int64(0); ; offset += txPage - pageOverlap {
		page, err := r.chain.ContractTxs(ctx, contract, offset, txPage)
		if err != nil {
			return nil, gap(ctx, "TransactionsGet", err)
		}
		shared := false
		for _, t := range page {
			if i, ok := seen[t.ID]; ok {
				shared = true
				if out[i].State == credits.StatePending {
					out[i].State, out[i].StateTx = t.State, t.StateTx
				}
				continue
			}
			seen[t.ID] = len(out)
			out = append(out, t)
		}
		if offset > 0 && !shared {
			return nil, fmt.Errorf("%w: it changed while it was read", ErrHistory)
		}
		if len(page) < txPage {
			return out, nil
		}
	}
}

// history is the transactions to the contract in chain order, the deploy first.
func (r *Replayer) history(ctx context.Context, contract [32]byte, head int64) ([]input, error) {
	rows, err := r.rows(ctx, contract)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b credits.ContractTx) int { return before(a.ID, b.ID) })
	if len(rows) == 0 || rows[0].Kind != credits.KindDeploy || rows[0].Target != contract || rows[0].Source == contract {
		return nil, fmt.Errorf("%w: the first of its %d rows is not the deploy (a node that does not hold the whole chain?)",
			ErrArchiveGap, len(rows))
	}
	bad := func(t credits.ContractTx, what string) error {
		return fmt.Errorf("%w: transaction %d.%d: %s", ErrHistory, t.ID.Seq, t.ID.Index, what)
	}
	type result struct {
		ok bool
		id credits.TxID
	}
	states := map[credits.TxID]result{}
	var in []input
	for i, t := range rows {
		switch {
		case t.Source == contract && t.Target == contract:
			if t.Kind != credits.KindState {
				return nil, bad(t, "an unreadable state of the contract")
			}
			if old, ok := states[t.StartTx]; ok && old.ok != t.Success {
				return nil, bad(t, "two outcomes of one call")
			}
			if _, ok := states[t.StartTx]; !ok {
				states[t.StartTx] = result{t.Success, t.ID}
			}
		case t.Source == contract:
			if t.Kind != credits.KindTransfer {
				return nil, bad(t, "sent by the contract and not a transfer")
			}
		case t.Target != contract:
			return nil, bad(t, "not a transaction of the contract")
		case t.Kind == credits.KindDeploy && i > 0:
			return nil, bad(t, "a second deploy")
		default:
			in = append(in, input{tx: t})
		}
	}
	lastState := credits.TxID{}
	for i := range in {
		t := &in[i]
		st, found := states[t.tx.ID]
		delete(states, t.tx.ID)
		switch {
		case found:
			t.resolved, t.ok, t.stateTx = true, st.ok, st.id
		case t.tx.State == credits.StateFailed && head-t.tx.ID.Seq >= failedDepth:
			t.resolved = true
		}
		if t.ok {
			if before(st.id, lastState) <= 0 {
				return nil, bad(t.tx, "states out of the order of the calls")
			}
			lastState = st.id
		}
		switch t.tx.Kind {
		case credits.KindDeploy, credits.KindCall, credits.KindTransfer:
		default:
			// nothing is known of it but that it changed nothing
			if !t.tx.Malformed || !t.resolved || t.ok {
				return nil, bad(t.tx, "a row that cannot be read")
			}
			r.alarm(AlarmMalformedRow, false, fmt.Sprintf("transaction %d.%d is unreadable and failed on chain",
				t.tx.ID.Seq, t.tx.ID.Index))
		}
	}
	for start := range states {
		return nil, fmt.Errorf("%w: the call %d.%d of a state is not there", ErrHistory, start.Seq, start.Index)
	}
	hashes := map[int64][]byte{}
	for i := range in {
		if !in[i].ok {
			continue
		}
		seq := in[i].stateTx.Seq
		h, ok := hashes[seq]
		if !ok {
			b, err := r.chain.Block(ctx, seq)
			if err != nil {
				return nil, gap(ctx, "PoolInfoGet", err)
			}
			h, hashes[seq] = b.Hash, b.Hash
		}
		in[i].block = h
	}
	return in, nil
}

// amountText is csdb::Amount::to_string, as the node passes the amount of a payment to payable: at least two
// decimals.
func amountText(a general.Amount) string {
	s := fmt.Sprintf("%d.%018d", a.Integral, a.Fraction)
	for i := 0; i < 16 && s[len(s)-1] == '0'; i++ {
		s = s[:len(s)-1]
	}
	return s
}

// classesSum is sha256_classes of contracts/credits/tools/build.py.
func classesSum(code []*general.ByteCodeObject) string {
	sorted := slices.Clone(code)
	slices.SortFunc(sorted, func(a, b *general.ByteCodeObject) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	for _, o := range sorted {
		h.Write([]byte(o.Name))
		h.Write([]byte{0})
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(o.ByteCode))))
		h.Write(o.ByteCode)
	}
	return hex.EncodeToString(h.Sum(nil))
}

var contractNames = map[cert.Target]string{cert.TargetToken: "token", cert.TargetMint: "mint",
	cert.TargetCustody: "custody", cert.TargetExchange: "exchange"}

// checkpoint is what PutCheckpoint keeps.
type checkpoint struct {
	Code   string       // sha256_classes of the byte code
	LastTx credits.TxID // the last transaction the state has seen
	State  []byte
	n      uint64 // transactions seen, of one kept in memory
}

func (r *Replayer) targetOf(contract [32]byte) (cert.Target, error) {
	for t, k := range r.targets {
		if k == contract && contractNames[t] != "" {
			return t, nil
		}
	}
	return 0, errors.New("archive: not a contract that is replayed")
}

// Replay deploys the byte code of contract and runs its history on it until until holds or the history ends,
// calling until after every transaction. The state is to be closed. With ErrUnresolved the state is that before
// the first transaction without an outcome; with any other error there is none.
func (r *Replayer) Replay(ctx context.Context, contract [32]byte, until func(state ReplayState) bool,
	opts ...ReplayOption) (ReplayState, error) {
	var o replayOptions
	for _, f := range opts {
		f(&o)
	}
	target, err := r.targetOf(contract)
	if err != nil {
		return nil, err
	}
	// the context of the executor: it ends when the state is closed, or here when there is none
	var cancel context.CancelFunc
	if _, bounded := ctx.Deadline(); bounded {
		ctx, cancel = context.WithCancel(ctx)
	} else {
		ctx, cancel = context.WithTimeout(ctx, replayTimeout)
	}
	handed := false
	defer func() {
		if !handed {
			cancel()
		}
	}()
	source, ok := r.chain.(codeSource)
	if !ok {
		return nil, fmt.Errorf("%w: the node client gives no byte code", ErrArchiveGap)
	}
	info, err := r.chain.Sync(ctx)
	if err != nil {
		return nil, gap(ctx, "SyncStateGet", err)
	}
	in, err := r.history(ctx, contract, info.LastBlock)
	if err != nil {
		return nil, err
	}
	code, err := source.SmartContractCode(ctx, contract)
	if err != nil {
		return nil, gap(ctx, "SmartContractGet", err)
	}
	sum := classesSum(code)
	if want := r.cfg.Classes[contractNames[target]]; sum != want {
		return nil, fmt.Errorf("%w: %s hashes to %s, replay.classes has %q", ErrByteCode, contractNames[target], sum, want)
	}

	select {
	case r.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	e, err := r.start(ctx, contract, code)
	if err != nil {
		<-r.busy
		return nil, err
	}
	s := &replayState{r: r, engine: e, target: target, cancel: cancel, sum: sum}
	err = r.run(ctx, s, contract, sum, in, until, o)
	if s.n > 0 {
		s.last = in[s.n-1].tx.ID
	}
	if s.n > 0 && (err == nil || errors.Is(err, ErrUnresolved)) {
		if _, serr := r.compareSnapshots(ctx, s); serr != nil {
			err = serr
		}
	}
	if err != nil && (!errors.Is(err, ErrUnresolved) || s.n == 0) {
		s.Close()
		return nil, err
	}
	// nothing of an executor that may not be trusted is handed out
	if cerr := e.Check(); cerr != nil {
		s.Close()
		return nil, cerr
	}
	handed, s.handed = true, true
	return s, err
}

func (r *Replayer) run(ctx context.Context, s *replayState, contract [32]byte, sum string, in []input,
	until func(ReplayState) bool, o replayOptions) error {
	resumed, err := r.resume(ctx, s, contract, sum, in, o)
	if err != nil {
		return err
	}
	if !resumed {
		t := in[0]
		if !t.resolved {
			return fmt.Errorf("%w: the deploy", ErrUnresolved)
		}
		if !t.ok {
			return fmt.Errorf("%w: the deploy failed on chain", ErrHistory)
		}
		ms, err := r.timeOf(ctx, t.tx.ID.Seq)
		if err != nil {
			return err
		}
		out, err := s.engine.Deploy(ctx, t.tx.Source, ms)
		if err != nil {
			return err
		}
		if !out.OK || len(out.State) == 0 {
			return r.mismatch(fmt.Sprintf("the deploy fails here: %s", out.Err))
		}
		s.state, s.n, s.ok, s.seq = out.State, 1, true, t.stateTx.Seq
		s.block = t.block
		if until(s) {
			s.stopped = true
			return nil
		}
	}
	for s.n < uint64(len(in)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		t := in[s.n]
		if !t.resolved {
			return fmt.Errorf("%w: %d.%d", ErrUnresolved, t.tx.ID.Seq, t.tx.ID.Index)
		}
		if err := r.apply(ctx, s, t); err != nil {
			return err
		}
		if s.n%r.every == 0 {
			if err := r.keep(ctx, s, contract, sum, t.tx.ID); err != nil {
				return err
			}
		}
		if until(s) {
			s.stopped = true
			return nil
		}
	}
	return nil
}

func (r *Replayer) apply(ctx context.Context, s *replayState, t input) error {
	s.n++
	s.method, s.params, s.ok, s.seq, s.block = "", nil, false, 0, nil
	var method string
	var params []*general.Variant
	switch t.tx.Kind {
	case credits.KindCall:
		method, params = t.tx.Method, t.tx.Params
	case credits.KindTransfer: // a payment to a payable contract
		data := t.tx.UserFields
		if data == nil {
			data = []byte{}
		}
		method = "payable"
		params = []*general.Variant{credits.VDecimal(amountText(t.tx.Amount)), {VByteArray: data}}
	default: // unreadable and failed on chain (history)
		return nil
	}
	ms, err := r.timeOf(ctx, t.tx.ID.Seq)
	if err != nil {
		return err
	}
	out, err := s.engine.Call(ctx, t.tx.Source, s.state, method, params, ms)
	if err != nil {
		return err
	}
	s.method, s.params = method, params
	if !t.ok {
		return nil // it failed on chain: whatever it does here, the state stays
	}
	if !out.OK {
		return r.mismatch(fmt.Sprintf("%s of %d.%d succeeded on chain and fails here: %s", method, t.tx.ID.Seq,
			t.tx.ID.Index, out.Err))
	}
	if len(out.State) > 0 {
		s.state = out.State
	}
	s.ok, s.seq, s.block = true, t.stateTx.Seq, t.block
	// the first call of an hour takes the contract's snapshot: compare it as it appears
	if hour := uint64(max(ms, 0)) / hourMillis; hour > s.hour {
		s.hour = hour
		if _, err := r.compareSnapshots(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// timeOf is the block time a transaction of block seq ran at.
func (r *Replayer) timeOf(ctx context.Context, seq int64) (int64, error) {
	b, err := r.chain.Block(ctx, seq)
	if err != nil {
		return 0, gap(ctx, "PoolInfoGet", err)
	}
	return b.TimeMs, nil
}

func (r *Replayer) mismatch(details string) error {
	r.alarm(AlarmRebuildMismatch, true, details)
	return fmt.Errorf("%w: %s", ErrRebuildMismatch, details)
}

// compareSnapshots compares the snapshots of the replayed state with those known of the same hours. matched
// reports that the newest one of the state is known and equal.
func (r *Replayer) compareSnapshots(ctx context.Context, s *replayState) (matched bool, err error) {
	if r.snapshots == nil {
		return false, nil
	}
	mine, err := s.snapshots(ctx)
	if err != nil {
		return false, err
	}
	for i, m := range mine {
		known, ok, err := r.snapshots(ctx, s.target, m.Period)
		if err != nil {
			return false, fmt.Errorf("archive: snapshot of hour %d: %w", m.Period, err)
		}
		if !ok {
			continue
		}
		if !slices.Equal(known, m.Words) {
			return false, r.mismatch(fmt.Sprintf("%s: the snapshot of hour %d", contractNames[s.target], m.Period))
		}
		s.verified, s.proven = max(s.verified, m.Period), true
		matched = matched || i == len(mine)-1
	}
	return matched, nil
}

// keep stores a checkpoint of s, only when the contract's own snapshot confirms it.
func (r *Replayer) keep(ctx context.Context, s *replayState, contract [32]byte, sum string, last credits.TxID) error {
	if r.store == nil {
		return nil
	}
	matched, err := r.compareSnapshots(ctx, s)
	if err != nil || !matched {
		return err
	}
	data, err := json.Marshal(checkpoint{Code: sum, LastTx: last, State: s.state})
	if err != nil {
		return err
	}
	// a checkpoint is a result that later replays start from
	if err := s.engine.Check(); err != nil {
		return err
	}
	return r.store.PutCheckpoint(contract, s.n, data)
}

// resume sets s to the newest checkpoint that fits the history and that the caller can start from.
func (r *Replayer) resume(ctx context.Context, s *replayState, contract [32]byte, sum string, in []input,
	o replayOptions) (bool, error) {
	if c := o.kept; c != nil && c.Code == sum && c.n > 0 && c.n <= uint64(len(in)) && in[c.n-1].tx.ID == c.LastTx {
		s.state, s.n = c.State, c.n
		ok := true
		if o.usable != nil {
			var err error
			if ok, err = o.usable(ctx, s); err != nil {
				return false, err
			}
		}
		if ok {
			return true, nil
		}
		s.state, s.n = nil, 0
	}
	if r.store == nil {
		return false, nil
	}
	for atMost := uint64(math.MaxUint64); atMost > 0; {
		n, data, ok, err := r.store.Checkpoint(contract, atMost)
		if err != nil || !ok {
			return false, err
		}
		atMost = n - 1
		var c checkpoint
		if err := json.Unmarshal(data, &c); err != nil {
			return false, fmt.Errorf("archive: checkpoint %d: %w", n, err)
		}
		if c.Code != sum || n == 0 || n > uint64(len(in)) || in[n-1].tx.ID != c.LastTx || len(c.State) == 0 {
			continue
		}
		s.state, s.n = c.State, n
		if o.usable == nil {
			return true, nil
		}
		usable, err := o.usable(ctx, s)
		if err != nil {
			return false, err
		}
		if usable {
			return true, nil
		}
		s.state, s.n = nil, 0
	}
	return false, nil
}
