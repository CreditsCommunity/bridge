package version

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func TestVersionHashIsExecutableHash(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(data)
	got, err := Hash()
	if err != nil {
		t.Fatal(err)
	}
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("Hash() = %s, the executable's sha256 is %x", got, want)
	}
	if Tag == "" {
		t.Fatal("no tag")
	}
}
