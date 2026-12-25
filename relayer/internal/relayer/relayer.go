// Package relayer runs the loops: it wires their dependencies, restarts from the store and keeps the cycle (plan
// Task 33).
//
// Each step of a cycle runs in its own goroutine with its own loops.Env and a deadline. A step that has not ended at
// its deadline is left to itself: it shares nothing with the other steps, it is not run again while it is alive and
// the cycle goes on. The cycle's goroutine never waits for a lock a step may hold (the pipeline's, the archive's), so
// that the watchdog and a pause are never behind a slow loop.
package relayer

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"math/rand"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The alarms of the process.
const (
	AlarmStepHung  = "step-hung"
	AlarmStepPanic = "step-panic"
	AlarmWatchOnly = "watch-only"
	AlarmStoreLost = "store-lost"
	AlarmCSLow     = "cs-low"
	// AlarmConsoleDown: the web console is configured and does not serve; AlarmConsolePanic: a request of it crashed.
	// Neither touches the relayer's own work.
	AlarmConsoleDown  = "console-down"
	AlarmConsolePanic = "console-panic"
	// AlarmStepCut: a step was ended by its deadline three runs in a row; the log names it. It may never get through.
	AlarmStepCut = "step-cut"
	// AlarmRestartUnchecked: Registry's posts are not read yet, nothing is signed; without it the own claim index may
	// still be unread, which AlarmOwnIndexUnread says. AlarmOwnURLUnchecked: own_url_unreachable.
	AlarmRestartUnchecked = "restart-unchecked"
	AlarmOwnURLUnchecked  = "own-url-unchecked"
	AlarmOwnIndexUnread   = "own-index-unread"
	// AlarmClaimMissing: with a lost store, a withdrawal the claim index lists and no file gives is not signed.
	AlarmClaimMissing = "claim-file-missing"
)

const (
	// cycleBudget bounds what one cycle spends on the loops, after the watchdog and the pause: the loops left out
	// run first in the next one.
	cycleBudget = time.Minute
	// stepWait is how long a cycle waits for a step, and the step's deadline.
	stepWait = loops.StepLimit
	// guardWait is that of the watchdog and of the refresh before it.
	guardWait = time.Minute
	// backgroundWait is how long a cycle waits for a step that reads much (up to 1,024 delegation lists), and
	// backgroundLimit that step's own deadline.
	backgroundWait  = 2 * time.Second
	backgroundLimit = 5 * time.Minute
	statusWait      = 5 * time.Second
	// The intervals of the steps that do not run every cycle. ParticipationStep must run at least hourly; GenesisStep
	// reads the peers; FlagStep reads up to 512 Mint records a run.
	participationEvery = 10 * time.Minute
	genesisEvery       = time.Minute
	// queueEvery is well below a queue payment's turn of 30 s.
	queueEvery        = 10 * time.Second
	flagsEvery        = 5 * time.Minute
	proverEvery       = time.Minute
	bondClearEvery    = time.Minute
	slashUnboundEvery = 10 * time.Minute
	// stepCuts is how many runs in a row a step's deadline may end before AlarmStepCut stands; goesOnEvery is how soon
	// a step that runs only every so often runs again when it stopped at its budget with more to read.
	stepCuts    = 3
	goesOnEvery = time.Minute
	// headAge is how old the reading of the node's head may be when a step starts: older, it is read again. A head
	// holds for 60 s and a step has stepWait, so a step never starts with a head it could outlive.
	headAge = 20 * time.Second
	// raisedFor is how long an alarm raised outside a step (by the archive, by the timed reads) stands.
	raisedFor = 10 * time.Minute
	// closeWait bounds the wait of Close for the steps still alive.
	closeWait = 2 * time.Second
	// recoverLimit bounds one attempt at the restart checks, which the next cycle makes again.
	recoverLimit = 2 * time.Minute
	// indexGrace is how long after the start the own claim index may be unread without an alarm.
	indexGrace = time.Minute
	// recoverRetry is how often a cycle tries the restart checks again.
	recoverRetry = 30 * time.Second
)

// Deps is what a relayer is wired from.
type Deps struct {
	Cfg   config.Config
	Store *store.Store
	Pub   *publish.Publisher
	// Peers fetches the other relayers' files; Own this relayer's, through its public URL.
	Peers, Own publish.PeerFetcher
	Ten        contracts.Ten
	// GuardTen is the adapters of the refresh, the watchdog and the pause, with a reader of their own for the paid
	// getters, so that they wait for no other step's; zero: Ten.
	GuardTen contracts.Ten
	Chain    credits.Chain
	// DialRemote is the node API a relayer record names; nil dials public addresses only.
	DialRemote func(addr string) credits.Chain
	Polygon    *evm.Multi
	Vault      evm.VaultReader // nil before genesis
	Submitter  evm.Submitter   // nil: nothing is sent to Polygon
	NodeWallet [32]byte
	Wallet     control.Holder // the hold of the node wallet; nil: none
	Signer     *keys.ECKey
	Replayer   *archive.Replayer // nil: no record is taken from the history
	Traces     *evm.Tracer       // of the vault's claims; nil: neither traces nor inputs are read
	Clock      clock.Clock
	Seed       int64
	Faults     faults.Set
	Version    string
	Log        *slog.Logger
	// Isolated is the isolation check of the key directory; Run makes it before anything else.
	Isolated func() error
	// After is time.After; tests fire the timers themselves.
	After func(time.Duration) <-chan time.Time
	// OnStep, when set, runs in each step's goroutine before the step (tests).
	OnStep func(name string)
}

