package cert

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type vectorFile struct {
	Format int `json:"format"`
	Domain struct {
		ChainID           string `json:"chainId"`
		VerifyingContract string `json:"verifyingContract"`
	} `json:"domain"`
	Keys []struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"keys"`
	Vectors []struct {
		Name, PrimaryType, TypeString, TypeHash string
		Message                                 map[string]json.RawMessage
		Fields, Payload, Key                    string
		StructHash, Digest                      string
		Signatures                              []struct {
			Key, Signer, Sig string
			Valid            bool
		}
	} `json:"vectors"`
	MintPrice struct {
		Clamp []struct{ Deposit, Signed string } `json:"clamp"`
	} `json:"mintPrice"`
}

func readVectors(t *testing.T, name string) vectorFile {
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
	return f
}

func certVectors(t *testing.T) vectorFile { return readVectors(t, "certs.json") }

// msg reads the message of one vector.
type msg struct {
	t *testing.T
	m map[string]json.RawMessage
}

func (m msg) str(name string) string {
	m.t.Helper()
	var s string
	if err := json.Unmarshal(m.m[name], &s); err != nil {
		m.t.Fatalf("message field %q: %v", name, err)
	}
	return s
}

func (m msg) u(name string) uint64 {
	m.t.Helper()
	v, err := strconv.ParseUint(m.str(name), 10, 64)
	if err != nil {
		m.t.Fatalf("message field %q: %v", name, err)
	}
	return v
}

func (m msg) amt(name string) units.CsUSDC { return units.CsUSDC(m.u(name)) }
func (m msg) b32(name string) [32]byte     { return bytes32(m.t, m.str(name)) }
func (m msg) addr(name string) common.Address {
	return common.HexToAddress(m.str(name))
}
func (m msg) bool(name string) bool { return m.str(name) == "true" }

func (m msg) list(name string) []string {
	m.t.Helper()
	var s []string
	if err := json.Unmarshal(m.m[name], &s); err != nil {
		m.t.Fatalf("message field %q: %v", name, err)
	}
	return s
}

func bytes32(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil || len(b) != 32 {
		t.Fatalf("bytes32 %q", s)
	}
	return [32]byte(b)
}

func key58(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("wallet %q", s)
	}
	return [32]byte(b)
}

// rows splits a payload into its `,`-joined rows of `:`-separated columns, in reverse order, so that the
// builders have to sort.
func rows(payload string, reverse bool) [][]string {
	var out [][]string
	for _, r := range strings.Split(payload, ",") {
		out = append(out, strings.Split(r, ":"))
	}
	if reverse {
		slices.Reverse(out)
	}
	return out
}

func num(t *testing.T, s string) uint64 {
	t.Helper()
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func members(t *testing.T, payload string) []Member {
	var out []Member
	for _, r := range rows(payload, true) {
		out = append(out, Member{common.HexToAddress(r[0]), key58(t, r[1]), common.HexToAddress(r[2])})
	}
	return out
}

// build rebuilds the fact of a certs.json vector through the typed builders.
func build(t *testing.T, name string, m msg, payload string) (Fact, error) {
	switch name {
	case "Genesis":
		set, versions, _ := strings.Cut(payload, "|")
		v := strings.Split(versions, ",")
		slices.Reverse(v)
		return NewGenesis(GenesisValues{Token: m.b32("token"), Custody: m.b32("custody"), Exchange: m.b32("exchange"),
			Attest: m.b32("attest"), Tally: m.b32("tally"), Gov: m.b32("gov"), Bonds: m.b32("bonds"), Mint: m.b32("mint"),
			Rewards: m.b32("rewards"), Vault: m.addr("vault"), Cap: m.amt("cap"), DailyCap: m.amt("dailyCap"),
			ConservativePrice: m.amt("conservativePrice"), T0: m.u("t0")}, members(t, set), v)
	case "VaultView":
		return NewVaultView(m.u("hour"), VaultValues{UserUsdc: m.amt("userUsdc"), NextDepositID: m.u("nextDepositId"),
			Cap: m.amt("cap"), DailyCap: m.amt("dailyCap"), SignerNonce: m.u("signerNonce"),
			WithdrawOnly: m.bool("withdrawOnly"), BlockedDepositID: m.u("blockedDepositId")})
	case "Mint":
		return NewMint(m.u("depositId"), m.b32("to"), m.amt("amount"), units.Price(m.u("maxCsPrice")), m.b32("evmTxHash"))
	case "Burn":
		return NewBurn(m.u("withdrawalId"), uint8(m.u("kind")), m.b32("from"), m.addr("to"), m.amt("amount"),
			m.b32("creditsTo"), m.addr("fallback"))
	case "ExchangeCredit":
		return NewExchangeCredit(m.u("creditId"), uint8(m.u("kind")), m.b32("wallet"), m.amt("amount"), units.Price(m.u("price")))
	case "ExchangeDebits":
		var ds []Debit
		for _, r := range rows(payload, true) {
			a, err := units.ParseCsUSDC(r[4])
			if err != nil {
				t.Fatal(err)
			}
			ds = append(ds, Debit{ID: num(t, r[0]), CreditID: num(t, r[1]), Kind: uint8(num(t, r[2])), Wallet: key58(t, r[3]), Amount: a})
		}
		return NewExchangeDebits(m.u("fromId"), m.u("toId"), ds)
	case "Slashed":
		return NewSlashed(SlashValues{SlashID: m.u("slashId"), NodeWallet: m.b32("nodeWallet"), Signer: m.addr("signer"),
			SlashedAt: m.u("slashedAt"), Prover: m.b32("prover"), ReserveCS: units.CS(m.u("reserveCs"))})
	case "RelayerFlag":
		return NewRelayerFlag(Target(m.u("source")), m.u("seq"), m.b32("nodeWallet"), uint8(m.u("reason")), m.bool("on"), m.u("at"))
	case "RelayerStatus":
		return NewRelayerStatus(StatusValues{Seq: m.u("seq"), RelayerID: m.u("relayerId"), NodeWallet: m.b32("nodeWallet"),
			Status: uint8(m.u("status")), CsReturn: m.b32("csReturn"), VoteStart: m.u("voteStart"), VoteEnd: m.u("voteEnd")})
	case "ConditionsDay":
		var ids []uint64
		for _, r := range rows(payload, true) {
			ids = append(ids, num(t, r[0]))
		}
		return NewConditionsDay(m.u("day"), ids)
	case "VoteOutcome":
		return NewVoteOutcome(m.u("relayerId"), m.u("voteStart"), m.bool("passed"), m.u("passedAt"))
	case "BootstrapConditions":
		var es []BootEntry
		for _, r := range rows(payload, true) {
			tri := func(i int) Tri { return map[byte]Tri{'u': Unknown, '0': False, '1': True}[r[1][i]] }
			es = append(es, BootEntry{RelayerID: num(t, r[0]), D: tri(0), T: tri(1), F: tri(2), B: tri(3)})
		}
		return NewBootstrapConditions(m.u("day"), es)
	case "Participation":
		var es []PartEntry
		for _, r := range rows(payload, false) { // the source's order is kept
			es = append(es, PartEntry{NodeWallet: key58(t, r[0]), Done: num(t, r[1]), Expected: num(t, r[2])})
		}
		return NewParticipation(m.u("epoch"), Target(m.u("source")), es)
	case "Payees":
		var ps []Payee
		for _, r := range rows(payload, true) {
			ps = append(ps, Payee{Wallet: key58(t, r[0]), WholeCS: int64(num(t, r[1]))})
		}
		return NewPayees(m.u("epoch"), m.b32("nodeWallet"), ps)
	case "Payout":
		var ss []Share
		for _, r := range rows(payload, true) {
			ss = append(ss, Share{Wallet: key58(t, r[0]), Ppb: num(t, r[1])})
		}
		return NewPayout(m.u("epoch"), uint32(m.u("part")), ss)
	case "Decision":
		k, v, _ := strings.Cut(payload, "|")
		return NewDecision(DecisionValues{ProposalID: m.u("proposalId"), Kind: uint8(m.u("kind")), Seq: m.u("seq"),
			ExecutedAt: m.u("executedAt"), Targets: []Target{TargetToken, TargetMint}}, k, v)
	case "FalseClaim":
		return NewFalseClaim(m.u("falseId"), m.addr("signer"), m.u("withdrawalId"), m.b32("claimHash"), m.b32("prover"), m.u("provedAt"))
	case "BondClear":
		return NewBondClear(m.b32("nodeWallet"), m.u("exitNonce"), m.u("at"))
	case "BandDay":
		return NewBandDay(m.u("day"), units.Price(m.u("ref")), units.Price(m.u("floor")), units.Price(m.u("ceil")))
	case "MintOrder":
		return NewMintOrder(m.u("depositId"), m.b32("to"), m.amt("net"), m.amt("fee"), m.amt("conversion"), units.Price(m.u("maxCsPrice")))
	}
	return Fact{}, fmt.Errorf("no builder for %s", name)
}

func TestCertVectors(t *testing.T) {
	f := certVectors(t)
	if len(f.Vectors) != 20 {
		t.Fatalf("%d vectors", len(f.Vectors))
	}
	chain := num(t, f.Domain.ChainID)
	keys := map[string]common.Address{}
	for _, k := range f.Keys {
		keys[k.Name] = common.HexToAddress(k.Address)
	}
	seen := map[string]bool{}
	for _, v := range f.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			m := msg{t, v.Message}
			fact, err := build(t, v.PrimaryType, m, v.Payload)
			if err != nil {
				t.Fatal(err)
			}
			seen[v.PrimaryType] = true
			if fact.Type.Name() != v.PrimaryType {
				t.Fatalf("type %s", fact.Type.Name())
			}
			bridge := m.b32("bridge")
			if got := TypeStrings[fact.Type]; got != v.TypeString {
				t.Errorf("type string %q", got)
			}
			if got := hex32(crypto.Keccak256Hash([]byte(TypeStrings[fact.Type]))); got != v.TypeHash {
				t.Errorf("typeHash %s", got)
			}
			if got := fact.FieldsText(); got != v.Fields {
				t.Errorf("fields %q, want %q", got, v.Fields)
			}
			if fact.Payload != v.Payload {
				t.Errorf("payload %q, want %q", fact.Payload, v.Payload)
			}
			if _, ok := v.Message["payloadHash"]; ok {
				if got := hex32(fact.PayloadHash()); got != m.str("payloadHash") {
					t.Errorf("payloadHash %s", got)
				}
			}
			if got := fact.Key(); got != v.Key {
				t.Errorf("key %q, want %q", got, v.Key)
			}
			if got := hex32(fact.StructHash(bridge)); got != v.StructHash {
				t.Errorf("structHash %s, want %s", got, v.StructHash)
			}
			digest := Digest(chain, fact, bridge, common.Address{})
			if got := hex32(digest); got != v.Digest {
				t.Errorf("digest %s, want %s", got, v.Digest)
			}
			parsed, err := Parse(fact.Type, v.Fields, v.Payload)
			if err != nil || parsed.StructHash(bridge) != fact.StructHash(bridge) {
				t.Errorf("parse: %v", err)
			}
			for _, s := range v.Signatures {
				got, err := eip712.Recover(digest, [65]byte(common.FromHex(s.Sig)))
				if ok := err == nil && got == keys[s.Key]; ok != s.Valid {
					t.Errorf("signature of %s: %s %v", s.Key, got, err)
				}
			}
		})
	}
	if len(seen) != 20 || seen["SignerSet"] {
		t.Errorf("vectors cover %d types", len(seen))
	}
}

func hex32(h [32]byte) string { return "0x" + hex.EncodeToString(h[:]) }

// Of the signerset-* vectors, the vault-only shapes (founders to add, no member) are never relayed to a copy
// (Credits plan Decision 6): NewSignerSet builds the relayed shape only.
func TestSignerSetUsesVaultDomain(t *testing.T) {
	f := readVectors(t, "eip712.json")
	chain := num(t, f.Domain.ChainID)
	vault := common.HexToAddress(f.Domain.VerifyingContract)
	relayed := 0
	for _, v := range f.Vectors {
		if !strings.HasPrefix(v.Name, "signerset-") {
			continue
		}
		m := msg{t, v.Message}
		signers, nodes, evms := m.list("signers"), m.list("nodeWallets"), m.list("evmWallets")
		var ms []Member
		for i := range signers {
			ms = append(ms, Member{common.HexToAddress(signers[i]), bytes32(t, nodes[i]), common.HexToAddress(evms[i])})
		}
		slices.Reverse(ms)
		fact, err := NewSignerSet(m.u("nonce"), ms, m.bool("freezeFounders"))
		if len(m.list("foundersToAdd")) > 0 || len(ms) < 2 {
			if len(ms) < 2 && err == nil {
				t.Errorf("%s: an empty set was built", v.Name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		relayed++
		if got := hex32(fact.StructHash([32]byte{9})); got != v.StructHash {
			t.Errorf("%s: structHash %s", v.Name, got)
		}
		digest := Digest(chain, fact, [32]byte{9}, vault)
		if got := hex32(digest); got != v.Digest {
			t.Errorf("%s: digest %s, want %s", v.Name, got, v.Digest)
		}
		for _, s := range v.Signatures {
			got, err := eip712.Recover(digest, [65]byte(common.FromHex(s.Sig)))
			if ok := err == nil && got == common.HexToAddress(s.Signer); ok != s.Valid {
				t.Errorf("%s: signature of %s: %s %v", v.Name, s.Key, got, err)
			}
		}
	}
	if relayed == 0 {
		t.Fatal("no relayed signer set vector")
	}
}
