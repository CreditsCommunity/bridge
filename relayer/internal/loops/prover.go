package loops

import (
	"bytes"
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
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The prover of false signatures (spec 5.6.4): a claim the vault domain signs for another payment than Custody records
// is proven in Custody. The signatures come from the vault's claim transactions (claimwalk.go) and from the claim files
// of the peers. A peer's word proves nothing: every signature is checked against Custody's own records.

const (
	// maxHistory is Custody's signer history, read in pages of historyPage.
	maxHistory, historyPage = 2048, 100
	proverPending           = "prover-pending"
	proverPeers             = "prover-peers"
	// peerFetches bounds the claim files one step asks of the peers; each peer's index is read once an hour.
	peerFetches = 64
	// pendingClaims bounds the claims of one signer kept from the peers' files: this many of those judged false, and as
	// many of those that could not be judged when read, so that neither keeps the other out; heldRetries the ids of one
	// peer, left for want of a place, that a step reads again.
	pendingClaims, heldRetries = 4, 8
	// peerHour is how often the peers' indexes are read again.
	peerHour = 3_600_000
)

// claimView is what Custody's own records say of a claim.
type claimView int

const (
	claimUnknown claimView = iota // not at hand: ask again
	claimMatches                  // Custody records this payment
	claimFalse                    // it records another, or none that far above its next id
)

// judged is a claim against Custody: of claimFalse the path of the proof, of claimUnknown why.
type judged struct {
	view claimView
	path []byte
	why  string
}

// judgeClaim is the claim against Custody's records. It never takes "could not read" for either answer.
func (e *Env) judgeClaim(ctx context.Context, c eip712.Claim) (judged, error) {
	custody := e.Ten.Custody
	next, err := custody.NextWithdrawalID(ctx)
	if err != nil {
		return judged{}, fmt.Errorf("loops: %w", err)
	}
	id, hash := c.WithdrawalID, eip712.HashStruct(c)
	if id >= next {
		if id-next >= falseClaimAhead {
			return judged{view: claimFalse}, nil
		}
		return judged{why: "no record yet, inside the margin above Custody's next id"}, nil
	}
	rec, kept, err := custody.Withdrawal(ctx, id)
	if err != nil {
		return judged{}, fmt.Errorf("loops: %w", err)
	}
	if kept {
		if rec.Hash == hash {
			deep, ok, err := e.deepTimeMs(ctx)
			if err != nil || !ok || rec.TimeMs > deep {
				return judged{why: "the record is not deep yet"}, err
			}
			return judged{view: claimMatches}, nil
		}
		depth, err := e.proofDepthMs(ctx)
		if err != nil {
			return judged{}, err
		}
		if e.View.NowMs-rec.TimeMs < depth {
			return judged{why: "the record is younger than the proof depth"}, nil
		}
		return judged{view: claimFalse}, nil
	}
	return e.judgeCompacted(ctx, id, hash)
}

// judgeCompacted checks the claim against the root that holds id's record.
func (e *Env) judgeCompacted(ctx context.Context, id uint64, hash [32]byte) (judged, error) {
	start := e.Clock.Now()
	over := func() bool { return e.Clock.Now().Sub(start) > stepBudget }
	bucket, index := id/bucketSize, int(id%bucketSize)
	wait := func(err error) (judged, error) {
		if err == nil || errors.Is(err, errWait) {
			return judged{why: "reading the records of the bucket"}, nil
		}
		return judged{}, err
	}
	root, own, err := e.Ten.Custody.WithdrawalRoot(ctx, bucket)
	if err != nil {
		return judged{}, fmt.Errorf("loops: %w", err)
	}
	var foldPath [][32]byte
	if !own {
		size := uint64(foldBuckets)
		if e.foldBuckets > 0 {
			size = e.foldBuckets
		}
		roots, err := e.foldRoots(ctx, bucket/size, size, over)
		if err != nil || roots == nil {
			return wait(err)
		}
		root, foldPath = roots[bucket%size], merkle.Path(roots, int(bucket%size))
	}
	// every claim of a bucket needs the same records: what the archive cannot give one it cannot give the next
	if err := e.gapped[bucket]; err != nil {
		return judged{}, err
	}
	records, err := e.bucketRecords(ctx, bucket, root, over)
	if err != nil {
		if e.gapped != nil && errors.Is(err, archive.ErrArchiveGap) {
			e.gapped[bucket] = err
		}
		return wait(err)
	}
	leaves := make([][32]byte, len(records))
	for i, w := range records {
		leaves[i] = w.Hash
	}
	if leaves[index] == hash {
		return judged{view: claimMatches}, nil
	}
	return judged{view: claimFalse, path: merkle.ProofBytes(leaves[index], merkle.Path(leaves, index), foldPath)}, nil
}

func (e *Env) proofDepthMs(ctx context.Context) (int64, error) {
	params, err := e.Ten.Custody.Params(ctx)
	if err != nil {
		return 0, fmt.Errorf("loops: %w", err)
	}
	ms, err := strconv.ParseInt(params["proofDepthMs"], 10, 64)
	if err != nil || ms <= 0 {
		return 0, fmt.Errorf("loops: Custody's proofDepthMs %q", params["proofDepthMs"])
	}
	return ms, nil
}

// claimAmount is the amount of a claim Custody can judge; ok is false for one no contract takes. It refuses what
// proveFalseSignature refuses of the fields, so that no signed claim of that sort stands before one it takes.
func claimAmount(c eip712.Claim) (units.CsUSDC, bool) {
	if c.Kind > 1 || c.Amount == nil || c.Amount.Sign() <= 0 {
		return 0, false
	}
	if c.Kind == 0 && (c.CreditsTo != [32]byte{} || c.Fallback != common.Address{}) {
		return 0, false
	}
	if c.To == (common.Address{}) || c.Kind == 1 && (c.CreditsTo == [32]byte{} || c.Fallback == common.Address{}) {
		return 0, false
	}
	a, err := units.CsUSDCFromUnits(c.Amount)
	return a, err == nil
}

// IsFalse is the proof that sig, a signature of the claim, is false (spec 5.6.4 item 2); nil with the reason when it is
// not, or cannot be shown yet.
func IsFalse(ctx context.Context, e *Env, c eip712.Claim, sig [65]byte) (*contracts.Proof, string, error) {
	amount, ok := claimAmount(c)
	if !ok {
		return nil, "not a claim the vault takes", nil
	}
	if _, err := eip712.Recover(e.claimDigest(c), sig); err != nil {
		return nil, "not a signature", nil
	}
	j, err := e.judgeClaim(ctx, c)
	switch {
	case err != nil:
		return nil, "", err
	case j.view == claimMatches:
		return nil, "Custody records this payment", nil
	case j.view == claimUnknown:
		return nil, j.why, nil
	}
	return &contracts.Proof{ID: c.WithdrawalID, Kind: c.Kind, To: c.To, Amount: amount, CreditsTo: c.CreditsTo,
		Fallback: c.Fallback, Sig: sig, MerklePath: j.path}, "", nil
}

// signerHistory is Custody's history of the keys its sets held.
func (e *Env) signerHistory(ctx context.Context) ([]contracts.HistoryRec, error) {
	var out []contracts.HistoryRec
	for from := 0; from < maxHistory; from += historyPage {
		page, err := e.Ten.Custody.SignerHistory(ctx, from, historyPage)
		if err != nil {
			return nil, fmt.Errorf("loops: %w", err)
		}
		out = append(out, page...)
		if len(page) < historyPage {
			break
		}
	}
	return out, nil
}

// storedClaim is a claim as the store keeps it: canonical, never as it came.
type storedClaim struct {
	ID        uint64         `json:"id"`
	Kind      uint8          `json:"kind"`
	To        common.Address `json:"to"`
	Amount    string         `json:"amount"`
	CreditsTo common.Hash    `json:"creditsTo"`
	Fallback  common.Address `json:"fallback"`
}

func stored(c eip712.Claim) storedClaim {
	return storedClaim{c.WithdrawalID, c.Kind, c.To, c.Amount.String(), c.CreditsTo, c.Fallback}
}

func (s storedClaim) claim() eip712.Claim {
	amount, ok := new(big.Int).SetString(s.Amount, 10)
	if !ok {
		amount = new(big.Int)
	}
	return eip712.Claim{WithdrawalID: s.ID, Kind: s.Kind, To: s.To, Amount: amount, CreditsTo: s.CreditsTo,
		Fallback: s.Fallback}
}

type signedClaim struct {
	Claim storedClaim   `json:"claim"`
	Sig   hexutil.Bytes `json:"sig"`
	// of a claim kept from the peers' files: judged false when read; its proof refused.
	False   bool `json:"false,omitempty"`
	Refused bool `json:"refused,omitempty"`
}

// proofName names the paid proof of one claim of signer: the back-off is by both.
func proofName(signer common.Address, c eip712.Claim) string {
	hash := eip712.HashStruct(c)
	return "prove/" + hexutil.Encode(signer[:]) + "/" + hexutil.Encode(hash[:])
}

// load reads report key into v; a report that is not there leaves v as it is.
func (e *Env) load(key string, v any) error {
	raw, ok, err := e.Store.Report(key)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("loops: %s: %w", key, errors.Join(store.ErrCorrupt, err))
	}
	return nil
}

