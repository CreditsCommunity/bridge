package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// postsBack and postsAtStart are the blocks read again behind the cursor: a post the node marked failed before its
	// state row existed is skipped once, and a restart forgets the posts of certificates not signed yet.
	postsBack    = 200
	postsAtStart = 20_000
	// The cursor of PostScan is seq << postRankBits | index.
	postRankBits = 24
	maxPostKeys  = 4096
	maxPostSigs  = 64
	// maxPostsPerStep bounds the paid posts of one PostStep, each of which waits for consensus.
	maxPostsPerStep = 16
)

// postCache keeps the posted signatures of certificates not queued, bounded; the oldest key goes first. Losing one
// only loses the fallback channel: the peer's file and a later read still serve.
type postCache struct {
	sigs  map[id][][65]byte
	order []id
}

func (c *postCache) put(k id, sig [65]byte) {
	if c.sigs == nil {
		c.sigs = map[id][][65]byte{}
	}
	old, ok := c.sigs[k]
	if !ok {
		c.order = append(c.order, k)
		if len(c.order) > maxPostKeys {
			delete(c.sigs, c.order[0])
			c.order = c.order[1:]
		}
	}
	if slices.Contains(old, sig) {
		return
	}
	old = append(old, sig)
	c.sigs[k] = old[max(0, len(old)-maxPostSigs):]
}

func (c *postCache) take(k id) [][65]byte {
	out, ok := c.sigs[k]
	if ok {
		delete(c.sigs, k)
		c.order = slices.DeleteFunc(c.order, func(x id) bool { return x == k })
	}
	return out
}

// copies reads each target's copy once per step.
type copies struct {
	p    *Pipeline
	ten  contracts.Ten
	seen map[cert.Target]*contracts.CopySet
}

func (p *Pipeline) newCopies() *copies {
	return &copies{p: p, ten: p.d.Ten(), seen: map[cert.Target]*contracts.CopySet{}}
}

// of is the copy of target that counts for e; ok is false when there is none. Before its genesis a contract holds
// no copy, and Genesis is counted on set 0, which its payload carries.
func (c *copies) of(ctx context.Context, e *entry, target cert.Target) (contracts.CopySet, bool) {
	got, ok := c.seen[target]
	if !ok {
		if a := c.ten.Target(target); a != nil {
			s, err := a.CopySet(ctx, -1)
			if err != nil {
				c.p.log.Warn("pipeline: signer set", "target", target.String(), "error", err)
				return contracts.CopySet{}, false
			}
			got = &s
		}
		c.seen[target] = got
	}
	if got == nil {
		return contracts.CopySet{}, false
	}
	if len(got.Members) == 0 {
		if e.Fact.Type == cert.Genesis {
			m := genesisMembers(e.Fact)
			return contracts.CopySet{Members: m}, len(m) > 0
		}
		return contracts.CopySet{}, false
	}
	return *got, true
}

// genesisMembers reads set 0 of a Genesis payload that cert.Parse accepted: signer:nodeWallet:evmWallet,...|versions.
func genesisMembers(f cert.Fact) (out []cert.Member) {
	set, _, _ := bytes.Cut([]byte(f.Payload), []byte("|"))
	for _, row := range bytes.Split(set, []byte(",")) {
		signer, _, _ := bytes.Cut(row, []byte(":"))
		if common.IsHexAddress(string(signer)) {
			out = append(out, cert.Member{Signer: common.HexToAddress(string(signer))})
		}
	}
	return out
}

// memberSig is a signature of a member of a copy; bit is the member's place in signer order.
type memberSig struct {
	sig [65]byte
	bit int
}

// of are the collected signatures of members, sorted by signer.
func (e *entry) of(members []cert.Member) []memberSig {
	sorted := slices.Clone(members)
	slices.SortFunc(sorted, func(a, b cert.Member) int { return bytes.Compare(a.Signer[:], b.Signer[:]) })
	var out []memberSig
	for i, m := range sorted {
		if s, ok := e.sigs[m.Signer]; ok {
			out = append(out, memberSig{s, i})
		}
	}
	return out
}

