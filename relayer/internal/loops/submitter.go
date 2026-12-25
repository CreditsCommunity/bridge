package loops

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
)

// The relayer's POL account: it sends every signed vault update that reached its signatures (spec 7.6), the gas is
// refunded by the vault's gas pool, and it keeps what a pause needs ready.

const (
	// AlarmPolLow is a submitter below min_submitter_pol.
	AlarmPolLow = "pol-low"
	// AlarmPauseFunds is a pause that needs the full gas and finds the submitter short of POL: critical.
	AlarmPauseFunds = "pause-submitter-funds"
	// AlarmPauseStateOld is a submitter that for long could not read what a pause applies: past 7 days, or with no
	// reading, a pause takes the full gas. Critical from 5 days, or with no reading after the first hour.
	AlarmPauseStateOld = "pause-state-old"
	// AlarmPauseBlind is a pause that is wanted while no finalized block is read, so that none can be signed or
	// sent: a Polygon source does not answer. Critical (review G5 M-5).
	AlarmPauseBlind = "pause-polygon-missing"
	// AlarmUpdateStale is an approved vault action or a signed update that the vault has not applied for an hour
	// (review G5 M-9).
	AlarmUpdateStale = "vault-update-stale"
)

const (
	submitJitter = 2 * time.Minute
	submitAgain  = 5 * time.Minute
	// submitTries bounds the messages of one nonce tried in a step; refusedFor is how long a refused one rests.
	submitTries = 3
	refusedFor  = 10 * time.Minute
	// staleAfter is how long an update may wait before it is alarmed.
	staleAfter = time.Hour
	// estimated cost of an update, to tell an account that cannot pay it: gas units at estimatePrice.
	estimateGas, estimateSetGas = 500_000, 1_500_000
	estimatePriceGwei           = 100
	// pauseLife is how long a signed pause may be applied (the vault takes at most an hour).
	pauseLife = 1800
	pauseWait = 7 * 24 * 3600
	// the ages of the last reading of the pause state that are alarmed
	pauseStateOld, pauseStateCritical, pauseStateGrace = 24 * time.Hour, 5 * 24 * time.Hour, time.Hour
)

// SubmitterStep keeps the pause path ready and submits, after a random 0-120 s, each vault update whose signatures
// reached what the vault asks and that the vault has not applied. What it does for a pause needs no Refresh: run it
// after a failed one too.
func SubmitterStep(ctx context.Context, e *Env) error {
	if e.Submitter == nil {
		return nil
	}
	balance, balanceErr := e.pausePrepare(ctx)
	if e.Vault == nil || e.Finalized == nil {
		return balanceErr
	}
	e.pokeMatured(ctx)
	var errs []error
	if balanceErr != nil {
		errs = append(errs, balanceErr)
	} else if min, ok := polWei(e.Cfg.Polygon.MinSubmitterPOL); ok && balance.Cmp(min) < 0 {
		e.alarm(AlarmPolLow, "address", e.Submitter.Address(), "wei", balance)
	}
	// the peers that did not answer are asked once a step, not once a kind; and each step starts at the next kind, so
	// that a slow one does not starve those after it
	down := map[string]bool{}
	from := e.submitFrom % len(updateKinds)
	e.submitFrom = from + 1
	waiting := false
	for i := range updateKinds {
		kind := updateKinds[(from+i)%len(updateKinds)]
		ready, err := e.submitUpdate(ctx, kind, balance, down)
		waiting = waiting || ready
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: submit %s: %w", kind, err))
		}
	}
	// no queue payment is sent while a signed update waits (queuepay.go)
	var since int64
	if waiting {
		since = e.Clock.Now().UnixMilli()
	}
	if err := e.saveReport(updateReport, since); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// polWei reads a decimal POL amount.
func polWei(s string) (*big.Int, bool) {
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return nil, false
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
	return new(big.Int).Quo(r.Num(), r.Denom()), true
}

