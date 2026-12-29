package eip712

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The field order of each struct, of its values method and of its type string
// is the same.

// Claim a withdrawal paid by the vault; Fallback is Solidity's fallbackTo.
type Claim struct {
	WithdrawalID uint64
	Kind         uint8
	To           common.Address
	Amount       *big.Int
	CreditsTo    [32]byte
	Fallback     common.Address
}

// TypeString implements Message.
func (Claim) TypeString() string {
	return "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)"
}

// EncodeData implements Message.
func (m Claim) EncodeData() []byte { return encode(m.values()...) }

func (m Claim) values() []any {
	return []any{m.WithdrawalID, m.Kind, m.To, m.Amount, m.CreditsTo, m.Fallback}
}

// SignerSet a new signer set; NodeWallets and EvmWallets are parallel to Signers.
type SignerSet struct {
	Nonce          uint64
	Signers        []common.Address
	NodeWallets    [][32]byte
	EvmWallets     []common.Address
	FoundersToAdd  []common.Address
	FreezeFounders bool
}

// TypeString implements Message.
func (SignerSet) TypeString() string {
	return "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)"
}

// EncodeData implements Message.
func (m SignerSet) EncodeData() []byte { return encode(m.values()...) }

func (m SignerSet) values() []any {
	return []any{m.Nonce, m.Signers, m.NodeWallets, m.EvmWallets, m.FoundersToAdd, m.FreezeFounders}
}

// FounderRemoval requests the removal of a founder.
type FounderRemoval struct {
	Nonce   uint64
	Founder common.Address
}

// TypeString implements Message.
func (FounderRemoval) TypeString() string {
	return "FounderRemoval(uint64 nonce,address founder)"
}

// EncodeData implements Message.
func (m FounderRemoval) EncodeData() []byte { return encode(m.values()...) }

func (m FounderRemoval) values() []any {
	return []any{m.Nonce, m.Founder}
}

// FounderRemovalCancel cancels a pending founder removal.
type FounderRemovalCancel struct {
	Nonce   uint64
	Founder common.Address
}

// TypeString implements Message.
func (FounderRemovalCancel) TypeString() string {
	return "FounderRemovalCancel(uint64 nonce,address founder)"
}

// EncodeData implements Message.
func (m FounderRemovalCancel) EncodeData() []byte { return encode(m.values()...) }

func (m FounderRemovalCancel) values() []any {
	return []any{m.Nonce, m.Founder}
}

// Whitelist sets the fallback whitelist.
type Whitelist struct {
	Nonce     uint64
	Whitelist []common.Address
}

// TypeString implements Message.
func (Whitelist) TypeString() string {
	return "Whitelist(uint64 nonce,address[] whitelist)"
}

// EncodeData implements Message.
func (m Whitelist) EncodeData() []byte { return encode(m.values()...) }

func (m Whitelist) values() []any {
	return []any{m.Nonce, m.Whitelist}
}

// Cap sets the vault caps, in USDC units.
type Cap struct {
	Nonce    uint64
	Cap      *big.Int
	DailyCap *big.Int
}

// TypeString implements Message.
func (Cap) TypeString() string {
	return "Cap(uint64 nonce,uint256 cap,uint256 dailyCap)"
}

// EncodeData implements Message.
func (m Cap) EncodeData() []byte { return encode(m.values()...) }

func (m Cap) values() []any {
	return []any{m.Nonce, m.Cap, m.DailyCap}
}

// Pause pauses the vault until Deadline at the latest.
type Pause struct {
	Nonce    uint64
	Deadline uint64
}

// TypeString implements Message.
func (Pause) TypeString() string {
	return "Pause(uint64 nonce,uint64 deadline)"
}

// EncodeData implements Message.
func (m Pause) EncodeData() []byte { return encode(m.values()...) }

func (m Pause) values() []any {
	return []any{m.Nonce, m.Deadline}
}

// Unpause lifts a pause.
type Unpause struct {
	Nonce     uint64
	Unfounded bool
}

// TypeString implements Message.
func (Unpause) TypeString() string {
	return "Unpause(uint64 nonce,bool unfounded)"
}

// EncodeData implements Message.
func (m Unpause) EncodeData() []byte { return encode(m.values()...) }

func (m Unpause) values() []any {
	return []any{m.Nonce, m.Unfounded}
}

// Block blocks the vault permanently.
type Block struct {
	Nonce uint64
}

// TypeString implements Message.
func (Block) TypeString() string {
	return "Block(uint64 nonce)"
}

// EncodeData implements Message.
func (m Block) EncodeData() []byte { return encode(m.values()...) }

func (m Block) values() []any {
	return []any{m.Nonce}
}

// Migration registers the migration target.
type Migration struct {
	Nonce  uint64
	Target common.Address
}

// TypeString implements Message.
func (Migration) TypeString() string {
	return "Migration(uint64 nonce,address target)"
}

// EncodeData implements Message.
func (m Migration) EncodeData() []byte { return encode(m.values()...) }

func (m Migration) values() []any {
	return []any{m.Nonce, m.Target}
}

// GasParams sets the gas refund parameters.
type GasParams struct {
	Nonce             uint64
	GasFee            *big.Int
	GasPoolTarget     *big.Int
	MaxRefundPerTx    *big.Int
	MaxRefundGasPrice *big.Int
	MaxRefundPerHour  *big.Int
}

// TypeString implements Message.
func (GasParams) TypeString() string {
	return "GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)"
}

// EncodeData implements Message.
func (m GasParams) EncodeData() []byte { return encode(m.values()...) }

func (m GasParams) values() []any {
	return []any{m.Nonce, m.GasFee, m.GasPoolTarget, m.MaxRefundPerTx, m.MaxRefundGasPrice, m.MaxRefundPerHour}
}

// MinDeposit sets the minimum deposit, in USDC units.
type MinDeposit struct {
	Nonce  uint64
	Amount *big.Int
}

// TypeString implements Message.
func (MinDeposit) TypeString() string {
	return "MinDeposit(uint64 nonce,uint256 amount)"
}

// EncodeData implements Message.
func (m MinDeposit) EncodeData() []byte { return encode(m.values()...) }

func (m MinDeposit) values() []any {
	return []any{m.Nonce, m.Amount}
}

// Bind ties a relayer's node wallet, Polygon wallet and signing key (BindDomain).
type Bind struct {
	NodeWallet      [32]byte
	EvmWallet       common.Address
	EvmSigner       common.Address
	CsReturn        [32]byte
	ChainID         *big.Int
	CreditsContract [32]byte
	Nonce           uint64
}

// TypeString implements Message.
func (Bind) TypeString() string {
	return "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,bytes32 creditsContract,uint64 nonce)"
}

// EncodeData implements Message.
func (m Bind) EncodeData() []byte { return encode(m.values()...) }

func (m Bind) values() []any {
	return []any{m.NodeWallet, m.EvmWallet, m.EvmSigner, m.CsReturn, m.ChainID, m.CreditsContract, m.Nonce}
}

// Leave is the Polygon wallet's request to leave (BindDomain).
type Leave struct {
	NodeWallet      [32]byte
	ChainID         *big.Int
	CreditsContract [32]byte
	Nonce           uint64
}

// TypeString implements Message.
func (Leave) TypeString() string {
	return "Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)"
}

// EncodeData implements Message.
func (m Leave) EncodeData() []byte { return encode(m.values()...) }

func (m Leave) values() []any {
	return []any{m.NodeWallet, m.ChainID, m.CreditsContract, m.Nonce}
}
