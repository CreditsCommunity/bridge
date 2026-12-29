package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The relayer's process holds keys and Registry admits the hash of its build: nothing of the terminal interface
// (cmd/relayer-tui, a module of its own) may get into it, nor into its go.mod, where it would raise shared versions.
func TestNoInterfaceLibraryIsInTheRelayer(t *testing.T) {
	deps, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal("go list:", err)
	}
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, library := range []string{"github.com/charmbracelet/", "github.com/muesli/", "github.com/lucasb-eyer/",
		"github.com/mattn/go-runewidth", "github.com/rivo/uniseg"} {
		if strings.Contains(string(deps), library) {
			t.Error("cmd/relayer links", library)
		}
		if strings.Contains(string(mod), library) {
			t.Error("go.mod requires", library)
		}
	}
}
