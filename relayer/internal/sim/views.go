package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unsafe"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// model is one simulated contract; its state is restored when a call is refused.
type model interface {
	core() *base
	// begin is the lazy work of a call (spec 5.2): the snapshot and what is due.
	begin(c *callCtx)
	// opened and setApplied follow a Genesis and a SignerSet.
	opened(c *callCtx, signed uint64)
	setApplied(c *callCtx)
	// relay takes every other certificate, with the answer as a relay returns it.
	relay(c *callCtx, f cert.Fact, sigs [][65]byte) string
	certDone(c *callCtx, t cert.Type, key string) string
	params() map[string]string
	state() string
}

func cloneModel(m model) model {
	v := reflect.ValueOf(m).Elem()
	out := reflect.New(v.Type())
	deepCopy(out.Elem(), v, map[unsafe.Pointer]reflect.Value{})
	return out.Interface().(model)
}

// refusal is what a node answers for a call whose contract threw: no word (plan Decision 36).
func refusal() error {
	return &contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"}
}

const (
	callFee = 20_000 // CS units: 0.02 CS
	maxFee  = 30_000 // what a relayer's wallet must hold for the node to take a call
)

// txInfo is what the history of a contract keeps of a call.
type txInfo struct {
	method string
	params []*general.Variant
	// payment: a transfer of CS to a payable contract
	amount int64
	data   []byte
	// answer is what the call returned, kept in its state row
	answer string
}

// isRelay reports the calls that carry certificates to apply.
func isRelay(method string) bool {
	switch method {
	case "relay", "relayMany", "mint", "mintMany":
		return true
	}
	return false
}

// exec runs one call on the contract t by from, atomically: a throw restores the state and answers a refusal.
// The caller holds the lock.
func (w *World) exec(t cert.Target, from [32]byte, tx txInfo, fn func(c *callCtx, m model)) (err error) {
	m := w.models[t]
	saved := cloneModel(m)
	c := &callCtx{w: w, caller: from, now: max(w.headTimeMs(), m.core().lastTime)}
	fee := int64(0)
	if i, relayer := w.byWallet[from]; relayer {
		if w.cs[from] < maxFee {
			w.lastRefusal = "balance: below the max fee"
			return refusal()
		}
		fee = callFee
		w.cs[from] -= fee
		if isRelay(tx.method) {
			w.relayFees[i] += fee
		}
	}
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		r, ok := p.(revert)
		if !ok {
			panic(p)
		}
		w.models[t] = saved
		w.lastRefusal = r.reason
		w.record(t, from, tx, false, fee)
		err = refusal()
	}()
	if tx.data != nil {
		if w.cs[from] < tx.amount {
			throw("amount", "balance")
		}
	}
	m.core().lastTime = c.now
	fn(c, m)
	for _, e := range c.emits {
		// CS cannot move from a contract to a contract: the whole call fails (spec 13.1, contracts README)
		if w.isContract(e.to) {
			throw("transfer", "to a contract")
		}
	}
	if tx.data != nil {
		w.cs[from] -= tx.amount
	}
	for _, e := range c.emits {
		w.cs[e.to] += e.units
	}
	tx.answer = c.answer
	w.record(t, from, tx, true, fee)
	return nil
}

// isContract reports the ten addresses and the wallets a test has marked.
func (w *World) isContract(a [32]byte) bool {
	if w.marked[a] {
		return true
	}
	for _, x := range w.addrs {
		if x == a {
			return true
		}
	}
	return false
}

// MarkContract makes wallet a contract of another project: no CS can be emitted to it.
func (w *World) MarkContract(wallet [32]byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.marked[wallet] = true
}

// relayOn is relay on the contract: Genesis before anything, SignerSet, and the contract's own types.
func relayOn(c *callCtx, m model, f cert.Fact, sigs [][65]byte) string {
	b := m.core()
	if own, ok := m.(interface {
		relayAll(*callCtx, cert.Fact, [][65]byte) string
	}); ok {
		return own.relayAll(c, f, sigs)
	}
	m.begin(c)
	if t, ok := m.(*tokenModel); ok {
		t.park()
	}
	// what the contracts' Cert.parse refuses never reaches the rules
	if _, err := cert.Parse(f.Type, f.FieldsText(), f.Payload); err != nil {
		throw("mismatch", "not canonical")
	}
	if f.Type == cert.Genesis {
		m.opened(c, b.applyGenesisCert(c, f, sigs))
		return "applied"
	}
	if !b.linked {
		throw("state", "genesis")
	}
	if f.Type == cert.SignerSet {
		b.applySignerSet(c, f, sigs)
		m.setApplied(c)
		return "applied"
	}
	return m.relay(c, f, sigs)
}

