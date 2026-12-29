package publish

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// CertKeys are the keys of the certificates of type t that are published here: what a relayer reads of its own files
// at a start (spec 7.9).
func (p *Publisher) CertKeys(t cert.Type) ([]string, error) {
	return p.names("certs", t.Name())
}

// HasCert says whether a file of the certificate (t, key) is published here, without reading it.
func (p *Publisher) HasCert(t cert.Type, key string) (bool, error) {
	rel := certPath(t, key)
	if !publishedShape(rel) {
		return false, errName
	}
	info, err := os.Lstat(filepath.Join(append([]string{p.root, p.chain, p.registry}, rel...)...))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("publish: %w", err)
	}
	return info.Mode().IsRegular(), nil
}

// ClaimIDs are the ids of the claims published here, all of them (claims/index.json keeps only the highest).
func (p *Publisher) ClaimIDs() ([]uint64, error) {
	names, err := p.names("claims")
	if err != nil {
		return nil, err
	}
	var ids []uint64
	for _, name := range names {
		if n, err := strconv.ParseUint(name, 10, 64); err == nil {
			ids = append(ids, n)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// names are the published files of a directory, without their extension.
func (p *Publisher) names(rel ...string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(append([]string{p.root, p.chain, p.registry}, rel...)...))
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
