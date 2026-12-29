// Package version identifies the running build.
package version

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// Tag is the release tag, set by the Makefile's build.
var Tag = "dev"

// Hash is the sha256 of the executable, hex: what the relayer sends as its version (plan Decision 19).
func Hash() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
