package publish

import (
	"crypto/sha256"
	"runtime"
	"testing"
	"time"

	"github.com/mr-tron/base58"
)

func TestReviewR5IndexCost(t *testing.T) {
	p := newPub(t)
	m := map[string][][2]uint64{}
	for b := range uint64(8192) {
		for i := range uint64(256) {
			h := sha256.Sum256([]byte{byte(b), byte(b >> 8), byte(i)})
			w := base58.Encode(h[:])
			m[w] = append(m[w], [2]uint64{b, i})
		}
	}
	var a, z runtime.MemStats
	runtime.ReadMemStats(&a)
	at := time.Now()
	if err := p.PutParkedIndex(m); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&z)
	t.Logf("one index: %v, %d MB allocated, map heap %d MB", time.Since(at), (z.TotalAlloc-a.TotalAlloc)>>20, a.HeapAlloc>>20)
}
