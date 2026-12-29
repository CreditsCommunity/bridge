package loops

// The pause a failure of the watchdog triggers (spec 7.5, 3.3 items 32 and 33): Token's pause and the vault's Pause
// signature. Custody and Bonds have none. Both count one pause per node wallet in 7 days.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	pauseCooldown = 7 * 24 * time.Hour
	// pauseRetry is how long a Token pause without a sure outcome is not sent again.
	pauseRetry = 10 * time.Minute
	// renewWithin is how long before the full level ends it is renewed.
	renewWithin = time.Hour
	// curTokenTry is when this relayer last sent a pause of Token, whatever came of it; curTokenDone when it last
	// knows that one of its own succeeded (node time).
	curTokenTry  = "tryPause.token"
	curTokenDone = "lastPause.token"
	// curTokenWall is curTokenTry by the process clock, for the retry alone when the node's time is not known.
	curTokenWall = "tryPause.wall"
	// maxPauseLife is the longest deadline the vault takes.
	maxPauseLife = 3600
	// pauseScanPages bounds the reading of Token's history for this wallet's own pause.
	pauseScanPages = 50
)

// The limits of the reads before a pause (Env.Limit keeps their time).
const (
	// pauseLook is for this wallet's own pause in Token's history, before a critical pause and the plan of `ctl pause`.
	pauseLook = 2 * time.Second
	// pauseStateWait is how long a critical pause waits for Token's state, a paid read that takes a block or more;
	// pauseReadEnd is when that read is given up.
	pauseStateWait = 10 * time.Second
	pauseReadEnd   = time.Minute
)

// Each pause, and the read of the admitted versions, has its own time, so that neither the checks before them nor
// the other one keeps it back (review G7 I-1).
const (
	// vaultPauseTime bounds the reads and the signature of the vault's pause, which go first: a hanging Polygon RPC
	// holds Token's pause that long. The send has the submitter's time (sendTime).
	vaultPauseTime = 15 * time.Second
	// vaultAgainTime is what those reads and the signature have when they are done once more, after Token's pause, for
	// having been cut by vaultPauseTime (re-review G7 N-1).
	vaultAgainTime = time.Minute
	// pauseStateLook is how long a critical pause of the vault waits for the reads that could say not to sign it.
	pauseStateLook = 5 * time.Second
	// tokenPauseTime is as much as the parts of Token's pause need: the turn, its state (pauseReadEnd), the last
	// inner id and the call, each up to the socket's 30 s.
	tokenPauseTime = 2 * time.Minute
	// admittedLook bounds the alarm-only read of the versions Registry admits.
	admittedLook = 5 * time.Second
)

// OwnTime is a context of d that does not end with ctx's time: it ends with a stop of the relayer, which is the end of
// e.Run or a cancellation of ctx.
func (e *Env) OwnTime(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	own, end := context.WithCancel(context.WithoutCancel(ctx))
	follow := func(c context.Context) (release func() bool) {
		if c == nil {
			return func() bool { return false }
		}
		over := func() {
			if errors.Is(c.Err(), context.Canceled) {
				end()
			}
		}
		if c.Err() != nil {
			over() // at once, not when AfterFunc gets to it
		}
		return context.AfterFunc(c, over)
	}
	step, run := follow(ctx), follow(e.Run)
	bounded, done := e.bound(own, d)
	return bounded, func() {
		done()
		step()
		run()
		end()
	}
}

// pauseSubject keeps Token's pause to one inner id while an earlier one may still land.
const pauseSubject = "token pause"

// MayUnpauseToken says whether this relayer may approve an unpause of Token, from what the last watchdog run read.
func MayUnpauseToken(e *Env) (bool, string) {
	g := e.guard
	switch {
	case g.shortfallRead && g.shortfall:
		return false, "shortfalls"
	case g.mismatchRead && g.mismatch:
		return false, "mint-mismatch"
	case !g.shortfallRead || !g.mismatchRead && e.Ten.Mint != nil:
		return false, "unknown: the watchdog has not read Token and Mint"
	}
	return true, ""
}

