package loops

import (
	"context"
	"fmt"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
)

// Which approved vault action comes next. The vault's nonce of a kind counts what it applied, not Gov's seq: an
// action the vault can never take must not stop the kind, and Gov evicts old ones. So the applied actions are those
// the vault's own events show, and the rules of UsdcVault say what it would take now.

const (
	actionReport = "vault/actions"
	// actionWindows bounds the log windows one step reads.
	actionWindows = 64
	// clockSkew is how far a Polygon block's time may be behind the Credits time of the execution it applies.
	clockSkew = 60_000
)

// The bounds of UsdcVault and GasPoolLib.
var (
	maxCap        = big.NewInt(1_000_000_000_000)
	founderCap    = big.NewInt(20_000_000_000)
	minDepositMin = big.NewInt(1_000_000)
	minDepositMax = big.NewInt(1_000_000_000)
	maxGas        = []*big.Int{ether(1, 17), ether(500, 18), ether(5, 18), ether(5_000, 9), ether(25, 18)}
)

func ether(n int64, exp int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(exp), nil))
}

type appliedEvent struct {
	Kind string
	Hash [32]byte
	AtMs int64
}

// actionBook is the vault's action events read so far, from its deploy block to Next.
type actionBook struct {
	Next   uint64
	Events []appliedEvent
}

// appliedEvents reads the vault's action events up to the finalized block, a bounded part a step.
func (e *Env) appliedEvents(ctx context.Context) (*actionBook, error) {
	b := &actionBook{}
	if err := e.loadReport(actionReport, b); err != nil {
		return nil, err
	}
	fin := e.Finalized.Number.Uint64()
	window := max(e.Cfg.Polygon.LogWindow, 1)
	read := false
	for n := 0; n < actionWindows; n++ {
		from := max(b.Next, e.Cfg.Polygon.VaultDeployBlock)
		if from > fin {
			break
		}
		to := min(fin, from+window-1)
		events, err := e.Vault.Actions(ctx, from, to)
		if err != nil {
			return nil, e.evmError(err)
		}
		for _, ev := range events {
			hash, _, err := e.hashMessage(ev.Message)
			if err != nil {
				return nil, fmt.Errorf("loops: vault event of block %d: %w", ev.Block, err)
			}
			b.Events = append(b.Events, appliedEvent{ev.Kind, hash, int64(ev.Time) * 1000})
		}
		b.Next, read = to+1, true
	}
	if !read {
		return b, nil
	}
	return b, e.saveReport(actionReport, b)
}

// lastApplied is the index of list after the last action the vault's events show applied, list by seq. An event
// without its action, which Gov evicted, is passed over. ok is false until the events read are the applied ones.
func (e *Env) lastApplied(b *actionBook, kind string, applied uint64, list []contracts.VaultAction) (from int, ok bool) {
	var seen uint64
	for _, ev := range b.Events {
		if ev.Kind != kind {
			continue
		}
		seen++
		i := slices.IndexFunc(list[from:], func(a contracts.VaultAction) bool {
			m, ok := actionMessage(a, 0)
			if !ok || a.ExecutedAtMs > ev.AtMs+clockSkew {
				return false
			}
			hash, _, err := e.hashMessage(m)
			return err == nil && hash == ev.Hash
		})
		if i >= 0 {
			from += i + 1
		}
	}
	if seen != applied {
		e.log().Warn("update: the vault's events are not all read", "kind", kind, "events", seen, "applied", applied)
		return 0, false
	}
	return from, true
}

// actionMessage is the message of the approved action a at nonce.
func actionMessage(a contracts.VaultAction, nonce uint64) (eip712.Message, bool) {
	switch a.Kind {
	case "cap":
		return eip712.Cap{Nonce: nonce, Cap: big.NewInt(int64(a.Cap)), DailyCap: big.NewInt(int64(a.DailyCap))}, true
	case "block":
		return eip712.Block{Nonce: nonce}, true
	case "migration":
		return eip712.Migration{Nonce: nonce, Target: a.NewVault}, true
	case "gasParams":
		g := a.Gas
		g.Nonce = nonce
		return g, true
	case "minDeposit":
		return eip712.MinDeposit{Nonce: nonce, Amount: a.MinDeposit}, true
	}
	return nil, false
}

