package cert

import (
	"encoding/binary"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// Payload limits of the contracts.
const (
	maxPayload    = 4096
	maxSetPayload = 64*131 - 1
)

// maxMintPrice is the highest maxCsPrice a relayer signs: 10^6 csUSDC per CS (spec 9.10 C-1).
const maxMintPrice = 1_000_000_000_000

// Fact is one certificate without its signatures: the canonical texts of the relay call.
type Fact struct {
	Type    Type
	Fields  []string // canonical text, after bridge
	Payload string
}

// FieldsText is the relay's fields argument.
func (f Fact) FieldsText() string { return strings.Join(f.Fields, "|") }

// PayloadHash is keccak256 of the payload.
func (f Fact) PayloadHash() [32]byte { return crypto.Keccak256Hash([]byte(f.Payload)) }

// decls are the "type name" declarations of the relayed fields.
func decls(t Type) []string {
	if t == SignerSet {
		return []string{"uint64 nonce", "bool freezeFounders"}
	}
	s := TypeStrings[t]
	return strings.Split(s[strings.IndexByte(s, '(')+1:len(s)-1], ",")[1:]
}

// Parse is the fact of a relay's texts (a peer's file, a node's answer). It accepts what the contracts'
// Cert.parse accepts: canonical text, the size limits and the payload hashes.
func Parse(t Type, fields, payload string) (Fact, error) {
	if !t.known() {
		return Fact{}, bad("type %d", int(t))
	}
	f := Fact{Type: t, Fields: strings.Split(fields, "|"), Payload: payload}
	d := decls(t)
	if len(f.Fields) != len(d) {
		return Fact{}, bad("%s: %d fields, want %d", t.Name(), len(f.Fields), len(d))
	}
	limit := maxPayload
	if t == SignerSet {
		limit = maxSetPayload
	}
	if len(payload) > limit {
		return Fact{}, bad("%s: payload of %d bytes", t.Name(), len(payload))
	}
	if !printable(payload) {
		return Fact{}, bad("%s: payload not printable ASCII", t.Name())
	}
	hashed := false
	for i, decl := range d {
		kind, name, _ := strings.Cut(decl, " ")
		v := f.Fields[i]
		// Only the FalseClaim's withdrawalId may be above 2^63-1: the vault accepts any uint64 id.
		if !canonical(kind, v, t == FalseClaim && name == "withdrawalId") {
			return Fact{}, bad("%s: %s %q", t.Name(), name, v)
		}
		if name == "payloadHash" {
			hashed = true
			if h := f.PayloadHash(); v != hexutil.Encode(h[:]) {
				return Fact{}, bad("%s: payloadHash does not match the payload", t.Name())
			}
		}
	}
	var err error
	switch {
	case t == SignerSet:
		_, err = parseMembers(payload)
	case t == Genesis:
		err = checkGenesis(f)
	case t == Decision:
		err = checkDecision(f)
	case !hashed && payload != "":
		err = bad("%s: takes no payload", t.Name())
	}
	if err != nil {
		return Fact{}, err
	}
	return f, nil
}

func printable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// canonical reports whether v is the one text of a value of the EIP-712 type kind.
func canonical(kind, v string, wide bool) bool {
	switch kind {
	case "bytes32":
		return lowerHex(v, 32)
	case "address":
		return lowerHex(v, 20)
	case "bool":
		return v == "0" || v == "1"
	}
	bits, err := strconv.Atoi(strings.TrimPrefix(kind, "uint"))
	if err != nil {
		return false
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil || v != strconv.FormatUint(n, 10) {
		return false
	}
	if bits < 64 {
		return n>>bits == 0
	}
	return wide || n <= math.MaxInt64
}

func lowerHex(v string, n int) bool {
	b, err := hexutil.Decode(v)
	return err == nil && len(b) == n && v == hexutil.Encode(b)
}

// factMessage is a cert-domain struct as an eip712.Message.
type factMessage struct {
	typeString string
	data       []byte
}

func (m factMessage) TypeString() string { return m.typeString }
func (m factMessage) EncodeData() []byte { return m.data }

// message is the struct the signers sign; bridge does not enter SignerSet.
func (f Fact) message(bridge [32]byte) eip712.Message {
	if f.Type == SignerSet {
		return f.signerSet()
	}
	d := decls(f.Type)
	if len(f.Fields) != len(d) {
		panic("cert: malformed " + f.Type.Name())
	}
	data := append([]byte(nil), bridge[:]...)
	for i, decl := range d {
		kind, _, _ := strings.Cut(decl, " ")
		var w [32]byte
		switch kind {
		case "bytes32", "address":
			b := hexutil.MustDecode(f.Fields[i])
			copy(w[32-len(b):], b)
		default:
			binary.BigEndian.PutUint64(w[24:], f.u64(i))
		}
		data = append(data, w[:]...)
	}
	return factMessage{TypeStrings[f.Type], data}
}

// u64 reads an integer or bool field.
func (f Fact) u64(i int) uint64 {
	v, err := strconv.ParseUint(f.Fields[i], 10, 64)
	if err != nil {
		panic("cert: malformed " + f.Type.Name())
	}
	return v
}

// b32 reads a bytes32 field.
func (f Fact) b32(i int) [32]byte { return [32]byte(hexutil.MustDecode(f.Fields[i])) }

// StructHash is hashStruct of the fact for the bridge (Registry's key); SignerSet is the vault's and has
// no bridge.
func (f Fact) StructHash(bridge [32]byte) [32]byte { return eip712.HashStruct(f.message(bridge)) }

// Digest is what a relayer signs: in the certificate domain of chainID, or for SignerSet in the vault's.
// It panics on a zero chain id.
func Digest(chainID uint64, f Fact, bridge [32]byte, vault common.Address) [32]byte {
	id := new(big.Int).SetUint64(chainID)
	d := eip712.VaultDomain(id, vault) // also refuses a zero chain id
	if f.Type != SignerSet {
		d = eip712.Domain{Name: "CreditsUsdcBridgeCert", Version: "1", ChainID: id}
	}
	return eip712.Digest(d, f.message(bridge))
}

// The canonical texts of the builders' values. Parse, not these, checks their ranges: a negative amount
// gives a "-" that it refuses.
func u(v uint64) string               { return strconv.FormatUint(v, 10) }
func amount(v int64) string           { return strconv.FormatInt(v, 10) }
func b32(v [32]byte) string           { return hexutil.Encode(v[:]) }
func hexAddr(v common.Address) string { return hexutil.Encode(v[:]) }

func boolean(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// assemble is a fact from its field texts and payload, checked by Parse.
func assemble(t Type, payload string, fields ...string) (Fact, error) {
	return Parse(t, strings.Join(fields, "|"), payload)
}

// NewVaultView is the vault's state at the start of hour.
func NewVaultView(hour uint64, v VaultValues) (Fact, error) {
	return assemble(VaultView, "", u(hour), amount(int64(v.UserUsdc)), u(v.NextDepositID), amount(int64(v.Cap)),
		amount(int64(v.DailyCap)), u(v.SignerNonce), boolean(v.WithdrawOnly), u(v.BlockedDepositID))
}

// ClampMaxPrice is the maxCsPrice signed in Mint for a deposit's own value, read unsigned.
func ClampMaxPrice(deposit uint64) units.Price { return units.Price(min(deposit, maxMintPrice)) }

// NewMint is a finalized deposit; maxCsPrice is the clamped one (ClampMaxPrice).
func NewMint(depositID uint64, to [32]byte, amt units.CsUSDC, maxCsPrice units.Price, evmTxHash [32]byte) (Fact, error) {
	if maxCsPrice > maxMintPrice {
		return Fact{}, bad("Mint: maxCsPrice %d not clamped", int64(maxCsPrice))
	}
	return assemble(Mint, "", u(depositID), b32(to), amount(int64(amt)), amount(int64(maxCsPrice)), b32(evmTxHash))
}

// NewBurn is a burn request of Token.
func NewBurn(id uint64, kind uint8, from [32]byte, to common.Address, amt units.CsUSDC, creditsTo [32]byte,
	fallback common.Address) (Fact, error) {
	return assemble(Burn, "", u(id), u(uint64(kind)), b32(from), hexAddr(to), amount(int64(amt)), b32(creditsTo), hexAddr(fallback))
}

// NewExchangeCredit is a credit record of Token: kind 0 buy, 1 conversion, 2 buyback slice.
func NewExchangeCredit(id uint64, kind uint8, wallet [32]byte, amt units.CsUSDC, price units.Price) (Fact, error) {
	if kind > 2 {
		return Fact{}, bad("ExchangeCredit: kind %d", kind)
	}
	return assemble(ExchangeCredit, "", u(id), u(uint64(kind)), b32(wallet), amount(int64(amt)), amount(int64(price)))
}

// NewSlashed is a slash record of Bonds.
func NewSlashed(s SlashValues) (Fact, error) {
	return assemble(Slashed, "", u(s.SlashID), b32(s.NodeWallet), hexAddr(s.Signer), u(s.SlashedAt), b32(s.Prover),
		amount(int64(s.ReserveCS)))
}

// NewRelayerFlag is a flag of a source contract. Which pairs of source and reason apply is Targets' matter:
// the certificate itself takes any (as the contracts' Cert.parse and the shared vector do).
func NewRelayerFlag(source Target, seq uint64, nodeWallet [32]byte, reason uint8, on bool, at uint64) (Fact, error) {
	return assemble(RelayerFlag, "", u(uint64(source)), u(seq), b32(nodeWallet), u(uint64(reason)), boolean(on), u(at))
}

// NewRelayerStatus is a record of Registry.
func NewRelayerStatus(s StatusValues) (Fact, error) {
	return assemble(RelayerStatus, "", u(s.Seq), u(s.RelayerID), b32(s.NodeWallet), u(uint64(s.Status)), b32(s.CsReturn),
		u(s.VoteStart), u(s.VoteEnd))
}

// NewVoteOutcome is the end of an application's vote.
func NewVoteOutcome(relayerID, voteStart uint64, passed bool, passedAt uint64) (Fact, error) {
	return assemble(VoteOutcome, "", u(relayerID), u(voteStart), boolean(passed), u(passedAt))
}

// NewMintOrder is Mint's order record, signed exactly as Mint shows it.
func NewMintOrder(depositID uint64, to [32]byte, net, fee, conversion units.CsUSDC, maxCsPrice units.Price) (Fact, error) {
	return assemble(MintOrder, "", u(depositID), b32(to), amount(int64(net)), amount(int64(fee)), amount(int64(conversion)),
		amount(int64(maxCsPrice)))
}

// NewFalseClaim is a false-claim record of Custody.
func NewFalseClaim(falseID uint64, signer common.Address, withdrawalID uint64, claimHash, prover [32]byte,
	provedAt uint64) (Fact, error) {
	return assemble(FalseClaim, "", u(falseID), hexAddr(signer), u(withdrawalID), b32(claimHash), b32(prover), u(provedAt))
}

// NewBondClear releases the bond of a former member.
func NewBondClear(nodeWallet [32]byte, exitNonce, at uint64) (Fact, error) {
	return assemble(BondClear, "", b32(nodeWallet), u(exitNonce), u(at))
}

// NewBandDay is the band of a day.
func NewBandDay(day uint64, ref, floor, ceil units.Price) (Fact, error) {
	return assemble(BandDay, "", u(day), amount(int64(ref)), amount(int64(floor)), amount(int64(ceil)))
}

// sortedDistinct returns a sorted copy of items, refusing two that compare equal.
func sortedDistinct[T any](items []T, cmp func(a, b T) int) ([]T, bool) {
	out := slices.Clone(items)
	slices.SortFunc(out, cmp)
	for i := 1; i < len(out); i++ {
		if cmp(out[i-1], out[i]) == 0 {
			return nil, false
		}
	}
	return out, true
}
