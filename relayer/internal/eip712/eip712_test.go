package eip712

import (
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/signer/core/apitypes"
)

// The type strings of spec 6.2 and 4.1, and of VaultTypes.sol.
var specTypeStrings = []struct {
	m    Message
	want string
}{
	{Claim{}, "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)"},
	{SignerSet{}, "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)"},
	{FounderRemoval{}, "FounderRemoval(uint64 nonce,address founder)"},
	{FounderRemovalCancel{}, "FounderRemovalCancel(uint64 nonce,address founder)"},
	{Whitelist{}, "Whitelist(uint64 nonce,address[] whitelist)"},
	{Cap{}, "Cap(uint64 nonce,uint256 cap,uint256 dailyCap)"},
	{Pause{}, "Pause(uint64 nonce,uint64 deadline)"},
	{Unpause{}, "Unpause(uint64 nonce,bool unfounded)"},
	{Block{}, "Block(uint64 nonce)"},
	{Migration{}, "Migration(uint64 nonce,address target)"},
	{GasParams{}, "GasParams(uint64 nonce,uint256 gasFee,uint256 gasPoolTarget,uint256 maxRefundPerTx,uint256 maxRefundGasPrice,uint256 maxRefundPerHour)"},
	{MinDeposit{}, "MinDeposit(uint64 nonce,uint256 amount)"},
	{Bind{}, "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,bytes32 creditsContract,uint64 nonce)"},
	{Leave{}, "Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)"},
}

func TestTypeStrings(t *testing.T) {
	for _, c := range specTypeStrings {
		name, _, _ := strings.Cut(c.want, "(")
		t.Run(name, func(t *testing.T) {
			if got := c.m.TypeString(); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if TypeHash(c.m) != [32]byte(crypto.Keccak256([]byte(c.want))) {
				t.Error("type hash is not keccak256 of the type string")
			}
		})
	}
}

func TestTypeStringsExact(t *testing.T) {
	for _, c := range []struct {
		m    Message
		want string
	}{
		{Claim{}, "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)"},
		{SignerSet{}, "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)"},
		{Bind{}, "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,bytes32 creditsContract,uint64 nonce)"},
	} {
		if got := c.m.TypeString(); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// signature returns a low-s signature of a fixed digest by a fixed test key.
func signature(t *testing.T) (digest [32]byte, sig [65]byte, signer common.Address) {
	t.Helper()
	key, err := crypto.ToECDSA(crypto.Keccak256([]byte("relayer eip712 test key")))
	if err != nil {
		t.Fatal(err)
	}
	digest = Digest(BindDomain(big.NewInt(80002)), Leave{ChainID: big.NewInt(80002)})
	raw, err := crypto.Sign(digest[:], key)
	if err != nil {
		t.Fatal(err)
	}
	copy(sig[:], raw)
	sig[64] += 27
	return digest, sig, crypto.PubkeyToAddress(key.PublicKey)
}

func withS(sig [65]byte, s *big.Int) [65]byte {
	s.FillBytes(sig[32:64])
	return sig
}

func refused(t *testing.T, digest [32]byte, sig [65]byte, want error) {
	t.Helper()
	got, err := Recover(digest, sig)
	if !errors.Is(err, want) || got != (common.Address{}) {
		t.Errorf("Recover = %v, %v, want the zero address and %v", got, err, want)
	}
}

func TestRecover(t *testing.T) {
	digest, sig, signer := signature(t)
	if got, err := Recover(digest, sig); err != nil || got != signer {
		t.Fatalf("Recover = %v, %v, want %v", got, err, signer)
	}
}

func TestRecoverRejectsHighS(t *testing.T) {
	digest, sig, _ := signature(t)
	n := crypto.S256().Params().N
	half := new(big.Int).Rsh(n, 1)
	// The malleable twin: same key, s' = n - s, v flipped.
	twin := withS(sig, new(big.Int).Sub(n, new(big.Int).SetBytes(sig[32:64])))
	twin[64] = 55 - twin[64]
	refused(t, digest, twin, ErrHighS)
	refused(t, digest, withS(sig, new(big.Int).Add(half, big.NewInt(1))), ErrHighS)
	// s = n/2 is still low: whatever it recovers to, it is not refused as high.
	if _, err := Recover(digest, withS(sig, half)); errors.Is(err, ErrHighS) {
		t.Error("s = n/2 refused as high")
	}
}

func TestRecoverRejectsBadV(t *testing.T) {
	digest, sig, _ := signature(t)
	for _, v := range []byte{0, 1, 2, 26, 29, 37, 255} {
		bad := sig
		bad[64] = v
		refused(t, digest, bad, ErrBadV)
	}
}

func TestRecoverRejectsBadRAndS(t *testing.T) {
	digest, sig, _ := signature(t)
	refused(t, digest, withS(sig, new(big.Int)), ErrBadSignature)
	for _, r := range []*big.Int{new(big.Int), crypto.S256().Params().N} {
		bad := sig
		r.FillBytes(bad[:32])
		refused(t, digest, bad, ErrBadSignature)
	}
}

func TestZeroSignerRefused(t *testing.T) {
	if _, err := nonZero(common.Address{}); !errors.Is(err, ErrZeroAddress) {
		t.Errorf("zero address: %v", err)
	}
	a := common.Address{19: 1}
	if got, err := nonZero(a); err != nil || got != a {
		t.Errorf("nonZero = %v, %v", got, err)
	}
}

func mustPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", name)
		}
	}()
	f()
}

