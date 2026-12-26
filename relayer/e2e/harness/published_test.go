package harness

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Run 51967821476: open.json was read as the certificate "open", and no attack was judged.
func TestOpenSignaturesAreNoCertificate(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"12.json", "open.json", "7.json", "9.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := certFiles(dir)
	if want := []string{filepath.Join(dir, "12.json"), filepath.Join(dir, "7.json")}; err != nil || !slices.Equal(files, want) {
		t.Fatal(files, err)
	}
}
