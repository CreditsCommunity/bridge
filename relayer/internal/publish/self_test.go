package publish

import (
	"net/netip"
	"testing"
)

// The fetch of a relayer's own files may dial this machine's public address; a private or loopback one is still
// refused, since no peer could reach it.
func TestSelfPeersDialOnlyPublicAddresses(t *testing.T) {
	p := NewSelfPeers(31337, [32]byte{1}, false).(*Peers)
	if !p.allowed(netip.MustParseAddrPort("8.8.8.8:443")) {
		t.Fatal("public refused")
	}
	for _, a := range []string{"127.0.0.1:443", "10.0.0.1:443", "169.254.169.254:80"} {
		if p.allowed(netip.MustParseAddrPort(a)) {
			t.Fatal(a)
		}
	}
}
