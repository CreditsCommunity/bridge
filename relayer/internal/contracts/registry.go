package contracts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Methods of CsUsdcRegistry.
const (
	mRelayers          = "getRelayers"
	mRelayer           = "getRelayer"
	mRelayerStatus     = "getRelayerStatus"
	mBind              = "getBind"
	mSignerSet         = "getSignerSet"
	mVersions          = "getVersions"
	mApplyNonce        = "getApplyNonce"
	mBootstrap         = "getBootstrap"
	mApplyRelayer      = "applyRelayer"
	mCancelApplication = "cancelApplication"
	mSetSignatureURL   = "setSignatureUrl"
	mSetRelayerReturn  = "setRelayerReturn"
	mRotateSigner      = "rotateSigner"
	mLeave             = "leave"
	mActivate          = "activate"
	mActivateBootstrap = "activateBootstrap"
	mUpdateStatus      = "updateStatus"
	mPost              = "post"
)

// ErrNoGetter is a value the contract has no getter for; nothing is sent.
var ErrNoGetter = errors.New("contracts: the contract has no getter for this")

// The statuses of a relayer record (Registry's codes, also StatusValues.Status).
const (
	RelayerApplied uint8 = iota
	RelayerActive
	RelayerInactive
	RelayerExiting
	RelayerExited
	RelayerSlashed
	RelayerRejected
	RelayerCancelled
)

var relayerStatusNames = []string{"Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected",
	"Cancelled"}

const (
	maxURL        = 200
	maxNodeAPI    = 128
	maxVersionLen = 80
	maxVersions   = 16
	maxApplicants = 64
)

// Relayer is a record of getRelayer. ExitNonce and SlashID are -1 when there is none.
type Relayer struct {
	ID                         uint64
	NodeWallet                 [32]byte
	EvmWallet, EvmSigner       common.Address
	CsReturn                   [32]byte
	SignatureURL, NodeAPI      string
	Status                     uint8
	AppliedAtMs                int64
	BindNonce, InactiveReasons uint64
	Version                    string
	ExitAtMs, ExitNonce        int64
	VoteStartMs, VoteEndMs     int64
	InactiveSinceMs            int64
	Keys                       int
	SlashID                    int64
	// Listed is the key "listed" of a newer Registry; HasListed says whether the contract gave it.
	HasListed, Listed bool
}

// Application is what applyRelayer takes (§5.8). Both signatures are Bind with the node wallet's nonce.
type Application struct {
	EvmWallet, EvmSigner           common.Address
	CsReturn                       [32]byte
	SignatureURL, NodeAPI, Version string
	WalletSig, SignerSig           [65]byte
}

// BindUpdate is a later csReturn signed by the wallet (setRelayerReturn).
type BindUpdate struct {
	CsReturn  [32]byte
	Nonce     uint64
	WalletSig [65]byte
}

// BindRec is getBind. HasSignerSig is false where the contract holds none; Update is nil where there is none.
type BindRec struct {
	NodeWallet           [32]byte
	EvmWallet, EvmSigner common.Address
	CsReturn             [32]byte
	Nonce                uint64
	WalletSig, SignerSig [65]byte
	HasSignerSig         bool
	Update               *BindUpdate
}

// SetRecord is Registry's signer set of a nonce. Of an old one only the nonce and the hash are Kept == false. Members
// are in the contract's order. Registry records no founders to add.
type SetRecord struct {
	Nonce          uint64
	Hash           [32]byte // hashStruct(SignerSet)
	Kept           bool
	Members        []cert.Member
	FreezeFounders bool
	RecordedAtMs   int64
}

// BootValue is what getBootstrap says of one applicant.
type BootValue = cert.BootEntry

