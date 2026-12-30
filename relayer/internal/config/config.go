// Package config reads and checks the relayer's TOML configuration.
// Neither Load nor Validate opens a key file.
package config

import (
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ethereum/go-ethereum/common"
	"github.com/mr-tron/base58"
)

const (
	// minMaxFeeCS is just above the least fee whose node encoding (credits.EncodeMaxFee) is not below the node's
	// floor of 0.03 CS: "0.03" itself encodes as 0.02998 and every send would fail
	minMaxFeeCS      = "0.03003"
	minConfirmations = 10
	minProofDepth    = 100
	minFounders      = 3
	maxFounders      = 8 // Registry's MAX_APPLIED
	minRPCSources    = 2
	maxSubmitDelay   = 60 * time.Second
	maxSubmitTurn    = 60 * time.Second
	maxInFlight      = 32 // credits.MaxInFlightLimit: the ids in flight span half of the node's window
	maxUpdateDelay   = 120 * time.Second
	minTimedReads    = 50
	decisionAgeLimit = 14 * 24 * time.Hour // a decision is delivered within this (Decision 34)
	devChainID       = 31337               // the only chain that allows insecure_same_user
)

// Duration is a time.Duration written as "2s", "5m", "1h30m".
type Duration struct{ time.Duration }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Config is the whole configuration file.
type Config struct {
	Credits   CreditsCfg   `toml:"credits"`
	Contracts ContractsCfg `toml:"contracts"`
	Polygon   PolygonCfg   `toml:"polygon"`
	Keys      KeysCfg      `toml:"keys"`
	Publish   PublishCfg   `toml:"publish"`
	Store     StoreCfg     `toml:"store"`
	Relayer   RelayerCfg   `toml:"relayer"`
	Control   ControlCfg   `toml:"control"`
	Replay    ReplayCfg    `toml:"replay"`
}

// ReplayCfg is the contract executor of the replayer (spec 7.10 "Replay"). Needed once all contracts are
// linked.
type ReplayCfg struct {
	ExecutorJar string `toml:"executor_jar"`
	JDK         string `toml:"jdk"`
	Port        int    `toml:"port"`
	// Classes is, for each contract whose records are replayed (token, mint, custody, exchange), the
	// sha256_classes of its reproducible build (contracts/credits/tools/build.py, report.json). Byte code that
	// does not hash to it is never executed.
	Classes map[string]string `toml:"classes"`
	// AllowUnconfined runs the executor on a kernel older than Linux 6.7 (Landlock ABI 4), with an alarm; else it
	// is not run there. On such a kernel the executor can destroy files of the relayer's user and its network is
	// open; without Landlock at all it can read them too.
	AllowUnconfined bool `toml:"allow_unconfined"`
}

// Replayed are the contracts whose records the replayer rebuilds.
var Replayed = []string{"token", "mint", "custody", "exchange"}

// CreditsCfg is the operator's own Credits node and wallet.
type CreditsCfg struct {
	NodeAPI       string `toml:"node_api"`
	NodeKeyFile   string `toml:"node_key_file"`
	MaxFeeCS      string `toml:"max_fee_cs"` // CS, decimal
	Confirmations int64  `toml:"confirmations"`
	MinBalanceCS  string `toml:"min_balance_cs"` // CS, decimal
	// MaxInFlight is the transactions of the node wallet at once, besides the place kept for the emergency pause;
	// 1 sends one after the other.
	MaxInFlight int `toml:"max_in_flight"`
	// SubmitTurn is how long each relayer waits for the one before it to send a certificate to Credits.
	SubmitTurn Duration `toml:"submit_turn"`
	// ReadCache has a getter answer given again while its contract's state is unchanged, for at most 5 s and never to
	// two runs of steps 5 blocks or more apart.
	ReadCache bool `toml:"read_cache"`
}