// pausePrepare looks after what a pause needs, with the submitter and the clock alone: it refreshes what is known of the
// vault's pending changes, alarms an old reading of it, and, while a pause would take the full limit, a balance that
// cannot pay one. Nothing here holds a pause back. balance is nil when it could not be read.
func (e *Env) pausePrepare(ctx context.Context) (balance *big.Int, err error) {
	full := false
	if p, ok := e.Submitter.(evm.PauseSubmitter); ok {
		var stateErr error
		if full, stateErr = p.RefreshPauseState(ctx); stateErr != nil {
			e.log().Warn("submitter: pause state", "error", stateErr)
		}
	}
	e.pauseStateAge()
	if balance, err = e.Submitter.Balance(ctx); err != nil {
		return nil, e.evmError(err)
	}
	if need := evm.MaxCost("pause"); full && balance.Cmp(need) < 0 {
		e.alarm(AlarmPauseFunds, "critical", true, "address", e.Submitter.Address(), "wei", balance,
			"add", new(big.Int).Sub(need, balance))
	}
	return balance, nil
}

// pokeMatured has a matured pending change applied, so that a pause stays cheap.
func (e *Env) pokeMatured(ctx context.Context) {
	if p, ok := e.Submitter.(evm.Poker); ok {
		if _, err := p.PokeMatured(ctx); err != nil {
			e.log().Warn("submitter: pokePending", "error", err)
		}
	}
}

// pauseStateAge alarms a reading of the pause state that is old, so that the operator has time to fix the sources or
// add funds.
func (e *Env) pauseStateAge() {
	r, ok := e.Submitter.(evm.PauseReading)
	if !ok {
		return
	}
	now := e.Clock.Now()
	if e.pauseSince.IsZero() {
		e.pauseSince = now
	}
	at := r.PauseStateTime()
	if at == 0 {
		if now.Sub(e.pauseSince) >= pauseStateGrace {
			e.alarm(AlarmPauseStateOld, "critical", true, "readAt", at)
		}
		return
	}
	switch age := now.Sub(time.Unix(int64(at), 0)); {
	case age >= pauseStateCritical:
		e.alarm(AlarmPauseStateOld, "critical", true, "readAt", at)
	case age >= pauseStateOld:
		e.alarm(AlarmPauseStateOld, "readAt", at)
	}
}

// signatures are those to send of the signatures over a message, nil when they do not reach what the vault asks. A
// signature more never makes a ready update unready.
type signatures func(eip712.Message, map[common.Address][65]byte) [][65]byte

// ready reads the signatures kind needs of the set: members. The founder rules are the vault's own where they are
// readable; its simulation refuses the rest at no cost.
func (e *Env) ready(ctx context.Context, kind string, set []common.Address) (signatures, error) {
	block := e.Finalized.Number.Uint64()
	all := func(_ eip712.Message, sigs map[common.Address][65]byte) [][65]byte { return sortedSigs(sigs) }
	atLeast := func(n int) signatures {
		return func(m eip712.Message, sigs map[common.Address][65]byte) [][65]byte {
			if len(sigs) < n {
				return nil
			}
			return all(m, sigs)
		}
	}
	majority := len(set)/2 + 1
	if kind == vaultSignerSet {
		return atLeast(majority), nil
	}
	t, u, err := e.Vault.Thresholds(ctx, block)
	if err != nil {
		return nil, e.evmError(err)
	}
	switch kind {
	case "unpause":
		return atLeast(u), nil
	case "founderremoval", "founderremovalcancel", "whitelist":
	default:
		return atLeast(t), nil
	}
	founders, err := e.Vault.Founders(ctx, block)
	if err != nil {
		return nil, e.evmError(err)
	}
	foundersNeeded := foundersIn(founders, set)/2 + 1
	return func(m eip712.Message, sigs map[common.Address][65]byte) [][65]byte {
		signed := 0
		for a := range sigs {
			if slices.Contains(founders, a) {
				signed++
			}
		}
		switch m := m.(type) {
		case eip712.FounderRemoval:
			// the founder's own signature removes at once, and only when it is sent alone
			if sig, self := sigs[m.Founder]; self {
				return [][65]byte{sig}
			}
			return atLeast(t)(m, sigs)
		case eip712.FounderRemovalCancel:
			if signed >= foundersNeeded {
				return all(m, sigs)
			}
			return nil
		}
		// the founders' majority, or in fallback mode that of the set
		if signed >= foundersNeeded || len(sigs) >= majority {
			return all(m, sigs)
		}
		return nil
	}, nil
}