// Registry is CsUsdcRegistry.
type Registry interface {
	Common
	Relayers(ctx context.Context) ([]Relayer, error)
	// Relayer is ErrNoRecord for an id not kept.
	Relayer(ctx context.Context, id uint64) (Relayer, error)
	RelayerStatus(ctx context.Context, nodeWallet [32]byte) (cert.StatusValues, bool, error)
	Bind(ctx context.Context, id uint64, keyIndex int) (BindRec, bool, error)
	SignerSetRecord(ctx context.Context, nonce int64) (SetRecord, bool, error)
	// Versions are the versions listed, those retiring included.
	Versions(ctx context.Context) ([]string, error)
	ApplyNonce(ctx context.Context, nodeWallet [32]byte) (uint64, error)
	Bootstrap(ctx context.Context, day uint64) ([]BootValue, error)
	ApplyRelayer(ctx context.Context, a Application) (uint64, error)
	CancelApplication(ctx context.Context) error
	SetSignatureURL(ctx context.Context, url string) error
	SetRelayerReturn(ctx context.Context, csReturn [32]byte, walletSig [65]byte) error
	RotateSigner(ctx context.Context, signer common.Address, walletSig, signerSig [65]byte) error
	// Leave takes the Leave signature, or nothing after 180 days Inactive.
	Leave(ctx context.Context, walletSig []byte) error
	// Activate answers Rejected, voting, passed or Active.
	Activate(ctx context.Context, relayerID uint64) (string, error)
	ActivateBootstrap(ctx context.Context) error
	// UpdateStatus answers Active or Inactive.
	UpdateStatus(ctx context.Context, relayerID uint64) (string, error)
	Post(ctx context.Context, t cert.Type, key string, sig [65]byte) error
}

type registry struct{ conn }

