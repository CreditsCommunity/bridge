package relayer

// The restart checks (spec 7.9): the store cannot see that it was deleted or replaced by an older copy, so before
// anything is signed it is compared with what this relayer published.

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
	// postedBack is how many blocks of Registry's posts are read for own signatures, as the pipeline does at its
	// first reading, and postPages bounds the calls that read them.
	postedBack = 20_000
	postPages  = 100
	// ownDownFor is how long the own URL is not asked after it did not answer.
	ownDownFor = 10 * time.Minute
)

// errBehind is a signature of this relayer that the store cannot take back.
var errBehind = errors.New("relayer: a signature of this relayer is published that the store does not hold")

// Recover makes the restart checks: it takes back this relayer's own published signatures, queues what is not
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
	had, err := r.d.Store.CertsSince(0)
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	im := &imports{r: r}
	err = errors.Join(im.ownFiles(ctx), im.ownURL(ctx))
	if err == nil {
		err = im.ownPosts(ctx)
	}
	if im.behind {
		r.behind = true
		r.maySign.Store(false)
		r.log.Error("alarm "+AlarmStoreBehind, "critical", true,
			"do", "restore the newest copy of the store; nothing is signed with this one")
	}
	if err != nil {
		return fmt.Errorf("relayer: own signatures: %w", err)
	}
	r.doubtful.Store(len(had) == 0 || im.taken > 0)

	if !r.behind {
		if err := r.pipe.Restore(ctx); err != nil && !onlyFull(err) {
			return fmt.Errorf("relayer: %w", err)
		}
		if err := r.pipe.RecheckSent(ctx); err != nil {
			return fmt.Errorf("relayer: %w", err)
		}
	}
	e := r.newEnv("recover", r.d.GuardTen)
	if err := e.Refresh(ctx); err != nil {
		r.log.Warn("restart: values not read", "error", err)
	}
	recent, err := r.d.Store.SignedSince(r.d.Clock.Now().Add(-recentSigned).UnixMilli())
	if err != nil {
		return fmt.Errorf("relayer: %w", err)
	}
	if !r.behind {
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
	}
	if err := r.checkBlocks(ctx, e, recent); err != nil {
		return fmt.Errorf("relayer: %w", err)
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
	taken  int
	behind bool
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
	case !found && t == cert.Genesis:
		im.taken++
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
	im.taken++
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
	blockHash, err2 := hexutil.Decode(f.CreditsBlockHash)
	if !ok || amount.Sign() <= 0 || amount.BitLen() > 256 || err1 != nil || len(creditsTo) != 32 || err2 != nil ||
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
	im.taken++
	return d.Store.RecordWithdrawal(store.Signed{ID: id, ClaimHash: hash, Seq: f.CreditsBlock, BlockHash: blockHash,
		Sig: sig, AtMs: d.Clock.Now().UnixMilli()})
}

// ownFiles reads what this server publishes.
func (im *imports) ownFiles(context.Context) error {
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
	ids, err := pub.ClaimIndex()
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

// ownURL reads the claims this relayer's public URL serves: a mirror may keep what the server lost. A URL that does
// not answer (a server that cannot reach itself) holds nothing back.
func (im *imports) ownURL(ctx context.Context) error {
	url := im.r.d.Cfg.Publish.PublicURL
	if url == "" {
		return nil
	}
	ids, err := im.r.d.Own.ClaimIndex(ctx, url)
	if err != nil {
		im.r.log.Warn("restart: own claim index not read through the public URL", "error", err)
		return nil
	}
	for _, id := range ids {
		if _, found, err := im.r.d.Store.SignedWithdrawal(id); err != nil {
			return err
		} else if found {
			continue
		}
		f, err := im.r.d.Own.Claim(ctx, url, id)
		if err != nil {
			im.r.log.Warn("restart: own claim not read through the public URL", "withdrawalId", id, "error", err)
			continue
		}
		if err := im.claim(f, id); err != nil {
			return err
		}
	}
	return nil
}

// ownPosts looks in Registry's history for signatures this node wallet posted. A post carries no fields: one the
// store has no certificate for cannot be taken back.
func (im *imports) ownPosts(ctx context.Context) error {
	d := im.r.d
	sync, err := d.Chain.Sync(ctx)
	if err != nil {
		return err
	}
	bridge := key32(d.Cfg.Contracts.Registry)
	scan := &publish.PostScan{Chain: d.Chain, Registry: bridge}
	cursor := max(sync.LastBlock-postedBack, 0) << 24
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
			if rec.Fields == "" && rec.Payload == "" {
				continue // signed outside the pipeline, and recorded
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
			return nil
		}
		if page >= postPages {
			return errors.New("Registry's posts are not read to the end")
		}
	}
}

// prior asks this relayer's own URL, while the store may be behind, whether another fact was signed under the key.
func (r *Relayer) prior(ctx context.Context, f cert.Fact) error {
	url := r.d.Cfg.Publish.PublicURL
	now := r.d.Clock.Now().UnixMilli()
	if url == "" || !r.doubtful.Load() || now-r.ownDownSeen.Load() < ownDownFor.Milliseconds() {
		return nil
	}
	file, err := r.d.Own.Cert(ctx, url, f.Type, f.Key())
	switch {
	case errors.Is(err, publish.ErrPeerNotFound):
		return nil
	case err != nil:
		r.ownDownSeen.Store(now)
		r.log.Warn("own URL not read before signing", "error", err)
		return nil
	}
	bridge := key32(r.d.Cfg.Contracts.Registry)
	old, err := cert.Parse(f.Type, file.Fields, file.Payload)
	if err != nil || old.Key() != f.Key() || old.StructHash(bridge) == f.StructHash(bridge) {
		return nil
	}
	sig, err := hexutil.Decode(file.Signature)
	if err != nil {
		return nil
	}
	im := &imports{r: r}
	digest := cert.Digest(r.d.Cfg.Polygon.ChainID, old, bridge, common.HexToAddress(r.d.Cfg.Polygon.Vault))
	if _, ok := im.own(digest, sig); !ok {
		return nil // not this relayer's: nobody can forge it
	}
	return fmt.Errorf("%w: another fact was published under this key", store.ErrConflict)
}
