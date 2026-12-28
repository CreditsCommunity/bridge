package sim

import (
	"context"
	"slices"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Exchange as an identity calls it, and the users' asks.

type exchangeView struct{ contractView }

var _ contracts.Exchange = (*exchangeView)(nil)

// Exchange is CsUsdcExchange as identity i calls it.
func (w *World) Exchange(i int) contracts.Exchange {
	return &exchangeView{contractView{w, i, cert.TargetExchange}}
}

func (v *exchangeView) read(fn func(m *exchangeModel)) {
	defer v.lock()()
	fn(v.w.exchange())
}

// CertDone answers BandDay from getState (bandDay >= day: applied), as the adapter does, so no timed read is made.
func (v *exchangeView) CertDone(ctx context.Context, t cert.Type, key string) (contracts.CertDone, error) {
	if t != cert.BandDay {
		return v.contractView.CertDone(ctx, t, key)
	}
	day, ok := keyNum(key)
	if !ok {
		return contracts.CertDone{}, errBandKey
	}
	state := "none"
	v.read(func(m *exchangeModel) {
		if m.band.day >= int64(day) {
			state = "applied"
		}
	})
	return contracts.CertDone{State: state}, nil
}

func (v *exchangeView) DebitsFrom(_ context.Context, id uint64, n int) (out []contracts.DebitRecord, err error) {
	if err := listRange(n); err != nil {
		return nil, err
	}
	v.read(func(m *exchangeModel) {
		for _, d := range m.debits {
			if d.ID >= id && d.ID < id+uint64(n) {
				out = append(out, d)
			}
		}
	})
	return out, nil
}

func (v *exchangeView) Debit(_ context.Context, id uint64) (out contracts.DebitRecord, ok bool, err error) {
	v.read(func(m *exchangeModel) {
		for _, d := range m.debits {
			if d.ID == id {
				out, ok = d, true
			}
		}
	})
	return out, ok, nil
}

func (v *exchangeView) ClaimSlots(context.Context) (used, bound uint64, err error) {
	v.read(func(m *exchangeModel) { used, bound = uint64(len(m.claims)), maxClaims })
	return used, bound, nil
}

func (v *exchangeView) NextDebitID(context.Context) (out uint64, err error) {
	v.read(func(m *exchangeModel) { out = m.nextDeb })
	return out, nil
}

func (v *exchangeView) Applied(_ context.Context, id uint64, n int) (out []contracts.AppliedHash, err error) {
	v.read(func(m *exchangeModel) { out, err = m.hashes.read(&m.done, id, n) })
	return out, err
}

func (v *exchangeView) CreditApplied(_ context.Context, id uint64) (out contracts.CreditApplied, err error) {
	v.read(func(m *exchangeModel) {
		a, ok := m.applied[id]
		if !ok {
			err = contracts.ErrNoRecord
			return
		}
		out = contracts.CreditApplied{Amount: units.CsUSDC(a.amount), Spent: units.CsUSDC(a.spent),
			FromDebit: a.fromDebit, ToDebit: a.toDebit}
	})
	return out, err
}

func (v *exchangeView) CreditWindow(context.Context) (contracts.CreditWindow, error) {
	defer v.lock()()
	if err := v.timed("getCreditWindow"); err != nil {
		return contracts.CreditWindow{}, err
	}
	s := v.w.exchange().applied24h(v.w.headTimeMs() / hourMs)
	return contracts.CreditWindow{Applied24h: units.CsUSDC(s), Room: units.CsUSDC(maxCredit - s)}, nil
}

func (v *exchangeView) Claims(_ context.Context, from, count int) (out []contracts.Claim, err error) {
	if from < 0 || count < 1 || count > 100 {
		return nil, errListSize
	}
	v.read(func(m *exchangeModel) {
		for i := from; i < len(m.claims) && len(out) < count; i++ {
			c := m.claims[i]
			out = append(out, contracts.Claim{Wallet: c.wallet, CS: units.CS(c.units), UntouchedSinceMs: c.at})
		}
	})
	return out, nil
}

func (v *exchangeView) CsClaimable(_ context.Context, wallet [32]byte) (out units.CS, err error) {
	v.read(func(m *exchangeModel) { out = units.CS(m.claimOf(wallet)) })
	return out, nil
}

// Register is the contract's register(): the lazy work and nothing else, open in every state.
func (v *exchangeView) Register(context.Context) error {
	defer v.lock()()
	return v.send("register", nil, func(c *callCtx, x model) { x.begin(c) })
}

func (v *exchangeView) DeliverCs(_ context.Context, wallet [32]byte) error {
	defer v.lock()()
	return v.send("deliverCs", []*general.Variant{credits.VString(b58(wallet))}, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*exchangeModel)
		c.emit(wallet, m.take(wallet, c.now))
	})
}

