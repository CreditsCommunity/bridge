package loops_test

// The watchdog and the steps read pages now (spec 9.19: getMintsFrom, getBurnsFrom, getCertsDone). Each fault these
// tests make on a single getter is made here on the page that holds the same record, so that the tests of the fault
// test it on the read the relayer does.

import (
	"context"
	"fmt"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// mintPage is the page a node with the wrapper's fault gives: every id of the node's page, and those the wrapper's
// Window says are minted, each as the wrapper's MintRecord shows it.
func mintPage(ctx context.Context, inner, wrapper contracts.Mint, id uint64, n int) ([]contracts.MintRecord, error) {
	page, err := inner.MintsFrom(ctx, id, n)
	if err != nil {
		return nil, err
	}
	w, err := wrapper.Window(ctx)
	if err != nil {
		return nil, err
	}
	end := max(id+uint64(len(page)), min(w.MintedAbove, id+uint64(n)))
	var out []contracts.MintRecord
	for k := id; k < end; k++ {
		r, err := wrapper.MintRecord(ctx, k)
		if err != nil { // a page with a record that cannot be read is not decoded
			return nil, fmt.Errorf("%w: record %d: %w", contracts.ErrAnswer, k, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// Every id asked, minted or not: the node shows each as evicted.
func (s shownEvicted) MintsFrom(ctx context.Context, id uint64, n int) (out []contracts.MintRecord, _ error) {
	if !*s.on {
		return s.mintAdapter.MintsFrom(ctx, id, n)
	}
	for k := id; k < id+uint64(n); k++ {
		out = append(out, contracts.MintRecord{ID: k, Status: 2})
	}
	return out, nil
}

func (h hiddenMark) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, h.mintTen, h, id, n)
}

func (u unreadableMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, u.mintTen, u, id, n)
}

func (emptyMint) MintsFrom(_ context.Context, id uint64, n int) (out []contracts.MintRecord, _ error) {
	for k := id; k < id+uint64(n); k++ {
		out = append(out, contracts.MintRecord{ID: k})
	}
	return out, nil
}

func (m goneMint) MintsFrom(_ context.Context, id uint64, n int) (out []contracts.MintRecord, _ error) {
	for k := id; k < id+uint64(n); k++ {
		out = append(out, contracts.MintRecord{ID: k, Status: 2})
	}
	return out, nil
}

// One read of this node takes each, a page as a single record.
func (s laggingMint) MintsFrom(ctx context.Context, id uint64, n int) (out []contracts.MintRecord, _ error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.each):
	}
	for k := id; k < id+uint64(n); k++ {
		out = append(out, contracts.MintRecord{ID: k})
		*s.top = max(*s.top, k)
	}
	return out, nil
}

func (c scarceMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	if err := c.node.read(); err != nil {
		return nil, err
	}
	return c.wdMint.MintsFrom(ctx, id, n)
}

func (m noRecord) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (m *slowMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	if !calledBy(".checkMints") {
		return mintPage(ctx, m.wdMint, m, id, n)
	}
	delay := m.delay // once a read
	time.Sleep(delay)
	m.delay = 0
	defer func() { m.delay = delay }()
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (m sourceMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (m evictedMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (m changedMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (m notYetMint) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, m.wdMint, m, id, n)
}

func (b *otherBlock) MintsFrom(ctx context.Context, id uint64, n int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, b.mintAdapter, b, id, n)
}

func (n noBit) MintsFrom(ctx context.Context, id uint64, count int) ([]contracts.MintRecord, error) {
	return mintPage(ctx, n.mintAdapter, n, id, count)
}

// burnPage is the node's page of Token with each request as the wrapper's Burn shows it.
func burnPage(ctx context.Context, inner, wrapper contracts.Token, id uint64, n int) ([]contracts.BurnRecord, error) {
	page, err := inner.BurnsFrom(ctx, id, n)
	if err != nil {
		return nil, err
	}
	var out []contracts.BurnRecord
	for _, b := range page {
		r, ok, err := wrapper.Burn(ctx, b.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (o otherToken) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	return burnPage(ctx, o.Token, o, id, n)
}

func (goneToken) BurnsFrom(context.Context, uint64, int) ([]contracts.BurnRecord, error) {
	return nil, nil
}

func (k noTokenBelow) BurnsFrom(ctx context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	if id < k.n {
		k.t.Error("read the requests of claimed withdrawals", id)
	}
	return k.Token.BurnsFrom(ctx, id, n)
}

func (c scarceCerts) CertsDone(ctx context.Context, ty cert.Type, keys []string) ([]contracts.CertDone, error) {
	if err := c.node.read(); err != nil {
		return nil, err
	}
	return c.Custody.CertsDone(ctx, ty, keys)
}

func (s creditShown) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	out, err := s.Exchange.CertsDone(ctx, t, keys)
	if err != nil || !*s.on || t != cert.ExchangeCredit {
		return out, err
	}
	for i, k := range keys {
		if k == "0" {
			out[i] = contracts.CertDone{State: "applied"}
		}
	}
	return out, nil
}
