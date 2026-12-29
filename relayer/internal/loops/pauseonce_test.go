package loops_test

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/mr-tron/base58"
)

// pauses is one run of the relayers ids that all find the failure f, each reading before any pause of the run shows on
// Polygon.
func (c *wcluster) pauses(t *testing.T, critical bool, ids ...int) {
	t.Helper()
	for _, i := range ids {
		e := c.Envs[i]
		token := e.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58.Encode(token[:])
		e.refresh(t)
		must(t, loops.PauseFor(ctx, e.L, []loops.Failure{{Check: "unbonded", Critical: critical}}))
	}
}

// The same pause order for both classes (spec 8.9): a failure that is not critical takes one pause a chain, at once by
// the first in the order and, when it is silent, within 2 minutes by the next; a critical one takes two.
func TestPausesOfEitherClassGoInOrder(t *testing.T) {
	for _, k := range []struct {
		name          string
		critical      bool
		pauses, level int
		full          bool
		silent        int // the first in order that never run
	}{
		{"not critical", false, 1, 1, false, 0},
		{"not critical, the first silent", false, 1, 1, false, 1},
		{"critical", true, 2, 2, true, 0},
		{"critical, the first two silent", true, 2, 2, true, 2},
	} {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			c := funded(t, 7)
			ids := c.inOrder(all7)[k.silent:]
			c.pauses(t, k.critical, ids...)
			c.jump(t, 15*time.Second)
			if n := c.tokenPauses(t); k.silent == 0 && n != k.pauses {
				t.Fatal("at once:", n)
			}
			for range 9 {
				c.jump(t, 15*time.Second)
				c.pauses(t, k.critical, ids...)
			}
			pausers, full := c.episode(t)
			if n := c.tokenPauses(t); n != k.pauses || int(c.pauseKind()) != k.level || pausers != k.pauses || full != k.full {
				t.Fatal("Token", n, "level", c.pauseKind(), "vault", pausers, full)
			}
		})
	}
}

// The vault's pause offered again keeps the class of the failure: one that is not critical adds none to a paused vault.
func TestRepauseKeepsTheClass(t *testing.T) {
	for _, critical := range []bool{false, true} {
		t.Run(map[bool]string{true: "critical", false: "not critical"}[critical], func(t *testing.T) {
			t.Parallel()
			c := funded(t, 7)
			order := c.inOrder(all7)
			c.pauses(t, false, order[0])
			e := c.Envs[order[1]]
			must(t, e.L.Store.SetFlag("watchdogNotCritical", !critical))
			for range 10 {
				c.jump(t, 15*time.Second)
				c.finalize()
				e.refresh(t)
				must(t, loops.Repause(context.Background(), e.L))
			}
			want := 1
			if critical {
				want = 2
			}
			if n, _ := c.episode(t); n != want {
				t.Fatal("vault pauses", n)
			}
		})
	}
}

// longChain is a node whose history of Token has strangers' rows above those of the test.
type longChain struct {
	credits.Chain
	flood int64
	seq   int64
	now   func() int64
}

func (c *longChain) ContractTxs(x context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	var out []credits.ContractTx
	i := offset
	for ; i < offset+limit && i < c.flood; i++ {
		out = append(out, credits.ContractTx{ID: credits.TxID{Seq: c.seq, Index: int32(c.flood - i)},
			Kind: credits.KindCall, Source: [32]byte{9: 9}, TimeMs: c.now()})
	}
	if i == offset+limit {
		return out, nil
	}
	rows, err := c.Chain.ContractTxs(x, contract, max(offset-c.flood, 0), offset+limit-i)
	return append(out, rows...), err
}

// Token's history longer than is read does not put everybody first: the order holds.
func TestPausesGoInOrderWithALongTokenHistory(t *testing.T) {
	t.Parallel()
	c := funded(t, 7)
	for _, e := range c.Envs {
		e.L.Chain = &longChain{Chain: e.L.Chain, flood: 5100, seq: 1 << 30, now: c.W.NowMs}
	}
	c.W.ForceMintConflict(0)
	c.cycles(t, 4, all7...)
	if n := c.tokenPauses(t); n != 2 || c.pauseKind() != 2 {
		t.Fatal("after a minute:", n, "Token pauses, level", c.pauseKind())
	}
}