func (e *Env) save(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	old, ok, err := e.Store.Report(key)
	if err == nil && !(ok && bytes.Equal(old, raw)) {
		err = e.Store.PutReport(key, raw)
	}
	if err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	return nil
}

// attempt makes a paid call named name, unless the last attempt is too recent. A refused call is retried later (the
// node gives no reason), and so is one of unknown outcome.
func (e *Env) attempt(name string, call func() error) error {
	var try bindTry
	if err := e.load(name, &try); err != nil {
		return err
	}
	now := e.Clock.Now().UnixMilli()
	if now < try.RetryAtMs {
		return nil
	}
	if _, err := e.Store.Intent(name, crypto.Keccak256Hash([]byte(name)), now); err != nil {
		return fmt.Errorf("loops: %w", err)
	}
	// stored before the call, so that a crash or an unknown outcome does not pay again at once
	if err := e.save(name, bindTry{try.Tries + 1, now + bindBackOff(try.Tries+1).Milliseconds()}); err != nil {
		return err
	}
	err := call()
	state := store.IntentSent
	switch {
	case err == nil:
		state = store.IntentDone
	case errors.Is(err, contracts.ErrRefused):
		e.log().Warn("call refused", "intent", name, "error", err)
		err = nil
	case notSent(err):
		// nothing left: no try and no wait
		return errors.Join(fmt.Errorf("loops: %s: %w", name, err), e.save(name, try))
	case !outcomeUnknown(err):
		return fmt.Errorf("loops: %s: %w", name, err)
	}
	if err2 := e.Store.SetIntentState(name, state); err2 != nil {
		return fmt.Errorf("loops: %w", err2)
	}
	if err != nil {
		return fmt.Errorf("loops: %s: %w", name, err)
	}
	return nil
}

