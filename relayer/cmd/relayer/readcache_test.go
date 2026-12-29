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

// Two runs confirm an answer when they are the confirmation depth apart, and no less than an older pause state has to
// stand.
func TestOwnNodeReadCacheGap(t *testing.T) {
	for confirmations, want := range map[int64]int64{0: 10, 10: 10, 30: 30} {
		cfg := config.Config{Credits: config.CreditsCfg{NodeAPI: "127.0.0.1:1", ReadCache: true,
			Confirmations: confirmations}}
		if got := ownNode(cfg).ReadCacheGap(); got != want {
			t.Fatal(confirmations, got)
		}
	}
}
