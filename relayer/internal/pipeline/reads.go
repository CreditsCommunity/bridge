package pipeline

// The reads of a SubmitStep that one reading serves for several certificates: the signer set of a target, once, and
// getCertsDone for the certificates still ahead in the queue. Both are kept as ready's reads are (kept): for this step
// only, for readyFresh, and until a relay of the step has ended.

import (
	"context"
	"fmt"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// copySet is the copy of target that counts for e (copies.of), the target's copy read once for the step.
func (p *Pipeline) copySet(ctx context.Context, e *entry, target cert.Target) (contracts.CopySet, bool) {
	cs := p.newCopies()
	if a := cs.ten.Target(target); a != nil {
		s, err := kept(p, "set "+target.String(), func() (contracts.CopySet, error) { return a.CopySet(ctx, -1) })
		if err != nil {
			p.log.Warn("pipeline: signer set", "target", target.String(), "error", err)
			return contracts.CopySet{}, false
		}
		cs.seen[target] = &s
	}
	return cs.of(ctx, e, target)
}

// keptDone is the answer of a page for one key, or single: the page could not be used and the key is read by itself.
type keptDone struct {
	v      contracts.CertDone
	err    error
	single bool
}

// certDoneAnew is certDone read now, taking nothing from the step's earlier reads or from the node's read cache: it
// confirms a record.
func (p *Pipeline) certDoneAnew(ctx context.Context, c contracts.Common, k id,
	t cert.Target) (contracts.CertDone, error) {
	delete(p.reads, fmt.Sprintf(doneName, t, k.t, k.key))
	return p.certDone(credits.NoRound(ctx), c, k, t)
}

// doneName names the step's kept getCertDone of a target, a type and a key.
const doneName = "done %s %d %s"

// certDone is getCertDone of k at target t, whose contract is c, read with the certificates of the same type and target
// that are ahead in the queue. A page the node did not answer fails each of them; one that cannot be used for what is in
// it leaves each to be read by itself.
func (p *Pipeline) certDone(ctx context.Context, c contracts.Common, k id, t cert.Target) (contracts.CertDone, error) {
	switch {
	case p.reads == nil, t != cert.TargetToken && t != cert.TargetMint && t != cert.TargetCustody &&
		t != cert.TargetExchange, k.t == cert.BandDay && t == cert.TargetExchange:
		return c.CertDone(ctx, k.t, k.key)
	}
	name := func(key string) string { return fmt.Sprintf(doneName, t, k.t, key) }
	if r, ok := p.reads[name(k.key)]; ok && time.Since(r.at) < readyFresh {
		d := r.v.(keptDone)
		if d.single {
			return c.CertDone(ctx, k.t, k.key)
		}
		return d.v, d.err
	}
	keys, asked := []string{k.key}, map[string]bool{k.key: true}
	for _, x := range p.ahead {
		if len(keys) == contracts.MaxKeys {
			break
		}
		if x.t != t || x.k.t != k.t || asked[x.k.key] {
			continue
		}
		if r, ok := p.reads[name(x.k.key)]; ok && time.Since(r.at) < readyFresh {
			continue
		}
		keys, asked[x.k.key] = append(keys, x.k.key), true
	}
	list, err := c.CertsDone(ctx, k.t, keys)
	if err == nil && len(list) != len(keys) {
		err = fmt.Errorf("%w: getCertsDone of %d keys answered %d", contracts.ErrAnswer, len(keys), len(list))
	}
	if err != nil && ctx.Err() != nil {
		return contracts.CertDone{}, err // cut by the step's time: nothing is known of the keys
	}
	at, single := time.Now(), err != nil && contracts.Unusable(err)
	for i, key := range keys {
		d := keptDone{err: err, single: single}
		if err == nil {
			d.v = list[i]
		}
		p.reads[name(key)] = keptRead{d, at}
	}
	if single {
		return c.CertDone(ctx, k.t, k.key)
	}
	d := p.reads[name(k.key)].v.(keptDone)
	return d.v, d.err
}