// Relayer is one relayer. Cycle, Recover, Run and Locked exclude each other.
type Relayer struct {
	d    Deps
	log  *slog.Logger
	pipe *pipeline.Pipeline
	arch *archive.Archive

	// cycle is held by a cycle; what follows up to mu is its own.
	cycle sync.Mutex
	// base is the context of every step; stop ends it.
	base context.Context
	// pauseReads are the reads of Token's state a critical pause left running; they end with base
	pauseReads *loops.PauseReads
	// genesis is the genesis Registry holds, for all the Envs
	genesis    loops.GenesisHold
	pauseSends *loops.PauseSends
	// deployWarned: the warning of polygon.vault_deploy_block is out
	deployWarned atomic.Bool
	stop         context.CancelFunc

	refresh, watchdog, escalate, repause, prepare *task
	// head reads the node's head again in a slow cycle; cycleHead is the head the cycle started with
	head *task
	// filesRead and restored: the parts of the restart checks that read only this machine are made (recover.go)
	filesRead, restored bool
	// leftOut are the own lists of epochs not taken back yet; took says that a certificate was taken into the store
	// since Restore last ran. The steps set it too.
	leftOut []ownCert
	// unpublished are the withdrawals whose claim file is still to be written again (recover.go).
	unpublished []uint64
	took        atomic.Bool
	cycleHead   int64
	steps       []*task
	// resume is the step a cycle that ran out of budget starts from.
	resume int
	// now are the values of the running cycle.
	now       *loops.Env
	heldUntil int64 // the end of the hold last logged, ms
	recovered bool
	closed    bool
	status    chan struct{} // closed when the status being written is

	// gate holds the verdict and is the only way to a signature (gate.go).
	gate      gate
	watchOnly atomic.Bool
	// attempted is when the restart checks were last tried; postScan is the reading of Registry's posts that they
	// go on with.
	attempted time.Time
	postScan  *publish.PostScan
	// consoleDown says that the configured console does not serve.
	consoleDown atomic.Bool
	// indexRead says that this process has read the own claim index.
	indexRead atomic.Bool
	// started is when this process started; indexErr, under mu, why the index was not read last; indexTold that the log
	// says so.
	started   time.Time
	indexErr  error
	indexTold bool
	// former are the keys this relayer signed with before its present one; away the peers that did not answer, until
	// when. Both are under mu.
	former map[common.Address]bool
	away   map[string]time.Time

	// mu guards what the steps and the cycle share.
	mu      sync.Mutex
	members map[common.Address]string
	depth   credits.Health
	// keyBehind are the copies that hold this relayer with another key than the running one (under mu)
	keyBehind   map[cert.Target]bool
	pipeAlarms  []string
	progress    []archive.ReplayProgress
	raised      map[string]time.Time
	alarms      []string
	lowCS       bool
	decisionsBy *loops.Env
	// firstWave: only Registry and Bonds are configured (firstwave.go).
	firstWave bool
}

// task is a step of the cycle.
type task struct {
	name        string
	env         *loops.Env
	run         func(ctx context.Context) error
	wait, limit time.Duration
	every       time.Duration
	signs       bool
	queue       bool // works on the pipeline's queue, which the restart checks fill
	vault       bool // needs the vault
	background  bool
	group       string // steps of one group write the same rows of the store: one runs at a time
	yields      *task  // of the group: a cycle that held it back for this one does not start this one again first

	// the cycle's own
	last    time.Time
	started time.Time
	done    chan outcome // while the step is alive
	// held: the last cycle that would have run it found its group busy
	held bool
	// of the last run that ended
	alarms   []string
	panicked bool
	// cuts counts the runs in a row that the step's deadline ended
	cuts int
	// id is the verdict the run under way began with, 0 for none.
	id uint64
}

type outcome struct {
	err      error
	alarms   []string
	panicked bool
}

// records is the archive as one Env reads it: a Get that the archive's lock holds is left at ctx's end, and no
// second one is started behind it.
type records struct {
	a    *archive.Archive
	busy chan struct{}
}

// AwaitsSnapshot implements loops.SnapshotWaiter.
func (x records) AwaitsSnapshot(src archive.Source) bool { return x.a.AwaitsSnapshot(src) }

func (x records) Get(ctx context.Context, src archive.Source, id uint64) (archive.Record, error) {
	select {
	case x.busy <- struct{}{}:
	default:
		return archive.Record{}, archive.ErrReplaying
	}
	type answer struct {
		rec archive.Record
		err error
	}
	got := make(chan answer, 1)
	go func() {
		defer func() { <-x.busy }()
		rec, err := x.a.Get(ctx, src, id)
		got <- answer{rec, err}
	}()
	select {
	case a := <-got:
		return a.rec, a.err
	case <-ctx.Done():
		return archive.Record{}, ctx.Err()
	}
}

// key32 is a base58 key the configuration's validation accepted.
func key32(s string) (k [32]byte) {
	b, err := base58.Decode(s)
	if err == nil && len(b) == len(k) {
		copy(k[:], b)
	}
	return k
}

