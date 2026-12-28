package main

import (
	"os"
	"regexp"
	"strings"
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

// Step 1 of the guides: the package is unpacked with no owner or mode of its own, and the folder that blocks a node
// under a home directory is explained.
func TestGuidesOfTheInstall(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"relayer-guide.md", "relayer-guide.it.md"} {
		text, err := os.ReadFile("../../packaging/" + name)
		must(t, err)
		step1, _, _ := strings.Cut(string(text), "## 2.")
		if strings.Contains(string(text), "chmod o+x") {
			t.Errorf("%s: opens a folder to everybody", name)
		}
		for _, want := range []string{"sudo tar --no-same-owner --no-same-permissions -xzf ", "setfacl -m u:credits-relayer:x -- ", "`acl`"} {
			if !strings.Contains(step1, want) {
				t.Errorf("%s: step 1 without %q", name, want)
			}
		}
	}
}
