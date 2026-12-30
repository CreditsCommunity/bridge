// Package loops holds the relayer's duties, one step function each, run in turn by the relayer's cycle. A step reads
// the chains through Env, signs only through the pipeline and keeps its own cursors in the store, so that it can be
// run again at any time.
package loops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/logbound"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The alarms the loops raise in Env.Alarms, beside those of the pipeline.
const (
	AlarmEvmDisagree    = "evm-disagree"
	AlarmDepositGap     = "deposit-gap"     // a deposit the vault counts is in no source's logs
	AlarmDepositInvalid = "deposit-invalid" // a deposit no certificate takes; it is left unsigned
	AlarmMintMismatch   = "mint-mismatch"
	// AlarmMintDiffers stands while the list of open differing mints is not empty.
	AlarmMintDiffers    = "mint-differs"    // Mint minted other data than the deposit's
	AlarmMintUnreported = "mint-unreported" // Mint evicted the record before the evidence was on it
	AlarmMintListFull   = "mint-list-full"  // no room for another differing mint
	// AlarmHistoryIncomplete: Mint's history is not scanned through, so a resolved conflict may not be known yet.
	AlarmHistoryIncomplete = "mint-history-incomplete"
	AlarmOrderDiffers      = "order-differs"
	AlarmOrderMissing      = "order-missing" // Mint no longer holds the order and the archive lacks it
	AlarmCertConflict      = pipeline.AlarmCertConflict
)

// StoreAPI is what the loops keep in the relayer's store; *store.Store is one.
type StoreAPI interface {
	Cursor(cursor string) (uint64, error)
	SetCursor(cursor string, v uint64) error
	RecordMint(id uint64, hash [32]byte) error
	RecordFact(rec store.CertRecord) error
	SetCertSig(t cert.Type, key string, structHash [32]byte, sig [65]byte) error
	ReplaceCertSigner(t cert.Type, key string, structHash, digest [32]byte, sig [65]byte) error
	Cert(t cert.Type, key string) (store.CertRecord, bool, error)
	PutRecord(src string, id uint64, rec []byte, seq int64, final bool) error
	Record(src string, id uint64) (rec []byte, seq int64, final, ok bool, err error)
	PutReport(key string, data []byte) error
	Report(key string) ([]byte, bool, error)
	DeleteReport(key string) error
	SetReports(set map[string][]byte, drop []string) error
	Intent(key string, hash [32]byte, atMs int64) (bool, error)
	IntentState(key string) (store.IntentStatus, bool, error)
	SetIntentState(key string, state store.IntentStatus) error
	RecordVaultSig(kind string, nonce uint64, msgHash [32]byte, sig [65]byte) error
	ReplaceVaultSig(kind string, nonce uint64, msgHash [32]byte, sig [65]byte) error
	ReplaceVaultSigner(kind string, nonce uint64, msgHash, digest [32]byte, sig [65]byte) error
	VaultSig(kind string, nonce uint64) (hash [32]byte, sig [65]byte, ok bool, err error)
	RecordPauseSig(signer common.Address, nonce, deadline uint64, msgHash [32]byte, sig [65]byte, nowS uint64) error
	PauseSig(signer common.Address, nonce uint64) (hash [32]byte, deadline uint64, sig [65]byte, ok bool, err error)
	RecordWithdrawal(w store.Signed) error
	SetWithdrawalBlock(id uint64, claimHash [32]byte, seq int64, blockHash []byte) error
	SignedWithdrawal(id uint64) (store.Signed, bool, error)
	SetClaimed(id uint64) error
	Unpaid() ([]uint64, error)
	// The watchdog's and the status file's.
	Flag(flag string) (bool, error)
	SetFlag(flag string, v bool) error
	CertsAfter(seq uint64, n int) ([]store.SeqCert, error)
	CertsBefore(seq uint64, n int) ([]store.SeqCert, error)
	SignedBefore(id uint64, n int) ([]store.Signed, error)
	RelayState(t cert.Type, key string, target cert.Target) (store.RelayRec, bool, error)
	TimedReads(day uint64) (int, units.CS, error)
	FeesSince(ms int64) (units.CS, error)
}

// Records is the archive of the source records; *archive.Archive is one. It gives final records only.
type Records interface {
	Get(ctx context.Context, src archive.Source, id uint64) (archive.Record, error)
}

// SnapshotWaiter is a Records that tells when a replay of a source waits for a snapshot of a later hour.
type SnapshotWaiter interface {
	AwaitsSnapshot(src archive.Source) bool
}

