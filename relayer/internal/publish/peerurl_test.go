package publish_test

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

func TestPeerURLAllowed(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		"https://relayer.example/":            true,
		"https://r-1.sub.example.org:8443/a/": true,
		"https://Relayer.Example./":           true,
		"https://8.8.8.8/":                    true,
		"https://[2606:4700:4700::1111]/":     true,
		// what a browser reads as an IPv4 address, or may
		"https://127.1/": false, "https://0x7f.1/": false, "https://2130706433/": false, "https://0x7f000001/": false,
		"https://127.0.0.1./": false, "https://1.example.0x1/": false, "https://example.123/": false,
		// no name of a public host
		"https://localhost/": false, "https://relayer/": false, "https://a.localhost/": false,
		"https://r_1.example/": false, "https://%31%32%37.example/": false, "https://exämple.org/": false,
		"https://10.0.0.1/": false, "https://[::1]/": false, "http://relayer.example/": false,
		"https://u@relayer.example/": false, "https://relayer.example/?q": false, "https://relayer.example/#f": false,
		"": false,
	} {
		if got := publish.PeerURLAllowed(raw, false); got != want {
			t.Errorf("%q: %v, want %v", raw, got, want)
		}
	}
	if !publish.PeerURLAllowed("http://127.0.0.1:8080/", true) {
		t.Error("allow_http_peers does not lift the rules")
	}
}