// New wires a relayer. It reads nothing from the network.
func New(d Deps) (*Relayer, error) {
	switch {
	case d.Store == nil || d.Pub == nil || d.Peers == nil || d.Chain == nil || d.Polygon == nil:
		return nil, errors.New("relayer: store, publisher, peers, Credits and Polygon are needed")
	case d.Signer == nil || d.Clock == nil || d.NodeWallet == ([32]byte{}):
		return nil, errors.New("relayer: the signer, the clock and the node wallet are needed")
	case d.Ten.Registry == nil || d.Ten.Token == nil && !isFirstWave(d.Cfg.Contracts):
		return nil, errors.New("relayer: the Registry and Token contracts are needed")
	case d.Ten.Bonds == nil && isFirstWave(d.Cfg.Contracts):
		return nil, errors.New("relayer: the Registry and Bonds contracts are needed")
	}
	if d.After == nil {
		d.After = time.After
	}
	if d.GuardTen == (contracts.Ten{}) {
		d.GuardTen = d.Ten
	}
	if d.Own == nil {
		d.Own = d.Peers
	}
	log := d.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	r := &Relayer{d: d, log: log, members: map[common.Address]string{}, raised: map[string]time.Time{},
		away: map[string]time.Time{}, firstWave: isFirstWave(d.Cfg.Contracts)}
	r.started = d.Clock.Now()
	r.base, r.stop = context.WithCancel(context.Background())
	r.pauseReads = loops.NewPauseReads(r.base)
	r.pauseSends = &loops.PauseSends{}
	r.gate.now = monotonic(d.Clock)
	r.watchOnly.Store(true) // until a record of this node wallet is read

	bridge := key32(d.Cfg.Contracts.Registry)
	contractKeys := map[cert.Target][32]byte{}
	c := d.Cfg.Contracts
	for t, s := range map[cert.Target]string{cert.TargetToken: c.Token, cert.TargetMint: c.Mint,
		cert.TargetCustody: c.Custody, cert.TargetBonds: c.Bonds, cert.TargetExchange: c.Exchange,
		cert.TargetRegistry: c.Registry, cert.TargetAttest: c.Attest, cert.TargetTally: c.Tally,
		cert.TargetRewards: c.Rewards, cert.TargetGov: c.Gov} {
		if s != "" {
			contractKeys[t] = key32(s)
		}
	}
	r.arch = archive.New(d.Store, d.Pub, d.Peers, func() contracts.Ten { return d.Ten }, archive.Options{
		Chain: d.Chain, Replayer: d.Replayer, Bridge: bridge, Contracts: contractKeys, PeerURLs: r.peerURLs,
		Alarm: func(name string, critical bool, details string) { r.raise(name, critical, details) },
		Now:   d.Clock.Now,
	})
	r.decisionsBy = r.newEnv("decisions", d.Ten)
	r.pipe = pipeline.New(pipeline.Deps{
		Store: d.Store, Pub: d.Pub, Peers: d.Peers, Own: d.Own,
		Posts:   &publish.PostScan{Chain: d.Chain, Registry: bridge},
		Ten:     func() contracts.Ten { return d.Ten },
		Balance: func(ctx context.Context) (units.CS, error) { return d.Chain.Balance(ctx, d.NodeWallet) },
		Vault:   common.HexToAddress(d.Cfg.Polygon.Vault), ChainID: d.Cfg.Polygon.ChainID, Bridge: bridge,
		Signer: signer{r}, Self: d.NodeWallet, Clock: d.Clock, Rand: r.newRand("pipeline"), Faults: d.Faults,
		Cfg: d.Cfg.Relayer, Log: log, MemberURLs: r.memberURLs,
		Decisions: func(ctx context.Context) ([]cert.Fact, error) { return r.decisionsBy.Decisions(ctx) },
		Depth: func() pipeline.Depth {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.depth
		},
		Head: func(ctx context.Context) (int64, error) {
			s, err := d.Chain.Sync(ctx)
			return s.LastBlock, err
		},
		FormerKey: func(targets []cert.Target) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return len(targets) > 0 && !slices.ContainsFunc(targets, func(t cert.Target) bool { return !r.keyBehind[t] })
		},
		Prior: r.prior, MaxInFlight: d.Cfg.Credits.MaxInFlight, Turn: d.Cfg.Credits.SubmitTurn.Duration,
		Wallet: d.Wallet,
	})
	r.now = r.newEnv("cycle", d.Ten)
	r.wire()
	if r.firstWave {
		r.keepFirstWaveSteps()
		log.Info("first wave: Registry and Bonds only; the bootstrap steps run, nothing else is signed or sent, " +
			"and the watchdog does not run")
	}
	return r, nil
}

func (r *Relayer) newRand(name string) *rand.Rand {
	h := fnv.New64a()
	io.WriteString(h, name)
	return rand.New(rand.NewSource(r.d.Seed ^ int64(h.Sum64())))
}

// claimCalls is the provider of traced vault calls, for the claim ledger.
func (r *Relayer) claimCalls() func(context.Context, common.Hash) ([]loops.ClaimCall, bool, error) {
	if r.d.Traces == nil {
		return nil
	}
	return func(ctx context.Context, tx common.Hash) ([]loops.ClaimCall, bool, error) {
		frames, traced, err := r.d.Traces.Calls(ctx, tx)
		out := make([]loops.ClaimCall, len(frames))
		for i, f := range frames {
			out[i] = loops.ClaimCall(f)
		}
		return out, traced, err
	}
}

// newEnv is the Env of the step of name.
func (r *Relayer) newEnv(name string, ten contracts.Ten) *loops.Env {
	d := r.d
	var relayerID uint64
	e := &loops.Env{
		Self: loops.SelfInfo{NodeWallet: d.NodeWallet, Signer: d.Signer.Address(), RelayerID: relayerID},
		Ten:  ten, Chain: d.Chain, Polygon: d.Polygon, Vault: d.Vault, Submitter: d.Submitter, Pipe: r.pipe,
		Watch: credits.NewWatch(d.Chain, d.Store, d.Cfg.Credits.Confirmations, d.Cfg.ProofDepth(), d.Clock.Now),
		Store: d.Store, Pub: d.Pub, Peers: d.Peers, Pauser: d.Signer, Clock: d.Clock, Rand: r.newRand(name),
		Faults: d.Faults, Version: d.Version, Cfg: d.Cfg, Log: r.log.With("step", name),
		Records: records{r.arch, make(chan struct{}, 1)}, MemberURLs: r.memberURLs, DialRemote: d.DialRemote,
		Prior: r.priorClaim, ClaimCalls: r.claimCalls(), Verdict: r.Verdict, Reads: r.pauseReads, Run: r.base,
		Sends: r.pauseSends, DeployWarned: &r.deployWarned, Genesis: &r.genesis,
		IndexUnread: r.indexUnread,
	}
	e.Signer = envSigner{r: r, e: e}
	return e
}

// stepOf is a task of a step function with an Env of its own.
func (r *Relayer) stepOf(name string, f func(context.Context, *loops.Env) error) *task {
	e := r.newEnv(name, r.d.Ten)
	return &task{name: name, env: e, run: func(ctx context.Context) error { return f(ctx, e) },
		wait: stepWait, limit: stepWait}
}

// guardStep is a step that no loop may hold up.
func (r *Relayer) guardStep(name string, f func(context.Context, *loops.Env) error) *task {
	t := r.stepOf(name, f)
	t.env.Ten = r.d.GuardTen
	return t
}