// channelOf is the channel a relayed fact counts on at its target, "" for none.
func channelOf(t cert.Target, f cert.Fact) string {
	switch f.Type {
	case cert.SignerSet:
		return "sets"
	case cert.Mint:
		return "mints"
	case cert.MintOrder:
		return "mintOrders"
	case cert.Burn:
		return "burns"
	case cert.ExchangeCredit:
		return "credits"
	case cert.ExchangeDebits:
		return "debits"
	case cert.FalseClaim:
		return "falseClaims"
	case cert.RelayerStatus:
		return "statuses"
	case cert.Payout:
		return "payouts"
	case cert.Decision:
		return "decisions." + strings.ToLower(t.String())
	case cert.Slashed:
		return "slashes"
	case cert.RelayerFlag:
		return "flags." + strings.ToLower(cert.Target(num(f, 0)).String())
	case cert.Participation:
		return "participation." + strings.ToLower(cert.Target(num(f, 1)).String())
	case cert.ConditionsDay:
		return "conditionsDays"
	case cert.VoteOutcome:
		return "voteOutcomes"
	}
	return ""
}

// dropped consumes a DropRelay knob: the relay answers success and nothing arrives.
func (w *World) dropped(channel, key string) bool {
	k := dropKey{channel, key}
	if !w.drops[k] {
		return false
	}
	delete(w.drops, k)
	return true
}

// contractView is one contract as identity i calls it.
type contractView struct {
	w *World
	i int
	t cert.Target
}

var _ contracts.Common = (*contractView)(nil)

func (v *contractView) me() [32]byte { return v.w.Identities[v.i].NodeWallet }

func (v *contractView) lock() func() {
	v.w.mu.Lock()
	leave := v.w.enter(v.i)
	return func() { leave(); v.w.mu.Unlock() }
}

// send is one call of v's identity. With the OutcomeUnknown knob the call lands and the answer is lost; SetFate says
// more.
func (v *contractView) send(method string, params []*general.Variant, fn func(c *callCtx, m model)) error {
	return v.sendThen(method, params, fn, func(error) {})
}

// sendThen is send; then runs with the contract's own answer when the call is applied, which may be later, or never.
func (v *contractView) sendThen(method string, params []*general.Variant, fn func(c *callCtx, m model),
	then func(error)) error {
	w := v.w
	defer w.live(v.i)()
	exec := func() error {
		err := w.exec(v.t, v.me(), txInfo{method: method, params: params}, fn)
		then(err)
		return err
	}
	unknown := fmt.Errorf("%w: simulated", credits.ErrOutcomeUnknown)
	fate := Fate{}
	if w.unknown[v.i] > 0 {
		w.unknown[v.i]--
		fate.Kind = LandUnknown
	} else if w.fate != nil {
		fate = w.fate(v.i, method)
	}
	switch fate.Kind {
	case LandUnknown:
		_ = exec()
		return unknown
	case Lose:
		return unknown
	case RefuseUnsent:
		return errors.New("sim: the node did not take the transaction")
	case Late:
		w.late = append(w.late, lateTx{w.Clock.Now().Add(fate.After), func() { _ = exec() }})
		return unknown
	case LandTwice:
		err := exec()
		if isRelay(method) {
			_ = exec()
		}
		return err
	}
	return exec()
}

func sigsArg(sigs [][65]byte) (*general.Variant, error) {
	if len(sigs) == 0 || len(sigs) > 64 {
		return nil, fmt.Errorf("sim: %d signatures", len(sigs))
	}
	var b strings.Builder
	for _, s := range sigs {
		b.WriteString("0x")
		b.WriteString(fmt.Sprintf("%x", s[:]))
	}
	return credits.VString(b.String()), nil
}

