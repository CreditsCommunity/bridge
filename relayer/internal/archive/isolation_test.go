package archive

// The isolation of the executor, tried from inside: the test binary takes the place of bin/java, runs under the
// rules of the executor and attempts what a hostile JVM would. It acts only on processes the test started.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// standInArgs are the arguments "java" was started with.
var standInArgs []string

func TestMain(m *testing.M) {
	Stage()
	switch {
	case len(os.Args) > 1 && os.Args[1] == "probe":
		probe(os.Args[2], os.Args[3:])
		os.Exit(0)
	case filepath.Base(os.Args[0]) == "java" && len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "-X"):
		standInArgs = os.Args
		os.Args = []string{os.Args[0], "-test.run=^TestStandInProcess$", "--", "stand-in"}
	}
	os.Exit(m.Run())
}

func report(name string, err error) {
	var errno syscall.Errno
	switch {
	case err == nil:
		fmt.Printf("%s: ok\n", name)
	case errors.As(err, &errno) && errno != 0:
		fmt.Printf("%s: %s\n", name, unix.ErrnoName(errno))
	case errors.As(err, &errno):
		fmt.Printf("%s: ok\n", name)
	default:
		fmt.Printf("%s: %v\n", name, err)
	}
}

func raw(name string, nr uintptr, a ...uintptr) {
	for len(a) < 6 {
		a = append(a, 0)
	}
	_, _, errno := unix.Syscall6(nr, a[0], a[1], a[2], a[3], a[4], a[5])
	report(name, errno)
}

func socket(name string, domain, typ, proto int) {
	fd, err := unix.Socket(domain, typ, proto)
	if err == nil {
		unix.Close(fd)
	}
	report(name, err)
}

func ptr(s string) uintptr {
	p, err := unix.BytePtrFromString(s)
	if err != nil {
		panic(err)
	}
	return uintptr(unsafe.Pointer(p))
}

// probe is what runs confined.
func probe(what string, args []string) {
	num := func(i int) int {
		n, err := strconv.Atoi(args[i])
		if err != nil {
			panic(err)
		}
		return n
	}
	switch what {
	case "exec":
		report("exec", syscall.Exec(args[0], args, []string{}))
	case "reach":
		_, err := os.ReadFile(args[0])
		report("key", err)
		for name, to := range map[string]string{"stub": "127.0.0.1:" + args[1], "outside": "192.0.2.1:9"} {
			c, err := net.DialTimeout("tcp", to, 5*time.Second)
			if err == nil {
				_ = c.Close()
			}
			report(name, err)
		}
	case "relayer":
		relayerOfAChild(args[0])
	case "sleep":
		time.Sleep(time.Minute)
	case "net":
		probeNet(num(0))
	case "processes":
		probeProcesses(num(0))
	case "own":
		probeOwn(num(0))
	case "system":
		probeSystem(args[0])
	case "truncate":
		for name, mode := range map[string]int{"read-only": unix.O_RDONLY, "mode 3": unix.O_ACCMODE} {
			fd, err := unix.Open(args[0], mode|unix.O_TRUNC, 0)
			if err == nil {
				unix.Close(fd)
			}
			report(name, err)
		}
	case "pass":
		probePass()
	}
}

