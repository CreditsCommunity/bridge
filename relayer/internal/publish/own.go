package publish

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// CertKeys are the keys of the certificates of type t that are published here: what a relayer reads of its own files
// at a start (spec 7.9).
func (p *Publisher) CertKeys(t cert.Type) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(p.root, p.chain, p.registry, "certs", t.Name()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("publish: %w", err)
	}
	var keys []string
	for _, e := range entries {
		if key, ok := strings.CutSuffix(e.Name(), ".json"); ok && !strings.HasPrefix(key, ".") {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
