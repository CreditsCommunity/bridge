package loops

// What the operator's commands need of the loops (plan Task 34, package control). Each works on an Env the caller
// built for the one command.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// NextUpdateNonce is the nonce the vault takes next for an update of kind, at the finalized block.
func NextUpdateNonce(ctx context.Context, e *Env, kind string) (uint64, error) {
	if e.Vault == nil || e.Finalized == nil {
		return 0, errors.New("loops: no vault or no finalized block")
	}
	return e.nextNonce(ctx, kind)
}

// PublishedMessage is one message of a vault update that members have signed and published.
type PublishedMessage struct {
	Text    string
	Signers []common.Address // ascending
	Same    bool             // it is the one about to be signed
}

// UpdateView is what is known of the vault's update (kind, nonce) before this relayer signs a message for it.
type UpdateView struct {
	Text string // of the message about to be signed
	// Other is the text of another message this relayer has signed for the nonce, "" for none.
	Other     string
	Published []PublishedMessage
	// Silent is how many members' files could not be read.
	Silent int
}

// ViewUpdate reads what this relayer and the members of the vault's set have signed for (kind, nonce), m being the
// message about to be signed. A peer's file counts only with a signature that recovers to a member.
func ViewUpdate(ctx context.Context, e *Env, kind string, nonce uint64, m eip712.Message) (UpdateView, error) {
	v := UpdateView{Text: messageText(m)}
	hash, _, err := e.hashMessage(m)
	if err != nil {
		return v, err
	}
	signed, _, ok, err := e.Store.VaultSig(kind, nonce)
	if err != nil {
		return v, fmt.Errorf("loops: %w", err)
	}
	if ok && signed != hash {
		// the store keeps the hash alone; the message is in the own file
		v.Other = "the message of hash " + hexutil.Encode(signed[:])
		if f, found, err := e.Pub.GetUpdate(kind, nonce); err == nil && found {
			if own, err := parseUpdate(kind, nonce, f.Message); err == nil {
				if h, _, err := e.hashMessage(own); err == nil && h == signed {
					v.Other = messageText(own)
				}
			}
		}
	}
	_, set, err := e.Vault.Signers(ctx, e.Finalized.Number.Uint64())
	if err != nil {
		return v, e.evmError(err)
	}
	members := map[common.Address]bool{}
	for _, s := range set {
		members[s] = true
	}
	down := map[string]bool{}
	found, err := e.updates(ctx, kind, nonce, members, down)
	if err != nil {
		return v, fmt.Errorf("loops: %w", err)
	}
	for h, c := range found {
		p := PublishedMessage{Text: messageText(c.message), Same: h == hash}
		for s := range c.sigs {
			p.Signers = append(p.Signers, s)
		}
		slices.SortFunc(p.Signers, func(a, b common.Address) int { return a.Cmp(b) })
		v.Published = append(v.Published, p)
	}
	slices.SortFunc(v.Published, func(a, b PublishedMessage) int {
		return cmp.Or(cmp.Compare(len(b.Signers), len(a.Signers)), cmp.Compare(a.Text, b.Text))
	})
	v.Silent = len(down)
	return v, nil
}

// messageText is what an operator chooses in a vault message.
func messageText(m eip712.Message) string {
	switch m := m.(type) {
	case eip712.Unpause:
		return "unfounded " + strconv.FormatBool(m.Unfounded)
	case eip712.Whitelist:
		var list []string
		for _, a := range m.Whitelist {
			list = append(list, a.Hex())
		}
		return "[" + strings.Join(list, ", ") + "]"
	case eip712.FounderRemoval:
		return m.Founder.Hex()
	case eip712.FounderRemovalCancel:
		return m.Founder.Hex()
	}
	return fmt.Sprintf("%+v", m)
}

// ChannelNames are the channels the source getters list.
func ChannelNames(ctx context.Context, e *Env) ([]string, error) {
	ends, err := e.ends(ctx)
	return sortedKeys(ends.source), err
}

