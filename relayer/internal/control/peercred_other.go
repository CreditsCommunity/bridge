//go:build !linux

package control

import "net"

// peerIs refuses every connection where the peer's user cannot be read.
func peerIs(*net.UnixConn, int) bool { return false }
