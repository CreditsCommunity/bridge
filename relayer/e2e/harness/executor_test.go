package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A program that answers the two signals as the harness node does.
const fakeNode = `n=0
trap 'n=$((n+1)); echo "EXECUTOR {\"runs\": $((n*10)), \"gets\": 4, \"getSeconds\": 0.5, \"runsSinceStart\": 3, \"restarts\": $n}"' USR2
trap 'sleep 0.2; echo "EXECUTOR restarted in 1.5 s"' USR1
echo ready
while :; do sleep 0.05; done`

func fakeEnv(t *testing.T) *Env {
	e := &Env{Work: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(e.Work, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	var err error
	if e.node, err = start("", nil, filepath.Join(e.Work, "logs", "node.log"), "ready", "bash", "-c", fakeNode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.node.Kill)
	return e
}

func TestTheHarnessNodeSaysWhatItsExecutorRan(t *testing.T) {
	e := fakeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i := 1; i <= 2; i++ {
		c, err := e.CountExecutor(ctx)
		want := ExecutorCount{Runs: 10 * i, Gets: 4, GetSeconds: 0.5, RunsSinceStart: 3, Restarts: i}
		if err != nil || c != want {
			t.Fatal(i, c, err)
		}
	}
}

func TestAFreshExecutorOnlyWhenAskedFor(t *testing.T) {
	e := fakeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	t.Setenv("E2E_FRESH_EXECUTOR", "")
	if did, err := e.FreshExecutor(ctx); did || err != nil {
		t.Fatal("by default the executor stays", did, err)
	}
	t.Setenv("E2E_FRESH_EXECUTOR", "yes")
	if _, err := e.FreshExecutor(ctx); err == nil {
		t.Fatal("1 or empty")
	}
	t.Setenv("E2E_FRESH_EXECUTOR", "1")
	began := time.Now()
	if did, err := e.FreshExecutor(ctx); !did || err != nil || time.Since(began) < 200*time.Millisecond {
		t.Fatal("it waits until the node says the new executor runs", did, err, time.Since(began))
	}
	// a node that is not the harness' own has no executor to restart
	if _, err := (&Env{Work: e.Work}).FreshExecutor(ctx); err == nil {
		t.Fatal("no harness node")
	}
}
