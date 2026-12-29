package contracts

import (
	"cmp"
	"context"
	"math"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Methods of CsUsdcGov.
const (
	mPropose           = "propose"
	mVote              = "vote"
	mExecute           = "execute"
	mAttachReserveList = "attachReserveList"
	mProposal          = "getProposal"
	mDecision          = "getDecision"
	mApproved          = "getApproved"
	mBandParams        = "getBandParams"
)

const (
	maxKey      = 80
	maxValue    = 1280 // a reimburse value carries its list
	maxApproved = 64   // Gov keeps 48 records
)

var proposalKinds = []string{"", "param", "admitVersion", "retireVersion", "price", "cap", "gasParams", "minDeposit",
	"bond", "block", "migration", "conflict", "reserve", "voidShortfall", "bondRelease"}

var proposalStatuses = []string{"open", "passed", "executed", "failed", "expired"}

// Proposal is getProposal, at the time of the read. StartMs and EndMs, the execution window, are -1 before PassedAtMs.
type Proposal struct {
	ID                                               uint64
	Kind, Key, Value                                 string
	Creator                                          [32]byte
	CreatedMs, VotingEndMs, PassedAtMs, ExecutedAtMs int64
	Status                                           string // open, passed, executed, failed or expired
	Yes, No                                          uint64
	TwoThirds, Lowering, HasList                     bool
	Seq                                              uint64
	StartMs, EndMs                                   int64
}

// DecisionRec is getDecision: an executed proposal that targets a contract.
type DecisionRec struct {
	ProposalID uint64
	Kind       uint8
	Seq        uint64
	Key, Value string
	ExecutedAt uint64 // ms, as in the certificate
	Targets    []cert.Target
}

// Fact is the Decision certificate. The record must come from a getter (or hold values a certificate takes).
func (d DecisionRec) Fact() cert.Fact {
	return must(cert.NewDecision(cert.DecisionValues{ProposalID: d.ProposalID, Kind: d.Kind, Seq: d.Seq,
		ExecutedAt: d.ExecutedAt, Targets: d.Targets}, d.Key, d.Value))
}

// VaultAction is one executed action of the vault, Seq its number among those of its kind. Only the fields of its Kind
// are set. Target and NewVault are both the new vault of a migration. The nonce of Gas is the vault's: left 0.
type VaultAction struct {
	ProposalID, Seq  uint64
	Kind             string // cap, gasParams, minDeposit, block or migration
	Cap, DailyCap    units.CsUSDC
	Target, NewVault common.Address
	Gas              eip712.GasParams
	MinDeposit       *big.Int
	ExecutedAtMs     int64
}

// BandParam is an executed value (fractions and amounts in units of 10^-6, days as a count) and when it was executed
// (0: the initial value).
type BandParam struct {
	Value        int64
	ExecutedAtMs int64
}

// BandParams is getBandParams.
type BandParams struct {
	BandDown, BandUp, BandMinTrade, BandIdleDays, Price BandParam
}

// GovSlash is a Slashed that Gov holds.
type GovSlash struct {
	SlashID     uint64
	NodeWallet  [32]byte
	Signer      common.Address
	SlashedAtMs uint64
	Prover      [32]byte
	ReserveCS   units.CS
	ArrivedAtMs int64
	Pooled      bool
}

// Values are the fields of the Slashed certificate.
func (s GovSlash) Values() cert.SlashValues {
	return cert.SlashValues{SlashID: s.SlashID, NodeWallet: s.NodeWallet, Signer: s.Signer, SlashedAt: s.SlashedAtMs,
		Prover: s.Prover, ReserveCS: s.ReserveCS}
}

// Gov is CsUsdcGov.
type Gov interface {
	Common
	Propose(ctx context.Context, kind, key, value string) (uint64, error)
	// Vote answers "passed" or "pending k".
	Vote(ctx context.Context, proposalID uint64, yes bool) (string, error)
	// Execute answers "executed".
	Execute(ctx context.Context, proposalID uint64) (string, error)
	AttachReserveList(ctx context.Context, proposalID uint64, payload string) error
	Proposal(ctx context.Context, id uint64) (Proposal, bool, error)
	Decision(ctx context.Context, proposalID uint64) (DecisionRec, bool, error)
	// Approved are the executed vault actions by execution time, then proposal id.
	Approved(ctx context.Context) ([]VaultAction, error)
	BandParams(ctx context.Context) (BandParams, error)
	Slash(ctx context.Context, slashID uint64) (GovSlash, bool, error)
}

type gov struct{ conn }

// NewGov is Gov at addr, called by key; maxFee below 0.03 CS panics.
func NewGov(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Gov {
	return &gov{newConn(n, key, addr, maxFee, cert.TargetGov, nil, opts)}
}

// Params implements Common: Gov has no getParams.
func (g *gov) Params(context.Context) (map[string]string, error) { return nil, ErrNoGetter }

func (g *gov) Propose(ctx context.Context, kind, key, value string) (uint64, error) {
	return g.sendLong(ctx, mPropose, credits.VString(kind), credits.VString(key), credits.VString(value))
}

func (g *gov) Vote(ctx context.Context, proposalID uint64, yes bool) (string, error) {
	p, err := long(proposalID)
	if err != nil {
		return "", err
	}
	s, err := g.sendString(ctx, mVote, p, credits.VBool(yes))
	if err != nil {
		return "", err
	}
	if s != "passed" && !pendingAnswer(s) {
		return "", unreadable(badAnswer("vote answered %q", clip(s)))
	}
	return s, nil
}

func (g *gov) Execute(ctx context.Context, proposalID uint64) (string, error) {
	p, err := long(proposalID)
	if err != nil {
		return "", err
	}
	return g.word(ctx, []string{"executed"}, mExecute, p)
}

func (g *gov) AttachReserveList(ctx context.Context, proposalID uint64, payload string) error {
	p, err := long(proposalID)
	if err != nil {
		return err
	}
	return g.call(ctx, mAttachReserveList, p, credits.VString(payload))
}

// record reads the JSON of id with getter method, nil for "".
func (g *gov) record(ctx context.Context, method string, timed bool, id uint64, keys []string) (*jobj, error) {
	p, err := long(id)
	if err != nil {
		return nil, err
	}
	var s string
	if timed {
		s, err = g.timed(ctx, method, false, p)
	} else {
		s, err = g.text(ctx, method, p)
	}
	if err != nil || s == "" {
		return nil, err
	}
	return object([]byte(s), keys)
}

func (g *gov) Proposal(ctx context.Context, id uint64) (Proposal, bool, error) {
	var none Proposal
	o, err := g.record(ctx, mProposal, true, id, []string{"id", "kind", "key", "value", "creator", "created",
		"votingEnd", "passedAt", "executedAt", "status", "yes", "no", "twoThirds", "lowering", "list", "seq", "start",
		"end"})
	if err != nil || o == nil {
		return none, false, err
	}
	v := Proposal{ID: o.u64("id"), Kind: proposalKinds[o.oneOf("kind", proposalKinds)], Key: o.str("key", maxKey),
		Value: o.str("value", maxValue), Creator: o.key("creator"), CreatedMs: o.ms("created"),
		VotingEndMs: o.ms("votingEnd"), PassedAtMs: o.ms("passedAt"), ExecutedAtMs: o.ms("executedAt"),
		Status: proposalStatuses[o.oneOf("status", proposalStatuses)], Yes: o.u64("yes"), No: o.u64("no"),
		TwoThirds: o.boolean("twoThirds"), Lowering: o.boolean("lowering"), HasList: o.boolean("list"),
		Seq: o.u64("seq"), StartMs: o.i64("start"), EndMs: o.i64("end")}
	if err := o.done(); err != nil {
		return none, false, err
	}
	if v.ID != id {
		return none, false, badAnswer("proposal %d answered %d", id, v.ID)
	}
	return v, true, nil
}

func (g *gov) Decision(ctx context.Context, proposalID uint64) (DecisionRec, bool, error) {
	var none DecisionRec
	o, err := g.record(ctx, mDecision, false, proposalID, []string{"proposalId", "kind", "seq", "key", "value",
		"executedAt", "targets"})
	if err != nil || o == nil {
		return none, false, err
	}
	v := DecisionRec{ProposalID: o.u64("proposalId"), Kind: uint8(o.small("kind", math.MaxUint8)), Seq: o.u64("seq"),
		Key: o.str("key", maxKey), Value: o.str("value", maxValue), ExecutedAt: o.u64("executedAt")}
	targets := o.list("targets", 8)
	if err := o.done(); err != nil {
		return none, false, err
	}
	for _, raw := range targets {
		name, ok := jsonString(raw)
		t := cert.TargetToken
		for t <= cert.TargetRewards && t.String() != name {
			t++
		}
		if !ok || t > cert.TargetRewards || t == cert.TargetExchange || t == cert.TargetGov {
			return none, false, badAnswer("decision target %q", clip(string(raw)))
		}
		v.Targets = append(v.Targets, t)
	}
	if v.ProposalID != proposalID {
		return none, false, badAnswer("decision %d answered %d", proposalID, v.ProposalID)
	}
	// refuses a list of targets that is not the one of the kind and key, so that Fact cannot panic
	if _, err := cert.NewDecision(cert.DecisionValues{ProposalID: v.ProposalID, Kind: v.Kind, Seq: v.Seq,
		ExecutedAt: v.ExecutedAt, Targets: v.Targets}, v.Key, v.Value); err != nil {
		return none, false, badAnswer("decision: %v", err)
	}
	return v, true, nil
}

var approvedKinds = []string{"cap", "gasParams", "minDeposit", "block", "migration"}

var approvedFields = []string{"cap", "dailyCap", "target", "gasFee", "gasPoolTarget", "maxRefundPerTx",
	"maxRefundGasPrice", "maxRefundPerHour", "minDeposit"}

// the fields that each kind fills
var approvedOf = map[string][]string{"cap": {"cap", "dailyCap"}, "migration": {"target"}, "minDeposit": {"minDeposit"},
	"gasParams": {"gasFee", "gasPoolTarget", "maxRefundPerTx", "maxRefundGasPrice", "maxRefundPerHour"}}

// integer is a string of a canonical non-negative integer.
func (o *jobj) integer(key string) *big.Int {
	s := o.str(key, 40)
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || !integerText(s) {
		o.fail(key, "integer")
		return new(big.Int)
	}
	return v
}

func vaultAction(raw []byte) (VaultAction, error) {
	o, err := object(raw, append([]string{"proposalId", "kind", "seq", "executedAt"}, approvedFields...))
	if err != nil {
		return VaultAction{}, err
	}
	v := VaultAction{ProposalID: o.u64("proposalId"), Seq: o.u64("seq"), ExecutedAtMs: o.ms("executedAt"),
		Kind: approvedKinds[o.oneOf("kind", approvedKinds)]}
	for _, f := range approvedFields {
		if !slices.Contains(approvedOf[v.Kind], f) && o.str(f, 0) != "" {
			o.fail(f, "not of this kind")
		}
	}
	switch v.Kind {
	case "cap":
		v.Cap, v.DailyCap = units.CsUSDC(o.amount6("cap")), units.CsUSDC(o.amount6("dailyCap"))
	case "migration":
		v.Target = o.addr("target")
		v.NewVault = v.Target
	case "minDeposit":
		v.MinDeposit = o.integer("minDeposit")
	case "gasParams":
		v.Gas = eip712.GasParams{GasFee: o.integer("gasFee"), GasPoolTarget: o.integer("gasPoolTarget"),
			MaxRefundPerTx: o.integer("maxRefundPerTx"), MaxRefundGasPrice: o.integer("maxRefundGasPrice"),
			MaxRefundPerHour: o.integer("maxRefundPerHour")}
	}
	if err := o.done(); err != nil {
		return VaultAction{}, err
	}
	return v, nil
}

func (g *gov) Approved(ctx context.Context) ([]VaultAction, error) {
	s, err := g.text(ctx, mApproved)
	if err != nil {
		return nil, err
	}
	rows, err := array([]byte(s), maxApproved)
	if err != nil {
		return nil, err
	}
	out := make([]VaultAction, 0, len(rows))
	for _, row := range rows {
		v, err := vaultAction(row)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b VaultAction) int {
		return cmp.Or(cmp.Compare(a.ExecutedAtMs, b.ExecutedAtMs), cmp.Compare(a.ProposalID, b.ProposalID))
	})
	return out, nil
}

func (g *gov) BandParams(ctx context.Context) (BandParams, error) {
	var out, none BandParams
	s, err := g.text(ctx, mBandParams)
	if err != nil {
		return none, err
	}
	o, err := object([]byte(s), []string{"bandDown", "bandUp", "bandMinTrade", "bandIdleDays", "price"})
	if err != nil {
		return none, err
	}
	for _, f := range []struct {
		key  string
		dst  *BandParam
		days bool
	}{{"bandDown", &out.BandDown, false}, {"bandUp", &out.BandUp, false}, {"bandMinTrade", &out.BandMinTrade, false},
		{"bandIdleDays", &out.BandIdleDays, true}, {"price", &out.Price, false}} {
		p, err := object(o.m[f.key], []string{"value", "executedAt"})
		if err != nil {
			return none, err
		}
		if f.days {
			v, ok := int64Text(p.str("value", 19))
			if !ok || v < 0 {
				p.fail("value", "days")
			}
			f.dst.Value = v
		} else {
			f.dst.Value = p.amount6("value")
		}
		f.dst.ExecutedAtMs = p.ms("executedAt")
		if err := p.done(); err != nil {
			return none, err
		}
	}
	return out, nil
}

func (g *gov) Slash(ctx context.Context, slashID uint64) (GovSlash, bool, error) {
	var none GovSlash
	o, err := g.record(ctx, mSlash, true, slashID, []string{"slashId", "nodeWallet", "signer", "slashedAt", "prover",
		"reserveCs", "arrivedAt", "pooled"})
	if err != nil || o == nil {
		return none, false, err
	}
	v := GovSlash{SlashID: o.u64("slashId"), NodeWallet: o.key("nodeWallet"), Signer: o.addr("signer"),
		SlashedAtMs: o.u64("slashedAt"), Prover: o.key("prover"), ReserveCS: units.CS(o.amount6("reserveCs")),
		ArrivedAtMs: o.ms("arrivedAt"), Pooled: o.boolean("pooled")}
	if err := o.done(); err != nil {
		return none, false, err
	}
	if v.SlashID != slashID {
		return none, false, badAnswer("slash %d answered %d", slashID, v.SlashID)
	}
	return v, true, nil
}

// Ten is the adapters of the ten contracts; one not configured is nil.
type Ten struct {
	Token    Token
	Mint     Mint
	Custody  Custody
	Bonds    Bonds
	Exchange Exchange
	Registry Registry
	Attest   Attest
	Tally    Tally
	Rewards  Rewards
	Gov      Gov
}

// Target is the adapter of t, nil for a target that is none or not configured.
func (t Ten) Target(target cert.Target) Common {
	switch target {
	case cert.TargetToken:
		return t.Token
	case cert.TargetCustody:
		return t.Custody
	case cert.TargetExchange:
		return t.Exchange
	case cert.TargetRegistry:
		return t.Registry
	case cert.TargetAttest:
		return t.Attest
	case cert.TargetTally:
		return t.Tally
	case cert.TargetGov:
		return t.Gov
	case cert.TargetBonds:
		return t.Bonds
	case cert.TargetMint:
		return t.Mint
	case cert.TargetRewards:
		return t.Rewards
	}
	return nil
}

// Linked reports that all ten contracts are configured.
func (t Ten) Linked() bool {
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		if t.Target(target) == nil {
			return false
		}
	}
	return true
}
