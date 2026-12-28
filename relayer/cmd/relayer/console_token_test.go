package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
)

func TestConsoleToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.token")
	var out bytes.Buffer
	if err := command(context.Background(), []string{"console-token", "-out", path}, nil, &out); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(text))
	if raw, err := hex.DecodeString(token); err != nil || len(raw) != 32 {
		t.Fatal(len(raw), err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	if strings.Contains(out.String(), token) {
		t.Fatal("the token is printed")
	}
	if err := command(context.Background(), []string{"console-token", "-out", path}, nil, &out); err == nil {
		t.Fatal("an existing file was written over")
	}
	for _, args := range [][]string{{"console-token"}, {"console-token", "-out", path + "2", "more"}} {
		if err := command(context.Background(), args, nil, &out); err == nil {
			t.Fatal(args)
		}
	}
}

// Every operation of relayer ctl has its form in the console, but those the console leaves to the CLI.
func TestConsoleHasEveryOperationOfCtl(t *testing.T) {
	reads := []string{"status", "pending", "alignment", "incidents", "links"}
	kinds := map[string][]string{"vote": {"vote-application", "vote-proposal"},
		"accept-incident": {"accept-incident", "undo-incident"}, "lock-bond": nil}
	var want []string
	for name := range ctlCommands {
		if slices.Contains(reads, name) {
			continue
		}
		if k, ok := kinds[name]; ok {
			want = append(want, k...)
		} else {
			want = append(want, name)
		}
	}
	got := slices.Clone(console.Operations())
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("console %v\nctl %v", got, want)
	}
}
