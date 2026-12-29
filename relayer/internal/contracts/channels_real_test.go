package contracts_test

// The real contracts' channel ends and snapshots (testdata, written by scripts/gen_fixtures.py) against the relayer's
// own certificate keys, record hashes (spec 7.11) and digest (spec 7.6).

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

var tenTargets = []cert.Target{cert.TargetToken, cert.TargetCustody, cert.TargetExchange, cert.TargetRegistry,
	cert.TargetAttest, cert.TargetTally, cert.TargetGov, cert.TargetBonds, cert.TargetMint, cert.TargetRewards}

// sourceChannels are the channels of the table of spec 7.11 that have a source end (`mints` has none).
var sourceChannels = []string{"mintOrders", "burns", "credits", "debits", "sets", "falseClaims", "slashes",
	"statuses", "flags.token", "flags.attest", "flags.tally", "flags.mint", "flags.rewards", "conditionsDays",
	"voteOutcomes", "participation.attest", "participation.mint", "participation.tally", "payouts",
	"decisions.token", "decisions.custody", "decisions.registry", "decisions.attest", "decisions.tally",
	"decisions.bonds", "decisions.mint", "decisions.rewards"}

type certRecords struct {
	Bridge  string `json:"bridge"`
	Records []struct {
		Type    string `json:"type"`
		Fields  string `json:"fields"`
		Payload string `json:"payload"`
	} `json:"records"`
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// lastAnswer is the answer of a getter's last line: the newest distinct one of the run.
func lastAnswer(t *testing.T, target cert.Target, getter string) string {
	t.Helper()
	path := filepath.Join("testdata", strings.ToLower(target.String()), getter+".txt")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var last string
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<24)
	for s.Scan() {
		last = s.Text()
	}
	var line struct {
		Ret string `json:"ret"`
	}
	if err := json.Unmarshal([]byte(last), &line); err != nil || s.Err() != nil {
		t.Fatalf("%s: %v %v", path, err, s.Err())
	}
	return line.Ret
}

// term is one record of a channel: the key text and recordHash.
type term struct {
	channel, key string
	hash         [32]byte
}

// terms are the channel records a certificate carries; none for a type without a channel.
func terms(t *testing.T, f cert.Fact, bridge [32]byte) []term {
	t.Helper()
	one := func(channel string) []term { return []term{{channel, f.Key(), f.StructHash(bridge)}} }
	source := func(i int) string {
		n, err := strconv.Atoi(f.Fields[i])
		if err != nil {
			t.Fatal(err)
		}
		return strings.ToLower(cert.Target(n).String())
	}
	switch f.Type {
	case cert.SignerSet:
		return one("sets")
	case cert.MintOrder:
		return one("mintOrders")
	case cert.Burn:
		return one("burns")
	case cert.ExchangeCredit:
		return one("credits")
	case cert.FalseClaim:
		return one("falseClaims")
	case cert.Slashed:
		return one("slashes")
	case cert.RelayerStatus:
		return one("statuses")
	case cert.RelayerFlag:
		return one("flags." + source(0))
	case cert.ConditionsDay:
		return one("conditionsDays")
	case cert.VoteOutcome:
		return one("voteOutcomes")
	case cert.Participation:
		return one("participation." + source(1))
	case cert.Payout:
		return one("payouts")
	case cert.Decision:
		var out []term
		for _, target := range cert.Targets(f) {
			out = append(out, one("decisions."+strings.ToLower(target.String()))...)
		}
		return out
	case cert.ExchangeDebits:
		var out []term
		for _, row := range strings.Split(f.Payload, ",") {
			out = append(out, debit(t, row))
		}
		return out
	}
	return nil
}

// debit is one debit of a range: debitId:creditId:kind:wallet:amount (csUSDC, decimal).
func debit(t *testing.T, row string) term {
	t.Helper()
	p := strings.Split(row, ":")
	if len(p) != 5 {
		t.Fatalf("debit %q", row)
	}
	var n [3]uint64
	for i, s := range p[:3] {
		v, err := strconv.ParseUint(s, 10, 63)
		if err != nil {
			t.Fatalf("debit %q: %v", row, err)
		}
		n[i] = v
	}
	amount, err := units.ParseCsUSDC(p[4])
	if err != nil {
		t.Fatalf("debit %q: %v", row, err)
	}
	wallet, err := base58.Decode(p[3])
	if err != nil || len(wallet) != 32 {
		t.Fatalf("debit %q: wallet", row)
	}
	d := contracts.DebitRecord{ID: n[0], CreditID: n[1], Kind: uint8(n[2]), Wallet: [32]byte(wallet), Amount: amount}
	return term{"debits", p[0], d.Leaf()}
}