// due reports whether kind can still be applied by the vault.
func (e *Env) due(ctx context.Context, kind string) (bool, error) {
	block := e.Finalized.Number.Uint64()
	switch kind {
	case "unpause":
		paused, _, err := e.Vault.Paused(ctx, block)
		if err != nil {
			return false, e.evmError(err)
		}
		return paused, nil
	case "block", "migration":
		v, err := e.Vault.Values(ctx, block)
		if err != nil {
			return false, e.evmError(err)
		}
		return v.WithdrawOnly == (kind == "migration"), nil
	}
	return true, nil
}

func (e *Env) submitUpdate(ctx context.Context, kind string, balance *big.Int,
	down map[string]bool) (waiting bool, err error) {
	if ok, err := e.due(ctx, kind); !ok || err != nil {
		return false, err
	}
	nonce, err := e.nextNonce(ctx, kind)
	if err != nil {
		return waiting, err
	}
	_, set, err := e.Vault.Signers(ctx, e.Finalized.Number.Uint64())
	if err != nil {
		return waiting, e.evmError(err)
	}
	members := map[common.Address]bool{}
	for _, a := range set {
		members[a] = true
	}
	signed, err := e.ready(ctx, kind, set)
	if err != nil {
		return waiting, err
	}
	found, err := e.updates(ctx, kind, nonce, members, down)
	if err != nil {
		return waiting, err
	}
	if len(found) > 0 {
		var since int64
		stale := "stale/" + kind + "-" + strconv.FormatUint(nonce, 10)
		if err := e.loadReport(stale, &since); err != nil {
			return waiting, err
		}
		switch now := e.Clock.Now().UnixMilli(); {
		case since == 0:
			if err := e.saveReport(stale, now); err != nil {
				return waiting, err
			}
		case now-since > staleAfter.Milliseconds():
			e.alarm(AlarmUpdateStale, "kind", kind, "nonce", nonce)
		}
	}
	var ready [][32]byte
	send := map[[32]byte][][65]byte{}
	for hash, c := range found {
		if sigs := signed(c.message, c.sigs); sigs != nil {
			ready, send[hash] = append(ready, hash), sigs
		}
	}
	if len(ready) == 0 {
		return waiting, nil
	}
	// the most signed first: a member can publish another message, so each is tried in turn
	slices.SortFunc(ready, func(a, b [32]byte) int {
		return cmp.Or(cmp.Compare(len(found[b].sigs), len(found[a].sigs)), bytes.Compare(a[:], b[:]))
	})
	name := "submit/" + kind + "-" + strconv.FormatUint(nonce, 10)
	now := e.Clock.Now().UnixMilli()
	refused := map[string]int64{}
	if err := e.loadReport(name+"/refused", &refused); err != nil {
		return false, err
	}
	// one the vault has refused does not hold the queue payments back
	waiting = slices.ContainsFunc(ready, func(h [32]byte) bool { return refused[hex.EncodeToString(h[:])] == 0 })
	var at int64
	if err := e.loadReport(name, &at); err != nil {
		return waiting, err
	}
	if at == 0 {
		at = now + 1 + e.Rand.Int63n(submitJitter.Milliseconds())
		return waiting, e.saveReport(name, at)
	}
	if now < at {
		return waiting, nil
	}
	gas := int64(estimateGas)
	if kind == vaultSignerSet {
		gas = estimateSetGas
	}
	cost := new(big.Int).Mul(big.NewInt(gas*estimatePriceGwei), big.NewInt(1_000_000_000))
	if balance == nil || balance.Cmp(cost) < 0 {
		return waiting, nil
	}
	if err := e.saveReport(name, now+submitAgain.Milliseconds()); err != nil {
		return waiting, err
	}
	tries := 0
	for _, hash := range ready {
		key := hex.EncodeToString(hash[:])
		if tries == submitTries || now < refused[key] {
			continue
		}
		tries++
		c := found[hash]
		_, err = e.Submitter.Submit(ctx, evm.SignedUpdate{Kind: kind, Message: c.message, Sigs: send[hash]})
		switch {
		case errors.Is(err, evm.ErrSendUnknown), errors.Is(err, evm.ErrPauseFirst):
			e.log().Warn("submitter", "kind", kind, "nonce", nonce, "error", err)
			return waiting, nil
		case errors.Is(err, evm.ErrReverted):
			e.log().Warn("submitter: the vault refuses", "kind", kind, "nonce", nonce, "error", err)
			refused[key] = now + refusedFor.Milliseconds()
			if err := e.saveReport(name+"/refused", refused); err != nil {
				return waiting, err
			}
		default:
			return waiting, err
		}
	}
	return waiting, nil
}

