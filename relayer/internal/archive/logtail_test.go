package archive

import (
	"os"
	"path/filepath"
	"testing"
)

// The executor's log lies in its working directory, where the executor may put anything: what the relayer quotes
// from it is the file it opened itself.
func TestLogTailDoesNotFollowWhatTheExecutorPutsThere(t *testing.T) {
	dir := t.TempDir()
	secret, path := filepath.Join(dir, "key"), filepath.Join(dir, "executor.log")
	must(t, os.WriteFile(secret, []byte("secret"), 0o600))
	log, err := os.Create(path)
	must(t, err)
	defer log.Close()
	_, err = log.WriteString("it said this")
	must(t, err)
	must(t, os.Remove(path))
	must(t, os.Symlink(secret, path))
	if got := logTail(log); got != "it said this" {
		t.Errorf("quoted %q", got)
	}
}