// wire makes the tasks, in the order of a cycle.
func (r *Relayer) wire() {
	r.refresh = r.guardStep("Refresh", func(ctx context.Context, e *loops.Env) error {
		err := e.Refresh(ctx)
		return errors.Join(err, r.readMembers(ctx, e.Ten.Registry))
	})
	r.refresh.wait, r.refresh.limit = guardWait, guardWait

	// the watchdog never waits for the pipeline: its status is written by this package
	r.watchdog = r.guardStep("Watchdog", loops.WatchdogStep)
	r.watchdog.env.Pipe = nil
	r.watchdog.env.OnFailure = r.gate.drop
	r.watchdog.wait, r.watchdog.limit = guardWait, guardWait

	r.escalate = r.guardStep("EscalateFull", loops.EscalateFull)
	r.repause = r.guardStep("Pause", func(ctx context.Context, e *loops.Env) error {
		if e.Vault == nil {
			return nil
		}
		return loops.Repause(ctx, e)
	})
	// SubmitterStep without a finalized block does only what a pause needs
	r.prepare = r.guardStep("PausePrepare", func(ctx context.Context, e *loops.Env) error {
		e.Finalized = nil
		return loops.SubmitterStep(ctx, e)
	})

	// with the watch of the refresh: one reading of the node at a time, and the newest is the one relied on
	r.head = r.guardStep("Head", func(ctx context.Context, e *loops.Env) error {
		return e.Rehead(ctx, r.cycleHead)
	})
	r.head.env.Watch = r.refresh.env.Watch

	add := func(t *task) *task { r.steps = append(r.steps, t); return t }
	plain := func(name string, f func(context.Context, *loops.Env) error) *task { return add(r.stepOf(name, f)) }
	signs := func(name string, f func(context.Context, *loops.Env) error) *task {
		t := plain(name, f)
		t.signs = true
		return t
	}
	method := func(f func(*loops.Env, context.Context) error) func(context.Context, *loops.Env) error {
		return func(ctx context.Context, e *loops.Env) error { return f(e, ctx) }
	}
	background := func(t *task) { t.background, t.wait, t.limit = true, backgroundWait, backgroundLimit }
	// aside is a step whose paid calls go one after the other and that nothing else in the cycle waits for: the cycle
	// goes on after backgroundWait and the step has its usual time. Under load ReportMint (the reports of mints, for
	// participation only) and Deliver filled their 20 s in every cycle, and Burns, Credits and the pipeline came
	// that much later (stress-load, run 51710529389: step-hung ReportMint in 20 cycles of a relayer).
	aside := func(t *task) { t.background, t.wait = true, backgroundWait }

	arch := plain("Archive", nil)
	arch.run = func(ctx context.Context) error {
		err := r.arch.Step(ctx, arch.env.Health)
		if !r.indexRead.Load() && !r.watchOnly.Load() {
			err = errors.Join(err, r.readIndex(ctx))
		}
		p := r.arch.Progress()
		r.mu.Lock()
		r.progress = p
		r.mu.Unlock()
		return err
	}
	signs("BindRelay", loops.BindRelayStep)
	signs("Sets", loops.SetsStep)
	signs("Deposit", loops.DepositStep).vault = true
	signs("MintOrder", loops.MintOrderStep)
	report := signs("ReportMint", loops.ReportMintStep)
	report.vault = true
	aside(report)
	signs("Burns", loops.BurnStep)
	signs("Debits", loops.DebitStep)
	signs("Credits", loops.CreditStep)
	signs("Band", loops.BandStep)
	signs("Withdrawal", loops.WithdrawalStep)
	signs("MigrationClaims", loops.MigrationClaimsStep)
	signs("VaultView", loops.VaultViewStep)
	signs("Status", loops.StatusStep)
	signs("Flags", loops.FlagStep).every = flagsEvery
	signs("FalseClaim", loops.FalseClaimStep)
	signs("Slashed", loops.SlashedStep)
	clearing := signs("BondClear", loops.BondClearStep)
	clearing.every, clearing.group = bondClearEvery, "claims"
	signs("Admission", loops.AdmissionStep)
	signs("Decisions", loops.DecisionStep)
	signs("Bootstrap", method((*loops.Env).BootstrapStep))
	plain("Genesis", method((*loops.Env).GenesisStep)).every = genesisEvery
	background(signs("Reports", method((*loops.Env).ReportsStep)))
	background(signs("Conditions", method((*loops.Env).ConditionsStep)))
	background(signs("Voters", method((*loops.Env).VotersStep)))
	participation := signs("Participation", loops.ParticipationStep)
	participation.every, participation.group = participationEvery, "participation"
	// Mint's history is read every cycle while it is behind; it writes what Participation reads, so one runs at a
	// time, and the reading gives way when Participation found it running
	history := plain("MintHistory", loops.MintHistoryStep)
	background(history)
	history.group, history.yields = "participation", participation
	signs("Payees", loops.PayeesStep)
	// the lists are read in the epoch's first day whether or not this relayer may sign then (review F3-2); after
	// Payees, so that its alarm is of what that step left unsigned
	plain("PayeesRead", loops.PayeesReadStep)
	signs("Close", loops.CloseStep)
	signs("Payout", loops.PayoutStep)
	signs("Digest", loops.DigestStep)
	piped := func(name string, f func(context.Context) error) *task {
		t := plain(name, func(ctx context.Context, _ *loops.Env) error {
			err := f(ctx)
			alarms := r.pipe.Alarms()
			r.mu.Lock()
			r.pipeAlarms = alarms
			r.mu.Unlock()
			return err
		})
		t.queue = true
		return t
	}
	piped("Pipe.Collect", r.pipe.Collect)
	piped("Pipe.Post", r.pipe.PostStep)
	submit := piped("Pipe.Submit", r.pipe.SubmitStep)
	submit.wait, submit.limit = guardWait, guardWait
	signs("Updates", loops.UpdatesStep)
	plain("RelayersFile", r.writeRelayers).every = relayersEvery
	plain("Submitter", loops.SubmitterStep)
	// after the submitter step, which says whether an update waits; it pays only while the watchdog passes, and counts
	// the queue all the same
	plain("QueuePay", loops.QueuePayStep).every = queueEvery
	prover := plain("Prover", loops.ProverStep)
	prover.every, prover.group = proverEvery, "claims"
	plain("SlashUnbound", loops.SlashUnboundStep).every = slashUnboundEvery
	aside(plain("Deliver", loops.DeliverStep))
	plain("Slice", loops.SliceStep)
	plain("ExchangeWake", loops.ExchangeWakeStep)
}

