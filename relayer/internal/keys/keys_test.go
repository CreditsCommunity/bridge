package keys

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"
)

func put(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// nodeKeyText is a throwaway key in the NodePrivate.txt format.
func nodeKeyText(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base58.Encode(priv), priv
}

func ecKeyText(t *testing.T) string {
	t.Helper()
	k, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(crypto.FromECDSA(k))
}

// leaks lists the spellings in which secret bytes could show up.
func leaks(secret []byte) []string {
	dec := strings.Trim(fmt.Sprint(secret[:6]), "[]")
	goSyntax := strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", secret[:4]), "[]byte{"), "}")
	d := new(big.Int).SetBytes(secret[:32])
	return []string{
		hex.EncodeToString(secret[:8]), strings.ToUpper(hex.EncodeToString(secret[:8])),
		base58.Encode(secret)[:12], dec, goSyntax, d.String()[:12],
		string(secret[:8]),
	}
}

func assertNoLeak(t *testing.T, what, out string, secret []byte) {
	t.Helper()
	for _, s := range leaks(secret) {
		if strings.Contains(out, s) {
			t.Errorf("%s prints key material: %q", what, out)
			return
		}
	}
}

// printAll renders v every way a log or an error could.
func printAll(t *testing.T, v any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range []string{"%v", "%+v", "%#v", "%x", "%X", "% x", "%s", "%q", "%d", "%08b"} {
		out[f] = fmt.Sprintf(f, v)
	}
	out["Sprint"] = fmt.Sprint(v)
	j, err := json.Marshal(v)
	if err != nil {
		t.Errorf("json: %v", err)
	}
	out["json"] = string(j)
	var text, js bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("k", "key", v)
	slog.New(slog.NewJSONHandler(&js, nil)).Info("k", "key", v)
	out["slog text"], out["slog json"] = text.String(), js.String()
	return out
}

func TestRejectsGroupReadable(t *testing.T) {
	dir := t.TempDir()
	node, _ := nodeKeyText(t)
	for _, tc := range []struct {
		name, body string
		load       func(string) error
	}{
		{"node", node, func(p string) error { _, err := LoadNodeKey(p); return err }},
		{"ec", ecKeyText(t), func(p string) error { _, err := LoadECKey(p); return err }},
	} {
		p := filepath.Join(dir, tc.name)
		for _, mode := range []os.FileMode{0o640, 0o604, 0o620, 0o610} {
			put(t, p, tc.body, mode)
			if err := tc.load(p); !errors.Is(err, ErrInsecureKeyFile) {
				t.Errorf("%s mode %o: %v", tc.name, mode, err)
			}
		}
		put(t, p, tc.body, 0o600)
		if err := tc.load(p); err != nil {
			t.Errorf("%s mode 0600: %v", tc.name, err)
		}
		link := p + ".link"
		if err := os.Symlink(p, link); err != nil {
			t.Fatal(err)
		}
		if err := tc.load(link); !errors.Is(err, ErrInsecureKeyFile) {
			t.Errorf("%s symlink: %v", tc.name, err)
		}
		if err := tc.load(dir); !errors.Is(err, ErrInsecureKeyFile) {
			t.Errorf("%s directory: %v", tc.name, err)
		}
		fifo := p + ".fifo"
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := tc.load(fifo); !errors.Is(err, ErrInsecureKeyFile) {
			t.Errorf("%s fifo: %v", tc.name, err)
		}
		if err := tc.load(p + ".absent"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s absent: %v", tc.name, err)
		}
	}
}

func TestGenerateIsExclusiveAnd0600(t *testing.T) {
	p := filepath.Join(t.TempDir(), "signer.key")
	old := syscall.Umask(0o277)
	k, err := GenerateECKey(p)
	syscall.Umask(old)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", info.Mode().Perm())
	}
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateECKey(p); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second generate: %v", err)
	}
	after, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(before, after) {
		t.Error("second generate changed the file")
	}
	link := p + ".link"
	if err := os.Symlink(p+".target", link); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateECKey(link); err == nil {
		t.Error("generate through a symlink: accepted")
	}
	loaded, err := LoadECKey(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Address() != k.Address() || k.Address() != crypto.PubkeyToAddress(k.Private().PublicKey) {
		t.Error("address changed on reload")
	}
}

