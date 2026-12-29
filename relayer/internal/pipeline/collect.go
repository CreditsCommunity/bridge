package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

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
	// The bounds of the posted signatures kept for certificates not queued, per sender.
	maxPostKeys = 1024
	maxPostSigs = 2
	// maxPostsPerStep bounds the paid posts of one PostStep, each of which waits for consensus.
	maxPostsPerStep = 16
	// A post whose outcome is unknown or refused may be lost: it is made again, at most maxPostTries times in all,
	// when Registry's history, read to its end repostAfterMs later, does not show it. By then the node has given
	// every call an outcome (it fails a pending one after about 100 blocks).
	maxPostTries  = 3
	repostAfterMs = 10 * 60 * 1000
)

// postCache keeps the posted signatures of certificates not queued. Only members of a signer set get an entry, and
// each has its own bounds, so a sender can only push out what it posted itself; a stranger's post is never kept.
type postCache struct{ senders map[[32]byte]*senderPosts }

type senderPosts struct {
	sigs  map[id][][65]byte
	order []id // oldest first
}

func (c *postCache) put(from [32]byte, k id, sig [65]byte) {
	s := c.senders[from]
	if s == nil {
		if c.senders == nil {
			c.senders = map[[32]byte]*senderPosts{}
		}
		s = &senderPosts{sigs: map[id][][65]byte{}}
		c.senders[from] = s
	}
	old, ok := s.sigs[k]
	if !ok {
		s.order = append(s.order, k)
		if len(s.order) > maxPostKeys {
			delete(s.sigs, s.order[0])
			s.order = s.order[1:]
		}
	}
	if slices.Contains(old, sig) {
		return
	}
	old = append(old, sig)
	s.sigs[k] = old[max(0, len(old)-maxPostSigs):]
}

func (c *postCache) take(k id) (out [][65]byte) {
	for _, s := range c.senders {
		if sigs, ok := s.sigs[k]; ok {
			out = append(out, sigs...)
			delete(s.sigs, k)
			s.order = slices.DeleteFunc(s.order, func(x id) bool { return x == k })
		}
	}
	return out
}

// keep drops the senders who are members no longer.
func (c *postCache) keep(members map[[32]byte]bool) {
	for from := range c.senders {
		if !members[from] {
			delete(c.senders, from)
		}
	}
}

func (c *postCache) len() (n int) {
	for _, s := range c.senders {
		for _, sigs := range s.sigs {
			n += len(sigs)
		}
	}
	return n
}

// copies reads each target's copy once per step.
type copies struct {
	p    *Pipeline
	ten  contracts.Ten
	seen map[cert.Target]*contracts.CopySet
	// failed: a copy could not be read, so nobody is known not to be a member.
	failed bool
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
				c.failed = true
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
		signer, rest, _ := bytes.Cut(row, []byte(":"))
		node, _, _ := bytes.Cut(rest, []byte(":"))
		wallet, err := base58.Decode(string(node))
		if common.IsHexAddress(string(signer)) && err == nil && len(wallet) == 32 {
			out = append(out, cert.Member{Signer: common.HexToAddress(string(signer)), NodeWallet: [32]byte(wallet)})
		}
	}
	return out
}

// wallets are the node wallets of the members of the copies of targets.
func (c *copies) wallets(ctx context.Context, e *entry, targets []cert.Target) map[[32]byte]bool {
	out := map[[32]byte]bool{}
	for _, t := range targets {
		if set, ok := c.of(ctx, e, t); ok {
			for _, m := range set.Members {
				out[m.NodeWallet] = true
			}
		}
	}
	return out
}

