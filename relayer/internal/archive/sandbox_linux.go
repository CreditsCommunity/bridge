package archive

// The confinement of the executor, without root: Landlock (Linux 5.13; TCP ports from 6.7) and a seccomp
// filter against unix sockets (seccomp_linux.go). The contract byte
// code it runs is the reproducible build, and the community executor confines contract code itself; this is
// what holds the whole JVM away from the relayer's files if either fails.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const ruleNetPort = 2 // LANDLOCK_RULE_NET_PORT

// confinement is all a confined process may do with files and TCP; everything else is refused by the kernel.
type confinement struct {
	optional     bool     // on a kernel without Landlock run unconfined instead of failing
	readOnly     []string // read and execute, files or trees; a missing one is left out
	readWrite    []string
	bindPorts    []uint16 // enforced from Linux 6.7 (Landlock ABI 4)
	connectPorts []uint16
}

type netPortAttr struct {
	allowed uint64
	port    uint64
}

const (
	fsRead = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsV1   = fsRead | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	// the rights a rule on a file, not a directory, may name
	fsFile = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
)

// landlockVersion is the kernel's Landlock ABI, 0 without Landlock.
var landlockVersion = func() int {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(abi)
}

// noNewPrivs is needed by Landlock and by seccomp alike.
func noNewPrivs() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	return nil
}

// restrictThread confines the calling OS thread, and what it starts, for good, as far as the kernel's ABI goes.
func restrictThread(c confinement, abi int) error {
	attr := unix.LandlockRulesetAttr{Access_fs: fsV1}
	if abi >= 2 {
		attr.Access_fs |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		attr.Access_fs |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	size := unsafe.Sizeof(attr.Access_fs)
	if abi >= 4 {
		attr.Access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		size = unsafe.Sizeof(attr)
	}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	defer unix.Close(int(ruleset))

	path := func(p string, access uint64) error {
		fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		defer unix.Close(fd)
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			access &= fsFile
		}
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access & attr.Access_fs, Parent_fd: int32(fd)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH,
			uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock_add_rule %s: %w", p, errno)
		}
		return nil
	}
	for _, p := range c.readOnly {
		if err := path(p, fsRead); err != nil {
			return err
		}
	}
	for _, p := range c.readWrite {
		if err := path(p, attr.Access_fs); err != nil {
			return err
		}
	}
	port := func(port uint16, access uint64) error {
		if abi < 4 {
			return nil
		}
		rule := netPortAttr{access, uint64(port)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, ruleNetPort,
			uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock_add_rule port %d: %w", port, errno)
		}
		return nil
	}
	for _, p := range c.bindPorts {
		if err := port(p, unix.LANDLOCK_ACCESS_NET_BIND_TCP); err != nil {
			return err
		}
	}
	for _, p := range c.connectPorts {
		if err := port(p, unix.LANDLOCK_ACCESS_NET_CONNECT_TCP); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

// startConfined starts cmd confined to c. done is closed when the process has ended and was reaped. abi is
// the Landlock ABI applied: 0 is no confinement at all (only when c is optional), below 4 leaves TCP open.
func startConfined(cmd *exec.Cmd, c confinement) (done <-chan struct{}, abi int, err error) {
	abi = landlockVersion()
	if abi < 1 && !c.optional {
		return nil, 0, errors.New("archive: the kernel has no Landlock, so the replay executor cannot be kept " +
			"from the relayer's files; it is not run (replay.allow_unconfined = true runs it all the same)")
	}
	started := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		// Never unlocked: the thread is confined, so it ends with this goroutine. It must live as long as the
		// child, which Pdeathsig kills when the thread that started it ends.
		runtime.LockOSThread()
		err := noNewPrivs()
		if err == nil && abi >= 1 {
			err = restrictThread(c, abi)
		}
		// with or without Landlock: no unix socket
		if err == nil {
			err = denyUnixSockets()
		}
		if err == nil {
			err = cmd.Start()
		}
		started <- err
		if err != nil {
			return
		}
		_ = cmd.Wait()
		close(ended)
	}()
	if err := <-started; err != nil {
		return nil, 0, fmt.Errorf("archive: start the confined executor: %w", err)
	}
	return ended, abi, nil
}
