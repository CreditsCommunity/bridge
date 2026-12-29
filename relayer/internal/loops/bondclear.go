package loops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// BondClear (Decision 28) releases the bond of a relayer that left, and slashUnbound takes the one of a member whose
// key nobody can slash.

const (
	// AlarmVaultViewDiffers: Bonds' view of the vault shows a signer nonce the own node's finalized vault does not.
	AlarmVaultViewDiffers = "bondclear-vault-differs"
	// AlarmHeldViewDiffers is critical: a contract's held view is not the own vault at its hour.
	AlarmHeldViewDiffers = "vault-view-differs"
	// AlarmUnboundInert: a member's key is not bound in Bonds and its bond is not locked, so nothing can slash it.
	AlarmUnboundInert = "unbound-inert"
	// AlarmUnboundNotBound: the Bind of a member's key can be relayed, but Bonds has not taken it in 7 days.
	AlarmUnboundNotBound = "unbound-not-bound"
	// AlarmFramedMember is critical: a set names a key for a member that signed no Bind for it.
	AlarmFramedMember = "framed-member"

	clearDelayMs = 30 * 86_400_000
	clearHourMs  = 3_600_000
	// clearsAStep bounds the leaving wallets one step checks, in turn; each at most once an hour.
	clearsAStep = 8
	unboundMs   = 7 * 86_400_000
)

// waiting is why a BondClear is not signed yet.
func waiting(why string) (cert.Fact, bool, string, error) { return cert.Fact{}, false, why, nil }

// BondClearOf is the BondClear of a leaving node wallet (Decision 28), or why it is not due. at is the same for every
// relayer: it comes from the chains' records only. A reason starting "reading" means a history is not read through.
func BondClearOf(ctx context.Context, e *Env, nodeWallet [32]byte) (cert.Fact, bool, string, error) {
	none := cert.Fact{}
	bonds := e.Ten.Bonds
	bond, ok, err := bonds.Bond(ctx, nodeWallet)
	if err != nil {
		return none, false, "", fmt.Errorf("loops: %w", err)
	}
	switch {
	case !ok:
		return waiting("no bond")
	case bond.SlashID >= 0:
		return waiting("slashed")
	case !bond.Locked:
		return waiting("inert bond")
	case bond.ExitNonce < 0:
		return waiting("no exit: still a member")
	case bond.ClearedExitNonce == bond.ExitNonce:
		return waiting("cleared already")
	case bond.RemovedFromVaultAt == 0:
		return waiting("not removed from the vault yet")
	}
	copySet, err := bonds.CopySet(ctx, -1)
	if err != nil {
		return none, false, "", fmt.Errorf("loops: %w", err)
	}
	exit := uint64(bond.ExitNonce)
	// a wallet missing from a set from before the exit may just not have joined it yet
	if copySet.Nonce < exit {
		return waiting("Bonds' set is behind the exit")
	}
	if slices.ContainsFunc(copySet.Members, func(m cert.Member) bool { return m.NodeWallet == nodeWallet }) {
		return waiting("still a member of Bonds' set")
	}
	base := max(bond.ExitAtMs, bond.RemovedFromVaultAt) + clearDelayMs
	if base > e.View.NowMs {
		return waiting("not due: 30 days have not passed")
	}
	if why, err := e.vaultPast(ctx, exit); err != nil || why != "" {
		return none, false, why, err
	}
	custodySet, err := e.Ten.Custody.CopySet(ctx, -1)
	if err != nil {
		return none, false, "", fmt.Errorf("loops: %w", err)
	}
	if custodySet.Nonce < exit {
		return waiting("Custody's signer history is behind the exit")
	}
	keys, lifeStart, why, err := e.walletKeys(ctx, nodeWallet)
	if err != nil || why != "" {
		return none, false, why, err
	}
	walk, err := e.walkClaims(ctx)
	if err != nil {
		return none, false, "", err
	}
	if walk == nil || !walk.complete {
		return waiting("reading the vault's claims")
	}
	if why, err := e.claimsOf(ctx, walk, keys); err != nil || why != "" {
		return none, false, why, err
	}
	token, done, err := e.tokenPauses(ctx)
	if err != nil {
		return none, false, "", err
	}
	if !done {
		return waiting("reading Token's history")
	}
	// while Token holds it, it can open a pause: once out, those it opened are all in what was read
	if token.Members == nil || token.Set < exit || slices.Contains(token.Members, nodeWallet) {
		return waiting("Token's set still holds it")
	}
	// what the vault's events say of it is complete only past its removal
	if e.Finalized.Time > math.MaxInt64/1000 || int64(e.Finalized.Time)*1000 < bond.RemovedFromVaultAt {
		return waiting("reading the vault up to its removal")
	}
	vault, done, err := e.vaultPauses(ctx)
	if err != nil {
		return none, false, "", err
	}
	if !done {
		return waiting("reading the vault's pauses")
	}
	spans := slices.Clone(token.Closed)
	for _, p := range vault.Closed {
		if slices.Contains(keys, p.Signer) {
			p.Wallet = nodeWallet
			spans = append(spans, p)
		}
	}
	switch {
	case len(token.Closed) >= maxPauses || len(vault.Closed) >= maxPauses:
		return waiting("too many pauses to count")
	case e.View.TokenPause.Kind != 0 && e.View.TokenPause.HasBy && e.View.TokenPause.By == nodeWallet ||
		slices.Contains(token.pending, nodeWallet):
		return waiting("pause open on Token")
	}
	if token.Open && token.Opener == nodeWallet {
		return waiting("pause open on Token")
	}
	if vault.Open && slices.Contains(keys, vault.Opener) {
		return waiting("pause open on the vault")
	}
	at := base
	for _, p := range spans {
		if p.Wallet == nodeWallet && p.Start >= lifeStart && p.End > p.Start {
			at += p.End - p.Start
		}
	}
	at = (at + clearHourMs - 1) / clearHourMs * clearHourMs
	if at > e.View.NowMs {
		return waiting("not due: the pauses it started are added")
	}
	f, err := cert.NewBondClear(nodeWallet, exit, uint64(at))
	if err != nil {
		return none, false, "", fmt.Errorf("loops: %w", err)
	}
	return f, true, "", nil
}

