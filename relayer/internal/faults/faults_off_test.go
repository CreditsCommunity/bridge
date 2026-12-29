//go:build !faults

package faults

import (
	"go/build"
	"os"
	"slices"
	"testing"
	"unsafe"
)

var allFaults = []string{WrongMint, FalseClaim, FalseCert, Withhold, NoHTTPS, DropCopy, DivergentDigest,
	SpuriousPause, CrashAfterStore, Offline}

func TestOffAlwaysFalse(t *testing.T) {
	if !slices.Equal(allFaults, names) {
		t.Fatalf("names = %v", names)
	}
	every := "wrong-mint,false-claim=collude,false-cert=Burn,withhold=all,no-https,drop-copy=Attest," +
		"divergent-digest,spurious-pause,crash-after-store=mint,offline"
	for _, env := range []string{every, "nope", ""} {
		t.Setenv("RELAYER_FAULTS", env)
		s, err := Parse(os.Getenv("RELAYER_FAULTS"))
		if err != nil {
			t.Fatalf("%q: %v", env, err)
		}
		for _, n := range allFaults {
			if s.Has(n) || s.Arg(n) != "" {
				t.Errorf("%q: %s is reachable", env, n)
			}
		}
	}
}

// Without the tag there is no state a fault could be held in, and the parser is not in the build.
func TestOffHasNoFaultCode(t *testing.T) {
	if size := unsafe.Sizeof(Set{}); size != 0 {
		t.Errorf("Set holds %d bytes", size)
	}
	p, err := build.Default.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"faults.go", "faults_off.go"}; !slices.Equal(p.GoFiles, want) {
		t.Errorf("untagged build holds %v, want %v", p.GoFiles, want)
	}
}
