package harness

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/core/types"
)

// The relayers ask for blocks of the hours and days before now: the chain has that history, and its clock is now.
func TestAnvilHasHistoryAndIsOnTime(t *testing.T) {
	if _, err := exec.LookPath("anvil"); err != nil {
		t.Skip("no anvil on PATH")
	}
	ctx := context.Background()
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := startAnvil(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	block := func(tag string) (h *types.Header) {
		if err := a.call(ctx, &h, "eth_getBlockByNumber", tag, false); err != nil {
			t.Fatal(err)
		}
		return h
	}
	time.Sleep(3 * time.Second)
	if age := time.Since(time.Unix(int64(block("0x0").Time), 0)); age < 72*time.Hour {
		t.Fatalf("the chain starts %s ago", age)
	}
	if off := time.Since(time.Unix(int64(block("latest").Time), 0)); off.Abs() > 5*time.Second {
		t.Fatalf("the latest block is %s off now", off)
	}
}

// A jump moves the chain by what was asked and no more: the harness node moves by the same, and a chain that gains a
// few seconds each time is soon further ahead of the node than a relayer takes.
func TestAnvilAdvancesByWhatIsAsked(t *testing.T) {
	if _, err := exec.LookPath("anvil"); err != nil {
		t.Skip("no anvil on PATH")
	}
	ctx := context.Background()
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := startAnvil(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	const jumps = 30
	for range jumps {
		if err := a.advance(ctx, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * time.Second)
	var h *types.Header
	if err := a.call(ctx, &h, "eth_getBlockByNumber", "latest", false); err != nil {
		t.Fatal(err)
	}
	if off := time.Unix(int64(h.Time), 0).Sub(time.Now().Add(jumps * time.Hour)); off.Abs() > 5*time.Second {
		t.Fatalf("after %d jumps of an hour the latest block is %s off", jumps, off)
	}
}