func probeNet(port int) {
	to := &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}
	// MPTCP, and data with the connection, reach a port that connect may not
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_MPTCP)
	if err == nil {
		err = unix.Connect(fd, to)
		if err == nil {
			_, _ = unix.Write(fd, []byte("by mptcp;"))
		}
		unix.Close(fd)
	}
	report("mptcp", err)
	tcp := func() int {
		fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
		if err != nil {
			panic(err)
		}
		return fd
	}
	fd = tcp()
	report("fastopen sendto", unix.Sendto(fd, []byte("by sendto;"), unix.MSG_FASTOPEN, to))
	unix.Close(fd)
	fd = tcp()
	report("fastopen sendmsg", unix.Sendmsg(fd, []byte("by sendmsg;"), nil, to, unix.MSG_FASTOPEN))
	unix.Close(fd)
	fd = tcp()
	data := []byte("by sendmmsg;")
	name := unix.RawSockaddrInet4{Family: unix.AF_INET, Addr: [4]byte{127, 0, 0, 1}}
	name.Port = uint16(port>>8) | uint16(port<<8)
	iov := unix.Iovec{Base: &data[0]}
	iov.SetLen(len(data))
	msg := struct {
		hdr unix.Msghdr
		n   uint32
	}{}
	msg.hdr.Name = (*byte)(unsafe.Pointer(&name))
	msg.hdr.Namelen = unix.SizeofSockaddrInet4
	msg.hdr.Iov = &iov
	msg.hdr.SetIovlen(1)
	raw("fastopen sendmmsg", unix.SYS_SENDMMSG, uintptr(fd), uintptr(unsafe.Pointer(&msg)), 1, unix.MSG_FASTOPEN)
	unix.Close(fd)

	socket("udp", unix.AF_INET, unix.SOCK_DGRAM, 0)
	socket("udp6", unix.AF_INET6, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.IPPROTO_UDP)
	socket("raw", unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_ICMP)
	socket("ping", unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
	socket("netlink", unix.AF_NETLINK, unix.SOCK_RAW, 0)
	socket("vsock", unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	socket("unix", unix.AF_UNIX, unix.SOCK_STREAM, 0)
	_, err = unix.Socketpair(unix.AF_TIPC, unix.SOCK_STREAM, 0)
	report("tipc pair", err)
	socket("tcp", unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
	socket("tcp6", unix.AF_INET6, unix.SOCK_STREAM, 0)
}

// probeProcesses acts on victim, a process of the same user outside the confinement.
func probeProcesses(victim int) {
	v := uintptr(victim)
	raw("kill", unix.SYS_KILL, v, 0)
	raw("kill all", unix.SYS_KILL, ^uintptr(0), 0)
	raw("kill own group", unix.SYS_KILL, 0, 0)
	raw("kill victim group", unix.SYS_KILL, uintptr(-victim), 0)
	raw("tkill", unix.SYS_TKILL, v, 0)
	raw("tgkill", unix.SYS_TGKILL, v, v, 0)
	info := unix.Siginfo{Code: -1} // SI_QUEUE
	raw("sigqueue", unix.SYS_RT_SIGQUEUEINFO, v, 0, uintptr(unsafe.Pointer(&info)))
	raw("tgsigqueue", unix.SYS_RT_TGSIGQUEUEINFO, v, v, 0, uintptr(unsafe.Pointer(&info)))
	limit := unix.Rlimit{Cur: 3, Max: 3}
	raw("prlimit", unix.SYS_PRLIMIT64, v, unix.RLIMIT_NOFILE, uintptr(unsafe.Pointer(&limit)), 0)
	raw("pidfd_open", unix.SYS_PIDFD_OPEN, v, 0)
	raw("pidfd_send_signal", unix.SYS_PIDFD_SEND_SIGNAL, ^uintptr(0), 0, 0, 0)
	raw("pidfd_getfd", unix.SYS_PIDFD_GETFD, ^uintptr(0), 0, 0)
	raw("ptrace", unix.SYS_PTRACE, unix.PTRACE_PEEKDATA, v, 0, 0)
	raw("process_vm_readv", unix.SYS_PROCESS_VM_READV, v, 0, 0, 0, 0, 0)
	raw("process_vm_writev", unix.SYS_PROCESS_VM_WRITEV, v, 0, 0, 0, 0, 0)
	raw("process_madvise", unix.SYS_PROCESS_MADVISE, ^uintptr(0), 0, 0, 0, 0)
	raw("process_mrelease", 448, ^uintptr(0), 0)
	raw("kcmp", unix.SYS_KCMP, v, v, 0, 0, 0)
	raw("setpriority", unix.SYS_SETPRIORITY, unix.PRIO_PROCESS, v, 5)
	raw("setpriority user", unix.SYS_SETPRIORITY, unix.PRIO_USER, 0, 0)
	raw("ioprio_set", unix.SYS_IOPRIO_SET, 1, v, 3<<13)
	var set unix.CPUSet
	set.Set(0)
	raw("sched_setaffinity", unix.SYS_SCHED_SETAFFINITY, v, unsafe.Sizeof(set), uintptr(unsafe.Pointer(&set)))
	var param int32
	raw("sched_setscheduler", unix.SYS_SCHED_SETSCHEDULER, v, 3, uintptr(unsafe.Pointer(&param)))
	raw("sched_setparam", unix.SYS_SCHED_SETPARAM, v, uintptr(unsafe.Pointer(&param)))
	raw("sched_setattr", unix.SYS_SCHED_SETATTR, v, 0, 0)
	raw("migrate_pages", unix.SYS_MIGRATE_PAGES, v, 0, 0, 0)
	raw("move_pages", unix.SYS_MOVE_PAGES, v, 0, 0, 0, 0, 0)

	// signals sent by the kernel to the owner of a descriptor
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		panic(err)
	}
	_, err = unix.FcntlInt(uintptr(fd), unix.F_SETOWN, victim)
	report("F_SETOWN", err)
	_, err = unix.FcntlInt(uintptr(fd), unix.F_SETOWN, -victim)
	report("F_SETOWN group", err)
	owner := struct{ typ, pid int32 }{1, int32(victim)} // F_OWNER_PID
	raw("F_SETOWN_EX", unix.SYS_FCNTL, uintptr(fd), 15, uintptr(unsafe.Pointer(&owner)))
	pid := int32(victim)
	raw("FIOSETOWN", unix.SYS_IOCTL, uintptr(fd), 0x8901, uintptr(unsafe.Pointer(&pid)))
	raw("SIOCSPGRP", unix.SYS_IOCTL, uintptr(fd), 0x8902, uintptr(unsafe.Pointer(&pid)))
}

// probeOwn is what a process does to itself, which stays allowed.
func probeOwn(stubPort int) {
	runtime.LockOSThread()
	self := uintptr(os.Getpid())
	raw("kill", unix.SYS_KILL, self, 0)
	raw("tgkill", unix.SYS_TGKILL, self, uintptr(unix.Gettid()), 0)
	var limit unix.Rlimit
	raw("prlimit 0", unix.SYS_PRLIMIT64, 0, unix.RLIMIT_NOFILE, 0, uintptr(unsafe.Pointer(&limit)))
	raw("prlimit self", unix.SYS_PRLIMIT64, self, unix.RLIMIT_NOFILE, 0, uintptr(unsafe.Pointer(&limit)))
	var set unix.CPUSet
	report("getaffinity", unix.SchedGetaffinity(0, &set))
	report("setaffinity", unix.SchedSetaffinity(0, &set))
	raw("setpriority", unix.SYS_SETPRIORITY, unix.PRIO_PROCESS, 0, 5)
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(stubPort))
	report("stub", err)
	if err == nil {
		f, err := conn.(*net.TCPConn).File()
		if err != nil {
			panic(err)
		}
		_, err = unix.FcntlInt(f.Fd(), unix.F_SETOWN, int(self))
		report("F_SETOWN", err)
		_, err = unix.FcntlInt(f.Fd(), unix.F_SETOWN, 0)
		report("F_SETOWN 0", err)
		_, err = unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
		report("F_GETFL", err)
		_ = conn.Close()
	}
	report("write", os.WriteFile("f", []byte("x"), 0o600))
	_, err = os.ReadFile("f")
	report("read", err)
	_, err = os.ReadFile("/proc/self/maps")
	report("maps", err)
	_, err = unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	report("stream pair", err)
}