func mask(sigs []memberSig) (m uint64) {
	for _, s := range sigs {
		m |= 1 << (s.bit % 64)
	}
	return m
}

// incomplete reports that e still wants signatures for a target: below the threshold, or refused or waiting at the
// bar Bonds does not show (every signature counts then).
func (p *Pipeline) incomplete(ctx context.Context, cs *copies, k id, e *entry) (bool, error) {
	for _, t := range e.Targets {
		rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
		if err != nil {
			return false, fmt.Errorf("pipeline: %w", err)
		}
		if rec.State == store.RelayDone || rec.State == store.RelayFinal {
			continue
		}
		set, ok := cs.of(ctx, e, t)
		if !ok {
			continue
		}
		have := len(e.of(set.Members))
		if have < cert.Need(e.Fact, cert.ThresholdsOf(len(set.Members))) ||
			(rec.Refusals > 0 || raisedBar(e.Fact, t)) && have < len(set.Members) {
			return true, nil
		}
	}
	return false, nil
}

type peer struct {
	signer common.Address
	url    string
	want   []id
}

type peerSig struct {
	k   id
	sig [65]byte
}

type fetched struct {
	sigs             []peerSig
	answered, failed bool
}

// Collect fetches the signatures the queued certificates lack from the members' files, all peers at once and each
// within its own time budget, and reads the new post calls. A signature is kept only if it is over this relayer's
// fact and by a member of a target's copy; what a peer serves is otherwise ignored.
func (p *Pipeline) Collect(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cs := p.newCopies()
	members := map[id]map[common.Address]bool{}
	var want []id
	for _, k := range p.ids {
		e := p.q[k]
		m := map[common.Address]bool{}
		for _, t := range e.Targets {
			if set, ok := cs.of(ctx, e, t); ok {
				for _, x := range set.Members {
					m[x.Signer] = true
				}
			}
		}
		members[k] = m
		more, err := p.incomplete(ctx, cs, k, e)
		if err != nil {
			return err
		}
		if more {
			want = append(want, k)
		}
	}

	var peers []*peer
	urls := p.d.MemberURLs()
	p.round++
	for signer, url := range urls {
		if signer == p.self {
			continue
		}
		x := &peer{signer: signer, url: url}
		for i := range want {
			// each cycle starts elsewhere, so that a slow peer's budget reaches every certificate in turn
			k := want[(i+p.round)%len(want)]
			if _, have := p.q[k].sigs[signer]; members[k][signer] && !have {
				x.want = append(x.want, k)
			}
		}
		if len(x.want) > 0 {
			peers = append(peers, x)
		}
	}
	results := make([]fetched, len(peers))
	var wg sync.WaitGroup
	for i, x := range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = p.fetch(ctx, x)
		}()
	}
	wg.Wait()
	now := p.nowMs()
	for i, r := range results {
		for _, s := range r.sigs {
			e := p.q[s.k]
			a, err := recovered(e.digest, s.sig)
			if err != nil || !members[s.k][a] {
				continue
			}
			e.add(s.sig)
		}
		signer := peers[i].signer
		switch {
		case r.answered:
			delete(p.down, signer)
		case r.failed:
			if _, ok := p.down[signer]; !ok {
				p.down[signer] = now
			}
		}
	}
	return p.readPosts(ctx, members)
}

// fetch reads the files of one peer until its budget ends or it fails to answer.
func (p *Pipeline) fetch(ctx context.Context, x *peer) (out fetched) {
	budget, cancel := context.WithTimeout(ctx, p.peerBudget)
	defer cancel()
	for _, k := range x.want {
		f, err := p.d.Peers.Cert(budget, x.url, k.t, k.key)
		switch {
		case err == nil:
			out.answered = true
			sig, err := hexutil.Decode(f.Signature)
			if err == nil && len(sig) == 65 {
				out.sigs = append(out.sigs, peerSig{k, [65]byte(sig)})
			}
		case errors.Is(err, publish.ErrPeerNotFound), errors.Is(err, publish.ErrBadAnswer),
			errors.Is(err, publish.ErrTooLarge):
			out.answered = true // reachable: the file is missing or bad
		case ctx.Err() != nil: // the caller gave up: the peer is not to blame
			return out
		default:
			out.failed = true
			return out
		}
		if budget.Err() != nil {
			return out
		}
	}
	return out
}

