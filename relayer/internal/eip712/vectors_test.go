package eip712

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The shared vectors (schema: testvectors/README.md). They are written by the
// vault and Credits plans; this package only reads them.
type vectorFile struct {
	Format int `json:"format"`
	Domain struct {
		Name              string `json:"name"`
		Version           string `json:"version"`
		ChainID           string `json:"chainId"`
		VerifyingContract string `json:"verifyingContract"`
		Separator         string `json:"separator"`
	} `json:"domain"`
	Vectors []vector `json:"vectors"`
}

type vector struct {
	Name        string                     `json:"name"`
	PrimaryType string                     `json:"primaryType"`
	TypeString  string                     `json:"typeString"`
	TypeHash    string                     `json:"typeHash"`
	Message     map[string]json.RawMessage `json:"message"`
	StructHash  string                     `json:"structHash"`
	Digest      string                     `json:"digest"`
	Signatures  []struct {
		Signer string `json:"signer"`
		Sig    string `json:"sig"`
		Valid  bool   `json:"valid"`
	} `json:"signatures"`
}

// loadVectors reads one vector file and returns it with the domain the
// production constructors build from its parameters.
func loadVectors(t *testing.T, name string) (vectorFile, Domain) {
	t.Helper()
	raw, err := os.ReadFile("../../../testvectors/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Format != 1 || len(f.Vectors) == 0 {
		t.Fatalf("%s: format %d with %d vectors", name, f.Format, len(f.Vectors))
	}
	chainID, ok := new(big.Int).SetString(f.Domain.ChainID, 10)
	if !ok {
		t.Fatalf("%s: chainId %q", name, f.Domain.ChainID)
	}
	var d Domain
	if f.Domain.VerifyingContract != "" {
		d = VaultDomain(chainID, common.HexToAddress(f.Domain.VerifyingContract))
	} else {
		d = BindDomain(chainID)
	}
	if d.Name != f.Domain.Name || d.Version != f.Domain.Version {
		t.Fatalf("%s: domain %q %q, file has %q %q", name, d.Name, d.Version, f.Domain.Name, f.Domain.Version)
	}
	return f, d
}

// fields decodes the message of a vector, failing on a missing or unused field.
type fields struct {
	t    *testing.T
	m    map[string]json.RawMessage
	used int
}

func (f *fields) raw(name string, into any) {
	f.t.Helper()
	v, ok := f.m[name]
	if !ok {
		f.t.Fatalf("message field %q missing", name)
	}
	if err := json.Unmarshal(v, into); err != nil {
		f.t.Fatalf("message field %q: %v", name, err)
	}
	f.used++
}

func (f *fields) str(name string) (s string) { f.t.Helper(); f.raw(name, &s); return }

func (f *fields) big(name string) *big.Int {
	f.t.Helper()
	n, ok := new(big.Int).SetString(f.str(name), 10)
	if !ok {
		f.t.Fatalf("message field %q is not an integer", name)
	}
	return n
}

func (f *fields) uint(name string, bits int) uint64 {
	f.t.Helper()
	n, err := strconv.ParseUint(f.str(name), 10, bits)
	if err != nil {
		f.t.Fatalf("message field %q: %v", name, err)
	}
	return n
}

func (f *fields) u64(name string) uint64 { f.t.Helper(); return f.uint(name, 64) }

func (f *fields) boolean(name string) bool {
	f.t.Helper()
	s := f.str(name)
	if s != "true" && s != "false" {
		f.t.Fatalf("message field %q: bool %q", name, s)
	}
	return s == "true"
}

func unhex(t *testing.T, s string, n int) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil || len(b) != n || !strings.HasPrefix(s, "0x") {
		t.Fatalf("%q is not %d bytes of 0x hex", s, n)
	}
	return b
}

func (f *fields) addr(name string) common.Address {
	f.t.Helper()
	return common.BytesToAddress(unhex(f.t, f.str(name), 20))
}

func (f *fields) word(name string) [32]byte {
	f.t.Helper()
	return [32]byte(unhex(f.t, f.str(name), 32))
}

func (f *fields) addrs(name string) []common.Address {
	f.t.Helper()
	var ss []string
	f.raw(name, &ss)
	out := make([]common.Address, len(ss))
	for i, s := range ss {
		out[i] = common.BytesToAddress(unhex(f.t, s, 20))
	}
	return out
}

func (f *fields) words(name string) [][32]byte {
	f.t.Helper()
	var ss []string
	f.raw(name, &ss)
	out := make([][32]byte, len(ss))
	for i, s := range ss {
		out[i] = [32]byte(unhex(f.t, s, 32))
	}
	return out
}

