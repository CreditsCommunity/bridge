package relayer

// The restart checks (spec 7.9): the store cannot see that it was deleted or replaced by an older copy, and a
// relayer with such a store must never sign a second, different fact. So from each start the store is in doubt, and
// nothing is signed, until one complete reconciliation has passed: this relayer's published files, what its public
// URL serves and its posts in Registry, all read to the end and all fitting the store. The other relayers publish
// their own signatures alone, so no peer holds a copy of this one's.
//
// A new relayer and one that lost everything are told apart by those three only: with no file, an answer of its own
// URL that it has no claim, and no post in the whole of Registry's history, there is no earlier signature to keep to.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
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
	// The store's flags: in doubt from a start until a complete reconciliation; young once it started empty or took a
	// signature back.
	flagInDoubt = "restart/inDoubt"
	flagYoung   = "restart/young"
	// unverifiedList is the ids of the claims taken back whose block is not yet found on this node.
	unverifiedList = "restart/unverified"
)

// errBehind is a signature of this relayer that the store cannot take back.
var errBehind = errors.New("relayer: a signature of this relayer is published that the store does not hold")

// Recover makes the restart checks: it reconciles the store with this relayer's published signatures, queues what is
// not settled, reads again what was sent, writes again the claim files that are gone and checks that the blocks of
// the burns signed in the last day are still in the chain. Until it has passed, nothing is signed.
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
	// first of all, so that no early return and no crash leaves a half-imported store taken as whole
	if err := r.d.Store.SetFlag(flagInDoubt, true); err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	if err := r.readMembers(ctx, r.d.Ten.Registry); err != nil {
		return err
	}
	if r.watchOnly.Load() {
		return nil // nothing to sign; checked again once there is a record
	}
	had, err := r.d.Store.CertsSince(0)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	young, err := r.d.Store.Flag(flagYoung)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	if len(had) == 0 && !young {
		if err := r.d.Store.SetFlag(flagYoung, true); err != nil {
			return fmt.Errorf("relayer: %w", err)
		}
		young = true
	}
	r.young.Store(young)

	im := &imports{r: r}
	// each source is read whatever the others do; the pass is complete only if all were read to the end
	incomplete := errors.Join(im.ownFiles(), im.ownURL(ctx), im.ownPosts(ctx))
	if im.behind && !r.behind {
		r.behind = true
		r.maySign.Store(false)
		r.log.Error("alarm "+AlarmStoreBehind, "critical", true,
			"do", "restore the newest copy of the store; nothing is signed with this one")
	}

	// the pause for a removed burn does not wait for the reconciliation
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
	if r.behind {
		r.recovered = true // nothing more to try with this store; it stays in doubt and signs nothing
		return nil
	}
	if incomplete != nil {
		return fmt.Errorf("relayer: the store is in doubt, own signatures were not all read: %w", incomplete)
	}
	if err := r.d.Store.SetFlag(flagInDoubt, false); err != nil {
		return fmt.Errorf("relayer: %w", err)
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
	return nil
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

// imports takes this relayer's own published signatures into the store: each checked, its own signature over the
// same digest.
type imports struct {
	r      *Relayer
	behind bool
}

// taking marks the store young before anything is written into it.
func (im *imports) taking() error {
	im.r.young.Store(true)
	return im.r.d.Store.SetFlag(flagYoung, true)
}

func (im *imports) lose(what string, why any) {
	im.behind = true
	im.r.log.Error("restart: a published signature of this relayer does not fit the store", "what", what, "why", why)
}

// own says whether sig over digest is this relayer's.
func (im *imports) own(digest [32]byte, sig []byte) (out [65]byte, ok bool) {
	if len(sig) != len(out) {
		return out, false
	}
	copy(out[:], sig)
	a, err := eip712.Recover(digest, out)
	return out, err == nil && a == im.r.d.Signer.Address()
}

func (im *imports) claimsOwnSigner(s string) bool {
	return common.IsHexAddress(s) && common.HexToAddress(s) == im.r.d.Signer.Address()
}

func (im *imports) cert(f publish.CertFile, t cert.Type, key string) error {
	if !im.claimsOwnSigner(f.Signer) {
		return nil // another key's: nothing this one must keep to
	}
	what := t.Name() + " " + key
	fact, err := cert.Parse(t, f.Fields, f.Payload)
	if err != nil || fact.Key() != key {
		im.lose(what, "the file does not give its fact")
		return nil
	}
	d := im.r.d
	bridge := key32(d.Cfg.Contracts.Registry)
	hash := fact.StructHash(bridge)
	raw, _ := hexutil.Decode(f.Signature)
	sig, ok := im.own(cert.Digest(d.Cfg.Polygon.ChainID, fact, bridge, common.HexToAddress(d.Cfg.Polygon.Vault)), raw)
	if !ok || hexutil.Encode(hash[:]) != f.StructHash {
		im.lose(what, "the signature is not over the file's fact")
		return nil
	}
	rec, found, err := d.Store.Cert(t, key)
	switch {
	case err != nil:
		return err
	case found && rec.Hash != hash:
		im.lose(what, "the store holds another fact")
		return nil
	case found && rec.Sig != ([65]byte{}):
		return nil
	}
	if err := im.taking(); err != nil {
		return err
	}
	switch {
	case !found && t == cert.Genesis:
		return loops.ImportGenesis(d.Store, fact, hash, sig, d.Clock.Now().UnixMilli())
	case !found:
		targets := cert.Targets(fact)
		var mask uint16
		for _, x := range targets {
			mask |= 1 << x
		}
		err := d.Store.RecordFact(store.CertRecord{Type: t, Key: key, Hash: hash, AtMs: d.Clock.Now().UnixMilli(),
			Fields: fact.FieldsText(), Payload: fact.Payload, Targets: mask,
			Strict: t == cert.Burn || t == cert.ExchangeDebits})
		if err != nil {
			return err
		}
	}
	return d.Store.SetCertSig(t, key, hash, sig)
}

func (im *imports) claim(f publish.ClaimFile, id uint64) error {
	d := im.r.d
	if !im.claimsOwnSigner(f.Signer) || d.Faults.Has(faults.FalseClaim) {
		return nil
	}
	what := "claim " + strconv.FormatUint(id, 10)
	amount, ok := new(big.Int).SetString(f.Amount, 10)
	creditsTo, err1 := hexutil.Decode(f.CreditsTo)
	if !ok || amount.Sign() <= 0 || amount.BitLen() > 256 || err1 != nil || len(creditsTo) != 32 ||
		!common.IsHexAddress(f.To) || !common.IsHexAddress(f.Fallback) {
		im.lose(what, "the file does not give its claim")
		return nil
	}
	claim := eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
		Fallback: common.HexToAddress(f.Fallback)}
	copy(claim.CreditsTo[:], creditsTo)
	hash := eip712.HashStruct(claim)
	domain := eip712.VaultDomain(new(big.Int).SetUint64(d.Cfg.Polygon.ChainID), common.HexToAddress(d.Cfg.Polygon.Vault))
	raw, _ := hexutil.Decode(f.Signature)
	sig, ok := im.own(eip712.Digest(domain, claim), raw)
	if !ok || hexutil.Encode(hash[:]) != f.ClaimHash {
		im.lose(what, "the signature is not over the file's claim")
		return nil
	}
	old, found, err := d.Store.SignedWithdrawal(id)
	switch {
	case err != nil:
		return err
	case found && old.ClaimHash != hash:
		im.lose(what, "the store holds another claim")
		return nil
	case found:
		return nil
	}
	if err := im.taking(); err != nil {
		return err
	}
	// without the file's block and hash, which nothing vouches for: listed before it is recorded, to be found on
	// this node
	if err := im.r.listUnverified(func(ids []uint64) []uint64 { return append(ids, id) }); err != nil {
		return err
	}
	return d.Store.RecordWithdrawal(store.Signed{ID: id, ClaimHash: hash, Sig: sig, AtMs: d.Clock.Now().UnixMilli()})
}