// ControlEnv is an Env of the values and the verdict of the last cycle for one operator's command (package control).
// Call it under Locked.
func (r *Relayer) ControlEnv() *loops.Env {
	e := r.newEnv("ctl", r.d.Ten)
	r.adopt(e)
	return e
}

// adopt takes into e the values of the running cycle and the signer of their verdict, and returns the verdict's id.
func (r *Relayer) adopt(e *loops.Env) (id uint64) {
	e.Adopt(r.now)
	if v, ok := r.gate.last(); ok {
		id = v.id
	}
	// nil stays nil: a watch-only relayer signs nothing
	if e.Signer != nil {
		e.Signer = envSigner{r, e, id}
	}
	return id
}

// Wallet is the hold of the node wallet, nil when there is none.
func (r *Relayer) Wallet() control.Holder { return r.d.Wallet }

// noteHold logs the start and the end of a hold and returns its end in ms, 0 when there is none.
func (r *Relayer) noteHold() int64 {
	if r.d.Wallet == nil {
		return 0
	}
	var until int64
	if t, held := r.d.Wallet.Held(); held {
		until = t.UnixMilli()
	}
	switch {
	case until == r.heldUntil:
	case until != 0:
		r.log.Warn("the node wallet is held by the operator: nothing is sent from it but Token's emergency pause",
			"until", time.UnixMilli(until).UTC().Format(time.RFC3339))
	default:
		r.log.Info("the hold of the node wallet is over")
	}
	r.heldUntil = until
	return until
}

// Replayer replays contracts, nil without an executor.
func (r *Relayer) Replayer() *archive.Replayer { return r.d.Replayer }

// GuardRun is one run of the guard alone: the values, the watchdog, the verdict and the pause.
func (r *Relayer) GuardRun(ctx context.Context) error {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	if r.closed {
		return errors.New("relayer: closed")
	}
	r.publishStatus(r.guard(ctx))
	return ctx.Err()
}

// Verdict is whether there is a verdict now and its watchdog passed.
func (r *Relayer) Verdict() bool {
	v, ok := r.gate.last()
	return ok && v.ok
}

// Pipeline is the relayer's signature pipeline.
func (r *Relayer) Pipeline() *pipeline.Pipeline { return r.pipe }

// WatchOnly says that the node wallet has no record in Registry, or that none has been read: nothing is signed or
// sent.
func (r *Relayer) WatchOnly() bool { return r.watchOnly.Load() }

// Locked runs f while no cycle runs, and not at all once the relayer is closed.
func (r *Relayer) Locked(f func() error) error {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	if r.closed {
		return errors.New("relayer: closed")
	}
	return f()
}

// Raise keeps an alarm raised outside a step.
func (r *Relayer) Raise(name string) { r.raise(name, false, "") }

func (r *Relayer) raise(name string, critical bool, details string) {
	r.log.Error("alarm "+name, "critical", critical, "details", details)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.raised[name] = r.d.Clock.Now()
}

// Alarms are the alarms of the last cycle.
func (r *Relayer) Alarms() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.alarms)
}

// memberURLs are the signatureUrls of every relayer Registry has had, by signer: a member of an older set keeps
// signing what that set must.
func (r *Relayer) memberURLs() map[common.Address]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.members)
}