// ---- pause -----------------------------------------------------------------------------------

// PauseStep is the pause wiring for the watchdog (Task 26): call it every cycle, with wanted while a reason to pause
// stands. It signs one pause at a time, only when the vault's agreed state allows this relayer one (not paused, or a
// second pauser; cooldown and ban over; nonce pauseNonces + 1), and offers the same signed message every cycle until
// the vault shows it. The balance never holds a pause back and nothing is simulated. The effect is read from the vault,
// never from a transaction hash.
//
// nil says that the pause was signed and sent and that a source accepted it. Otherwise: ErrPauseNotSigned with why;
// evm.ErrSendUnknown, with the hashes if the submitter has them; ErrPauseUnderWay; or what the send failed with.
func PauseStep(ctx context.Context, e *Env, wanted bool) error {
	if !wanted {
		return nil
	}
	p, err := preparePause(ctx, e, false)
	switch {
	case errors.Is(err, ErrPauseNotSigned):
		return err
	case err != nil:
		return fmt.Errorf("%w: %w", ErrPauseNotSigned, err)
	}
	return e.sendPause(ctx, p)()
}

// ErrPauseNotSigned is a pause of the vault of which nothing was signed or sent. It says why. For the watchdog and
// Repause a rule that leaves nothing to sign is no failure.
var ErrPauseNotSigned = errors.New("loops: pause: nothing signed or sent")

func notSigned(why string) error { return fmt.Errorf("%w: %s", ErrPauseNotSigned, why) }

// preparePause reads whether the vault would take a pause of this relayer now and signs and records it;
// ErrPauseNotSigned when there is none to send. For a critical failure a read of the vault's state that does not answer means "go ahead";
// only the finalized block and the nonce, without which there is nothing to sign, do not.
func preparePause(ctx context.Context, e *Env, critical bool) (*signedPause, error) {
	if e.Submitter == nil || e.Vault == nil || e.pauser() == nil {
		return nil, notSigned("no vault, submitter or signer is configured")
	}
	if e.Finalized == nil {
		e.alarm(AlarmPauseBlind, "critical", true)
		return nil, notSigned("there is no finalized Polygon block")
	}
	block, now := e.Finalized.Number.Uint64(), e.Finalized.Time
	signer := e.Self.Signer
	// read beside the state, so that a slow source's answer is not waited for twice
	var used uint64
	var nonceErr error
	read := make(chan struct{})
	vault := e.Vault
	go func() {
		defer close(read)
		defer func() {
			if p := recover(); p != nil {
				nonceErr = fmt.Errorf("loops: pause: reading the nonce panicked: %v", p)
			}
		}()
		used, nonceErr = vault.PauseNonce(ctx, signer, block)
	}()
	look, done := ctx, context.CancelFunc(func() {})
	if critical {
		look, done = e.bound(ctx, pauseStateLook)
	}
	why, err := e.mayPause(look, block, now, critical)
	done()
	<-read
	switch {
	case err != nil:
		return nil, err
	case why != "":
		return nil, notSigned(why)
	}
	if nonceErr != nil {
		e.alarm(AlarmPauseBlind, "critical", true)
		return nil, e.evmError(nonceErr)
	}
	if e.pausedInWeek(signer, used, now) {
		return nil, notSigned("one pause in 7 days")
	}
	nonce := used + 1
	hash, deadline, sig, found, err := e.Store.PauseSig(signer, nonce)
	if err != nil {
		return nil, fmt.Errorf("loops: %w", err)
	}
	if found && now <= deadline && e.pauseMined(ctx, signer, nonce, hash) {
		return nil, notSigned("this pause is mined and waits for its block to be final")
	}
	if !found || now > deadline {
		m := eip712.Pause{Nonce: nonce, Deadline: now + pauseLife}
		var digest [32]byte
		if hash, digest, err = e.hashMessage(m); err != nil {
			return nil, err
		}
		if sig, err = e.pauser().SignDigest(digest); err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		deadline = m.Deadline
		if err := e.Store.RecordPauseSig(signer, nonce, deadline, hash, sig, now); err != nil {
			return nil, fmt.Errorf("loops: pause %d: %w", nonce, err)
		}
	}
	m := eip712.Pause{Nonce: nonce, Deadline: deadline}
	if h, _, err := e.hashMessage(m); err != nil || h != hash {
		return nil, errors.Join(errors.New("loops: the recorded pause is not of its hash"), err)
	}
	return &signedPause{nonce: nonce, update: evm.SignedUpdate{Kind: "pause", Message: m, Sigs: [][65]byte{sig}},
		submitter: e.Submitter}, nil
}