// Relay implements contracts.Common.
func (v *contractView) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	sigs, err := sigsArg(s.Sigs)
	if err != nil {
		return contracts.RelayResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return contracts.RelayResult{}, err
	}
	defer v.lock()()
	f := s.Fact
	params := []*general.Variant{credits.VString(f.Type.Name()), credits.VString(f.FieldsText()),
		credits.VString(f.Payload), sigs}
	var answer string
	err = v.sendThen("relay", params, func(c *callCtx, m model) {
		if v.w.dropped(channelOf(v.t, f), f.Key()) {
			answer = "applied"
			return
		}
		answer = relayOn(c, m, f, s.Sigs)
	}, func(err error) {
		if err != nil {
			answer = ""
		}
		v.w.logRelay(f, v.t, v.i, answer, err)
	})
	if err != nil {
		return contracts.RelayResult{}, err
	}
	return relayAnswer(answer)
}

// relayAnswer reads a returned answer as contracts.Common.Relay does; Exchange's bare "pending" is a Payout that waits
// for a claim slot.
func relayAnswer(s string) (contracts.RelayResult, error) {
	if ms, ok := strings.CutPrefix(s, "pending "); ok {
		n, _ := strconv.ParseInt(ms, 10, 64)
		return contracts.RelayResult{Answer: "pending", PendingUntilMs: n}, nil
	}
	if d, ok := strings.CutPrefix(s, "limit: "); ok {
		return contracts.RelayResult{Answer: "limit", Detail: d}, nil
	}
	return contracts.RelayResult{Answer: s}, nil
}

// certDoneAnswer reads getCertDone as the adapters do.
func certDoneAnswer(s string) (contracts.CertDone, error) {
	if ms, ok := strings.CutPrefix(s, "pending "); ok {
		n, _ := strconv.ParseInt(ms, 10, 64)
		return contracts.CertDone{State: "pending", UntilMs: n}, nil
	}
	return contracts.CertDone{State: s}, nil
}

// CertDone implements contracts.Common.
func (v *contractView) CertDone(ctx context.Context, t cert.Type, key string) (out contracts.CertDone, err error) {
	if err := ctx.Err(); err != nil { // as the client of a node answers
		return out, err
	}
	defer v.lock()()
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(revert); !ok {
				panic(p)
			}
			err = fmt.Errorf("%w: getCertDone", credits.ErrGetterFailed)
		}
	}()
	return v.certDoneLocked(t, key)
}

// certDoneLocked is CertDone; the caller holds the world's lock, and a refusal of the contract panics.
func (v *contractView) certDoneLocked(t cert.Type, key string) (contracts.CertDone, error) {
	m := v.w.models[v.t]
	if own, has := m.(interface {
		ownCertDone(cert.Type, string) string
	}); has {
		return certDoneAnswer(own.ownCertDone(t, key))
	}
	s, ok := m.core().certDone(t, key)
	if !ok {
		s = m.certDone(&callCtx{w: v.w, now: max(v.w.headTimeMs(), m.core().lastTime)}, t, key)
	}
	return certDoneAnswer(s)
}