// PauseFor pauses Token and the vault for the failures f. A failure that is not critical pauses only what is not
// paused; a critical one also makes a pause another relayer started a full one.
func PauseFor(ctx context.Context, e *Env, f []Failure) error {
	return e.pauseFor(ctx, f, e.nodeNow())
}

// pauseFor is PauseFor at the node's time now, 0 when the caller has none.
func (e *Env) pauseFor(ctx context.Context, f []Failure, now int64) error {
	if len(f) == 0 {
		return nil
	}
	critical := slices.ContainsFunc(f, func(x Failure) bool { return x.Critical })
	check := f[0].Check
	for _, x := range f {
		if x.Critical {
			check = x.Check
			break
		}
	}
	mismatch := slices.ContainsFunc(f, func(x Failure) bool { return x.Check == "mint-mismatch" })
	e.pauseWhy = "watchdog:" + check
	// the vault first: it holds the USDC and its pause does not need the Credits node
	// its signature has a short time; its send goes on beside Token's pause
	finish := e.vaultBeside(ctx, func(own context.Context) (*signedPause, error) { return e.pauseVault(own, critical) })
	errToken := e.pauseTokenInTime(ctx, "watchdog:"+check, critical, mismatch, now)
	_, err := finish()
	return errors.Join(errToken, benign(err))
}

// vaultBeside runs sign, the reads and the signature of the vault's pause, in their short time and starts the send.
// finish, which the caller runs after Token's pause, does sign once more with a longer time if the short one cut it,
// waits for the send and says what came of it: signing is true when err is of sign and nothing was sent.
func (e *Env) vaultBeside(ctx context.Context,
	sign func(context.Context) (*signedPause, error)) (finish func() (signing bool, err error)) {
	try := func(d time.Duration) (wait func() error, cut bool, err error) {
		own, done := e.OwnTime(ctx, d)
		defer done()
		p, err := sign(own)
		// a rule that leaves nothing to sign is an answer, not a cut
		cut = err != nil && own.Err() != nil && !errors.Is(err, ErrPauseNotSigned)
		return e.sendSaying(ctx, p), cut, err
	}
	wait, cut, err := try(vaultPauseTime)
	return func() (bool, error) {
		if cut {
			e.log().Warn("pause: the vault's pause was not signed in its time: once more", "error", err)
			wait, _, err = try(vaultAgainTime)
		}
		if err != nil {
			return true, err
		}
		return false, wait()
	}
}

// StartPause is PauseStep for a caller that pauses Token too: it signs the vault's pause and starts its send at once,
// in a time of their own, and wait, to be run after Token's pause, says what came of it, as PauseStep does. check
// runs before the signature, in the same time: its error leaves the pause unsigned and is what wait answers.
func StartPause(ctx context.Context, e *Env, check func(context.Context) error) (wait func() error) {
	e.pauseWhy, e.vaultRankSeen = "operator", -1 // no turn is waited for
	var held error
	finish := e.vaultBeside(ctx, func(own context.Context) (*signedPause, error) {
		if held = check(own); held != nil {
			return nil, held
		}
		return preparePause(own, e, false)
	})
	return func() error {
		signing, err := finish()
		if signing && held == nil && !errors.Is(err, ErrPauseNotSigned) {
			return fmt.Errorf("%w: %w", ErrPauseNotSigned, err)
		}
		return err
	}
}

// sendSaying is sendPause, saying that the vault's pause went once it did.
func (e *Env) sendSaying(ctx context.Context, p *signedPause) (wait func() error) {
	sent := e.sendPause(ctx, p)
	if p == nil {
		return sent
	}
	return func() error {
		err := sent()
		if err == nil {
			e.log().Info("pause sent", "chain", "vault", "nonce", p.nonce, "reason", e.pauseWhy, "rank", e.vaultRankSeen)
		}
		return err
	}
}

// benign takes what is no failure of a step as nil: a pause not sent because one is under way or because a rule leaves
// nothing to sign, and one of unknown outcome, which is logged and offered again.
func benign(err error) error {
	if errors.Is(err, ErrPauseUnderWay) || errors.Is(err, ErrPauseNotSigned) || errors.Is(err, evm.ErrSendUnknown) {
		return nil
	}
	return err
}

