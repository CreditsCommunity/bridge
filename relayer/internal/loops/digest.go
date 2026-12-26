package loops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/period"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

const (
	// digestRetryMs is the block time after a send of unknown outcome or a refused one before the next.
	digestRetryMs = 600_000
	// digestSends bounds the sends of one period.
	digestSends = 3
)

// digestSent is the sends of a period's digest that may have reached the node, kept until one is confirmed.
type digestSent struct {
	Sends int
	AtMs  int64 // of the last one
}

func digestSentReport(p uint64) string { return "digest-sends/" + strconv.FormatUint(p, 10) }

// digestContract is one contract of the digest, in the order of the digest (Decision 12): the number of words of its
// snapshot and the names, for the published file, of those before the channel words.
type digestContract struct {
	target cert.Target
	words  int
	values []string
}

var digestContracts = []digestContract{
	{cert.TargetToken, 21, []string{"totalSupply", "nextWithdrawalId", "mintedBelow", "nextCreditId", "nextDebitId",
		"exchangeBalance", "copyNonce"}},
	{cert.TargetCustody, 12, []string{"nextWithdrawalId", "folds", "nextFalseId", "copyNonce"}},
	{cert.TargetExchange, 15, []string{"nextDebitId", "askEscrow", "csClaims", "csDust", "csPots", "bandRef",
		"copyNonce"}},
	{cert.TargetRegistry, 24, []string{"setNonce", "activeCount"}},
	{cert.TargetAttest, 13, []string{"copyNonce"}},
	{cert.TargetTally, 13, []string{"copyNonce"}},
	{cert.TargetGov, 21, []string{"copyNonce"}},
	{cert.TargetBonds, 15, []string{"bondTotal", "depositTotal", "reserve", "nextSlashId", "copyNonce"}},
	{cert.TargetMint, 16, []string{"mintedBelow", "nextOrderId", "mismatch", "copyNonce"}},
	{cert.TargetRewards, 17, []string{"copyNonce"}},
}

// DigestHash is the digest of a period (spec 7.6, Decision 12): keccak256 of 32-byte words, namely the period, the
// words of each contract's snapshot (zeros for one without), the vault values at the start of the period and
// invariantOK. snaps holds, of each contract that has one, its latest snapshot of the period or before.
func DigestHash(p uint64, snaps map[cert.Target]contracts.Snapshot, v cert.VaultValues, invariantOK bool) [32]byte {
	var data []byte
	add := func(w [32]byte) { data = append(data, w[:]...) }
	num := func(n uint64) { add(common.BigToHash(new(big.Int).SetUint64(n))) }
	num(p)
	for _, c := range digestContracts {
		for _, w := range words(c, snaps) {
			add(w)
		}
	}
	for _, n := range []uint64{uint64(v.UserUsdc), v.NextDepositID, uint64(v.Cap), uint64(v.DailyCap), v.SignerNonce,
		bit(v.WithdrawOnly), bit(invariantOK)} {
		num(n)
	}
	return [32]byte(crypto.Keccak256(data))
}

func words(c digestContract, snaps map[cert.Target]contracts.Snapshot) [][32]byte {
	if s, ok := snaps[c.target]; ok {
		return s.Words
	}
	return make([][32]byte, c.words)
}