// ContractsCfg holds the contract keys in base58. The last eight are empty
// before the second wave.
type ContractsCfg struct {
	Registry string `toml:"registry"`
	Bonds    string `toml:"bonds"`
	Token    string `toml:"token"`
	Mint     string `toml:"mint"`
	Custody  string `toml:"custody"`
	Exchange string `toml:"exchange"`
	Attest   string `toml:"attest"`
	Tally    string `toml:"tally"`
	Rewards  string `toml:"rewards"`
	Gov      string `toml:"gov"`
}

// PolygonCfg is the Polygon side.
type PolygonCfg struct {
	ChainID uint64 `toml:"chain_id"`
	Vault   string `toml:"vault"` // empty before the genesis
	// VaultDeployBlock is the block the vault was deployed in: the deposit scan starts there.
	VaultDeployBlock uint64   `toml:"vault_deploy_block"`
	RPC              []string `toml:"rpc"`
	SignerKeyFile    string   `toml:"signer_key_file"`
	SubmitterKeyFile string   `toml:"submitter_key_file"`
	PolygonWallet    string   `toml:"polygon_wallet"`
	LogWindow        uint64   `toml:"log_window"`
	MinSubmitterPOL  string   `toml:"min_submitter_pol"` // POL, decimal
	// TrustOneTraceSource takes the trace of a single RPC: two that agree are needed otherwise.
	TrustOneTraceSource bool `toml:"trust_one_trace_source"`
	// QueuePayments has the submitter pay the vault's queued claims (spec 7.10); the vault refunds their gas within limits.
	QueuePayments bool `toml:"queue_payments"`
	// QueueMinUSDC is the smallest queued claim it pays; a smaller one is left to the claim page's button.
	QueueMinUSDC string `toml:"queue_min_usdc"`
	// ClaimPayments has the submitter send the claims of the withdrawals this relayer signed, for their users (spec
	// 7.10), advancing their gas.
	ClaimPayments bool `toml:"claim_payments"`
}

// KeysCfg describes key isolation.
type KeysCfg struct {
	Dir              string `toml:"dir"`
	NodeDataDir      string `toml:"node_data_dir"`
	NodeUser         string `toml:"node_user"`
	InsecureSameUser bool   `toml:"insecure_same_user"`
}

// PublishCfg is the published file tree and its HTTP server.
type PublishCfg struct {
	Dir          string `toml:"dir"`
	Listen       string `toml:"listen"`
	TLSCert      string `toml:"tls_cert"`
	TLSKey       string `toml:"tls_key"`
	PublicURL    string `toml:"public_url"`
	ClaimPageDir string `toml:"claim_page_dir"`
}

// StoreCfg is the relayer's database.
type StoreCfg struct {
	Path string `toml:"path"`
}

// RelayerCfg holds the loop timings and thresholds.
type RelayerCfg struct {
	CycleInterval    Duration `toml:"cycle_interval"`
	FullNodeMinAge   int64    `toml:"full_node_min_age"`
	AllowHTTPPeers   bool     `toml:"allow_http_peers"`
	SubmitDelayMax   Duration `toml:"submit_delay_max"`
	UpdateDelayMax   Duration `toml:"update_delay_max"`
	PostAfter        Duration `toml:"post_after"`
	RelayLagAlarm    Duration `toml:"relay_lag_alarm"`
	RelayLagPause    Duration `toml:"relay_lag_pause"`
	CopyLagAlarm     Duration `toml:"copy_lag_alarm"`
	CopyLagPause     Duration `toml:"copy_lag_pause"`
	ChannelLagAlarm  uint64   `toml:"channel_lag_alarm"`
	TimedReadsPerDay int      `toml:"timed_reads_per_day"`
	DecisionAgeAlarm Duration `toml:"decision_age_alarm"`
	// OwnURLUnreachable is for a server that cannot reach its own public URL (NAT without hairpin): a store that was
	// lost or is older is then not compared with what that URL serves. Alarm own-url-unchecked while on.
	OwnURLUnreachable bool `toml:"own_url_unreachable"`
	// Founders are the node wallets (base58) of the agreed founders, the same at each of them: activateBootstrap is
	// sent only when exactly they can found. Read while Registry is in Bootstrap; empty, it is never sent.
	Founders []string `toml:"founders"`
}

