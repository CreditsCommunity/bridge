package sim

import (
	"context"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Mint as an identity calls it.

// ---- view ----------------------------------------------------------------------------------

type mintView struct{ contractView }

var _ contracts.Mint = (*mintView)(nil)

// Mint is CsUsdcMint as identity i calls it.
func (w *World) Mint(i int) contracts.Mint { return &mintView{contractView{w, i, cert.TargetMint}} }

func (v *mintView) read(fn func(m *mintModel)) {
	defer v.lock()()
	fn(v.w.mint())
}

// mintArgs are the parameters of mint and reportMintSigs, as the adapter sends them.
func mintArgs(f cert.Fact, sigs [][65]byte) ([]*general.Variant, error) {
	if f.Type != cert.Mint {
		return nil, errNotMint
	}
	text, err := sigsArg(sigs)
	if err != nil {
		return nil, err
	}
	if _, err := cert.Parse(cert.Mint, f.FieldsText(), f.Payload); err != nil {
		return nil, err
	}
	id, err := longArg(num(f, 0))
	if err != nil {
		return nil, err
	}
	return []*general.Variant{id, credits.VString(b58(word(f, 1))), credits.VDecimal(units.CsUSDC(amt(f, 2)).String()),
		credits.VDecimal(units.Price(amt(f, 3)).String()), credits.VString(f.Fields[4]), text}, nil
}

func (v *mintView) Mint(_ context.Context, f cert.Fact, sigs [][65]byte) error {
	args, err := mintArgs(f, sigs)
	if err != nil {
		return err
	}
	defer v.lock()()
	answer := ""
	err = v.sendThen("mint", args, func(c *callCtx, m model) {
		if v.w.dropped("mints", f.Key()) {
			answer = "applied"
			return
		}
		m.(*mintModel).mint(c, f, sigs)
		answer, c.answer = "applied", "applied"
	}, func(err error) {
		if err != nil {
			answer = ""
		}
		v.w.logRelay(f, cert.TargetMint, v.i, answer, err)
	})
	return err
}

func (v *mintView) ReportMintSigs(_ context.Context, f cert.Fact, sigs [][65]byte) (out string, err error) {
	args, err := mintArgs(f, sigs)
	if err != nil {
		return "", err
	}
	defer v.lock()()
	err = v.send("reportMintSigs", args, func(c *callCtx, m model) {
		out = m.(*mintModel).report(c, f, sigs)
		c.answer = out
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *mintModel) record(id uint64) (out contracts.MintRecord) {
	out.ID = id
	r := m.recs[id]
	if r == nil {
		if m.done.has(id) {
			out.Status = 2
		}
		return out
	}
	out = contracts.MintRecord{ID: id, Status: 1, Hash: r.hash, Mask: r.mask, TimeMs: r.time, OtherMask: r.otherAll}
	if b := r.best(); b >= 0 {
		out.Other = r.others[b].hash
	}
	return out
}

func (v *mintView) MintRecord(_ context.Context, id uint64) (out contracts.MintRecord, err error) {
	v.read(func(m *mintModel) { out = m.record(id) })
	return out, nil
}

// MintsFrom is getMintsFrom: every id from id on, at most n of them and none above the highest id minted.
func (v *mintView) MintsFrom(_ context.Context, id uint64, n int) (out []contracts.MintRecord, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(m *mintModel) {
		for k := id; k < m.above && len(out) < n; k++ {
			out = append(out, m.record(k))
		}
	})
	return out, nil
}

func (v *mintView) MintedBelow(context.Context) (out uint64, err error) {
	v.read(func(m *mintModel) { out = m.done.below })
	return out, nil
}

func (v *mintView) Window(context.Context) (out contracts.Window, err error) {
	v.read(func(m *mintModel) { out = contracts.Window{MintedBelow: m.done.below, MintedAbove: m.above} })
	return out, nil
}

func (v *mintView) Order(_ context.Context, id uint64) (out contracts.OrderRecord, ok bool, err error) {
	v.read(func(m *mintModel) { out, ok = m.orders[id] })
	return out, ok, nil
}

func (v *mintView) OrdersFrom(_ context.Context, id uint64, n int) (out []contracts.OrderRecord, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(m *mintModel) {
		for k := id; k < id+uint64(n); k++ {
			if o, ok := m.orders[k]; ok {
				out = append(out, o)
			}
		}
	})
	return out, nil
}

func (v *mintView) Mismatch(context.Context) (out contracts.Mismatch, ok bool, err error) {
	v.read(func(m *mintModel) {
		if m.mismatch >= 0 {
			out, ok = contracts.Mismatch{DepositID: uint64(m.mismatch), HashA: m.mmA, HashB: m.mmB, SinceMs: m.mmSince}, true
		}
	})
	return out, ok, nil
}

func (v *mintView) Flag(_ context.Context, node [32]byte, reason uint8) (out contracts.Flag, err error) {
	v.read(func(m *mintModel) { out = m.flags.get(node, reason) })
	return out, nil
}

func (v *mintView) Participation(_ context.Context, epoch uint64) (out string, err error) {
	v.read(func(m *mintModel) { out = strings.Clone(m.closed[epoch]) })
	return out, nil
}

func (v *mintView) VaultView(context.Context) (out cert.VaultValues, hour uint64, err error) {
	v.read(func(m *mintModel) { out, hour, err = m.view.values() })
	return out, hour, err
}
