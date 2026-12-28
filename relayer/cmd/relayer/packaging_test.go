package main

import (
	"os"
	"regexp"
	"testing"
)

// The installer of the node's package edits the example configuration and the systemd unit line by line.
func TestLinesTheInstallerEdits(t *testing.T) {
	t.Parallel()
	for _, x := range []struct{ file, line string }{
		{"../../config.example.toml", `node_data_dir\s*=.*`},
		{"../../config.example.toml", `node_user\s*=.*`},
		{"../../config.example.toml", `node_api = "[^":]+:[0-9]+"`},
		{"../../packaging/credits-relayer.service", `ProtectHome=yes`},
	} {
		text, err := os.ReadFile(x.file)
		must(t, err)
		if n := len(regexp.MustCompile(`(?m)^`+x.line+`$`).FindAll(text, -1)); n != 1 {
			t.Errorf("%s: %d lines %q, want 1", x.file, n, x.line)
		}
	}
}
