package sim

import (
	"context"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Token as an identity calls it, and the users' calls on it.

// ---- view ----------------------------------------------------------------------------------

type tokenView struct {
	contractView
	watch contracts.PauseWatch
	// pauseReads counts the reads of the pause made through this view
	pauseReads int
}

var _ contracts.Token = (*tokenView)(nil)

// Token is CsUsdcToken as identity i calls it: one value per identity, so that Pause reads again only after a pause
// call, as the adapter a relayer keeps (Restart forgets it).
func (w *World) Token(i int) contracts.Token {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := w.tokenViews[i]
	if v == nil {
		v = &tokenView{contractView: contractView{w, i, cert.TargetToken}}
		w.tokenViews[i] = v
	}
	return v
}

func (v *tokenView) read(fn func(t *tokenModel)) {
	defer v.lock()()
	fn(v.w.token())
}

func (v *tokenView) OrdersApplied(context.Context) (out contracts.Window, err error) {
	v.read(func(t *tokenModel) { out = contracts.Window{MintedBelow: t.done.below, MintedAbove: t.above} })
	return out, nil
}

func (v *tokenView) Applied(_ context.Context, id uint64, n int) (out []contracts.AppliedHash, err error) {
	v.read(func(t *tokenModel) { out, err = t.hashes.read(&t.done, id, n) })
	return out, err
}

func (v *tokenView) Burn(_ context.Context, id uint64) (out contracts.BurnRecord, ok bool, err error) {
	v.read(func(t *tokenModel) { out, ok = t.burnRecord(id) })
	return out, ok, nil
}

// listRange is the ids a list getter looks at: from id, at most n.
func listRange(n int) error {
	if n < 1 || n > 100 {
		return errListSize
	}
	return nil
}

func (v *tokenView) BurnsFrom(_ context.Context, id uint64, n int) (out []contracts.BurnRecord, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(t *tokenModel) {
		for k := id; k < id+uint64(n) && k < t.nextBurn; k++ {
			if r, ok := t.burnRecord(k); ok {
				out = append(out, r)
			}
		}
	})
	return out, nil
}

func (v *tokenView) NextWithdrawalID(context.Context) (out uint64, err error) {
	v.read(func(t *tokenModel) { out = t.nextBurn })
	return out, nil
}

func (v *tokenView) NextCreditID(context.Context) (out uint64, err error) {
	v.read(func(t *tokenModel) { out = t.nextCredit })
	return out, nil
}

func (v *tokenView) Credit(_ context.Context, id uint64) (out contracts.CreditRecord, ok bool, err error) {
	v.read(func(t *tokenModel) {
		if _, ok = t.credits[id]; ok {
			out = t.creditRecord(id)
		}
	})
	return out, ok, nil
}

func (v *tokenView) CreditsFrom(_ context.Context, id uint64, n int) (out []contracts.CreditRecord, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(t *tokenModel) {
		for k := id; k < id+uint64(n) && k < t.nextCredit; k++ {
			if _, ok := t.credits[k]; ok {
				out = append(out, t.creditRecord(k))
			}
		}
	})
	return out, nil
}

func (v *tokenView) OpenCredits(context.Context) (out contracts.OpenCredits, err error) {
	v.read(func(t *tokenModel) {
		out = contracts.OpenCredits{Open: uint64(t.open),
			ReservedFree: uint64(min(reservedCredits, maxOpenCredits-t.open)), PerWallet: creditsPerWallet}
	})
	return out, nil
}

func (v *tokenView) Debits(context.Context) (out contracts.DebitsState, err error) {
	v.read(func(t *tokenModel) { out = contracts.DebitsState{Next: t.nextDebit, Void: t.voids, Paid: t.paid} })
	return out, nil
}

func (v *tokenView) Shortfalls(context.Context) (out contracts.Shortfalls, err error) {
	v.read(func(t *tokenModel) {
		out = contracts.Shortfalls{Count: t.shortfalls, FromID: t.sfFrom, DebitID: t.sfDebit,
			Voided: slices.Clone(t.voided), WrittenOff: units.CsUSDC(t.writtenOff)}
	})
	return out, nil
}

func (v *tokenView) Epoch(context.Context) (out contracts.TokenEpoch, err error) {
	v.read(func(t *tokenModel) {
		out = contracts.TokenEpoch{Epoch: uint64(t.epoch), Slot: t.slot, SliceBudget: units.CsUSDC(t.slice),
			Fund: units.CsUSDC(t.fund)}
	})
	return out, nil
}

func (v *tokenView) Flag(_ context.Context, node [32]byte, reason uint8) (out contracts.Flag, err error) {
	v.read(func(t *tokenModel) { out = t.flags.get(node, reason) })
	return out, nil
}

// Pause follows Token's history with the adapter's own rule (contracts.PauseWatch).
func (v *tokenView) Pause(ctx context.Context) (contracts.PauseState, error) {
	return v.watch.State(ctx, v.pauseSource())
}

// WarmPause reads the pause if this reader has read none (contracts.PauseWatch.Warm).
func (v *tokenView) WarmPause(ctx context.Context) error { return v.watch.Warm(ctx, v.pauseSource()) }