// accumulate is acc = acc + keccak256(keccak256(channel) || keccak256(key) || recordHash) mod 2^256, over every record.
func accumulate(records map[string]map[string][32]byte) map[string]contracts.ChannelEnd {
	out := map[string]contracts.ChannelEnd{}
	for channel, byKey := range records {
		end := contracts.ChannelEnd{Channel: channel, Role: "source"}
		for key, hash := range byKey {
			x := crypto.Keccak256(crypto.Keccak256([]byte(channel)), crypto.Keccak256([]byte(key)), hash[:])
			carry := 0
			for i := 31; i >= 0; i-- {
				carry += int(end.Acc[i]) + int(x[i])
				end.Acc[i], carry = byte(carry), carry>>8
			}
			end.Counter++
		}
		out[channel] = end
	}
	return out
}

func TestChannelAccumulatorsFromArchive(t *testing.T) {
	var file certRecords
	readJSON(t, filepath.Join("testdata", "common", "records.json"), &file)
	bridge := [32]byte(common.HexToHash(file.Bridge))
	types := map[string]cert.Type{}
	for i := range cert.TypeStrings {
		types[cert.Type(i).Name()] = cert.Type(i)
	}

	records := map[string]map[string][32]byte{}
	for _, r := range file.Records {
		typ, ok := types[r.Type]
		if !ok {
			t.Fatalf("type %q", r.Type)
		}
		f, err := cert.Parse(typ, r.Fields, r.Payload)
		if err != nil {
			t.Fatalf("%s %q: %v", r.Type, r.Fields, err)
		}
		for _, x := range terms(t, f, bridge) {
			if records[x.channel] == nil {
				records[x.channel] = map[string][32]byte{}
			}
			if old, ok := records[x.channel][x.key]; ok && old != x.hash {
				t.Fatalf("%s %s: two records under one key", x.channel, x.key)
			}
			records[x.channel][x.key] = x.hash
		}
	}
	got := accumulate(records)

	sources := map[string]bool{}
	for _, target := range tenTargets {
		ends, err := contracts.ParseChannels(target, lastAnswer(t, target, "getChannels"))
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		for _, end := range ends {
			if end.Role != "source" {
				continue
			}
			sources[end.Channel] = true
			mine := got[end.Channel]
			if mine.Counter != end.Counter || mine.Acc != end.Acc {
				t.Errorf("%s %s: contract %d %x, records %d %x", target, end.Channel, end.Counter, end.Acc,
					mine.Counter, mine.Acc)
			}
		}
	}
	for _, name := range sourceChannels {
		if !sources[name] {
			t.Errorf("no source end %s", name)
		}
		delete(sources, name)
	}
	if len(sources) != 0 {
		t.Errorf("source ends outside the table: %v", sources)
	}
}

type digestFile struct {
	Digests []struct {
		Period uint64 `json:"period"`
		Vault  struct {
			UserUsdc      int64  `json:"userUsdc"`
			NextDepositID uint64 `json:"nextDepositId"`
			Cap           int64  `json:"cap"`
			DailyCap      int64  `json:"dailyCap"`
			SignerNonce   uint64 `json:"signerNonce"`
			WithdrawOnly  bool   `json:"withdrawOnly"`
			InvariantOK   bool   `json:"invariantOk"`
		} `json:"vault"`
		Words string `json:"words"`
	} `json:"digests"`
}

// The words of certs.digest_words over the same snapshots and vault values hash to the relayer's digest.
func TestDigestWordsAsTheReference(t *testing.T) {
	var file digestFile
	readJSON(t, filepath.Join("testdata", "common", "digest.json"), &file)
	if len(file.Digests) != 3 {
		t.Fatalf("%d digests", len(file.Digests))
	}
	kept := map[cert.Target][]contracts.Snapshot{}
	for _, target := range tenTargets {
		s, err := contracts.ParseSnapshots(lastAnswer(t, target, "getSnapshot"), target)
		if err != nil || len(s) == 0 {
			t.Fatalf("%s: %v (%d snapshots)", target, err, len(s))
		}
		kept[target] = s
	}
	for _, d := range file.Digests {
		snaps := map[cert.Target]contracts.Snapshot{}
		for target, list := range kept {
			for _, s := range list { // oldest first
				if s.Period <= d.Period {
					snaps[target] = s
				}
			}
		}
		v := d.Vault
		values := cert.VaultValues{UserUsdc: units.CsUSDC(v.UserUsdc), NextDepositID: v.NextDepositID,
			Cap: units.CsUSDC(v.Cap), DailyCap: units.CsUSDC(v.DailyCap), SignerNonce: v.SignerNonce,
			WithdrawOnly: v.WithdrawOnly}
		words, err := hexutil.Decode(d.Words)
		if err != nil {
			t.Fatal(err)
		}
		got := loops.DigestHash(d.Period, snaps, values, v.InvariantOK)
		if want := [32]byte(crypto.Keccak256(words)); got != want {
			t.Errorf("period %d: digest %x, reference %x (%d words)", d.Period, got, want, len(words)/32)
		}
	}
}
