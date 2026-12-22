package archive

// The stage: the relayer starts itself as a small process that confines itself and then becomes the executor's
// java, with the same process id, process group and Pdeathsig. It gets the rules (no secrets) as arguments and
// no environment. It answers on a pipe: a mark just before the exec, and after it only if the exec failed, so
// that any failure ends the stage with a clear error and no executor runs.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	stageArgument = "relayer-executor-stage"
	stagePipe     = 3   // the stage's end of the pipe
	stageReady    = '+' // the first byte it sends once it is confined
)

var stageWired bool

// Stage is to be called first thing in main and in TestMain. In the process that was started as the stage of the
// executor it does not return: it confines itself and becomes the program. Elsewhere it only records that this
// binary can be that process; without it no executor is started.
func Stage() {
	if len(os.Args) < 2 || os.Args[1] != stageArgument {
		stageWired = true
		return
	}
	// the confinement is that of one thread, and the exec must come from it
	runtime.LockOSThread()
	pipe := os.NewFile(stagePipe, "stage")
	err := stage(os.Args[2:], pipe)
	_, _ = fmt.Fprintf(pipe, "the stage of the executor: %v", err)
	os.Exit(125)
}

// stage takes the arguments: the parent's process id, the rules, the program and its arguments.
func stage(args []string, pipe *os.File) error {
	if len(args) < 4 {
		return errors.New("arguments are missing")
	}
	parent, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	var rules confinement
	if err := json.Unmarshal([]byte(args[1]), &rules); err != nil {
		return err
	}
	// the parent-death signal belongs to a thread, and the one that execs need not be the one that was started
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("parent-death signal: %w", err)
	}
	if os.Getppid() != parent {
		return errors.New("the relayer is gone")
	}
	// whatever the relayer inherited and left open stays behind (the pipe too, which closes at the exec)
	unix.CloseOnExec(stagePipe)
	if err := closeOnExecFrom(stagePipe); err != nil {
		return err
	}
	if err := restrictSelf(rules); err != nil {
		return err
	}
	if _, err := pipe.Write([]byte{stageReady}); err != nil {
		return err
	}
	return fmt.Errorf("exec %s: %w", args[2], syscall.Exec(args[2], args[3:], os.Environ()))
}

// stageTimeout bounds the wait for the stage's answer: it only confines itself and execs.
var stageTimeout = 30 * time.Second

// closeOnExecFrom marks every descriptor from first on to close at the exec.
func closeOnExecFrom(first int) error {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return fmt.Errorf("the open descriptors: %w", err)
	}
	for _, e := range entries {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd >= first {
			unix.CloseOnExec(fd)
		}
	}
	return nil
}

// startConfined starts cmd confined to c, by way of the stage. done is closed when the process has ended and was
// reaped. abi is the Landlock ABI applied: below minimumABI only when c is optional, 0 is no confinement by
// Landlock at all.
func startConfined(cmd *exec.Cmd, c confinement) (done <-chan struct{}, abi int, err error) {
	abi = landlockVersion()
	if abi < minimumABI && !c.Optional {
		return nil, 0, fmt.Errorf("archive: the replay executor needs Landlock ABI %d (Linux 6.7), this kernel has "+
			"%d: its files could be destroyed and its network would be open; it is not run "+
			"(replay.allow_unconfined = true runs it all the same)", minimumABI, abi)
	}
	if !stageWired {
		return nil, 0, errors.New("archive: this program does not call archive.Stage, so it cannot start the executor")
	}
	c.ABI = abi
	rules, err := json.Marshal(c)
	if err != nil {
		return nil, 0, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, 0, err
	}
	defer read.Close()
	cmd.Args = append([]string{"/proc/self/exe", stageArgument, strconv.Itoa(os.Getpid()), string(rules), cmd.Path},
		cmd.Args...)
	cmd.Path, cmd.ExtraFiles = "/proc/self/exe", []*os.File{write}

	started := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		// The thread lives as long as the child, which Pdeathsig kills when the thread that started it ends.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		started <- err
		if err != nil {
			return
		}
		_ = cmd.Wait()
		close(ended)
	}()
	err = <-started
	_ = write.Close()
	if err != nil {
		return nil, 0, fmt.Errorf("archive: start the confined executor: %w", err)
	}
	// ends at the exec, or with the stage; a stage that says neither is not waited for
	_ = read.SetReadDeadline(time.Now().Add(stageTimeout))
	answer, err := io.ReadAll(io.LimitReader(read, 4096))
	if err == nil && string(answer) == string(stageReady) {
		return ended, abi, nil
	}
	_ = cmd.Process.Kill()
	<-ended
	if len(answer) > 0 && answer[0] == stageReady {
		answer = answer[1:]
	}
	said := errors.New(string(answer))
	if len(answer) == 0 && err == nil {
		said = nil
	}
	return nil, 0, fmt.Errorf("archive: start the confined executor: %w", errors.Join(said, err))
}
