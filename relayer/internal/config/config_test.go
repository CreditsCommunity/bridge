package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"
)

func key(b byte) string {
	var k [32]byte
	k[31] = b
	return base58.Encode(k[:])
}

const wallet = "0x1111111111111111111111111111111111111111"

// minimal holds only what has no default.
func minimal() string {
	return `
[credits]
node_api = "127.0.0.1:9090"
node_key_file = "/var/lib/relayer/keys/node.key"

[contracts]
registry = "` + key(1) + `"
bonds = "` + key(2) + `"

[polygon]
chain_id = 80002
rpc = ["https://a.example", "https://b.example"]
signer_key_file = "/var/lib/relayer/keys/signer.key"
submitter_key_file = "/var/lib/relayer/keys/submitter.key"
polygon_wallet = "` + wallet + `"

[keys]
dir = "/var/lib/relayer/keys"
node_data_dir = "/var/lib/node"

[publish]
dir = "/var/lib/relayer/public"

[store]
path = "/var/lib/relayer/store.db"
`
}

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func base(t *testing.T) Config {
	t.Helper()
	c, err := Load(write(t, minimal()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadDefaults(t *testing.T) {
	c := base(t)
	if c.Credits.MaxFeeCS != "0.1" || c.Credits.Confirmations != 10 || c.Credits.MinBalanceCS != "20" {
		t.Errorf("credits defaults: %+v", c.Credits)
	}
	if c.Polygon.LogWindow != 5000 || c.Polygon.MinSubmitterPOL != "2" {
		t.Errorf("polygon defaults: %+v", c.Polygon)
	}
	if !c.Polygon.ClaimPayments {
		t.Errorf("claim payments are off by default")
	}
	if !c.Polygon.QueuePayments || c.Polygon.QueueMinUSDC != "0.1" {
		t.Errorf("queue defaults: %+v", c.Polygon)
	}
	d := func(v time.Duration) Duration { return Duration{v} }
	want := RelayerCfg{
		CycleInterval: d(2 * time.Second), FullNodeMinAge: 1000000,
		SubmitDelayMax: d(60 * time.Second), UpdateDelayMax: d(120 * time.Second), PostAfter: d(2 * time.Minute),
		RelayLagAlarm: d(time.Hour), RelayLagPause: d(24 * time.Hour),
		CopyLagAlarm: d(time.Hour), CopyLagPause: d(24 * time.Hour),
		ChannelLagAlarm: 64, TimedReadsPerDay: 500, DecisionAgeAlarm: d(240 * time.Hour),
	}
	if !reflect.DeepEqual(c.Relayer, want) {
		t.Errorf("relayer defaults:\n got %+v\nwant %+v", c.Relayer, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("base config: %v", err)
	}
}

func TestLoadOverridesAndRefuses(t *testing.T) {
	c, err := Load(write(t, minimal()+"\n[relayer]\npost_after = \"3m\"\nfull_node_min_age = 50\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Relayer.PostAfter.Duration != 3*time.Minute || c.Relayer.FullNodeMinAge != 50 || c.Relayer.CycleInterval.Duration != 2*time.Second {
		t.Errorf("override: %+v", c.Relayer)
	}
	for name, extra := range map[string]string{
		"unknown key":           "\n[relayer]\npost_aftr = \"3m\"\n",
		"duration without unit": "\n[relayer]\npost_after = 120\n",
		"bad duration":          "\n[relayer]\npost_after = \"soon\"\n",
		"bad syntax":            "\n[relayer\n",
	} {
		if _, err := Load(write(t, minimal()+extra)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "absent.toml")); err == nil {
		t.Error("absent file: accepted")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		want string // substring of the error
		mut  func(*Config)
	}{
		{"one rpc", "polygon.rpc", func(c *Config) { c.Polygon.RPC = c.Polygon.RPC[:1] }},
		{"duplicate rpcs", "polygon.rpc", func(c *Config) { c.Polygon.RPC = []string{"https://a.example", "https://a.example"} }},
		{"duplicate rpcs, other spelling", "polygon.rpc", func(c *Config) { c.Polygon.RPC = []string{"https://a.example", "HTTPS://A.example/"} }},
		{"rpc not a url", "polygon.rpc", func(c *Config) { c.Polygon.RPC[1] = "b.example" }},
		{"max fee", "max_fee_cs", func(c *Config) { c.Credits.MaxFeeCS = "0.029" }},
		{"max fee encoding below the floor", "max_fee_cs", func(c *Config) { c.Credits.MaxFeeCS = "0.03" }},
		{"max fee not a decimal", "max_fee_cs", func(c *Config) { c.Credits.MaxFeeCS = "1e3" }},
		{"confirmations", "confirmations", func(c *Config) { c.Credits.Confirmations = 9 }},
		{"min balance", "min_balance_cs", func(c *Config) { c.Credits.MinBalanceCS = "-1" }},
		{"min pol", "min_submitter_pol", func(c *Config) { c.Polygon.MinSubmitterPOL = "0.1234567890123456789" }},
		{"queue minimum", "queue_min_usdc", func(c *Config) { c.Polygon.QueueMinUSDC = "0,1" }},
		{"same key files", "submitter_key_file", func(c *Config) { c.Polygon.SubmitterKeyFile = c.Polygon.SignerKeyFile }},
		{"same key files, other spelling", "submitter_key_file", func(c *Config) { c.Polygon.SubmitterKeyFile = "/var/lib/relayer/keys/./signer.key" }},
		{"bad contract key", "contracts.registry", func(c *Config) { c.Contracts.Registry = "0OIl" }},
		{"short contract key", "contracts.token", func(c *Config) { c.Contracts.Token = "abc" }},
		{"no registry", "contracts.registry", func(c *Config) { c.Contracts.Registry = "" }},
		{"no bonds", "contracts.bonds", func(c *Config) { c.Contracts.Bonds = "" }},
		{"second wave without registry", "contracts.registry", func(c *Config) { c.Contracts.Token = key(3); c.Contracts.Registry = "" }},
		{"one second-wave contract", "second wave", func(c *Config) { c.Contracts.Token = key(3) }},
		{"second wave but one", "contracts.gov", func(c *Config) { secondWave(c); c.Contracts.Gov = "" }},
		{"second wave but the first", "contracts.token", func(c *Config) { secondWave(c); c.Contracts.Token = "" }},
		{"submit delay", "submit_delay_max", func(c *Config) { c.Relayer.SubmitDelayMax.Duration = 61 * time.Second }},
		{"negative submit delay", "submit_delay_max", func(c *Config) { c.Relayer.SubmitDelayMax.Duration = -time.Second }},
		{"update delay", "update_delay_max", func(c *Config) { c.Relayer.UpdateDelayMax.Duration = 121 * time.Second }},
		{"post after", "post_after", func(c *Config) { c.Relayer.PostAfter.Duration = 0 }},
		{"copy lag order", "copy_lag_pause", func(c *Config) { c.Relayer.CopyLagPause.Duration = time.Minute }},
		{"relay lag order", "relay_lag_pause", func(c *Config) { c.Relayer.RelayLagPause.Duration = time.Minute }},
		{"cycle interval", "cycle_interval", func(c *Config) { c.Relayer.CycleInterval.Duration = 0 }},
		{"timed reads", "timed_reads_per_day", func(c *Config) { c.Relayer.TimedReadsPerDay = 49 }},
		{"decision age", "decision_age_alarm", func(c *Config) { c.Relayer.DecisionAgeAlarm.Duration = 14 * 24 * time.Hour }},
		{"keys dir empty", "keys.dir", func(c *Config) { c.Keys.Dir = "" }},
		{"keys dir relative", "keys.dir", func(c *Config) { c.Keys.Dir = "keys" }},
		{"node data dir empty", "node_data_dir", func(c *Config) { c.Keys.NodeDataDir = "" }},
		{"node key outside", "node_key_file", func(c *Config) { c.Credits.NodeKeyFile = "/var/lib/node/NodePrivate.txt" }},
		{"signer key outside", "signer_key_file", func(c *Config) { c.Polygon.SignerKeyFile = "/var/lib/relayer/keys/../signer.key" }},
		{"submitter key in sibling", "submitter_key_file", func(c *Config) { c.Polygon.SubmitterKeyFile = "/var/lib/relayer/keys2/s.key" }},
		{"keys dir inside node data", "keys.dir", func(c *Config) { c.Keys.NodeDataDir = "/var/lib/relayer" }},
		{"keys dir is node data", "keys.dir", func(c *Config) { c.Keys.NodeDataDir = c.Keys.Dir }},
		{"keys published", "publish.dir", func(c *Config) { c.Publish.Dir = "/var/lib/relayer" }},
		{"claim page in keys", "claim_page_dir", func(c *Config) { c.Publish.ClaimPageDir = c.Keys.Dir + "/page" }},
		{"insecure same user", "insecure_same_user", func(c *Config) { c.Keys.InsecureSameUser = true }},
		{"chain id", "chain_id", func(c *Config) { c.Polygon.ChainID = 0 }},
		{"log window", "log_window", func(c *Config) { c.Polygon.LogWindow = 0 }},
		{"vault", "polygon.vault", func(c *Config) { c.Polygon.Vault = "0x12" }},
		{"deploy block", "polygon.vault_deploy_block", func(c *Config) {
			c.Polygon.Vault = "0x2222222222222222222222222222222222222222"
		}},
		{"wallet", "polygon_wallet", func(c *Config) { c.Polygon.PolygonWallet = "" }},
		{"zero wallet", "polygon_wallet", func(c *Config) { c.Polygon.PolygonWallet = "0x0000000000000000000000000000000000000000" }},
		{"node api", "node_api", func(c *Config) { c.Credits.NodeAPI = "127.0.0.1" }},
		{"publish dir", "publish.dir", func(c *Config) { c.Publish.Dir = "" }},
		{"tls half", "tls_", func(c *Config) { c.Publish.TLSCert = "/c.pem" }},
		{"public url", "public_url", func(c *Config) { c.Publish.PublicURL = "example.org" }},
		{"store path", "store.path", func(c *Config) { c.Store.Path = "" }},
		{"full node age", "full_node_min_age", func(c *Config) { c.Relayer.FullNodeMinAge = 0 }},
		{"channel lag", "channel_lag_alarm", func(c *Config) { c.Relayer.ChannelLagAlarm = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base(t)
			tc.mut(&c)
			err := c.Validate()
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	c := base(t)
	c.Keys.InsecureSameUser = true
	c.Polygon.ChainID = 31337
	c.Polygon.Vault = "0x2222222222222222222222222222222222222222"
	c.Credits.MaxFeeCS = "0.03003"
	c.Relayer.TimedReadsPerDay = 50
	c.Relayer.SubmitDelayMax.Duration = 0
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func secondWave(c *Config) {
	v := reflect.ValueOf(&c.Contracts).Elem()
	for i := 2; i < v.NumField(); i++ {
		v.Field(i).SetString(key(byte(i + 1)))
	}
	sum := strings.Repeat("a", 64)
	c.Replay = ReplayCfg{ExecutorJar: "/opt/executor/contract-executor.jar", JDK: "/opt/jdk-11", Port: 9180,
		Classes: map[string]string{"token": sum, "mint": sum, "custody": sum, "exchange": sum}}
}

// The first wave alone is valid (TestLoadDefaults), and so are all ten.
func TestValidateAcceptsSecondWave(t *testing.T) {
	c := base(t)
	secondWave(&c)
	if err := c.Validate(); err != nil || !c.Contracts.Linked() {
		t.Fatalf("all ten: %v", err)
	}
}

// RPC URLs may carry an API key: errors must not repeat them.
func TestValidateDoesNotEchoRPC(t *testing.T) {
	c := base(t)
	c.Polygon.RPC = []string{"https://a.example/v2/SECRET", "https://a.example/v2/SECRET"}
	err := c.Validate()
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("got %v", err)
	}
}

func TestValidateSigner(t *testing.T) {
	c := base(t)
	if err := c.ValidateSigner(common.HexToAddress(wallet)); err == nil {
		t.Fatal("polygon_wallet equal to the signer: accepted")
	}
	if err := c.ValidateSigner(common.HexToAddress("0x2222222222222222222222222222222222222222")); err != nil {
		t.Fatal(err)
	}
}

func TestProofDepth(t *testing.T) {
	for conf, want := range map[int64]int64{10: 100, 12: 120} {
		c := Config{Credits: CreditsCfg{Confirmations: conf}}
		if got := c.ProofDepth(); got != want {
			t.Errorf("confirmations %d: %d, want %d", conf, got, want)
		}
	}
}

func TestLinked(t *testing.T) {
	if (ContractsCfg{Registry: key(1), Custody: key(2)}).Linked() {
		t.Error("registry and custody only: linked")
	}
	all := ContractsCfg{}
	v := reflect.ValueOf(&all).Elem()
	for i := 0; i < v.NumField(); i++ {
		v.Field(i).SetString(key(byte(i + 1)))
	}
	if v.NumField() != 10 || !all.Linked() {
		t.Error("all ten: not linked")
	}
	for i := 0; i < v.NumField(); i++ {
		c := all
		reflect.ValueOf(&c).Elem().Field(i).SetString("")
		if c.Linked() {
			t.Errorf("without %s: linked", v.Type().Field(i).Name)
		}
	}
}

func TestExample(t *testing.T) {
	const path = "../../config.example.toml"
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	meta, err := toml.DecodeFile(path, &raw)
	if err != nil {
		t.Fatal(err)
	}
	ct := reflect.TypeOf(c)
	for i := 0; i < ct.NumField(); i++ {
		section := ct.Field(i).Tag.Get("toml")
		st := ct.Field(i).Type
		for j := 0; j < st.NumField(); j++ {
			if k := st.Field(j).Tag.Get("toml"); !meta.IsDefined(section, k) {
				t.Errorf("config.example.toml misses %s.%s", section, k)
			}
		}
	}
	if c.Polygon.ChainID != 80002 {
		t.Errorf("chain_id %d", c.Polygon.ChainID)
	}
	d := base(t)
	d.Relayer.Founders = []string{} // the template names none
	if !reflect.DeepEqual(c.Relayer, d.Relayer) {
		t.Errorf("example [relayer] differs from the defaults: %+v", c.Relayer)
	}
	// Valid once the operator fills in the three values that have no default.
	c.Contracts.Registry, c.Contracts.Bonds, c.Polygon.PolygonWallet = key(1), key(2), wallet
	if err := c.Validate(); err != nil {
		t.Errorf("example with addresses filled in: %v", err)
	}
}

func TestInFlightAndTurnDefaultsAndBounds(t *testing.T) {
	c := defaults()
	if c.Credits.MaxInFlight != 8 || c.Credits.SubmitTurn.Duration != 15*time.Second {
		t.Fatalf("%+v", c.Credits)
	}
	for _, x := range []struct {
		n    int
		turn time.Duration
		ok   bool
	}{{1, 0, true}, {32, time.Minute, true}, {0, time.Second, false}, {33, time.Second, false},
		{8, -time.Second, false}, {8, time.Minute + time.Second, false}} {
		c := defaults()
		c.Credits.MaxInFlight, c.Credits.SubmitTurn.Duration = x.n, x.turn
		msg := fmt.Sprint(c.Validate())
		bad := strings.Contains(msg, "max_in_flight") || strings.Contains(msg, "submit_turn")
		if bad == x.ok {
			t.Errorf("%d %s: %s", x.n, x.turn, msg)
		}
	}
}

// The founders' list: at least three, keys, no doubles; and the own node wallet is one of them, unless it is empty.
func TestFoundersList(t *testing.T) {
	key := func(b byte) string { return base58.Encode(bytes.Repeat([]byte{b}, 32)) }
	for name, list := range map[string][]string{
		"two":  {key(1), key(2)},
		"nine": {key(1), key(2), key(3), key(4), key(5), key(6), key(7), key(8), key(9)}, "double": {key(1), key(2), key(1)}, "not a key": {key(1), key(2), "abc"},
	} {
		c := Config{Relayer: RelayerCfg{Founders: list}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "relayer.founders") {
			t.Fatal(name, err)
		}
	}
	for _, list := range [][]string{nil, {key(1), key(2), key(3)}} {
		c := Config{Relayer: RelayerCfg{Founders: list}}
		if err := c.Validate(); strings.Contains(fmt.Sprint(err), "relayer.founders") {
			t.Fatal(err)
		}
		if err := c.ValidateFounders([32]byte(bytes.Repeat([]byte{3}, 32))); err != nil {
			t.Fatal(err)
		}
	}
	c := Config{Relayer: RelayerCfg{Founders: []string{key(1), key(2), key(3)}}}
	if err := c.ValidateFounders([32]byte{4}); err == nil {
		t.Fatal("a list without the own wallet")
	}
}
