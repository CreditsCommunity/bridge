package contracts

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The adapters against the tables of contracts/credits/README.md "Relayer interface".

type reference struct {
	methods map[string]map[string][]string // contract ("" every contract) -> method -> parameter types
	timed   map[string][]string            // contract -> getters that read the block time
}

var (
	rowRE    = regexp.MustCompile("^\\| `([a-zA-Z0-9]+)\\(([^)]*)\\)` \\|")
	tickedRE = regexp.MustCompile("`([A-Za-z]+)`")
)

func parseReference(t *testing.T) reference {
	t.Helper()
	b, err := os.ReadFile("../../../contracts/credits/README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, s, ok := strings.Cut(string(b), "\n## Relayer interface\n")
	if !ok {
		t.Fatal("no Relayer interface")
	}
	s, _, _ = strings.Cut(s, "\n## ")
	ref := reference{methods: map[string]map[string][]string{}, timed: map[string][]string{}}
	section, inTable := "", false
	for _, line := range strings.Split(s, "\n") {
		switch {
		case strings.HasPrefix(line, "### Methods every contract has"):
			section, inTable = "", true
		case strings.HasPrefix(line, "#### "):
			section, inTable = strings.Fields(line)[1], true
		case strings.HasPrefix(line, "### "):
			inTable = false
		}
		m := rowRE.FindStringSubmatch(line)
		if !inTable || m == nil {
			continue
		}
		types := []string{}
		for _, p := range strings.Split(m[2], ",") {
			if f := strings.Fields(p); len(f) == 2 {
				types = append(types, f[0])
			} else if len(f) != 0 {
				t.Fatalf("parameter %q of %s", p, m[1])
			}
		}
		if ref.methods[section] == nil {
			ref.methods[section] = map[string][]string{}
		}
		ref.methods[section][m[1]] = types
	}
	if len(ref.methods) != 11 {
		t.Fatalf("%d tables", len(ref.methods))
	}

	_, block, ok := strings.Cut(s, "- **Block time.**")
	if !ok {
		t.Fatal("no block-time list")
	}
	_, block, ok = strings.Cut(block, "These are ")
	if !ok {
		t.Fatal("no block-time list")
	}
	block, _, _ = strings.Cut(block, ". Send such a call")
	parts := strings.Split(strings.Join(strings.Fields(block), " "), "; ")
	if parts[0] != "`getTime` in every contract" {
		t.Fatalf("first part %q", parts[0])
	}
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		ref.timed[target.String()] = []string{"getTime"}
	}
	for _, part := range parts[1:] {
		name, rest, _ := strings.Cut(part, " ")
		if ref.timed[name] == nil {
			t.Fatalf("part %q", part)
		}
		rest = strings.Replace(rest, "`getCertDone` for `BandDay` only", "`getCertDoneBandDay`", 1)
		for _, m := range tickedRE.FindAllStringSubmatch(rest, -1) {
			ref.timed[name] = append(ref.timed[name], strings.Replace(m[1], "getCertDoneBandDay", "getCertDone:BandDay", 1))
		}
	}
	return ref
}

func TestTimedGetterListMatchesReference(t *testing.T) {
	ref := parseReference(t)
	for target := cert.TargetToken; target <= cert.TargetRewards; target++ {
		want, got := slices.Clone(ref.timed[target.String()]), slices.Clone(TimedGetters[target])
		sort.Strings(want)
		sort.Strings(got)
		if !slices.Equal(want, got) {
			t.Errorf("%s: TimedGetters %v, the reference %v", target, got, want)
		}
	}
}

// ---- every method of every adapter, called once ---------------------------------------------------------------------

type made struct {
	target cert.Target
	method string
	params []*general.Variant
	plain  bool // a free getter (forgetNewState true)
}