// NewRegistry is Registry at addr, called by key; maxFee below 0.03 CS panics.
func NewRegistry(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Registry {
	return &registry{newConn(n, key, addr, maxFee, cert.TargetRegistry, nil, opts)}
}

var relayerKeys = []string{"id", "nodeWallet", "evmWallet", "evmSigner", "csReturn", "signatureUrl", "nodeApi",
	"status", "appliedAt", "bindNonce", "inactiveReasons", "version", "exitAt", "exitNonce", "voteStart", "voteEnd",
	"inactiveSince", "keys", "slashId"}

func relayerRecord(s []byte) (Relayer, error) {
	o, err := object(s, relayerKeys, "listed")
	if err != nil {
		return Relayer{}, err
	}
	r := Relayer{ID: o.u64("id"), NodeWallet: o.key("nodeWallet"), EvmWallet: o.addr("evmWallet"),
		EvmSigner: o.addr("evmSigner"), CsReturn: o.key("csReturn"), SignatureURL: o.str("signatureUrl", maxURL),
		NodeAPI: o.str("nodeApi", maxNodeAPI), Status: uint8(o.oneOf("status", relayerStatusNames)),
		AppliedAtMs: o.ms("appliedAt"), BindNonce: o.u64("bindNonce"), InactiveReasons: o.u64("inactiveReasons"),
		Version: o.str("version", maxVersionLen), ExitAtMs: o.ms("exitAt"), ExitNonce: o.i64("exitNonce"),
		VoteStartMs: o.ms("voteStart"), VoteEndMs: o.ms("voteEnd"), InactiveSinceMs: o.ms("inactiveSince"),
		Keys: int(o.small("keys", 16)), SlashID: o.i64("slashId")}
	if _, ok := o.m["listed"]; ok {
		r.HasListed, r.Listed = true, o.bit("listed")
	}
	if err := o.done(); err != nil {
		return Relayer{}, err
	}
	return r, nil
}

func (r *registry) Relayers(ctx context.Context) ([]Relayer, error) {
	s, err := r.text(ctx, mRelayers)
	if err != nil {
		return nil, err
	}
	rows, err := array([]byte(s), maxList)
	if err != nil {
		return nil, err
	}
	out := make([]Relayer, 0, len(rows))
	for _, row := range rows {
		v, err := relayerRecord(row)
		if err != nil {
			return nil, err
		}
		if len(out) > 0 && v.ID <= out[len(out)-1].ID {
			return nil, badAnswer("relayers not by id")
		}
		out = append(out, v)
	}
	return out, nil
}

func (r *registry) Relayer(ctx context.Context, id uint64) (Relayer, error) {
	p, err := long(id)
	if err != nil {
		return Relayer{}, err
	}
	s, err := r.text(ctx, mRelayer, p)
	if err != nil {
		return Relayer{}, err
	}
	if s == "" {
		return Relayer{}, fmt.Errorf("%w: relayer %d", ErrNoRecord, id)
	}
	v, err := relayerRecord([]byte(s))
	if err == nil && v.ID != id {
		return Relayer{}, badAnswer("relayer %d answered %d", id, v.ID)
	}
	return v, err
}

func (r *registry) RelayerStatus(ctx context.Context, nodeWallet [32]byte) (cert.StatusValues, bool, error) {
	var none cert.StatusValues
	s, err := r.text(ctx, mRelayerStatus, credits.VString(b58(nodeWallet)))
	if err != nil || s == "" {
		return none, false, err
	}
	o, err := object([]byte(s), []string{"seq", "relayerId", "nodeWallet", "status", "csReturn", "voteStart", "voteEnd"})
	if err != nil {
		return none, false, err
	}
	v := cert.StatusValues{Seq: o.u64("seq"), RelayerID: o.u64("relayerId"), NodeWallet: o.key("nodeWallet"),
		Status: uint8(o.small("status", uint64(RelayerCancelled))), CsReturn: o.key("csReturn"),
		VoteStart: o.u64("voteStart"), VoteEnd: o.u64("voteEnd")}
	if err := o.done(); err != nil {
		return none, false, err
	}
	if v.NodeWallet != nodeWallet {
		return none, false, badAnswer("status of another wallet")
	}
	return v, true, nil
}

func (r *registry) Bind(ctx context.Context, id uint64, keyIndex int) (BindRec, bool, error) {
	var none BindRec
	p, err := long(id)
	if err != nil {
		return none, false, err
	}
	if keyIndex < 0 || keyIndex > math.MaxInt32 {
		return none, false, fmt.Errorf("contracts: key index %d", keyIndex)
	}
	s, err := r.text(ctx, mBind, p, credits.VInt(int32(keyIndex)))
	if err != nil || s == "" {
		return none, false, err
	}
	o, err := object([]byte(s), []string{"nodeWallet", "evmWallet", "evmSigner", "csReturn", "nonce", "walletSig",
		"signerSig", "update"})
	if err != nil {
		return none, false, err
	}
	v := BindRec{NodeWallet: o.key("nodeWallet"), EvmWallet: o.addr("evmWallet"), EvmSigner: o.addr("evmSigner"),
		CsReturn: o.key("csReturn"), Nonce: o.u64("nonce"), WalletSig: o.sig("walletSig")}
	if o.str("signerSig", 132) != "" {
		v.SignerSig, v.HasSignerSig = o.sig("signerSig"), true
	}
	if string(o.m["update"]) != "null" {
		u, err := object(o.m["update"], []string{"csReturn", "nonce", "walletSig"})
		if err != nil {
			return none, false, err
		}
		v.Update = &BindUpdate{CsReturn: u.key("csReturn"), Nonce: u.u64("nonce"), WalletSig: u.sig("walletSig")}
		if err := u.done(); err != nil {
			return none, false, err
		}
	}
	if err := o.done(); err != nil {
		return none, false, err
	}
	return v, true, nil
}

func (r *registry) SignerSetRecord(ctx context.Context, nonce int64) (SetRecord, bool, error) {
	s, err := r.text(ctx, mSignerSet, credits.VLong(nonce))
	if err != nil || s == "" {
		return SetRecord{}, false, err
	}
	v, err := setRecord([]byte(s))
	if err != nil {
		return SetRecord{}, false, err
	}
	if nonce >= 0 && v.Nonce != uint64(nonce) {
		return SetRecord{}, false, badAnswer("set %d answered %d", nonce, v.Nonce)
	}
	return v, true, nil
}

// setRecord reads a set kept in full, or the {"nonce","hash"} of an older one.
func setRecord(s []byte) (SetRecord, error) {
	full := []string{"nonce", "signers", "nodeWallets", "evmWallets", "foundersToAdd", "freezeFounders", "hash",
		"recordedAt"}
	o, err := object(s, []string{"nonce", "hash"}, full...)
	if err != nil {
		return SetRecord{}, err
	}
	v := SetRecord{Nonce: o.u64("nonce"), Hash: o.word("hash")}
	if len(o.m) == 2 {
		return v, o.done()
	}
	if len(o.m) != len(full) {
		return SetRecord{}, badAnswer("signer set of %d keys", len(o.m))
	}
	signers, nodes := o.list("signers", maxMembers), o.list("nodeWallets", maxMembers)
	evms := o.list("evmWallets", maxMembers)
	o.list("foundersToAdd", 0)
	v.Kept, v.FreezeFounders, v.RecordedAtMs = true, o.boolean("freezeFounders"), o.ms("recordedAt")
	if err := o.done(); err != nil {
		return SetRecord{}, err
	}
	if len(signers) == 0 || len(nodes) != len(signers) || len(evms) != len(signers) {
		return SetRecord{}, badAnswer("signer set of %d, %d and %d", len(signers), len(nodes), len(evms))
	}
	for i := range signers {
		s1, ok1 := stringItem(signers[i])
		s2, ok2 := stringItem(nodes[i])
		s3, ok3 := stringItem(evms[i])
		signer, ok4 := address(s1)
		node, ok5 := base58Key(s2)
		evm, ok6 := address(s3)
		if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6) {
			return SetRecord{}, badAnswer("member %d", i)
		}
		v.Members = append(v.Members, cert.Member{Signer: signer, NodeWallet: node, EvmWallet: evm})
	}
	return v, nil
}

