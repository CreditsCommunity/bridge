// Package eip712 builds, hashes and verifies the EIP-712 messages of the USDC
// vault (spec 6.2) and of the Bind and Leave signatures (spec 4.1). The type
// strings and field order are those of contracts/evm/src/lib/VaultTypes.sol.
package eip712

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

var (
	// ErrHighS refuses the malleable twin of a signature (s > n/2).
	ErrHighS = errors.New("eip712: signature s is above half the curve order")
	// ErrBadV refuses a v other than 27 or 28.
	ErrBadV = errors.New("eip712: signature v is not 27 or 28")
	// ErrBadSignature refuses an r or s out of range, or a point that does not exist.
	ErrBadSignature = errors.New("eip712: invalid signature")
	// ErrZeroAddress refuses a signature recovering to the zero address.
	ErrZeroAddress = errors.New("eip712: signature recovers to the zero address")
)

// Domain is an EIP-712 domain. Only the present fields (a non-empty string, a
// non-nil pointer) are part of the domain type and of the separator.
type Domain struct {
	Name, Version     string
	ChainID           *big.Int
	VerifyingContract *common.Address
}

// VaultDomain is the domain of the vault messages (spec 6.2). It panics unless
// chainID is a positive uint256.
func VaultDomain(chainID *big.Int, vault common.Address) Domain {
	return Domain{Name: "CreditsUsdcVault", Version: "1", ChainID: copyChainID(chainID), VerifyingContract: &vault}
}

// BindDomain is the domain of Bind and Leave (spec 4.1), with no verifying
// contract. It panics unless chainID is a positive uint256.
func BindDomain(chainID *big.Int) Domain {
	return Domain{Name: "CreditsUsdcBridgeBind", Version: "1", ChainID: copyChainID(chainID)}
}

// A missing chain id would give signatures valid on every chain.
func copyChainID(chainID *big.Int) *big.Int {
	if chainID == nil || chainID.Sign() <= 0 || chainID.BitLen() > 256 {
		panic(fmt.Sprintf("eip712: bad chain id %v", chainID))
	}
	return new(big.Int).Set(chainID)
}

type domainField struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	word  []byte // encoded value
	value any    // JSON value
}

func (d Domain) fields() []domainField {
	var out []domainField
	if d.Name != "" {
		out = append(out, domainField{"name", "string", crypto.Keccak256([]byte(d.Name)), d.Name})
	}
	if d.Version != "" {
		out = append(out, domainField{"version", "string", crypto.Keccak256([]byte(d.Version)), d.Version})
	}
	if d.ChainID != nil {
		out = append(out, domainField{"chainId", "uint256", encode(d.ChainID), json.Number(d.ChainID.String())})
	}
	if d.VerifyingContract != nil {
		out = append(out, domainField{"verifyingContract", "address", encode(*d.VerifyingContract), jsonValue(*d.VerifyingContract)})
	}
	return out
}

// Separator is hashStruct of the domain.
func (d Domain) Separator() [32]byte {
	var names []string
	var words []byte
	for _, f := range d.fields() {
		names = append(names, f.Type+" "+f.Name)
		words = append(words, f.word...)
	}
	typeHash := crypto.Keccak256([]byte("EIP712Domain(" + strings.Join(names, ",") + ")"))
	return [32]byte(crypto.Keccak256(typeHash, words))
}

// Message is an EIP-712 struct.
type Message interface {
	// TypeString is the encodeType string.
	TypeString() string
	// EncodeData is the concatenation of the 32-byte words of the fields. It
	// panics on a nil, negative or oversized integer, which no caller may sign.
	EncodeData() []byte
}

// TypeHash is keccak256 of the type string.
func TypeHash(m Message) [32]byte {
	return [32]byte(crypto.Keccak256([]byte(m.TypeString())))
}

// HashStruct is keccak256(typeHash || encodeData).
func HashStruct(m Message) [32]byte {
	typeHash := TypeHash(m)
	return [32]byte(crypto.Keccak256(typeHash[:], m.EncodeData()))
}

// Digest is what is signed: keccak256(0x1901 || separator || hashStruct).
func Digest(d Domain, m Message) [32]byte {
	sep, hash := d.Separator(), HashStruct(m)
	return [32]byte(crypto.Keccak256([]byte{0x19, 0x01}, sep[:], hash[:]))
}

