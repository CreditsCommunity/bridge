package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/links"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/meter"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// Host is the running relayer.
type Host interface {
	// Locked runs f between two cycles.
	Locked(f func() error) error
	// ControlEnv is an Env of the values and the verdict of the last cycle; call it under Locked.
	ControlEnv() *loops.Env
	Alarms() []string
	Replayer() *archive.Replayer // nil: none
	// Wallet is the hold of the node wallet; nil: none.
	Wallet() Holder
}

// Options are what a Service takes besides its Host.
type Options struct {
	// Lookup gives the uid of a user name, for the isolation check of a new key; nil asks the system.
	Lookup func(name string) (int, error)
	// Links reads the possible links of delegations; nil reads none.
	Links *links.Cache
}

// Service is the API of the running relayer.
type Service struct {
	host Host
	opts Options

	mu    sync.Mutex
	plans map[string]*prepared
}

var _ API = (*Service)(nil)

// NewService serves host.
func NewService(host Host, opts Options) *Service {
	if opts.Lookup == nil {
		opts.Lookup = func(name string) (int, error) {
			u, err := user.Lookup(name)
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(u.Uid)
		}
	}
	return &Service{host: host, opts: opts, plans: map[string]*prepared{}}
}

// env is an Env of the last cycle. What is read through it is read without holding the cycle up.
func (s *Service) env() (e *loops.Env, err error) {
	err = s.host.Locked(func() error { e = s.host.ControlEnv(); return nil })
	return e, err
}

// ownRecord is Registry's record of this node wallet.
func ownRecord(ctx context.Context, e *loops.Env) (contracts.Relayer, bool, error) {
	if e.Ten.Registry == nil {
		return contracts.Relayer{}, false, nil
	}
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return contracts.Relayer{}, false, fmt.Errorf("control: %w", err)
	}
	// the newest: an older one is closed
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].NodeWallet == e.Self.NodeWallet {
			return list[i], true, nil
		}
	}
	return contracts.Relayer{}, false, nil
}

var statusNames = []string{"Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected", "Cancelled"}

func statusName(s uint8) string {
	if int(s) < len(statusNames) {
		return statusNames[s]
	}
	return strconv.Itoa(int(s))
}

func b58(k [32]byte) string { return base58.Encode(k[:]) }

// unread collects the reads that failed: the rest is still shown.
type unread []string

func (u *unread) note(what string, err error) bool {
	if err == nil {
		return true
	}
	*u = append(*u, what+": "+err.Error())
	return false
}

