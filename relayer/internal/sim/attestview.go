package sim

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Attest as an identity calls it.

// walletNum reads a getCertDone key nodeWallet:number.
func walletNum(key string) (node [32]byte, n uint64, ok bool) {
	a, b, two := strings.Cut(key, ":")
	node, ok1 := base58Word(a)
	n, ok2 := keyNum(b)
	return node, n, two && ok1 && ok2
}

// hexWord32 reads 0x + 64 hex.
func hexWord32(s string) ([32]byte, bool) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != 32 {
		return [32]byte{}, false
	}
	return [32]byte(b), true
}

type attestView struct{ contractView }

var _ contracts.Attest = (*attestView)(nil)

// Attest is CsUsdcAttest as identity i calls it; its node wallet is the caller.
func (w *World) Attest(i int) contracts.Attest {
	return &attestView{contractView{w, i, cert.TargetAttest}}
}

func (v *attestView) read(fn func(m *attestModel)) {
	defer v.lock()()
	fn(v.w.attest())
}

func (v *attestView) Attest(_ context.Context, period uint64, kind, payload, version string) (out string, err error) {
	p, err := longArg(period)
	if err != nil {
		return "", err
	}
	params := []*general.Variant{p, credits.VString(kind), credits.VString(payload), credits.VString(version)}
	defer v.lock()()
	err = v.send("attest", params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*attestModel)
		if !m.linked {
			throw("state", "closed")
		}
		out = m.attest(c, period, kind, payload, version)
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func maskSlots(mask uint64) (out []uint8) {
	for i := range 64 {
		if mask>>i&1 != 0 {
			out = append(out, uint8(i))
		}
	}
	return out
}

func (v *attestView) Attestation(_ context.Context, kind string, period uint64, chunk int) (out contracts.AttestationState, err error) {
	if kind != "conditions" && kind != "participation" {
		defer v.lock()()
		v.w.lastRefusal = "mismatch: kind"
		return out, fmt.Errorf("%w: getAttestation", credits.ErrGetterFailed)
	}
	v.read(func(m *attestModel) {
		t := m.exact[exactKey{period, chunk}]
		if kind != "participation" || t == nil {
			return
		}
		var counted uint64
		if m.linked {
			counted = m.mirror.attesters(m.copy)
		}
		out = contracts.AttestationState{Kind: kind, Period: period, Chunk: chunk, Evicted: maskSlots(t.evicted &^ t.seen())}
		for _, h := range t.hashes {
			out.Hashes = append(out.Hashes, contracts.AttestationHash{Hash: h.hash, Count: len(maskSlots(h.mask & counted)),
				Slots: maskSlots(h.mask), State: []string{"open", "accepted", "done"}[h.state]})
		}
	})
	return out, nil
}

func (v *attestView) Conditions(_ context.Context, id uint64) (out contracts.ConditionsState, err error) {
	defer v.lock()()
	if err := v.timed("getConditions", false); err != nil {
		return out, err
	}
	m := v.w.attest()
	s := m.mirror.slotOfID(id)
	if s < 0 {
		return out, fmt.Errorf("%w: no conditions of relayer %d", contracts.ErrNoRecord, id)
	}
	d := uint64(v.w.headTimeMs() / dayMs)
	return contracts.ConditionsState{ID: id, OkSinceMs: m.okSince[s], FailSinceMs: m.failSince[s],
		AcceptedDay: m.acceptedDay[s], Today: m.text(s, d), Yesterday: m.text(s, d-1), Divergences: uint64(m.diverge[s]),
		Slot: uint8(s), Status: m.mirror.recs[s].status, NodeWallet: m.mirror.recs[s].node}, nil
}

func (v *attestView) ConditionsDay(_ context.Context, day uint64) (out string, ok bool, err error) {
	v.read(func(m *attestModel) { out, ok = m.out.days[day] })
	return out, ok, nil
}

func (v *attestView) Trust(_ context.Context, wallet [32]byte) (out contracts.TrustState, err error) {
	defer v.lock()()
	if err := v.timed("getTrust", false); err != nil {
		return out, err
	}
	t, days, reports := v.w.attest().trust.state(wallet, uint64(v.w.headTimeMs()/dayMs))
	return contracts.TrustState{Wallet: wallet, Trusted: int8(t), TrustedDays: uint64(days),
		ReportDays: uint64(reports)}, nil
}

func (v *attestView) ReportDays(context.Context) ([]uint64, error) {
	defer v.lock()()
	if err := v.timed("getReportDays", false); err != nil {
		return nil, err
	}
	return slices.Clone(v.w.attest().trust.days(uint64(v.w.headTimeMs() / dayMs))), nil
}

func (v *attestView) Flag(_ context.Context, node [32]byte, reason uint8) (out contracts.Flag, err error) {
	v.read(func(m *attestModel) { out = m.flags.get(node, reason) })
	return out, nil
}

func (v *attestView) Participation(_ context.Context, epoch uint64) (out string, err error) {
	v.read(func(m *attestModel) { out = m.out.closed[epoch] })
	return out, nil
}