// ProverStep proves in Custody, as this relayer's node wallet, every key of its signer history that signed a false
// claim and has none recorded yet. No bond is needed and no watchdog or pause stops it. It never proves itself.
func ProverStep(ctx context.Context, e *Env) error {
	if e.Ten.Custody == nil {
		return nil
	}
	if _, ok := e.deepSeq(); !ok {
		return nil
	}
	e.gapped = map[uint64]error{}
	defer func() { e.gapped = nil }()
	history, err := e.signerHistory(ctx)
	if err != nil {
		return err
	}
	// the signers still to prove
	open := map[common.Address]bool{}
	for _, h := range history {
		if !h.Marked && h.Signer != e.Self.Signer && h.NodeWallet != e.Self.NodeWallet {
			open[h.Signer] = true
		}
	}
	var errs []error
	walk, err := e.walkClaims(ctx)
	errs = append(errs, err)
	pending := map[common.Address][]signedClaim{}
	if err := e.load(proverPending, &pending); err != nil {
		return errors.Join(append(errs, err)...)
	}
	if err := e.peerClaims(ctx, open, pending); err != nil {
		errs = append(errs, err)
	}
	// the signatures the vault took first, then what was only found in an input, then the peers' files
	candidates := map[common.Address][]signedClaim{}
	if walk != nil {
		for _, x := range walk.Entries {
			for _, s := range x.Sigs {
				candidates[s.Signer] = append(candidates[s.Signer], signedClaim{Claim: x.Claim, Sig: s.Sig})
			}
		}
		for _, x := range walk.Entries {
			for _, h := range x.Hints {
				candidates[h.Signer] = append(candidates[h.Signer], signedClaim{Claim: h.Claim, Sig: h.Sig})
			}
		}
	}
	for signer, list := range pending {
		if !open[signer] {
			delete(pending, signer)
			continue
		}
		candidates[signer] = append(candidates[signer], list...)
	}
	for _, h := range history {
		if !open[h.Signer] || len(candidates[h.Signer]) == 0 {
			continue
		}
		open[h.Signer] = false // once a step
		if err := e.proveSigner(ctx, h.Signer, candidates[h.Signer], pending); err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			break
		}
	}
	errs = append(errs, e.save(proverPending, pending))
	return errors.Join(errs...)
}

