package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A status that takes long to be answered must not hold cycled beyond its limit, whatever the number of relayers.
func TestCycledKeepsItsLimit(t *testing.T) {
	bin := t.TempDir()
	// as sudo does, the program leaves a child that holds its output when it is killed
	if err := os.WriteFile(filepath.Join(bin, "relayer"), []byte("#!/bin/sh\nsleep 20\necho '{}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &Env{opts: options{bin: bin}}
	for range 3 {
		e.Relayers = append(e.Relayers, &Proc{done: make(chan struct{})})
		e.founders = append(e.founders, &founder{})
	}
	began := time.Now()
	if err := e.cycled(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("a wait of 1 s took %s", took)
	}
}

// Every relayer is asked at the same time: seven that answer in a second are all seen to run two cycles in a few.
func TestCycledAsksAllAtOnce(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "relayer"),
		[]byte("#!/bin/sh\nsleep 1\necho \"{\\\"LastCycleMs\\\":$(date +%s%3N)}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := &Env{opts: options{bin: bin}}
	for range 7 {
		e.Relayers = append(e.Relayers, &Proc{done: make(chan struct{})})
		e.founders = append(e.founders, &founder{})
	}
	began := time.Now()
	if err := e.cycled(context.Background(), 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("seven relayers took %s", took)
	}
}