func stringItem(v json.RawMessage) (string, bool) { return jsonString(v) }

// CopySet implements Common: Registry answers JSON, and is the source. An old set of which only the hash is kept is
// ErrNoRecord.
func (r *registry) CopySet(ctx context.Context, nonce int64) (CopySet, error) {
	v, ok, err := r.SignerSetRecord(ctx, nonce)
	if err != nil || !ok {
		return CopySet{}, err
	}
	if !v.Kept {
		return CopySet{}, fmt.Errorf("%w: only the hash of set %d is kept", ErrNoRecord, v.Nonce)
	}
	return CopySet{Nonce: v.Nonce, AppliedAtMs: v.RecordedAtMs, Members: v.Members}, nil
}

// Params implements Common: Registry has no getParams.
func (r *registry) Params(context.Context) (map[string]string, error) { return nil, ErrNoGetter }

func (r *registry) Versions(ctx context.Context) ([]string, error) {
	s, err := r.text(ctx, mVersions)
	if err != nil {
		return nil, err
	}
	rows, err := array([]byte(s), maxVersions)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		o, err := object(row, []string{"version", "retiresAt"})
		if err != nil {
			return nil, err
		}
		v := o.str("version", maxVersionLen)
		o.i64("retiresAt")
		if err := o.done(); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (r *registry) ApplyNonce(ctx context.Context, nodeWallet [32]byte) (uint64, error) {
	return r.long(ctx, mApplyNonce, credits.VString(b58(nodeWallet)))
}

func (r *registry) Bootstrap(ctx context.Context, day uint64) ([]BootValue, error) {
	p, err := long(day)
	if err != nil {
		return nil, err
	}
	s, err := r.text(ctx, mBootstrap, p)
	if err != nil {
		return nil, err
	}
	rows, err := array([]byte(s), maxApplicants)
	if err != nil {
		return nil, err
	}
	out := make([]BootValue, 0, len(rows))
	for _, row := range rows {
		o, err := object(row, []string{"id", "D", "T", "F", "B"})
		if err != nil {
			return nil, err
		}
		v := BootValue{RelayerID: o.u64("id")}
		for _, c := range []struct {
			key string
			dst *cert.Tri
		}{{"D", &v.D}, {"T", &v.T}, {"F", &v.F}, {"B", &v.B}} {
			t, ok := tri(o.str(c.key, 1))
			if !ok {
				o.fail(c.key, "condition")
			}
			*c.dst = t
		}
		if err := o.done(); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// tri is "1", "0" or "u".
func tri(s string) (cert.Tri, bool) {
	switch s {
	case "1":
		return cert.True, true
	case "0":
		return cert.False, true
	case "u":
		return cert.Unknown, true
	}
	return cert.Unknown, false
}

func sigVariant(s [65]byte) *general.Variant { return credits.VString(hexutil.Encode(s[:])) }

func addrVariant(a common.Address) *general.Variant { return credits.VString(hexutil.Encode(a[:])) }

func (r *registry) ApplyRelayer(ctx context.Context, a Application) (uint64, error) {
	return r.sendLong(ctx, mApplyRelayer, addrVariant(a.EvmWallet), addrVariant(a.EvmSigner),
		credits.VString(b58(a.CsReturn)), credits.VString(a.SignatureURL), credits.VString(a.NodeAPI),
		credits.VString(a.Version), sigVariant(a.WalletSig), sigVariant(a.SignerSig))
}

func (r *registry) CancelApplication(ctx context.Context) error {
	return r.call(ctx, mCancelApplication)
}

func (r *registry) SetSignatureURL(ctx context.Context, url string) error {
	return r.call(ctx, mSetSignatureURL, credits.VString(url))
}

func (r *registry) SetRelayerReturn(ctx context.Context, csReturn [32]byte, walletSig [65]byte) error {
	return r.call(ctx, mSetRelayerReturn, credits.VString(b58(csReturn)), sigVariant(walletSig))
}

func (r *registry) RotateSigner(ctx context.Context, signer common.Address, walletSig, signerSig [65]byte) error {
	return r.call(ctx, mRotateSigner, addrVariant(signer), sigVariant(walletSig), sigVariant(signerSig))
}

func (r *registry) Leave(ctx context.Context, walletSig []byte) error {
	if len(walletSig) != 0 && len(walletSig) != 65 {
		return fmt.Errorf("contracts: signature of %d bytes", len(walletSig))
	}
	text := ""
	if len(walletSig) != 0 {
		text = hexutil.Encode(walletSig)
	}
	return r.call(ctx, mLeave, credits.VString(text))
}

// word sends a method that answers one of words.
func (c *conn) word(ctx context.Context, words []string, method string, params ...*general.Variant) (string, error) {
	s, err := c.sendString(ctx, method, params...)
	if err != nil {
		return "", err
	}
	for _, w := range words {
		if s == w {
			return s, nil
		}
	}
	return "", unreadable(badAnswer("%s answered %q", method, clip(s)))
}

func (r *registry) Activate(ctx context.Context, relayerID uint64) (string, error) {
	p, err := long(relayerID)
	if err != nil {
		return "", err
	}
	return r.word(ctx, []string{"Rejected", "voting", "passed", "Active"}, mActivate, p)
}

func (r *registry) ActivateBootstrap(ctx context.Context) error {
	return r.call(ctx, mActivateBootstrap)
}

func (r *registry) UpdateStatus(ctx context.Context, relayerID uint64) (string, error) {
	p, err := long(relayerID)
	if err != nil {
		return "", err
	}
	return r.word(ctx, []string{"Active", "Inactive"}, mUpdateStatus, p)
}

func (r *registry) Post(ctx context.Context, t cert.Type, key string, sig [65]byte) error {
	if t < 0 || int(t) >= len(cert.TypeStrings) {
		return fmt.Errorf("contracts: certificate type %d", int(t))
	}
	return r.call(ctx, mPost, credits.VString(t.Name()), credits.VString(key), sigVariant(sig))
}