// proveSigner calls proveFalseSignature with the first claim of signer that can be proven now and whose back-off is
// over, once a step: after a refusal the next step goes on to the next claim. A claim Custody records is dropped from
// pending.
func (e *Env) proveSigner(ctx context.Context, signer common.Address, claims []signedClaim,
	pending map[common.Address][]signedClaim) error {
	if _, done, err := e.Ten.Custody.FalseClaimOf(ctx, signer); err != nil || done {
		if done {
			delete(pending, signer)
		}
		return err
	}
	var errs []error
	for _, x := range claims {
		if len(x.Sig) != 65 {
			continue
		}
		c := x.Claim.claim()
		name := proofName(signer, c)
		var try bindTry
		if err := e.load(name, &try); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if e.Clock.Now().UnixMilli() < try.RetryAtMs {
			continue
		}
		proof, why, err := IsFalse(ctx, e, c, [65]byte(x.Sig))
		switch {
		case err != nil:
			errs = append(errs, err) // one claim that cannot be judged does not stop the others
		case proof == nil:
			e.log().Debug("claim not provable", "withdrawalId", c.WithdrawalID, "signer", signer, "why", why)
			if why == "Custody records this payment" {
				pending[signer] = slices.DeleteFunc(pending[signer], func(y signedClaim) bool {
					return bytes.Equal(y.Sig, x.Sig)
				})
			}
		default:
			err := e.attempt(name, func() error {
				_, err := e.Ten.Custody.ProveFalseSignature(ctx, *proof)
				if errors.Is(err, contracts.ErrRefused) {
					for i, y := range pending[signer] {
						if y.Claim == x.Claim {
							pending[signer][i].Refused = true
						}
					}
				}
				return err
			})
			return errors.Join(append(errs, err)...)
		}
	}
	return errors.Join(errs...)
}

// peerState is how far one peer's claim files are read.
type peerState struct {
	Hour int64 `json:"hour"`
	// Next is the place in the index, -1 once read through.
	Next int `json:"next"`
	// Held are the ids still to read, no place being free for their claim.
	Held []uint64 `json:"held,omitempty"`
	// Failed are the ids that could not be had; after fileTries tries they are read no more.
	Failed []failedFile `json:"failed,omitempty"`
}