// ControlCfg is the operator channel.
type ControlCfg struct {
	Socket           string `toml:"socket"`
	ConsoleListen    string `toml:"console_listen"`
	ConsoleTokenFile string `toml:"console_token_file"`
}

func defaults() Config {
	d := func(v time.Duration) Duration { return Duration{v} }
	return Config{
		Credits: CreditsCfg{MaxFeeCS: "0.1", Confirmations: minConfirmations, MinBalanceCS: "20", MaxInFlight: 8,
			SubmitTurn: d(15 * time.Second), ReadCache: true},
		Polygon: PolygonCfg{LogWindow: 5000, MinSubmitterPOL: "2", QueuePayments: true,
			QueueMinUSDC: "0.1", ClaimPayments: true},
		Relayer: RelayerCfg{
			CycleInterval:    d(2 * time.Second),
			FullNodeMinAge:   1000000,
			SubmitDelayMax:   d(maxSubmitDelay),
			UpdateDelayMax:   d(maxUpdateDelay),
			PostAfter:        d(2 * time.Minute),
			RelayLagAlarm:    d(time.Hour),
			RelayLagPause:    d(24 * time.Hour),
			CopyLagAlarm:     d(time.Hour),
			CopyLagPause:     d(24 * time.Hour),
			ChannelLagAlarm:  64,
			TimedReadsPerDay: 500,
			DecisionAgeAlarm: d(240 * time.Hour),
		},
	}
}

// Load reads the file over the defaults. A key it does not know is an error,
// so that a misspelled setting is never silently ignored. It does not call
// Validate.
func Load(path string) (Config, error) {
	c := defaults()
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	if u := meta.Undecoded(); len(u) > 0 {
		return Config{}, fmt.Errorf("config: %s: unknown key %q", path, u[0].String())
	}
	return c, nil
}

// ProofDepth is max(100, 10 x confirmations).
func (c Config) ProofDepth() int64 {
	return max(minProofDepth, 10*c.Credits.Confirmations)
}

// Linked reports whether all ten contracts are configured.
func (c ContractsCfg) Linked() bool {
	v := reflect.ValueOf(c)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).String() == "" {
			return false
		}
	}
	return true
}

// ValidateSigner refuses a polygon_wallet equal to the address of the signing
// key. It is separate from Validate, which never reads key files: the wiring
// calls it once the signing key is loaded.
func (c Config) ValidateSigner(signer common.Address) error {
	if common.HexToAddress(c.Polygon.PolygonWallet) == signer {
		return errors.New("config: polygon.polygon_wallet must not be the address of polygon.signer_key_file")
	}
	return nil
}

// ValidateFounders refuses a list of founders without the node wallet of this relayer: a founder has its own on the
// list, and one that is not a founder leaves the list empty. Like ValidateSigner it wants a key, so the wiring calls it.
func (c Config) ValidateFounders(own [32]byte) error {
	if f := c.Relayer.Founders; len(f) > 0 && !slices.Contains(f, base58.Encode(own[:])) {
		return errors.New("config: relayer.founders must include the node wallet of credits.node_key_file")
	}
	return nil
}

