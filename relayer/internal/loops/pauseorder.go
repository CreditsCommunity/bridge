package loops

// The order of the relayers' pauses (spec 8.9, D16). Every watchdog sees a critical failure in the same cycle and reads
// "not paused" in the same block: if all signed at once, the full level would get no renewal. So the members that can
// still pause on a chain are sorted by a hash of their node wallet and the day, the first ones pause at once, as many as
// bring the chain to the level the failure wants (full for a critical one, paused for any other), and each later one waits its turn, then reads again. What cannot be read makes
// this relayer the first: a doubt never holds a pause back.

import (
	"bytes"
	"context"
	"encoding/binary"
	"maps"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

const (
	// turnStep is the wait between one rank and the next, turnSteps the most of them: 2 minutes.
	turnStep  = 30 * time.Second
	turnSteps = 4
	// turnForget is how long after the last look a first sight is no longer of the same need.
	turnForget = 10 * time.Minute
	// turnLook bounds the reads that find this relayer's rank.
	turnLook = 2 * time.Second
	// unfoundedReason is Token's flag of a pauser whose pause was voted unfounded: it cannot pause for 30 days.
	unfoundedReason = 16

	// kept per chain: when this relayer first and last saw the chain need its pause, and on the vault the finalized
	// block, plus one, that a pause seen only in the latest block made it wait for
	turnToken = "pauseTurn.token"
	turnVault = "pauseTurn.vault"
	// turnOnce ends the name under which the need of a failure that is not critical is kept: the two are seen apart
	turnOnce = ".once"
)

// latestPause reads the vault's pause in the latest block, not yet final; the reader of the vault is one.
type latestPause interface {
	PausedLatest(ctx context.Context) (paused, full bool, err error)
}

func pauseLevel(paused, full bool) int {
	switch {
	case full:
		return 2
	case paused:
		return 1
	}
	return 0
}

// sight is how long this relayer has seen the chain need its pause. It is kept in the store, so that neither a restart
// nor a further failure starts the wait again. A store that fails answers more than any wait.
func (e *Env) sight(chain string) time.Duration {
	now := uint64(e.Clock.Now().UnixMilli())
	first, err1 := e.Store.Cursor(chain + ".first")
	seen, err2 := e.Store.Cursor(chain + ".seen")
	if err1 != nil || err2 != nil {
		return time.Hour
	}
	// "long after" allows for a slow cycle: a wait that is under way is never started again
	forget := max(turnForget, 4*e.Cfg.Relayer.CycleInterval.Duration)
	if first == 0 || first > now || now-seen > uint64(forget.Milliseconds()) {
		first = now
		if e.Store.SetCursor(chain+".first", first) != nil || e.Store.SetCursor(chain+".defer", 0) != nil {
			return time.Hour
		}
	}
	if e.Store.SetCursor(chain+".seen", now) != nil {
		return time.Hour
	}
	return time.Duration(now-first) * time.Millisecond
}

// forgetSight: the chain is at the full level. When that ends, the need is a new one.
func (e *Env) forgetSight(chain string) {
	if err := e.Store.SetCursor(chain+".first", 0); err != nil {
		e.log().Warn("pause order", "error", err)
	}
}

// wanted is the level a failure wants a chain at, and the name its need is kept under.
func wanted(chain string, critical bool) (int, string) {
	if critical {
		return tokenPauseFull, chain
	}
	return tokenPauseSingle, chain + turnOnce
}

// turnCome says whether a relayer of rank may pause after seeing the need for since, when needed pauses bring the chain
// to its level.
func turnCome(rank, needed int, since time.Duration) bool {
	return rank < needed || since >= time.Duration(min(rank-needed+1, turnSteps))*turnStep
}

// pauseRank is this relayer's place among the members that can still pause, by hash(node wallet, UTC day of nowMs); 0
// if it cannot be told or this relayer is none of them. eligible is asked only of those ahead, until the place makes no difference any more.
func pauseRank(members [][32]byte, me [32]byte, nowMs int64, needed int,
	eligible func([32]byte) (bool, error)) int {
	if !slices.Contains(members, me) {
		return 0
	}
	var day [8]byte
	binary.BigEndian.PutUint64(day[:], uint64(nowMs/(24*time.Hour).Milliseconds()))
	place := func(w [32]byte) []byte { return crypto.Keccak256(w[:], day[:]) }
	mine, rank := place(me), 0
	for _, w := range members {
		if w == me || bytes.Compare(place(w), mine) > 0 {
			continue
		}
		ok, err := eligible(w)
		if err != nil {
			return 0
		}
		if ok {
			rank++
		}
		if rank >= needed+turnSteps-1 {
			break
		}
	}
	return rank
}

// vaultTurn says whether a pause of the vault is this relayer's to sign now.
func (e *Env) vaultTurn(ctx context.Context, critical bool) bool {
	if e.Vault == nil || e.Finalized == nil {
		return true
	}
	ctx, cancel := e.bound(ctx, turnLook)
	defer cancel()
	block, now := e.Finalized.Number.Uint64(), e.Finalized.Time
	paused, full, err := e.Vault.Paused(ctx, block)
	if err != nil {
		return true
	}
	level := pauseLevel(paused, full)
	want, chain := wanted(turnVault, critical)
	if level >= want {
		e.forgetSight(chain)
		return critical // full: no pause is signed then (mayPause)
	}
	needed, since := want-level, e.sight(chain)
	rank := e.vaultRank(ctx, paused, block, now, needed)
	e.vaultRankSeen = rank
	if rank < needed {
		return true
	}
	if !turnCome(rank, needed, since) {
		return false
	}
	// it waited: a pause in the latest block may be the one it would add. It waits for the next finalized block, once.
	latest, ok := e.Vault.(latestPause)
	if !ok || since >= turnSteps*turnStep {
		return true
	}
	p, f, err := latest.PausedLatest(ctx)
	if err != nil || pauseLevel(p, f) <= level {
		return true
	}
	noted, err := e.Store.Cursor(chain + ".defer")
	switch {
	case err != nil:
		return true
	case noted == 0:
		return e.Store.SetCursor(chain+".defer", block+1) != nil
	}
	return block >= noted
}

func (e *Env) vaultRank(ctx context.Context, paused bool, block, now uint64, needed int) int {
	_, signers, err := e.Vault.Signers(ctx, block)
	if err != nil {
		return 0
	}
	// whose each signer is: every copy, as the vault's set may be behind the Registry's or ahead of another
	nodes, named := map[common.Address][32]byte{}, false
	for _, t := range []cert.Target{cert.TargetRegistry, cert.TargetToken, cert.TargetBonds, cert.TargetCustody} {
		for _, m := range e.View.Copies[t].Members {
			nodes[m.Signer] = m.NodeWallet
			named = named || m.NodeWallet == e.Self.NodeWallet
		}
	}
	if len(nodes) == 0 {
		return 0 // no copy read: there is no order
	}
	// one that no copy names, a member that left while the vault is behind, cannot be placed: nobody waits for it, and
	// it pauses after every turn
	if !named {
		return needed + turnSteps - 1
	}
	var members [][32]byte
	for _, s := range signers {
		if w, ok := nodes[s]; ok {
			members = append(members, w)
		}
	}
	var pausers [][32]byte
	if paused {
		if pausers, err = e.Vault.EpisodePausers(ctx, block); err != nil {
			return 0
		}
	}
	return pauseRank(members, e.Self.NodeWallet, int64(now)*1000, needed, func(w [32]byte) (bool, error) {
		last, err := e.Vault.LastPauseByNodeWallet(ctx, w, block)
		if err != nil {
			return false, err
		}
		banned, err := e.Vault.PauseBannedUntil(ctx, w, block)
		if err != nil {
			return false, err
		}
		return (last == 0 || now >= last+pauseWait) && now >= banned && !slices.Contains(pausers, w), nil
	})
}

// tokenTurn says whether a pause of Token is this relayer's to send, at the node's time now. It goes by the
// state Refresh read this cycle, so that a waiting rank reads nothing that a pause reads. A mint mismatch renews in the
// last hour of the full level.
func (e *Env) tokenTurn(ctx context.Context, critical, mismatch bool, now int64) bool {
	// Token refuses the pause of one that is not in its set. The view is of this cycle or empty: after a Refresh that
	// failed no set holds a pause back
	if m := e.View.Copies[cert.TargetToken].Members; len(m) > 0 &&
		!slices.ContainsFunc(m, func(x cert.Member) bool { return x.NodeWallet == e.Self.NodeWallet }) {
		return false
	}
	if e.View.NowMs == 0 {
		return true
	}
	p := e.View.TokenPause
	level := int(p.Kind)
	if level == tokenPauseFull && mismatch && (now == 0 || p.FullUntilMs-now <= renewWithin.Milliseconds()) {
		level = tokenPauseSingle
	}
	want, chain := wanted(turnToken, critical)
	if level >= want {
		e.forgetSight(chain)
		return true // the state is read again, and nothing is sent
	}
	needed, since := want-level, e.sight(chain)
	e.tokenRankSeen = e.tokenRank(ctx, p, now, needed)
	return turnCome(e.tokenRankSeen, needed, since)
}

func (e *Env) tokenRank(ctx context.Context, p contracts.PauseState, now int64, needed int) int {
	var members [][32]byte
	for _, m := range e.View.Copies[cert.TargetToken].Members {
		members = append(members, m.NodeWallet)
	}
	if now == 0 || len(members) == 0 {
		return 0
	}
	look, cancel := e.bound(credits.Urgent(ctx), turnLook)
	recent := e.tokenPausers(look, now)
	cancel()
	ctx, cancel = e.bound(credits.Urgent(ctx), turnLook)
	defer cancel()
	// one not known to be out is counted: it costs a turn of 30 s, and the contract refuses the ineligible
	return pauseRank(members, e.Self.NodeWallet, now, needed, func(w [32]byte) (bool, error) {
		if recent[w] || p.HasBy && p.By == w || p.HasSecond && p.Second == w {
			return false, nil
		}
		flag, err := e.Ten.Token.Flag(ctx, w, unfoundedReason)
		return err != nil || !flag.On, nil
	})
}

// pausersSeen is what is kept of Token's history for the order: its newest block at the last look, and the wallets seen
// to pause.
type pausersSeen struct {
	Top int64                 `json:"top"`
	By  map[string]pauserSeen `json:"by,omitempty"`
}

type pauserSeen struct {
	Ms  int64 `json:"ms"`
	Seq int64 `json:"seq"`
}

const pausersReport = "pause/pausers"

// tokenPausers are the wallets known to have paused Token with success within 7 days. Only the rows since the last look
// are read, GiveUpBlocks of them again, so that a call that landed late is seen and one of a replaced block goes. A
// history longer than is read, or not read in time, adds what it showed.
func (e *Env) tokenPausers(ctx context.Context, now int64) map[[32]byte]bool {
	var kept pausersSeen
	if err := e.load(pausersReport, &kept); err != nil {
		e.log().Warn("pause order", "error", err)
		kept = pausersSeen{}
	}
	token := key32(e.Cfg.Contracts.Token)
	week := now - pauseCooldown.Milliseconds()
	floor := max(kept.Top-credits.GiveUpBlocks, 0)
	found := map[string]pauserSeen{}
	top, low, complete := int64(0), int64(-1), false
	for page := int64(0); page < pauseScanPages && !complete; page++ {
		rows, err := e.Chain.ContractTxs(ctx, token, page*wdPage, wdPage)
		if err != nil {
			break
		}
		complete = len(rows) < wdPage
		for _, row := range rows {
			top = max(top, row.ID.Seq)
			if row.TimeMs != 0 && row.TimeMs < week || row.ID.Seq < floor {
				complete = true
				break
			}
			low = row.ID.Seq
			who := base58.Encode(row.Source[:])
			if _, newer := found[who]; !newer && row.Method == "pause" && row.Succeeded() {
				ms := row.TimeMs
				if ms == 0 {
					ms = now
				}
				found[who] = pauserSeen{ms, row.ID.Seq}
			}
		}
	}
	// what was read through replaces what was kept of it
	from := floor
	if !complete {
		from = low + 1
	}
	maps.DeleteFunc(kept.By, func(_ string, x pauserSeen) bool {
		return x.Ms < week || (complete || low >= 0) && x.Seq >= from
	})
	if kept.By == nil {
		kept.By = map[string]pauserSeen{}
	}
	maps.Copy(kept.By, found)
	if top > 0 {
		kept.Top = top
	}
	if err := e.save(pausersReport, kept); err != nil {
		e.log().Warn("pause order", "error", err)
	}
	out := map[[32]byte]bool{}
	for who, x := range kept.By {
		if w, err := base58.Decode(who); err == nil && len(w) == 32 && x.Ms >= week {
			out[[32]byte(w)] = true
		}
	}
	return out
}

// Repause offers the vault pause again for a failure the last run that ended found, in this relayer's turn and with
// that failure's class.
func Repause(ctx context.Context, e *Env) error {
	// what is not known to be otherwise is critical
	not, err := e.Store.Flag(watchdogNotCritical)
	critical := err != nil || !not
	e.pauseWhy = "watchdog:again"
	if !e.vaultTurn(ctx, critical) {
		return nil
	}
	signed, err := preparePause(ctx, e, critical)
	if err != nil {
		return benign(err)
	}
	return benign(e.sendSaying(ctx, signed)())
}
