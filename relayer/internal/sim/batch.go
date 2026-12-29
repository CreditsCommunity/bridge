package sim

import (
	"context"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Several certificates in one call (spec 5.4): relayMany of Token, Custody and Exchange, mintMany and reportMany of
// Mint. As in the contracts: what throws does so for the whole call, which leaves nothing; else the entries are taken
// in order, each seeing the state the one before left, with one line each.

// batch is one batch call of v's identity; the entries text and what is refused before sending are the adapter's.
func (v *contractView) batch(ctx context.Context, method string, ty cert.Type, list []cert.Signed,
	run func(c *callCtx, m model) []string) ([]contracts.EntryAnswer, error) {
	text, err := contracts.BatchEntries(ty, list)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	params := []*general.Variant{credits.VString(text)}
	if method == "relayMany" {
		params = []*general.Variant{credits.VString(ty.Name()), credits.VString(text)}
	}
	defer v.lock()()
	var out []string
	err = v.sendThen(method, params, func(c *callCtx, m model) {
		out = run(c, m)
		c.answer = strings.Join(out, "\n")
	}, func(err error) {
		if method == "reportMany" {
			return
		}
		for i, s := range list {
			answer := ""
			if err == nil {
				answer = out[i]
			}
			v.w.logRelay(s.Fact, v.t, v.i, answer, err)
		}
	})
	if err != nil {
		return nil, err
	}
	return contracts.ParseEntryAnswers(v.t, method, strings.Join(out, "\n"), len(list))
}

func (v *contractView) relayMany(ctx context.Context, ty cert.Type, list []cert.Signed) ([]contracts.EntryAnswer,
	error) {
	return v.batch(ctx, "relayMany", ty, list, func(c *callCtx, m model) []string {
		return m.(interface {
			relayMany(*callCtx, cert.Type, []cert.Signed) []string
		}).relayMany(c, ty, list)
	})
}

// dropped consumes a DropRelay knob for one entry: it answers applied and nothing arrives.
func (c *callCtx) dropped(b *base, f cert.Fact) bool {
	return c.w.dropped(channelOf(b.target, f), f.Key())
}

// strict is relayMany's refusal of every type but the contract's own.
func (b *base) strict(ty, own cert.Type) {
	if !b.linked || ty != own {
		throw("state", "type")
	}
}

func (t *tokenModel) relayMany(c *callCtx, ty cert.Type, list []cert.Signed) []string {
	t.begin(c)
	if !t.linked {
		throw("state", "closed")
	}
	t.park()
	t.strict(ty, cert.MintOrder)
	if t.pause.on {
		throw("paused", "mint order")
	}
	out := make([]string, len(list))
	for i, s := range list {
		id := num(s.Fact, 0)
		switch {
		case c.dropped(&t.base, s.Fact):
			out[i] = "applied"
		case t.done.has(id):
			out[i] = "done"
		case id-t.done.below >= winSize:
			out[i] = "limit"
		case popcount(t.verify(c, s.Fact, s.Sigs, 0)) < t.copy.th().T:
			out[i] = "signature"
		default:
			t.mintOrder(c, s.Fact)
			out[i] = "applied"
		}
	}
	return out
}

// Burn stays strict: after an entry that is not applied the later ids answer order.
func (m *custodyModel) relayMany(c *callCtx, ty cert.Type, list []cert.Signed) []string {
	m.begin(c)
	m.strict(ty, cert.Burn)
	out := make([]string, len(list))
	for i, s := range list {
		id := num(s.Fact, 0)
		switch {
		case c.dropped(&m.base, s.Fact):
			out[i] = "applied"
		case id < m.next:
			out[i] = "done"
		case id > m.next:
			out[i] = "order"
		case popcount(m.verify(c, s.Fact, s.Sigs, 0)) < m.copy.th().Majority:
			out[i] = "signature"
		default:
			m.burn(c, s.Fact)
			out[i] = "applied"
		}
	}
	return out
}

func (m *exchangeModel) relayMany(c *callCtx, ty cert.Type, list []cert.Signed) []string {
	m.begin(c)
	m.strict(ty, cert.ExchangeCredit)
	for _, s := range list { // the first pass
		if num(s.Fact, 1) > 2 {
			throw("mismatch", "kind")
		}
	}
	out, fills := make([]string, len(list)), 0
	for i, s := range list {
		id := num(s.Fact, 0)
		switch {
		case fills >= maxFills:
			out[i] = "later"
		case c.dropped(&m.base, s.Fact):
			out[i] = "applied"
		case m.done.has(id):
			out[i] = "done"
		case id-m.done.below >= winSize:
			out[i] = "limit"
		case popcount(m.verify(c, s.Fact, s.Sigs, 0)) < m.copy.th().Majority:
			out[i] = "signature"
		default:
			fills += m.exchangeCredit(c, s.Fact)
			out[i] = "applied"
		}
	}
	return out
}

func (m *mintModel) mintMany(c *callCtx, list []cert.Signed) []string {
	m.begin(c)
	if !m.linked {
		throw("state", "closed")
	}
	if m.mismatch >= 0 {
		throw("paused", "mismatch")
	}
	for _, s := range list { // the first pass
		bounds(s.Fact)
	}
	out := make([]string, len(list))
	for i, s := range list {
		if c.dropped(&m.base, s.Fact) {
			out[i] = "applied"
			continue
		}
		if out[i] = m.refusal(num(s.Fact, 0)); out[i] != "" {
			continue
		}
		if mask := m.verify(c, s.Fact, s.Sigs, 0); popcount(mask) < m.copy.th().T {
			out[i] = "signature"
		} else {
			m.applyMint(c, s.Fact, mask)
			out[i] = "applied"
		}
	}
	return out
}

func (m *mintModel) reportMany(c *callCtx, list []cert.Signed) []string {
	m.begin(c)
	if !m.linked {
		throw("state", "closed")
	}
	for _, s := range list {
		bounds(s.Fact)
	}
	out := make([]string, len(list))
	for i, s := range list {
		id := num(s.Fact, 0)
		r := m.recs[id]
		switch {
		case r == nil && m.done.has(id):
			out[i] = "done"
		case r == nil:
			out[i] = "state"
		default:
			if mask := m.verify(c, s.Fact, s.Sigs, 0); mask == 0 {
				out[i] = "signature"
			} else {
				out[i] = m.reportOne(c, s.Fact, mask, r)
			}
		}
	}
	return out
}

// refusal is the word mint's checks give before any change, "" when a mint of id passes them.
func (m *mintModel) refusal(id uint64) string {
	switch {
	case int64(id-m.view.nextDepositID) >= mintAhead || int64(id-m.done.below) >= winSize:
		return "limit"
	case m.done.has(id):
		return "done"
	case m.blocked && m.blockLimit >= 0 && id >= uint64(m.blockLimit):
		return "blocked"
	}
	return ""
}

// bounds are the amount and the price of a Mint certificate that the contract takes.
func bounds(f cert.Fact) {
	a := amt(f, 2)
	if a <= 0 {
		throw("amount", "not positive")
	}
	if a > maxDeposit {
		throw("cap", "amount")
	}
	if amt(f, 3) > vaultMaxCsPrice {
		throw("amount", "price")
	}
}

// MintMany implements contracts.Mint.
func (v *mintView) MintMany(ctx context.Context, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	return v.batch(ctx, "mintMany", cert.Mint, list, func(c *callCtx, m model) []string {
		return m.(*mintModel).mintMany(c, list)
	})
}

// ReportMany implements contracts.Mint.
func (v *mintView) ReportMany(ctx context.Context, list []cert.Signed) ([]contracts.EntryAnswer, error) {
	return v.batch(ctx, "reportMany", cert.Mint, list, func(c *callCtx, m model) []string {
		return m.(*mintModel).reportMany(c, list)
	})
}

// RelayMany implements contracts.Custody.
func (v *custodyView) RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]contracts.EntryAnswer,
	error) {
	return v.relayMany(ctx, t, list)
}

// RelayMany implements contracts.Exchange.
func (v *exchangeView) RelayMany(ctx context.Context, t cert.Type, list []cert.Signed) ([]contracts.EntryAnswer,
	error) {
	return v.relayMany(ctx, t, list)
}