// Validate checks the configuration and returns every violation. The messages
// never repeat an RPC URL, which may carry an API key.
func (c Config) Validate() error {
	var errs []error
	bad := func(key, format string, a ...any) {
		errs = append(errs, fmt.Errorf("config: "+key+": "+format, a...))
	}

	if _, _, err := net.SplitHostPort(c.Credits.NodeAPI); err != nil {
		bad("credits.node_api", "must be host:port")
	}
	if fee, ok := parseDecimal(c.Credits.MaxFeeCS); !ok {
		bad("credits.max_fee_cs", "not a decimal amount")
	} else if floor, _ := parseDecimal(minMaxFeeCS); fee.Cmp(floor) < 0 {
		bad("credits.max_fee_cs", "must be at least %s CS", minMaxFeeCS)
	}
	if c.Credits.Confirmations < minConfirmations {
		bad("credits.confirmations", "must be at least %d", minConfirmations)
	}
	if _, ok := parseDecimal(c.Credits.MinBalanceCS); !ok {
		bad("credits.min_balance_cs", "not a decimal amount")
	}
	if n := c.Credits.MaxInFlight; n < 1 || n > maxInFlight {
		bad("credits.max_in_flight", "must be from 1 to %d", maxInFlight)
	}
	if t := c.Credits.SubmitTurn.Duration; t < 0 || t > maxSubmitTurn {
		bad("credits.submit_turn", "must be from 0 to %s", maxSubmitTurn)
	}

	c.validateContracts(bad)

	if c.Polygon.ChainID == 0 {
		bad("polygon.chain_id", "not set")
	}
	if c.Polygon.Vault != "" && !isAddress(c.Polygon.Vault) {
		bad("polygon.vault", "not a 0x address")
	}
	// without it the deposit scan would start at block 0
	if c.Polygon.Vault != "" && c.Polygon.VaultDeployBlock == 0 && c.Polygon.ChainID != devChainID {
		bad("polygon.vault_deploy_block", "not set")
	}
	validateRPC(c.Polygon.RPC, bad)
	if !isAddress(c.Polygon.PolygonWallet) {
		bad("polygon.polygon_wallet", "not a 0x address")
	}
	if c.Polygon.LogWindow == 0 {
		bad("polygon.log_window", "must be positive")
	}
	if _, ok := parseDecimal(c.Polygon.MinSubmitterPOL); !ok {
		bad("polygon.min_submitter_pol", "not a decimal amount")
	}
	if _, ok := parseDecimal(c.Polygon.QueueMinUSDC); !ok {
		bad("polygon.queue_min_usdc", "not a decimal amount")
	}

	c.validatePaths(bad)
	c.Control.validateConsole(bad)

	if c.Keys.InsecureSameUser && c.Polygon.ChainID != devChainID {
		bad("keys.insecure_same_user", "allowed only with chain_id %d", devChainID)
	}
	if (c.Publish.TLSCert == "") != (c.Publish.TLSKey == "") {
		bad("publish.tls_cert", "tls_cert and tls_key go together")
	}
	if c.Publish.PublicURL != "" {
		if _, ok := normalizeURL(c.Publish.PublicURL); !ok {
			bad("publish.public_url", "not an http(s) URL")
		}
	}
	if c.Store.Path == "" {
		bad("store.path", "not set")
	}

	if c.Contracts.Linked() {
		c.validateReplay(bad)
	}

	c.Relayer.validate(bad)
	return errors.Join(errs...)
}

type report func(key, format string, a ...any)

// ConsoleAddr checks control.console_listen: a loopback IP literal, never a name, which could resolve to another
// address, and a port. The zone of an address and an IPv4 address written as IPv6 are refused too.
func ConsoleAddr(listen string) (netip.AddrPort, error) {
	a, err := netip.ParseAddrPort(listen)
	if err != nil || !a.Addr().IsLoopback() || a.Addr().Zone() != "" || a.Addr().Is4In6() {
		return netip.AddrPort{}, errors.New("must be a loopback IP address and a port, such as 127.0.0.1:8547")
	}
	return a, nil
}

