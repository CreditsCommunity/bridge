package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// key32 is a base58 contract key made of the byte n, for configurations that reach no node.
func key32(n byte) string { return base58.Encode(bytes.Repeat([]byte{n}, 32)) }

// copyLagPause is how long a copy of the signer set may stay behind before the relayers pause: a day by default, 6
// minutes in the suites that wait for that pause. In the stress suites seven relayers and their executors share one
// machine, a new set takes longer than that to the vault, and they paused rightly (stress-attack 52126219692).
func copyLagPause(suite string) string {
	if strings.Contains(suite, "stress") {
		return "30m"
	}
	return "6m"
}

// configSpec is what the configuration of one relayer of a test differs in.
type configSpec struct {
	Dir           string // of the relayer: keys/, db/, public/, control/, tls/
	NodeAPI       string
	NodeDataDir   string
	NodeUser      string
	SameUser      bool // no user of its own for the relayer: insecure_same_user
	CopyLagPause  string
	RPC           []string
	Listen        string // of the published files, https
	PolygonWallet string
	Contracts     config.ContractsCfg
	Vault         string
	VaultBlock    uint64
	Jar, JDK      string
	ReplayPort    int
	Classes       map[string]string
	// Founders is relayer.founders, of a founder; an applicant of later has none.
	Founders []string
}

func (s configSpec) toml() string {
	var b strings.Builder
	line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	path := func(parts ...string) string { return filepath.Join(append([]string{s.Dir}, parts...)...) }
	line("[credits]")
	line("node_api = %q", s.NodeAPI)
	line("node_key_file = %q", path("keys", "node.key"))
	line("max_fee_cs = %q", "1")
	turn := "5s" // as submit_delay_max below
	if v := os.Getenv("E2E_SUBMIT_TURN"); v != "" {
		turn = v
	}
	line("submit_turn = %q", turn)
	line("[contracts]")
	c := s.Contracts
	for _, x := range [][2]string{{"registry", c.Registry}, {"bonds", c.Bonds}, {"token", c.Token}, {"mint", c.Mint},
		{"custody", c.Custody}, {"exchange", c.Exchange}, {"attest", c.Attest}, {"tally", c.Tally},
		{"rewards", c.Rewards}, {"gov", c.Gov}} {
		line("%s = %q", x[0], x[1])
	}
	line("[polygon]")
	line("chain_id = %d", chainID)
	line("vault = %q", s.Vault)
	line("vault_deploy_block = %d", s.VaultBlock)
	quoted := make([]string, len(s.RPC))
	for i, u := range s.RPC {
		quoted[i] = fmt.Sprintf("%q", u)
	}
	line("rpc = [%s]", strings.Join(quoted, ", "))
	line("signer_key_file = %q", path("keys", "signer.key"))
	line("submitter_key_file = %q", path("keys", "submitter.key"))
	line("polygon_wallet = %q", s.PolygonWallet)
	line("trust_one_trace_source = true") // the two proxies stand before one Anvil
	line("[keys]")
	line("dir = %q", path("keys"))
	line("node_data_dir = %q", s.NodeDataDir)
	line("node_user = %q", s.NodeUser)
	if s.SameUser {
		line("insecure_same_user = true")
	}
	line("[publish]")
	line("dir = %q", path("public"))
	line("listen = %q", s.Listen)
	line("tls_cert = %q", path("tls", "cert.pem"))
	line("tls_key = %q", path("tls", "key.pem"))
	line("public_url = %q", "https://"+s.Listen)
	line("[store]")
	line("path = %q", path("db", "store.db"))
	line("[relayer]")
	line("full_node_min_age = 50")
	if len(s.Founders) > 0 {
		founders := make([]string, len(s.Founders))
		for i, f := range s.Founders {
			founders[i] = fmt.Sprintf("%q", f)
		}
		line("founders = [%s]", strings.Join(founders, ", "))
	}
	// the peers are on loopback; the signature URLs are https all the same (`relayer apply` wants it)
	line("allow_http_peers = true")
	line("submit_delay_max = %q", "5s")
	line("update_delay_max = %q", "5s")
	line("post_after = %q", "1m")
	line("copy_lag_alarm = %q", "2m")
	line("copy_lag_pause = %q", s.CopyLagPause)
	line("relay_lag_alarm = %q", "2m")
	line("[control]")
	line("socket = %q", path("control", "ctl.sock"))
	if s.Jar != "" {
		line("[replay]")
		line("executor_jar = %q", s.Jar)
		line("jdk = %q", s.JDK)
		line("port = %d", s.ReplayPort)
		classes := make([]string, 0, len(config.Replayed))
		for _, name := range config.Replayed {
			classes = append(classes, fmt.Sprintf("%s = %q", name, s.Classes[name]))
		}
		line("classes = { %s }", strings.Join(classes, ", "))
	}
	return b.String()
}

// deploy10 runs deploy10.py and returns the addresses it prints.
func deploy10(ctx context.Context, repo, work, wave, api, keyFile string, consts []string) (map[string]string, error) {
	args := []string{filepath.Join(repo, "relayer", "e2e", "deploy10.py"), wave, "--api", api, "--deployer-key", keyFile,
		"--out", filepath.Join(work, "build"), "--consts"}
	cmd := exec.CommandContext(ctx, "python3", append(args, consts...)...)
	log, err := os.OpenFile(filepath.Join(work, "logs", "deploy10-"+wave+".log"), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, log
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("deploy10 %s: %w (see logs/deploy10-%s.log)", wave, err, wave)
	}
	var m map[string]string
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		return nil, fmt.Errorf("deploy10 %s printed %q: %w", wave, out.String(), err)
	}
	return m, nil
}

// classHashes are the sha256_classes of the builds of the replayed contracts, from build.py's reports.
func classHashes(work string) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range config.Replayed {
		file := filepath.Join(work, "build", "CsUsdc"+strings.ToUpper(name[:1])+name[1:], "report.json")
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var r struct {
			Hash string `json:"sha256_classes"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		out[name] = r.Hash
	}
	return out, nil
}
