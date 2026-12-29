package config

import (
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// credits.read_cache is on unless the file says false.
func TestReadCacheSetting(t *testing.T) {
	for text, want := range map[string]bool{"": true, "[credits]\nread_cache = false\n": false,
		"[credits]\nread_cache = true\n": true} {
		c := defaults()
		meta, err := toml.Decode(text, &c)
		if err != nil || len(meta.Undecoded()) != 0 || c.Credits.ReadCache != want {
			t.Fatalf("%q: %v %v %v", text, c.Credits.ReadCache, err, meta.Undecoded())
		}
	}
}

// An answer of the read cache reaches no round a confirmation depth after the one that first saw it.
const _ = uint(minConfirmations - credits.ReadCacheBlocks - 1)
