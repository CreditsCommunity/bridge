package publish

// The parked lists (spec 5.5.2 "Parking", 7.10 "Parked lists"): parked/<bucket>.json, the 256 leaves of a bucket, and
// the index of the wallets. parked/index/<xyz>.json says of each wallet whose key starts with the hex digits xyz, and
// that has something parked, its [bucket, index] pairs; parked/index.json which buckets are served, so that a wallet
// with no entry, or no part, has nothing parked in those and is not known of in the others. A list is checked here for
// its form alone; whether it gives the root Token holds is the reader's to check.

import (
	"bytes"
	"context"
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
	// ParkedParts are the parts of the index: the first three hex digits of a wallet's key.
	ParkedParts = 4096
	// what is read of one: all the leaves of a full table would be under this
	maxParkedPart = 1 << 28
	parkedIndex   = "index"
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

// ParkedIndex is a part of the index, parked/index/<xyz>.json.
type ParkedIndex struct {
	Wallets map[string][][2]uint64 `json:"wallets"`
}

// ParkedHead is parked/index.json. Buckets are the ranges, both ends included, of those served.
type ParkedHead struct {
	Parts   int         `json:"parts"`
	Buckets [][2]uint64 `json:"buckets"`
}

// ParkedPart is the part of the index that holds wallet.
func ParkedPart(wallet [32]byte) string { return fmt.Sprintf("%02x%x", wallet[0], wallet[1]>>4) }

func isParkedPart(s string) bool {
	return len(s) == 3 && strings.Trim(s, "0123456789abcdef") == ""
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
func parkedName(name string) bool { return name == parkedIndex || number(name) }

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

// PutParkedPart publishes a part of the index. A file that says the same already is left as it is.
func (p *Publisher) PutParkedPart(part string, wallets map[string][][2]uint64) error {
	if !isParkedPart(part) {
		return errName
	}
	if wallets == nil {
		wallets = map[string][][2]uint64{}
	}
	return p.putChanged(ParkedIndex{Wallets: wallets}, maxParkedPart, "parked", parkedIndex, part+".json")
}

// GetParkedPart reads a part of the index.
func (p *Publisher) GetParkedPart(part string) (ParkedIndex, bool, error) {
	var v ParkedIndex
	if !isParkedPart(part) {
		return v, false, errName
	}
	ok, err := p.getUpTo(&v, maxParkedPart, "parked", parkedIndex, part+".json")
	return v, ok, err
}

// PutParkedHead publishes parked/index.json, unless it says that already.
func (p *Publisher) PutParkedHead(buckets [][2]uint64) error {
	if buckets == nil {
		buckets = [][2]uint64{}
	}
	return p.putChanged(ParkedHead{Parts: ParkedParts, Buckets: buckets}, maxOwnRead, "parked", parkedIndex+".json")
}

// GetParkedHead reads parked/index.json.
func (p *Publisher) GetParkedHead() (ParkedHead, bool, error) {
	return getFile[ParkedHead](p, "parked", parkedIndex+".json")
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