// Status implements API.
func (s *Service) Status(ctx context.Context) (Status, error) {
	var e *loops.Env
	var bond *BondStatus
	var failed unread
	ctx, end := meter.In(ctx, "(status)")
	defer end()
	asked := time.Now()
	// The bond is read here and not where it is shown: reading whether a BondClear is due keeps what it read in the
	// store, as the step that signs it does, so no cycle may run meanwhile; and a status waits for the end of a cycle
	// once. A second wait, after the readings below, was a whole cycle whenever these took longer than the pause
	// between two cycles, on a slow node at nearly every status.
	err := s.host.Locked(func() error {
		meter.Since("(status waits)", asked)
		e = s.host.ControlEnv()
		bond = s.bondStatus(ctx, e, &failed)
		return nil
	})
	if err != nil {
		return Status{}, err
	}
	out := Status{Watchdog: "unknown", Alarms: s.host.Alarms(), LastCycleMs: e.View.NowMs, Waits: e.Waits, Bond: bond}
	if h := s.host.Wallet(); h != nil {
		if until, held := h.Held(); held {
			out.WalletHeldUntilMs = until.UnixMilli()
		}
	}
	out.Bootstrap, err = loops.BootstrapWaiting(e)
	failed.note("bootstrap", err)
	switch {
	case e.WatchdogOK:
		out.Watchdog = "ok"
	case slices.Contains(out.Alarms, loops.AlarmWatchdogFailure):
		out.Watchdog = "failing"
	}
	for flag, text := range map[string]string{
		store.FlagStoreLost: "the store is marked lost or older than what this relayer signed: it signs no " +
			"certificate above the paused rule until the restart checks pass against the published files and Registry",
		store.FlagGenesisUnchecked: "the store is new and the restart checks have not yet shown that nothing was " +
			"signed with this key before: let relayer run pass them before genesis-sign",
	} {
		on, err := e.Store.Flag(flag)
		if failed.note("store", err) && on {
			out.Warnings = append(out.Warnings, text)
		}
	}
	slices.Sort(out.Warnings)
	if e.IndexUnread != nil {
		if why := e.IndexUnread(); why != "" {
			out.Warnings = append(out.Warnings, why)
		}
	}

	out.Build = BuildStatus{Version: e.Version, Admitted: e.BuildAdmitted(ctx)}
	if out.Build.Admitted != nil && !*out.Build.Admitted {
		out.Warnings = append(out.Warnings, fmt.Sprintf("the running build %s is not admitted: Attest, Tally and "+
			"Registry refuse what it sends with its version; update the build, or have this one admitted", e.Version))
	}
	if missing, _ := loops.WithoutKey(ctx, e, e.Self.Signer); len(missing) > 0 {
		out.Warnings = append(out.Warnings, fmt.Sprintf("the running key %s is not the one %s hold for this relayer: "+
			"what it signs does not count there until the set that carries the key arrives (alarm %s)",
			e.Self.Signer.Hex(), strings.Join(missing, ", "), loops.AlarmKeyNotHeld))
	}
	rec, found, err := ownRecord(ctx, e)
	if failed.note("Registry", err) && found {
		if rec.Version != e.Version {
			out.Warnings = append(out.Warnings, fmt.Sprintf("Registry holds %s as this relayer's version, the "+
				"running build is %s", rec.Version, e.Version))
		}
		if rec.EvmSigner != e.Self.Signer {
			out.Warnings = append(out.Warnings, keyNote(ctx, e, rec.EvmSigner))
		}
		e.Self.RelayerID = rec.ID
		st := &RelayerStatus{ID: rec.ID, Status: statusName(rec.Status), Version: rec.Version}
		versions, err := e.Ten.Registry.Versions(ctx)
		failed.note("Registry versions", err)
		st.VersionAdmitted = slices.Contains(versions, rec.Version)
		st.Flags, err = loops.FlagStates(ctx, e, rec.NodeWallet)
		failed.note("flags", err)
		out.Relayer, out.InactiveSinceMs = st, rec.InactiveSinceMs
	}
	if e.Vault != nil && e.Finalized == nil {
		failed.note("vault", errors.New("no finalized Polygon block: a source does not answer"))
	}
	if e.Vault != nil && e.Finalized != nil {
		block := e.Finalized.Number.Uint64()
		if founders, err := e.Vault.Founders(ctx, block); failed.note("vault founders", err) && out.Relayer != nil {
			out.Relayer.Founder = slices.Contains(founders, e.Self.Signer)
		}
		v, err := e.Vault.Values(ctx, block)
		paused, _, perr := e.Vault.Paused(ctx, block)
		if failed.note("vault", errors.Join(err, perr)) {
			out.Vault = &VaultStatus{Paused: paused, WithdrawOnly: v.WithdrawOnly, UserUsdc: v.UserUsdc.String(),
				Cap: v.Cap.String(), DailyCap: v.DailyCap.String(), Block: block,
				AgeS: max(0, e.Clock.Now().Unix()-int64(e.Finalized.Time))}
		}
		nonce, set, err := e.Vault.Signers(ctx, block)
		t, u, terr := e.Vault.Thresholds(ctx, block)
		if failed.note("vault set", errors.Join(err, terr)) {
			out.Sets = append(out.Sets, SetStatus{"vault", nonce, len(set), t, u})
		}
	}
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		cs, ok := e.View.Copies[target]
		if !ok {
			continue
		}
		t := cert.ThresholdsOf(len(cs.Members))
		out.Sets = append(out.Sets, SetStatus{target.String(), cs.Nonce, t.N, t.T, t.U})
	}
	s.pauseStatus(ctx, e, &out, &failed)
	s.participation(ctx, e, &out, &failed)
	if e.Ten.Mint != nil {
		_, open, err := e.Ten.Mint.Mismatch(ctx)
		if failed.note("Mint", err) {
			out.Mint = &MintStatus{Mismatch: open}
			if open {
				out.Mint.Duty = "this relayer pauses Token or makes the pause full, and renews it in its last hour"
			}
		}
	}
	mints, err := e.OpenMints()
	failed.note("open mints", err)
	for _, m := range mints {
		out.OpenMints = append(out.OpenMints, m.DepositID)
	}
	s.money(ctx, e, &out, &failed, rec, found)
	s.queue(e, &out, &failed)
	if e.Ten.Token != nil {
		p, err := e.Ten.Token.ParkedInfo(ctx)
		if failed.note("parked balances", err) {
			out.Parked = &ParkedStatus{Buckets: p.Buckets, Max: p.Max, CsUSDC: p.Parked.String()}
		}
	}
	out.LeavingBonds, err = loops.ClearWaits(e)
	failed.note("BondClear waits", err)
	out.Incidents, err = acceptedIncidents(e)
	failed.note("incidents", err)
	out.Unread = failed
	return out, nil
}