// pausedInWeek says, from the store alone, that the vault's 7 days since this relayer's last pause are not over: used
// is the nonce of that pause. It holds where the vault's state could not be read in time.
func (e *Env) pausedInWeek(signer common.Address, used, now uint64) bool {
	if used == 0 {
		return false
	}
	_, deadline, _, ok, err := e.Store.PauseSig(signer, used)
	// it was applied after it was signed, which is at most maxPauseLife before its deadline
	return err == nil && ok && now+maxPauseLife < deadline+pauseWait
}

const (
	// minedReport is the pause last seen applied in a block not final yet, and when it was first seen.
	minedReport = "pause/mined"
	// minedWait is how long such a pause is not sent again.
	minedWait = 5 * time.Minute
)

type minedPause struct {
	Hash common.Hash `json:"hash"`
	Ms   int64       `json:"ms"`
}

// pauseMined says whether the latest block shows the recorded pause of hash as applied: it is not sent again while it
// waits to be final, at most minedWait. What cannot be read holds nothing back.
func (e *Env) pauseMined(ctx context.Context, signer common.Address, nonce uint64, hash [32]byte) bool {
	latest, ok := e.Vault.(interface {
		PauseNonceLatest(ctx context.Context, signer common.Address) (uint64, error)
	})
	if !ok {
		return false
	}
	now := e.Clock.Now().UnixMilli()
	var seen minedPause
	if err := e.loadReport(minedReport, &seen); err != nil {
		e.log().Warn("pause: the mined one", "error", err)
		return false
	}
	known := seen.Hash == hash
	if known && now-seen.Ms > minedWait.Milliseconds() {
		return false
	}
	look, done := e.bound(ctx, pauseStateLook)
	defer done()
	if used, err := latest.PauseNonceLatest(look, signer); err != nil || used < nonce {
		return false
	}
	if !known {
		if err := e.saveReport(minedReport, minedPause{hash, now}); err != nil {
			e.log().Warn("pause: the mined one", "error", err)
			return false
		}
	}
	return true
}

// signedPause is a recorded pause to send, and what became of the send.
type signedPause struct {
	nonce     uint64
	update    evm.SignedUpdate
	submitter evm.Submitter

	lanes []evm.PauseLane
	err   error
}

// send hands the pause to the submitter. It touches nothing of an Env, so that it can run beside Token's pause.
func (p *signedPause) send(ctx context.Context) {
	defer func() {
		if x := recover(); x != nil {
			p.err = fmt.Errorf("%w: the send panicked: %v", evm.ErrSendUnknown, x)
		}
	}()
	if s, ok := p.submitter.(evm.PauseSubmitter); ok {
		p.lanes, _, p.err = s.SubmitPause(ctx, p.update)
		return
	}
	_, p.err = p.submitter.Submit(ctx, p.update)
}

