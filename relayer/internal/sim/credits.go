package sim

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The Credits chain: blocks are virtual, computed from the clock, so a month passes at no cost.

const creditsBase = int64(1_000_000) // the head at Start

func (w *World) headSeq() int64 {
	now := w.Clock.Now()
	if w.frozen != nil {
		now = *w.frozen
	}
	d := now.Sub(w.start)
	n := int64(d / w.opts.CreditsBlock)
	if d < 0 && d%w.opts.CreditsBlock != 0 {
		n--
	}
	return creditsBase + n
}

func (w *World) blockTimeMs(seq int64) int64 {
	return w.start.Add(time.Duration(seq-creditsBase) * w.opts.CreditsBlock).UnixMilli()
}

func (w *World) headTimeMs() int64 { return w.blockTimeMs(w.headSeq()) }

// blockHash is unique for a block and its replacements. It is not a digest: an acceptance scenario reads millions of
// blocks (a day of them for every participation report).
func (w *World) blockHash(seq int64) []byte {
	b := make([]byte, 32)
	copy(b, "credits block")
	binary.BigEndian.PutUint64(b[16:], uint64(seq))
	binary.BigEndian.PutUint64(b[24:], uint64(w.replaced[seq]))
	return b
}

type chain struct{ w *World }

var _ credits.Chain = chain{}

// Chain is the node of the simulated Credits network.
func (w *World) Chain() credits.Chain { return chain{w} }

func (c chain) Sync(context.Context) (credits.SyncInfo, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	h := c.w.headSeq()
	return credits.SyncInfo{LastBlock: h, CurrRound: h}, nil
}

func (w *World) block(seq int64) credits.Block {
	var prev []byte
	if seq > 0 {
		prev = w.blockHash(seq - 1)
	}
	b := credits.Block{Seq: seq, Hash: w.blockHash(seq), PrevHash: prev, TimeMs: w.blockTimeMs(seq),
		Writer: w.Identities[int(seq%int64(len(w.Identities)))].NodeWallet}
	b.Confidants = w.confidants                            // no reader changes it
	b.RealTrusted = ^uint64(0) >> (64 - len(b.Confidants)) // all of them took part
	return b
}

func (c chain) Block(_ context.Context, seq int64) (credits.Block, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if seq < 0 || seq > c.w.headSeq() {
		return credits.Block{}, fmt.Errorf("%w: block %d", credits.ErrNotFound, seq)
	}
	return c.w.block(seq), nil
}

func (c chain) Blocks(_ context.Context, from int64, limit int) ([]credits.Block, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	return c.w.blocks(from, limit)
}

func (w *World) blocks(from int64, limit int) ([]credits.Block, error) {
	if from < 0 || limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("sim: blocks from %d, limit %d", from, limit)
	}
	var out []credits.Block
	for seq := min(from, w.headSeq()); seq >= 0 && len(out) < limit; seq-- {
		out = append(out, w.block(seq))
	}
	return out, nil
}

// SetDelegations sets the incoming delegations of wallet.
func (w *World) SetDelegations(wallet [32]byte, d []credits.Delegation) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.delegations[wallet] = slices.Clone(d)
}

func (c chain) Delegations(_ context.Context, wallet [32]byte) ([]credits.Delegation, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	return slices.Clone(c.w.delegations[wallet]), nil
}

// SetBalance sets the CS of wallet.
func (w *World) SetBalance(wallet [32]byte, v units.CS) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cs[wallet] = int64(v)
}

func (c chain) Balance(_ context.Context, wallet [32]byte) (units.CS, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	return units.CS(c.w.cs[wallet]), nil
}

func (c chain) ContractTxs(_ context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	return c.w.contractTxs(contract, offset, limit)
}

func (w *World) contractTxs(contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if offset < 0 || limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("sim: transactions from %d, limit %d", offset, limit)
	}
	all, head := w.txs[contract], w.headSeq()
	var out []credits.ContractTx
	skip := offset
	for i := len(all) - 1; i >= 0 && int64(len(out)) < limit; i-- {
		row := all[i]
		if row.ID.Seq > head {
			continue // a state row not yet on the chain
		}
		if skip > 0 {
			skip--
			continue
		}
		if row.Kind != credits.KindState && row.StateTx.Seq > head {
			row.State, row.StateTx = credits.StatePending, credits.TxID{}
		}
		out = append(out, row)
	}
	return out, nil
}

// record adds a call to the history of the contract in the head block, and its state row in the next one, as on the
// network: until that block the call has no outcome.
func (w *World) record(t cert.Target, from [32]byte, tx txInfo, ok bool, fee int64) {
	seq := w.headSeq()
	addr := w.addrs[t]
	row := credits.ContractTx{ID: w.newTxID(seq), Kind: credits.KindCall, Source: from, Target: addr, Method: tx.method,
		Params: append([]*general.Variant(nil), tx.params...), State: credits.StateFailed, TimeMs: w.blockTimeMs(seq),
		FeeCS: units.CS(fee)}
	if tx.data != nil {
		row.Kind, row.Method, row.UserFields = credits.KindTransfer, "", tx.data
		row.Amount = general.Amount{Integral: int32(tx.amount / 1_000_000), Fraction: (tx.amount % 1_000_000) * 1_000_000_000_000}
	}
	state := credits.ContractTx{ID: w.newTxID(seq + 1), Kind: credits.KindState, Source: addr, Target: addr, Success: ok,
		StartTx: row.ID, TimeMs: w.blockTimeMs(seq + 1), Return: tx.answer}
	if ok {
		row.State = credits.StateSuccess
	}
	row.StateTx = state.ID
	w.addRow(addr, row)
	w.addRow(addr, state)
}

// newTxID is the next free place in block seq: the states of the calls of a block come first in the next one.
func (w *World) newTxID(seq int64) credits.TxID {
	id := credits.TxID{Seq: seq, Index: w.txNext[seq]}
	w.txNext[seq]++
	return id
}

// addRow keeps the history of a contract in chain order.
func (w *World) addRow(addr [32]byte, row credits.ContractTx) {
	rows := w.txs[addr]
	i, _ := slices.BinarySearchFunc(rows, row.ID, func(x credits.ContractTx, id credits.TxID) int {
		return cmp.Or(cmp.Compare(x.ID.Seq, id.Seq), cmp.Compare(x.ID.Index, id.Index))
	})
	w.txs[addr] = slices.Insert(rows, i, row)
}
