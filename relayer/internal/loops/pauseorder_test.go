package loops_test

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// inOrder are the relayers ids in the order of their pauses on this day: hash(node wallet, UTC day).
func (c *wcluster) inOrder(ids []int) []int {
	var day [8]byte
	binary.BigEndian.PutUint64(day[:], uint64(c.W.NowMs()/(24*time.Hour).Milliseconds()))
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b int) int {
		x, y := c.W.Identities[a].NodeWallet, c.W.Identities[b].NodeWallet
		return slices.Compare(crypto.Keccak256(x[:], day[:]), crypto.Keccak256(y[:], day[:]))
	})
	return out
}

// episode is the node wallets that paused the vault in the episode under way, and whether it is paused in full.
func (c *wcluster) episode(t *testing.T) (pausers int, full bool) {
	t.Helper()
	c.finalize()
	n := c.finalized(t)
	p, err := c.W.VaultReader().EpisodePausers(ctx, n)
	must(t, err)
	_, full, err = c.W.VaultReader().Paused(ctx, n)
	must(t, err)
	return len(p), full
}

// cycles is n watchdog runs of the relayers ids, every 15 s.
func (c *wcluster) cycles(t *testing.T, n int, ids ...int) {
	t.Helper()
	for range n {
		for _, i := range ids {
			watch(t, c.Envs[i])
		}
		c.jump(t, 15*time.Second)
	}
}

var all7 = []int{0, 1, 2, 3, 4, 5, 6}

// critical is seven relayers and a failure that pauses in full: csUSDC that no deposit backs.
func critical(t *testing.T) *wcluster {
	t.Helper()
	c := funded(t, 7)
	c.W.ForceMint(user(2), 1000*usd)
	return c
}

// One critical failure that all seven see in the same cycle: two pause at once, the full level is on within a minute
// and five keep their pause; each expiry takes one of them.
func TestPausesGoInOrder(t *testing.T) {
	t.Parallel()
	c := critical(t)
	c.cycles(t, 4, all7...)
	if n, full := c.episode(t); n != 2 || !full || c.pauseKind() != 2 {
		t.Fatal("after a minute:", n, "vault pauses, full", full, "Token", c.pauseKind())
	}
	for round, want := range []int{3, 4} {
		// an hour before the expiry nothing is spent
		c.jump(t, 71*time.Hour)
		c.cycles(t, 4, all7...)
		if n, full := c.episode(t); n != want-1 || !full {
			t.Fatal("renewal", round, "before the expiry:", n, full)
		}
		c.jump(t, time.Hour+time.Minute)
		c.cycles(t, 8, all7...)
		if n, full := c.episode(t); n != want || !full || c.pauseKind() != 2 {
			t.Fatal("renewal", round, "after the expiry:", n, "pauses, full", full, "Token", c.pauseKind())
		}
	}
}

// The two first in the order are silent: the others pause all the same, within 2 minutes.
func TestPauseWhenTheFirstInOrderAreSilent(t *testing.T) {
	t.Parallel()
	c := critical(t)
	rest := c.inOrder(all7)[2:]
	// one cycle: nobody of them is one of the first two
	for _, i := range rest {
		watch(t, c.Envs[i])
	}
	if n, _ := c.episode(t); n != 0 || c.pauseKind() != 0 {
		t.Fatal("paused out of turn:", n, c.pauseKind())
	}
	c.cycles(t, 9, rest...)
	if n, full := c.episode(t); n != 2 || !full || c.pauseKind() != 2 {
		t.Fatal("after 2 minutes:", n, full, c.pauseKind())
	}
}

// A second failure, or a restart, does not start the wait again.
func TestPauseWaitsOnce(t *testing.T) {
	t.Parallel()
	c := critical(t)
	last := c.inOrder(all7)[6]
	c.cycles(t, 4, last) // 60 s of its 2 minutes
	if n, _ := c.episode(t); n != 0 {
		t.Fatal("the last in order paused at once")
	}
	c.W.ForceMint(user(3), 1000*usd)
	c.Envs[last].start(t)
	c.cycles(t, 6, last)
	if n, _ := c.episode(t); n != 1 {
		t.Fatal("2 minutes after its first sight:", n)
	}
}

// blindVault says nothing of the other relayers' pauses.
type blindVault struct {
	evm.VaultReader
	me [32]byte
}

func (v blindVault) LastPauseByNodeWallet(ctx context.Context, w [32]byte, block uint64) (uint64, error) {
	if w != v.me {
		return 0, errors.New("no answer")
	}
	return v.VaultReader.LastPauseByNodeWallet(ctx, w, block)
}

