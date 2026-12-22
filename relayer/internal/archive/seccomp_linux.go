//go:build linux && (amd64 || arm64)

package archive

// What Landlock does not stop, the executor being a process of the relayer's user: sockets other than TCP,
// data with a TCP connection that was never checked, acting on other processes, and calls that reach kernel
// objects or file attributes. Everything else is allowed. The stage sets the filter on itself, so its process
// id is in it, and it holds for the whole JVM.

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// offsets in struct seccomp_data
	dataNr   = 0
	dataArch = 4
	dataArgs = 16

	x32Bit = 0x40000000 // __X32_SYSCALL_BIT: amd64's second table, with the same audit architecture
	// the newest call the filter knows (fchmodat2, Linux 6.6): what comes after may reach past it
	newestSyscall = 452

	sysFchmodat2       = 452
	sysProcessMrelease = 448

	fSetownEx  = 15     // F_SETOWN_EX
	fioSetown  = 0x8901 // FIOSETOWN
	siocSpgrp  = 0x8902 // SIOCSPGRP
	whoProcess = 1      // IOPRIO_WHO_PROCESS
)

type code = []unix.SockFilter

// low loads the low word of argument n (both architectures are little-endian). Every argument checked here is an
// int or an unsigned int of the call, of which the kernel takes the low word only.
func low(n int) unix.SockFilter { return load(dataArgs + 8*uint32(n)) }

func load(offset uint32) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: offset}
}

// jump goes jt instructions on when the loaded value compares, else jf.
func jump(op uint16, k uint32, jt, jf uint8) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, Jt: jt, Jf: jf, K: k}
}

func and(k uint32) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: k}
}

func ret(action uint32) unix.SockFilter {
	return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: action}
}

func errnoRet(errno unix.Errno) unix.SockFilter { return ret(unix.SECCOMP_RET_ERRNO | uint32(errno)) }

var allow = ret(unix.SECCOMP_RET_ALLOW)

// syscallIs runs body, which ends in a return on every path, for the call nr. The loaded value stays the call's
// number for what follows.
func syscallIs(nr int, body ...unix.SockFilter) code {
	return append(code{jump(unix.BPF_JEQ, uint32(nr), 0, uint8(len(body)))}, body...)
}

// unless refuses with errno unless argument n is one of values.
func unless(n int, errno unix.Errno, values ...uint32) code {
	out := code{low(n)}
	for i, v := range values {
		out = append(out, jump(unix.BPF_JEQ, v, uint8(len(values)-i), 0))
	}
	return append(out, errnoRet(errno), allow)
}

// whoIs allows a call that names a kind of target in its first argument and the target in the second: only
// kind, and only the process itself (0 or its id).
func whoIs(kind, self uint32) code {
	return code{
		low(0), jump(unix.BPF_JEQ, kind, 0, 4),
		low(1), jump(unix.BPF_JEQ, 0, 1, 0), jump(unix.BPF_JEQ, self, 0, 1),
		allow,
		errnoRet(unix.EPERM),
	}
}