// pauseTokenInTime is pauseToken in a time of its own.
func (e *Env) pauseTokenInTime(ctx context.Context, reason string, critical, mismatch bool, now int64) error {
	own, done := e.OwnTime(ctx, tokenPauseTime)
	defer done()
	return e.pauseToken(own, reason, critical, mismatch, now)
}

// EscalateFull is the full-pause duty while Mint is in mismatch (spec 3.3 item 33): this relayer pauses Token or, as
// a second pauser, makes the pause full, and renews the full level within its last hour.
func EscalateFull(ctx context.Context, e *Env) error {
	if e.Ten.Mint == nil {
		return nil
	}
	_, open, err := e.Ten.Mint.Mismatch(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if !open {
		return nil
	}
	return e.pauseTokenInTime(ctx, "watchdog:mint-mismatch", true, true, e.nodeNow())
}

// pauseToken pauses Token. Nothing that cannot be read holds the pause back: the contract enforces its limits.
func (e *Env) pauseToken(ctx context.Context, reason string, critical, mismatch bool, now int64) error {
	if e.Ten.Token == nil {
		return nil
	}
	if len(reason) > 80 {
		reason = reason[:80]
	}
	if now == 0 && e.Watch != nil {
		if h, err := e.Watch.Update(ctx); err == nil {
			now = h.HeadTimeMs
		}
	}
	ctx = credits.Urgent(ctx) // the pause and what it needs have their own place, also during a hold
	me := e.Self.NodeWallet
	// in the order of the relayers' pauses, decided before anything is read with a limit of its own: a rank that waits
	// leaves the cycle to go on
	if !e.tokenTurn(ctx, critical, mismatch, now) {
		return nil
	}
	var p contracts.PauseState
	var readErr error
	if critical {
		p, readErr = e.pauseReads().read(ctx, e.Ten.Token, e.bound)
	} else {
		p, readErr = e.Ten.Token.Pause(ctx)
	}
	if readErr == nil {
		mine := p.HasBy && p.By == me || p.HasSecond && p.Second == me
		switch {
		case p.Kind == 0:
		case mine:
			return nil
		case !critical:
			return nil
		case p.Kind == tokenPauseSingle:
		case mismatch && (now == 0 || p.FullUntilMs-now <= renewWithin.Milliseconds()):
		default:
			return nil
		}
	}
	var errs []error
	if critical && readErr != nil {
		e.log().Error("Token's state is not read: a critical pause does not wait for it", "error", readErr)
		errs = append(errs, fmt.Errorf("loops: pause: Token's state: %w", readErr))
	}
	cursor := func(name string) uint64 {
		v, err := e.Store.Cursor(name)
		errs = append(errs, err)
		return v
	}
	within := func(at uint64, d time.Duration) bool {
		since := now - int64(at)
		return now != 0 && at != 0 && since >= 0 && since < d.Milliseconds()
	}
	done := cursor(curTokenDone)
	// one of its own that Token does not show and the history does not hold, long after: its block was replaced
	// unsure: the history does not say whether the noted one landed, so it holds nothing back and the contract decides
	unsure := critical && readErr != nil && within(done, pauseCooldown) && !within(done, pauseRetry)
	// a critical pause does not wait for the history either: what has not answered within pauseLook is not known
	history := func() (int64, error) {
		if critical {
			return e.pausedWithin(ctx, now)
		}
		return e.pausedSince(ctx, now)
	}
	if readErr == nil && p.Kind == 0 && within(done, pauseCooldown) && !within(done, pauseRetry) {
		switch at, err := history(); {
		case err != nil:
			unsure = true
			e.log().Error("the noted pause of Token is not confirmed: sent again", "error", err)
		case at == 0:
			done = 0
			errs = append(errs, e.Store.SetCursor(curTokenDone, 0))
		}
	}
	if within(cursor(curTokenTry), pauseRetry) || within(done, pauseCooldown) && !unsure {
		return errors.Join(errs...)
	}
	wall := e.Clock.Now().UnixMilli()
	if since := wall - int64(cursor(curTokenWall)); now == 0 && since >= 0 && since < pauseRetry.Milliseconds() {
		return errors.Join(errs...)
	}
	if now != 0 && !unsure {
		// a history that cannot be read, or is too long, is no success known
		if at, err := history(); err == nil && at != 0 {
			// the contract would refuse: the evidence is what is left
			return errors.Join(append(errs, e.Store.SetCursor(curTokenDone, uint64(at)))...)
		}
	}
	// kept before it is sent, so that a crash sends no second one at once
	name := "pause/token/" + strconv.FormatInt(now, 10)
	undo, err := e.tryPause(now, wall)
	errs = append(errs, err)
	_, err = e.Store.Intent(name, [32]byte{31: 1}, now)
	errs = append(errs, err)
	switch err = e.Ten.Token.PauseCall(credits.Pause(credits.WithSubject(ctx, pauseSubject)), reason); {
	case notSent(err):
		errs = append(errs, fmt.Errorf("loops: pause of Token: %w", err), undo())
	case err == nil:
		kind := 0 // Token's state is not read
		if readErr == nil {
			kind = min(int(p.Kind)+1, tokenPauseFull)
		}
		e.log().Info("pause sent", "chain", "token", "kind", kind, "reason", reason, "rank", e.tokenRankSeen)
		errs = append(errs, e.Store.SetCursor(curTokenDone, uint64(now)), e.Store.SetIntentState(name, store.IntentSent))
	case errors.Is(err, contracts.ErrRefused):
		errs = append(errs, fmt.Errorf("loops: pause of Token refused: %w", err))
	default:
		errs = append(errs, fmt.Errorf("loops: pause of Token: %w", err))
	}
	return errors.Join(errs...)
}

// tryPause notes a pause about to be sent; undo takes the note back, for one that never left.
func (e *Env) tryPause(now, wall int64) (undo func() error, err error) {
	try, err1 := e.Store.Cursor(curTokenTry)
	last, err2 := e.Store.Cursor(curTokenWall)
	set := func(try, wall uint64) error {
		return errors.Join(e.Store.SetCursor(curTokenTry, try), e.Store.SetCursor(curTokenWall, wall))
	}
	undo = func() error { return set(try, last) }
	if err := errors.Join(err1, err2); err != nil {
		return func() error { return nil }, err
	}
	return undo, set(uint64(now), uint64(wall))
}

// errHistoryTooLong: Token's history was not read to the end, which says nothing about this wallet's pauses.
var errHistoryTooLong = errors.New("loops: pause: Token's history is longer than is read")

// PauseReads are the reads of Token's state that critical pauses wait for. A read goes on after its caller stops
// waiting, so that a slow one still reaches Token's watch; there is one at a time, and it ends with base.
type PauseReads struct {
	base    context.Context
	mu      sync.Mutex
	running *pauseRead
	wg      sync.WaitGroup
}

type pauseRead struct {
	done chan struct{}
	p    contracts.PauseState
	err  error
}

// NewPauseReads are reads that end when base does.
func NewPauseReads(base context.Context) *PauseReads {
	return &PauseReads{base: base}
}

// Wait returns when no read runs; base has ended.
func (r *PauseReads) Wait() {
	// a read being started is counted before this lock is had, and none starts after it
	r.mu.Lock()
	r.mu.Unlock()
	r.wg.Wait()
}

// limit is context.WithTimeout or what stands for it.
type limit func(context.Context, time.Duration) (context.Context, context.CancelFunc)

// read is Token's pause, waited for at most pauseStateWait.
func (r *PauseReads) read(ctx context.Context, token contracts.Token, bound limit) (contracts.PauseState, error) {
	waited, done := bound(ctx, pauseStateWait) // before the read starts: it counts from here
	defer done()
	r.mu.Lock()
	c := r.running
	if c == nil {
		if err := r.base.Err(); err != nil {
			r.mu.Unlock()
			return contracts.PauseState{}, err
		}
		c = &pauseRead{done: make(chan struct{})}
		r.running = c
		kept := context.WithoutCancel(ctx)
		if _, marked := credits.RoundOf(kept); marked {
			// others join this read, of newer rounds than the step's that starts it
			kept = credits.Round(kept)
		}
		own, cancel := bound(kept, pauseReadEnd)
		stop := context.AfterFunc(r.base, cancel)
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			defer cancel()
			defer stop()
			c.p, c.err = token.Pause(own)
			r.mu.Lock()
			r.running = nil
			r.mu.Unlock()
			close(c.done)
		}()
	}
	r.mu.Unlock()
	select {
	case <-c.done:
		return c.p, c.err
	case <-waited.Done():
		if err := ctx.Err(); err != nil {
			return contracts.PauseState{}, err
		}
		return contracts.PauseState{}, context.DeadlineExceeded
	}
}