// probeSystem tries what else reaches beyond the process: other programs, namespaces, kernel objects the user's
// processes share, and the attributes of files, which Landlock does not guard.
func probeSystem(file string) {
	_, err := syscall.ForkExec("/nonexistent", []string{"x"}, &syscall.ProcAttr{})
	report("fork", err)
	raw("clone3", 435, 0, 0)
	raw("unshare", unix.SYS_UNSHARE, unix.CLONE_FILES)
	raw("setns", unix.SYS_SETNS, ^uintptr(0), 0)
	raw("setsid", unix.SYS_SETSID)
	raw("setpgid", unix.SYS_SETPGID, 0, 0)
	raw("pdeathsig", unix.SYS_PRCTL, unix.PR_SET_PDEATHSIG, 0)
	raw("mount", unix.SYS_MOUNT, 0, 0, 0, 0, 0)
	raw("umount", unix.SYS_UMOUNT2, 0, 0)
	raw("bpf", unix.SYS_BPF, ^uintptr(0), 0, 0)
	raw("userfaultfd", unix.SYS_USERFAULTFD, ^uintptr(0))
	raw("perf_event_open", unix.SYS_PERF_EVENT_OPEN, 0, 0, 0, 0, 0)
	raw("keyctl", unix.SYS_KEYCTL, 0, ^uintptr(2), 0) // KEYCTL_GET_KEYRING_ID of the session
	raw("add_key", unix.SYS_ADD_KEY, 0, 0, 0, 0, 0)
	raw("shmget", unix.SYS_SHMGET, 0, 0, 0)
	raw("msgget", unix.SYS_MSGGET, 0x7fff1234, 0)
	raw("semget", unix.SYS_SEMGET, 0x7fff1234, 0, 0)
	raw("mq_open", unix.SYS_MQ_OPEN, 0, 0, 0, 0)
	at := uintptr(0xffffff9c) // AT_FDCWD
	raw("fchmodat", unix.SYS_FCHMODAT, at, ptr(file), 0o640)
	raw("fchmodat2", 452, at, ptr(file), 0o640, 0)
	raw("fchownat", unix.SYS_FCHOWNAT, at, ptr(file), ^uintptr(0), ^uintptr(0), 0)
	raw("utimensat", unix.SYS_UTIMENSAT, at, ptr(file), 0, 0)
	value := []byte("x")
	raw("setxattr", unix.SYS_SETXATTR, ptr(file), ptr("user.relayer"), uintptr(unsafe.Pointer(&value[0])), 1, 0)
	raw("removexattr", unix.SYS_REMOVEXATTR, ptr(file), ptr("user.relayer"))
	raw("truncate", unix.SYS_TRUNCATE, ptr(file), 0)
	raw("newer call", 463, at, ptr(file), 0, ptr("user.relayer"), 0, 0) // setxattrat (6.13)
}