func (c ControlCfg) validateConsole(bad report) {
	if c.ConsoleListen == "" {
		return
	}
	if a, err := ConsoleAddr(c.ConsoleListen); err != nil {
		bad("control.console_listen", "%s", err)
	} else if a.Port() == 0 {
		bad("control.console_listen", "names no port")
	}
	if !filepath.IsAbs(c.ConsoleTokenFile) {
		bad("control.console_token_file", "must be an absolute path (make it with relayer console-token -out)")
	}
}

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (c Config) validateReplay(bad report) {
	r := c.Replay
	for _, f := range []struct{ key, path string }{{"replay.executor_jar", r.ExecutorJar}, {"replay.jdk", r.JDK}} {
		switch {
		case !filepath.IsAbs(f.path):
			bad(f.key, "must be an absolute path (needed to replay the contracts)")
		// the executor may read these (the links are followed when it starts)
		default:
			for _, kept := range append(c.PrivatePaths(), c.ServedPaths()...) {
				if filepath.IsAbs(kept.Path) && (within(f.path, kept.Path) || within(kept.Path, f.path)) {
					bad(f.key, "must not contain %s or be inside it", kept.Name)
				}
			}
		}
	}
	if r.Port < 1 || r.Port > 65535 {
		bad("replay.port", "must be a port, 1 to 65535")
	}
	for _, name := range Replayed {
		if !sha256RE.MatchString(r.Classes[name]) {
			bad("replay.classes", "%s: need the sha256_classes of its build, 64 lowercase hex", name)
		}
	}
	for name := range r.Classes {
		if !slices.Contains(Replayed, name) {
			bad("replay.classes", "unknown contract %q", name)
		}
	}
}

// Registry and Bonds form the first wave and are always needed; the other
// eight are deployed together, so they are all set or all empty.
func (c Config) validateContracts(bad report) {
	v := reflect.ValueOf(c.Contracts)
	var missing []string // of the second wave
	for i := 0; i < v.NumField(); i++ {
		name := "contracts." + v.Type().Field(i).Tag.Get("toml")
		s := v.Field(i).String()
		if s == "" {
			if i < 2 {
				bad(name, "not set")
			} else {
				missing = append(missing, name)
			}
			continue
		}
		if b, err := base58.Decode(s); err != nil || len(b) != 32 {
			bad(name, "not a base58 key of 32 bytes")
		}
	}
	if n := v.NumField() - 2; len(missing) > 0 && len(missing) < n {
		bad("contracts", "the second wave is partly configured: set all %d contracts or none (missing %s)", n, strings.Join(missing, ", "))
	}
}

func validateRPC(rpc []string, bad report) {
	if len(rpc) < minRPCSources {
		bad("polygon.rpc", "need at least %d independent sources", minRPCSources)
	}
	seen := map[string]bool{}
	for i, s := range rpc {
		n, ok := normalizeURL(s)
		switch {
		case !ok:
			bad("polygon.rpc", "entry %d is not an http(s) URL", i+1)
		case seen[n]:
			bad("polygon.rpc", "entry %d repeats an earlier one", i+1)
		}
		seen[n] = true
	}
}

// validatePaths compares paths as written; the isolation check at start
// (package keys) looks at the files themselves.
func (c Config) validatePaths(bad report) {
	absolute := func(key, p string) bool {
		if !filepath.IsAbs(p) {
			bad(key, "must be an absolute path")
			return false
		}
		return true
	}
	dirOK := absolute("keys.dir", c.Keys.Dir)
	dataOK := absolute("keys.node_data_dir", c.Keys.NodeDataDir)
	if dirOK && dataOK && within(c.Keys.NodeDataDir, c.Keys.Dir) {
		bad("keys.dir", "must be outside node_data_dir")
	}

	for _, f := range []struct{ key, path string }{
		{"credits.node_key_file", c.Credits.NodeKeyFile},
		{"polygon.signer_key_file", c.Polygon.SignerKeyFile},
		{"polygon.submitter_key_file", c.Polygon.SubmitterKeyFile},
	} {
		if absolute(f.key, f.path) && dirOK &&
			(!within(c.Keys.Dir, f.path) || filepath.Clean(f.path) == filepath.Clean(c.Keys.Dir)) {
			bad(f.key, "must be inside keys.dir")
		}
	}
	if c.Polygon.SignerKeyFile != "" && filepath.Clean(c.Polygon.SignerKeyFile) == filepath.Clean(c.Polygon.SubmitterKeyFile) {
		bad("polygon.submitter_key_file", "must differ from signer_key_file")
	}

	if c.Publish.Dir == "" {
		bad("publish.dir", "not set")
	}
	// Both trees are served over HTTP: no key may be reachable through them.
	for _, d := range []struct{ key, path string }{
		{"publish.dir", c.Publish.Dir},
		{"publish.claim_page_dir", c.Publish.ClaimPageDir},
	} {
		if d.path != "" && absolute(d.key, d.path) && dirOK &&
			(within(d.path, c.Keys.Dir) || within(c.Keys.Dir, d.path)) {
			bad(d.key, "must not contain keys.dir or be inside it")
		}
		if t := c.Control.ConsoleTokenFile; filepath.IsAbs(d.path) && filepath.IsAbs(t) && within(d.path, t) {
			bad("control.console_token_file", "must not be inside %s, which is served over HTTP", d.key)
		}
	}
}

