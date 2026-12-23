//go:build faults

package faults

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

// Built says whether this build can switch faults on.
const Built = true

// Set is the faults that are switched on, each with its argument. The zero Set has none.
type Set struct{ args map[string]string }

// Has reports whether the fault is on.
func (s Set) Has(name string) bool {
	_, ok := s.args[name]
	return ok
}

// Arg is the fault's argument, empty if it has none or is off.
func (s Set) Arg(name string) string { return s.args[name] }

// Parse reads the value of RELAYER_FAULTS. Anything it does not understand (a fault name, an argument, an empty
// entry, a fault twice) is an error and gives an empty Set: a misspelt fault must not leave a test running
// with an honest relayer.
func Parse(s string) (Set, error) {
	if s == "" {
		return Set{}, nil
	}
	args := map[string]string{}
	valued := map[string]bool{} // written with "="
	last := ""
	for _, tok := range strings.Split(s, ",") {
		name, arg, hasArg := strings.Cut(tok, "=")
		switch {
		case tok == "":
			return Set{}, errors.New("faults: empty entry")
		case hasArg || slices.Contains(names, name):
			if !slices.Contains(names, name) {
				return Set{}, fmt.Errorf("faults: unknown fault %q", name)
			}
			if _, dup := args[name]; dup {
				return Set{}, fmt.Errorf("faults: %q is given twice", name)
			}
			args[name], valued[name], last = arg, hasArg, name
		case valued[last]:
			args[last] += "," + tok
		default:
			return Set{}, fmt.Errorf("faults: unknown fault %q", tok)
		}
	}
	for name, arg := range args {
		if err := check(name, arg, valued[name]); err != nil {
			return Set{}, err
		}
	}
	return Set{args}, nil
}

// check refuses an argument the fault cannot use.
func check(name, arg string, valued bool) error {
	refuse := func(want string) error { return fmt.Errorf("faults: %s: argument %q, want %s", name, arg, want) }
	if valued && arg == "" {
		return refuse("a value after \"=\"")
	}
	switch name {
	case FalseClaim:
		if arg != "" && arg != "collude" {
			return refuse("none or collude")
		}
	case FalseCert:
		if !isType(arg) {
			return refuse("a certificate type name")
		}
	case Withhold:
		if arg == "all" {
			return nil
		}
		for _, t := range strings.Split(arg, ",") {
			if !isType(t) {
				return fmt.Errorf("faults: %s: %q is not a certificate type name (or give all alone)", name, t)
			}
		}
	case DropCopy:
		copies := cert.Targets(cert.Fact{Type: cert.SignerSet})
		if !slices.ContainsFunc(copies, func(t cert.Target) bool { return t.String() == arg }) {
			return refuse("a contract that holds a copy of the signer set")
		}
	case CrashAfterStore:
		if arg == "" || strings.Contains(arg, ",") {
			return refuse("one action")
		}
	default:
		if valued {
			return refuse("no argument")
		}
	}
	return nil
}

func isType(name string) bool {
	for i := range cert.TypeStrings {
		if cert.Type(i).Name() == name {
			return true
		}
	}
	return false
}