func bit(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// DigestStep publishes the digest of the previous hour of block time and submits it to Tally until a send succeeds,
// while the period is that hour and at most digestSends times: a repeat of the same hash records nothing. The digest
// is the published one once there is one, so that the period never gets two. A contract that cannot be read holds it back
// to a later cycle: zeros in its place would differ from the others' digests. So does an invariant the watchdog has
// not found either way: a submitted digest is final.
func DigestStep(ctx context.Context, e *Env) error {
	if !e.Health.Synced || e.Finalized == nil || e.Vault == nil || period.Hour(e.View.NowMs) == 0 ||
		e.Invariant == InvariantUnknown {
		return nil
	}
	p := period.Hour(e.View.NowMs) - 1
	done, err := e.Store.Cursor(store.CurDigestPeriod)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if done >= p {
		return nil
	}
	// the hour of the period before ended with its digest still open
	if p > 0 && done < p-1 {
		if err := e.giveUpDigest(p - 1); err != nil {
			return err
		}
	}
	file, ok, err := e.Pub.GetDigest(p)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if !ok {
		file, err = e.buildDigest(ctx, p)
		if errors.Is(err, evm.ErrNotFinal) || errors.Is(err, errNoVaultYet) ||
			errors.Is(err, errVaultStateGone) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := e.Pub.PutDigest(file); err != nil {
			return fmt.Errorf("loops: %w", err)
		}
	}
	var failed error
	if _, member := e.Self.MemberIndex[cert.TargetTally]; member && e.Ten.Tally != nil {
		over, err := e.submitDigest(ctx, p, file)
		if !over {
			return err
		}
		failed = err
	}
	if err := e.Store.SetCursor(store.CurDigestPeriod, p); err != nil {
		return errors.Join(failed, fmt.Errorf("loops: %w", err))
	}
	return failed
}

// submitDigest sends the digest of p when one is due; over means that nothing more is to do for the period.
func (e *Env) submitDigest(ctx context.Context, p uint64, file publish.DigestFile) (over bool, err error) {
	raw, err := hexutil.Decode(file.Digest)
	if err != nil || len(raw) != 32 {
		return false, fmt.Errorf("loops: own digest %d: %w", p, store.ErrCorrupt)
	}
	key, hash := digestKey(p), [32]byte(raw)
	if _, err := e.Store.Intent(key, hash, e.View.NowMs); err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	state, _, err := e.Store.IntentState(key)
	if err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	if state == store.IntentDone {
		return true, nil
	}
	var sent digestSent
	data, ok, err := e.Store.Report(digestSentReport(p))
	if err == nil && ok {
		if err = json.Unmarshal(data, &sent); err != nil {
			err = errors.Join(store.ErrCorrupt, err)
		}
	}
	if err != nil {
		return false, fmt.Errorf("loops: sends of digest %d: %w", p, err)
	}
	if state == store.IntentSent {
		if e.View.NowMs < sent.AtMs+digestRetryMs {
			return false, nil
		}
		if e.digestCounted(ctx, p, hash) {
			return true, e.digestDone(p)
		}
	}
	if sent.Sends >= digestSends {
		return true, e.giveUpDigest(p)
	}
	if !e.mirrorHolds(ctx, cert.TargetTally) {
		return false, nil
	}
	// counted and marked as sent before it is, so that a restart does not send more
	sent = digestSent{sent.Sends + 1, e.View.NowMs}
	if err := e.putDigestSent(p, sent); err != nil {
		return false, err
	}
	if err := e.Store.SetIntentState(key, store.IntentSent); err != nil {
		return false, fmt.Errorf("loops: %w", err)
	}
	err = e.Ten.Tally.SubmitDigest(ctx, p, hash, e.Version)
	if err == nil {
		return true, e.digestDone(p)
	}
	err = fmt.Errorf("loops: digest %d: %w", p, err)
	// a refusal has no reason on a real node, and a fee may have been paid for it as for an unknown outcome
	if errors.Is(err, contracts.ErrRefused) || outcomeUnknown(err) {
		if sent.Sends < digestSends {
			return false, err
		}
		return true, errors.Join(err, e.giveUpDigest(p))
	}
	// nothing was sent: it does not count, and the next cycle tries again
	sent.Sends--
	return false, errors.Join(err, e.putDigestSent(p, sent), e.Store.SetIntentState(key, store.IntentPending))
}

func digestKey(p uint64) string { return "digest/" + strconv.FormatUint(p, 10) }

// digestCounted reports that Tally shows our submission of hash counted. It does not tell a relayer its slot, so this
// is known only when every member of the copy is counted for the hash.
func (e *Env) digestCounted(ctx context.Context, p uint64, hash [32]byte) bool {
	state, err := e.Ten.Tally.Digests(ctx)
	if err != nil {
		e.log().Warn("digest: Tally not read, sending again", "period", p, "error", err)
		return false
	}
	members := len(e.View.Copies[cert.TargetTally].Members)
	for _, kept := range state.Periods {
		for _, h := range kept.Hashes {
			if kept.Period == p && h.Hash == hash && h.Count >= members {
				return true
			}
		}
	}
	return false
}

func (e *Env) putDigestSent(p uint64, sent digestSent) error {
	data, err := json.Marshal(sent)
	if err == nil {
		err = e.Store.PutReport(digestSentReport(p), data)
	}
	if err != nil {
		return fmt.Errorf("loops: sends of digest %d: %w", p, err)
	}
	return nil
}

// digestDone records a confirmed submission.
func (e *Env) digestDone(p uint64) error {
	if err := e.Store.SetIntentState(digestKey(p), store.IntentDone); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if err := e.Store.DeleteReport(digestSentReport(p)); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// giveUpDigest ends an open submission of p, if there is one, with a warning: at worst a digest missing from this
// relayer's participation. The cursor passes it, so that it is said once.
func (e *Env) giveUpDigest(p uint64) error {
	state, ok, err := e.Store.IntentState(digestKey(p))
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if ok && state == store.IntentSent {
		e.log().Warn("digest given up without a confirmed submission", "period", p)
	}
	if err := e.Store.SetCursor(store.CurDigestPeriod, p); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// buildDigest reads the vault at the start of p and every contract's snapshot.
func (e *Env) buildDigest(ctx context.Context, p uint64) (f publish.DigestFile, err error) {
	vault, err := e.vaultAt(ctx, p)
	if err != nil {
		return f, err
	}
	snaps := map[cert.Target]contracts.Snapshot{}
	var errs []error
	for _, c := range digestContracts {
		x := e.Ten.Target(c.target)
		if x == nil {
			continue
		}
		kept, err := x.Snapshot(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: snapshot of %s: %w", c.target, err))
			continue
		}
		// oldest first: the last one of the period or before
		for _, s := range kept {
			if s.Period <= p {
				snaps[c.target] = s
			}
		}
		if s, ok := snaps[c.target]; ok && len(s.Words) != c.words {
			errs = append(errs, fmt.Errorf("loops: snapshot of %s has %d words", c.target, len(s.Words)))
		}
	}
	if len(errs) > 0 {
		return f, errors.Join(errs...)
	}
	invariant := e.Invariant == InvariantHolds
	digest := DigestHash(p, snaps, vault, invariant)
	if e.Faults.Has(faults.DivergentDigest) {
		digest[0] ^= 1
	}
	return publish.DigestFile{Period: p, Values: e.digestValues(ctx, snaps, vault), Invariant: invariant,
		Digest: hexutil.Encode(digest[:]), POL: e.polBalances(ctx), Version: e.Version}, nil
}

// digestValues is every word of the digest but the period and invariantOk, in clear. The channel words are named as
// getChannels lists the ends, by position when it cannot say.
func (e *Env) digestValues(ctx context.Context, snaps map[cert.Target]contracts.Snapshot, v cert.VaultValues) map[string]string {
	out := map[string]string{
		"vault.userUsdc":      strconv.FormatInt(int64(v.UserUsdc), 10),
		"vault.nextDepositId": strconv.FormatUint(v.NextDepositID, 10),
		"vault.cap":           strconv.FormatInt(int64(v.Cap), 10),
		"vault.dailyCap":      strconv.FormatInt(int64(v.DailyCap), 10),
		"vault.signerNonce":   strconv.FormatUint(v.SignerNonce, 10),
		"vault.withdrawOnly":  strconv.FormatUint(bit(v.WithdrawOnly), 10),
	}
	for _, c := range digestContracts {
		var ends []contracts.ChannelEnd
		if x := e.Ten.Target(c.target); x != nil {
			var err error
			if ends, err = x.Channels(ctx); err != nil || len(c.values)+2*len(ends) != c.words {
				e.log().Warn("digest: channel words named by position", "contract", c.target, "error", err)
				ends = nil
			}
		}
		for i, w := range words(c, snaps) {
			name := "word" + strconv.Itoa(i)
			acc := false
			if j := i - len(c.values); j < 0 {
				name = c.values[i]
			} else if ends != nil {
				end := ends[j/2]
				acc = j%2 == 1
				name = end.Channel + "." + end.Role + ".count"
				if acc {
					name = end.Channel + "." + end.Role + ".acc"
				}
			}
			out[c.target.String()+"."+name] = wordText(w, acc)
		}
	}
	return out
}

// wordText is a channel acc in hex, any other word as a signed decimal (a copy nonce is -1 before the genesis).
func wordText(w [32]byte, acc bool) string {
	if acc {
		return hexutil.Encode(w[:])
	}
	n := new(big.Int).SetBytes(w[:])
	if w[0]&0x80 != 0 {
		n.Sub(n, new(big.Int).Lsh(big.NewInt(1), 256))
	}
	return n.String()
}

// polBalances are the POL of the Polygon wallet and of the submitter (D13); one that cannot be read is left out.
func (e *Env) polBalances(ctx context.Context) map[string]string {
	out := map[string]string{}
	put := func(name string, wei *big.Int, err error) {
		if err != nil || wei == nil || wei.Sign() < 0 {
			e.log().Warn("digest: POL balance not read", "account", name, "error", err)
			return
		}
		q, r := new(big.Int).QuoRem(wei, big.NewInt(1_000_000_000_000_000_000), new(big.Int))
		out[name] = fmt.Sprintf("%s.%018d", q, r.Uint64())
	}
	if a := e.Cfg.Polygon.PolygonWallet; common.IsHexAddress(a) {
		wei, err := e.Polygon.BalanceAt(ctx, common.HexToAddress(a), e.Finalized.Number)
		put("polygonWallet", wei, err)
	}
	if e.Submitter != nil {
		wei, err := e.Submitter.Balance(ctx)
		put("submitter", wei, err)
	}
	return out
}
