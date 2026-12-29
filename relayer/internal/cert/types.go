// Package cert is the certificate catalogue (spec 5.3, 5.4): how each of the 21 certificates is written,
// keyed, hashed and counted. The built contracts (contracts/credits/src/lib/Cert.java) and the shared
// vectors are the authority. A Fact comes from a builder or from Parse, which refuse anything that is not
// canonical; the methods of a Fact panic on a Fact made any other way.
package cert

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// ErrFact is wrapped by every error of a builder or of Parse.
var ErrFact = errors.New("cert: bad certificate")

func bad(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrFact}, args...)...)
}

// Type is a certificate type; the values are the contracts' Cert.C_*.
type Type int

const (
	SignerSet Type = iota
	Genesis
	VaultView
	Mint
	Burn
	ExchangeCredit
	ExchangeDebits
	Slashed
	RelayerFlag
	RelayerStatus
	ConditionsDay
	VoteOutcome
	BootstrapConditions
	Participation
	Payees
	Payout
	Decision
	FalseClaim
	BondClear
	BandDay
	MintOrder
)

// TypeStrings are the catalogue's type strings verbatim.
var TypeStrings = [21]string{
	"SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)",
	"Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)",
	"VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)",
	"Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)",
	"Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,address fallback)",
	"ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)",
	"ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)",
	"Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,uint256 reserveCs)",
	"RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)",
	"RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,uint64 voteStart,uint64 voteEnd)",
	"ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)",
	"VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)",
	"BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)",
	"Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)",
	"Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)",
	"Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)",
	"Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,uint64 executedAt)",
	"FalseClaim(bytes32 bridge,uint64 falseId,address signer,uint64 withdrawalId,bytes32 claimHash,bytes32 prover,uint64 provedAt)",
	"BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)",
	"BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)",
	"MintOrder(bytes32 bridge,uint64 depositId,bytes32 to,uint256 net,uint256 fee,uint256 conversion,uint64 maxCsPrice)",
}

func (t Type) known() bool { return t >= 0 && int(t) < len(TypeStrings) }

// Name is the type name of the relay call.
func (t Type) Name() string {
	if !t.known() {
		return fmt.Sprintf("Type(%d)", int(t))
	}
	name, _, _ := strings.Cut(TypeStrings[t], "(")
	return name
}

// Target is a contract id: a relay target, and the source of RelayerFlag and Participation.
type Target int

const (
	TargetToken Target = iota + 1
	TargetCustody
	TargetExchange
	TargetRegistry
	TargetAttest
	TargetTally
	TargetGov
	TargetBonds
	TargetMint
	TargetRewards
)

var targetNames = [...]string{"", "Token", "Custody", "Exchange", "Registry", "Attest", "Tally", "Gov", "Bonds", "Mint", "Rewards"}

// String is the contract's name.
func (t Target) String() string {
	if t < TargetToken || t > TargetRewards {
		return fmt.Sprintf("Target(%d)", int(t))
	}
	return targetNames[t]
}

// Member is a member of a signer set.
type Member struct {
	Signer     common.Address
	NodeWallet [32]byte
	EvmWallet  common.Address
}

// GenesisValues are the fields of Genesis that are not derived from set 0 and the versions.
type GenesisValues struct {
	Token, Custody, Exchange, Attest, Tally, Gov, Bonds, Mint, Rewards [32]byte
	Vault                                                              common.Address
	Cap, DailyCap, ConservativePrice                                   units.CsUSDC
	T0                                                                 uint64
}

// VaultValues is the vault's state at an hour.
type VaultValues struct {
	UserUsdc, Cap, DailyCap                      units.CsUSDC
	NextDepositID, SignerNonce, BlockedDepositID uint64
	WithdrawOnly                                 bool
}

// Debit is one Exchange debit record.
type Debit struct {
	ID, CreditID uint64
	Kind         uint8
	Wallet       [32]byte
	Amount       units.CsUSDC
}

// Tri is a condition of BootstrapConditions.
type Tri int8

const (
	Unknown Tri = iota
	False
	True
)

// BootEntry is what a signer says about one applicant: delegations, trusted, full node, bond.
type BootEntry struct {
	RelayerID  uint64
	D, T, F, B Tri
}

// PartEntry is one wallet's participation.
type PartEntry struct {
	NodeWallet     [32]byte
	Done, Expected uint64
}

// Payee is a wallet paid by a relayer, with its delegation in whole CS.
type Payee struct {
	Wallet  [32]byte
	WholeCS int64
}

// Share is a wallet's share of the pot in parts per 10^9.
type Share struct {
	Wallet [32]byte
	Ppb    uint64
}

// SlashValues are the fields of Slashed.
type SlashValues struct {
	SlashID    uint64
	NodeWallet [32]byte
	Signer     common.Address
	SlashedAt  uint64
	Prover     [32]byte
	ReserveCS  units.CS
}

// StatusValues are the fields of RelayerStatus.
type StatusValues struct {
	Seq, RelayerID     uint64
	NodeWallet         [32]byte
	Status             uint8
	CsReturn           [32]byte
	VoteStart, VoteEnd uint64
}

// DecisionValues are the fields of an executed proposal (Gov getDecision) besides key and value.
type DecisionValues struct {
	ProposalID      uint64
	Kind            uint8
	Seq, ExecutedAt uint64
	// Targets is getDecision's list; NewDecision refuses it unless it is the one of kind and key.
	Targets []Target
}

// Signed is a certificate with signatures.
type Signed struct {
	Fact Fact
	Sigs [][65]byte
}

// maxSigs is the most signatures a relay takes.
const maxSigs = 64

// SigsText is the relay's sigs argument: 0x + 130 hex per signature, concatenated, sorted by the signer
// recovered from digest (the fact's Digest), one signature per signer. A signature that does not recover
// or more than 64 signers is an error.
func (s Signed) SigsText(digest [32]byte) (string, error) {
	type one struct {
		signer common.Address
		sig    [65]byte
	}
	all := make([]one, 0, len(s.Sigs))
	for _, sig := range s.Sigs {
		signer, err := eip712.Recover(digest, sig)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrFact, err)
		}
		all = append(all, one{signer, sig})
	}
	slices.SortStableFunc(all, func(a, b one) int { return bytes.Compare(a.signer[:], b.signer[:]) })
	all = slices.CompactFunc(all, func(a, b one) bool { return a.signer == b.signer })
	if len(all) > maxSigs {
		return "", bad("%d signatures", len(all))
	}
	var out strings.Builder
	for _, o := range all {
		out.WriteString(hexutil.Encode(o.sig[:]))
	}
	return out.String(), nil
}