// Recover returns the signer of digest from a signature r || s || v. It accepts
// exactly what the vault accepts: v 27 or 28, low s, a non-zero signer. On any
// error the address is zero.
func Recover(digest [32]byte, sig [65]byte) (common.Address, error) {
	v := sig[64]
	if v != 27 && v != 28 {
		return common.Address{}, ErrBadV
	}
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64])
	if s.Cmp(new(big.Int).Rsh(crypto.S256().Params().N, 1)) > 0 {
		return common.Address{}, ErrHighS
	}
	if !crypto.ValidateSignatureValues(v-27, r, s, true) {
		return common.Address{}, ErrBadSignature
	}
	sig[64] = v - 27 // sig is a copy
	pub, err := crypto.SigToPub(digest[:], sig[:])
	if err != nil {
		return common.Address{}, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	return nonZero(crypto.PubkeyToAddress(*pub))
}

func nonZero(a common.Address) (common.Address, error) {
	if a == (common.Address{}) {
		return a, ErrZeroAddress
	}
	return a, nil
}

// TypedDataJSON renders d and m as the eth_signTypedData_v4 parameter, for
// signatures made outside the relayer (cold wallet). It takes the messages of
// this package only.
func TypedDataJSON(d Domain, m Message) ([]byte, error) {
	s, ok := m.(interface{ values() []any })
	if !ok {
		return nil, fmt.Errorf("eip712: no typed data for %T", m)
	}
	primary, list, _ := strings.Cut(strings.TrimSuffix(m.TypeString(), ")"), "(")
	values := s.values()
	decls := strings.Split(list, ",")
	if len(decls) != len(values) {
		return nil, fmt.Errorf("eip712: %s has %d fields and %d values", primary, len(decls), len(values))
	}
	type member struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	members := make([]member, len(decls))
	message := make(map[string]any, len(decls))
	for i, decl := range decls {
		typ, name, _ := strings.Cut(decl, " ")
		members[i] = member{name, typ}
		message[name] = jsonValue(values[i])
	}
	domain := map[string]any{}
	domainType := d.fields()
	for _, f := range domainType {
		domain[f.Name] = f.value
	}
	return json.Marshal(map[string]any{
		"types":       map[string]any{"EIP712Domain": domainType, primary: members},
		"primaryType": primary,
		"domain":      domain,
		"message":     message,
	})
}

// encode returns the words of the values; an array is the keccak256 of its
// concatenated words. The same values feed jsonValue, so the hashed message and
// the typed data cannot list different fields.
func encode(values ...any) []byte {
	var out []byte
	for _, value := range values {
		var w [32]byte
		switch v := value.(type) {
		case uint8:
			w[31] = v
		case uint64:
			new(big.Int).SetUint64(v).FillBytes(w[:])
		case *big.Int:
			// FillBytes drops the sign and panics only on overflow.
			if v == nil || v.Sign() < 0 || v.BitLen() > 256 {
				panic(fmt.Sprintf("eip712: %v is not a uint256", v))
			}
			v.FillBytes(w[:])
		case bool:
			if v {
				w[31] = 1
			}
		case common.Address:
			copy(w[12:], v[:])
		case [32]byte:
			w = v
		case []common.Address:
			var words []byte
			for _, e := range v {
				words = append(words, encode(e)...)
			}
			w = [32]byte(crypto.Keccak256(words))
		case [][32]byte:
			var words []byte
			for _, e := range v {
				words = append(words, e[:]...)
			}
			w = [32]byte(crypto.Keccak256(words))
		default:
			panic(fmt.Sprintf("eip712: unsupported field type %T", value))
		}
		out = append(out, w[:]...)
	}
	return out
}

// jsonValue renders a field: integers as decimal strings (a JavaScript number
// cannot hold a uint64), bytes as lowercase 0x hex.
func jsonValue(value any) any {
	switch v := value.(type) {
	case uint8:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case *big.Int:
		return v.String()
	case common.Address:
		return hexutil.Encode(v[:])
	case [32]byte:
		return hexutil.Encode(v[:])
	case []common.Address:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = jsonValue(e)
		}
		return out
	case [][32]byte:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = jsonValue(e)
		}
		return out
	}
	return value
}
