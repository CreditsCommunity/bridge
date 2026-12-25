package pipeline_test

// The pipeline asks getCertsDone for the keys of its queue: each fault these tests make on getCertDone is made here on
// the answer for the same key in the page.

import (
	"context"
	"slices"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// eachKey is a page made of single reads.
func eachKey(ctx context.Context, one func(context.Context, cert.Type, string) (contracts.CertDone, error),
	t cert.Type, keys []string) ([]contracts.CertDone, error) {
	var out []contracts.CertDone
	for _, k := range keys {
		d, err := one(ctx, t, k)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func (c custodyHook) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	if c.certDone != nil {
		return eachKey(ctx, c.certDone, t, keys)
	}
	return c.Custody.CertsDone(ctx, t, keys)
}

func (c exchangeHook) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	if c.certDone != nil {
		return eachKey(ctx, c.certDone, t, keys)
	}
	return c.Exchange.CertsDone(ctx, t, keys)
}

func (c shown) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	out, err := c.Custody.CertsDone(ctx, t, keys)
	i := slices.Index(keys, "0")
	if err != nil || t != cert.Burn || i < 0 {
		return out, err
	}
	if c.reads != nil {
		*c.reads++
	}
	if *c.state != "" {
		out[i] = contracts.CertDone{State: *c.state}
	}
	return out, nil
}

// A page of this node takes as long as one record.
func (s slowReads) CertsDone(ctx context.Context, t cert.Type, keys []string) ([]contracts.CertDone, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.each):
	}
	return s.anyMint.CertsDone(ctx, t, keys)
}