// An amount that does not fit a uint256 must never be signed as another number.
func TestBadIntegersPanic(t *testing.T) {
	over := new(big.Int).Lsh(big.NewInt(1), 256)
	for name, v := range map[string]*big.Int{"nil": nil, "negative": big.NewInt(-1), "2^256": over} {
		mustPanic(t, name, func() { HashStruct(MinDeposit{Nonce: 1, Amount: v}) })
	}
	HashStruct(MinDeposit{Amount: new(big.Int).Sub(over, big.NewInt(1))})
	for name, v := range map[string]*big.Int{"nil": nil, "zero": new(big.Int), "negative": big.NewInt(-1), "2^256": over} {
		mustPanic(t, "vault chain id "+name, func() { VaultDomain(v, common.Address{19: 1}) })
		mustPanic(t, "bind chain id "+name, func() { BindDomain(v) })
	}
}

func TestDomainCopiesItsArguments(t *testing.T) {
	chainID, vault := big.NewInt(80002), common.Address{19: 1}
	d := VaultDomain(chainID, vault)
	before := d.Separator()
	chainID.SetInt64(1)
	vault[0] = 1
	if d.Separator() != before {
		t.Error("separator changed with the caller's variables")
	}
}

// TypedDataJSON is what a cold wallet signs (eth_signTypedData_v4): an
// independent EIP-712 implementation must reach the same digest from it.
func TestTypedDataJSONMatchesDigest(t *testing.T) {
	for _, file := range []string{"eip712.json", "bind.json"} {
		f, d := loadVectors(t, file)
		for _, v := range f.Vectors {
			t.Run(v.Name, func(t *testing.T) {
				raw, err := TypedDataJSON(d, message(t, v))
				if err != nil {
					t.Fatal(err)
				}
				var td apitypes.TypedData
				if err := json.Unmarshal(raw, &td); err != nil {
					t.Fatalf("%v in %s", err, raw)
				}
				got, _, err := apitypes.TypedDataAndHash(td)
				if err != nil {
					t.Fatalf("%v in %s", err, raw)
				}
				word(t, "digest", [32]byte(got), v.Digest)
				if td.PrimaryType != v.PrimaryType {
					t.Errorf("primaryType %q", td.PrimaryType)
				}
			})
		}
	}
}

type foreign struct{}

func (foreign) TypeString() string { return "Foreign()" }
func (foreign) EncodeData() []byte { return nil }

func TestTypedDataJSONRefusesUnknownMessage(t *testing.T) {
	if _, err := TypedDataJSON(BindDomain(big.NewInt(1)), foreign{}); err == nil {
		t.Error("no error")
	}
}