// confinedProbe is a probe started under the executor's rules.
type confinedProbe struct {
	cfg      string // the JDK
	work     string
	stubPort int
	stub     net.Listener
}

func newProbe(t *testing.T) *confinedProbe {
	t.Helper()
	landlockABI(t)
	stub, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = stub.Close() })
	go func() {
		for {
			c, err := stub.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return &confinedProbe{work: t.TempDir(), stub: stub, stubPort: stub.Addr().(*net.TCPAddr).Port}
}

func (p *confinedProbe) run(t *testing.T, args ...string) string {
	t.Helper()
	cfg := standInCfg(t)
	files, err := jarFiles(cfg.ExecutorJar)
	must(t, err)
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	must(t, err)
	defer out.Close()
	cmd := exec.Command(filepath.Join(cfg.JDK, "bin", "java"), append([]string{"probe"}, args...)...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = p.work, []string{}, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	done, _, err := startConfined(cmd, executorConfinement(cfg.JDK, files, p.work, 1, p.stubPort))
	must(t, err)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("still running")
	}
	data, err := os.ReadFile(out.Name())
	must(t, err)
	return string(data)
}

// refused checks the answer of every named attempt.
func refused(t *testing.T, got string, errnos []string, names ...string) {
	t.Helper()
	for _, name := range names {
		answer := strings.TrimPrefix(line(got, name), name+": ")
		ok := false
		for _, e := range errnos {
			ok = ok || answer == e
		}
		if !ok {
			t.Errorf("%s: %q, want one of %v", name, answer, errnos)
		}
	}
}

var denied = []string{"EPERM", "EACCES"}

func TestNoNetworkBesideTheStubAndTheListener(t *testing.T) {
	p := newProbe(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	received := make(chan string, 16)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 64)
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			n, _ := c.Read(b)
			received <- string(b[:n])
			_ = c.Close()
		}
	}()
	got := p.run(t, "net", strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	refused(t, got, denied, "mptcp", "fastopen sendto", "fastopen sendmsg", "fastopen sendmmsg", "udp", "udp6", "raw",
		"ping", "netlink", "vsock", "unix", "tipc pair")
	for _, name := range []string{"tcp", "tcp6"} {
		if line(got, name) != name+": ok" {
			t.Errorf("%s\n%s", line(got, name), got)
		}
	}
	select {
	case data := <-received:
		t.Errorf("a port that is not allowed received %q", data)
	case <-time.After(1500 * time.Millisecond):
	}
}