// FlagState is one flag of this relayer's node wallet at its source.
type FlagState struct {
	Source string
	Reason uint8
	On     bool
	Seq    uint64
}

// FlagStates are the flags of node at every source that may set one.
func FlagStates(ctx context.Context, e *Env, node [32]byte) ([]FlagState, error) {
	var out []FlagState
	var errs []error
	for _, g := range e.flagGetters() {
		f, err := g.get(ctx, node, g.reason)
		if err != nil {
			errs = append(errs, fmt.Errorf("loops: flag of %s: %w", g.source, err))
			continue
		}
		out = append(out, FlagState{g.source.String(), g.reason, f.On, f.Seq})
	}
	return out, errors.Join(errs...)
}

// TokenPauseNext is when this node wallet may pause Token again, in node time, 0 when now (or when its history does
// not show otherwise: the contract decides).
func TokenPauseNext(ctx context.Context, e *Env) (int64, error) {
	now := e.nodeNow()
	at, err := e.pausedWithin(ctx, now)
	if err != nil || at == 0 {
		return 0, err
	}
	return at + pauseCooldown.Milliseconds(), nil
}

// VaultPauseBlock says why the vault would take no pause of this relayer now ("" when it would), and, when time
// alone holds it back, from when (Polygon time, s).
func VaultPauseBlock(ctx context.Context, e *Env) (why string, next uint64, err error) {
	switch {
	case e.Vault == nil || e.Submitter == nil || e.Signer == nil:
		return "no vault or no submitter is configured", 0, nil
	case e.Finalized == nil:
		return "no finalized Polygon block: a source does not answer", 0, nil
	}
	block, now := e.Finalized.Number.Uint64(), e.Finalized.Time
	last, err := e.Vault.LastPauseByNodeWallet(ctx, e.Self.NodeWallet, block)
	if err != nil {
		return "", 0, e.evmError(err)
	}
	banned, err := e.Vault.PauseBannedUntil(ctx, e.Self.NodeWallet, block)
	if err != nil {
		return "", 0, e.evmError(err)
	}
	if last != 0 && now < last+pauseWait {
		next = last + pauseWait
	}
	if next = max(next, banned); now < next {
		return "one pause in 7 days", next, nil
	}
	reason, err := e.mayPause(ctx, block, now, false)
	if err != nil || reason == "" {
		return "", 0, err
	}
	return "the vault takes no pause of this signer now (not in its set, or the episode is already paused)", 0, nil
}

// ManualPauseToken pauses Token as the operator asks: no limit of the loop holds it back, the contract decides. It
// marks the try and the success as the watchdog's pause does, so that no second one follows at once.
func ManualPauseToken(ctx context.Context, e *Env, reason string) error {
	if e.Ten.Token == nil {
		return errors.New("loops: no Token")
	}
	now := e.nodeNow()
	wall := e.Clock.Now().UnixMilli()
	undo, err := e.tryPause(now, wall)
	if err != nil {
		return err
	}
	if err := e.Ten.Token.PauseCall(credits.Pause(credits.WithSubject(ctx, pauseSubject)), reason); err != nil {
		if notSent(err) {
			return errors.Join(err, undo())
		}
		return err
	}
	return e.Store.SetCursor(curTokenDone, uint64(now))
}

// ParseClaim is the claim of a claim file; its signature, chain and vault are not read.
func ParseClaim(f publish.ClaimFile) (eip712.Claim, error) {
	var none eip712.Claim
	id, err := strconv.ParseUint(f.WithdrawalID, 10, 64)
	amount, ok := new(big.Int).SetString(f.Amount, 10)
	creditsTo, err2 := hexutil.Decode(f.CreditsTo)
	if err != nil || !ok || amount.Sign() <= 0 || err2 != nil || len(creditsTo) != 32 || !common.IsHexAddress(f.To) ||
		!common.IsHexAddress(f.Fallback) {
		return none, errors.New("loops: not a claim file")
	}
	c := eip712.Claim{WithdrawalID: id, Kind: f.Kind, To: common.HexToAddress(f.To), Amount: amount,
		CreditsTo: [32]byte(creditsTo), Fallback: common.HexToAddress(f.Fallback)}
	if _, ok := claimAmount(c); !ok {
		return none, errors.New("loops: not a claim the vault takes")
	}
	return c, nil
}

