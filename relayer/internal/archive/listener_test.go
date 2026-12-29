package archive

// The executor's TCP sockets are its one listener, the relayer's connection to it and its own to the stub. Listen
// without bind gets a port of the kernel's choice on every address, which the Landlock rules do not cover.

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func listenUnbound() {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err == nil {
		err = unix.Listen(fd, 1)
	}
	if err != nil {
		panic(err)
	}
}

// listenInOneThread listens on a thread that has a descriptor table of its own, which /proc/<pid>/fd does not show.
func listenInOneThread() {
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		const unshare = 2 // CLOSE_RANGE_UNSHARE
		if _, _, errno := unix.Syscall(unix.SYS_CLOSE_RANGE, 1000, 1001, unshare); errno != 0 {
			panic(errno)
		}
		listenUnbound()
		close(done)
		select {}
	}()
	<-done
}

type raised struct {
	name     string
	critical bool
}

func startWatched(t *testing.T, every time.Duration, listenAtStart bool) (engine, *[]raised, error) {
	t.Helper()
	landlockABI(t)
	old := listenerEvery
	listenerEvery = every
	t.Cleanup(func() { listenerEvery = old })
	cfg := standInCfg(t)
	if listenAtStart {
		must(t, os.WriteFile(filepath.Join(cfg.JDK, "bin", "listen-at-start"), nil, 0o600))
	}
	alarms := &[]raised{}
	e, err := startExecutor(context.Background(), cfg, protected(t), func(name string, critical bool, _ string) {
		*alarms = append(*alarms, raised{name, critical})
	}, [32]byte{7}, nil)
	return e, alarms, err
}

func wantListenerAlarm(t *testing.T, alarms []raised) {
	t.Helper()
	if len(alarms) != 1 || alarms[0] != (raised{AlarmExecutorListener, true}) {
		t.Errorf("alarms %v", alarms)
	}
}

func TestASecondListenerAtStartStopsTheStart(t *testing.T) {
	e, alarms, err := startWatched(t, time.Hour, true)
	if err == nil {
		e.Close()
		t.Fatal("started")
	}
	if !errors.Is(err, ErrExecutor) || !strings.Contains(err.Error(), "listener") {
		t.Errorf("got %v", err)
	}
	wantListenerAlarm(t, *alarms)
}

// Before a result is accepted: whatever the watch has or has not seen yet.
func TestASecondListenerDropsTheResult(t *testing.T) {
	for _, method := range []string{"listen", "hide"} {
		t.Run(method, func(t *testing.T) {
			e, alarms, err := startWatched(t, time.Hour, false)
			must(t, err)
			defer e.Close()
			must(t, e.Check())
			if len(*alarms) != 0 {
				t.Fatalf("alarms %v", *alarms)
			}
			_, err = e.Call(context.Background(), [32]byte{2}, []byte("s"), method, nil, 1)
			must(t, err)
			pid := e.(*executorEngine).pid
			if err := e.Check(); !errors.Is(err, ErrExecutor) || !strings.Contains(err.Error(), "listener") {
				t.Fatalf("got %v", err)
			}
			waitGone(t, pid)
			if e.Check() == nil {
				t.Error("accepted after all")
			}
			wantListenerAlarm(t, *alarms)
		})
	}
}

// And regularly: the executor is killed while nothing asks it anything.
func TestASecondListenerIsSeenDuringAReplay(t *testing.T) {
	e, alarms, err := startWatched(t, 50*time.Millisecond, false)
	must(t, err)
	defer e.Close()
	pid := e.(*executorEngine).pid
	// the answer may be lost with the process
	_, _ = e.Call(context.Background(), [32]byte{2}, []byte("s"), "listen", nil, 1)
	waitGone(t, pid)
	e.Close()
	wantListenerAlarm(t, *alarms)
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil && !isZombie(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the executor still runs")
		}
	}
}

func isZombie(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err != nil || strings.Contains(string(data), ") Z ")
}

// Someone else on replay.port: the executor serves it beside the relayer, so what it answers is not taken.
func TestAStrangersConnectionDropsTheResult(t *testing.T) {
	e, alarms, err := startWatched(t, time.Hour, false)
	must(t, err)
	defer e.Close()
	eng := e.(*executorEngine)
	// one that only looked and left is no violation once the executor has closed it
	probe, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(eng.sockets.port))
	must(t, err)
	must(t, probe.Close())
	time.Sleep(300 * time.Millisecond)
	must(t, e.Check())

	stranger, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(eng.sockets.port))
	must(t, err)
	defer stranger.Close()
	time.Sleep(300 * time.Millisecond) // the executor accepts it
	if err := e.Check(); !errors.Is(err, ErrExecutor) || !strings.Contains(err.Error(), "connection") {
		t.Fatalf("got %v", err)
	}
	waitGone(t, eng.pid)
	wantListenerAlarm(t, *alarms)
}

func churnThreads() {
	for range 8 {
		go func() {
			for {
				done := make(chan struct{})
				go func() {
					runtime.LockOSThread() // and never unlocked: the thread ends with the goroutine
					close(done)
				}()
				<-done
				time.Sleep(200 * time.Microsecond) // else the threads pile up faster than the kernel ends them
			}
		}()
	}
}

// A thread that is ending no longer lets its descriptors be read: that is no violation.
func TestThreadsThatEndRaiseNoAlarm(t *testing.T) {
	e, alarms, err := startWatched(t, time.Hour, false)
	must(t, err)
	defer e.Close()
	_, err = e.Call(context.Background(), [32]byte{2}, []byte("s"), "churn", nil, 1)
	must(t, err)
	for i := range 200 {
		if err := e.Check(); err != nil {
			t.Fatalf("check %d: %v (alarms %v)", i, err, *alarms)
		}
	}
}