// filter is the program for the process self.
func filter(self uint32) code {
	arch := uint32(unix.AUDIT_ARCH_X86_64)
	if runtime.GOARCH == "arm64" {
		arch = unix.AUDIT_ARCH_AARCH64
	}
	f := code{
		load(dataArch),
		jump(unix.BPF_JEQ, arch, 1, 0),
		ret(unix.SECCOMP_RET_KILL_PROCESS), // a system call of another table (i386 by int 0x80)
		load(dataNr),
	}
	if runtime.GOARCH == "amd64" {
		f = append(f, jump(unix.BPF_JGE, x32Bit, 0, 1), errnoRet(unix.ENOSYS))
	}
	f = append(f, jump(unix.BPF_JGT, newestSyscall, 0, 1), errnoRet(unix.ENOSYS))
	add := func(c code) { f = append(f, c...) }

	// no call at all: one that a caller can do without (ENOSYS), or one the executor has no use for
	for _, nr := range []int{unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
		unix.SYS_CLONE3} { // its flags are in memory, out of a filter's reach: glibc falls back to clone
		add(syscallIs(nr, errnoRet(unix.ENOSYS)))
	}
	for _, nr := range slices.Concat([]int{
		// other processes
		unix.SYS_TKILL, unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_PIDFD_GETFD, unix.SYS_PTRACE,
		unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PROCESS_MADVISE, sysProcessMrelease,
		unix.SYS_KCMP, unix.SYS_SETPGID, unix.SYS_SETSID,
		// namespaces, mounts and the kernel's own machinery
		unix.SYS_UNSHARE, unix.SYS_SETNS, unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT,
		unix.SYS_OPEN_TREE, unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT,
		unix.SYS_FSPICK, unix.SYS_MOUNT_SETATTR, unix.SYS_BPF, unix.SYS_USERFAULTFD, unix.SYS_PERF_EVENT_OPEN,
		unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
		// objects the processes of a user share
		unix.SYS_SHMGET, unix.SYS_SHMAT, unix.SYS_SHMCTL, unix.SYS_MSGGET, unix.SYS_MSGSND, unix.SYS_MSGRCV,
		unix.SYS_MSGCTL, unix.SYS_SEMGET, unix.SYS_SEMOP, unix.SYS_SEMCTL, unix.SYS_SEMTIMEDOP, unix.SYS_MQ_OPEN,
		unix.SYS_MQ_UNLINK,
		// attributes of files, and truncation by name (Landlock from ABI 3 only)
		unix.SYS_FCHMOD, unix.SYS_FCHMODAT, sysFchmodat2, unix.SYS_FCHOWN, unix.SYS_FCHOWNAT, unix.SYS_UTIMENSAT,
		unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR, unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR,
		unix.SYS_FREMOVEXATTR, unix.SYS_TRUNCATE,
	}, archRefused) { // fork and the older forms of the above
		add(syscallIs(nr, errnoRet(unix.EPERM)))
	}

	// threads only: no other process, so none that leaves the group or has limits of its own
	add(syscallIs(unix.SYS_CLONE,
		low(0),
		and(unix.CLONE_THREAD|unix.CLONE_NEWNS|unix.CLONE_NEWCGROUP|unix.CLONE_NEWUTS|unix.CLONE_NEWIPC|
			unix.CLONE_NEWUSER|unix.CLONE_NEWPID|unix.CLONE_NEWNET),
		jump(unix.BPF_JEQ, unix.CLONE_THREAD, 0, 1),
		allow,
		errnoRet(unix.EPERM)))
	add(syscallIs(unix.SYS_PRCTL, // the executor is to die with the relayer
		low(0), jump(unix.BPF_JEQ, unix.PR_SET_PDEATHSIG, 0, 1), errnoRet(unix.EPERM), allow))

	// signals and limits: itself only. 0 and negative ids name groups for kill.
	for _, nr := range []int{unix.SYS_KILL, unix.SYS_TGKILL, unix.SYS_RT_SIGQUEUEINFO, unix.SYS_RT_TGSIGQUEUEINFO} {
		add(syscallIs(nr, unless(0, unix.EPERM, self)...))
	}
	for _, nr := range []int{unix.SYS_PRLIMIT64, unix.SYS_SCHED_SETSCHEDULER, unix.SYS_SCHED_SETPARAM,
		unix.SYS_SCHED_SETATTR, unix.SYS_SCHED_SETAFFINITY, unix.SYS_MIGRATE_PAGES, unix.SYS_MOVE_PAGES} {
		add(syscallIs(nr, unless(0, unix.EPERM, 0, self)...))
	}
	add(syscallIs(unix.SYS_SETPRIORITY, whoIs(unix.PRIO_PROCESS, self)...))
	add(syscallIs(unix.SYS_IOPRIO_SET, whoIs(whoProcess, self)...))
	// the owner of a descriptor gets signals from the kernel; the forms that take a pointer cannot be checked
	add(syscallIs(unix.SYS_FCNTL,
		low(1),
		jump(unix.BPF_JEQ, fSetownEx, 0, 1), errnoRet(unix.EPERM),
		jump(unix.BPF_JEQ, unix.F_SETOWN, 0, 3),
		low(2), jump(unix.BPF_JEQ, 0, 1, 0), jump(unix.BPF_JEQ, self, 0, 1),
		allow,
		errnoRet(unix.EPERM)))
	add(syscallIs(unix.SYS_IOCTL,
		low(1),
		jump(unix.BPF_JEQ, fioSetown, 1, 0),
		jump(unix.BPF_JEQ, siocSpgrp, 0, 1),
		errnoRet(unix.EPERM),
		allow))

	// TCP over IPv4 and IPv6 is the only socket: Landlock's port rules cover TCP alone, not UDP, MPTCP or the
	// other families
	add(syscallIs(unix.SYS_SOCKET,
		low(0),
		jump(unix.BPF_JEQ, unix.AF_INET, 1, 0),
		jump(unix.BPF_JEQ, unix.AF_INET6, 0, 6),
		low(1), and(0xf), // without CLOEXEC and NONBLOCK
		jump(unix.BPF_JEQ, unix.SOCK_STREAM, 0, 3),
		low(2),
		jump(unix.BPF_JEQ, 0, 2, 0),
		jump(unix.BPF_JEQ, unix.IPPROTO_TCP, 1, 0),
		errnoRet(unix.EACCES),
		allow))
	// a connected stream pair reaches nobody else, and the JVM needs one
	add(syscallIs(unix.SYS_SOCKETPAIR,
		low(0),
		jump(unix.BPF_JEQ, unix.AF_UNIX, 0, 4),
		low(1), and(0xf),
		jump(unix.BPF_JEQ, unix.SOCK_STREAM, 0, 1),
		allow,
		errnoRet(unix.EACCES)))
	// TCP Fast Open connects without connect, past Landlock
	add(syscallIs(unix.SYS_SENDTO,
		low(3), jump(unix.BPF_JSET, unix.MSG_FASTOPEN, 0, 1), errnoRet(unix.EACCES), allow))
	// no sendmsg at all: besides Fast Open it passes descriptors over the stream pair, and a socket on its way
	// is in no descriptor table, where the watch of the listeners looks
	add(syscallIs(unix.SYS_SENDMSG, errnoRet(unix.EACCES)))
	add(syscallIs(unix.SYS_SENDMMSG, errnoRet(unix.EACCES)))
	return append(f, allow)
}

// filterSyscalls sets the filter on the calling thread, which has no_new_privs.
func filterSyscalls() error {
	f := filter(uint32(os.Getpid()))
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0); err != nil {
		return fmt.Errorf("the seccomp filter: %w", err)
	}
	runtime.KeepAlive(f)
	return nil
}