// ownFiles reads what this server publishes.
func (im *imports) ownFiles() error {
	pub := im.r.d.Pub
	for i := range cert.TypeStrings {
		t := cert.Type(i)
		keys, err := pub.CertKeys(t)
		if err != nil {
			return err
		}
		for _, key := range keys {
			f, ok, err := pub.GetCert(t, key)
			if err != nil {
				return err
			}
			if ok {
				if err := im.cert(f, t, key); err != nil {
					return err
				}
			}
		}
	}
	ids, err := pub.ClaimIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, ok, err := pub.GetClaim(id)
		if err != nil {
			return err
		}
		if ok {
			if err := im.claim(f, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ownURL reads the claims this relayer's public URL serves: a mirror may keep what the server lost. Only an answer
// counts: the index, or that there is none.
func (im *imports) ownURL(ctx context.Context) error {
	d := im.r.d
	url := d.Cfg.Publish.PublicURL
	switch {
	case d.Cfg.Relayer.OwnURLUnreachable:
		return nil // the operator's choice, with its alarm
	case url == "":
		return errors.New("publish.public_url is not set (relayer.own_url_unreachable = true if there is none to ask)")
	}
	ids, err := d.Own.ClaimIndex(ctx, url)
	if errors.Is(err, publish.ErrPeerNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("own claim index through the public URL: %w", err)
	}
	for _, id := range ids {
		if _, found, err := d.Store.SignedWithdrawal(id); err != nil {
			return err
		} else if found {
			continue
		}
		f, err := d.Own.Claim(ctx, url, id)
		if errors.Is(err, publish.ErrPeerNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("own claim %d through the public URL: %w", id, err)
		}
		if err := im.claim(f, id); err != nil {
			return err
		}
	}
	return nil
}

// ownPosts looks in the whole of Registry's history for signatures this node wallet posted. A post carries no
// fields: one the store has no certificate for cannot be taken back.
func (im *imports) ownPosts(ctx context.Context) error {
	d := im.r.d
	bridge := key32(d.Cfg.Contracts.Registry)
	if im.r.postScan == nil {
		im.r.postScan = &publish.PostScan{Chain: d.Chain, Registry: bridge}
	}
	scan := im.r.postScan
	var cursor int64
	for page := 0; ; page++ {
		posts, next, err := scan.Since(ctx, cursor)
		if err != nil {
			return err
		}
		for _, p := range posts {
			if p.From != d.NodeWallet {
				continue
			}
			what := p.Type.Name() + " " + p.Key
			rec, found, err := d.Store.Cert(p.Type, p.Key)
			if err != nil {
				return err
			}
			if !found {
				im.lose(what, "posted, and no certificate of it is stored or published")
				continue
			}
			// the very signature stored, under this key or an earlier one; or signed outside the pipeline
			if rec.Sig == p.Sig || rec.Fields == "" && rec.Payload == "" {
				continue
			}
			fact, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
			if err != nil {
				return fmt.Errorf("stored %s: %w", what, err)
			}
			digest := cert.Digest(d.Cfg.Polygon.ChainID, fact, bridge, common.HexToAddress(d.Cfg.Polygon.Vault))
			if _, ok := im.own(digest, p.Sig[:]); !ok {
				im.lose(what, "the posted signature is over another fact")
			}
		}
		cursor = next
		if scan.Complete() {
			im.r.postScan = nil
			return nil
		}
		if page >= postPages {
			return errors.New("Registry's posts are not read to the end")
		}
	}
}

// listUnverified changes the list of the claims taken back without a block.
func (r *Relayer) listUnverified(change func([]uint64) []uint64) error {
	r.unverified.Lock()
	defer r.unverified.Unlock()
	var ids []uint64
	data, found, err := r.d.Store.Report(unverifiedList)
	if err != nil {
		return err
	}
	if found {
		if err := json.Unmarshal(data, &ids); err != nil {
			return fmt.Errorf("relayer: %s: %w", unverifiedList, store.ErrCorrupt)
		}
	}
	ids = change(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if !found && len(ids) == 0 {
		return nil
	}
	if data, err = json.Marshal(ids); err != nil {
		return err
	}
	return r.d.Store.PutReport(unverifiedList, data)
}

// verifyImports gives the claims taken back their block: that of the burn as this node's archive has it, and its
// hash from the chain. Until then such a claim forbids another for its id, and signed-burn-removed leaves it out.
func (r *Relayer) verifyImports(ctx context.Context, e *loops.Env) error {
	var ids []uint64
	if err := r.listUnverified(func(l []uint64) []uint64 { ids = slices.Clone(l); return l }); err != nil {
		return err
	}
	done := map[uint64]bool{}
	for _, id := range ids {
		signed, ok, err := r.d.Store.SignedWithdrawal(id)
		if err != nil {
			return err
		}
		if !ok {
			continue // a crash before the record: the next reconciliation takes it again
		}
		if len(signed.BlockHash) != 0 {
			done[id] = true
			continue
		}
		rec, err := e.Records.Get(ctx, archive.Burns, id)
		if err != nil || !rec.Final || rec.Burn == nil || rec.Seq <= 0 {
			continue // not yet
		}
		b := rec.Burn
		claim := eip712.Claim{WithdrawalID: id, Kind: b.Kind, To: b.To, Amount: big.NewInt(int64(b.Amount)),
			CreditsTo: b.CreditsTo, Fallback: b.Fallback}
		if eip712.HashStruct(claim) != signed.ClaimHash {
			r.raise(loops.AlarmCertConflict, true, fmt.Sprintf("withdrawal %d: the claim taken back is not the burn", id))
			continue
		}
		block, err := r.d.Chain.Block(ctx, rec.Seq)
		if err != nil {
			return fmt.Errorf("relayer: block %d: %w", rec.Seq, err)
		}
		if err := r.d.Store.SetWithdrawalBlock(id, signed.ClaimHash, rec.Seq, block.Hash); err != nil {
			return err
		}
		done[id] = true
	}
	if len(done) == 0 {
		return nil
	}
	return r.listUnverified(func(l []uint64) []uint64 {
		return slices.DeleteFunc(l, func(id uint64) bool { return done[id] })
	})
}

// prior asks this relayer's own URL, before the first signature of a key by a young store, whether another fact was
// signed under it. Only an answer counts: an error refuses this key, and lets no other pass.
func (r *Relayer) prior(ctx context.Context, f cert.Fact) error {
	url := r.d.Cfg.Publish.PublicURL
	if !r.young.Load() || r.d.Cfg.Relayer.OwnURLUnreachable || url == "" {
		return nil // without a URL nothing passes the reconciliation
	}
	file, err := r.d.Own.Cert(ctx, url, f.Type, f.Key())
	switch {
	case errors.Is(err, publish.ErrPeerNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("relayer: the own URL does not say whether this key was signed: %w", err)
	}
	bridge := key32(r.d.Cfg.Contracts.Registry)
	old, err := cert.Parse(f.Type, file.Fields, file.Payload)
	if err != nil || old.Key() != f.Key() {
		return errors.New("relayer: the own URL serves a file of this key that cannot be read")
	}
	if old.StructHash(bridge) == f.StructHash(bridge) {
		return nil
	}
	sig, err := hexutil.Decode(file.Signature)
	if err != nil {
		return errors.New("relayer: the own URL serves a file of this key that cannot be read")
	}
	im := &imports{r: r}
	digest := cert.Digest(r.d.Cfg.Polygon.ChainID, old, bridge, common.HexToAddress(r.d.Cfg.Polygon.Vault))
	if _, ok := im.own(digest, sig); !ok {
		return nil // not this relayer's: nobody can forge it
	}
	return fmt.Errorf("%w: another fact was published under this key", store.ErrConflict)
}