// sample is an argument for a method of an adapter; a type without one fails the test.
func sample(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	f := signedOf(t, relayOf(t, "Burn"))
	v := map[reflect.Type]any{
		reflect.TypeFor[uint64]():          uint64(1),
		reflect.TypeFor[uint32]():          uint32(1),
		reflect.TypeFor[uint8]():           uint8(1),
		reflect.TypeFor[int]():             1,
		reflect.TypeFor[int64]():           int64(-1),
		reflect.TypeFor[bool]():            true,
		reflect.TypeFor[string]():          "conditions",
		reflect.TypeFor[[]string]():        []string{"1"},
		reflect.TypeFor[[32]byte]():        [32]byte{1},
		reflect.TypeFor[[65]byte]():        sigN(1),
		reflect.TypeFor[[][65]byte]():      [][65]byte{sigN(1)},
		reflect.TypeFor[[]byte]():          make([]byte, 65),
		reflect.TypeFor[common.Address]():  common.Address{1},
		reflect.TypeFor[units.CS]():        units.CS(1_000_000),
		reflect.TypeFor[units.CsUSDC]():    units.CsUSDC(1_000_000),
		reflect.TypeFor[cert.Type]():       cert.Burn,
		reflect.TypeFor[cert.Signed]():     f,
		reflect.TypeFor[[]cert.Signed]():   []cert.Signed{f}, // of Burn; everyCall gives Mint's methods theirs
		reflect.TypeFor[cert.Fact]():       mintFact(t).Fact,
		reflect.TypeFor[Application]():     Application{},
		reflect.TypeFor[BindArgs]():        BindArgs{},
		reflect.TypeFor[context.Context](): context.Background(),
	}
	if x, ok := v[typ]; ok {
		return reflect.ValueOf(x)
	}
	if typ.Kind() == reflect.Struct || typ.Kind() == reflect.Pointer {
		return reflect.Zero(typ)
	}
	t.Fatalf("no sample of %s", typ)
	return reflect.Value{}
}

// methodsWithoutCall are those that send nothing: the block time is the node's; the others have no getter.
var methodsWithoutCall = map[string]bool{"Time": true, "Registry.Params": true, "Gov.Params": true,
	"Tally.VotersAttestation": true,
	// only Token, Mint, Custody and Exchange have getCertsDone (spec 5.2)
	"Bonds.CertsDone": true, "Registry.CertsDone": true, "Attest.CertsDone": true, "Tally.CertsDone": true,
	"Rewards.CertsDone": true, "Gov.CertsDone": true}

// specMethods are the getters of spec revision 9.19 that the reference of contracts/credits/README.md does not list
// yet: held to the spec's parameters until it does.
var specMethods = map[string][]string{"getCertsDone": {"String", "String"}, "getMintsFrom": {"long", "int"}}

// everyCall runs every method of the ten interfaces (every certificate type where one is taken) against a stub that
// answers the getters with the contract's own fixtures, and returns what was asked of the node.
func everyCall(t *testing.T) []made {
	t.Helper()
	h, n := newStub(t)
	addr := func(target cert.Target) [32]byte { return [32]byte{0xee, byte(target)} }
	var fail []string
	h.setFlow(func(tx *api.Transaction) *api.TransactionFlowResult_ {
		var target cert.Target
		for x := cert.TargetToken; x <= cert.TargetRewards; x++ {
			a := addr(x)
			if string(tx.Target) == string(a[:]) {
				target = x
			}
		}
		if tx.SmartContract == nil {
			return nil
		}
		method := tx.SmartContract.Method
		// a plain read of a timed getter answers as a real node: the failure text as a value
		if tx.SmartContract.ForgetNewState && slices.Contains(TimedGetters[target], method) {
			fail = append(fail, target.String()+"."+method)
			return success(str("Credits Node error: Failure: "))
		}
		if _, err := os.Stat("testdata/" + strings.ToLower(target.String()) + "/" + method + ".txt"); err != nil {
			return nil
		}
		for _, l := range getterLines(t, strings.ToLower(target.String()), method) {
			if s, ok := l.Ret.(string); ok && s != "" {
				return success(str(s))
			}
		}
		return nil
	})
	f := maxFee()
	tr := WithTimed(NewTimedReader(n, signer, f, &memStore{}, 1_000_000, nil))
	ten := Ten{
		Token:    NewToken(n, signer, addr(cert.TargetToken), f, tr),
		Mint:     NewMint(n, signer, addr(cert.TargetMint), f, tr),
		Custody:  NewCustody(n, signer, addr(cert.TargetCustody), f, tr),
		Bonds:    NewBonds(n, signer, addr(cert.TargetBonds), f, tr),
		Exchange: NewExchange(n, signer, addr(cert.TargetExchange), f, tr),
		Registry: NewRegistry(n, signer, addr(cert.TargetRegistry), f, tr),
		Attest:   NewAttest(n, signer, addr(cert.TargetAttest), f, tr),
		Tally:    NewTally(n, signer, addr(cert.TargetTally), f, tr),
		Rewards:  NewRewards(n, signer, addr(cert.TargetRewards), f, tr),
		Gov:      NewGov(n, signer, addr(cert.TargetGov), f, tr),
	}
	var out []made
	v := reflect.ValueOf(ten)
	for i := 0; i < v.NumField(); i++ {
		name := v.Type().Field(i).Name
		iface := v.Type().Field(i).Type
		target := cert.Target(0)
		for x := cert.TargetToken; x <= cert.TargetRewards; x++ {
			if x.String() == name {
				target = x
			}
		}
		for j := 0; j < iface.NumMethod(); j++ {
			m := iface.Method(j)
			fn := v.Field(i).Elem().MethodByName(m.Name)
			args := []reflect.Value{}
			variants := [][]reflect.Value{}
			types := -1
			for k := 0; k < m.Type.NumIn(); k++ {
				args = append(args, sample(t, m.Type.In(k)))
				if m.Type.In(k) == reflect.TypeFor[[]cert.Signed]() && (m.Name == "MintMany" || m.Name == "ReportMany") {
					args[k] = reflect.ValueOf([]cert.Signed{mintFact(t)})
				}
				if m.Type.In(k) == reflect.TypeFor[cert.Type]() {
					types = k
				}
			}
			if types < 0 {
				variants = append(variants, args)
			} else {
				for c := range cert.TypeStrings {
					a := slices.Clone(args)
					a[types] = reflect.ValueOf(cert.Type(c))
					variants = append(variants, a)
				}
			}
			count := 0
			for _, a := range variants {
				sent, read := len(h.sentCalls()), len(h.readCalls())
				fn.Call(a)
				for _, tx := range append(h.sentCalls()[sent:], h.readCalls()[read:]...) {
					if tx.SmartContract == nil {
						count++ // a transfer to the payable method
						continue
					}
					count++
					out = append(out, made{target, tx.SmartContract.Method, tx.SmartContract.Params,
						tx.SmartContract.ForgetNewState})
				}
			}
			if count == 0 && !methodsWithoutCall[m.Name] && !methodsWithoutCall[name+"."+m.Name] {
				t.Errorf("%s.%s asked nothing of the node: give it a usable sample", name, m.Name)
			}
		}
	}
	if len(fail) != 0 {
		t.Errorf("timed getters read as plain getters: %v", fail)
	}
	return out
}

