package loops

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// The signed messages of the vault: relayers sign those Gov approved, publish every signature as an update file and
// collect each other's.

// The kinds of update the relayer signs or submits, in the order they are handled. Pauses are not: see PauseStep.
var updateKinds = []string{vaultSignerSet, "founderremoval", "founderremovalcancel", "whitelist", "cap", "unpause",
	"block", "migration", "gasparams", "mindeposit"}

// updateNonceKind is the vault's MsgKind of an update; signer sets have their own nonce.
var updateNonceKind = map[string]uint8{"founderremoval": evm.KindFounderRemoval, "whitelist": evm.KindWhitelist,
	"cap": evm.KindCap, "unpause": evm.KindUnpause, "block": evm.KindBlock, "migration": evm.KindMigration,
	"gasparams": evm.KindGasParams, "mindeposit": evm.KindMinDeposit,
	"founderremovalcancel": evm.KindFounderRemovalCancel}

// AlarmActionUnusable is an approved vault action that the vault can not take now: critical, another is signed.
const AlarmActionUnusable = "vault-action-unusable"

// AlarmActionHeld is an approved vault action that this relayer does not sign now, because it does not lower risk: a
// check of the watchdog fails or a suspicion is open. An action after it that lowers risk is signed meanwhile.
const AlarmActionHeld = "vault-action-held"

// maxUpdateMessage bounds the typed data of a peer's update.
const maxUpdateMessage = 64 << 10

// nextNonce is the nonce the vault takes next for kind, at the finalized block.
func (e *Env) nextNonce(ctx context.Context, kind string) (uint64, error) {
	block := e.Finalized.Number.Uint64()
	if kind == vaultSignerSet {
		v, err := e.Vault.Values(ctx, block)
		if err != nil {
			return 0, e.evmError(err)
		}
		return v.SignerNonce + 1, nil
	}
	n, err := e.Vault.Nonce(ctx, updateNonceKind[kind], block)
	if err != nil {
		return 0, e.evmError(err)
	}
	return n + 1, nil
}

func (e *Env) vaultDomain() eip712.Domain {
	return eip712.VaultDomain(new(big.Int).SetUint64(e.Cfg.Polygon.ChainID), vaultAddress(e))
}

// hashMessage is hashStruct of m and the digest signed; an integer no one may sign is an error, not a panic.
func (e *Env) hashMessage(m eip712.Message) (hash, digest [32]byte, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("loops: message with a missing or out of range integer")
		}
	}()
	d := e.vaultDomain()
	return eip712.HashStruct(m), eip712.Digest(d, m), nil
}

// SignAndPublish records this relayer's signature of the vault update (kind, nonce) and publishes it. Another message
// already signed for the pair is store.ErrConflict: nothing is published.
func SignAndPublish(e *Env, kind string, nonce uint64, m eip712.Message) error {
	return e.signAndPublish(kind, nonce, m, e.Store.RecordVaultSig, ForOperator)
}

// ReplaceAndPublish is SignAndPublish for an operator who asked for m in the place of the message signed before.
func ReplaceAndPublish(e *Env, kind string, nonce uint64, m eip712.Message) error {
	return e.signAndPublish(kind, nonce, m, e.Store.ReplaceVaultSig, ForOperator)
}

func (e *Env) signAndPublish(kind string, nonce uint64, m eip712.Message,
	record func(string, uint64, [32]byte, [65]byte) error, p Purpose) error {
	hash, digest, err := e.hashMessage(m)
	if err != nil {
		return err
	}
	data, err := eip712.TypedDataJSON(e.vaultDomain(), m)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	sig, err := e.SignerFor(p).SignDigest(digest)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := record(kind, nonce, hash, sig); err != nil {
		if errors.Is(err, store.ErrConflict) {
			e.alarm(AlarmCertConflict, "update", kind, "nonce", nonce, "error", err)
		}
		return fmt.Errorf("loops: %s %d: %w", kind, nonce, err)
	}
	// recorded before, by a former key: this one takes its place
	_, stored, _, err := e.Store.VaultSig(kind, nonce)
	if err != nil {
		return fmt.Errorf("loops: %s %d: %w", kind, nonce, err)
	}
	if sig, err = e.ownVaultSig(kind, nonce, hash, digest, stored, p); err != nil {
		return err
	}
	return e.publishUpdate(kind, nonce, data, hash, sig)
}

func (e *Env) publishUpdate(kind string, nonce uint64, data []byte, hash [32]byte, sig [65]byte) error {
	err := e.Pub.PutUpdate(publish.UpdateFile{Kind: kind, Nonce: nonce, Message: data,
		MessageHash: hexutil.Encode(hash[:]), Signer: e.Self.Signer.Hex(), Signature: hexutil.Encode(sig[:])})
	if err != nil {
		return fmt.Errorf("loops: publishing %s %d: %w", kind, nonce, err)
	}
	return nil
}