// ClaimSigner is the key that made sig over c.
func ClaimSigner(e *Env, c eip712.Claim, sig [65]byte) (common.Address, error) {
	return eip712.Recover(e.claimDigest(c), sig)
}

// NoProposal is the id of a proposal not made yet: ids start at 0.
const NoProposal = ^uint64(0)

// vaultUpdateKind is the update kind of a Gov proposal kind that the vault applies.
var vaultUpdateKind = map[string]string{"cap": "cap", "block": "block", "migration": "migration",
	"gasParams": "gasparams", "minDeposit": "mindeposit"}

// proposalMessage is the vault message of a proposal of kind.
// mintMinDeposit is the lowest minDeposit Mint takes, in USDC units (MintParams: 2 to 1,000 USDC).
var mintMinDeposit = big.NewInt(2_000_000)

func proposalMessage(kind, value string) (eip712.Message, bool) {
	switch kind {
	case "block":
		return eip712.Block{}, true
	case "cap":
		c, d, ok := strings.Cut(value, "|")
		x, err := units.ParseCsUSDC(c)
		y, err2 := units.ParseCsUSDC(d)
		if !ok || err != nil || err2 != nil {
			return nil, false
		}
		return eip712.Cap{Cap: big.NewInt(int64(x)), DailyCap: big.NewInt(int64(y))}, true
	case "minDeposit":
		v, err := units.ParseCsUSDC(value)
		if err != nil {
			return nil, false
		}
		return eip712.MinDeposit{Amount: big.NewInt(int64(v))}, true
	case "migration":
		if !common.IsHexAddress(value) {
			return nil, false
		}
		return eip712.Migration{Target: common.HexToAddress(value)}, true
	case "gasParams":
		var n []*big.Int
		for _, s := range strings.Split(value, "|") {
			v, ok := new(big.Int).SetString(s, 10)
			if !ok {
				return nil, false
			}
			n = append(n, v)
		}
		if len(n) != 5 {
			return nil, false
		}
		return eip712.GasParams{GasFee: n[0], GasPoolTarget: n[1], MaxRefundPerTx: n[2], MaxRefundGasPrice: n[3],
			MaxRefundPerHour: n[4]}, true
	}
	return nil, false
}