func javaType(v *general.Variant) string {
	switch {
	case v.VString != nil:
		return "String"
	case v.VLong != nil:
		return "long"
	case v.VInt != nil:
		return "int"
	case v.VBoolean != nil:
		return "boolean"
	case v.VBigDecimal != nil:
		return "BigDecimal"
	}
	return fmt.Sprintf("%v", v)
}

func TestAdapterMatchesInterfaceReference(t *testing.T) {
	ref := parseReference(t)
	calls := everyCall(t)
	seen := map[cert.Target]bool{}
	bad := map[string]bool{}
	for _, c := range calls {
		seen[c.target] = true
		want, ok := ref.methods[c.target.String()][c.method]
		if !ok {
			want, ok = ref.methods[""][c.method]
		}
		if !ok {
			want, ok = specMethods[c.method]
		}
		got := []string{}
		for _, p := range c.params {
			got = append(got, javaType(p))
		}
		switch {
		case !ok:
			bad[fmt.Sprintf("%s.%s is not in the reference", c.target, c.method)] = true
		case !slices.Equal(got, want):
			bad[fmt.Sprintf("%s.%s called with %v, the reference has %v", c.target, c.method, got, want)] = true
		}
	}
	for m := range bad {
		t.Error(m)
	}
	if len(seen) != 10 {
		t.Fatal("contracts covered", len(seen))
	}
}

func TestTimedGettersNeverPlain(t *testing.T) {
	calls := everyCall(t)
	paid := map[string]bool{}
	for _, c := range calls {
		if c.target == cert.TargetExchange && c.method == "getCertDone" && c.plain && *c.params[0].VString == "BandDay" {
			t.Error("Exchange.getCertDone of BandDay read as a plain getter")
		}
		if slices.Contains(TimedGetters[c.target], c.method) {
			if c.plain {
				t.Errorf("%s.%s read as a plain getter", c.target, c.method)
			}
			paid[c.target.String()+"."+c.method] = true
		}
	}
	for _, m := range []string{"Token.getPause", "Exchange.getMarket", "Exchange.getBandDay", "Exchange.getCreditWindow",
		"Attest.getConditions", "Attest.getTrust", "Attest.getReportDays", "Tally.getApplication", "Gov.getProposal",
		"Gov.getSlash"} {
		if !paid[m] {
			t.Errorf("%s was never read", m)
		}
	}
}

// readCalls are the plain getters run.
func (h *stub) readCalls() []*api.Transaction {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*api.Transaction(nil), h.read...)
}