// vaultPast is why the vault is not known to be past the set of the exit: Bonds' view of it and the own node's
// finalized vault must both show that nonce.
func (e *Env) vaultPast(ctx context.Context, exit uint64) (string, error) {
	view, hour, err := e.Ten.Bonds.VaultView(ctx)
	if err != nil {
		return "", fmt.Errorf("loops: %w", err)
	}
	if view.SignerNonce < exit {
		return "Bonds' view of the vault is behind the exit", nil
	}
	own, err := e.Vault.Values(ctx, e.Finalized.Number.Uint64())
	if err != nil {
		return "", e.evmError(err)
	}
	if own.SignerNonce < exit {
		if e.Finalized.Time >= (hour+1)*3600 {
			e.alarm(AlarmVaultViewDiffers, "critical", true, "exitNonce", exit, "vault", own.SignerNonce)
		}
		return "the own node's vault is behind the exit", nil
	}
	return "", nil
}

// walletKeys are the keys of a node wallet that Custody's sets held, and when its last life began; why is set when one
// of them has a false claim.
func (e *Env) walletKeys(ctx context.Context, wallet [32]byte) (keys []common.Address, lifeStart int64, why string,
	err error) {
	history, err := e.signerHistory(ctx)
	if err != nil {
		return nil, 0, "", err
	}
	life := -1
	for _, h := range history {
		k, ok, err := e.Ten.Bonds.Key(ctx, h.Signer)
		if err != nil {
			return nil, 0, "", fmt.Errorf("loops: %w", err)
		}
		bound := ok && k.NodeWallet == wallet
		if h.NodeWallet != wallet && !bound || slices.Contains(keys, h.Signer) {
			continue
		}
		keys = append(keys, h.Signer)
		if bound && (k.LifeIndex > life || k.LifeIndex == life && k.From < lifeStart) {
			life, lifeStart = k.LifeIndex, k.From
		}
		_, proven, err := e.Ten.Custody.FalseClaimOf(ctx, h.Signer)
		if err != nil {
			return nil, 0, "", fmt.Errorf("loops: %w", err)
		}
		if proven {
			return nil, 0, "a key of it has a false claim", nil
		}
	}
	return keys, lifeStart, "", nil
}