// VaultWarnings are what a proposal of (kind, value) meets at the vault: a rule it breaks now, and a raise and a cut
// of the cap both waiting. proposal is its id, NoProposal for one not made yet.
func VaultWarnings(ctx context.Context, e *Env, kind, value string, proposal uint64) ([]string, error) {
	ukind, ok := vaultUpdateKind[kind]
	if !ok || e.Vault == nil || e.Finalized == nil {
		return nil, nil
	}
	m, ok := proposalMessage(kind, value)
	if !ok {
		return []string{"the value is not one the vault reads"}, nil
	}
	var out []string
	// Gov takes any decimal and the vault applies from 1 USDC, but Mint takes 2 to 1,000 USDC only (spec 11): below 2
	// the vault and Mint would differ for good, and every relayer would pay for Mint's refusals (stress S2-2)
	if d, is := m.(eip712.MinDeposit); is && d.Amount != nil && d.Amount.Cmp(mintMinDeposit) < 0 {
		out = append(out, "Mint takes a minDeposit of 2 to 1,000 USDC only: the vault would apply this one and Mint "+
			"would refuse it for ever, at a fee for every relayer each time. Propose 2 or more")
	}
	block := e.Finalized.Number.Uint64()
	values, err := e.Vault.Values(ctx, block)
	if err != nil {
		return out, e.evmError(err)
	}
	rules, err := e.vaultRules(ctx, values)
	if err != nil {
		return out, err
	}
	if g, is := m.(eip712.Migration); is {
		if rules.targetHasCode, err = e.Vault.HasCode(ctx, g.Target, block); err != nil {
			return nil, e.evmError(err)
		}
	}
	if reason := vaultRefusal(m, rules); reason != "" {
		out = append(out, "the vault would not take this action now: "+reason)
	}
	if ukind != "cap" || e.Ten.Gov == nil {
		return out, nil
	}
	approved, err := e.Ten.Gov.Approved(ctx)
	if err != nil {
		return out, fmt.Errorf("loops: %w", err)
	}
	var list []contracts.VaultAction
	for _, a := range approved {
		if a.Kind == "cap" {
			list = append(list, a)
		}
	}
	if len(list) == 0 {
		return out, nil
	}
	slices.SortStableFunc(list, func(a, b contracts.VaultAction) int { return cmp.Compare(a.Seq, b.Seq) })
	book, err := e.appliedEvents(ctx)
	if err != nil {
		return out, err
	}
	nonce, err := e.nextNonce(ctx, "cap")
	if err != nil {
		return out, err
	}
	from, ok := e.lastApplied(book, "cap", nonce-1, list)
	if !ok {
		return append(out, "the vault's events are not all read: which cap actions wait is not known"), nil
	}
	raise, cut := !lowersCap(m, values), lowersCap(m, values)
	var first uint64 // ids start at 0
	waiting := false
	for _, a := range list[from:] {
		w, ok := actionMessage(a, 0)
		if !ok || a.ProposalID == proposal || vaultRefusal(w, rules) != "" {
			continue
		}
		if !waiting {
			first, waiting = a.ProposalID, true
		}
		if lowersCap(w, values) {
			cut = true
		} else {
			raise = true
		}
	}
	if raise && cut && waiting {
		out = append(out, fmt.Sprintf("a raise and a cut of the cap are both waiting: the action of proposal %d, the "+
			"older one, is signed first (a cut goes ahead of a raise while the watchdog fails or a suspicion is open); "+
			"if the later one is applied first, the older one is skipped and must be voted again", first))
	}
	return out, nil
}

// maxProbed bounds the proposals read past what the relayer has taken up: each is a paid read.
const maxProbed = 32

// Proposals are the proposals of Gov still being voted or waiting for their execution: those the loop holds open and
// those made since it last read.
func Proposals(ctx context.Context, e *Env) ([]contracts.Proposal, error) {
	if e.Ten.Gov == nil {
		return nil, nil
	}
	b, err := e.govBookLoad()
	if err != nil {
		return nil, err
	}
	var ids []uint64
	for _, id := range sortedGovIDs(b.Items) {
		if it := b.Items[id]; it.Rec == nil && !it.Done {
			ids = append(ids, id)
		}
	}
	var out []contracts.Proposal
	read := func(id uint64) (bool, error) {
		p, ok, err := e.Ten.Gov.Proposal(ctx, id)
		if err != nil {
			return false, fmt.Errorf("loops: proposal %d: %w", id, err)
		}
		if ok && (p.Status == "open" || p.Status == "passed") {
			out = append(out, p)
		}
		return ok, nil
	}
	for _, id := range ids {
		if _, err := read(id); err != nil {
			return out, err
		}
	}
	// ids start at 0
	for id := b.Next; id < b.Next+maxProbed; id++ {
		if slices.Contains(ids, id) {
			continue
		}
		if ok, err := read(id); err != nil || !ok {
			return out, err
		}
	}
	return out, nil
}

// PendingDecision is an executed decision some target has not taken.
type PendingDecision struct {
	ProposalID uint64
	Kind       string
	AgeMs      int64
	Waiting    []string // the targets
	Expired    bool
	Command    string // of an expired one: the command that proposes it again
	Leavers    []string
}

