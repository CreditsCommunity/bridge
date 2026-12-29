package pipeline_test

import (
	"os"
	"testing"
)

// TestMain puts every temporary directory of the package in memory where there is one (Linux, CI included): each
// write of the store and of the published files syncs, and these tests make hundreds of thousands. Without
// /dev/shm they use the usual one, only slower.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("/dev/shm", "relayer-pipeline-test-")
	if err == nil {
		err = os.Setenv("TMPDIR", dir)
	}
	code := m.Run()
	if err == nil {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}