type failedFile struct {
	ID    uint64 `json:"id"`
	Tries int    `json:"tries"`
	AtMs  int64  `json:"atMs"`
}

type peersState struct {
	// Start is the member a step reads first, the next one each step.
	Start int                          `json:"start"`
	Peers map[common.Address]peerState `json:"peers"`
}

// AlarmPeerClaimsUnreadable: claim files a peer lists could not be had, and are given up.
const AlarmPeerClaimsUnreadable = "peer-claims-unreadable"

const (
	// peerTime is the longest a step waits for one peer.
	peerTime  = 5 * time.Second
	fileTries = 4
)

// peerClaims reads claim files of the members into pending: only signatures of open signers, each judged here. Each
// member has its own share of the step's time and reads.
func (e *Env) peerClaims(ctx context.Context, open map[common.Address]bool,
	pending map[common.Address][]signedClaim) error {
	if e.Peers == nil || e.MemberURLs == nil {
		return nil
	}
	var st peersState
	if err := e.load(proverPeers, &st); err != nil {
		return err
	}
	if st.Peers == nil {
		st.Peers = map[common.Address]peerState{}
	}
	urls := e.MemberURLs()
	members := make([]common.Address, 0, len(urls))
	for m := range urls {
		if m != e.Signer.Address() {
			members = append(members, m)
		}
	}
	if len(members) == 0 {
		return nil
	}
	slices.SortFunc(members, func(a, b common.Address) int { return a.Cmp(b) })
	first := st.Start % len(members)
	st.Start = first + 1
	if err := e.save(proverPeers, st); err != nil {
		return err
	}
	share, wait := max(peerFetches/len(members), 1), min(peerTime, stepBudget/time.Duration(len(members)))
	for i := range members {
		if ctx.Err() != nil {
			break
		}
		m := members[(first+i)%len(members)]
		mine, cancel := context.WithTimeout(ctx, wait)
		st.Peers[m] = e.readPeer(ctx, mine, m, urls[m], st.Peers[m], share, open, pending)
		cancel()
		if err := e.save(proverPeers, st); err != nil {
			return err
		}
	}
	return nil
}

// readPeer reads on in one peer's files, at most share of them, its requests bounded by mine.
func (e *Env) readPeer(ctx, mine context.Context, peer common.Address, base string, st peerState, share int,
	open map[common.Address]bool, pending map[common.Address][]signedClaim) peerState {
	over := func() bool { return share == 0 || mine.Err() != nil }
	now := e.View.NowMs
	// take reads one claim: had is false when the file could not be, placed when no place was free for it
	take := func(id uint64) (had, placed bool) {
		share--
		f, err := e.Peers.Claim(mine, base, id)
		if err != nil {
			e.log().Warn("peer's claim file", "peer", peer, "withdrawalId", id, "error", err)
			return false, false
		}
		signer, x, ok := e.parseClaimFile(f)
		if !ok || !open[signer] ||
			slices.ContainsFunc(pending[signer], func(y signedClaim) bool { return y.Claim == x.Claim }) {
			return true, true
		}
		j, err := e.judgeClaim(ctx, x.Claim.claim())
		if err == nil && j.view == claimMatches {
			return true, true
		}
		x.False = err == nil && j.view == claimFalse
		var try bindTry
		if err := e.load(proofName(signer, x.Claim.claim()), &try); err != nil {
			return true, false
		}
		x.Refused = try.Tries > 0
		return true, keepClaim(pending, signer, x)
	}
	fail := func(id uint64) {
		i := slices.IndexFunc(st.Failed, func(f failedFile) bool { return f.ID == id })
		if i < 0 {
			if len(st.Failed) >= maxHistory {
				return
			}
			st.Failed, i = append(st.Failed, failedFile{ID: id}), len(st.Failed)
		}
		st.Failed[i].Tries++
		st.Failed[i].AtMs = now + bindBackOff(st.Failed[i].Tries).Milliseconds()
	}
	hold := func(id uint64) {
		if !slices.Contains(st.Held, id) && len(st.Held) < maxHistory {
			st.Held = append(st.Held, id)
		}
	}
	// read takes one id and notes what is left to do with it
	read := func(id uint64) {
		had, placed := take(id)
		if !had {
			fail(id)
			return
		}
		st.Failed = slices.DeleteFunc(st.Failed, func(f failedFile) bool { return f.ID == id })
		if !placed {
			hold(id)
		}
	}
	if st.Next < 0 && st.Hour != now/peerHour {
		st.Next, st.Held = 0, nil
	}
	for _, f := range slices.Clone(st.Failed) {
		if f.Tries < fileTries && f.AtMs <= now && !over() {
			read(f.ID)
		}
	}
	for range min(len(st.Held), heldRetries) {
		if over() {
			break
		}
		id := st.Held[0]
		st.Held = st.Held[1:]
		read(id)
	}
	if st.Next >= 0 && !over() {
		ids, err := e.Peers.ClaimIndex(mine, base)
		if err != nil {
			e.log().Warn("peer's claim index", "peer", peer, "error", err)
			return st
		}
		st.Failed = slices.DeleteFunc(st.Failed, func(f failedFile) bool { return !slices.Contains(ids, f.ID) })
		at := min(st.Next, len(ids))
		for ; at < len(ids) && !over(); at++ {
			if !slices.ContainsFunc(st.Failed, func(f failedFile) bool { return f.ID == ids[at] }) {
				read(ids[at])
			}
		}
		st.Next, st.Hour = at, now/peerHour
		if at >= len(ids) {
			st.Next = -1
		}
	}
	if slices.ContainsFunc(st.Failed, func(f failedFile) bool { return f.Tries >= fileTries }) {
		e.alarm(AlarmPeerClaimsUnreadable, "peer", peer)
	}
	return st
}

