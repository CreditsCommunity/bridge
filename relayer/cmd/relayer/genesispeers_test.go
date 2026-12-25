package main

// genesis-sign compares its genesis with those the other founders published before it signs one for good (final review
// M-6).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/keys"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

const (
	nameHash = "-sign-genesis"
	hourMs   = 3_600_000
)

func hourOf(w *sim.World) uint64 { return uint64(w.NowMs()) / hourMs * hourMs }

// founderSigns has founder i publish the genesis of w after change, signed with by (nil: its own key), and gives its
// hash.
func founderSigns(t *testing.T, w *sim.World, i int, by *keys.ECKey,
	change func(*cert.GenesisValues, *[]cert.Member)) string {
	t.Helper()
	v, set, err := loops.DecodeGenesis(w.GenesisFact())
	must(t, err)
	v.T0 = hourOf(w)
	change(&v, &set)
	f, err := cert.NewGenesis(v, set, []string{"0.1.0"})
	must(t, err)
	if by == nil {
		by = w.Identities[i].Signer
	}
	sig, err := by.SignDigest(cert.Digest(w.ChainID(), f, w.Bridge(), v.Vault))
	must(t, err)
	dir := t.TempDir()
	p, err := publish.New(dir, w.ChainID(), w.Bridge())
	must(t, err)
	hash := f.StructHash(w.Bridge())
	must(t, p.PutCert(publish.CertFile{Type: f.Type.Name(), Key: f.Key(), StructHash: hexutil.Encode(hash[:]),
		Fields: f.FieldsText(), Payload: f.Payload, Signer: w.Identities[i].Signer.Address().Hex(),
		Signature: hexutil.Encode(sig[:])}))
	servedAt(w, i, serve(t, dir))
	return hexutil.Encode(hash[:])
}

// served are the URLs of the test servers, by world and node wallet: Registry takes https alone.
var served sync.Map

type servedKey struct {
	w    *sim.World
	node [32]byte
}

func servedAt(w *sim.World, i int, url string) {
	served.Store(servedKey{w, w.Identities[i].NodeWallet}, url)
}

// servedRegistry gives the records with those URLs in the place of their own.
type servedRegistry struct {
	contracts.Registry
	w *sim.World
}

func (r servedRegistry) Relayers(ctx context.Context) ([]contracts.Relayer, error) {
	list, err := r.Registry.Relayers(ctx)
	for i := range list {
		if url, ok := served.Load(servedKey{r.w, list[i].NodeWallet}); ok {
			list[i].SignatureURL = url.(string)
		}
	}
	return list, err
}

func same(*cert.GenesisValues, *[]cert.Member) {}

func hourBefore(v *cert.GenesisValues, _ *[]cert.Member) { v.T0 -= hourMs }

// signs runs genesis-sign, which must publish the genesis of hash.
func (r *rig) signs(t *testing.T, hash string, args ...string) string {
	t.Helper()
	if !slices.Contains(args, "-t0") {
		args = append(args, "-t0", thisHour(r.w))
	}
	out, err := r.run("genesis-sign", append(append(genesisArgs(r.w), "-yes"), args...)...)
	must(t, err)
	if f, ok := r.published(t); !ok || f.StructHash != hash {
		t.Fatalf("published %v %s, want %s\n%s", ok, f.StructHash, hash, out)
	}
	return out
}

func (r *rig) signsNothing(t *testing.T, args []string, words ...string) {
	t.Helper()
	refused(t, r, args, words...)
	if _, ok := r.published(t); ok {
		t.Fatal("published")
	}
}

func node(w *sim.World, i int) string {
	n := w.Identities[i].NodeWallet
	return base58.Encode(n[:])
}