var _ StoreAPI = (*store.Store)(nil)

// Signer is the relayer's certificate key; *keys.ECKey is one.
type Signer = pipeline.Signer

func (e *Env) pauser() Signer {
	if e.Pauser != nil {
		return e.Pauser
	}
	return e.Signer
}

// SelfInfo is who this relayer is.
type SelfInfo struct {
	NodeWallet [32]byte
	Signer     common.Address
	RelayerID  uint64
	// MemberIndex is this relayer's place, in signer order (the bit of the contracts' masks), in each target's copy
	// that holds it. Refreshed each cycle.
	MemberIndex map[cert.Target]int
}

// CycleView is what Refresh reads of the contracts once a cycle.
type CycleView struct {
	NowMs         int64 // time of the node's last block; getTime is a paid read
	RegistryState string
	// TokenPause is read here and nowhere else in the loops: it can cost a paid read.
	TokenPause        contracts.PauseState
	MintMismatch      *contracts.Mismatch
	Blocked           bool
	BlockDepositLimit *uint64
	Copies            map[cert.Target]contracts.CopySet
	RegistryNonce     uint64
	Genesis           *cert.GenesisValues // of the genesis Registry holds; nil until its file is at hand (bootstrap.go)
}

// InvariantState is what the watchdog found of invariantOk (spec 7.6) this cycle.
type InvariantState uint8

const (
	InvariantUnknown InvariantState = iota // not checked, or it could not be read
	InvariantHolds
	InvariantViolated
)