func (v *tokenView) pauseSource() contracts.PauseSource {
	return contracts.PauseSource{
		Address: v.w.Address(cert.TargetToken),
		History: v.w.Chain(),
		Members: func(ctx context.Context) ([][32]byte, error) {
			set, err := v.CopySet(ctx, -1)
			var out [][32]byte
			for _, m := range set.Members {
				out = append(out, m.NodeWallet)
			}
			return out, err
		},
		Read: func(context.Context) (contracts.PauseState, error) {
			defer v.lock()()
			v.pauseReads++
			// as the contract, which reads no block time: the kind at its last recorded call
			t := v.w.token()
			return t.pauseState(t.core().lastTime), nil
		},
		Head: func(ctx context.Context) (int64, error) {
			s, err := v.w.Chain().Sync(ctx)
			return s.LastBlock, err
		},
		Now: v.Time,
	}
}

func (v *tokenView) PauseCall(_ context.Context, reason string) error {
	defer v.lock()()
	return v.send("pause", []*general.Variant{credits.VString(reason)}, func(c *callCtx, m model) {
		m.begin(c)
		t := m.(*tokenModel)
		t.gate(false, false)
		t.doPause(c, reason)
	})
}

func (v *tokenView) ApproveUnpause(_ context.Context, nonce uint64, unfounded bool) error {
	n, err := longArg(nonce)
	if err != nil {
		return err
	}
	defer v.lock()()
	err = v.send("approveUnpause", []*general.Variant{n, credits.VBool(unfounded)}, func(c *callCtx, m model) {
		m.begin(c)
		t := m.(*tokenModel)
		t.gate(false, false)
		t.approveUnpause(c, nonce, unfounded)
	})
	return err
}

func (v *tokenView) VaultView(context.Context) (out cert.VaultValues, hour uint64, err error) {
	v.read(func(t *tokenModel) { out, hour, err = t.view.values() })
	return out, hour, err
}

func (v *tokenView) Register(context.Context) error {
	defer v.lock()()
	// as the contract: the lazy work and nothing else, open in every state (begin(OPEN) in token/Outer.java)
	return v.send("register", nil, func(c *callCtx, m model) {
		m.begin(c)
		m.(*tokenModel).park()
	})
}

func (v *tokenView) TotalSupply(context.Context) (out units.CsUSDC, err error) {
	v.read(func(t *tokenModel) { out = units.CsUSDC(t.supply) })
	return out, nil
}

func (v *tokenView) BalanceOf(_ context.Context, wallet [32]byte) (out units.CsUSDC, err error) {
	v.read(func(t *tokenModel) {
		if wallet != exchangeAccount {
			out = units.CsUSDC(max(0, t.of(wallet)))
		}
	})
	return out, nil
}

// ---- user actions --------------------------------------------------------------------------

// BurnForEvm is a user's burnForEvm; it returns the withdrawal id.
func (w *World) BurnForEvm(from [32]byte, a units.CsUSDC, to common.Address) (id uint64, err error) {
	params := []*general.Variant{credits.VDecimal(a.String()), credits.VString(strings.ToLower(to.Hex()))}
	err = w.userCall(cert.TargetToken, from, txInfo{method: "burnForEvm", params: params}, func(c *callCtx, m model) {
		m.begin(c)
		id = m.(*tokenModel).burnForEvm(c, int64(a), to)
	})
	return id, err
}

// Migrate is a user's migrate; it returns the withdrawal id.
func (w *World) Migrate(from [32]byte, a units.CsUSDC, creditsTo [32]byte, fallback common.Address) (id uint64, err error) {
	params := []*general.Variant{credits.VDecimal(a.String()), credits.VString(b58(creditsTo)),
		credits.VString(strings.ToLower(fallback.Hex()))}
	err = w.userCall(cert.TargetToken, from, txInfo{method: "migrate", params: params}, func(c *callCtx, m model) {
		m.begin(c)
		id = m.(*tokenModel).migrate(c, int64(a), creditsTo, fallback)
	})
	return id, err
}

// ToExchange is a user's toExchange; it returns the credit id.
func (w *World) ToExchange(from [32]byte, a units.CsUSDC, maxPrice units.Price) (id uint64, err error) {
	params := []*general.Variant{credits.VDecimal(a.String()), credits.VDecimal(maxPrice.String())}
	err = w.userCall(cert.TargetToken, from, txInfo{method: "toExchange", params: params}, func(c *callCtx, m model) {
		m.begin(c)
		id = m.(*tokenModel).toExchange(c, int64(a), int64(maxPrice))
	})
	return id, err
}

func (v *tokenView) Accounts(context.Context) (out contracts.Accounts, err error) {
	v.read(func(t *tokenModel) {
		out = contracts.Accounts{Supply: units.CsUSDC(t.supply), Exchange: units.CsUSDC(max(0, t.of(exchangeAccount))),
			Dust: units.CsUSDC(t.dust), Fund: units.CsUSDC(t.fund), Residuals: units.CsUSDC(t.residuals),
			Parked: units.CsUSDC(t.parked)}
	})
	return out, nil
}

// OwnToken is a reader of Token of its own, as a second adapter of identity i is: it has read nothing. reads counts
// its reads of the pause.
func (w *World) OwnToken(i int) (token contracts.Token, reads func() int) {
	v := &tokenView{contractView: contractView{w, i, cert.TargetToken}}
	return v, func() int {
		defer v.lock()()
		return v.pauseReads
	}
}
