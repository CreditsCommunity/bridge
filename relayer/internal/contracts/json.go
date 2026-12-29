package contracts

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The compact JSON of Registry, Rewards and Gov, as strict as the `|` text (text.go): every key present once and no
// other, every number a canonical integer, every size bounded. encoding/json alone takes missing keys, duplicates and
// keys of another case, so an object is read token by token.

// jobj reads the fields of one object; the first bad field is kept.
type jobj struct {
	m   map[string]json.RawMessage
	err error
}

// object reads s, an object with every key of required and, of any other, only those of optional.
func object(s []byte, required []string, optional ...string) (*jobj, error) {
	if len(s) > maxAnswer {
		return nil, badAnswer("%d bytes", len(s))
	}
	d := json.NewDecoder(bytes.NewReader(s))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, badAnswer("JSON: not an object")
	}
	allowed := make(map[string]bool, len(required)+len(optional))
	for _, k := range required {
		allowed[k] = true
	}
	for _, k := range optional {
		allowed[k] = true
	}
	o := &jobj{m: make(map[string]json.RawMessage, len(allowed))}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || !allowed[key] || o.m[key] != nil {
			return nil, badAnswer("JSON: key %q unknown or repeated", clip(key))
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, badAnswer("JSON: %v", err)
		}
		o.m[key] = v
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.InputOffset() != int64(len(s)) {
		return nil, badAnswer("JSON: not one object")
	}
	for _, k := range required {
		if o.m[k] == nil {
			return nil, badAnswer("JSON: no key %q", k)
		}
	}
	return o, nil
}

// array reads an array of at most max values.
func array(s []byte, max int) ([]json.RawMessage, error) {
	if len(s) > maxAnswer {
		return nil, badAnswer("%d bytes", len(s))
	}
	var out []json.RawMessage
	if len(s) == 0 || s[0] != '[' || json.Unmarshal(s, &out) != nil || s[len(s)-1] != ']' {
		return nil, badAnswer("JSON: not an array")
	}
	if len(out) > max {
		return nil, badAnswer("%d records, at most %d", len(out), max)
	}
	return out, nil
}

func (o *jobj) done() error { return o.err }

func (o *jobj) fail(key, what string) {
	if o.err == nil {
		o.err = badAnswer("%s: %s %q", key, what, clip(string(o.m[key])))
	}
}

// u64 is a canonical integer of 0 to 2^63-1.
func (o *jobj) u64(key string) uint64 {
	v, ok := decimal(string(o.m[key]))
	if !ok || v > math.MaxInt64 {
		o.fail(key, "integer")
		return 0
	}
	return v
}

func (o *jobj) ms(key string) int64 { return int64(o.u64(key)) }

// i64 is u64 or -1 ("none").
func (o *jobj) i64(key string) int64 {
	if string(o.m[key]) == "-1" {
		return -1
	}
	return o.ms(key)
}

func (o *jobj) small(key string, max uint64) uint64 {
	v := o.u64(key)
	if v > max {
		o.fail(key, "integer above the bound")
		return 0
	}
	return v
}

func (o *jobj) bit(key string) bool { return o.small(key, 1) == 1 }

func (o *jobj) boolean(key string) bool {
	switch string(o.m[key]) {
	case "true":
		return true
	case "false":
		return false
	}
	o.fail(key, "boolean")
	return false
}

func jsonString(v []byte) (string, bool) {
	var s string
	if len(v) == 0 || v[0] != '"' || json.Unmarshal(v, &s) != nil {
		return "", false
	}
	return s, true
}

// str is a string of at most max bytes.
func (o *jobj) str(key string, max int) string {
	s, ok := jsonString(o.m[key])
	if !ok || len(s) > max {
		o.fail(key, "string")
		return ""
	}
	return s
}

// oneOf is a string of names, answered as its index.
func (o *jobj) oneOf(key string, names []string) int {
	s := o.str(key, 64)
	for i, n := range names {
		if n != "" && s == n {
			return i
		}
	}
	o.fail(key, "word")
	return 0
}

func (o *jobj) word(key string) [32]byte {
	w, ok := hexWord(o.str(key, 66))
	if !ok {
		o.fail(key, "32 bytes")
	}
	return w
}

func (o *jobj) addr(key string) common.Address {
	a, ok := address(o.str(key, 42))
	if !ok {
		o.fail(key, "address")
	}
	return a
}

func (o *jobj) key(name string) [32]byte {
	k, ok := base58Key(o.str(name, 44))
	if !ok {
		o.fail(name, "key")
	}
	return k
}

// sig is 0x + 130 lowercase hex.
func sigText(s string) (sig [65]byte, ok bool) {
	b, err := hexutil.Decode(s)
	if err != nil || len(b) != 65 || s != hexutil.Encode(b) {
		return sig, false
	}
	return [65]byte(b), true
}

func (o *jobj) sig(key string) [65]byte {
	s, ok := sigText(o.str(key, 132))
	if !ok {
		o.fail(key, "signature")
	}
	return s
}

// amount6 is a string of an amount with exactly 6 decimals.
func (o *jobj) amount6(key string) int64 {
	s := o.str(key, 32)
	v, err := units.ParseCsUSDC(s)
	if err != nil || v.String() != s {
		o.fail(key, "amount")
		return 0
	}
	return int64(v)
}

// integerText is a string of a canonical non-negative integer of at most 40 digits.
func integerText(s string) bool {
	return s != "" && len(s) <= 40 && strings.Trim(s, "0123456789") == "" && (s == "0" || s[0] != '0')
}

// list reads a field that is an array of at most max values.
func (o *jobj) list(key string, max int) []json.RawMessage {
	a, err := array(o.m[key], max)
	if err != nil && o.err == nil {
		o.err = err
	}
	return a
}