// ProposeCommand is the command that proposes (kind, key, value), quoted for a shell.
func ProposeCommand(kind, key, value string) string {
	quote := func(s string) string {
		plain := func(r rune) bool {
			return r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("._:-", r)
		}
		if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
			return s
		}
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return "relayer ctl propose " + quote(kind) + " " + quote(key) + " " + quote(value)
}

// decisionNear is from when an undelivered decision is shown.
const decisionNear = 12 * dayMillis

// PendingDecisions are the decisions near or past their 14 days that a target has not taken, and those of a bond or
// reserve that wait for Bonds' bar, with the relayers that raise it.
func PendingDecisions(ctx context.Context, e *Env) ([]PendingDecision, error) {
	b, err := e.govBookLoad()
	if err != nil {
		return nil, err
	}
	now := e.nodeNow()
	var out []PendingDecision
	for _, id := range sortedGovIDs(b.Items) {
		d := b.Items[id].Rec
		if d == nil {
			continue
		}
		f, err := decisionFact(*d)
		if err != nil {
			continue
		}
		age := now - int64(d.ExecutedAt)
		bar := (d.Kind == kindBond || d.Kind == kindReserve) && slices.Contains(d.Targets, cert.TargetBonds)
		if age < decisionNear && !bar {
			continue
		}
		p := PendingDecision{ProposalID: id, Kind: decisionKindName(d.Kind), AgeMs: age}
		for _, t := range d.Targets {
			c := e.Ten.Target(t)
			if c == nil {
				continue
			}
			done, err := c.CertDone(ctx, cert.Decision, f.Key())
			if err != nil {
				return out, fmt.Errorf("loops: %w", err)
			}
			if done.State == "none" {
				p.Waiting = append(p.Waiting, t.String())
			}
		}
		if len(p.Waiting) == 0 {
			continue
		}
		if age >= decisionAge {
			p.Expired, p.Command = true, ProposeCommand(p.Kind, d.Key, d.Value)
		}
		if bar && slices.Contains(p.Waiting, cert.TargetBonds.String()) {
			list, err := e.leavers(ctx)
			if err != nil {
				return out, err
			}
			p.Leavers = list
		}
		if p.Expired || age >= decisionNear || len(p.Leavers) > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

// ReimbursedLately is when a reimbursement of key was executed in the last 21 days and an hour, 0 for none: Gov
// takes no second one before that.
func ReimbursedLately(e *Env, key string) (int64, error) {
	b, err := e.govBookLoad()
	if err != nil {
		return 0, err
	}
	var last int64
	for _, it := range b.Items {
		d := it.Rec
		if d != nil && d.Kind == kindReserve && d.Key == key && strings.HasPrefix(d.Value, "reimburse|") &&
			e.nodeNow()-int64(d.ExecutedAt) < 21*dayMillis+3_600_000 {
			last = max(last, int64(d.ExecutedAt))
		}
	}
	return last, nil
}

// SignedUpdate is a vault update this relayer published that the vault has not applied.
type SignedUpdate struct {
	Kind  string
	Nonce uint64
}

// SignedNotApplied are the updates of each kind's next nonce in this relayer's directory.
func SignedNotApplied(ctx context.Context, e *Env) ([]SignedUpdate, error) {
	if e.Vault == nil || e.Finalized == nil || e.Pub == nil {
		return nil, nil
	}
	var out []SignedUpdate
	for _, kind := range updateKinds {
		due, err := e.due(ctx, kind)
		if err != nil {
			return out, err
		}
		if !due {
			continue
		}
		nonce, err := e.nextNonce(ctx, kind)
		if err != nil {
			return out, err
		}
		if _, ok, err := e.Pub.GetUpdate(kind, nonce); err != nil {
			return out, err
		} else if ok {
			out = append(out, SignedUpdate{kind, nonce})
		}
	}
	return out, nil
}

// SignerHistory is Custody's history of the keys that were in a signer set.
func SignerHistory(ctx context.Context, e *Env) ([]contracts.HistoryRec, error) {
	return e.signerHistory(ctx)
}
