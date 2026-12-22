package clock

import (
	"sync"
	"testing"
	"time"
)

var _ = []Clock{System{}, &Fake{}}

func TestSystem(t *testing.T) {
	before := time.Now()
	now := System{}.Now()
	if now.Before(before) || now.After(time.Now()) {
		t.Errorf("Now = %v", now)
	}
}

// Run with -race: later tests share one Fake between relayers.
func TestFake(t *testing.T) {
	start := time.Unix(1_000_000, 0)
	f := &Fake{T: start}
	if !f.Now().Equal(start) {
		t.Fatalf("Now = %v", f.Now())
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				f.Advance(time.Second)
				f.Now()
			}
		}()
	}
	wg.Wait()
	if got := f.Now().Sub(start); got != 800*time.Second {
		t.Errorf("advanced %v", got)
	}
}