func (e *Env) bound(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if e.Limit != nil {
		return e.Limit(ctx, d)
	}
	return context.WithTimeout(ctx, d)
}

func (e *Env) pauseReads() *PauseReads {
	if e.Reads == nil {
		e.Reads = NewPauseReads(context.Background())
	}
	return e.Reads
}

// pausedWithin is pausedSince within pauseLook.
func (e *Env) pausedWithin(ctx context.Context, now int64) (int64, error) {
	ctx, cancel := e.bound(ctx, pauseLook)
	defer cancel()
	return e.pausedSince(ctx, now)
}

// pausedSince is when this node wallet last paused Token with success, within 7 days; 0 for never.
func (e *Env) pausedSince(ctx context.Context, now int64) (int64, error) {
	token := key32(e.Cfg.Contracts.Token)
	floor := now - pauseCooldown.Milliseconds()
	for page := int64(0); page < pauseScanPages; page++ {
		rows, err := e.Chain.ContractTxs(ctx, token, page*wdPage, wdPage)
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			if row.Source == e.Self.NodeWallet && row.TimeMs != 0 && row.TimeMs < floor {
				return 0, nil
			}
			if row.Source == e.Self.NodeWallet && row.Method == "pause" && row.Succeeded() {
				return max(row.TimeMs, 1), nil
			}
		}
		if len(rows) < wdPage {
			return 0, nil
		}
	}
	return 0, errHistoryTooLong
}

