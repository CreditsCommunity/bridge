package harness

import (
	"fmt"
	"net"
	"testing"
)

// A given port is one outgoing connections cannot take before its process listens, and is given once.
func TestFreePort(t *testing.T) {
	seen := map[int]bool{}
	for range 200 {
		port, err := freePort()
		if err != nil {
			t.Fatal(err)
		}
		if port < firstPort || port >= lastPort || seen[port] {
			t.Fatal("port", port, "given before:", seen[port])
		}
		seen[port] = true
	}
	next := firstPort + int((lastGiven.Load()+1)%(lastPort-firstPort))
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", next))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	if port, err := freePort(); err != nil || port == next {
		t.Fatal("a port in use was given", port, err)
	}
}