// claimsOf is why the vault's claims do not clear keys: every one they signed must be Custody's payment.
func (e *Env) claimsOf(ctx context.Context, walk *claimWalk, keys []common.Address) (string, error) {
	const unattributed = "the vault took an unattributed claim while a key of it was in its set"
	mine := func(k common.Address) bool { return slices.Contains(keys, k) }
	if slices.ContainsFunc(walk.Keys, mine) {
		return unattributed, nil
	}
	for _, x := range walk.Entries {
		signed := slices.ContainsFunc(x.Sigs, func(s claimSig) bool { return mine(s.Signer) })
		// an empty set is one not read yet: any key may be in it
		inSet := x.Unattributed && (len(x.Set) == 0 || slices.ContainsFunc(x.Set, mine))
		if !signed && !inSet {
			continue
		}
		if !x.Known {
			return unattributed, nil
		}
		j, err := e.judgeClaim(ctx, x.Claim.claim())
		switch {
		case err != nil:
			return "", err
		case j.view == claimMatches:
		case x.Unattributed:
			return unattributed, nil
		case j.view == claimFalse:
			return "a paid claim differs from Custody's record", nil
		default:
			return "a paid claim differs or is not checked: " + j.why, nil
		}
	}
	return "", nil
}

type clearTry struct {
	AtMs int64 `json:"atMs"`
}

// ClearWait is why the BondClear of a leaving node wallet waits, as this relayer last saw it, and since when.
type ClearWait struct {
	NodeWallet string
	Why        string
	SinceMs    int64
}

const (
	clearWaitsReport = "bondclear-waiting"
	// clearSigned is the wait of one this relayer has done its part of.
	clearSigned = "signed by this relayer: not applied yet"
)

// ClearWaits are the BondClears this relayer knows to be waiting, by wallet.
func ClearWaits(e *Env) ([]ClearWait, error) {
	var all map[string]ClearWait
	if err := e.load(clearWaitsReport, &all); err != nil {
		return nil, err
	}
	out := make([]ClearWait, 0, len(all))
	for _, w := range all {
		out = append(out, w)
	}
	slices.SortFunc(out, func(a, b ClearWait) int { return strings.Compare(a.NodeWallet, b.NodeWallet) })
	return out, nil
}

// noteClearWait keeps why the BondClear of wallet waits, and says so when the reason changes.
func (e *Env) noteClearWait(wallet, why string) error {
	all := map[string]ClearWait{}
	if err := e.load(clearWaitsReport, &all); err != nil {
		return err
	}
	if all[wallet].Why == why {
		return nil
	}
	e.log().Info("BondClear waits", "nodeWallet", wallet, "why", why)
	all[wallet] = ClearWait{wallet, why, e.View.NowMs}
	return e.save(clearWaitsReport, all)
}

// keepClearWaits drops the waits of the wallets that are not leaving any more.
func (e *Env) keepClearWaits(leaving []contracts.Bond) error {
	var all map[string]ClearWait
	if err := e.load(clearWaitsReport, &all); err != nil || len(all) == 0 {
		return err
	}
	maps.DeleteFunc(all, func(wallet string, _ ClearWait) bool {
		return !slices.ContainsFunc(leaving, func(b contracts.Bond) bool { return base58.Encode(b.NodeWallet[:]) == wallet })
	})
	return e.save(clearWaitsReport, all)
}

