package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/version"
)

func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(context.Background(), []string{"version"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	hash, err := version.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "tag "+version.Tag+"\nversion "+hash+"\n" {
		t.Fatalf("%q", out.String())
	}
}

func TestStartChecks(t *testing.T) {
	old := errors.New("old kernel")
	kernel := func() error { return old }
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	var cfg config.Config
	if err := startChecks(cfg, log, kernel, false, ""); err != nil || out.Len() != 0 {
		t.Fatal("no replay, no faults:", err, out.String())
	}
	cfg.Replay.ExecutorJar = "/x/executor.jar"
	if err := startChecks(cfg, log, kernel, false, ""); !errors.Is(err, old) {
		t.Fatal("replay on an old kernel:", err)
	}
	cfg.Replay.AllowUnconfined = true
	if err := startChecks(cfg, log, kernel, false, ""); err != nil {
		t.Fatal("allow_unconfined:", err)
	}
	if err := startChecks(cfg, log, kernel, true, "no-https"); err != nil || out.Len() != 0 {
		t.Fatal("a faults build:", err, out.String())
	}
	if err := startChecks(cfg, log, kernel, false, "no-https"); err != nil || !strings.Contains(out.String(), "RELAYER_FAULTS") {
		t.Fatal("no warning:", err, out.String())
	}
}

func TestMaxFeeIsCheckedAsEncoded(t *testing.T) {
	var cfg config.Config
	for fee, ok := range map[string]bool{"0.1": true, "9.99999": false, "0.001": false, "x": false} {
		cfg.Credits.MaxFeeCS = fee
		if _, err := maxFeeOf(cfg); (err == nil) != ok {
			t.Errorf("%s: %v", fee, err)
		}
	}
}

// The key directory is checked before a key is read.
func TestRunRefusesKeysNotIsolated(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	cfg.Keys = config.KeysCfg{Dir: dir, NodeDataDir: t.TempDir(), InsecureSameUser: true}
	cfg.Credits.NodeKeyFile = filepath.Join(dir, "absent")
	err := run(context.Background(), cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if !errors.Is(err, keys.ErrNotIsolated) {
		t.Fatal(err)
	}
}