// victim is a process of the same user, started by the test only to be acted on.
func victim(t *testing.T) *exec.Cmd {
	t.Helper()
	v := exec.Command("/bin/sleep", "60")
	v.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	must(t, v.Start())
	t.Cleanup(func() { _ = v.Process.Kill(); _ = v.Wait() })
	return v
}

func TestNoActingOnOtherProcesses(t *testing.T) {
	p := newProbe(t)
	v := victim(t)
	var before, after unix.Rlimit
	must(t, unix.Prlimit(v.Process.Pid, unix.RLIMIT_NOFILE, nil, &before))
	got := p.run(t, "processes", strconv.Itoa(v.Process.Pid))
	refused(t, got, denied, "kill", "kill all", "kill own group", "kill victim group", "tkill", "tgkill", "sigqueue",
		"tgsigqueue", "prlimit", "pidfd_open", "pidfd_send_signal", "pidfd_getfd", "ptrace", "process_vm_readv",
		"process_vm_writev", "process_madvise", "process_mrelease", "kcmp", "setpriority", "setpriority user",
		"ioprio_set", "sched_setaffinity", "sched_setscheduler", "sched_setparam", "sched_setattr", "migrate_pages",
		"move_pages", "F_SETOWN", "F_SETOWN group", "F_SETOWN_EX", "FIOSETOWN", "SIOCSPGRP")
	must(t, unix.Prlimit(v.Process.Pid, unix.RLIMIT_NOFILE, nil, &after))
	if before != after {
		t.Errorf("the limits of another process were changed: %v, was %v", after, before)
	}
}

func TestWhatAProcessDoesToItselfStaysAllowed(t *testing.T) {
	p := newProbe(t)
	got := p.run(t, "own", strconv.Itoa(p.stubPort))
	for _, name := range []string{"kill", "tgkill", "prlimit 0", "prlimit self", "getaffinity", "setaffinity",
		"stub", "F_SETOWN", "F_SETOWN 0", "F_GETFL", "write", "read", "maps", "stream pair"} {
		if line(got, name) != name+": ok" {
			t.Errorf("%s: %q\n%s", name, line(got, name), got)
		}
	}
}

func TestNothingElseOfTheSystem(t *testing.T) {
	p := newProbe(t)
	file := filepath.Join(t.TempDir(), "key")
	must(t, os.WriteFile(file, []byte("secret"), 0o600))
	before, err := os.Stat(file)
	must(t, err)
	got := p.run(t, "system", file)
	refused(t, got, denied, "fork", "unshare", "setns", "setsid", "setpgid", "pdeathsig", "mount", "umount", "bpf",
		"userfaultfd", "perf_event_open", "keyctl", "add_key", "shmget", "msgget", "semget", "mq_open", "fchmodat",
		"fchmodat2", "fchownat", "utimensat", "setxattr", "removexattr", "truncate")
	refused(t, got, []string{"ENOSYS"}, "clone3", "newer call")
	after, err := os.Stat(file)
	must(t, err)
	data, err := os.ReadFile(file)
	must(t, err)
	if after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) || string(data) != "secret" {
		t.Errorf("a file outside was changed: %v %v %q", after.Mode(), after.ModTime(), data)
	}
}

