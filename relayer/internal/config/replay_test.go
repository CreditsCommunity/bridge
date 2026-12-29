package config

import (
	"strings"
	"testing"
)

func TestValidateReplayRequiredOnceLinked(t *testing.T) {
	cases := []struct {
		name, want string
		mut        func(*Config)
	}{
		{"no jar", "replay.executor_jar", func(c *Config) { c.Replay.ExecutorJar = "" }},
		{"relative jar", "replay.executor_jar", func(c *Config) { c.Replay.ExecutorJar = "executor.jar" }},
		{"no jdk", "replay.jdk", func(c *Config) { c.Replay.JDK = "" }},
		{"no port", "replay.port", func(c *Config) { c.Replay.Port = 0 }},
		{"port too high", "replay.port", func(c *Config) { c.Replay.Port = 65536 }},
		{"missing class hash", "replay.classes", func(c *Config) { delete(c.Replay.Classes, "custody") }},
		{"bad class hash", "replay.classes", func(c *Config) { c.Replay.Classes["mint"] = "abc" }},
		{"unknown contract", "replay.classes", func(c *Config) { c.Replay.Classes["bonds"] = strings.Repeat("a", 64) }},
		{"jar in the keys", "replay.executor_jar", func(c *Config) { c.Replay.ExecutorJar = c.Keys.Dir + "/e.jar" }},
		{"jdk holds the keys", "replay.jdk", func(c *Config) { c.Replay.JDK = "/var/lib/relayer" }},
		{"jdk holds the store", "store.path", func(c *Config) { c.Store.Path = c.Replay.JDK + "/store.db" }},
		{"jdk is the published tree", "publish.dir", func(c *Config) { c.Publish.Dir = c.Replay.JDK }},
		{"jdk holds the TLS key", "publish.tls_key", func(c *Config) { c.Publish.TLSCert, c.Publish.TLSKey = "/tls/c.pem", c.Replay.JDK+"/k.pem" }},
		{"jdk holds the console token", "control.console_token_file", func(c *Config) { c.Control.ConsoleTokenFile = c.Replay.JDK + "/token" }},
		{"jar in the node's data", "keys.node_data_dir", func(c *Config) { c.Replay.ExecutorJar = c.Keys.NodeDataDir + "/e.jar" }},
		{"jdk holds the claim page", "publish.claim_page_dir", func(c *Config) { c.Publish.ClaimPageDir = c.Replay.JDK }},
		{"jdk holds the socket", "control.socket", func(c *Config) { c.Control.Socket = c.Replay.JDK + "/ctl.sock" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base(t)
			secondWave(&c)
			if err := c.Validate(); err != nil {
				t.Fatalf("linked base: %v", err)
			}
			tc.mut(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v does not name %q", err, tc.want)
			}
		})
	}
}

func TestReplayNotNeededBeforeTheSecondWave(t *testing.T) {
	c := base(t)
	c.Replay = ReplayCfg{}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
