// The executor of the harness node, which runs the calls and the reads of the simulated chain: what it has run, and,
// with E2E_FRESH_EXECUTOR=1, a fresh one when a suite asks.

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ExecutorCount is what the harness node says its executor has run.
type ExecutorCount struct {
	Runs       int     `json:"runs"`
	Gets       int     `json:"gets"`
	GetSeconds float64 `json:"getSeconds"`
	// RunsSinceStart are the runs of the executor's present process.
	RunsSinceStart int `json:"runsSinceStart"`
	Restarts       int `json:"restarts"`
}

// executorWait bounds what the node takes to answer, the start of an executor included.
const executorWait = 4 * time.Minute

// askExecutor signals the harness node and waits for the first line of its log, written since, that begins with prefix;
// it returns the rest of it.
func (e *Env) askExecutor(ctx context.Context, sig syscall.Signal, prefix string) (string, error) {
	if e.node == nil {
		return "", errors.New("no harness node: each node of the private network has its own executor")
	}
	path := filepath.Join(e.Work, "logs", "node.log")
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	e.node.signal(sig)
	for end := time.Now().Add(executorWait); ; {
		log, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		lines := strings.Split(string(log[info.Size():]), "\n")
		// the last piece is a line not yet whole
		for _, line := range lines[:len(lines)-1] {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				return rest, nil
			}
		}
		if !e.node.Running() || time.Now().After(end) {
			return "", fmt.Errorf("the harness node did not say %q (see %s)", prefix, path)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// CountExecutor is what the executor of the harness node has run so far.
func (e *Env) CountExecutor(ctx context.Context) (c ExecutorCount, err error) {
	rest, err := e.askExecutor(ctx, syscall.SIGUSR2, "EXECUTOR {")
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte("{"+rest), &c)
}

// FreshExecutor starts a fresh executor when E2E_FRESH_EXECUTOR is 1, and says whether it did. The contracts' state is
// kept: an executor holds none.
func (e *Env) FreshExecutor(ctx context.Context) (bool, error) {
	switch v := os.Getenv("E2E_FRESH_EXECUTOR"); v {
	case "", "0":
		return false, nil
	case "1":
		_, err := e.askExecutor(ctx, syscall.SIGUSR1, "EXECUTOR restarted")
		return err == nil, err
	default:
		return false, fmt.Errorf("E2E_FRESH_EXECUTOR %q: 1 or empty", v)
	}
}
