package loops_test

// The watchdog compares the Credits readings with Polygon as it was at the node's head: a run that takes long does not
// find the finalized block too new for it.

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// slowToken runs during once, at the first reading of Token's copy set: a check that takes long.
type slowToken struct {
	contracts.Token
	during *func()
}

func (s slowToken) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	if f := *s.during; f != nil {
		*s.during = nil
		f()
	}
	return s.Token.CopySet(ctx, nonce)
}

// valuesBlocks are the blocks at which the vault's values were read.
type valuesBlocks struct {
	evm.VaultReader
	evm.VaultMembers
	read *[]uint64
}

func (v valuesBlocks) Values(ctx context.Context, block uint64) (cert.VaultValues, error) {
	*v.read = append(*v.read, block)
	return v.VaultReader.Values(ctx, block)
}

// slowRun is a watchdog run of relayer 0 whose first reading takes what during does, after the head was read.
func slowRun(t *testing.T, c *wdCluster, during func()) (found []loops.Failure, err error) {
	t.Helper()
	e := c.Envs[0]
	must(t, e.L.Refresh(ctx))
	hook := during
	full := e.L.Ten.Token
	e.L.Ten.Token = slowToken{full, &hook}
	defer func() { e.L.Ten.Token = full }()
	found, err = loops.RunWatchdog(ctx, e.L)
	if hook != nil {
		t.Fatal("the slow reading did not happen")
	}
	return found, err
}

func TestSlowWatchdogRunGivesAVerdict(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	var read []uint64
	full := e.L.Vault
	e.L.Vault = valuesBlocks{full, full.(evm.VaultMembers), &read}
	found, err := slowRun(t, c, func() { c.W.Advance(40 * time.Second) })
	if err != nil || len(found) != 0 {
		t.Fatalf("%v %+v", err, found)
	}
	if len(read) == 0 {
		t.Fatal("the vault was not read")
	}
	for _, n := range read {
		h, err := c.W.Source(0).HeaderByNumber(ctx, new(big.Int).SetUint64(n))
		must(t, err)
		if over := int64(h.Time)*1000 - e.L.Health.HeadTimeMs; over > 10_000 {
			t.Fatalf("block %d is %d ms after the node's head", n, over)
		}
	}
}

func TestWatchdogOfANodeFarBehindGivesNoVerdict(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	found, err := slowRun(t, c, func() { c.W.Advance(3 * time.Minute) })
	if err == nil || !strings.Contains(err.Error(), "behind Polygon") || len(found) != 0 {
		t.Fatalf("%v %+v", err, found)
	}
}

// A false claim in a block the step back leaves out is found by the next run.
func TestClaimLeftOutByTheStepBackIsFoundNext(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	claim := eip712.Claim{WithdrawalID: 7, To: evmUser, Amount: newBig(1_000_000)}
	found, err := slowRun(t, c, func() {
		c.W.Advance(30 * time.Second)
		must(t, c.W.Claim(claim, c.W.SignClaim(claim, 0, 1, 2)))
		c.W.Advance(10 * time.Second)
	})
	if err != nil || len(found) != 0 {
		t.Fatalf("%v %+v", err, found)
	}
	e := c.Envs[0]
	c.judged(t, e)
	if !slices.Contains(checksOf(t, e), "unknown-claim") || c.pauseKind() == 0 {
		t.Fatalf("%v %v", checksOf(t, e), e.L.Alarms)
	}
}

// olderMissing is a source that has no block before the newest finalized one.
type olderMissing struct{ evm.Source }

func (s olderMissing) HeaderByNumber(ctx context.Context, n *big.Int) (*types.Header, error) {
	final, err := s.FinalizedHeader(ctx)
	if err != nil {
		return nil, err
	}
	if n.Cmp(final.Number) < 0 {
		return nil, ethereum.NotFound
	}
	return s.Source.HeaderByNumber(ctx, n)
}

func TestStepBackNeedsTheBlockFromBothSources(t *testing.T) {
	t.Parallel()
	c := funded(t, 3)
	e := c.Envs[0]
	m, err := evm.NewMulti([]evm.Source{c.W.Source(0), olderMissing{c.W.Source(1)}})
	must(t, err)
	full := e.L.Polygon
	found, err := slowRun(t, c, func() {
		c.W.Advance(40 * time.Second)
		e.L.Polygon = m
	})
	e.L.Polygon = full
	if err == nil || strings.Contains(err.Error(), "behind Polygon") || len(found) != 0 {
		t.Fatalf("%v %+v", err, found)
	}
}
