package sim

import (
	"cmp"
	"context"
	"math/big"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Gov as an identity calls it.

type govView struct{ contractView }

var _ contracts.Gov = (*govView)(nil)

// Gov is CsUsdcGov as identity i calls it; its node wallet is the caller.
func (w *World) Gov(i int) contracts.Gov { return &govView{contractView{w, i, cert.TargetGov}} }

func (v *govView) read(fn func(m *govModel)) {
	defer v.lock()()
	fn(v.w.gov())
}

func (v *govView) call(method string, params []*general.Variant, fn func(c *callCtx, m *govModel)) error {
	defer v.lock()()
	return v.send(method, params, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*govModel)
		if !m.linked {
			throw("state", "closed")
		}
		fn(c, m)
	})
}

// Params implements contracts.Common: Gov has no getParams.
func (v *govView) Params(context.Context) (map[string]string, error) {
	return nil, contracts.ErrNoGetter
}

func (v *govView) Propose(_ context.Context, kind, key, value string) (id uint64, err error) {
	params := []*general.Variant{credits.VString(kind), credits.VString(key), credits.VString(value)}
	err = v.call("propose", params, func(c *callCtx, m *govModel) { id = m.propose(c, kind, key, value) })
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (v *govView) Vote(_ context.Context, id uint64, yes bool) (out string, err error) {
	n, err := longArg(id)
	if err != nil {
		return "", err
	}
	err = v.call("vote", []*general.Variant{n, credits.VBool(yes)}, func(c *callCtx, m *govModel) { out = m.vote(c, id, yes) })
	if err != nil {
		return "", err
	}
	return out, nil
}

func (v *govView) Execute(_ context.Context, id uint64) (string, error) {
	n, err := longArg(id)
	if err != nil {
		return "", err
	}
	if err := v.call("execute", []*general.Variant{n}, func(c *callCtx, m *govModel) { m.execute(c, id) }); err != nil {
		return "", err
	}
	return "executed", nil
}

func (v *govView) AttachReserveList(_ context.Context, id uint64, payload string) error {
	n, err := longArg(id)
	if err != nil {
		return err
	}
	return v.call("attachReserveList", []*general.Variant{n, credits.VString(payload)}, func(c *callCtx, m *govModel) {
		m.attach(c, id, payload)
	})
}

func (v *govView) Proposal(_ context.Context, id uint64) (out contracts.Proposal, ok bool, err error) {
	defer v.lock()()
	if err := v.timed("getProposal", false); err != nil {
		return out, false, err
	}
	m := v.w.gov()
	p := m.props[id]
	if p == nil || !m.linked {
		return out, false, nil
	}
	now := v.w.headTimeMs()
	out = contracts.Proposal{ID: p.id, Kind: govKinds[p.kind], Key: p.key, Value: p.value, Creator: p.creator,
		CreatedMs: p.created, VotingEndMs: p.votingEnd(), PassedAtMs: p.passedAt, ExecutedAtMs: p.executed,
		Status: []string{"open", "passed", "executed", "failed", "expired"}[p.status(now)], Yes: uint64(m.count(p.yes)),
		No: uint64(m.count(p.no)), TwoThirds: p.two, Lowering: p.lower, HasList: p.list != "", Seq: p.seq, StartMs: -1,
		EndMs: -1}
	if p.passedAt != 0 {
		out.StartMs, out.EndMs = m.start(p, p.lower), p.base()+executeMs
	}
	return out, true, nil
}

func (v *govView) Decision(_ context.Context, id uint64) (out contracts.DecisionRec, ok bool, err error) {
	v.read(func(m *govModel) {
		p := m.props[id]
		if p == nil || p.executed == 0 {
			return
		}
		targets := govTargets(p.kind, p.key)
		if len(targets) == 0 {
			return
		}
		out, ok = contracts.DecisionRec{ProposalID: p.id, Kind: uint8(p.kind), Seq: p.seq, Key: p.key, Value: p.full(),
			ExecutedAt: uint64(p.executed), Targets: targets}, true
	})
	return out, ok, nil
}

func bigOf(s string) *big.Int {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return new(big.Int)
	}
	return n
}

func (v *govView) Approved(context.Context) (out []contracts.VaultAction, err error) {
	v.read(func(m *govModel) {
		out = []contracts.VaultAction{}
		for _, id := range sortedIDs(m.props) {
			p := m.props[id]
			if p.executed == 0 || !govVaultKind(p.kind) {
				continue
			}
			a := contracts.VaultAction{ProposalID: p.id, Seq: p.vseq, Kind: govKinds[p.kind], ExecutedAtMs: p.executed}
			switch p.kind {
			case kindCap:
				c, d, _ := strings.Cut(p.value, "|")
				a.Cap, a.DailyCap = units.CsUSDC(micro(c)), units.CsUSDC(micro(d))
			case kindMigration:
				a.Target = common.HexToAddress(p.value)
				a.NewVault = a.Target
			case kindMinDeposit:
				a.MinDeposit = big.NewInt(micro(p.value))
			case kindGas:
				g := strings.Split(p.value, "|")
				a.Gas = eip712.GasParams{GasFee: bigOf(g[0]), GasPoolTarget: bigOf(g[1]), MaxRefundPerTx: bigOf(g[2]),
					MaxRefundGasPrice: bigOf(g[3]), MaxRefundPerHour: bigOf(g[4])}
			}
			out = append(out, a)
		}
		slices.SortStableFunc(out, func(a, b contracts.VaultAction) int {
			return cmp.Or(cmp.Compare(a.ExecutedAtMs, b.ExecutedAtMs), cmp.Compare(a.ProposalID, b.ProposalID))
		})
	})
	return out, nil
}

func (v *govView) BandParams(context.Context) (out contracts.BandParams, err error) {
	v.read(func(m *govModel) {
		p := func(i int) contracts.BandParam {
			return contracts.BandParam{Value: m.band[i], ExecutedAtMs: m.bandAt[i]}
		}
		out = contracts.BandParams{BandDown: p(0), BandUp: p(1), BandMinTrade: p(2), BandIdleDays: p(3),
			Price: contracts.BandParam{Value: m.price, ExecutedAtMs: m.priceAt}}
	})
	return out, nil
}

func (v *govView) Slash(_ context.Context, id uint64) (out contracts.GovSlash, ok bool, err error) {
	defer v.lock()()
	if err := v.timed("getSlash", false); err != nil {
		return out, false, err
	}
	m := v.w.gov()
	s := m.slashes[id]
	if s == nil {
		return out, false, nil
	}
	return contracts.GovSlash{SlashID: id, NodeWallet: s.node, Signer: s.signer, SlashedAtMs: uint64(s.slashedAt),
		Prover: s.prover, ReserveCS: units.CS(s.cs), ArrivedAtMs: s.arrivedAt,
		Pooled: m.pooled(s, v.w.headTimeMs())}, true, nil
}