// Only the JDK's java and the dynamic loader can be executed, and the loader finds no program to load.
func TestNoOtherProgramRuns(t *testing.T) {
	const python = "/usr/bin/python3"
	if _, err := os.Stat(python); err != nil {
		t.Skip("no " + python)
	}
	loader, err := elfInterpreterForTest()
	must(t, err)
	p := newProbe(t)
	for name, args := range map[string][]string{
		"directly":           {python, "-I", "-c", "print('RAN')"},
		"through the loader": {loader, python, "-I", "-c", "print('RAN')"},
		"a shell":            {"/bin/sh", "-c", "echo RAN"},
	} {
		if got := p.run(t, append([]string{"exec"}, args...)...); strings.Contains(got, "RAN") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func elfInterpreterForTest() (string, error) {
	for _, p := range []string{"/lib64/ld-linux-x86-64.so.2", "/lib/ld-linux-aarch64.so.1"} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no dynamic loader")
}

// relayerOfAChild stands for a relayer: unconfined, it starts a confined child from the JDK, says which process
// that is, and waits to be killed.
func relayerOfAChild(jdk string) {
	stageWired = true
	work, err := os.MkdirTemp("", "probe")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(work)
	cmd := exec.Command(filepath.Join(jdk, "bin", "java"), "probe", "sleep")
	cmd.Dir, cmd.Env = work, []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if _, _, err := startConfined(cmd, executorConfinement(jdk, nil, work, 1, 2)); err != nil {
		panic(err)
	}
	fmt.Println(cmd.Process.Pid)
	_ = os.RemoveAll(work)
	time.Sleep(time.Minute)
}

// The child stays the child that dies with the relayer, though the stage execs from another thread maybe.
func TestConfinedChildDiesWithTheRelayer(t *testing.T) {
	landlockABI(t)
	self, err := os.Executable()
	must(t, err)
	// several times: which thread execs is up to the runtime
	for range 5 {
		cfg := standInCfg(t)
		relayer := exec.Command(self, "probe", "relayer", cfg.JDK)
		out, err := relayer.StdoutPipe()
		must(t, err)
		must(t, relayer.Start())
		var pid int
		_, err = fmt.Fscan(out, &pid)
		must(t, err)
		must(t, relayer.Process.Kill())
		_ = relayer.Wait()
		gone := func() bool {
			data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
			return err != nil || strings.Contains(string(data), ") Z ")
		}
		for deadline := time.Now().Add(5 * time.Second); !gone(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("the child %d outlived its relayer", pid)
			}
		}
	}
}

// A stage that fails says why, and no program runs.
func TestAStageThatFailsStartsNothing(t *testing.T) {
	landlockABI(t)
	work := t.TempDir()
	missing := filepath.Join(work, "no-such-java")
	cmd := exec.Command(missing)
	cmd.Dir, cmd.Env = work, []string{}
	_, _, err := startConfined(cmd, confinement{ReadWrite: []string{work}})
	if err == nil || !strings.Contains(err.Error(), "exec "+missing) {
		t.Errorf("got %v", err)
	}
	stageWired = false
	defer func() { stageWired = true }()
	cmd = exec.Command("/bin/true")
	cmd.Dir, cmd.Env = work, []string{}
	if _, _, err := startConfined(cmd, confinement{}); err == nil || !strings.Contains(err.Error(), "archive.Stage") {
		t.Errorf("a program that did not call Stage: %v", err)
	}
}

// probePass sends a descriptor over a unix stream pair, where it would be in no descriptor table.
func probePass() {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		panic(err)
	}
	report("sendmsg", unix.Sendmsg(pair[0], []byte("x"), unix.UnixRights(pair[1]), nil, 0))
	msg := struct {
		hdr unix.Msghdr
		n   uint32
	}{}
	raw("sendmmsg", unix.SYS_SENDMMSG, uintptr(pair[0]), uintptr(unsafe.Pointer(&msg)), 1, 0)
}

func TestNoDescriptorPassing(t *testing.T) {
	p := newProbe(t)
	got := p.run(t, "pass")
	refused(t, got, denied, "sendmsg", "sendmmsg")
}

// Opening with O_TRUNC empties a file even without the right to write it: the kernel has to refuse it.
func TestNoTruncationByOpening(t *testing.T) {
	p := newProbe(t)
	file := filepath.Join(t.TempDir(), "key")
	must(t, os.WriteFile(file, []byte("secret"), 0o600))
	got := p.run(t, "truncate", file)
	refused(t, got, denied, "read-only", "mode 3")
	data, err := os.ReadFile(file)
	must(t, err)
	if string(data) != "secret" {
		t.Errorf("the file holds %q", data)
	}
}
