//go:build linux && (amd64 || arm64)

package archive

// Landlock does not stop a connection to a unix socket, and the executor runs as the relayer's user: a
// seccomp filter keeps it from making one. Set on the thread that starts it, it holds for the whole JVM.

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// offsets in struct seccomp_data; the arguments are read by their low word (both architectures are
	// little-endian, and the kernel takes these arguments as int)
	dataNr   = 0
	dataArch = 4
	dataArg0 = 16
	dataArg1 = 24

	x32Bit = 0x40000000 // __X32_SYSCALL_BIT: amd64's second table, with the same audit architecture
)

func load(offset uint32) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: offset}
}

// jump goes jt instructions on when the loaded value compares, else jf.
func jump(op uint16, k uint32, jt, jf uint8) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, Jt: jt, Jf: jf, K: k}
}

func ret(action uint32) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: action}
}

// unixSocketFilter refuses socket(AF_UNIX), socketpair(AF_UNIX) of anything but stream sockets (a connected
// stream pair reaches nobody else, and the JVM needs one; a datagram one can be connected elsewhere) and
// io_uring, which makes sockets past the filter.
func unixSocketFilter() []unix.SockFilter {
	arch := uint32(unix.AUDIT_ARCH_X86_64)
	if runtime.GOARCH == "arm64" {
		arch = unix.AUDIT_ARCH_AARCH64
	}
	refused := ret(unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES))
	allow := ret(unix.SECCOMP_RET_ALLOW)
	f := []unix.SockFilter{
		load(dataArch),
		jump(unix.BPF_JEQ, arch, 1, 0),
		ret(unix.SECCOMP_RET_KILL_PROCESS), // a system call of another table (i386 by int 0x80)
		load(dataNr),
	}
	if runtime.GOARCH == "amd64" {
		f = append(f, jump(unix.BPF_JGE, x32Bit, 0, 1), ret(unix.SECCOMP_RET_ERRNO|uint32(unix.ENOSYS)))
	}
	return append(f,
		jump(unix.BPF_JEQ, unix.SYS_IO_URING_SETUP, 0, 1),
		ret(unix.SECCOMP_RET_ERRNO|uint32(unix.ENOSYS)),

		jump(unix.BPF_JEQ, unix.SYS_SOCKET, 0, 4),
		load(dataArg0),
		jump(unix.BPF_JEQ, unix.AF_UNIX, 0, 1),
		refused,
		allow,

		jump(unix.BPF_JEQ, unix.SYS_SOCKETPAIR, 0, 7),
		load(dataArg0),
		jump(unix.BPF_JEQ, unix.AF_UNIX, 0, 3), // another family: allow
		load(dataArg1),
		unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: 0xf}, // without CLOEXEC, NONBLOCK
		jump(unix.BPF_JEQ, unix.SOCK_STREAM, 0, 1),
		allow,
		refused,

		allow,
	)
}

// denyUnixSockets sets the filter on the calling thread, which has no_new_privs.
func denyUnixSockets() error {
	f := unixSocketFilter()
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0); err != nil {
		return fmt.Errorf("the seccomp filter: %w", err)
	}
	runtime.KeepAlive(f)
	return nil
}