func (s *Service) bondStatus(ctx context.Context, e *loops.Env, failed *unread) *BondStatus {
	if e.Ten.Bonds == nil {
		return nil
	}
	b, ok, err := e.Ten.Bonds.Bond(ctx, e.Self.NodeWallet)
	if !failed.note("Bonds", err) || !ok {
		return nil
	}
	st := &BondStatus{BondCS: b.BondCS.String(), Locked: b.Locked, ExitAtMs: b.ExitAtMs,
		RemovedFromVaultAtMs: b.RemovedFromVaultAt, ClearedExitNonce: b.ClearedExitNonce,
		ExcessReleaseAtMs: b.ExcessReleaseAtMs, SlashID: b.SlashID, Clear: "none"}
	if b.ExitNonce >= 0 && b.RemovedFromVaultAt != 0 {
		st.WithdrawFromMs = max(b.ExitAtMs, b.RemovedFromVaultAt) + 30*24*3_600_000
	}
	switch {
	case b.ExitNonce >= 0 && b.ClearedExitNonce == b.ExitNonce:
		st.Clear, st.ClearWhy = "applied", "the BondClear is applied"
	default:
		_, ready, why, err := loops.BondClearOf(ctx, e, e.Self.NodeWallet)
		if !failed.note("BondClear", err) {
			break
		}
		switch {
		case ready:
			st.Clear, st.ClearWhy = "collecting", "it is due: the members sign it"
		case b.ExitNonce < 0 || b.SlashID >= 0 || !b.Locked:
			st.ClearWhy = why
		default:
			st.Clear, st.ClearWhy = "blocked", why
		}
	}
	return st
}

func (s *Service) pauseStatus(ctx context.Context, e *loops.Env, out *Status, failed *unread) {
	if e.Ten.Token == nil {
		return
	}
	p := e.View.TokenPause
	st := &PauseStatus{Level: "none", Nonce: p.Nonce, SinceMs: p.SinceMs, FullUntilMs: p.FullUntilMs}
	switch p.Kind {
	case 1:
		st.Level = "single"
	case 2:
		st.Level = "full"
	}
	next, err := loops.TokenPauseNext(ctx, e)
	failed.note("Token history", err)
	st.TokenNextAllowedMs = next
	why, at, err := loops.VaultPauseBlock(ctx, e)
	failed.note("vault pause", err)
	st.VaultBlock, st.VaultNextAtS = why, int64(at)
	out.Pause = st
}

func (s *Service) participation(ctx context.Context, e *loops.Env, out *Status, failed *unread) {
	if e.Ten.Rewards == nil || e.Ten.Token == nil || out.Relayer == nil {
		return
	}
	epoch, err := e.Ten.Token.Epoch(ctx)
	if !failed.note("Token epoch", err) || epoch.Epoch == 0 {
		return
	}
	a, err := e.Ten.Rewards.Accounting(ctx, epoch.Epoch-1)
	if !failed.note("Rewards", err) {
		return
	}
	p := &Participation{Epoch: epoch.Epoch - 1, Closed: a.Closed, Eligible: a.Eligible}
	for _, f := range out.Relayer.Flags {
		p.Flagged = p.Flagged || f.On && f.Reason == 1
	}
	out.Participation = p
}

// queue fills in the vault's queued claims that wait.
func (s *Service) queue(e *loops.Env, out *Status, failed *unread) {
	if n, sum, err := e.QueueWaiting(); failed.note("vault queue", err) && n > 0 {
		out.Queue = &QueueStatus{Waiting: n, USDC: loops.USDC(sum)}
	}
	if n, err := e.ClaimsWaiting(); failed.note("withdrawals", err) {
		out.ClaimsWaiting = n
	}
}

func (s *Service) money(ctx context.Context, e *loops.Env, out *Status, failed *unread, rec contracts.Relayer,
	found bool) {
	now := e.Clock.Now()
	if v, err := e.Chain.Balance(ctx, e.Self.NodeWallet); failed.note("node balance", err) {
		out.NodeCS = v.String()
	}
	if e.Submitter != nil {
		if v, err := e.Submitter.Balance(ctx); failed.note("submitter balance", err) {
			out.SubmitterPOL = pol(v)
		}
	}
	if found && e.Polygon != nil && rec.EvmWallet != (common.Address{}) {
		if v, err := e.Polygon.BalanceAt(ctx, rec.EvmWallet, nil); failed.note("wallet balance", err) {
			out.WalletPOL = pol(v)
		}
	}
	for window, into := range map[time.Duration]*string{24 * time.Hour: &out.FeesCS24h, 7 * 24 * time.Hour: &out.FeesCS7d} {
		if v, err := e.Store.FeesSince(now.Add(-window).UnixMilli()); failed.note("fees", err) {
			*into = v.String()
		}
	}
	at := e.View.NowMs
	if at == 0 {
		at = now.UnixMilli()
	}
	if n, fee, err := e.Store.TimedReads(uint64(at / (24 * time.Hour).Milliseconds())); failed.note("timed reads", err) {
		out.TimedReads, out.TimedFeesCS = n, fee.String()
	}
}