func message(t *testing.T, v vector) Message {
	t.Helper()
	f := &fields{t: t, m: v.Message}
	var m Message
	switch v.PrimaryType {
	case "Claim":
		m = Claim{WithdrawalID: f.u64("withdrawalId"), Kind: uint8(f.uint("kind", 8)), To: f.addr("to"),
			Amount: f.big("amount"), CreditsTo: f.word("creditsTo"), Fallback: f.addr("fallback")}
	case "SignerSet":
		m = SignerSet{Nonce: f.u64("nonce"), Signers: f.addrs("signers"), NodeWallets: f.words("nodeWallets"),
			EvmWallets: f.addrs("evmWallets"), FoundersToAdd: f.addrs("foundersToAdd"), FreezeFounders: f.boolean("freezeFounders")}
	case "FounderRemoval":
		m = FounderRemoval{Nonce: f.u64("nonce"), Founder: f.addr("founder")}
	case "FounderRemovalCancel":
		m = FounderRemovalCancel{Nonce: f.u64("nonce"), Founder: f.addr("founder")}
	case "Whitelist":
		m = Whitelist{Nonce: f.u64("nonce"), Whitelist: f.addrs("whitelist")}
	case "Cap":
		m = Cap{Nonce: f.u64("nonce"), Cap: f.big("cap"), DailyCap: f.big("dailyCap")}
	case "Pause":
		m = Pause{Nonce: f.u64("nonce"), Deadline: f.u64("deadline")}
	case "Unpause":
		m = Unpause{Nonce: f.u64("nonce"), Unfounded: f.boolean("unfounded")}
	case "Block":
		m = Block{Nonce: f.u64("nonce")}
	case "Migration":
		m = Migration{Nonce: f.u64("nonce"), Target: f.addr("target")}
	case "GasParams":
		m = GasParams{Nonce: f.u64("nonce"), GasFee: f.big("gasFee"), GasPoolTarget: f.big("gasPoolTarget"),
			MaxRefundPerTx: f.big("maxRefundPerTx"), MaxRefundGasPrice: f.big("maxRefundGasPrice"),
			MaxRefundPerHour: f.big("maxRefundPerHour")}
	case "MinDeposit":
		m = MinDeposit{Nonce: f.u64("nonce"), Amount: f.big("amount")}
	case "Bind":
		m = Bind{NodeWallet: f.word("nodeWallet"), EvmWallet: f.addr("evmWallet"), EvmSigner: f.addr("evmSigner"),
			CsReturn: f.word("csReturn"), ChainID: f.big("chainId"), CreditsContract: f.word("creditsContract"),
			Nonce: f.u64("nonce")}
	case "Leave":
		m = Leave{NodeWallet: f.word("nodeWallet"), ChainID: f.big("chainId"),
			CreditsContract: f.word("creditsContract"), Nonce: f.u64("nonce")}
	default:
		t.Fatalf("unknown primaryType %q", v.PrimaryType)
	}
	if f.used != len(v.Message) {
		t.Fatalf("message has %d fields, %d read", len(v.Message), f.used)
	}
	return m
}

func word(t *testing.T, what string, got [32]byte, want string) {
	t.Helper()
	if got != [32]byte(unhex(t, want, 32)) {
		t.Errorf("%s = 0x%x, want %s", what, got, want)
	}
}

func TestVectors(t *testing.T) {
	seen := map[string]bool{}
	valid, highS := 0, 0
	for _, file := range []string{"eip712.json", "bind.json"} {
		f, d := loadVectors(t, file)
		word(t, file+" separator", d.Separator(), f.Domain.Separator)
		for _, v := range f.Vectors {
			t.Run(v.Name, func(t *testing.T) {
				m := message(t, v)
				seen[v.PrimaryType] = true
				if m.TypeString() != v.TypeString {
					t.Errorf("type string %q, want %q", m.TypeString(), v.TypeString)
				}
				word(t, "typeHash", TypeHash(m), v.TypeHash)
				word(t, "structHash", HashStruct(m), v.StructHash)
				word(t, "digest", Digest(d, m), v.Digest)
				if len(v.Signatures) == 0 {
					t.Fatal("no signatures")
				}
				for _, s := range v.Signatures {
					got, err := Recover(Digest(d, m), [65]byte(unhex(t, s.Sig, 65)))
					if !s.Valid {
						highS++
						if !errors.Is(err, ErrHighS) || got != (common.Address{}) {
							t.Errorf("high-s signature: %v, %v", got, err)
						}
						continue
					}
					valid++
					if err != nil || got != common.BytesToAddress(unhex(t, s.Signer, 20)) {
						t.Errorf("recovered %v, %v, want %s", got, err, s.Signer)
					}
				}
			})
		}
	}
	if len(seen) != 14 {
		t.Errorf("%d message types covered, want 14: %v", len(seen), seen)
	}
	if valid == 0 || highS == 0 {
		t.Errorf("%d valid and %d high-s signatures checked", valid, highS)
	}
}
