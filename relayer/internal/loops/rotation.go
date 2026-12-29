package loops

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// What a relayer signed with a former key is signed again with the present one: the same fact, message or claim, never
// another (spec 7.4, 7.8).

// ---- its keys, and who holds the present one ---------------------------------------------------

// OwnKeys are the signing keys Registry's records of node hold, the replaced ones included.
func OwnKeys(ctx context.Context, reg contracts.Registry, node [32]byte) ([]common.Address, error) {
	list, err := reg.Relayers(ctx)
	if err != nil {
		return nil, fmt.Errorf("loops: Registry's records: %w", err)
	}
	var out []common.Address
	for _, r := range list {
		if r.NodeWallet != node {
			continue
		}
		out = append(out, r.EvmSigner)
		for k := range min(r.Keys, maxRecordKeys) {
			b, ok, err := reg.Bind(ctx, r.ID, k)
			if err != nil {
				return nil, fmt.Errorf("loops: Bind %d of record %d: %w", k, r.ID, err)
			}
			if ok && !slices.Contains(out, b.EvmSigner) {
				out = append(out, b.EvmSigner)
			}
		}
	}
	return out, nil
}

// WithoutKey are the contracts, and "vault", whose set holds this relayer with another key than key; unread those that
// could not be asked. The vault is read at the finalized block.
func WithoutKey(ctx context.Context, e *Env, key common.Address) (missing, unread []string) {
	for t := cert.TargetToken; t <= cert.TargetRewards; t++ {
		c := e.Ten.Target(t)
		if c == nil {
			continue
		}
		s, err := c.CopySet(ctx, -1)
		if err != nil {
			unread = append(unread, t.String())
			continue
		}
		if slices.ContainsFunc(s.Members, func(m cert.Member) bool {
			return m.NodeWallet == e.Self.NodeWallet && m.Signer != key
		}) {
			missing = append(missing, t.String())
		}
	}
	if e.Vault == nil {
		return missing, unread
	}
	if e.Finalized == nil || e.Ten.Registry == nil {
		return missing, append(unread, "vault")
	}
	_, signers, err := e.Vault.Signers(ctx, e.Finalized.Number.Uint64())
	if err == nil && slices.Contains(signers, key) {
		return missing, unread
	}
	keys, err2 := OwnKeys(ctx, e.Ten.Registry, e.Self.NodeWallet)
	if err != nil || err2 != nil {
		return missing, append(unread, "vault")
	}
	// the vault's set names no node wallets
	if slices.ContainsFunc(keys, func(k common.Address) bool { return slices.Contains(signers, k) }) {
		missing = append(missing, "vault")
	}
	return missing, unread
}

// ---- certificates and messages of the vault ----------------------------------------------------

func (e *Env) signedByMe(digest [32]byte, sig [65]byte) bool {
	a, err := eip712.Recover(digest, sig)
	return err == nil && a == e.Signer.Address()
}