// Env is what the loops work with: the dependencies, and the values of the cycle.
type Env struct {
	// claimBudget is all the waiting for peers of one part of a ClaimPayStep, 0 for claimsBudget.
	claimBudget time.Duration

	Self      SelfInfo
	Ten       contracts.Ten
	Chain     credits.Chain
	Watch     *credits.Watch
	Polygon   *evm.Multi
	Vault     evm.VaultReader
	Submitter evm.Submitter
	Pipe      *pipeline.Pipeline
	Store     StoreAPI
	Pub       *publish.Publisher
	Peers     publish.PeerFetcher
	// Signer makes the signatures of certificates, claims and vault updates; in a relayer it asks the gate.
	Signer Signer
	// Bind, when set, is ctx for a signature of the pipeline made outside a step (an operator's command).
	Bind func(context.Context) context.Context
	// Seen is the head as the node gave it at the last Rehead; Health vouches for no block above the verdict's.
	Seen credits.Health
	// Pauser signs the vault's Pause, which follows a revocation at once and so asks no gate; nil: Signer.
	Pauser Signer
	Clock  clock.Clock
	// headReadAt is when the head of Health was read, by Clock.
	headReadAt time.Time
	Rand       *rand.Rand
	Faults     faults.Set
	Version    string
	Cfg        config.Config
	Log        *slog.Logger
	// Records is filled by the archive's Step, which the cycle runs before the loops that read it.
	// Prior, when set, is asked before a signature of a claim that the store does not hold: whether this relayer
	// signed for the withdrawal outside the store. An error that is store.ErrConflict says it signed another claim;
	// any other, that it is not known yet.
	Prior func(ctx context.Context, c eip712.Claim) error
	// Rotated says that this relayer had another signing key before Signer's: a stored claim may then be the former
	// key's, as the store does not say whose a claim's signature is.
	Rotated bool
	// IndexUnread, when set, says why nothing new is signed while the own claim index is not read; "" when it is.
	IndexUnread func() string
	Records     Records
	// MemberURLs maps a member's signer to its signatureUrl.
	MemberURLs func() map[common.Address]string
	// DialRemote is the node API a relayer record names, for the full-node check; nil is DialCandidate (tests set it).
	// PartBudget bounds one step's share of the reading of the conditions; 0 is 5 s.
	PartBudget time.Duration
	// pauseSince is when the submitter step first ran in this process.
	pauseSince time.Time
	DialRemote func(addr string) credits.Chain

	// Refreshed each cycle; all zero after a failed Refresh.
	View      CycleView
	Health    credits.Health
	Finalized *types.Header
	// WatchdogOK is false after Refresh; only the watchdog (spec 7.5) sets it, later in the same cycle.
	WatchdogOK bool
	// Waits are the checks of the last run of the watchdog that are not complete yet.
	Waits []Wait
	// OnFailure, when set, runs when the watchdog finds its first failure, before anything else is done about it.
	OnFailure func()
	// OnJudged, when set, runs in a run of the watchdog once every check that enters its result has run and what it
	// found is kept and saved; the checks that only alarm follow.
	OnJudged func()
	// checkHook, when set, answers for a check of the watchdog (tests).
	checkHook func(name string) (handled bool, found []Failure, err error)
	// Verdict, when set, is whether the watchdog of the present cycle passed: for a step that runs on long after
	// the cycle that started it (review G5 M-4).
	Verdict func() bool
	// Stopped, when set, says that the relayer is being stopped: a step running then is cut by that, so what it
	// finds is not an alarm. A step's own deadline and a source that fails are not that.
	Stopped func() bool
	// Invariant is InvariantUnknown after Refresh; only the watchdog sets it, later in the same cycle.
	Invariant InvariantState
	Alarms    []string

	// resign are the unpaid claims without a file of the present key, listed once (resignListed); updatesResigned says the same of the
	// operator's updates.
	resign                        []uint64
	resignListed, updatesResigned bool

	foldBuckets uint64 // bucket roots of a fold; 0 is Custody's 1,024 (set by tests)

	// evictedAt is, of each mint record read as evicted, the head at the first such reading (see evictedDeep).
	evictedAt map[uint64]int64
	// scans are the histories of Bonds being read; scanStep counts the SetsStep calls and scanTurn the turns taken.
	scans              map[historyOf]*keyScan
	scanStep, scanTurn uint64
	// beyond are the keys whose part of Bonds' history is longer than a scan reads. It only grows, so the answer holds;
	// it is forgotten at a restart.
	beyond    map[historyOf]bool
	maxPages  int // of one history of Bonds; 0 is maxHistoryPages (set by tests)
	stepPages int // of one SetsStep; 0 is scanStepPages (set by tests)

	// HistoryPages and HistoryRows bound one step's reading of a history the rewards are derived from (0: 20 pages of
	// 100 rows).
	HistoryPages, HistoryRows int

	history credits.Scanner // of Mint, for the resolved conflicts; a pass in progress lives here

	// Genesis is the genesis Registry holds as this relayer knows it, shared by the Envs of a relayer: Refresh reads
	// its hash, GenesisStep fetches its file and every step needs its T0 (stress S2-4). nil: this Env's own.
	Genesis *GenesisHold

	// ClaimCalls are the calls of the vault's claim made inside transaction tx, from a trace (traced), else tx's raw
	// input, which only hints at them. nil: neither is read.
	ClaimCalls func(ctx context.Context, tx common.Hash) (calls []ClaimCall, traced bool, err error)
	pauses     credits.Scanner // of Token, for BondClear; a pass in progress lives here

	// openSuspicion is set by the watchdog while a suspicion is open: no withdrawal is signed.
	openSuspicion bool
	// burnsReread and claimsReread are where the watchdog goes on reading the listed records again.
	burnsReread, claimsReread uint64
	// mintReadMs is when MintHistoryStep last read.
	mintReadMs int64
	// bindFrom is the id of the Registry record BindRelayStep goes on from after a pass that was cut (review F3-7).
	bindFrom uint64
	// submitFrom is the update kind the next step of the submitter starts at.
	submitFrom int
	// why the vault is being paused, and this relayer's place in the order of each chain's pauses, for the log.
	pauseWhy                     string
	vaultRankSeen, tokenRankSeen int
	// guard is what the last watchdog run found, for MayUnpauseToken.
	guard guard
	// Reads are the slow reads of Token's state, shared by the Envs of a relayer; nil: this Env's own.
	Reads *PauseReads
	// Run ends with the relayer: what has a time of its own, apart from its step's, still ends with it. nil: with
	// the step's context alone.
	Run context.Context
	// Sends keeps the sends of the vault's pause to one at a time, shared by the Envs of a relayer; nil: this Env's.
	Sends *PauseSends
	// Current are the values of the verdict in force now; false: there is none, or it is too old to act on. nil: no
	// relayer keeps one, and the step's own values stand.
	Current func() (*Env, bool)
	// Rewinds keeps the withdrawal step's cursor behind a move back of the watchdog; nil: this Env's own.
	Rewinds *Rewind
	rewound uint64
	// DeployWarned is set once the warning of polygon.vault_deploy_block is out, shared by the Envs of a relayer;
	// nil: this Env's.
	DeployWarned *atomic.Bool
	// Limit makes the contexts of the limits before a pause; nil: context.WithTimeout. Tests keep the time with it.
	Limit func(context.Context, time.Duration) (context.Context, context.CancelFunc)
	// mintOffset is where a search of Mint's history that ran out of pages goes on.
	mintOffset int64
	// mintAnswers are what that search read of state rows whose calls it has still to reach.
	mintAnswers map[credits.TxID]string
	// of ParkedStep: the place in Token's history of its unpark calls
	parked credits.Scanner
	// parkedStarted: the index was checked since the start; parkedUnproven are the buckets whose replayed leaves did
	// not give the root, and when
	parkedStarted  bool
	parkedUnproven map[uint64]time.Time
	// noVaultHour is the last hour VaultHourStep found to have begun before the vault was deployed.
	noVaultHour uint64
	// signedPerRun is signedPerRun unless a test lowers it.
	signedPerRun int
	// lines bounds the log lines of each alarm in a cycle.
	// A copy of an Env writes within the same bound.
	lines *logbound.Alarms
	// gapped are the buckets of this run of ProverStep whose records the archive cannot give, with its error.
	gapped map[uint64]error
}

