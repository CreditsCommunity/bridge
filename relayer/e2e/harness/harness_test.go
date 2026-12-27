package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// The configuration the harness writes is one the relayer takes: in the first wave and with all ten contracts.
func TestRelayerConfigIsValid(t *testing.T) {
	spec := configSpec{Dir: "/tmp/e2e/r1", NodeAPI: "127.0.0.1:9090", NodeDataDir: "/tmp/e2e/node-data", NodeUser: "node",
		RPC: []string{"http://127.0.0.1:1001", "http://127.0.0.1:1002"}, Listen: "127.0.0.1:8501",
		PolygonWallet: "0x1111111111111111111111111111111111111111",
		Contracts:     config.ContractsCfg{Registry: key32(1), Bonds: key32(2)}, SameUser: true,
		CopyLagPause: copyLagPause("flows")}
	full := spec
	full.Contracts = config.ContractsCfg{Registry: key32(1), Bonds: key32(2), Token: key32(3), Mint: key32(4),
		Custody: key32(5), Exchange: key32(6), Attest: key32(7), Tally: key32(8), Rewards: key32(9), Gov: key32(10)}
	full.Vault, full.VaultBlock = "0x2222222222222222222222222222222222222222", 7
	full.Jar, full.JDK = "/tmp/e2e/replay/contract-executor.jar", "/opt/jdk"
	full.ReplayPort, full.CopyLagPause = 9301, copyLagPause("stress-attack")
	full.Classes = map[string]string{}
	for _, name := range config.Replayed {
		full.Classes[name] = strings.Repeat("ab", 32)
	}
	for name, s := range map[string]configSpec{"first wave": spec, "ten contracts": full} {
		path := filepath.Join(t.TempDir(), "c.toml")
		if err := os.WriteFile(path, []byte(s.toml()), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := config.Load(path)
		if err != nil {
			t.Fatal(name, err)
		}
		if err := c.Validate(); err != nil {
			t.Fatal(name, err)
		}
		if c.Publish.PublicURL != "https://127.0.0.1:8501" || !c.Relayer.AllowHTTPPeers || !c.Keys.InsecureSameUser ||
			c.Relayer.FullNodeMinAge != 50 {
			t.Fatal(name, c.Publish.PublicURL, c.Relayer, c.Keys)
		}
		if want := map[string]time.Duration{"first wave": 6 * time.Minute, "ten contracts": 30 * time.Minute}[name]; c.
			Relayer.CopyLagPause.Duration != want {
			t.Fatal(name, c.Relayer.CopyLagPause)
		}
	}
}

// With users of their own, the isolation check is the real one.
func TestConfigOfSeparateUsersKeepsIsolation(t *testing.T) {
	s := configSpec{}
	if strings.Contains(s.toml(), "insecure_same_user = true") {
		t.Fatal("insecure_same_user without SameUser")
	}
}

func TestKilledProcessPatternQuotesArguments(t *testing.T) {
	got := pattern([]string{"/a.b/relayer", "run", "-config", "/w/r1.toml"})
	if got != `/a\.b/relayer run -config /w/r1\.toml` {
		t.Fatal(got)
	}
}
