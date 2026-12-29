package main

import (
	"testing"

	"github.com/CreditsCommunity/bridge/relayer/internal/config"
)

// The running relayer's own node caches reads when credits.read_cache says so.
func TestOwnNodeReadCache(t *testing.T) {
	for _, on := range []bool{true, false} {
		cfg := config.Config{Credits: config.CreditsCfg{NodeAPI: "127.0.0.1:1", ReadCache: on}}
		if got := ownNode(cfg).CachesReads(); got != on {
			t.Fatal(on, got)
		}
	}
}
