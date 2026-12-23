package relayer

// The restart checks (spec 7.9) and the one rule that keeps a relayer whose store was lost, or replaced by an older
// copy, from signing a second, different fact:
//
//   - always, before the first signature for a subject the store does not hold, the file of that subject in this
//     relayer's own publish directory is read: an own signature there is taken into the store, and nothing else is
//     signed for the subject;
//   - the mark store-lost stays in the store for its whole life. It is set by a first start that finds, or cannot
//     rule out, a trace of this signer, as soon as anything of this relayer is found outside that the store lacks,
//     and by the operator. The program never clears it;
//   - until the own claim index has been read once by this process, every first signature goes as with the mark;
//   - with the mark, a first signature also needs "not there" from the own public URL and from Registry's posts, and
//     is not made for what its contracts show as applied. Peers are read for what they hold of this relayer only:
//     they publish their own signatures, so their "not there" says nothing.

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	recentSigned = 24 * time.Hour
	// postPages bounds the calls of one attempt that read Registry's posts; the next goes on.
	postPages = 100
	// FlagStoreLost is the mark; flagBorn that the store's first start was judged.
	FlagStoreLost = store.FlagStoreLost
	flagBorn      = "restart/born"
	// ownTimeout and peerTimeout bound one read of a subject; a peer that does not answer is left alone for peerAway.
	ownTimeout  = 5 * time.Second
	peerTimeout = 3 * time.Second
	peerAway    = 10 * time.Minute
)

// Recover makes the restart checks: it compares the store with what this relayer published, queues what is not
// settled, reads again what was sent, writes again the claim files that are gone and checks that the blocks of the
// burns signed in the last day are still in the chain. Until it has passed, nothing is signed.
func (r *Relayer) Recover(ctx context.Context) error {
	r.cycle.Lock()
	defer r.cycle.Unlock()
	return r.attempt(ctx)
}

func (r *Relayer) attempt(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, recoverLimit)
	defer cancel()
	r.attempted = r.d.Clock.Now()
	return r.recover(ctx)
}

func (r *Relayer) recover(ctx context.Context) error {
	defer r.gather()
	if err := r.readMembers(ctx, r.d.Ten.Registry); err != nil {
		return err
	}
	if r.watchOnly.Load() {
		return nil // nothing to sign; checked again once there is a record
	}
	born, err := r.d.Store.Flag(flagBorn)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	certs, err := r.d.Store.CertsSince(0)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	signed, err := r.d.Store.SignedSince(0)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	errPosts := r.readPosts(ctx)
	if err := r.readFiles(); err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	errURL := r.readIndex(ctx)
	if !born {
		if err := errors.Join(errPosts, errURL); err != nil && len(certs) == 0 && len(signed) == 0 {
			if err := r.lose("a new store, and the traces of this signer cannot be read: " + err.Error()); err != nil {
				return fmt.Errorf("relayer: %w", err)
			}
		}
		if err := r.d.Store.SetFlag(flagBorn, true); err != nil {
			return fmt.Errorf("relayer: %w", err)
		}
	}

	// the pause for a removed burn does not wait for the posts
	e := r.newEnv("recover", r.d.GuardTen)
	if err := e.Refresh(ctx); err != nil {
		r.log.Warn("restart: values not read", "error", err)
	}
	recent, err := r.d.Store.SignedSince(r.d.Clock.Now().Add(-recentSigned).UnixMilli())
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	if err := r.checkBlocks(ctx, e, recent); err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	if errPosts != nil {
		return fmt.Errorf("relayer: own posts in Registry: %w", errPosts)
	}

	if err := r.pipe.Restore(ctx); err != nil && !onlyFull(err) {
		return fmt.Errorf("relayer: %w", err)
	}
	if err := r.pipe.RecheckSent(ctx); err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	unpaid, err := r.d.Store.Unpaid()
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	for _, w := range recent {
		unpaid = append(unpaid, w.ID)
	}
	slices.Sort(unpaid)
	for _, id := range slices.Compact(unpaid) {
		if err := e.Republish(ctx, id); err != nil {
			return fmt.Errorf("relayer: %w", err)
		}
		for _, name := range e.Alarms {
			r.raise(name, true, "withdrawal "+strconv.FormatUint(id, 10))
		}
	}
	r.recovered = true
	// the checks of a new store found no trace of a lost one: genesis-sign need not ask the own URL
	if lost, err := r.d.Store.Flag(FlagStoreLost); err != nil {
		return fmt.Errorf("relayer: %w", err)
	} else if !lost && errURL == nil && r.noOwnGenesis(ctx) {
		if err := r.d.Store.SetFlag(store.FlagGenesisUnchecked, false); err != nil {
			return fmt.Errorf("relayer: %w", err)
		}
	}
	return nil
}