// Pending implements API.
func (s *Service) Pending(ctx context.Context) (Pending, error) {
	e, err := s.env()
	if err != nil {
		return Pending{}, err
	}
	return s.pendingOf(ctx, e), nil
}

func (s *Service) pendingOf(ctx context.Context, e *loops.Env) Pending {
	var out Pending
	var failed unread
	if e.Ten.Registry != nil && e.Ten.Tally != nil {
		list, err := e.Ten.Registry.Relayers(ctx)
		failed.note("Registry", err)
		for _, r := range list {
			if r.Status != contracts.RelayerApplied {
				continue
			}
			a := Application{ID: r.ID, VoteEndMs: r.VoteEndMs, OwnVote: ownVote(e, "application", r.ID)}
			if v, ok, err := e.Ten.Tally.Application(ctx, r.ID); failed.note("Tally", err) && ok {
				a.counted(v)
			}
			if s.opts.Links != nil {
				// never waited for: what is not read yet is read apart from this
				if subject, others, _, err := links.Select(list, r.ID, [32]byte{}); err == nil {
					a.Links = s.opts.Links.Line(subject, others)
				}
			}
			out.Applications = append(out.Applications, a)
		}
	}
	props, err := loops.Proposals(ctx, e)
	failed.note("Gov", err)
	for _, p := range props {
		out.Proposals = append(out.Proposals, Proposal{ID: p.ID, Kind: p.Kind, Key: p.Key, Value: p.Value,
			Status: p.Status, Yes: p.Yes, No: p.No, VotingEndMs: p.VotingEndMs, OwnVote: ownVote(e, "proposal", p.ID)})
	}
	if e.Pipe != nil {
		for _, c := range e.Pipe.Pending() {
			pc := PendingCert{Type: c.Type.Name(), Key: c.Key}
			for _, t := range c.Targets {
				pc.Targets = append(pc.Targets, PendingTarget{t.Target.String(), t.Signers, t.Need, t.State})
			}
			out.Certificates = append(out.Certificates, pc)
		}
	}
	out.Updates, err = loops.SignedNotApplied(ctx, e)
	failed.note("vault updates", err)
	if e.Ten.Exchange != nil {
		wallets := [][32]byte{e.Self.NodeWallet}
		if rec, ok, err := ownRecord(ctx, e); failed.note("Registry", err) && ok && rec.CsReturn != e.Self.NodeWallet {
			wallets = append(wallets, rec.CsReturn)
		}
		for _, w := range wallets {
			if v, err := e.Ten.Exchange.CsClaimable(ctx, w); failed.note("Exchange", err) && v > 0 {
				out.Claims = append(out.Claims, ClaimToDeliver{b58(w), v.String()})
			}
		}
	}
	out.Decisions, err = loops.PendingDecisions(ctx, e)
	failed.note("decisions", err)
	out.Bootstrap, err = loops.BootstrapWaiting(e)
	failed.note("bootstrap", err)
	out.Unread = failed
	return out
}

// voteReport keeps the votes this relayer sent by the operator's command.
func voteReport(what string, id uint64) string {
	return "ctl/vote/" + what + "/" + strconv.FormatUint(id, 10)
}

func ownVote(e *loops.Env, what string, id uint64) string {
	raw, ok, err := e.Store.Report(voteReport(what, id))
	var vote string
	if err != nil || !ok || json.Unmarshal(raw, &vote) != nil {
		return ""
	}
	return vote
}

// Alignment implements API.
func (s *Service) Alignment(ctx context.Context) ([]loops.Alignment, error) {
	e, err := s.env()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, readingLimit)
	defer cancel()
	out, err := loops.AlignmentReport(ctx, e)
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("control: %w", err)
	}
	return out, nil
}

// readingLimit bounds a command that reads a channel: one call for each certificate.
const readingLimit = 2 * time.Minute

// pol is wei in POL.
func pol(wei *big.Int) string {
	s := new(big.Rat).SetFrac(wei, big.NewInt(1e18)).FloatString(6)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

func uid() int { return os.Getuid() }

func join(parts []string) string { return strings.Join(parts, "; ") }