func TestGenesisSignTakesTheT0OfTheFirst(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	first, second := newRig(t, w, 0), newRig(t, w, 1)
	_, err := first.run("genesis-sign", append(genesisArgs(w), "-yes", "-t0", thisHour(w))...)
	must(t, err)
	f, _ := first.published(t)
	t0 := hourOf(w)
	servedAt(w, 0, first.cfg.Publish.PublicURL)
	w.Advance(time.Hour)
	if hourOf(w) == t0 {
		t.Fatal("the same hour")
	}
	// a t0 of its own is another genesis, asked or not
	own := append(genesisArgs(w), "-t0", strconv.FormatUint(hourOf(w), 10))
	second.op.in = strings.NewReader("sign\n")
	second.signsNothing(t, own, f.StructHash, "t0", node(w, 0))
	second.signsNothing(t, append(own, "-yes"), f.StructHash, "t0")
	if out := second.out.String(); strings.Count(out, "genesis hash: 0x") != 1 || strings.Contains(out, "Type \"sign\"") {
		t.Fatal(out)
	}
	// without one, and asked, the t0 of the first is taken
	second.op.in = strings.NewReader("sign\n")
	out, err := second.run("genesis-sign", genesisArgs(w)...)
	must(t, err)
	if g, ok := second.published(t); !ok || g.StructHash != f.StructHash {
		t.Fatal("not the genesis of the first", ok, out)
	}
	if !strings.Contains(out, "t0 "+strconv.FormatUint(t0, 10)) || !strings.Contains(out, node(w, 0)) {
		t.Fatal("the t0 taken is not said:", out)
	}
}

func TestGenesisSignRefusesAnotherOfAFounder(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		field  string
		change func(*cert.GenesisValues, *[]cert.Member)
	}{
		"set 0": {"set 0", func(_ *cert.GenesisValues, set *[]cert.Member) {
			*set = (*set)[:2]
		}},
		"price":    {"conservative price", func(v *cert.GenesisValues, _ *[]cert.Member) { v.ConservativePrice++ }},
		"contract": {"Gov", func(v *cert.GenesisValues, _ *[]cert.Member) { v.Gov[0] ^= 1 }},
		"vault":    {"vault", func(v *cert.GenesisValues, _ *[]cert.Member) { v.Vault = common.Address{1} }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := activated(t, 3, []int{0, 1, 2})
			r := newRig(t, w, 0)
			theirs := founderSigns(t, w, 1, nil, c.change)
			ours := founderSigns(t, w, 2, nil, same)
			r.signsNothing(t, append(genesisArgs(w), "-yes", "-t0", thisHour(w)), theirs, ours, c.field, node(w, 1), nameHash)
		})
	}
}

// Who has not signed yet, or cannot be read, is named and holds nobody back.
func TestGenesisSignNamesTheFoundersItCannotRead(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	dead := httptest.NewServer(nil)
	dead.Close()
	servedAt(w, 1, dead.URL)
	servedAt(w, 2, serve(t, t.TempDir()))
	f := w.GenesisFact()
	hash := f.StructHash(w.Bridge())
	out := r.signs(t, hexutil.Encode(hash[:]))
	for _, line := range []string{node(w, 1) + ": could not be read", node(w, 2) + ": has published none"} {
		if !strings.Contains(out, line) {
			t.Fatalf("no %q in %s", line, out)
		}
	}
}

// A file that is no genesis signed by its founder is worth nothing.
func TestGenesisSignIgnoresAFileNotSignedByItsFounder(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	stranger, err := keys.GenerateECKey(filepath.Join(t.TempDir(), "key"))
	must(t, err)
	founderSigns(t, w, 1, stranger, hourBefore)
	junk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{\"fields\":\"\x1b[2J\"}"))
	}))
	t.Cleanup(junk.Close)
	servedAt(w, 2, junk.URL)
	f := w.GenesisFact()
	hash := f.StructHash(w.Bridge())
	out := r.signs(t, hexutil.Encode(hash[:]))
	if !strings.Contains(out, node(w, 1)+": not a genesis signed by it") || !strings.Contains(out, node(w, 2)+": ") ||
		strings.Contains(out, "\x1b") {
		t.Fatal(out)
	}
}