// open are the targets of k not yet settled.
func (p *Pipeline) open(k id, targets []cert.Target) ([]cert.Target, error) {
	var out []cert.Target
	for _, t := range targets {
		rec, _, err := p.d.Store.RelayState(k.t, k.key, t)
		if err != nil {
			return nil, fmt.Errorf("pipeline: %w", err)
		}
		if rec.State != store.RelayDone && rec.State != store.RelayFinal {
			out = append(out, t)
		}
	}
	return out, nil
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

// openWait is how long a certificate missing from a peer's open.json waits before its single file is asked.
const openWait = 30 * time.Second

type peer struct {
	signer common.Address
	url    string
	want   []wanted
}

// wanted is a signature asked of a peer: what tells it is one, and whether the certificate was signed openWait ago.
type wanted struct {
	k       id
	hash    string
	digest  [32]byte
	members map[common.Address]bool
	old     bool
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
// within its own time budget: from a member's open.json of each type, and file by file for what is not in it and was
// signed openWait ago, or from a member that has none. It and reads the new post calls. A signature is kept only if it is over this relayer's
// fact and by a member of a target's copy; what a peer serves is otherwise ignored.
func (p *Pipeline) Collect(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.postsRead = false
	defer p.writeOpen()
	if err := p.resignFormer(ctx); err != nil {
		p.log.Warn("signing again with the running key", "error", err)
	}
	cs := p.newCopies()
	members := map[id]map[common.Address]bool{}
	var want []id
	for _, k := range p.ids {
		e := p.q[k]
		m := map[common.Address]bool{}
		targets := e.Targets
		if len(e.Extra) > 0 {
			// only the copies still behind are asked
			var err error
			if targets, err = p.open(k, targets); err != nil {
				return err
			}
		}
		for _, t := range targets {
			if set, ok := cs.of(ctx, e, t); ok {
				for _, x := range set.Members {
					m[x.Signer] = true
				}
			}
		}
		var more bool
		if len(e.Extra) > 0 {
			// every one of them, past any majority
			for _, x := range e.Extra {
				m[x.Signer] = m[x.Signer] || len(targets) > 0
			}
			for signer, wanted := range m {
				_, have := e.sigs[signer]
				more = more || wanted && !have
			}
		} else {
			var err error
			if more, err = p.incomplete(ctx, cs, k, e); err != nil {
				return err
			}
		}
		members[k] = m
		if more {
			want = append(want, k)
		}
	}

	var peers []*peer
	urls := p.d.MemberURLs()
	p.round++
	asked := p.nowMs()
	for signer, url := range urls {
		if signer == p.self {
			continue
		}
		x := &peer{signer: signer, url: url}
		for i := range want {
			// each cycle starts elsewhere, so that a slow peer's budget reaches every certificate in turn
			k := want[(i+p.round)%len(want)]
			e := p.q[k]
			if _, have := e.sigs[signer]; members[k][signer] && !have {
				x.want = append(x.want, wanted{k: k, hash: hexutil.Encode(e.hash[:]), digest: e.digest, members: members[k],
					old: asked-e.signedAtMs >= openWait.Milliseconds()})
			}
		}
		if len(x.want) > 0 {
			peers = append(peers, x)
		}
	}
	results := make([]fetched, len(peers))
	var wg sync.WaitGroup
	p.checkOwn(ctx, urls[p.self], &wg)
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
	return p.readPosts(ctx, cs, members)
}

// checkOwn reads, once per PostAfter, a file this relayer published through its own public URL, as a peer would.
func (p *Pipeline) checkOwn(ctx context.Context, url string, wg *sync.WaitGroup) {
	now := p.nowMs()
	k := p.published
	if url == "" || k.key == "" || p.ownCheck != 0 && now-p.ownCheck < p.d.Cfg.PostAfter.Milliseconds() {
		return
	}
	p.ownCheck = now
	own := p.d.Own
	if own == nil {
		own = p.d.Peers
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		budget, cancel := context.WithTimeout(ctx, p.peerBudget)
		defer cancel()
		_, err := own.Cert(budget, url, k.t, k.key)
		switch {
		case err == nil:
			p.ownSince = 0
		case ctx.Err() == nil && p.ownSince == 0:
			p.log.Warn("pipeline: own published file not readable", "error", err)
			p.ownSince = now
		}
	}()
}

// fetch reads the files of one peer until its budget ends or it fails to answer.
func (p *Pipeline) fetch(ctx context.Context, x *peer) (out fetched) {
	budget, cancel := context.WithTimeout(ctx, p.peerBudget)
	defer cancel()
	// answered notes what a request told of the peer; false ends the reading of it
	answered := func(err error) bool {
		switch {
		case err == nil, errors.Is(err, publish.ErrPeerNotFound), errors.Is(err, publish.ErrBadAnswer),
			errors.Is(err, publish.ErrTooLarge):
			out.answered = true // reachable: the file is there, or missing or bad
			return budget.Err() == nil
		case ctx.Err() == nil: // else the caller gave up: the peer is not to blame
			out.failed = true
		}
		return false
	}
	// files are the open.json read, by type and key; nil for a type the peer has none of
	files := map[cert.Type]map[string][]publish.OpenSig{}
	// full are the types whose file holds as many as one can: the oldest may have been left out of it
	full := map[cert.Type]bool{}
	// stopped: nothing more is asked of the peer; what the files already read hold is still taken
	stopped := false
	for _, w := range x.want {
		file, read := files[w.k.t]
		if !read {
			if stopped {
				continue
			}
			list, err := p.d.Peers.Open(budget, x.url, w.k.t)
			if err == nil {
				file, full[w.k.t] = map[string][]publish.OpenSig{}, len(list) >= publish.MaxOpen
				for _, s := range list {
					file[s.Key] = append(file[s.Key], s)
				}
			}
			files[w.k.t] = file
			stopped = !answered(err)
		}
		if file != nil {
			if sig, ok := w.among(file); ok {
				out.sigs = append(out.sigs, peerSig{w.k, sig})
				continue
			}
			if !w.old && !full[w.k.t] {
				continue
			}
		}
		if stopped {
			continue
		}
		f, err := p.d.Peers.Cert(budget, x.url, w.k.t, w.k.key)
		if err == nil {
			if sig, err := hexutil.Decode(f.Signature); err == nil && len(sig) == 65 {
				out.sigs = append(out.sigs, peerSig{w.k, [65]byte(sig)})
			}
		}
		stopped = !answered(err)
	}
	return out
}

// among is the first signature of file that is over w's own fact and by a member.
func (w wanted) among(file map[string][]publish.OpenSig) (sig [65]byte, ok bool) {
	for _, s := range file[w.k.key] {
		if s.Hash != w.hash {
			continue
		}
		b, err := hexutil.Decode(s.Sig)
		if err != nil || len(b) != 65 {
			continue
		}
		if a, err := recovered(w.digest, [65]byte(b)); err == nil && w.members[a] {
			return [65]byte(b), true
		}
	}
	return sig, false
}

// readPosts takes the new posts of members: a queued certificate keeps a signature of a member of its targets'
// copies over its fact; for another the signature waits in the cache. A post of anyone else, or of a form no
// contract takes, is dropped before it is kept.
func (p *Pipeline) readPosts(ctx context.Context, cs *copies, members map[id]map[common.Address]bool) error {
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
	var anyMember map[[32]byte]bool // of every configured copy, read when needed
	senders := map[id]map[[32]byte]bool{}
	for _, s := range posts {
		k := id{s.Type, s.Key}
		if e, ok := p.q[k]; ok {
			if s.From == p.d.Self && s.Sig == e.sigs[p.self] {
				e.landed = true
			}
			from, seen := senders[k]
			if !seen {
				from = cs.wallets(ctx, e, e.Targets)
				for _, x := range e.Extra {
					from[x.NodeWallet] = true
				}
				senders[k] = from
			}
			if !from[s.From] {
				continue
			}
			if a, err := recovered(e.digest, s.Sig); err == nil && members[k][a] {
				e.add(s.Sig)
			}
			continue
		}
		if anyMember == nil {
			var all []cert.Target
			for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
				all = append(all, t)
			}
			anyMember = cs.wallets(ctx, &entry{}, all)
			if !cs.failed {
				p.posted.keep(anyMember)
			}
		}
		// without the fact there is no digest to check against: only the signature's form
		if _, err := recovered([32]byte{1}, s.Sig); err == nil && anyMember[s.From] {
			p.posted.put(s.From, k, s.Sig)
		}
	}
	p.postsRead = p.d.Posts.Complete()
	if cs.failed {
		return nil // the same posts are read again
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

// PostStep posts this relayer's signature of each incomplete certificate on Registry, once unless lost, while a member's files
// have been unreachable for PostAfter. While its own files cannot be read through its public URL for PostAfter, or it
// has none, every queued certificate is posted, complete or not: the others need the signature. So too, PostAfter after
// signing, with the fault no-https, which publishes nothing.
func (p *Pipeline) PostStep(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	ten := p.d.Ten()
	if ten.Registry == nil || p.held() {
		return nil
	}
	now, after := p.nowMs(), p.d.Cfg.PostAfter.Milliseconds()
	cs := p.newCopies()
	own := p.d.MemberURLs()[p.self]
	posted := 0
	var errs []error
	for _, k := range p.ids {
		if posted >= maxPostsPerStep {
			break
		}
		if p.delivered(k) {
			continue
		}
		e := p.q[k]
		// unread: nobody can fetch this relayer's signature, so every queued certificate is posted
		unread := p.d.Faults.Has(faults.NoHTTPS) && now-e.signedAtMs >= after ||
			!p.d.Faults.Has(faults.NoHTTPS) && (own == "" || p.ownSince != 0 && now-p.ownSince >= after)
		due := unread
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
		if !more && !unread {
			continue
		}
		name, send, err := p.postAttempt(k, e, now)
		if err != nil {
			return err
		}
		if !send {
			continue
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
		e.postedAtMs = now
	}
	return errors.Join(errs...)
}

// postName is the intent of the n-th post of k: post/, post2/, post3/. The number is in the prefix, which no key can
// imitate.
func postName(k id, n int) string {
	prefix := "post"
	if n > 1 {
		prefix += strconv.Itoa(n)
	}
	return prefix + "/" + k.t.Name() + "/" + k.key
}

// postAgain lets the last post of k be made once more: it carried the signature of a former key.
func (p *Pipeline) postAgain(k id) error {
	for n := maxPostTries; n > 0; n-- {
		_, ok, err := p.d.Store.IntentState(postName(k, n))
		if err == nil && ok {
			err = p.d.Store.SetIntentState(postName(k, n), store.IntentPending)
		}
		if err != nil {
			return fmt.Errorf("pipeline: %w", err)
		}
		if ok {
			return nil
		}
	}
	return nil
}

// postAttempt is the intent of the post to make now for k, send false for none: the first one; one that was not
// known to be sent; or, repostAfterMs after one that Registry's history does not show, the next.
func (p *Pipeline) postAttempt(k id, e *entry, now int64) (name string, send bool, err error) {
	attempt := func(n int) string { return postName(k, n) }
	last, state := 0, store.IntentPending
	for n := 1; n <= maxPostTries; n++ {
		s, ok, err := p.d.Store.IntentState(attempt(n))
		if err != nil {
			return "", false, fmt.Errorf("pipeline: %w", err)
		}
		if ok {
			last, state = n, s
		}
	}
	switch {
	case state == store.IntentDone:
		return "", false, nil // it landed
	case last > 0 && e.landed:
		if err := p.d.Store.SetIntentState(attempt(last), store.IntentDone); err != nil {
			return "", false, fmt.Errorf("pipeline: %w", err)
		}
		return "", false, nil
	case last > 0 && state == store.IntentSent:
		if e.postedAtMs == 0 {
			e.postedAtMs = now // a restart forgot when: wait again
		}
		if !p.postsRead || last == maxPostTries || now-e.postedAtMs < repostAfterMs {
			return "", false, nil
		}
		last++
	}
	name = attempt(max(last, 1))
	if _, err := p.d.Store.Intent(name, e.hash, now); err != nil {
		return "", false, fmt.Errorf("pipeline: %w", err)
	}
	return name, true, nil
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