// keepClaim puts x in pending's room of its sort, and says whether it found a place there. A claim never replaces one
// not tried yet; one whose proof was refused gives way to one not tried.
func keepClaim(pending map[common.Address][]signedClaim, signer common.Address, x signedClaim) bool {
	list, held, refused := pending[signer], 0, -1
	for i, y := range list {
		if y.False != x.False {
			continue
		}
		held++
		if y.Refused && refused < 0 {
			refused = i
		}
	}
	if held >= pendingClaims {
		if refused < 0 || x.Refused {
			return false
		}
		list = slices.Delete(list, refused, refused+1)
	}
	pending[signer] = append(list, x)
	return true
}

// parseClaimFile is a peer's claim with the key that signed it. The file is untrusted: what it says of its signer is
// not read, and nothing of it is kept as it came.
func (e *Env) parseClaimFile(f publish.ClaimFile) (common.Address, signedClaim, bool) {
	var none common.Address
	id, err1 := strconv.ParseUint(f.WithdrawalID, 10, 64)
	amount, ok := new(big.Int).SetString(f.Amount, 10)
	creditsTo, err2 := hexutil.Decode(f.CreditsTo)
	sig, err3 := hexutil.Decode(f.Signature)
	if err1 != nil || err2 != nil || err3 != nil || !ok || amount.String() != f.Amount || len(creditsTo) != 32 ||
		len(sig) != 65 || !common.IsHexAddress(f.To) || !common.IsHexAddress(f.Fallback) ||
		f.ChainID != strconv.FormatUint(e.Cfg.Polygon.ChainID, 10) || common.HexToAddress(f.Vault) != vaultAddress(e) {
		return none, signedClaim{}, false
	}
	c := eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
		CreditsTo: [32]byte(creditsTo), Fallback: common.HexToAddress(f.Fallback)}
	if _, ok := claimAmount(c); !ok {
		return none, signedClaim{}, false
	}
	signer, err := eip712.Recover(e.claimDigest(c), [65]byte(sig))
	if err != nil {
		return none, signedClaim{}, false
	}
	return signer, signedClaim{Claim: stored(c), Sig: sig}, true
}