// minPauseSend is the least time a send of the pause has.
const minPauseSend = time.Minute

// sendTime is how long a send of the pause has: all that a lane of the submitter can take.
func sendTime(s evm.Submitter) time.Duration {
	if t, ok := s.(interface{ PauseSendTime() time.Duration }); ok {
		return max(t.PauseSendTime(), minPauseSend)
	}
	return minPauseSend
}

// ErrPauseUnderWay is a pause of the vault not sent because another send of one is under way. For the watchdog and
// Repause that is as good as sent; a caller that reports to someone waits for it (PauseSends.Wait).
var ErrPauseUnderWay = errors.New("loops: pause: another send of the vault's pause is under way")

// PauseSends keeps the sends of the vault's pause to one at a time, shared by the Envs of a relayer.
type PauseSends struct {
	mu   sync.Mutex
	last *pauseSend // the newest one started
}

type pauseSend struct {
	over chan struct{}
	err  error // the submitter's, once over is closed
}

// start is a new send, false while the last one is not over.
func (s *PauseSends) start() (*pauseSend, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil {
		select {
		case <-s.last.over:
		default:
			return nil, false
		}
	}
	s.last = &pauseSend{over: make(chan struct{})}
	return s.last, true
}

// Wait waits for the send under way: over is false if ctx ended first, else err is what the submitter answered to the
// newest send, nil for one it took and for none ever started.
func (s *PauseSends) Wait(ctx context.Context) (over bool, err error) {
	s.mu.Lock()
	last := s.last
	s.mu.Unlock()
	if last == nil {
		return true, nil
	}
	select {
	case <-last.over:
		return true, last.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// sendPause starts the send of p, with a time of its own, on its own goroutine; wait, which the caller runs on its
// goroutine, returns when it is over and applies what came of it. Nothing is started for a nil p, nor while another
// send runs, which wait answers with ErrPauseUnderWay.
func (e *Env) sendPause(ctx context.Context, p *signedPause) (wait func() error) {
	nothing := func() error { return nil }
	if p == nil {
		return nothing
	}
	if e.Sends == nil {
		e.Sends = &PauseSends{}
	}
	run, ok := e.Sends.start()
	if !ok {
		e.log().Warn("pause: a send of the vault's pause is under way: no second one", "nonce", p.nonce)
		return func() error { return ErrPauseUnderWay }
	}
	own, done := e.OwnTime(ctx, sendTime(p.submitter))
	go func() {
		defer close(run.over)
		defer done()
		p.send(own)
		run.err = p.err
	}()
	return func() error {
		<-run.over
		return e.appliedPause(p)
	}
}

// appliedPause raises what the send of p showed.
func (e *Env) appliedPause(p *signedPause) error {
	if slices.ContainsFunc(p.lanes, func(l evm.PauseLane) bool { return l.ShortOfFunds }) {
		e.alarm(AlarmPauseFunds, "critical", true, "address", p.submitter.Address(), "wei", evm.MaxCost("pause"))
	}
	if errors.Is(p.err, evm.ErrSendUnknown) {
		e.log().Warn("pause", "nonce", p.nonce, "error", p.err)
	}
	if p.err != nil {
		return fmt.Errorf("loops: pause %d: %w", p.nonce, p.err)
	}
	return nil
}

// mayPause reads whether the vault would take a pause of this relayer now: why is empty if it would, else why not.
// With goAhead, a read that fails holds nothing back.
func (e *Env) mayPause(ctx context.Context, block, now uint64, goAhead bool) (why string, err error) {
	var failed error
	// unread says whether the answer of a read is to be left aside
	unread := func(err error) bool {
		if err == nil {
			return false
		}
		err = e.evmError(err)
		if !goAhead {
			failed = err
		} else {
			e.log().Warn("pause: the vault's state is not read: a critical pause goes ahead", "error", err)
		}
		return true
	}
	_, set, err := e.Vault.Signers(ctx, block)
	if unread(err) {
		if failed != nil {
			return "", failed
		}
	} else if !slices.Contains(set, e.Self.Signer) {
		return "this signer is not in the vault's set", nil
	}
	last, err := e.Vault.LastPauseByNodeWallet(ctx, e.Self.NodeWallet, block)
	if unread(err) {
		last = 0
		if failed != nil {
			return "", failed
		}
	}
	banned, err := e.Vault.PauseBannedUntil(ctx, e.Self.NodeWallet, block)
	if unread(err) {
		banned = 0
		if failed != nil {
			return "", failed
		}
	}
	switch {
	case last != 0 && now < last+pauseWait:
		return "one pause in 7 days", nil
	case now < banned:
		return "this node wallet is banned from pausing", nil
	}
	paused, full, err := e.Vault.Paused(ctx, block)
	if unread(err) {
		return "", failed
	}
	if !paused {
		return "", nil
	}
	// paused in full: one more signature would only move the expiry by the minutes passed and spend this relayer's pause
	if full {
		return "the vault is paused in full already", nil
	}
	pausers, err := e.Vault.EpisodePausers(ctx, block)
	if unread(err) {
		return "", failed
	}
	if slices.Contains(pausers, e.Self.NodeWallet) {
		return "this node wallet has paused in this episode already", nil
	}
	return "", nil
}

// ---- sent log --------------------------------------------------------------------------------

// sentLog keeps the submitter's transactions in the store, so that a restart knows what is pending.
type sentLog struct{ e StoreAPI }

const (
	sentIndex = "sentlog"
	pauseKept = "submitter/pauseState"
)

// NewSentLog is the evm.SentLog, and the evm.PauseStateStore, of the relayer's store.
func NewSentLog(s StoreAPI) evm.SentLog { return sentLog{s} }

func (l sentLog) env() *Env { return &Env{Store: l.e} }

func sentName(nonce uint64) string { return sentIndex + "/" + strconv.FormatUint(nonce, 10) }

func (l sentLog) nonces() (n []uint64, err error) {
	err = l.env().loadReport(sentIndex, &n)
	return n, err
}

func (l sentLog) Load() ([]evm.SentTx, error) {
	nonces, err := l.nonces()
	if err != nil {
		return nil, err
	}
	out := make([]evm.SentTx, 0, len(nonces))
	for _, n := range nonces {
		var t evm.SentTx
		if err := l.env().loadReport(sentName(n), &t); err != nil {
			return nil, err
		}
		if t.Tx == nil || t.Nonce != n {
			return nil, fmt.Errorf("loops: sent log: no record of nonce %d", n)
		}
		out = append(out, t)
	}
	return out, nil
}

// Save writes the record before the index, so that an index entry always has one.
func (l sentLog) Save(t evm.SentTx) error {
	if err := l.env().saveReport(sentName(t.Nonce), t); err != nil {
		return err
	}
	nonces, err := l.nonces()
	if err != nil {
		return err
	}
	if slices.Contains(nonces, t.Nonce) {
		return nil
	}
	nonces = append(nonces, t.Nonce)
	slices.Sort(nonces)
	return l.env().saveReport(sentIndex, nonces)
}

func (l sentLog) Delete(nonce uint64) error {
	nonces, err := l.nonces()
	if err != nil {
		return err
	}
	nonces = slices.DeleteFunc(nonces, func(n uint64) bool { return n == nonce })
	if err := l.env().saveReport(sentIndex, nonces); err != nil {
		return err
	}
	if err := l.e.DeleteReport(sentName(nonce)); err != nil {
		return fmt.Errorf("loops: sent log: %w", err)
	}
	return nil
}

func (l sentLog) LoadPauseState() (block, whitelistAt uint64, ok bool, err error) {
	var v struct{ Block, WhitelistAt uint64 }
	err = l.env().loadReport(pauseKept, &v)
	return v.Block, v.WhitelistAt, v.Block != 0, err
}

func (l sentLog) SavePauseState(block, whitelistAt uint64) error {
	return l.env().saveReport(pauseKept, struct{ Block, WhitelistAt uint64 }{block, whitelistAt})
}
