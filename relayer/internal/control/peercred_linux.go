//go:build linux

package control

import (
	"net"
	"syscall"
)

// peerIs reports that the process at the other end of c runs as uid (SO_PEERCRED).
func peerIs(c *net.UnixConn, uid int) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var cred *syscall.Ucred
	var cerr error
	err = raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return err == nil && cerr == nil && cred != nil && int(cred.Uid) == uid
}