// BondClearStep signs the BondClear of each leaving node wallet that is due, a wallet checked once an hour.
func BondClearStep(ctx context.Context, e *Env) error {
	if e.Ten.Bonds == nil || e.Ten.Custody == nil || e.Vault == nil || e.Finalized == nil ||
		!e.CanSign(cert.BondClear, false) {
		return nil
	}
	seq, ok := e.deepSeq()
	if !ok {
		return nil
	}
	history, err := e.signerHistory(ctx)
	if err != nil {
		return err
	}
	var leaving []contracts.Bond
	seen := map[[32]byte]bool{}
	for _, h := range history {
		if seen[h.NodeWallet] {
			continue
		}
		seen[h.NodeWallet] = true
		b, ok, err := e.Ten.Bonds.Bond(ctx, h.NodeWallet)
		if err != nil {
			return fmt.Errorf("loops: %w", err)
		}
		if ok && b.ExitNonce >= 0 && b.ClearedExitNonce != b.ExitNonce && b.SlashID < 0 && b.Locked {
			leaving = append(leaving, b)
		}
	}
	if err := e.keepClearWaits(leaving); err != nil || len(leaving) == 0 {
		return err
	}
	var turn int
	if err := e.load("bondclear-turn", &turn); err != nil {
		return err
	}
	var errs []error
	checked := 0
	for range len(leaving) {
		turn %= len(leaving)
		b := leaving[turn]
		turn++
		did, err := e.clearBond(ctx, b, seq)
		if err != nil {
			errs = append(errs, fmt.Errorf("bond of %s: %w", base58.Encode(b.NodeWallet[:]), err))
		}
		if did {
			checked++
		}
		if checked >= clearsAStep || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(append(errs, e.save("bondclear-turn", turn))...)
}

// clearBond signs the BondClear of a leaving bond when it is due; did: it was looked at.
func (e *Env) clearBond(ctx context.Context, b contracts.Bond, seq int64) (bool, error) {
	wallet := base58.Encode(b.NodeWallet[:])
	nonce := strconv.FormatInt(b.ExitNonce, 10)
	if _, signed, err := e.signed(cert.BondClear, wallet+":"+nonce); err != nil {
		return false, err
	} else if signed {
		return false, e.noteClearWait(wallet, clearSigned)
	}
	name := "bondclear/" + wallet
	var try clearTry
	if err := e.load(name, &try); err != nil {
		return false, err
	}
	if try.AtMs != 0 && e.View.NowMs-try.AtMs < time.Hour.Milliseconds() {
		return false, nil
	}
	f, ok, why, err := BondClearOf(ctx, e, b.NodeWallet)
	if err != nil {
		return true, err
	}
	if !ok {
		if err := e.noteClearWait(wallet, why); err != nil {
			return true, err
		}
	}
	// a history still being read is gone on with at the next step
	if strings.HasPrefix(why, "reading") {
		return true, nil
	}
	if err := e.save(name, clearTry{e.View.NowMs}); err != nil {
		return true, err
	}
	if !ok {
		return true, nil
	}
	intent := name + "/" + nonce
	_, err = e.Store.Intent(intent, f.StructHash(e.bridge()), e.Clock.Now().UnixMilli())
	if err == nil {
		err = e.Pipe.Sign(ctx, pipeline.Item{Fact: f, Seq: seq, Targets: []cert.Target{cert.TargetBonds}})
	}
	if errors.Is(err, store.ErrConflict) {
		e.alarm(AlarmCertConflict, "nodeWallet", wallet, "error", err)
		return true, nil
	}
	if err == nil {
		err = e.noteClearWait(wallet, clearSigned)
	}
	return true, err
}

// unboundSince is since when this relayer has seen a member's key unbound.
type unboundSince struct {
	Signer  common.Address `json:"signer"`
	SinceMs int64          `json:"sinceMs"`
}

// SlashUnboundStep handles the members Bonds lists with an unbound key (spec 5.6.3 item 2): a Bind that can be relayed
// is relayed, and a key that 7 days after Bonds applied the set is still not this wallet's and cannot be made so gets
// its bond slashed. It ends the rule that a set with such a key is signed after a wait. No watchdog failure stops it.
func SlashUnboundStep(ctx context.Context, e *Env) error {
	bonds := e.Ten.Bonds
	if bonds == nil || e.Ten.Registry == nil {
		return nil
	}
	before, err := bonds.CopySet(ctx, -1)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	health, err := bonds.Health(ctx)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	set, err := bonds.CopySet(ctx, -1)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if set.Nonce != before.Nonce {
		return nil // the two readings may be of different sets
	}
	var errs []error
	for _, m := range set.Members {
		name := "unbound/" + base58.Encode(m.NodeWallet[:])
		if !slices.Contains(health.UnboundKeys, m.NodeWallet) {
			if err := e.Store.DeleteReport(name); err != nil {
				return fmt.Errorf("loops: %w", err)
			}
			continue
		}
		var since unboundSince
		if err := e.load(name, &since); err != nil {
			return err
		}
		if since.Signer != m.Signer || since.SinceMs == 0 {
			since = unboundSince{m.Signer, set.AppliedAtMs}
			if err := e.save(name, since); err != nil {
				return err
			}
		}
		if m.NodeWallet == e.Self.NodeWallet {
			continue
		}
		due := e.View.NowMs >= since.SinceMs+unboundMs
		if err := e.unboundMember(ctx, m, due); err != nil {
			errs = append(errs, fmt.Errorf("unbound key of %s: %w", base58.Encode(m.NodeWallet[:]), err))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

func (e *Env) unboundMember(ctx context.Context, m cert.Member, due bool) error {
	bonds := e.Ten.Bonds
	bond, ok, err := bonds.Bond(ctx, m.NodeWallet)
	switch {
	case err != nil:
		return err
	case !ok || !bond.Locked:
		// only its owner can lock it (lockBond); the watchdog pauses on the unbound key
		e.alarm(AlarmUnboundInert, "critical", true, "nodeWallet", base58.Encode(m.NodeWallet[:]),
			"signer", hexutil.Encode(m.Signer[:]))
		return nil
	case bond.SlashID >= 0:
		return nil
	}
	_, bound, err := bonds.Key(ctx, m.Signer)
	if err != nil {
		return err
	}
	if !bound {
		b, err := e.findBind(ctx, m.NodeWallet, m.Signer)
		if err != nil {
			return err
		}
		if b != nil && e.bindFits(b.rec, bond) {
			if due {
				e.alarm(AlarmUnboundNotBound, "nodeWallet", base58.Encode(m.NodeWallet[:]))
			}
			return e.relayBind(ctx, b.relayer, b.index)
		}
	}
	if !due {
		return nil
	}
	// Registry writes a Bind only on a call of the node wallet itself, so a Bind it holds of this key is the member's own
	// act, whatever Polygon wallet it names. Without one, signed by that wallet, another arranged the key (spec 5.6.3),
	// and this relayer does not slash
	b, err := e.findBind(ctx, m.NodeWallet, m.Signer)
	if err != nil {
		return err
	}
	if b == nil || !e.walletSigned(b.rec, b.rec.EvmWallet) {
		e.alarm(AlarmFramedMember, "critical", true, "nodeWallet", base58.Encode(m.NodeWallet[:]),
			"signer", hexutil.Encode(m.Signer[:]))
		return nil
	}
	used, limit, err := bonds.KeyTable(ctx)
	if err != nil {
		return err
	}
	if used >= limit {
		e.log().Warn("slashUnbound waits: Bonds' key table is full", "used", used)
		return nil
	}
	return e.attempt("slashunbound/"+hexutil.Encode(m.Signer[:]), func() error {
		_, err := bonds.SlashUnbound(ctx, m.NodeWallet)
		return err
	})
}

// bindFits reports whether bindUpdate would take Registry's Bind for the bond: both signatures, by its wallet and the
// key.
func (e *Env) bindFits(b contracts.BindRec, bond contracts.Bond) bool {
	if !b.HasSignerSig || b.NodeWallet != bond.NodeWallet || !e.walletSigned(b, bond.EvmWallet) {
		return false
	}
	signer, err := eip712.Recover(e.bindDigest(b, bond.EvmWallet), b.SignerSig)
	return err == nil && signer == b.EvmSigner
}

// walletSigned reports whether b is signed by the Polygon wallet evmWallet.
func (e *Env) walletSigned(b contracts.BindRec, evmWallet common.Address) bool {
	wallet, err := eip712.Recover(e.bindDigest(b, evmWallet), b.WalletSig)
	return err == nil && wallet == evmWallet
}

func (e *Env) bindDigest(b contracts.BindRec, evmWallet common.Address) [32]byte {
	chain := new(big.Int).SetUint64(e.Cfg.Polygon.ChainID)
	return eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: b.NodeWallet, EvmWallet: evmWallet,
		EvmSigner: b.EvmSigner, CsReturn: b.CsReturn, ChainID: chain, CreditsContract: e.bridge(), Nonce: b.Nonce})
}