// ownSig is this relayer's signature of the signed certificate rec, whose fact is f, by the present key.
func (e *Env) ownSig(rec store.CertRecord, f cert.Fact) ([65]byte, error) {
	digest := cert.Digest(e.Cfg.Polygon.ChainID, f, e.bridge(), vaultAddress(e))
	if e.signedByMe(digest, rec.Sig) {
		return rec.Sig, nil
	}
	// only a Mint that is minted already is signed again here, for the participation
	p := ForNothing
	if rec.Type == cert.Mint {
		p = ForWitness
	}
	sig, err := e.SignerFor(p).SignDigest(digest)
	if err != nil {
		return sig, fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.ReplaceCertSigner(rec.Type, rec.Key, rec.Hash, digest, sig); err != nil {
		return sig, fmt.Errorf("loops: %s %s: %w", rec.Type.Name(), rec.Key, err)
	}
	return sig, nil
}

// ownVaultSig is sig, the stored signature of the vault message hash of (kind, nonce), or one of the present key that
// takes its place.
func (e *Env) ownVaultSig(kind string, nonce uint64, hash, digest [32]byte, sig [65]byte,
	p Purpose) ([65]byte, error) {
	if e.signedByMe(digest, sig) {
		return sig, nil
	}
	sig, err := e.SignerFor(p).SignDigest(digest)
	if err != nil {
		return sig, fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.ReplaceVaultSigner(kind, nonce, hash, digest, sig); err != nil {
		return sig, fmt.Errorf("loops: %s %d: %w", kind, nonce, err)
	}
	return sig, nil
}

// operatorKinds are the updates signed at the operator's command alone: no step signs them again by itself.
var operatorKinds = []string{"unpause", "whitelist", "founderremoval", "founderremovalcancel"}

// resignUpdates signs again, once in a process, what the operator signed with a former key for the nonce the vault
// takes next.
func (e *Env) resignUpdates(ctx context.Context) error {
	if e.updatesResigned {
		return nil
	}
	for _, kind := range operatorKinds {
		nonce, err := e.nextNonce(ctx, kind)
		if err != nil {
			return err
		}
		hash, _, ok, err := e.Store.VaultSig(kind, nonce)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		f, published, err := e.Pub.GetUpdate(kind, nonce)
		if err != nil || !ok || !published || common.HexToAddress(f.Signer) == e.Self.Signer {
			continue // without the message there is nothing to sign
		}
		m, err := parseUpdate(kind, nonce, f.Message)
		if err != nil {
			continue
		}
		got, _, err := e.hashMessage(m)
		if err != nil || got != hash {
			e.alarm(AlarmCertConflict, "update", kind, "nonce", nonce, "error", "the own file is not what was signed")
			continue
		}
		if err := e.signAndPublish(kind, nonce, m, e.Store.RecordVaultSig, ForNothing); err != nil {
			return err
		}
	}
	e.updatesResigned = true
	return nil
}

// ---- claims ------------------------------------------------------------------------------------

// myClaimFile reports that the claim file of id is there and signed by the present key.
func (e *Env) myClaimFile(id uint64) (bool, error) {
	f, ok, err := e.Pub.GetClaim(id)
	return ok && common.HexToAddress(f.Signer) == e.Self.Signer, err
}

// resignClaims signs again the claims of the unpaid withdrawals that have no file, or one of a former key: the stored
// claim, under the rules of a first signature. The list is made once in a process, since the key does not change in it; an id not done
// goes to its end.
func (e *Env) resignClaims(ctx context.Context, next uint64, over func() bool) error {
	if !e.resignListed {
		ids, err := e.Store.Unpaid()
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		for _, id := range ids {
			mine, err := e.myClaimFile(id)
			if err != nil {
				return fmt.Errorf("loops: claim %d: %w", id, err)
			}
			if !mine {
				e.resign = append(e.resign, id)
			}
		}
		e.resignListed = true
	}
	var errs []error
	var again []uint64
	buckets := map[uint64][]contracts.Withdrawal{}
	n, requests := 0, e.burnPages()
	for ; n < len(e.resign) && (n == 0 || !over()); n++ {
		id := e.resign[n]
		done, err := e.resignClaim(ctx, requests, id, next, buckets, over)
		if err = ignoreWait(err); err != nil {
			errs = append(errs, err)
		}
		if !done || err != nil {
			again = append(again, id)
		}
	}
	e.resign = append(slices.Clone(e.resign[n:]), again...)
	return errors.Join(errs...)
}

// resignClaim signs the stored claim of id again; buckets are those already proven in this step.
func (e *Env) resignClaim(ctx context.Context, requests *paged[contracts.BurnRecord], id, next uint64,
	buckets map[uint64][]contracts.Withdrawal,
	over func() bool) (done bool, err error) {
	if done, err := e.myClaimFile(id); done || err != nil {
		return done, err
	}
	if accepted, err := e.acceptedFalse(); err != nil {
		return false, err
	} else if _, isFalse := accepted[id]; isFalse {
		return true, nil // passed, never signed
	}
	if done, err := e.claimed(ctx, id); done || err != nil {
		return done, err
	}
	conflict := func(why any) (bool, error) {
		e.alarm(AlarmCertConflict, "critical", true, "withdrawalId", id, "error", why)
		return false, nil
	}
	// a file, if there is one, must be over the stored claim
	if _, _, err := e.ownClaim(id); errors.Is(err, store.ErrCorrupt) {
		return conflict(err)
	} else if err != nil {
		return false, err
	}
	signed, _, err := e.Store.SignedWithdrawal(id)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	w, kept, err := e.Ten.Custody.Withdrawal(ctx, id)
	switch {
	case err != nil:
		return false, fmt.Errorf("loops: withdrawal %d: %w", id, err)
	case kept && w.Hash != signed.ClaimHash:
		return conflict("Custody records another claim")
	case !kept && id >= next:
		return conflict("Custody has no such withdrawal")
	case kept:
		seq := signed.Seq
		if len(signed.BlockHash) == 0 || !e.Health.SafeToSign(seq) {
			seqs, err := e.firstSeen(ctx, []contracts.Withdrawal{w})
			if err != nil {
				return false, err
			}
			seq = seqs[0]
		}
		if done, err = e.withdrawal(ctx, requests, w, seq); done && err == nil {
			err = e.Store.DeleteReport(seenWithdrawal(id))
		}
		return done, err
	}
	// compacted: proven by its bucket's root, as a first signature. withdrawal refuses it if the stored claim is another
	if done, err = e.oldWithdrawal(ctx, requests, id, buckets, over); !done && err == nil {
		e.log().Info("signing a stored claim again waits", "withdrawalId", id,
			"why", "its root is not proven yet, or a pause holds it back")
	}
	if done && err == nil {
		err = e.Store.DeleteReport(seenWithdrawal(id))
	}
	return done, err
}