func (v *exchangeView) Pot(_ context.Context, epoch uint64) (out contracts.Pot, err error) {
	v.read(func(m *exchangeModel) {
		var p potState
		if x := m.pots[epoch]; x != nil {
			p = *x
		}
		out = contracts.Pot{Epoch: epoch, Pot: units.CS(p.pot), Paid: units.CS(p.paid), Parts: uint64(popcount(p.parts)),
			Closed: m.potClosed(epoch)}
	})
	return out, nil
}

// Market is a free getter: vwap7 is that of the day of the contract's last recorded call.
func (v *exchangeView) Market(context.Context) (out contracts.Market, err error) {
	v.read(func(m *exchangeModel) {
		b := &m.band
		out = contracts.Market{Ref: units.Price(b.ref), Floor: units.Price(b.floor), Ceil: units.Price(b.ceil),
			Day: b.day, LastPrice: units.Price(b.lastPrice), VWAP7: units.Price(b.vwap7(m.core().lastTime / dayMs))}
	})
	return out, nil
}

// HeldBand is the free getter: no timed read.
func (v *exchangeView) HeldBand(context.Context) (out contracts.HeldBand, err error) {
	v.read(func(m *exchangeModel) {
		b := &m.band
		out = contracts.HeldBand{Day: b.day, Ref: units.Price(b.ref), Floor: units.Price(b.floor),
			Ceil: units.Price(b.ceil)}
	})
	return out, nil
}

func (v *exchangeView) BandDay(_ context.Context, day uint64) (contracts.BandDaySums, error) {
	if _, err := longArg(day); err != nil {
		return contracts.BandDaySums{}, err
	}
	defer v.lock()()
	if err := v.timed("getBandDay"); err != nil {
		return contracts.BandDaySums{}, err
	}
	out, ok := v.w.exchange().band.sums(int64(day), v.w.headTimeMs()/dayMs)
	if !ok {
		return contracts.BandDaySums{}, contracts.ErrNoRecord
	}
	return out, nil
}

// ---- user actions --------------------------------------------------------------------------

// Ask is a user's `ask|<price>` payment of cs CS; it returns the ask id.
func (w *World) Ask(from [32]byte, cs units.CS, price units.Price) (id uint64, err error) {
	tx := txInfo{amount: int64(cs), data: []byte("ask|" + price.String())}
	err = w.userCall(cert.TargetExchange, from, tx, func(c *callCtx, x model) {
		x.begin(c)
		m := x.(*exchangeModel)
		if !m.linked {
			throw("state", "closed")
		}
		id = m.addAsk(c, int64(cs), int64(price))
	})
	return id, err
}

// CancelAsk is cancelAsk by its owner: the CS are paid to it at once.
func (w *World) CancelAsk(from [32]byte, id uint64) error {
	n, err := longArg(id)
	if err != nil {
		return err
	}
	return w.userCall(cert.TargetExchange, from, txInfo{method: "cancelAsk", params: []*general.Variant{n}},
		func(c *callCtx, x model) {
			x.begin(c)
			m := x.(*exchangeModel)
			if !m.linked {
				throw("state", "closed")
			}
			i := slices.IndexFunc(m.asks, func(a ask) bool { return a.id == id })
			if i < 0 || m.asks[i].owner != c.caller {
				throw("state", "not your ask")
			}
			a := m.asks[i]
			m.asks = slices.Delete(m.asks, i, i+1)
			m.escrow -= a.remaining
			m.payOut(c, c.caller, a.remaining)
		})
}
