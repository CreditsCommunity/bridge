package archive

// Who holds the two ends of the executor's TCP connections, from /proc. The node's own executor runs
// third-party code on the same host and reaches the loopback, so neither a listener nor a connection is taken
// on trust.

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	tcpEstablished = "01"
	tcpListen      = "0A"
)

// tcpSocket is a line of /proc/net/tcp or tcp6, IPv4-mapped addresses given as IPv4.
type tcpSocket struct {
	local, remote netip.AddrPort
	state, inode  string
}

// procAddr reads "0100007F:1F90": the address as 32-bit words in the host's (little-endian) order.
func procAddr(s string) (netip.AddrPort, bool) {
	a, p, ok := strings.Cut(s, ":")
	raw, err := hex.DecodeString(a)
	port, perr := strconv.ParseUint(p, 16, 16)
	if !ok || err != nil || perr != nil || len(raw)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		slices.Reverse(raw[i : i+4])
	}
	addr, ok := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(addr.Unmap(), uint16(port)), ok
}

func tcpSockets() ([]tcpSocket, error) {
	var out []tcpSocket
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(table)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		lines := bufio.NewScanner(f)
		for lines.Scan() {
			fields := strings.Fields(lines.Text())
			if len(fields) < 10 {
				continue
			}
			local, ok1 := procAddr(fields[1])
			remote, ok2 := procAddr(fields[2])
			if ok1 && ok2 {
				out = append(out, tcpSocket{local, remote, fields[3], fields[9]})
			}
		}
		err = lines.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// family is pid and its descendants.
func family(pid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []int{pid}
	}
	children := map[int][]int{}
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// pid (name, which may hold spaces and parentheses) state ppid ...
		fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
		if len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			children[parent] = append(children[parent], n)
		}
	}
	out := []int{pid}
	for i := 0; i < len(out); i++ {
		out = append(out, children[out[i]]...)
	}
	return out
}

// socketInodes are the sockets pid and its descendants hold.
func socketInodes(pid int) map[string]bool {
	own := map[string]bool{}
	for _, p := range family(pid) {
		dir := "/proc/" + strconv.Itoa(p) + "/fd/"
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(dir + fd.Name())
			if inode, ok := strings.CutPrefix(link, "socket:["); err == nil && ok {
				own[strings.TrimSuffix(inode, "]")] = true
			}
		}
	}
	return own
}

var errNoListener = errors.New("nothing listens on the executor's port")

// ownsListener checks that every socket listening on port is of pid and on the loopback address.
func ownsListener(pid, port int) error {
	sockets, err := tcpSockets()
	if err != nil {
		return err
	}
	own, found := socketInodes(pid), false
	for _, s := range sockets {
		if s.state != tcpListen || int(s.local.Port()) != port {
			continue
		}
		if !own[s.inode] {
			return fmt.Errorf("port %d is served by another process", port)
		}
		if !s.local.Addr().IsLoopback() {
			return fmt.Errorf("the executor listens beyond the loopback address (it must honour "+
				"contract.executor.host, as the community executor does): %s", s.local.Addr())
		}
		found = true
	}
	if !found {
		return errNoListener
	}
	return nil
}

// threadSockets are the sockets in the descriptor tables of every thread of pid and its descendants: a thread
// can have a table of its own. A table that cannot be read is an error.
func threadSockets(pid int) (map[string]bool, error) {
	own := map[string]bool{}
	for _, p := range family(pid) {
		tasks := "/proc/" + strconv.Itoa(p) + "/task/"
		threads, err := os.ReadDir(tasks)
		if err != nil {
			return nil, err
		}
		for _, thread := range threads {
			dir := tasks + thread.Name() + "/fd/"
			fds, err := os.ReadDir(dir)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
				continue // the thread has ended
			}
			if err != nil {
				return nil, err
			}
			for _, fd := range fds {
				link, err := os.Readlink(dir + fd.Name())
				if inode, ok := strings.CutPrefix(link, "socket:["); err == nil && ok {
					own[strings.TrimSuffix(inode, "]")] = true
				}
			}
		}
	}
	return own, nil
}

// onlyListener checks that pid listens on 127.0.0.1:port and nowhere else.
func onlyListener(pid, port int) error {
	own, err := threadSockets(pid)
	if err != nil {
		return err
	}
	sockets, err := tcpSockets()
	if err != nil {
		return err
	}
	want, found := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port)), false
	for _, s := range sockets {
		if s.state != tcpListen || !own[s.inode] {
			continue
		}
		if s.local != want {
			return fmt.Errorf("the executor has a listener on %s", s.local)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("the executor no longer listens on %s", want)
	}
	return nil
}

// ownsSocket checks that the end at local of the connection local-remote is a socket of pid. It does not look at
// the other end.
func ownsSocket(pid int, local, remote netip.AddrPort) error {
	sockets, err := tcpSockets()
	if err != nil {
		return err
	}
	for _, s := range sockets {
		if s.state != tcpListen && s.local == local && s.remote == remote {
			if socketInodes(pid)[s.inode] {
				return nil
			}
			return fmt.Errorf("the connection %s-%s ends in another process", remote, local)
		}
	}
	return fmt.Errorf("no connection %s-%s", remote, local)
}