// readPosts adds the posted signatures of queued certificates and keeps those of others for later.
func (p *Pipeline) readPosts(ctx context.Context, members map[id]map[common.Address]bool) error {
	if p.d.Posts == nil {
		return nil
	}
	stored, err := p.d.Store.Cursor(store.CurRegistryPostScan)
	if err != nil {
		return fmt.Errorf("pipeline: %w", err)
	}
	if !p.scanned {
		p.scanned, p.postFrom = true, max(0, int64(stored)-postsAtStart<<postRankBits)
	}
	posts, next, err := p.d.Posts.Since(ctx, p.postFrom)
	if err != nil {
		return fmt.Errorf("pipeline: %w", err)
	}
	for _, s := range posts {
		k := id{s.Type, s.Key}
		e, ok := p.q[k]
		if !ok {
			p.posted.put(k, s.Sig)
			continue
		}
		if a, err := recovered(e.digest, s.Sig); err == nil && members[k][a] {
			e.add(s.Sig)
		}
	}
	// the same value is kept until the scan is done with it: PostScan reads a long history over several calls
	if next != p.postFrom {
		p.postFrom = max(0, next-postsBack<<postRankBits)
		if uint64(next) > stored {
			if err := p.d.Store.SetCursor(store.CurRegistryPostScan, uint64(next)); err != nil {
				return fmt.Errorf("pipeline: %w", err)
			}
		}
	}
	return nil
}

// PostStep posts this relayer's signature of each incomplete certificate on Registry, once, while a member's files
// have been unreachable for PostAfter. With the fault no-https, which publishes nothing, it posts its own after
// PostAfter.
func (p *Pipeline) PostStep(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	ten := p.d.Ten()
	if ten.Registry == nil {
		return nil
	}
	now, after := p.nowMs(), p.d.Cfg.PostAfter.Milliseconds()
	cs := p.newCopies()
	posted := 0
	var errs []error
	for _, k := range p.ids {
		if posted >= maxPostsPerStep {
			break
		}
		e := p.q[k]
		due := p.d.Faults.Has(faults.NoHTTPS) && now-e.signedAtMs >= after
		for signer, since := range p.down {
			due = due || now-since >= after && p.member(ctx, cs, e, signer)
		}
		if !due {
			continue
		}
		more, err := p.incomplete(ctx, cs, k, e)
		if err != nil {
			return err
		}
		if !more && !p.d.Faults.Has(faults.NoHTTPS) {
			continue
		}
		name := "post/" + k.t.Name() + "/" + k.key
		fresh, err := p.d.Store.Intent(name, e.hash, now)
		if err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		if !fresh {
			state, _, err := p.d.Store.IntentState(name)
			if err != nil {
				return fmt.Errorf("pipeline: %w", err)
			}
			if state != store.IntentPending {
				continue
			}
		}
		posted++
		err = ten.Registry.Post(ctx, k.t, k.key, e.sigs[p.self])
		if err != nil {
			errs = append(errs, fmt.Errorf("pipeline: post %s %s: %w", k.t.Name(), k.key, err))
			if !errors.Is(err, contracts.ErrRefused) && !outcomeUnknown(err) {
				continue // nothing was sent: again next time
			}
		}
		if err := p.d.Store.SetIntentState(name, store.IntentSent); err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
	}
	return errors.Join(errs...)
}

// member reports that signer is in the copy of a target of e.
func (p *Pipeline) member(ctx context.Context, cs *copies, e *entry, signer common.Address) bool {
	for _, t := range e.Targets {
		if set, ok := cs.of(ctx, e, t); ok &&
			slices.ContainsFunc(set.Members, func(m cert.Member) bool { return m.Signer == signer }) {
			return true
		}
	}
	return false
}
