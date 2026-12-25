package contracts

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// The `|` text of Token, Mint, Custody, Bonds, Exchange, Attest and Tally: the fields of a record are joined by `|`,
// records by `\n`. A contract's answer is untrusted: the number of fields is exact, every number is canonical and every
// size bounded; anything else is an ErrAnswer, never a zero value.

// ErrAnswer is an answer of a contract that is not of its format.
var ErrAnswer = errors.New("contracts: malformed answer of the contract")

// Unusable reports an answer that the node gave and that cannot be used for what is in it: a list getter that answers
// so is asked again one record at a time, the others of its block being readable all the same. A node that did not
// answer (transport, timeout, a context that ended) is not it: asking a hundred times would not help.
func Unusable(err error) bool {
	return errors.Is(err, ErrAnswer) || errors.Is(err, credits.ErrGetterFailed) || errors.Is(err, credits.ErrBadResponse)
}

const (
	maxAnswer  = 1 << 18
	maxList    = 100 // the most records a list getter gives
	maxSigners = 64
)

func badAnswer(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrAnswer}, args...)...)
}

// record reads the fields of one record in order; the first bad field is kept.
type record struct {
	f   []string
	i   int
	err error
}

// parseRecord splits s into exactly n fields.
func parseRecord(s string, n int) (*record, error) {
	if len(s) > maxAnswer {
		return nil, badAnswer("%d bytes", len(s))
	}
	f := strings.Split(s, "|")
	if len(f) != n {
		return nil, badAnswer("%d fields, want %d", len(f), n)
	}
	return &record{f: f}, nil
}

// lines splits a list answer into at most max records; "" is none.
func lines(s string, max int) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	if len(s) > maxAnswer {
		return nil, badAnswer("%d bytes", len(s))
	}
	l := strings.Split(s, "\n")
	if len(l) > max {
		return nil, badAnswer("%d records, at most %d", len(l), max)
	}
	return l, nil
}

func (r *record) next() string {
	s := r.f[r.i]
	r.i++
	return s
}

func (r *record) fail(what, s string) {
	if r.err == nil {
		r.err = badAnswer("field %d: %s %q", r.i, what, clip(s))
	}
}

// u64 is a canonical decimal of 0 to 2^63-1.
func (r *record) u64() uint64 {
	s := r.next()
	v, ok := decimal(s)
	if !ok || v > math.MaxInt64 {
		r.fail("integer", s)
		return 0
	}
	return v
}

// wide is a canonical decimal of any uint64 (the withdrawal id of a false claim).
func (r *record) wide() uint64 {
	s := r.next()
	v, ok := decimal(s)
	if !ok {
		r.fail("integer", s)
	}
	return v
}

func decimal(s string) (uint64, bool) {
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil && s == strconv.FormatUint(v, 10)
}

// i64 is u64 or -1 ("none").
func (r *record) i64() int64 {
	if r.f[r.i] == "-1" {
		r.i++
		return -1
	}
	return int64(r.u64())
}

// small is an integer of at most max.
func (r *record) small(max uint64) uint64 {
	s := r.f[r.i]
	v := r.u64()
	if v > max {
		r.fail("integer above the bound", s)
		return 0
	}
	return v
}

func (r *record) bit() bool { return r.small(1) == 1 }

// units is an amount in units of 10^-6 written as an integer (the relay fields of a record).
func (r *record) units() units.CsUSDC { return units.CsUSDC(r.u64()) }

// dec is an amount written with exactly 6 decimals.
func (r *record) dec() int64 {
	s := r.next()
	v, err := units.ParseCsUSDC(s)
	if err != nil || v.String() != s {
		r.fail("amount", s)
		return 0
	}
	return int64(v)
}

func (r *record) usdc() units.CsUSDC { return units.CsUSDC(r.dec()) }
func (r *record) cs() units.CS       { return units.CS(r.dec()) }

func (r *record) word() [32]byte {
	s := r.next()
	w, ok := hexWord(s)
	if !ok {
		r.fail("32 bytes", s)
	}
	return w
}

func (r *record) addr() common.Address {
	s := r.next()
	a, ok := address(s)
	if !ok {
		r.fail("address", s)
	}
	return a
}

// key is a Credits key in base58.
func (r *record) key() [32]byte {
	s := r.next()
	k, ok := base58Key(s)
	if !ok {
		r.fail("key", s)
	}
	return k
}

func hexWord(s string) (w [32]byte, ok bool) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != 32 || s != hexutil.Encode(b) {
		return w, false
	}
	return [32]byte(b), true
}

func address(s string) (a common.Address, ok bool) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != 20 || s != hexutil.Encode(b) {
		return a, false
	}
	return common.BytesToAddress(b), true
}

func base58Key(s string) (k [32]byte, ok bool) {
	// 32 bytes take at most 44 characters
	if len(s) > 44 {
		return k, false
	}
	b, err := base58.Decode(s)
	if err != nil || len(b) != 32 || base58.Encode(b) != s {
		return k, false
	}
	return [32]byte(b), true
}

// done returns the record's first error.
func (r *record) done() error { return r.err }

// parseOne parses a record of n fields with fill.
func parseOne[T any](s string, n int, fill func(r *record, v *T)) (v T, err error) {
	r, err := parseRecord(s, n)
	if err != nil {
		return v, err
	}
	fill(r, &v)
	if err := r.done(); err != nil {
		var zero T
		return zero, err
	}
	return v, nil
}

// parseList parses at most max records of n fields.
func parseList[T any](s string, max, n int, fill func(r *record, v *T)) ([]T, error) {
	l, err := lines(s, max)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(l))
	for _, line := range l {
		v, err := parseOne(line, n, fill)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