func (e *Env) log() *slog.Logger {
	if e.Log == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return e.Log
}

// alarm raises name for this cycle. Its lines in the log are bounded; a "critical", true among args is still written
// when the bound is past.
func (e *Env) alarm(name string, args ...any) {
	if e.stopped() {
		return
	}
	if e.lines == nil {
		e.lines = &logbound.Alarms{}
	}
	if e.lines.Take(name, critical(args)) {
		e.log().Error("alarm "+name, args...)
	}
	if !slices.Contains(e.Alarms, name) {
		e.Alarms = append(e.Alarms, name)
	}
}

func critical(args []any) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "critical" && args[i+1] == true {
			return true
		}
	}
	return false
}

func (e *Env) stopped() bool { return e.Stopped != nil && e.Stopped() }

// evmError raises evm-disagree for a disagreement of the sources.
func (e *Env) evmError(err error) error {
	if errors.Is(err, evm.ErrDisagree) {
		e.alarm(AlarmEvmDisagree, "error", err)
	}
	return fmt.Errorf("loops: %w", err)
}

// Refresh reads the values of a cycle. It empties them first, so that after an error none looks fresh.
func (e *Env) Refresh(ctx context.Context) error {
	e.lines.Next(e.log())
	e.View, e.Health, e.Finalized, e.WatchdogOK, e.Alarms = CycleView{}, credits.Health{}, nil, false, nil
	e.Waits = nil
	e.Invariant, e.Self.MemberIndex, e.openSuspicion = InvariantUnknown, nil, false
	e.guard = guard{}
	// taken before the node is read: what is first seen now is then never stamped later than it was seen
	read := e.Clock.Now()
	health, err := e.Watch.Update(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	finalized, err := e.Polygon.CommonFinalized(ctx)
	if err != nil {
		return e.evmError(err)
	}
	view, index, err := e.readView(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	open, err := e.OpenMints()
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	view.NowMs = health.HeadTimeMs
	view.Genesis = e.genesisValues(ctx)
	e.View, e.Health, e.Finalized, e.Self.MemberIndex = view, health, finalized, index
	if former := e.FormerKeyAt(); len(former) > 0 {
		names := make([]string, 0, len(former))
		for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
			if former[t] {
				names = append(names, t.String())
			}
		}
		e.alarm(AlarmKeyNotHeld, "critical", len(former) == len(view.Copies), "contracts", strings.Join(names, ","),
			"key", e.Self.Signer.Hex())
	}
	e.headReadAt = read
	e.noteEpisode(view.TokenPause, view.NowMs)
	if len(open) > 0 {
		e.alarm(AlarmMintDiffers, "critical", true, "open", len(open), "depositId", open[0].DepositID)
	}
	if view.MintMismatch != nil {
		e.alarm(AlarmMintMismatch, "depositId", view.MintMismatch.DepositID)
	}
	return nil
}

// AlarmKeyNotHeld stands while a contract's copy of the set holds this relayer with another key than the running one
// (review F3-3): a restart with a new key before the set that carries it has reached that copy. What this relayer
// signs now does not count there. Critical while no copy holds the running key.
const AlarmKeyNotHeld = "signer-key-not-held"

// FormerKeyAt are the copies of this cycle that hold this relayer's node wallet with another key than the running one.
func (e *Env) FormerKeyAt() map[cert.Target]bool {
	var out map[cert.Target]bool
	for t, set := range e.View.Copies {
		if slices.ContainsFunc(set.Members, func(m cert.Member) bool {
			return m.NodeWallet == e.Self.NodeWallet && m.Signer != e.Self.Signer
		}) {
			if out == nil {
				out = map[cert.Target]bool{}
			}
			out[t] = true
		}
	}
	return out
}

func (e *Env) readView(ctx context.Context) (v CycleView, index map[cert.Target]int, err error) {
	v.Copies, index = map[cert.Target]contracts.CopySet{}, map[cert.Target]int{}
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		set, err := c.CopySet(ctx, -1)
		if err != nil {
			return v, nil, fmt.Errorf("signer set of %s: %w", t, err)
		}
		v.Copies[t] = set
		members := slices.Clone(set.Members)
		slices.SortFunc(members, func(a, b cert.Member) int { return a.Signer.Cmp(b.Signer) })
		if i := slices.IndexFunc(members, func(m cert.Member) bool { return m.Signer == e.Self.Signer }); i >= 0 {
			index[t] = i
		}
	}
	v.RegistryNonce = v.Copies[cert.TargetRegistry].Nonce
	if r := e.Ten.Registry; r != nil {
		raw, err := r.StateRaw(ctx)
		if err != nil {
			return v, nil, err
		}
		if v.RegistryState, err = contracts.ParseRegistryState(raw); err != nil {
			return v, nil, err
		}
	}
	if m := e.Ten.Mint; m != nil {
		raw, err := m.StateRaw(ctx)
		if err != nil {
			return v, nil, err
		}
		state, err := contracts.ParseMintState(raw)
		if err != nil {
			return v, nil, err
		}
		v.Blocked, v.BlockDepositLimit = state.Blocked, state.BlockDepositLimit
		mismatch, open, err := m.Mismatch(ctx)
		if err != nil {
			return v, nil, err
		}
		if open {
			v.MintMismatch = &mismatch
		}
	}
	if t := e.Ten.Token; t != nil {
		if v.TokenPause, err = t.Pause(ctx); err != nil {
			return v, nil, err
		}
	}
	return v, index, nil
}