// What cannot be read holds no pause back.
func TestPauseAtOnceWhenTheSetCannotBeRead(t *testing.T) {
	t.Parallel()
	c := critical(t)
	last := c.inOrder(all7)[6]
	e := c.Envs[last]
	e.L.Vault = blindVault{e.L.Vault, c.W.Identities[last].NodeWallet}
	// the first run only sees the mint: the failure needs depth
	c.cycles(t, 4, last)
	if n, _ := c.episode(t); n != 1 {
		t.Fatal("not paused:", n)
	}
}

// unfinalVault shows the finalized state as not paused and the latest block as paused.
type unfinalVault struct{ evm.VaultReader }

func (unfinalVault) PausedLatest(context.Context) (bool, bool, error) { return true, false, nil }

// After its wait a relayer that sees a pause in the latest block waits for the next finalized block, and no longer.
func TestPauseSeenInTheLatestBlockWaitsForOneFinalizedBlock(t *testing.T) {
	t.Parallel()
	c := newWithdrawals(t, 7, 100*usd)
	e := c.Envs[c.inOrder(all7)[2]] // rank 2: 30 s
	offered, drop := []evm.SignedUpdate{}, 100
	e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: &offered}
	e.L.Vault = unfinalVault{e.L.Vault}
	repause := func() {
		e.refresh(t)
		must(t, loops.Repause(ctx, e.L))
	}
	repause()
	c.jump(t, 31*time.Second)
	repause()
	repause() // the same finalized block
	if len(offered) != 0 {
		t.Fatal("offered", strconv.Itoa(len(offered)))
	}
	c.jump(t, 10*time.Second)
	repause()
	if len(offered) != 1 {
		t.Fatal("not offered at the next finalized block", len(offered))
	}
}

// readToken counts the reads of Token's pause.
type readToken struct {
	contracts.Token
	reads *int
}

func (c readToken) Pause(ctx context.Context) (contracts.PauseState, error) {
	*c.reads++
	return c.Token.Pause(ctx)
}

// A rank that waits reads nothing that its pause would read: its step returns and the cycle goes on.
func TestPauseReadsNothingWhileItWaits(t *testing.T) {
	t.Parallel()
	c := critical(t)
	e := c.Envs[c.inOrder(all7)[6]]
	reads := 0
	e.L.Ten.Token = readToken{e.L.Ten.Token, &reads}
	for range 3 {
		token := e.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58.Encode(token[:])
		e.refresh(t)
		before := reads
		must(t, loops.WatchdogStep(ctx, e.L))
		if reads != before {
			t.Fatal("read while it waits:", reads-before)
		}
		c.jump(t, 15*time.Second)
	}
	if e.L.WatchdogOK || c.pauseKind() != 0 {
		t.Fatal("no failure seen, or paused out of turn", e.L.Alarms, c.pauseKind())
	}
}

// tokenPauses are the pauses of Token that succeeded: the contract accepts every one of an instant and counts each as
// that wallet's pause for 7 days.
func (c *wcluster) tokenPauses(t *testing.T) int {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetToken), 0, 100)
	must(t, err)
	n := 0
	for _, r := range rows {
		if r.Method == "pause" && r.Succeeded() {
			n++
		}
	}
	return n
}

// A mint mismatch that all seven see in the same cycle, the escalation included: two pause, five keep theirs, and one
// renews the full level in its last hour for as long as the mismatch lasts.
func TestPausesOfAMintMismatchGoInOrder(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	c.W.ForceMintConflict(0)
	c.cycles(t, 4, all7...)
	if n := c.tokenPauses(t); n != 2 || c.pauseKind() != 2 {
		t.Fatal("after a minute:", n, "Token pauses, level", c.pauseKind())
	}
	for round, want := range []int{3, 4} {
		until := c.W.PauseState().FullUntilMs
		c.jump(t, time.Duration(until-c.W.NowMs())*time.Millisecond-time.Hour-2*time.Minute)
		c.cycles(t, 2, all7...)
		if n := c.tokenPauses(t); n != want-1 {
			t.Fatal("renewal", round, "before the last hour:", n)
		}
		c.jump(t, 3*time.Minute)
		c.cycles(t, 8, all7...)
		if n := c.tokenPauses(t); n != want || c.pauseKind() != 2 || c.W.PauseState().FullUntilMs <= until {
			t.Fatal("renewal", round, "in the last hour:", n, c.W.PauseState())
		}
	}
}