// updateCandidate is one message of (kind, nonce) and the signatures of members over it.
type updateCandidate struct {
	message eip712.Message
	sigs    map[common.Address][65]byte
}

// add takes a published file if it says (kind, nonce) over a message of that nonce with a member's signature;
// anything else is ignored, so that no file stops the others.
func (e *Env) addUpdate(found map[[32]byte]*updateCandidate, kind string, nonce uint64, f publish.UpdateFile,
	signers map[common.Address]bool) {
	if f.Kind != kind || f.Nonce != nonce || len(f.Message) > maxUpdateMessage {
		return
	}
	m, err := parseUpdate(kind, nonce, f.Message)
	if err != nil {
		return
	}
	hash, digest, err := e.hashMessage(m)
	if err != nil || hexutil.Encode(hash[:]) != f.MessageHash {
		return
	}
	raw, err := hex.DecodeString(trim0x(f.Signature))
	if err != nil || len(raw) != 65 {
		return
	}
	signer, err := eip712.Recover(digest, [65]byte(raw))
	if err != nil || !signers[signer] {
		return
	}
	c := found[hash]
	if c == nil {
		c = &updateCandidate{message: m, sigs: map[common.Address][65]byte{}}
		found[hash] = c
	}
	c.sigs[signer] = [65]byte(raw)
}

func trim0x(s string) string {
	if len(s) > 1 && s[:2] == "0x" {
		return s[2:]
	}
	return s
}

// updates are the messages of (kind, nonce) that this relayer and its peers published, with the members' signatures.
// The peers in down are not asked; one that does not answer is put there.
func (e *Env) updates(ctx context.Context, kind string, nonce uint64, signers map[common.Address]bool,
	down map[string]bool) (map[[32]byte]*updateCandidate, error) {
	found := map[[32]byte]*updateCandidate{}
	own, ok, err := e.Pub.GetUpdate(kind, nonce)
	if err != nil {
		e.log().Warn("update: own file", "kind", kind, "nonce", nonce, "error", err)
	} else if ok {
		e.addUpdate(found, kind, nonce, own, signers)
	}
	if e.Peers == nil || e.MemberURLs == nil {
		return found, ctx.Err()
	}
	var urls []string
	for signer, url := range e.MemberURLs() {
		if signer != e.Self.Signer && signers[signer] {
			urls = append(urls, url)
		}
	}
	slices.Sort(urls)
	publish.Ask(ctx, urls, down, 10*time.Second,
		func(ctx context.Context, url string) (publish.UpdateFile, error) {
			return e.Peers.Update(ctx, url, kind, nonce)
		},
		func(_ string, f publish.UpdateFile) bool {
			e.addUpdate(found, kind, nonce, f, signers)
			return false
		})
	return found, ctx.Err()
}

func sortedSigs(sigs map[common.Address][65]byte) [][65]byte {
	who := make([]common.Address, 0, len(sigs))
	for a := range sigs {
		who = append(who, a)
	}
	slices.SortFunc(who, func(a, b common.Address) int { return a.Cmp(b) })
	out := make([][65]byte, len(who))
	for i, a := range who {
		out[i] = sigs[a]
	}
	return out
}

// CollectSignatures are the signatures of members of signers over the message msgHash of (kind, nonce), own and
// peers', in ascending signer order.
func CollectSignatures(ctx context.Context, e *Env, kind string, nonce uint64, msgHash [32]byte,
	signers map[common.Address]bool) ([][65]byte, error) {
	found, err := e.updates(ctx, kind, nonce, signers, map[string]bool{})
	if c := found[msgHash]; c != nil {
		return sortedSigs(c.sigs), err
	}
	return nil, err
}

// ---- parsing ---------------------------------------------------------------------------------

type typedMessage struct {
	Nonce             string   `json:"nonce"`
	Signers           []string `json:"signers"`
	NodeWallets       []string `json:"nodeWallets"`
	EvmWallets        []string `json:"evmWallets"`
	FoundersToAdd     []string `json:"foundersToAdd"`
	FreezeFounders    bool     `json:"freezeFounders"`
	Founder           string   `json:"founder"`
	Whitelist         []string `json:"whitelist"`
	Cap               string   `json:"cap"`
	DailyCap          string   `json:"dailyCap"`
	Unfounded         bool     `json:"unfounded"`
	Target            string   `json:"target"`
	GasFee            string   `json:"gasFee"`
	GasPoolTarget     string   `json:"gasPoolTarget"`
	MaxRefundPerTx    string   `json:"maxRefundPerTx"`
	MaxRefundGasPrice string   `json:"maxRefundGasPrice"`
	MaxRefundPerHour  string   `json:"maxRefundPerHour"`
	Amount            string   `json:"amount"`
}

