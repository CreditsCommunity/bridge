package publish

// The parked lists (spec 5.5.2 "Parking", 7.10 "Parked lists"): parked/<bucket>.json, the 256 leaves of a bucket, and
// parked/index.json, for each wallet with something still parked its [bucket, index] pairs. A list is checked here for
// its form alone; whether it gives the root Token holds is the reader's to check.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mr-tron/base58"
)

const (
	// ParkedRows are the leaves of a bucket.
	ParkedRows = 256
	// an index larger than this is split by the first character of the wallets
	maxParkedIndex = 1 << 20
	parkedIndex    = "index"
)

// ParkedRow is a leaf: the wallet and its amount in csUSDC with 6 decimals. Both are "" only for a taken leaf whose
// balance this relayer never saw.
type ParkedRow struct {
	Wallet string `json:"wallet"`
	Amount string `json:"amount"`
}

// ParkedFile is the list of a bucket: parked/<bucket>.json. Taken are the indices taken back; Root is what Token showed.
type ParkedFile struct {
	Bucket uint64      `json:"bucket"`
	Rows   []ParkedRow `json:"rows"`
	Taken  []int       `json:"taken"`
	Root   string      `json:"root"`
}

// ParkedIndex is parked/index.json, or a part of it. When it is split Wallets is empty and Split names the parts,
// parked/index-<c>.json for the wallets whose base58 text starts with c.
type ParkedIndex struct {
	Wallets map[string][][2]uint64 `json:"wallets"`
	Split   []string               `json:"split"`
}

// ParkedUnits reads the amount of a row: above nothing and below 1 csUSDC, in 10^-6 units.
func ParkedUnits(s string) (uint64, bool) {
	frac, ok := strings.CutPrefix(s, "0.")
	if !ok || len(frac) != 6 {
		return 0, false
	}
	v, err := strconv.ParseUint(frac, 10, 64)
	return v, err == nil && v > 0
}

// Check is the form a published list has.
func (f ParkedFile) Check() error {
	if len(f.Rows) != ParkedRows || f.Taken == nil || !hexOf(f.Root, 32) || !number(strconv.FormatUint(f.Bucket, 10)) {
		return errors.New("bucket, rows, taken or root")
	}
	for i, n := range f.Taken {
		if n < 0 || n >= ParkedRows || i > 0 && n <= f.Taken[i-1] {
			return errors.New("taken indices")
		}
	}
	var last []byte
	for i, r := range f.Rows {
		if r == (ParkedRow{}) {
			if _, taken := slices.BinarySearch(f.Taken, i); !taken {
				return errors.New("a blank row that is not taken")
			}
			continue
		}
		_, ok := ParkedUnits(r.Amount)
		if !walletText(r.Wallet) || !ok {
			return errors.New("wallet or amount")
		}
		key, err := base58.Decode(r.Wallet)
		if err != nil || bytes.Compare(key, last) <= 0 {
			return errors.New("rows not in the order of the keys")
		}
		last = key
	}
	return nil
}

// parkedName reports that name is a file of the parked tree.
func parkedName(name string) bool {
	part, split := strings.CutPrefix(name, parkedIndex+"-")
	if split {
		b, err := base58.Decode(part)
		return len(part) == 1 && err == nil && len(b) > 0
	}
	return name == parkedIndex || number(name)
}

// PutParked publishes the list of a bucket.
func (p *Publisher) PutParked(f ParkedFile) error {
	if err := f.Check(); err != nil {
		return invalid(err)
	}
	return p.put(f, "parked", id(f.Bucket))
}

// GetParked reads a published list.
func (p *Publisher) GetParked(bucket uint64) (ParkedFile, bool, error) {
	return getFile[ParkedFile](p, "parked", id(bucket))
}

// RemoveParked stops serving the list of a bucket; one that is not there is no error.
func (p *Publisher) RemoveParked(bucket uint64) error {
	path := filepath.Join(p.root, p.chain, p.registry, "parked", id(bucket))
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

// PutParkedIndex publishes the index of the wallets: one file, or one for each first character when that passes 1 MB.
func (p *Publisher) PutParkedIndex(wallets map[string][][2]uint64) error {
	whole := ParkedIndex{Wallets: wallets, Split: []string{}}
	if wallets == nil {
		whole.Wallets = map[string][][2]uint64{}
	}
	data, err := json.Marshal(whole)
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	if len(data) <= maxParkedIndex {
		return p.put(whole, "parked", parkedIndex+".json")
	}
	parts := map[string]map[string][][2]uint64{}
	for w, at := range wallets {
		if w == "" {
			return invalid(errors.New("a wallet"))
		}
		if parts[w[:1]] == nil {
			parts[w[:1]] = map[string][][2]uint64{}
		}
		parts[w[:1]][w] = at
	}
	head := ParkedIndex{Wallets: map[string][][2]uint64{}, Split: []string{}}
	for c, part := range parts {
		if err := p.put(ParkedIndex{Wallets: part, Split: []string{}}, "parked", parkedIndex+"-"+c+".json"); err != nil {
			return err
		}
		head.Split = append(head.Split, c)
	}
	slices.Sort(head.Split)
	// the head last: what it names is there
	return p.put(head, "parked", parkedIndex+".json")
}

// GetParkedIndex reads the index, or with part a part of it.
func (p *Publisher) GetParkedIndex(part string) (ParkedIndex, bool, error) {
	name := parkedIndex
	if part != "" {
		name += "-" + part
	}
	return getFile[ParkedIndex](p, "parked", name+".json")
}

// Parked reads the list a peer serves of bucket. It is data: the reader checks it against Token's root.
func (p *Peers) Parked(ctx context.Context, base string, bucket uint64) (ParkedFile, error) {
	return peerFile(ctx, p, base, func(f ParkedFile) error {
		if f.Bucket != bucket {
			return errOther
		}
		return f.Check()
	}, "parked", id(bucket))
}