// noOwnGenesis reports that the public URL answered that it serves no genesis (review g5-rereview N-1), or that
// there is none to ask. Before the genesis the claim index is empty, so nothing else read here shows one.
func (r *Relayer) noOwnGenesis(ctx context.Context) bool {
	url, err := r.ownURL()
	if err != nil || url == "" {
		return err == nil
	}
	_, err = r.d.Own.Cert(ctx, url, cert.Genesis, "0")
	return errors.Is(err, publish.ErrPeerNotFound)
}

// onlyFull reports that every error of err is the pipeline's full queue: those certificates are queued later.
func onlyFull(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			if !onlyFull(e) {
				return false
			}
		}
		return true
	}
	return errors.Is(err, pipeline.ErrQueueFull)
}

// checkBlocks pauses when the Credits block of a burn signed lately is not the one signed from: the burn may be gone.
func (r *Relayer) checkBlocks(ctx context.Context, e *loops.Env, recent []store.Signed) error {
	var gone []uint64
	for _, w := range recent {
		if len(w.BlockHash) == 0 || w.Seq <= 0 {
			continue
		}
		b, err := r.d.Chain.Block(ctx, w.Seq)
		if err != nil {
			return fmt.Errorf("block %d of withdrawal %d: %w", w.Seq, w.ID, err)
		}
		if !slices.Equal(b.Hash, w.BlockHash) {
			gone = append(gone, w.ID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	const name = "signed-burn-removed"
	r.raise(name, true, fmt.Sprint("withdrawals ", gone))
	if err := loops.PauseFor(ctx, e, []loops.Failure{{Check: name, Critical: true}}); err != nil {
		// the watchdog finds it too and pauses again
		r.log.Error("restart: pause", "error", err)
	}
	return nil
}

// lose sets the mark, before anything else is done with what was found.
func (r *Relayer) lose(why string) error {
	lost, err := r.d.Store.Flag(FlagStoreLost)
	if err != nil || lost {
		return err
	}
	r.log.Error("alarm "+AlarmStoreLost, "why", why,
		"do", "every new signature is first compared with what this relayer published")
	return r.d.Store.SetFlag(FlagStoreLost, true)
}

// misfit is a signature of this relayer that the store cannot take back: the mark, and an alarm.
func (r *Relayer) misfit(what, why string) error {
	r.raise(loops.AlarmCertConflict, true, what+": "+why)
	return r.lose(what + ": " + why)
}

// own says whether sig over digest is this relayer's.
func (r *Relayer) own(digest [32]byte, sig []byte) (out [65]byte, ok bool) {
	if len(sig) != len(out) {
		return out, false
	}
	copy(out[:], sig)
	a, err := eip712.Recover(digest, out)
	return out, err == nil && a == r.d.Signer.Address()
}

func (r *Relayer) isSigner(s string) bool {
	return common.IsHexAddress(s) && common.HexToAddress(s) == r.d.Signer.Address()
}

func (r *Relayer) certDigest(f cert.Fact) [32]byte {
	return cert.Digest(r.d.Cfg.Polygon.ChainID, f, key32(r.d.Cfg.Contracts.Registry),
		common.HexToAddress(r.d.Cfg.Polygon.Vault))
}

func (r *Relayer) claimDigest(c eip712.Claim) [32]byte {
	chain := new(big.Int).SetUint64(r.d.Cfg.Polygon.ChainID)
	return eip712.Digest(eip712.VaultDomain(chain, common.HexToAddress(r.d.Cfg.Polygon.Vault)), c)
}

// seen is a file of this relayer about one subject: the signer it names, the hash of what it says, and take, which
// puts it into the store.
type seen struct {
	signer string
	hash   [32]byte
	take   func() error
}

// An error of seenCert or seenClaim says the file cannot be trusted as it is.
func (r *Relayer) seenCert(f publish.CertFile, t cert.Type, key string) (seen, error) {
	s := seen{signer: f.Signer}
	fact, err := cert.Parse(t, f.Fields, f.Payload)
	if err != nil || fact.Key() != key {
		return s, errors.New("the file does not give its fact")
	}
	s.hash = fact.StructHash(key32(r.d.Cfg.Contracts.Registry))
	raw, _ := hexutil.Decode(f.Signature)
	sig, ok := r.own(r.certDigest(fact), raw)
	if !ok || hexutil.Encode(s.hash[:]) != f.StructHash {
		return s, errors.New("the signature is not over the file's fact")
	}
	s.take = func() error { return r.takeCert(fact, s.hash, sig) }
	return s, nil
}

func (r *Relayer) seenClaim(f publish.ClaimFile, id uint64) (seen, error) {
	s := seen{signer: f.Signer}
	amount, ok := new(big.Int).SetString(f.Amount, 10)
	creditsTo, err := hexutil.Decode(f.CreditsTo)
	if !ok || amount.Sign() <= 0 || amount.BitLen() > 256 || err != nil || len(creditsTo) != 32 ||
		!common.IsHexAddress(f.To) || !common.IsHexAddress(f.Fallback) {
		return s, errors.New("the file does not give its claim")
	}
	c := eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
		Fallback: common.HexToAddress(f.Fallback)}
	copy(c.CreditsTo[:], creditsTo)
	s.hash = eip712.HashStruct(c)
	raw, _ := hexutil.Decode(f.Signature)
	sig, ok := r.own(r.claimDigest(c), raw)
	if !ok || hexutil.Encode(s.hash[:]) != f.ClaimHash {
		return s, errors.New("the signature is not over the file's claim")
	}
	s.take = func() error { return r.takeClaim(id, s.hash, sig) }
	return s, nil
}

func (r *Relayer) takeCert(fact cert.Fact, hash [32]byte, sig [65]byte) error {
	t, key := fact.Type, fact.Key()
	what := t.Name() + " " + key
	rec, found, err := r.d.Store.Cert(t, key)
	switch {
	case err != nil:
		return err
	case found && rec.Hash != hash:
		return r.misfit(what, "the store holds another fact")
	case found && rec.Sig != ([65]byte{}):
		return nil
	}
	if err := r.lose(what + " is published and not stored"); err != nil {
		return err
	}
	now := r.d.Clock.Now().UnixMilli()
	switch {
	case !found && t == cert.Genesis:
		return loops.ImportGenesis(r.d.Store, fact, hash, sig, now)
	case !found:
		var mask uint16
		for _, x := range cert.Targets(fact) {
			mask |= 1 << x
		}
		err := r.d.Store.RecordFact(store.CertRecord{Type: t, Key: key, Hash: hash, AtMs: now,
			Fields: fact.FieldsText(), Payload: fact.Payload, Targets: mask,
			Strict: t == cert.Burn || t == cert.ExchangeDebits})
		if err != nil {
			return err
		}
	}
	return r.d.Store.SetCertSig(t, key, hash, sig)
}

func (r *Relayer) takeClaim(id uint64, hash [32]byte, sig [65]byte) error {
	if r.d.Faults.Has(faults.FalseClaim) {
		return nil
	}
	what := "claim " + strconv.FormatUint(id, 10)
	old, found, err := r.d.Store.SignedWithdrawal(id)
	switch {
	case err != nil:
		return err
	case found && old.ClaimHash != hash:
		return r.misfit(what, "the store holds another claim")
	case found:
		return nil
	}
	if err := r.lose(what + " is published and not stored"); err != nil {
		return err
	}
	// without the file's block and hash, which nothing vouches for: the withdrawal step finds them on this node
	return r.d.Store.RecordWithdrawal(store.Signed{ID: id, ClaimHash: hash, Sig: sig, AtMs: r.d.Clock.Now().UnixMilli()})
}

// read takes into the store an own file that was found at start.
func (r *Relayer) read(what string, s seen, bad error) error {
	switch {
	case !r.isSigner(s.signer):
		return nil // another key's: nothing this one must keep to
	case bad != nil:
		return r.misfit(what, bad.Error())
	}
	return s.take()
}

// readFiles reads what this server publishes.
func (r *Relayer) readFiles() error {
	for i := range cert.TypeStrings {
		t := cert.Type(i)
		keys, err := r.d.Pub.CertKeys(t)
		if err != nil {
			return err
		}
		for _, key := range keys {
			f, ok, err := r.d.Pub.GetCert(t, key)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			s, bad := r.seenCert(f, t, key)
			if err := r.read(t.Name()+" "+key, s, bad); err != nil {
				return err
			}
		}
	}
	ids, err := r.d.Pub.ClaimIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, ok, err := r.d.Pub.GetClaim(id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		s, bad := r.seenClaim(f, id)
		if err := r.read("claim "+strconv.FormatUint(id, 10), s, bad); err != nil {
			return err
		}
	}
	return nil
}

// ownURL is this relayer's public URL, "" when the operator says the server cannot reach it.
func (r *Relayer) ownURL() (string, error) {
	switch {
	case r.d.Cfg.Relayer.OwnURLUnreachable:
		return "", nil
	case r.d.Cfg.Publish.PublicURL == "":
		return "", errors.New("publish.public_url is not set (relayer.own_url_unreachable = true if there is none to ask)")
	}
	return r.d.Cfg.Publish.PublicURL, nil
}

// listed is the ids of the claim indexes, this server's and the one the public URL serves.
func (r *Relayer) listed(ctx context.Context) ([]uint64, error) {
	ids, err := r.d.Pub.ClaimIndex()
	if err != nil {
		return nil, err
	}
	url, err := r.ownURL()
	if err != nil || url == "" {
		return ids, err
	}
	ctx, cancel := context.WithTimeout(ctx, ownTimeout)
	defer cancel()
	served, err := r.d.Own.ClaimIndex(ctx, url)
	if err != nil && !errors.Is(err, publish.ErrPeerNotFound) {
		return ids, fmt.Errorf("own claim index through the public URL: %w", err)
	}
	return append(ids, served...), nil
}

// marked says that a first signature is asked for outside: the store carries the mark, or what the own claim index
// lists is not yet known, and so neither is whether it lacks something.
func (r *Relayer) marked() (bool, error) {
	lost, err := r.d.Store.Flag(FlagStoreLost)
	return lost || !r.indexRead.Load(), err
}

// readIndex marks the store when an index lists a claim it does not hold, with its file or without. Until it has
// been read, each cycle tries again.
func (r *Relayer) readIndex(ctx context.Context) error {
	ids, listErr := r.listed(ctx)
	for _, id := range ids {
		if _, found, err := r.d.Store.SignedWithdrawal(id); err != nil {
			return err
		} else if !found {
			if err := r.lose("the claim index lists withdrawal " + strconv.FormatUint(id, 10)); err != nil {
				return err
			}
			break
		}
	}
	if listErr == nil {
		r.indexRead.Store(true)
	}
	return listErr
}

// readPosts reads the whole of Registry's history for the signatures this node wallet posted, and marks the store
// when it lacks one. A post carries no fields: it stays in r.posted, and its subject is signed only as it was.
func (r *Relayer) readPosts(ctx context.Context) error {
	if r.postScan == nil {
		r.postScan = &publish.PostScan{Chain: r.d.Chain, Registry: key32(r.d.Cfg.Contracts.Registry)}
	}
	var cursor int64
	for page := 0; ; page++ {
		posts, next, err := r.postScan.Since(ctx, cursor)
		if err != nil {
			return err
		}
		for _, p := range posts {
			if p.From != r.d.NodeWallet {
				continue
			}
			what := p.Type.Name() + " " + p.Key
			r.mu.Lock()
			r.posted[what] = p.Sig
			r.mu.Unlock()
			rec, found, err := r.d.Store.Cert(p.Type, p.Key)
			switch {
			case err != nil:
				return err
			case !found:
				if err := r.misfit(what, "posted, and not stored"); err != nil {
					return err
				}
			// the very signature stored, under this key or an earlier one; or signed outside the pipeline
			case rec.Sig == p.Sig || rec.Fields == "" && rec.Payload == "":
			default:
				fact, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
				if err != nil {
					return fmt.Errorf("stored %s: %w", what, err)
				}
				if _, ok := r.own(r.certDigest(fact), p.Sig[:]); !ok {
					if err := r.misfit(what, "the posted signature is over another fact"); err != nil {
						return err
					}
				}
			}
		}
		cursor = next
		if r.postScan.Complete() {
			r.postScan = nil
			return nil
		}
		if page >= postPages {
			return errors.New("Registry's posts are not read to the end")
		}
	}
}

// files is where the file of a subject is read from: this server's directory, its public URL or a peer.
type files interface {
	Cert(ctx context.Context, base string, t cert.Type, key string) (publish.CertFile, error)
	Claim(ctx context.Context, base string, id uint64) (publish.ClaimFile, error)
}

// ownDir is this server's publish directory.
type ownDir struct{ p *publish.Publisher }

func (d ownDir) Cert(_ context.Context, _ string, t cert.Type, key string) (publish.CertFile, error) {
	return there(d.p.GetCert(t, key))
}

func (d ownDir) Claim(_ context.Context, _ string, id uint64) (publish.ClaimFile, error) {
	return there(d.p.GetClaim(id))
}

func there[T any](v T, ok bool, err error) (T, error) {
	if err == nil && !ok {
		err = publish.ErrPeerNotFound
	}
	return v, err
}

type reader func(ctx context.Context, from files, base string) (seen, error)

// outside asks, for a subject the store does not hold, whether this relayer signed something for it elsewhere. found
// with no error: it signed the same, which is now in the store. An error that is store.ErrConflict: it signed another.
// Any other: not known yet, for this subject only.
func (r *Relayer) outside(ctx context.Context, what string, want [32]byte, read reader) (found bool, err error) {
	// judge takes one answer: an own file settles the subject
	judge := func(s seen, err error) (bool, error) {
		switch {
		case errors.Is(err, publish.ErrPeerNotFound), s.signer != "" && !r.isSigner(s.signer):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("relayer: %s: %w", what, err)
		}
		if err := s.take(); err != nil {
			return false, err
		}
		if s.hash != want {
			return true, fmt.Errorf("%w: this relayer published another %s", store.ErrConflict, what)
		}
		return true, nil
	}
	if found, err := judge(read(ctx, ownDir{r.d.Pub}, "")); found || err != nil {
		return found, err
	}
	marked, err := r.marked()
	if err != nil || !marked {
		return false, err
	}
	url, err := r.ownURL()
	if err != nil {
		return false, err
	}
	if url != "" {
		ctx, cancel := context.WithTimeout(ctx, ownTimeout)
		defer cancel()
		if found, err := judge(read(ctx, r.d.Own, url)); found || err != nil {
			return found, err
		}
	}
	for _, s := range r.fromPeers(ctx, read) {
		if found, err := judge(s, nil); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

// fromPeers reads a subject from every peer at once: what they hold of this relayer's. One that does not answer in
// time is left alone for a while.
func (r *Relayer) fromPeers(ctx context.Context, read reader) (out []seen) {
	ctx, cancel := context.WithTimeout(ctx, peerTimeout)
	defer cancel()
	type answer struct {
		url string
		s   seen
		err error
	}
	now := r.d.Clock.Now()
	urls := r.peerURLs()
	r.mu.Lock()
	urls = slices.DeleteFunc(urls, func(u string) bool { return now.Before(r.away[u]) })
	r.mu.Unlock()
	got := make(chan answer, len(urls)) // a peer deaf to ctx does not block
	waiting := map[string]bool{}
	for _, u := range urls {
		waiting[u] = true
		go func() {
			s, err := read(ctx, r.d.Peers, u)
			got <- answer{u, s, err}
		}()
	}
	for len(waiting) > 0 {
		select {
		case a := <-got:
			if ctx.Err() != nil {
				continue // too late: it counts as silent
			}
			delete(waiting, a.url)
			if a.err == nil && r.isSigner(a.s.signer) {
				out = append(out, a.s)
			}
		case <-ctx.Done():
			r.mu.Lock()
			for u := range waiting {
				r.away[u] = now.Add(peerAway)
			}
			r.mu.Unlock()
			return out
		}
	}
	return out
}

// applied says that every target of f shows it applied: nobody needs a signature of it.
func (r *Relayer) applied(ctx context.Context, f cert.Fact) bool {
	targets := cert.Targets(f)
	for _, t := range targets {
		c := r.d.Ten.Target(t)
		if c == nil {
			return false
		}
		cd, err := c.CertDone(ctx, f.Type, f.Key())
		if err != nil || cd.State != "applied" {
			return false
		}
	}
	return len(targets) > 0
}

// prior is asked before the first signature of a certificate's key.
func (r *Relayer) prior(ctx context.Context, f cert.Fact) error {
	lost, err := r.marked()
	if err != nil {
		return err
	}
	t, key := f.Type, f.Key()
	what, want := t.Name()+" "+key, f.StructHash(key32(r.d.Cfg.Contracts.Registry))
	if lost && r.applied(ctx, f) {
		return fmt.Errorf("relayer: %s is applied already: not signed with a lost store", what)
	}
	found, err := r.outside(ctx, what, want, func(ctx context.Context, from files, base string) (seen, error) {
		file, err := from.Cert(ctx, base, t, key)
		if err != nil {
			return seen{}, err
		}
		return r.seenCert(file, t, key)
	})
	if found || err != nil || !lost {
		return err
	}
	// a post keeps no fields: the signature it carries must be the one of this very fact
	r.mu.Lock()
	sig, posted := r.posted[what]
	r.mu.Unlock()
	if posted {
		if _, ok := r.own(r.certDigest(f), sig[:]); !ok {
			return fmt.Errorf("%w: this relayer posted another %s", store.ErrConflict, what)
		}
	}
	return nil
}

// priorClaim is asked before a claim the store does not hold is recorded. One paid on the vault is not asked for.
func (r *Relayer) priorClaim(ctx context.Context, c eip712.Claim) error {
	id := c.WithdrawalID
	what := "claim " + strconv.FormatUint(id, 10)
	found, err := r.outside(ctx, what, eip712.HashStruct(c), func(ctx context.Context, from files, base string) (seen, error) {
		file, err := from.Claim(ctx, base, id)
		if err != nil {
			return seen{}, err
		}
		return r.seenClaim(file, id)
	})
	if found || err != nil {
		return err
	}
	marked, err := r.marked()
	if err != nil || !marked {
		return err
	}
	ids, err := r.listed(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(ids, id) {
		r.raise(AlarmClaimMissing, true, what+" is listed in the claim index and its file is not found")
		return errors.New("relayer: " + what + " is listed and its file is not found")
	}
	return nil
}
