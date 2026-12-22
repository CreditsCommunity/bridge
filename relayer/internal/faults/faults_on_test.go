//go:build faults

package faults

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	s, err := Parse("withhold=Burn,ExchangeDebits,crash-after-store=mint")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Has(Withhold) || s.Arg(Withhold) != "Burn,ExchangeDebits" {
		t.Errorf("withhold: %v %q", s.Has(Withhold), s.Arg(Withhold))
	}
	if !s.Has(CrashAfterStore) || s.Arg(CrashAfterStore) != "mint" {
		t.Errorf("crash-after-store: %v %q", s.Has(CrashAfterStore), s.Arg(CrashAfterStore))
	}
	if s.Has(Offline) || s.Arg(Offline) != "" {
		t.Error("offline is set")
	}
}

func TestParseValid(t *testing.T) {
	for in, want := range map[string]map[string]string{
		"":                             {},
		"wrong-mint":                   {WrongMint: ""},
		"false-claim":                  {FalseClaim: ""},
		"false-claim=collude,no-https": {FalseClaim: "collude", NoHTTPS: ""},
		"false-cert=ExchangeCredit":    {FalseCert: "ExchangeCredit"},
		"withhold=all,offline":         {Withhold: "all", Offline: ""},
		// a fault name ends the list before it, with or without an argument
		"withhold=Burn,Mint,divergent-digest,spurious-pause": {Withhold: "Burn,Mint", DivergentDigest: "", SpuriousPause: ""},
		"drop-copy=Attest,wrong-mint":                        {DropCopy: "Attest", WrongMint: ""},
		"crash-after-store=sign-Mint":                        {CrashAfterStore: "sign-Mint"},
	} {
		s, err := Parse(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		for _, n := range names {
			arg, has := want[n]
			if s.Has(n) != has || s.Arg(n) != arg {
				t.Errorf("%q: %s: got %v %q, want %v %q", in, n, s.Has(n), s.Arg(n), has, arg)
			}
		}
	}
}

// A mistake is an error that names the offending text; nothing is applied.
func TestParseRefuses(t *testing.T) {
	for in, offending := range map[string]string{
		"wrong-mnt":                   "wrong-mnt",
		"nope=1":                      "nope",
		"offline,no-htps":             "no-htps",
		"withhold=Burn,no-htps":       "no-htps",
		"withhold=Burn,nope=1":        "nope",
		"withhold=Brun":               "Brun",
		"withhold=all,Burn":           "all",
		"withhold":                    "withhold",
		"withhold=":                   "withhold",
		"false-cert":                  "false-cert",
		"false-cert=Burnt":            "Burnt",
		"false-cert=Burn,Mint":        "Burn,Mint",
		"false-claim=colude":          "colude",
		"drop-copy":                   "drop-copy",
		"drop-copy=Registry":          "Registry",
		"drop-copy=Atest":             "Atest",
		"crash-after-store":           "crash-after-store",
		"crash-after-store=mint,oops": "oops",
		"wrong-mint=2":                "wrong-mint",
		"offline=":                    "offline",
		"offline,offline":             "offline",
		"offline,":                    "empty",
		",offline":                    "empty",
		"Offline":                     "Offline",
	} {
		s, err := Parse(in)
		if err == nil || !strings.Contains(err.Error(), offending) {
			t.Errorf("%q: error %v, want one naming %q", in, err, offending)
		}
		for _, n := range names {
			if s.Has(n) {
				t.Errorf("%q: %s is set after an error", in, n)
			}
		}
	}
}

func TestZeroSet(t *testing.T) {
	var s Set
	if s.Has(Offline) || s.Arg(Offline) != "" {
		t.Error("the zero Set holds a fault")
	}
}