// vaultRules is what the vault's rules on an action read, at the finalized block.
type vaultRules struct {
	vault common.Address
	// cap and daily are the values in force, matured raises included.
	cap, daily    int64
	founderRule   bool // the founders alone reach the threshold
	targetHasCode bool
}

func (e *Env) vaultRules(ctx context.Context, v cert.VaultValues) (vaultRules, error) {
	block := e.Finalized.Number.Uint64()
	r := vaultRules{vault: vaultAddress(e), cap: int64(v.Cap), daily: int64(v.DailyCap)}
	_, set, err := e.Vault.Signers(ctx, block)
	if err != nil {
		return r, e.evmError(err)
	}
	founders, err := e.Vault.Founders(ctx, block)
	if err != nil {
		return r, e.evmError(err)
	}
	t, _, err := e.Vault.Thresholds(ctx, block)
	if err != nil {
		return r, e.evmError(err)
	}
	r.founderRule = foundersIn(founders, set) >= t
	p, err := e.Vault.PendingCaps(ctx, block)
	if err != nil {
		return r, e.evmError(err)
	}
	// as _applyPending does at the start of the call
	now := e.Finalized.Time
	if p.CapAt != 0 && now >= p.CapAt {
		if pc := big.NewInt(int64(p.Cap)); pc.Cmp(maxCap) <= 0 && !(r.founderRule && pc.Cmp(founderCap) > 0) {
			r.cap = int64(p.Cap)
		}
	}
	if p.DailyCapAt != 0 && now >= p.DailyCapAt {
		r.daily = min(int64(p.DailyCap), r.cap/5)
	}
	return r, nil
}

func foundersIn(founders, set []common.Address) (n int) {
	for _, f := range founders {
		if slices.Contains(set, f) {
			n++
		}
	}
	return n
}

// vaultRefusal is why the vault would not take m now, "" if it would (UsdcVault setCap, setMigration, setMinDeposit,
// GasPoolLib.setParams). Signatures and nonce are not its matter.
func vaultRefusal(m eip712.Message, r vaultRules) string {
	over := func(v, top *big.Int) bool { return v == nil || v.Sign() < 0 || v.Cmp(top) > 0 }
	switch m := m.(type) {
	case eip712.Cap:
		c, d := m.Cap, m.DailyCap
		switch {
		case c == nil || d == nil || c.Sign() <= 0 || d.Sign() <= 0:
			return "a cap of zero"
		case d.Cmp(new(big.Int).Div(c, big.NewInt(5))) > 0:
			return "dailyCap above cap/5"
		case c.Cmp(maxCap) > 0:
			return "cap above MAX_CAP"
		case r.founderRule && c.Cmp(founderCap) > 0:
			return "cap above FOUNDER_CAP while the founders reach the threshold"
		case c.Cmp(big.NewInt(2*r.cap)) > 0 || d.Cmp(big.NewInt(2*r.daily)) > 0:
			return "more than twice the cap or dailyCap in force"
		}
	case eip712.Migration:
		if m.Target == r.vault || !r.targetHasCode {
			return "the migration target is no contract"
		}
	case eip712.MinDeposit:
		if m.Amount == nil || m.Amount.Cmp(minDepositMin) < 0 || m.Amount.Cmp(minDepositMax) > 0 {
			return "minDeposit out of range"
		}
	case eip712.GasParams:
		for i, v := range []*big.Int{m.GasFee, m.GasPoolTarget, m.MaxRefundPerTx, m.MaxRefundGasPrice,
			m.MaxRefundPerHour} {
			if over(v, maxGas[i]) {
				return "a gas parameter above its hard cap"
			}
		}
	}
	return ""
}

func lowersCap(m eip712.Message, v cert.VaultValues) bool {
	c, ok := m.(eip712.Cap)
	return ok && c.Cap.Cmp(big.NewInt(int64(v.Cap))) <= 0 && c.DailyCap.Cmp(big.NewInt(int64(v.DailyCap))) <= 0
}
