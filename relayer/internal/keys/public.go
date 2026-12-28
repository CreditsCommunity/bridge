package keys

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// A public file holds the address of a key, for the operator to read and back up beside the private file.

// PublicPath is the public file beside the private key file, for a file name that says "Private"; other names have
// none.
func PublicPath(private string) (string, bool) {
	dir, name := filepath.Split(private)
	public := strings.Replace(name, "Private", "Public", 1)
	if public == name {
		return "", false
	}
	return dir + public, true
}

// ReadPublic reads a public file, with the rules of a key file.
func ReadPublic(path string) (common.Address, error) {
	f, err := openSecure(path, os.Getuid())
	if err != nil {
		return common.Address{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile))
	if err != nil {
		return common.Address{}, fmt.Errorf("keys: public file: %w", err)
	}
	text := strings.TrimSpace(string(b))
	if !strings.HasPrefix(text, "0x") || !common.IsHexAddress(text) {
		return common.Address{}, fmt.Errorf("keys: public file %s: not a 0x address", path)
	}
	return common.HexToAddress(text), nil
}

// WritePublic writes a new public file of mode 0600, whole or not at all. It never replaces an existing file.
func WritePublic(path string, a common.Address) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".public-*") // mode 0600 less the umask
	if err != nil {
		return fmt.Errorf("keys: public file: %w", err)
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(a.Hex() + "\n")
	if err = errors.Join(err, f.Chmod(0o600), f.Sync(), f.Close()); err == nil {
		err = os.Link(f.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("keys: public file: %w", err)
	}
	return nil
}
