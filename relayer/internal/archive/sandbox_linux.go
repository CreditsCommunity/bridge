package archive

// The confinement of the executor, without root: Landlock (at least ABI 4, Linux 6.7; signals and abstract unix
// sockets from 6.12) and a seccomp filter (seccomp_linux.go), set by the stage on itself (stage.go). The
// contract byte code it runs is the reproducible build, and the community executor confines contract code
// itself; this is what holds the whole JVM away from the relayer if either fails.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const ruleNetPort = 2 // LANDLOCK_RULE_NET_PORT

// minimumABI is the oldest Landlock the executor is run under without being told to. Before it TCP is open, and
// before ABI 3 a file outside the grants can be emptied by opening it with O_TRUNC.
const minimumABI = 4

// CheckKernel says whether this kernel can confine the replay executor in full.
func CheckKernel() error {
	if abi := landlockVersion(); abi < minimumABI {
		return fmt.Errorf("archive: the replay executor needs Landlock ABI %d (Linux 6.7), this kernel has %d",
			minimumABI, abi)
	}
	return nil
}

// confinement is all a confined process may do with files and TCP; everything else is refused by the kernel.
type confinement struct {
	Optional     bool     // below minimumABI run all the same, as far as the kernel confines, instead of failing
	ABI          int      // the Landlock ABI to apply, set by startConfined
	ReadOnly     []string // read, files or trees; a missing one is left out
	Execute      []string // files that may be executed, and read
	ReadWrite    []string
	BindPorts    []uint16 // enforced from Linux 6.7 (Landlock ABI 4)
	ConnectPorts []uint16
}

// rulesetAttr is struct landlock_ruleset_attr up to ABI 6.
type rulesetAttr struct {
	fs, net, scoped uint64
}

const (
	scopeAbstractUnixSocket = 1 << 0
	scopeSignal             = 1 << 1
)

type netPortAttr struct {
	allowed uint64
	port    uint64
}

const (
	fsRead = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsV1   = fsRead | unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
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

// restrictSelf confines the calling OS thread, and what it execs or starts, for good: Landlock as far as the
// ABI goes, then seccomp, with or without Landlock.
func restrictSelf(c confinement) error {
	if err := noNewPrivs(); err != nil {
		return err
	}
	if c.ABI >= 1 {
		if err := landlock(c, c.ABI); err != nil {
			return err
		}
	}
	return filterSyscalls()
}

func landlock(c confinement, abi int) error {
	attr := rulesetAttr{fs: fsV1}
	if abi >= 2 {
		attr.fs |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		attr.fs |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	size := unsafe.Sizeof(attr.fs)
	if abi >= 4 {
		attr.net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		size += unsafe.Sizeof(attr.net)
	}
	if abi >= 6 {
		attr.scoped = scopeAbstractUnixSocket | scopeSignal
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
		rule := unix.LandlockPathBeneathAttr{Allowed_access: access & attr.fs, Parent_fd: int32(fd)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH,
			uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock_add_rule %s: %w", p, errno)
		}
		return nil
	}
	for _, grant := range []struct {
		paths  []string
		access uint64
	}{
		{c.ReadOnly, fsRead},
		{c.Execute, fsRead | unix.LANDLOCK_ACCESS_FS_EXECUTE},
		{c.ReadWrite, attr.fs &^ unix.LANDLOCK_ACCESS_FS_EXECUTE},
	} {
		for _, p := range grant.paths {
			if err := path(p, grant.access); err != nil {
				return err
			}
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
	for _, p := range c.BindPorts {
		if err := port(p, unix.LANDLOCK_ACCESS_NET_BIND_TCP); err != nil {
			return err
		}
	}
	for _, p := range c.ConnectPorts {
		if err := port(p, unix.LANDLOCK_ACCESS_NET_CONNECT_TCP); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}