func (r *Relayer) peerURLs() []string {
	var out []string
	for signer, u := range r.memberURLs() {
		if signer != r.d.Signer.Address() {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// readMembers reads Registry's records: the members' URLs, and whether this node wallet has one.
func (r *Relayer) readMembers(ctx context.Context, registry contracts.Registry) error {
	list, err := registry.Relayers(ctx)
	if err != nil {
		return fmt.Errorf("relayer: Registry's records: %w", err)
	}
	own := false
	r.mu.Lock()
	for _, x := range list {
		if x.NodeWallet == r.d.NodeWallet {
			own = true
		}
		if x.SignatureURL != "" && x.EvmSigner != (common.Address{}) {
			r.members[x.EvmSigner] = x.SignatureURL
		}
	}
	if u := r.d.Cfg.Publish.PublicURL; u != "" {
		r.members[r.d.Signer.Address()] = u
	}
	r.mu.Unlock()
	r.watchOnly.Store(!own)
	return nil
}

// readOnlyToken is Token for a relayer that only watches: it pauses nothing.
type readOnlyToken struct{ contracts.Token }

func (readOnlyToken) PauseCall(context.Context, string) error {
	return errors.New("relayer: watch-only: no pause is sent")
}

// ---- running a task -----------------------------------------------------------------------------

// collect takes the outcome of a task that ended after the cycle had stopped waiting for it.
func (r *Relayer) collect(t *task) (alive bool) {
	if t.done == nil {
		return false
	}
	select {
	case o := <-t.done:
		r.ended(t, o)
		return false
	default:
		return true
	}
}

func (r *Relayer) ended(t *task, o outcome) {
	t.done, t.alarms, t.panicked = nil, o.alarms, o.panicked
	// a step cut by its deadline again and again has an alarm that names it; one that stopped at its own budget and
	// kept its place has not failed, and runs again soon
	if errors.Is(o.err, context.DeadlineExceeded) && r.base.Err() == nil {
		if t.cuts++; t.cuts == stepCuts {
			r.log.Error("alarm "+AlarmStepCut, "critical", false, "step", t.name, "runs", t.cuts, "limit", t.limit)
		}
	} else {
		t.cuts = 0
	}
	if errors.Is(o.err, loops.ErrGoesOn) && t.every > goesOnEvery {
		t.last = t.last.Add(goesOnEvery - t.every)
	}
	switch {
	case o.err == nil:
	case o.err.Error() == loops.ErrGoesOn.Error():
		r.log.Info("the step stopped at its time budget and goes on in its next run", "step", t.name)
	case errors.Is(o.err, archive.ErrReplaying), errors.Is(o.err, archive.ErrUnverified):
		r.log.Info("waiting for the archive", "step", t.name, "error", o.err)
	case errors.Is(o.err, ErrRefused):
		r.log.Info("not signed: the step goes on with the next verdict", "step", t.name, "error", o.err)
	case errors.Is(o.err, credits.ErrHeld):
		r.log.Info("not sent: the node wallet is held", "step", t.name, "error", o.err)
	default:
		r.log.Error("step failed", "step", t.name, "error", o.err)
	}
}

// do runs t, which must not be alive, and waits for it at most t.wait. ok says that it ended, in time and without a
// panic. ctx is the run's: once it is done the relayer is stopping, so no step starts and what a running one finds
// is not an alarm. A step's own deadline, t.limit, is not that.
func (r *Relayer) do(ctx context.Context, t *task) (ok bool) {
	stopped := func() bool { return ctx.Err() != nil || r.base.Err() != nil }
	if stopped() {
		return false
	}
	if t.env != nil {
		t.env.Stopped = stopped
	}
	// the timer first: it measures the wait, not the step's start
	timer := r.d.After(t.wait)
	done := make(chan outcome, 1)
	t.done, t.started = done, r.d.Clock.Now()
	sctx, cancel := context.WithTimeout(r.base, t.limit)
	sctx = withStamp(sctx, t.id, t.env)
	stopWith := context.AfterFunc(ctx, cancel)
	go func() {
		var o outcome
		defer func() {
			if p := recover(); p != nil {
				r.log.Error("alarm "+AlarmStepPanic, "critical", true, "step", t.name, "panic", fmt.Sprint(p),
					"stack", string(debug.Stack()))
				o = outcome{panicked: true}
			}
			stopWith()
			cancel()
			done <- o
		}()
		if r.d.OnStep != nil {
			r.d.OnStep(t.name)
		}
		o.err = t.run(sctx)
		if t.env != nil {
			o.alarms = slices.Clone(t.env.Alarms)
		}
	}()
	select {
	case o := <-done:
		r.ended(t, o)
		return !o.panicked
	case <-timer:
		if !t.background {
			r.log.Error("alarm "+AlarmStepHung, "step", t.name, "waited", t.wait)
		}
		return false
	case <-ctx.Done():
		return false
	}
}

// groupBusy says that another task of t's group is alive.
func (r *Relayer) groupBusy(t *task) bool {
	return t.group != "" && slices.ContainsFunc(r.steps, func(o *task) bool {
		return o != t && o.group == t.group && r.collect(o)
	})
}

// run runs a task with the values of the cycle, unless it is still alive or not yet due.
func (r *Relayer) run(ctx context.Context, t *task) (ok bool) {
	if r.collect(t) {
		return false
	}
	now := r.d.Clock.Now()
	due := t.every <= 0 || t.last.IsZero() || now.Sub(t.last) >= t.every || !now.After(t.last)
	if r.groupBusy(t) {
		t.held = due
		return false
	}
	if !due {
		return true
	}
	if t.yields != nil && t.yields.held {
		t.yields.held = false
		return true
	}
	t.held, t.last = false, now
	t.id = 0
	if t.env != nil {
		t.id = r.adopt(t.env)
	}
	return r.do(ctx, t)
}

// ---- the cycle ----------------------------------------------------------------------------------

// probe says whether the store answers: a closed or broken one ends the process.
func (r *Relayer) probe() error {
	if _, err := r.d.Store.Cursor(store.CurNextWithdrawalToSign); err != nil {
		return fmt.Errorf("relayer: the store: %w", err)
	}
	return nil
}

// Cycle runs the steps once. A step that fails, hangs or panics does not stop the others; only a store that no
// longer answers is an error.
func (r *Relayer) Cycle(ctx context.Context) error {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	if r.closed {
		return errors.New("relayer: closed")
	}
	if err := r.probe(); err != nil {
		return err
	}
	if r.firstWave {
		read, err := r.refuseGenesis(ctx)
		if err != nil {
			return err
		}
		if !read {
			return ctx.Err()
		}
	}
	// the watchdog and the pause first: a restart check that does not end holds neither back
	verdict := r.guard(ctx)
	if now := r.d.Clock.Now(); ctx.Err() == nil && !r.recovered && now.Sub(r.attempted).Abs() >= recoverRetry {
		if err := r.attempt(ctx); err != nil {
			r.log.Error("restart checks not passed, nothing is signed", "error", err)
		}
		verdict.signing = verdict.watched && r.recovered && !r.watchOnly.Load()
	}
	if r.recovered && ctx.Err() == nil {
		r.requeue(ctx)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.publishStatus(verdict)
	r.loops(ctx, verdict)
	// at a stop the status stays as it was: a step still running is not hung
	if ctx.Err() == nil {
		r.publishStatus(verdict)
	}
	if err := r.probe(); err != nil {
		return err
	}
	return ctx.Err()
}

// guarded is what the start of a cycle found.
type guarded struct {
	refreshed, watched, signing bool
	watchdog                    string // ok, failing, unknown
	waits                       []loops.Wait
}

// guard is the start of a cycle: the values, the watchdog and the pause.
func (r *Relayer) guard(ctx context.Context) guarded {
	v := guarded{watchdog: "unknown"}
	began := r.gate.now()
	blank := &loops.Env{Self: r.now.Self}
	blank.Self.MemberIndex = nil
	r.now.Adopt(blank)
	r.now.NoVerdict()
	if !r.collect(r.refresh) {
		r.do(ctx, r.refresh)
		if r.refresh.done == nil && !r.refresh.panicked && r.refresh.env.Health.Head != 0 {
			v.refreshed = true
			r.now.Adopt(r.refresh.env)
		}
	}
	if v.refreshed {
		r.revokeIfBack(r.now.Health)
	} else {
		r.gate.revoke("the values were not read")
	}
	since := r.gate.revocations()
	r.mu.Lock()
	r.depth = r.now.Health
	r.keyBehind = r.now.FormerKeyAt()
	r.mu.Unlock()
	r.cycleHead = r.now.Health.Head
	if !r.collect(r.head) {
		r.head.alarms = nil // of a slow cycle before this one
	}

	if r.firstWave {
		// the bootstrap steps sign under it; nothing that needs a watchdog is signed
		if v.refreshed {
			r.publish(began, since, false)
		}
		return v // no watchdog and no pause: there is no Token and no vault
	}
	watchOnly := r.watchOnly.Load()
	if !r.collect(r.watchdog) {
		w := r.watchdog.env
		w.Signer, w.Pauser = envSigner{r: r, e: w}, r.d.Signer
		w.Submitter, w.Ten.Token = r.d.Submitter, r.d.GuardTen.Token
		if watchOnly {
			w.Signer, w.Pauser, w.Submitter = nil, nil, nil
			if r.d.GuardTen.Token != nil { // wrapped, a nil Token would look like one
				w.Ten.Token = readOnlyToken{r.d.GuardTen.Token}
			}
		}
		if r.run(ctx, r.watchdog) {
			v.watched = true
			r.now.AdoptVerdict(w)
			v.waits = w.Waits
			switch {
			case w.WatchdogOK:
				v.watchdog = "ok"
			case slices.Contains(r.watchdog.alarms, loops.AlarmWatchdogFailure):
				v.watchdog = "failing"
			}
		}
	}
	// a watchdog that did not finish leaves no verdict: nothing is signed until one does
	switch {
	case watchOnly:
		r.gate.revoke("not a member")
	case !v.watched:
		r.gate.revoke("the watchdog did not finish")
	case v.refreshed:
		r.publish(began, since, r.now.WatchdogOK)
	}
	v.signing = v.watched && r.recovered && !watchOnly
	if watchOnly {
		r.recovered = false // to be made again once there is a record
		r.filesRead, r.restored = false, false
		return v
	}
	r.run(ctx, r.escalate)
	// the last run that ended found a failure and this one says nothing: the vault pause is offered again
	if !v.watched && slices.Contains(r.watchdog.alarms, loops.AlarmWatchdogFailure) {
		r.run(ctx, r.repause)
	}
	r.run(ctx, r.prepare)
	return v
}

// publish makes the values of the running cycle the verdict.
func (r *Relayer) publish(began time.Duration, since uint64, ok bool) {
	r.gate.publish(&verdict{began: began, env: r.now.Snapshot(), ok: ok}, since)
}

// loops runs the steps, from the one the last cycle's budget left out.
func (r *Relayer) loops(ctx context.Context, v guarded) {
	start, from := r.d.Clock.Now(), r.resume
	r.resume = 0
	for n := range len(r.steps) {
		i := (from + n) % len(r.steps)
		t := r.steps[i]
		if ctx.Err() != nil {
			return
		}
		archiving := t.name == "Archive"
		switch {
		case !archiving && (r.watchOnly.Load() || !v.refreshed):
			continue
		case t.signs && !r.signing(v) || t.vault && r.d.Vault == nil || t.queue && !r.recovered:
			continue
		}
		if n > 0 && r.d.Clock.Now().Sub(start) > cycleBudget {
			r.resume = i
			r.log.Warn("the cycle's budget is spent; the next one starts here", "step", t.name)
			return
		}
		// a verdict that ran out during the steps before: the guard runs again, or nothing after them would ever be
		// signed (stress S3-4)
		if _, live := r.gate.current(); t.signs && !live {
			if _, standing := r.gate.last(); standing {
				v = r.guard(ctx)
			}
		}
		r.freshHead(ctx)
		r.run(ctx, t)
	}
}

// signing says that the steps that sign may run now.
func (r *Relayer) signing(v guarded) bool {
	// the first wave has no watchdog: its bootstrap step signs without its verdict, and no other step is scheduled
	if !v.signing && !(r.firstWave && r.recovered) {
		return false
	}
	_, standing := r.gate.last() // how old it may be to sign under is the gate's to judge
	return standing
}

// freshHead reads the node's head again when the cycle's reading is older than headAge (stress S3-4): the steps of
// a slow cycle would else all find it too old to sign with, without a word. A reading that fails leaves nothing to
// sign with and raises AlarmHeadStale; one that does not end leaves the old head, and step-hung.
func (r *Relayer) freshHead(ctx context.Context) {
	if r.cycleHead == 0 || r.now.HeadAge() < headAge || r.collect(r.head) || r.collect(r.refresh) {
		return
	}
	r.head.env.Adopt(r.now)
	if !r.do(ctx, r.head) {
		return
	}
	r.now.AdoptHead(r.head.env)
	r.revokeIfBack(r.now.Health)
	r.mu.Lock()
	r.depth = r.now.Health
	r.mu.Unlock()
}

// all are every task.
func (r *Relayer) all() []*task {
	return append([]*task{r.refresh, r.watchdog, r.escalate, r.repause, r.prepare, r.head}, r.steps...)
}

// gather is the alarms that stand now.
func (r *Relayer) gather() []string {
	var out []string
	for _, t := range r.all() {
		out = append(out, t.alarms...)
		if t.panicked {
			out = append(out, AlarmStepPanic)
		}
		if r.collect(t) && (!t.background || r.d.Clock.Now().Sub(t.started) > t.limit) {
			out = append(out, AlarmStepHung)
		}
		if t.cuts >= stepCuts {
			out = append(out, AlarmStepCut)
		}
	}
	if r.watchOnly.Load() {
		out = append(out, AlarmWatchOnly)
	}
	if !r.recovered && !r.watchOnly.Load() {
		out = append(out, AlarmRestartUnchecked)
	}
	why := r.indexUnread()
	if why != "" {
		out = append(out, AlarmOwnIndexUnread)
		if !r.indexTold {
			r.log.Error("alarm "+AlarmOwnIndexUnread, "critical", false, "details", why)
		}
	}
	r.indexTold = why != ""
	if lost, err := r.d.Store.Flag(FlagStoreLost); err == nil && lost {
		out = append(out, AlarmStoreLost)
	}
	if r.d.Traces != nil {
		out = append(out, r.d.Traces.Alarms()...)
	}
	if r.d.Cfg.Relayer.OwnURLUnreachable {
		out = append(out, AlarmOwnURLUnchecked)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out = append(out, r.pipeAlarms...)
	for name, at := range r.raised {
		if r.d.Clock.Now().Sub(at) > raisedFor {
			delete(r.raised, name)
			continue
		}
		out = append(out, name)
	}
	if r.lowCS {
		out = append(out, AlarmCSLow)
	}
	if r.consoleDown.Load() {
		out = append(out, AlarmConsoleDown)
	}
	slices.Sort(out)
	r.alarms = slices.Compact(out)
	return slices.Clone(r.alarms)
}

// publishStatus writes status.json: names and numbers only, no secret and no path of this machine.
func (r *Relayer) publishStatus(v guarded) {
	alarms := r.gather()
	if r.status != nil {
		select {
		case <-r.status:
		default:
			return // still writing the last one
		}
	}
	timer := r.d.After(statusWait)
	done := make(chan struct{})
	r.status = done
	s := publish.Status{Alarms: alarms, Watchdog: v.watchdog, Waits: loops.Published(v.waits), Version: r.d.Version,
		AtMs: r.now.View.NowMs, WalletHeldUntilMs: r.noteHold(), Incidents: loops.PublishedIncidents(r.d.Store)}
	if n, sum, err := loops.QueueWaiting(r.d.Store); err != nil {
		r.log.Warn("status.json: the vault queue", "error", err)
	} else if n > 0 {
		s.QueueWaiting, s.QueueUSDC = n, loops.USDC(sum)
	}
	if r.firstWave {
		s.Phase = phaseFirstWave
	}
	if s.AtMs == 0 {
		s.AtMs = r.d.Clock.Now().UnixMilli()
	}
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(r.base, statusWait)
		defer cancel()
		if err := r.writeStatus(ctx, s); err != nil {
			r.log.Error("status.json not written", "error", err)
		}
	}()
	select {
	case <-done:
	case <-timer:
	}
}

func (r *Relayer) writeStatus(ctx context.Context, s publish.Status) error {
	now := r.d.Clock.Now()
	if fees, err := r.d.Store.FeesSince(now.Add(-24 * time.Hour).UnixMilli()); err == nil {
		s.FeesCS24h = fees.String()
	}
	day := uint64(s.AtMs / (24 * time.Hour).Milliseconds())
	if n, fee, err := r.d.Store.TimedReads(day); err == nil {
		s.TimedReads, s.TimedFeesCS = n, fee.String()
	}
	if v, err := r.d.Chain.Balance(ctx, r.d.NodeWallet); err == nil {
		s.BalanceCS = v.String()
		low, lowErr := units.ParseCS(r.d.Cfg.Credits.MinBalanceCS)
		r.mu.Lock()
		r.lowCS = lowErr == nil && v < low
		if r.lowCS && !slices.Contains(s.Alarms, AlarmCSLow) {
			s.Alarms = append(s.Alarms, AlarmCSLow)
			slices.Sort(s.Alarms)
			r.alarms = slices.Clone(s.Alarms)
		}
		r.mu.Unlock()
	}
	if r.d.Submitter != nil {
		if v, err := r.d.Submitter.Balance(ctx); err == nil {
			s.SubmitterPOL = new(big.Rat).SetFrac(v, big.NewInt(1_000_000_000_000_000_000)).FloatString(6)
		}
	}
	r.mu.Lock()
	for _, p := range r.progress {
		s.Replays = append(s.Replays, publish.StatusReplay{Contract: p.Contract, Source: string(p.Source),
			Transactions: p.Transactions, SinceMs: p.Since.UnixMilli()})
	}
	r.mu.Unlock()
	if strings.TrimSpace(s.Watchdog) == "" {
		s.Watchdog = "unknown"
	}
	return r.d.Pub.PutStatus(s)
}

// Run checks the isolation of the keys, makes the restart checks and runs a cycle every cycle interval until ctx
// ends. Only a store that no longer answers stops it.
func (r *Relayer) Run(ctx context.Context) error {
	if r.d.Isolated != nil {
		if err := r.d.Isolated(); err != nil {
			return err
		}
	}
	defer r.Close()
	if r.firstWave {
		if _, err := r.refuseGenesis(ctx); err != nil {
			return err
		}
	}
	stopControl, err := r.serveControl(ctx)
	if err != nil {
		return err
	}
	defer stopControl()
	defer r.serveConsole(ctx)()
	if err := r.Recover(ctx); err != nil {
		if serr := r.probe(); serr != nil {
			return serr
		}
		r.log.Error("restart checks not passed yet, nothing is signed", "error", err)
	}
	interval := r.d.Cfg.Relayer.CycleInterval.Duration
	for {
		if err := r.Cycle(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-r.d.After(r.pause(interval)):
		}
	}
}

// hotInterval is the pause between two cycles while a certificate signed lately is still on its way: the cycle
// interval is the idle rhythm, and a deposit or a withdrawal in progress should not wait it out at each of its hops
// (signed, collected, sent, seen at depth, the next certificate signed).
const hotInterval = 300 * time.Millisecond

func (r *Relayer) pause(interval time.Duration) time.Duration {
	if r.pipe != nil && r.pipe.Hot() {
		return min(interval, hotInterval)
	}
	return interval
}

// Close stops the steps and the replays. It does not close the store.
func (r *Relayer) Close() {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	r.gate.revoke("closed")
	r.stop()
	deadline := time.After(closeWait)
	for _, t := range r.all() {
		if t.done == nil {
			continue
		}
		select {
		case o := <-t.done:
			r.ended(t, o)
		case <-deadline:
			r.log.Error("a step did not stop", "step", t.name)
			deadline = time.After(0)
		}
	}
	closed := make(chan struct{})
	go func() { r.pauseReads.Wait(); r.arch.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(closeWait):
		r.log.Error("the archive did not stop")
	}
}