// A hostile founder can not hold the others back: naming the hash goes past what it published, also when its t0 is one
// that no genesis can have.
func TestGenesisSignGoesPastAHostileFounder(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*cert.GenesisValues, *[]cert.Member){
		"another hour":     hourBefore,
		"a future hour":    func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0 += 48 * hourMs },
		"no hour":          func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0++ },
		"too long ago":     func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0 -= 24 * 30 * hourMs },
		"another contract": func(v *cert.GenesisValues, _ *[]cert.Member) { v.Mint[0] ^= 1 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := activated(t, 3, []int{0, 1, 2})
			r := newRig(t, w, 0)
			theirs := founderSigns(t, w, 1, nil, change)
			good := founderSigns(t, w, 2, nil, same)
			args := append(genesisArgs(w), "-yes", "-t0", strconv.FormatUint(hourOf(w), 10))
			r.signsNothing(t, args, theirs, good)
			// the flag names one hash, not any
			r.signsNothing(t, append(args, nameHash, "0x"+strings.Repeat("11", 32)), "not the one named")
			r.signsNothing(t, append(args, nameHash, "yes"), nameHash)
			// the named genesis gives the t0 too
			if out := r.signs(t, good, nameHash, good); !strings.Contains(out, theirs) {
				t.Fatal("the other genesis is not shown:", out)
			}
		})
	}
}

// A t0 that no genesis can have is not taken, also from the only founder that signed: the refusal still shows both.
func TestGenesisSignTakesNoImpossibleT0(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*cert.GenesisValues, *[]cert.Member){
		"a future hour": func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0 += 48 * hourMs },
		"no hour":       func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0++ },
		"too long ago":  func(v *cert.GenesisValues, _ *[]cert.Member) { v.T0 -= 24 * 30 * hourMs },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := activated(t, 3, []int{0, 1, 2})
			r := newRig(t, w, 0)
			servedAt(w, 2, serve(t, t.TempDir()))
			ours := w.GenesisFact()
			hash := ours.StructHash(w.Bridge())
			theirs := founderSigns(t, w, 1, nil, change)
			r.op.in = strings.NewReader("sign\n")
			r.signsNothing(t, genesisArgs(w), theirs, hexutil.Encode(hash[:]), "t0")
			r.signs(t, hexutil.Encode(hash[:]), nameHash, hexutil.Encode(hash[:]))
		})
	}
}

// Once signed there is nothing left to compare: the same genesis is written again, whatever another founder shows.
func TestGenesisSignWritesTheSignedOneAgain(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	good := founderSigns(t, w, 2, nil, same)
	r.signs(t, good)
	theirs := founderSigns(t, w, 1, nil, hourBefore)
	if out := r.signs(t, good); !strings.Contains(out, theirs) {
		t.Fatal(out)
	}
}

// Only the agreed founders count where the configuration lists them.
func TestGenesisSignAsksTheListedFounders(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	founderSigns(t, w, 2, nil, hourBefore)
	good := founderSigns(t, w, 1, nil, same)
	r.cfg.Relayer.Founders = []string{node(w, 0), node(w, 1)}
	if out := r.signs(t, good); strings.Contains(out, node(w, 2)+": ") {
		t.Fatal(out)
	}
}

// One that signs while the question is open is seen too.
func TestGenesisSignLooksAgainAfterTheQuestion(t *testing.T) {
	t.Parallel()
	w := activated(t, 3, []int{0, 1, 2})
	r := newRig(t, w, 0)
	r.op.in = lateAnswer{func() { founderSigns(t, w, 1, nil, hourBefore) }}
	r.signsNothing(t, genesisArgs(w), "t0", node(w, 1))
}

type lateAnswer struct{ before func() }

func (l lateAnswer) Read(p []byte) (int, error) {
	l.before()
	return copy(p, "sign\n"), nil
}