func TestKeysNeverPrint(t *testing.T) {
	dir := t.TempDir()
	ec, err := GenerateECKey(filepath.Join(dir, "ec"))
	if err != nil {
		t.Fatal(err)
	}
	body, priv := nodeKeyText(t)
	put(t, filepath.Join(dir, "node"), body, 0o600)
	node, err := LoadNodeKey(filepath.Join(dir, "node"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, redacted string
		ptr, val       any
		secret         []byte
	}{
		{"ec", "ECKey(" + ec.Address().Hex() + ")", ec, *ec, crypto.FromECDSA(ec.Private())},
		{"node", "NodeKey(" + base58.Encode(priv[32:]) + ")", node, *node, priv.Seed()},
	} {
		for _, v := range []any{tc.ptr, tc.val} {
			for how, out := range printAll(t, v) {
				assertNoLeak(t, tc.name+" "+how, out, tc.secret)
				if !strings.Contains(out, tc.redacted) {
					t.Errorf("%s %s: %q, want %s", tc.name, how, out, tc.redacted)
				}
			}
		}
		// Unexported fields are printed by reflection, without the methods.
		type hidden struct{ p, v any }
		type typedEC struct {
			p *ECKey
			v ECKey
		}
		type typedNode struct {
			p *NodeKey
			v NodeKey
		}
		wrappers := []any{hidden{tc.ptr, tc.val}, &hidden{tc.ptr, tc.val}, []any{tc.ptr, tc.val}}
		if tc.name == "ec" {
			wrappers = append(wrappers, typedEC{ec, *ec}, &typedEC{ec, *ec})
		} else {
			wrappers = append(wrappers, typedNode{node, *node}, &typedNode{node, *node})
		}
		for _, w := range wrappers {
			for how, out := range printAll(t, w) {
				assertNoLeak(t, tc.name+" wrapped "+how, out, tc.secret)
			}
		}
	}
	var nilEC *ECKey
	var nilNode *NodeKey
	_ = fmt.Sprintf("%v %+v", nilEC, nilNode)
}

// A file that does not parse must not be quoted back in the error.
func TestParseErrorsDoNotQuoteTheFile(t *testing.T) {
	dir := t.TempDir()
	node, priv := nodeKeyText(t)
	ec := ecKeyText(t)
	other := append(bytes.Clone(priv[:32]), make([]byte, 32)...)
	loadNode := func(p string) error { _, err := LoadNodeKey(p); return err }
	loadEC := func(p string) error { _, err := LoadECKey(p); return err }
	for name, tc := range map[string]struct {
		body string
		load func(string) error
	}{
		"node empty":             {"", loadNode},
		"node bad digit":         {node[:len(node)-1] + "0", loadNode},
		"node short":             {base58.Encode(priv[:32]), loadNode},
		"node wrong public half": {base58.Encode(other), loadNode},
		"node too long":          {node + strings.Repeat(" ", 4096) + "x", loadNode},
		"node two lines":         {node + "\n" + node, loadNode},
		"ec empty":               {"", loadEC},
		"ec bad digit":           {ec[:63] + "z", loadEC},
		"ec short":               {ec[:62], loadEC},
		"ec long":                {ec + "00", loadEC},
		"ec zero":                {strings.Repeat("0", 64), loadEC},
		"ec above the order":     {strings.Repeat("f", 64), loadEC},
		"node key given as ec":   {node, loadEC},
		"ec key given as node":   {ec, loadNode},
	} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		put(t, p, tc.body, 0o600)
		err := tc.load(p)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		msg := strings.ReplaceAll(err.Error(), dir, "")
		for _, s := range []string{node[:8], ec[:8], "'0'", "'z'", "U+"} {
			if strings.Contains(msg, s) {
				t.Errorf("%s: error quotes the file: %q", name, msg)
			}
		}
	}
}

func TestSignDigestLowS(t *testing.T) {
	k, err := GenerateECKey(filepath.Join(t.TempDir(), "k"))
	if err != nil {
		t.Fatal(err)
	}
	half := new(big.Int).Rsh(crypto.S256().Params().N, 1)
	for i := 0; i < 200; i++ {
		d := crypto.Keccak256Hash([]byte{byte(i), byte(i >> 8)})
		sig, err := k.SignDigest(d)
		if err != nil {
			t.Fatal(err)
		}
		if s := new(big.Int).SetBytes(sig[32:64]); s.Cmp(half) > 0 {
			t.Fatalf("digest %d: high s", i)
		}
		if sig[64] != 27 && sig[64] != 28 {
			t.Fatalf("digest %d: v = %d", i, sig[64])
		}
		rec := sig
		rec[64] -= 27
		pub, err := crypto.SigToPub(d[:], rec[:])
		if err != nil || crypto.PubkeyToAddress(*pub) != k.Address() {
			t.Fatalf("digest %d: wrong signer (%v)", i, err)
		}
	}
}

// NodePrivate.txt is the base58 of the 64-byte libsodium secret: seed, then
// public key. The fixed seed is a test value.
func TestNodeKeyMatchesNodePrivateFormat(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	dir := t.TempDir()
	for i, body := range []string{base58.Encode(priv), base58.Encode(priv) + "\n", base58.Encode(priv) + "\r\n"} {
		p := filepath.Join(dir, fmt.Sprint(i))
		put(t, p, body, 0o600)
		k, err := LoadNodeKey(p)
		if err != nil {
			t.Fatal(err)
		}
		pub := k.Public()
		if !bytes.Equal(pub[:], priv[32:]) {
			t.Error("public key differs")
		}
		msg := []byte("message")
		if !ed25519.Verify(pub[:], msg, k.Sign(msg)) {
			t.Error("signature does not verify")
		}
		if want := "NodeKey(" + base58.Encode(priv[32:]) + ")"; k.String() != want {
			t.Errorf("String %s, want %s", k, want)
		}
	}
}
