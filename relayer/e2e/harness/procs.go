package harness

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// as is a command run as user (through `sudo -n`, which keeps only env), or as this process's user when user is "".
func as(ctx context.Context, user string, env []string, argv ...string) *exec.Cmd {
	if user != "" {
		argv = append(append([]string{"sudo", "-n", "-u", user, "env"}, env...), argv...)
		env = nil
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	return cmd
}

// run is the standard output of a command run as user; its standard error is in the error.
func run(ctx context.Context, user string, env []string, stdin []byte, argv ...string) ([]byte, error) {
	cmd := as(ctx, user, env, argv...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	// killed at ctx's end, sudo leaves the program, which holds the output: it is not waited for
	cmd.WaitDelay = time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%s: %w: %s%s", strings.Join(argv, " "), err, errs.String(), out.String())
	}
	return out.Bytes(), nil
}

// pattern is the pgrep pattern of exactly this command line.
func pattern(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = regexp.QuoteMeta(a)
	}
	return strings.Join(quoted, " ")
}

// Proc is a program the harness started. Its output goes to a log file.
type Proc struct {
	user string
	argv []string
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

// start starts argv as user, appending its output to the log at logPath. ready, when not "", is waited for in the output.
func start(user string, env []string, logPath, ready string, argv ...string) (*Proc, error) {
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	cmd := as(context.Background(), user, env, argv...)
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, err
	}
	p := &Proc{user: user, argv: argv, cmd: cmd, done: make(chan struct{})}
	seen := make(chan struct{})
	go func() {
		defer log.Close()
		lines := bufio.NewReader(r)
		found := ready == ""
		if found {
			close(seen)
		}
		for {
			line, err := lines.ReadString('\n')
			_, _ = log.WriteString(line)
			if !found && strings.Contains(line, ready) {
				found = true
				close(seen)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		p.err = cmd.Wait()
		w.Close()
		close(p.done)
	}()
	select {
	case <-seen:
		return p, nil
	case <-p.done:
		return nil, fmt.Errorf("%s exited: %v (see %s)", argv[0], p.err, logPath)
	case <-time.After(3 * time.Minute):
		p.Kill()
		return nil, fmt.Errorf("%s did not say %q (see %s)", argv[0], ready, logPath)
	}
}

// Running says whether the program has not exited.
func (p *Proc) Running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *Proc) signal(sig syscall.Signal) {
	if p.user == "" {
		_ = p.cmd.Process.Signal(sig)
		return
	}
	// sudo passes no SIGKILL on: the program is signalled by its own user, found by its whole command line
	_, _ = run(context.Background(), p.user, nil, nil, "pkill", fmt.Sprintf("-%d", sig), "-f", "-x", pattern(p.argv))
	// sudo stops itself when its program is stopped, and takes no exit of it until it is continued too
	if sig == syscall.SIGCONT {
		_ = p.cmd.Process.Signal(sig)
	}
}

// Stop ends the program with SIGTERM, then SIGKILL.
func (p *Proc) Stop() error {
	if !p.Running() {
		return fmt.Errorf("%s had already exited: %v", p.argv[0], p.err)
	}
	p.signal(syscall.SIGTERM)
	select {
	case <-p.done:
		return nil
	case <-time.After(30 * time.Second):
		p.Kill()
		return errors.New(p.argv[0] + " did not stop on SIGTERM")
	}
}

// Kill ends the program at once.
func (p *Proc) Kill() {
	if !p.Running() {
		return
	}
	p.signal(syscall.SIGKILL)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		_ = p.cmd.Process.Kill()
	}
}
