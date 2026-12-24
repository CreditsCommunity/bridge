package loops_test

// A pause that is mined and not final yet, or that the vault is known to refuse, is not sent again (final review M-1).

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// latestNonce counts the looks at the pause nonce of the latest block, and can fail them.
type latestNonce struct {
	evm.VaultReader
	looks *int
	fail  *bool
}

func (v latestNonce) PauseNonceLatest(c context.Context, s common.Address) (uint64, error) {
	*v.looks++
	if *v.fail {
		<-c.Done()
		return 0, c.Err()
	}
	return v.VaultReader.(interface {
		PauseNonceLatest(context.Context, common.Address) (uint64, error)
	}).PauseNonceLatest(c, s)
}

// offering has e count the pauses it hands to its submitter.
func (e *env) offering() *[]evm.SignedUpdate {
	drop, offered := 0, &[]evm.SignedUpdate{}
	e.L.Submitter = pauser{Submitter: e.L.Submitter, drop: &drop, offered: offered}
	return offered
}

func TestAMinedPauseIsNotSentAgainBeforeItIsFinal(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	looks, fail := 0, true
	e.L.Vault = latestNonce{e.L.Vault, &looks, &fail}
	offered := e.offering()

	// the first pause waits for no look
	must(t, loops.PauseStep(ctx, e.L, true))
	if len(*offered) != 1 || looks != 0 {
		t.Fatal("offered:", len(*offered), "looks:", looks)
	}
	// mined, and not in the finalized block of e: every caller of the pause leaves it
	fail = false
	for range 3 {
		if err := loops.PauseStep(ctx, e.L, true); !errors.Is(err, loops.ErrPauseNotSigned) {
			t.Fatal(err)
		}
		must(t, loops.PauseFor(ctx, e.L, criticalFailure))
		must(t, loops.Repause(ctx, e.L))
	}
	if len(*offered) != 1 || looks == 0 {
		t.Fatal("offered again:", len(*offered), "looks:", looks)
	}
	// a look that fails holds nothing back
	fail = true
	_ = loops.PauseStep(ctx, e.L, true)
	if len(*offered) != 2 {
		t.Fatal("held back by a look that failed:", len(*offered))
	}
	// nor does a block that does not become final in 5 minutes
	fail = false
	c.W.Advance(4 * time.Minute)
	_ = loops.PauseStep(ctx, e.L, true)
	if len(*offered) != 2 {
		t.Fatal("offered before the 5 minutes were over")
	}
	c.W.Advance(time.Minute + time.Second)
	_ = loops.PauseStep(ctx, e.L, true)
	if len(*offered) != 3 {
		t.Fatal("held back for more than 5 minutes")
	}
}

// A pause that no block holds is offered every cycle, as before.
func TestAPauseNotMinedIsOfferedAgain(t *testing.T) {
	t.Parallel()
	_, e, _ := pausable(t)
	offered := e.offering()
	drop := 3
	e.L.Submitter = pauser{Submitter: e.L.Submitter.(pauser).Submitter, drop: &drop, offered: offered}
	for range 4 {
		_ = loops.PauseStep(ctx, e.L, true)
	}
	if len(*offered) != 4 {
		t.Fatal(len(*offered))
	}
}

// stateless answers the pause's nonce alone: the reads of the vault's state take longer than they are given.
type stateless struct{ slowVault }

func (v stateless) PauseNonce(c context.Context, s common.Address, block uint64) (uint64, error) {
	return v.VaultReader.PauseNonce(c, s, block)
}

// A standing critical failure and a slow source: the vault's state is never read in time, and a relayer that has paused
// does not send a pause that its 7 days refuse, cycle after cycle.
func TestASlowSourceDrawsNoDoomedPauses(t *testing.T) {
	t.Parallel()
	c, e, _ := pausable(t)
	real := e.L.Vault
	e.L.Vault = stateless{slowVault{real, -1}}
	offered := e.offering()
	// with nothing of its own known, it goes ahead
	must(t, loops.PauseFor(ctx, e.L, criticalFailure))
	if len(*offered) != 1 || !c.vaultPaused(t) {
		t.Fatal("the first pause:", len(*offered))
	}
	for range 3 {
		c.jump(t, time.Minute)
		e.refresh(t)
		must(t, loops.PauseFor(ctx, e.L, criticalFailure))
	}
	if len(*offered) != 1 {
		t.Fatal("doomed pauses:", len(*offered)-1)
	}
	// once the 7 days are over it goes ahead again
	c.jump(t, 8*day)
	e.refresh(t)
	_ = loops.PauseFor(ctx, e.L, criticalFailure)
	if len(*offered) != 2 {
		t.Fatal("held back after its 7 days:", len(*offered))
	}
}
