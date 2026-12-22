package sim

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The Credits chain: blocks are virtual, computed from the clock, so a month passes at no cost.

const creditsBase = int64(1_000_000) // the head at Start

func (w *World) headSeq() int64 {
	d := w.Clock.Now().Sub(w.start)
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

func (w *World) blockHash(seq int64) []byte {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:], uint64(seq))
	binary.BigEndian.PutUint64(b[8:], uint64(w.replaced[seq]))
	return crypto.Keccak256([]byte("credits block"), b[:])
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
	for i := range min(len(w.Identities), 64) {
		b.Confidants = append(b.Confidants, w.Identities[i].NodeWallet)
	}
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
	if from < 0 || limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("sim: blocks from %d, limit %d", from, limit)
	}
	var out []credits.Block
	for seq := min(from, c.w.headSeq()); seq >= 0 && len(out) < limit; seq-- {
		out = append(out, c.w.block(seq))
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
	if offset < 0 || limit <= 0 || limit > 100 {
		return nil, fmt.Errorf("sim: transactions from %d, limit %d", offset, limit)
	}
	all := c.w.txs[contract]
	var out []credits.ContractTx
	for i := int64(len(all)) - 1 - offset; i >= 0 && int64(len(out)) < limit; i-- {
		out = append(out, all[i])
	}
	return out, nil
}

// record adds a call to the history of the contract, in the head block.
func (w *World) record(t cert.Target, from [32]byte, tx txInfo, ok bool, fee int64) {
	seq := w.headSeq()
	if seq != w.txSeq {
		w.txSeq, w.txIndex = seq, 0
	}
	addr := w.addrs[t]
	row := credits.ContractTx{ID: credits.TxID{Seq: seq, Index: w.txIndex}, Kind: credits.KindCall, Source: from,
		Target: addr, Method: tx.method, Params: append([]*general.Variant(nil), tx.params...),
		State: credits.StateFailed, TimeMs: w.blockTimeMs(seq), FeeCS: units.CS(fee)}
	if tx.data != nil {
		row.Kind, row.Method, row.UserFields = credits.KindTransfer, "", tx.data
		row.Amount = general.Amount{Integral: int32(tx.amount / 1_000_000), Fraction: (tx.amount % 1_000_000) * 1_000_000_000_000}
	}
	if ok {
		row.State, row.StateTx = credits.StateSuccess, row.ID
	}
	w.txIndex++
	w.txs[addr] = append(w.txs[addr], row)
}