// CertsDone implements contracts.Common: getCertsDone, one reading of one contract for all the keys. Token, Mint,
// Custody and Exchange have it, Exchange not for BandDay.
func (v *contractView) CertsDone(ctx context.Context, t cert.Type, keys []string) (out []contracts.CertDone,
	err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case v.t != cert.TargetToken && v.t != cert.TargetMint && v.t != cert.TargetCustody && v.t != cert.TargetExchange:
		return nil, fmt.Errorf("sim: %s has no getCertsDone", v.t)
	case v.t == cert.TargetExchange && t == cert.BandDay:
		return nil, fmt.Errorf("%w: getCertsDone of BandDay", credits.ErrGetterFailed)
	case len(keys) < 1 || len(keys) > contracts.MaxKeys:
		return nil, fmt.Errorf("sim: %d keys asked", len(keys))
	}
	defer v.lock()()
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(revert); !ok {
				panic(p)
			}
			out, err = nil, fmt.Errorf("%w: getCertsDone", credits.ErrGetterFailed)
		}
	}()
	for _, k := range keys {
		if k == "" || strings.ContainsAny(k, ",\n") {
			return nil, fmt.Errorf("sim: certificate key %q", k)
		}
		d, err := v.certDoneLocked(t, k)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// CopySet implements contracts.Common.
func (v *contractView) CopySet(_ context.Context, nonce int64) (contracts.CopySet, error) {
	defer v.lock()()
	b := v.w.models[v.t].core()
	if !b.linked || nonce != -1 && nonce != int64(b.copy.nonce) {
		return contracts.CopySet{}, nil
	}
	return b.copy.set(), nil
}

// Genesis implements contracts.Common.
func (v *contractView) Genesis(context.Context) ([32]byte, bool, error) {
	defer v.lock()()
	b := v.w.models[v.t].core()
	return b.genesis.hash, b.linked, nil
}

// Snapshot implements contracts.Common.
func (v *contractView) Snapshot(context.Context) ([]contracts.Snapshot, error) {
	defer v.lock()()
	var out []contracts.Snapshot
	for _, s := range v.w.models[v.t].core().snaps {
		out = append(out, contracts.Snapshot{Period: s.Period, Words: append([][32]byte(nil), s.Words...)})
	}
	return out, nil
}

// Params implements contracts.Common.
func (v *contractView) Params(context.Context) (map[string]string, error) {
	defer v.lock()()
	return v.w.models[v.t].params(), nil
}

// Time implements contracts.Common.
func (v *contractView) Time(context.Context) (int64, error) {
	defer v.lock()()
	return v.w.headTimeMs(), nil
}

// StateRaw implements contracts.Common.
func (v *contractView) StateRaw(context.Context) (string, error) {
	defer v.lock()()
	return v.w.models[v.t].state(), nil
}

// Channels implements contracts.Common.
func (v *contractView) Channels(context.Context) ([]contracts.ChannelEnd, error) {
	defer v.lock()()
	var out []contracts.ChannelEnd
	for _, e := range v.w.models[v.t].core().ends {
		out = append(out, e.end())
	}
	return out, nil
}

// timed counts a paid read of a timed getter (Decision 31); essential reads go on above the budget.
func (v *contractView) timed(method string, essential bool) error {
	day := v.w.headTimeMs() / dayMs
	k := dayKey{v.i, day}
	if v.w.cs[v.me()] < maxFee {
		v.w.lastRefusal = "balance: below the max fee"
		return refusal()
	}
	if !essential { // an essential read has a count of its own
		if v.w.timedDay[k] >= v.w.timedBudget {
			return fmt.Errorf("%w: %s not read", contracts.ErrTimedBudget, method)
		}
		v.w.timedDay[k]++
	}
	v.w.timed[v.i]++
	v.w.cs[v.me()] -= callFee
	v.w.record(v.t, v.me(), txInfo{method: method}, true, callFee)
	return nil
}

// Read is a plain getter as a node's own executor serves it: a timed getter fails (status 0, no value) and nothing
// is paid. Only getState is answered.
func (w *World) Read(i int, t cert.Target, method string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, m := range contracts.TimedGetters[t] {
		if m == method {
			return "", fmt.Errorf("%w: Credits Node error: Failure: ", credits.ErrGetterFailed)
		}
	}
	if method == "getState" && w.models[t] != nil {
		return w.models[t].state(), nil
	}
	return "", fmt.Errorf("sim: plain getter %s of %s is not modelled, use the adapter", method, t)
}

// id is a long parameter.
func longArg(v uint64) (*general.Variant, error) {
	if v > math.MaxInt64 {
		return nil, fmt.Errorf("sim: id %d above the range of a long", v)
	}
	return credits.VLong(int64(v)), nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func bar(v ...any) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = fmt.Sprint(x)
	}
	return strings.Join(s, "|")
}

var errListSize = errors.New("sim: a list getter gives 1 to 100 records")

func base58Word(s string) ([32]byte, bool) {
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 || base58.Encode(b) != s {
		return [32]byte{}, false
	}
	return [32]byte(b), true
}

var errNotMint = errors.New("sim: not a Mint certificate")

func hexWord(w [32]byte) string { return fmt.Sprintf("0x%x", w[:]) }

var errBandKey = errors.New("sim: not a BandDay key")
