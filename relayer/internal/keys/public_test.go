package keys

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestPublicFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RelayerSignerPublic.txt")
	a := common.HexToAddress("0x00000000000000000000000000000000000000aB")
	if _, err := ReadPublic(p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := WritePublic(p, a); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(p)
	if err != nil || string(text) != a.Hex()+"\n" {
		t.Fatalf("%q %v", text, err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	if got, err := ReadPublic(p); err != nil || got != a {
		t.Fatal(got, err)
	}
	// never over an existing file, and no temporary file left behind
	if err := WritePublic(p, common.Address{1}); err == nil {
		t.Fatal("replaced")
	}
	if got, _ := ReadPublic(p); got != a {
		t.Fatal("changed")
	}
	if list, _ := os.ReadDir(dir); len(list) != 1 {
		t.Fatal(list)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPublic(p); !errors.Is(err, ErrInsecureKeyFile) {
		t.Fatal(err)
	}
	put(t, p, "0x12\n", 0o600)
	if _, err := ReadPublic(p); err == nil {
		t.Fatal("not an address taken")
	}
}

func TestPublicPath(t *testing.T) {
	for private, want := range map[string]string{
		"/k/RelayerSignerPrivate.txt": "/k/RelayerSignerPublic.txt",
		"/k/RelayerGasPrivate.txt":    "/k/RelayerGasPublic.txt",
		"/Private/signer.key":         "",
	} {
		got, ok := PublicPath(private)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", private, got, ok)
		}
	}
}