// CanSign is the watchdog rule of spec 7.5: while it fails only Burn, SignerSet and what lowers risk are signed: a
// decision that does, and the Slashed of a matched slash while `unbonded` alone fails (slashMatched).
func (e *Env) CanSign(t cert.Type, riskLowering bool) bool {
	return e.WatchdogOK || t == cert.Burn || t == cert.SignerSet ||
		(t == cert.Decision || t == cert.Slashed) && riskLowering
}

// deepSeq is the newest Credits block whose facts may be relied on; ok is false while nothing may be signed (the
// node not in sync, or an uncertain block seen lately; spec 7.4).
// verdictOK is false once a later cycle's watchdog did not pass.
func (e *Env) verdictOK() bool { return e.Verdict == nil || e.Verdict() }

func (e *Env) deepSeq() (int64, bool) {
	seq := e.Health.Head - e.Cfg.Credits.Confirmations
	return seq, e.Health.SafeToSign(seq)
}

// deepTimeMs is the time up to which a record's own time means it is deep. A contract records the time of the call;
// its state lands a block or more later, so this is one confirmation depth below deepSeq.
func (e *Env) deepTimeMs(ctx context.Context) (int64, bool, error) {
	seq, ok := e.deepSeq()
	if !ok {
		return 0, false, nil
	}
	seq = max(seq-e.Cfg.Credits.Confirmations, 0)
	b, err := e.Chain.Block(ctx, seq)
	if err != nil {
		return 0, false, fmt.Errorf("loops: block %d: %w", seq, err)
	}
	return b.TimeMs, true, nil
}

// signed is this relayer's signed certificate (t, key).
func (e *Env) signed(t cert.Type, key string) (store.CertRecord, bool, error) {
	rec, ok, err := e.Store.Cert(t, key)
	if err != nil {
		return store.CertRecord{}, false, fmt.Errorf("loops: %w", err)
	}
	return rec, ok && rec.Sig != ([65]byte{}), nil
}

// bridge is the bridge of every certificate: Registry's key, from the configuration.
func (e *Env) bridge() [32]byte { return key32(e.Cfg.Contracts.Registry) }

func (e *Env) mintAddress() [32]byte { return key32(e.Cfg.Contracts.Mint) }

// key32 is a base58 key the configuration's validation accepted.
func key32(s string) (k [32]byte) {
	b, err := base58.Decode(s)
	if err == nil && len(b) == len(k) {
		copy(k[:], b)
	}
	return k
}

func vaultAddress(e *Env) common.Address { return common.HexToAddress(e.Cfg.Polygon.Vault) }

func outcomeUnknown(err error) bool { return errors.Is(err, credits.ErrOutcomeUnknown) }