func (e *Env) nodeNow() int64 { return max(e.View.NowMs, e.Health.HeadTimeMs) }

// pauseVault signs the vault pause, which also keeps to the 7-day limit and one id at a time; nil when there is none
// to send. A failure that is not critical signs none for a vault already paused.
func (e *Env) pauseVault(ctx context.Context, critical bool) (*signedPause, error) {
	if e.Vault == nil || e.Polygon == nil {
		return nil, nil
	}
	if e.Finalized == nil {
		h, err := e.Polygon.CommonFinalized(ctx)
		if err != nil {
			e.alarm(AlarmPauseBlind, "critical", true)
			return nil, fmt.Errorf("loops: %w", e.evmError(err))
		}
		e.Finalized = h
	}
	if !critical {
		paused, _, err := e.Vault.Paused(ctx, e.Finalized.Number.Uint64())
		if err == nil && paused {
			return nil, nil
		}
	}
	if !e.vaultTurn(ctx, critical) {
		return nil, nil // another relayer's turn (pauseorder.go)
	}
	return preparePause(ctx, e, critical)
}

// SignPause is this relayer's signature of the vault's Pause, recorded before it is returned. The deadline is after the
// finalized block and at most an hour past it.
func SignPause(e *Env, nonce, deadline uint64) ([65]byte, error) {
	var none [65]byte
	if e.Finalized == nil || e.pauser() == nil {
		return none, errors.New("loops: pause: no finalized block or no signer")
	}
	now := e.Finalized.Time
	if deadline <= now || deadline-now > maxPauseLife {
		return none, fmt.Errorf("loops: pause: deadline %d at %d", deadline, now)
	}
	hash, digest, err := e.hashMessage(eip712.Pause{Nonce: nonce, Deadline: deadline})
	if err != nil {
		return none, err
	}
	sig, err := e.pauser().SignDigest(digest)
	if err != nil {
		return none, fmt.Errorf("loops: pause: %w", err)
	}
	if err := e.Store.RecordPauseSig(e.pauser().Address(), nonce, deadline, hash, sig, now); err != nil {
		return none, fmt.Errorf("loops: pause: %w", err)
	}
	return sig, nil
}