// parseUpdate reads the message of a typed data file of kind: it must have this nonce. What the signature covers is
// the struct rebuilt from it, so the file's types and domain are never read.
func parseUpdate(kind string, nonce uint64, data []byte) (eip712.Message, error) {
	var doc struct {
		Message typedMessage `json:"message"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("loops: update: %w", err)
	}
	t := doc.Message
	var bad error
	number := func(s string) *big.Int {
		v, ok := new(big.Int).SetString(s, 10)
		if !ok || v.Sign() < 0 || v.BitLen() > 256 {
			bad = fmt.Errorf("loops: update: number %q", s)
			return new(big.Int)
		}
		return v
	}
	address := func(s string) common.Address {
		if !common.IsHexAddress(s) {
			bad = fmt.Errorf("loops: update: address %q", s)
		}
		return common.HexToAddress(s)
	}
	addresses := func(list []string) (out []common.Address) {
		for _, s := range list {
			out = append(out, address(s))
		}
		return out
	}
	if t.Nonce != strconv.FormatUint(nonce, 10) || len(t.Signers) > 64 || len(t.Whitelist) > 64 ||
		len(t.NodeWallets) > 64 || len(t.EvmWallets) > 64 || len(t.FoundersToAdd) > 64 {
		return nil, errors.New("loops: update: nonce or list")
	}
	var m eip712.Message
	switch kind {
	case vaultSignerSet:
		s := eip712.SignerSet{Nonce: nonce, Signers: addresses(t.Signers), EvmWallets: addresses(t.EvmWallets),
			FoundersToAdd: addresses(t.FoundersToAdd), FreezeFounders: t.FreezeFounders}
		for _, w := range t.NodeWallets {
			b, err := hexutil.Decode(w)
			if err != nil || len(b) != 32 {
				return nil, errors.New("loops: update: node wallet")
			}
			s.NodeWallets = append(s.NodeWallets, [32]byte(b))
		}
		m = s
	case "founderremoval":
		m = eip712.FounderRemoval{Nonce: nonce, Founder: address(t.Founder)}
	case "founderremovalcancel":
		m = eip712.FounderRemovalCancel{Nonce: nonce, Founder: address(t.Founder)}
	case "whitelist":
		m = eip712.Whitelist{Nonce: nonce, Whitelist: addresses(t.Whitelist)}
	case "cap":
		m = eip712.Cap{Nonce: nonce, Cap: number(t.Cap), DailyCap: number(t.DailyCap)}
	case "unpause":
		m = eip712.Unpause{Nonce: nonce, Unfounded: t.Unfounded}
	case "block":
		m = eip712.Block{Nonce: nonce}
	case "migration":
		m = eip712.Migration{Nonce: nonce, Target: address(t.Target)}
	case "gasparams":
		m = eip712.GasParams{Nonce: nonce, GasFee: number(t.GasFee), GasPoolTarget: number(t.GasPoolTarget),
			MaxRefundPerTx: number(t.MaxRefundPerTx), MaxRefundGasPrice: number(t.MaxRefundGasPrice),
			MaxRefundPerHour: number(t.MaxRefundPerHour)}
	case "mindeposit":
		m = eip712.MinDeposit{Nonce: nonce, Amount: number(t.Amount)}
	default:
		return nil, fmt.Errorf("loops: update: kind %q", kind)
	}
	return m, bad
}

// ---- signing ---------------------------------------------------------------------------------

// UpdatesStep signs the vault actions Gov approved, one nonce at a time, and publishes the signature of the next
// signer set for the vault. What a former key signed for the next nonces is signed again.
func UpdatesStep(ctx context.Context, e *Env) error {
	if e.Vault == nil || e.Finalized == nil || e.Signer == nil {
		return nil
	}
	var errs []error
	if err := e.publishSignerSet(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := e.resignUpdates(ctx); err != nil {
		errs = append(errs, err)
	}
	if e.Ten.Gov == nil {
		return errors.Join(errs...)
	}
	approved, err := e.Ten.Gov.Approved(ctx)
	if err != nil {
		return errors.Join(append(errs, fmt.Errorf("loops: %w", err))...)
	}
	// without the vault's events nothing says which actions are applied: wait, but for block, which needs none
	var book *actionBook
	if len(approved) > 0 {
		if book, err = e.appliedEvents(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	for _, kind := range []string{"cap", "block", "migration", "gasparams", "mindeposit"} {
		if book == nil && kind != "block" {
			continue
		}
		if err := e.signAction(ctx, kind, approved, book); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// actionKind is getApproved's name of the update kind.
var actionKind = map[string]string{"cap": "cap", "block": "block", "migration": "migration", "gasparams": "gasParams",
	"mindeposit": "minDeposit"}

// signAction signs, at the vault's next nonce of kind, the first action by seq after the last applied one that the
// vault would take at the finalized block; those before it that it would not take are alarmed. Another message signed
// at this nonce gives way to it, so that all relayers end on the same one; the vault takes one per nonce.
func (e *Env) signAction(ctx context.Context, kind string, approved []contracts.VaultAction, book *actionBook) error {
	var list []contracts.VaultAction
	for _, a := range approved {
		if a.Kind == actionKind[kind] {
			list = append(list, a)
		}
	}
	if len(list) == 0 {
		return nil
	}
	slices.SortStableFunc(list, func(a, b contracts.VaultAction) int { return cmp.Compare(a.Seq, b.Seq) })
	nonce, err := e.nextNonce(ctx, kind)
	if err != nil {
		return err
	}
	block := e.Finalized.Number.Uint64()
	values, err := e.Vault.Values(ctx, block)
	if err != nil {
		return e.evmError(err)
	}
	if kind == "block" && values.WithdrawOnly || kind == "migration" && !values.WithdrawOnly {
		return nil
	}
	if kind != "block" {
		from, ok := e.lastApplied(book, kind, nonce-1, list)
		if !ok {
			return nil
		}
		list = list[from:]
	}
	if len(list) > 0 && e.nodeNow()-list[0].ExecutedAtMs > staleAfter.Milliseconds() {
		e.alarm(AlarmUpdateStale, "kind", kind, "proposalId", list[0].ProposalID, "seq", list[0].Seq)
	}
	deepMs, ok, err := e.deepTimeMs(ctx)
	if err != nil || !ok || len(list) == 0 {
		return err
	}
	signed, _, isSigned, err := e.Store.VaultSig(kind, nonce)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	rules, err := e.vaultRules(ctx, values)
	if err != nil {
		return err
	}
	var chosen eip712.Message
	purpose := ForNothing
	for _, a := range list {
		if a.ExecutedAtMs > deepMs {
			break
		}
		m, ok := actionMessage(a, nonce)
		if !ok {
			continue
		}
		if g, isMigration := m.(eip712.Migration); isMigration {
			if rules.targetHasCode, err = e.Vault.HasCode(ctx, g.Target, block); err != nil {
				return e.evmError(err)
			}
		}
		if reason := vaultRefusal(m, rules); reason != "" {
			e.alarm(AlarmActionUnusable, "critical", true, "kind", kind, "proposalId", a.ProposalID, "seq", a.Seq,
				"reason", reason)
			continue
		}
		lowering := kind == "block" || kind == "cap" && lowersCap(m, values)
		held := ""
		if !e.CanSign(cert.Decision, lowering) {
			held = "a check of the watchdog fails"
		} else if e.openSuspicion && !lowering && (kind == "cap" || kind == "migration") {
			// a raise of the cap or a migration lets USDC leave the vault
			held = "a suspicion of a false signature is open"
		}
		if held != "" {
			// it does not keep back one after it that lowers risk
			e.alarm(AlarmActionHeld, "kind", kind, "proposalId", a.ProposalID, "seq", a.Seq, "reason", held)
			continue
		}
		chosen = m
		switch {
		case lowering:
			purpose = ForLowering
		case kind == "cap" || kind == "migration":
			// the gate asks of every verdict what is asked above of the step's own values
			purpose = ForRelease
		}
		break
	}
	if chosen == nil {
		return nil
	}
	hash, _, err := e.hashMessage(chosen)
	if err != nil {
		return err
	}
	record := e.Store.RecordVaultSig
	if isSigned && hash != signed {
		record = e.Store.ReplaceVaultSig
	}
	return e.signAndPublish(kind, nonce, chosen, record, purpose)
}

// publishSignerSet publishes this relayer's signature of the set the vault takes next, which SetsStep recorded.
func (e *Env) publishSignerSet(ctx context.Context) error {
	nonce, err := e.nextNonce(ctx, vaultSignerSet)
	if err != nil {
		return err
	}
	hash, sig, ok, err := e.Store.VaultSig(vaultSignerSet, nonce)
	if err != nil || !ok {
		return err
	}
	rec, ok, err := e.signed(cert.SignerSet, strconv.FormatUint(nonce, 10))
	if err != nil || !ok || rec.Hash != hash {
		return err
	}
	f, err := cert.Parse(rec.Type, rec.Fields, rec.Payload)
	if err != nil {
		return fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	m, err := f.SignerSetMessage()
	if err != nil {
		return fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	domain := e.vaultDomain()
	data, err := eip712.TypedDataJSON(domain, m)
	if err != nil {
		return fmt.Errorf("loops: set %d: %w", nonce, err)
	}
	if sig, err = e.ownVaultSig(vaultSignerSet, nonce, hash, eip712.Digest(domain, m), sig, ForSignerSet); err != nil {
		return err
	}
	return e.publishUpdate(vaultSignerSet, nonce, data, hash, sig)
}