func (r RelayerCfg) validate(bad report) {
	positive := func(key string, ok bool) {
		if !ok {
			bad("relayer."+key, "must be positive")
		}
	}
	upTo := func(key string, d Duration, limit time.Duration) {
		if d.Duration < 0 || d.Duration > limit {
			bad("relayer."+key, "must be between 0 and %s", limit)
		}
	}
	lag := func(name string, alarm, pause Duration) {
		positive(name+"_alarm", alarm.Duration > 0)
		if pause.Duration < alarm.Duration {
			bad("relayer."+name+"_pause", "must not be below %s_alarm", name)
		}
	}
	positive("cycle_interval", r.CycleInterval.Duration > 0)
	positive("full_node_min_age", r.FullNodeMinAge > 0)
	upTo("submit_delay_max", r.SubmitDelayMax, maxSubmitDelay)
	upTo("update_delay_max", r.UpdateDelayMax, maxUpdateDelay)
	positive("post_after", r.PostAfter.Duration > 0)
	lag("relay_lag", r.RelayLagAlarm, r.RelayLagPause)
	lag("copy_lag", r.CopyLagAlarm, r.CopyLagPause)
	positive("channel_lag_alarm", r.ChannelLagAlarm > 0)
	if n := len(r.Founders); n > 0 && (n < minFounders || n > maxFounders) {
		bad("relayer.founders", "name %d to %d (Registry holds %d applications), or none", minFounders, maxFounders,
			maxFounders)
	}
	seen := map[string]bool{}
	for i, f := range r.Founders {
		b, err := base58.Decode(f)
		switch {
		case err != nil || len(b) != 32:
			bad("relayer.founders", "entry %d is not a base58 key of 32 bytes", i+1)
		case seen[f]:
			bad("relayer.founders", "entry %d repeats an earlier one", i+1)
		}
		seen[f] = true
	}
	if r.TimedReadsPerDay < minTimedReads {
		bad("relayer.timed_reads_per_day", "must be at least %d", minTimedReads)
	}
	positive("decision_age_alarm", r.DecisionAgeAlarm.Duration > 0)
	if r.DecisionAgeAlarm.Duration >= decisionAgeLimit {
		bad("relayer.decision_age_alarm", "must be below 14 days (%s)", decisionAgeLimit)
	}
}

// within reports whether p is dir or lies under it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var decimalRE = regexp.MustCompile(`^[0-9]{1,30}(\.[0-9]{1,18})?$`)

// parseDecimal returns a non-negative CS or POL amount in units of 10^-18.
func parseDecimal(s string) (*big.Int, bool) {
	if !decimalRE.MatchString(s) {
		return nil, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	return new(big.Int).SetString(whole+frac+strings.Repeat("0", 18-len(frac)), 10)
}

func isAddress(s string) bool {
	return strings.HasPrefix(s, "0x") && common.IsHexAddress(s) && common.HexToAddress(s) != (common.Address{})
}

// normalizeURL makes two spellings of one endpoint compare equal.
func normalizeURL(s string) (string, bool) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), true
}
