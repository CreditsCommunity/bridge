package credits

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestThePauseCallHasAPlaceOfItsOwn(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	wg := places(t, h, n, 8)
	// a paid read that does not come back takes the urgent place
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = n.Send(Urgent(ctx), key, call("slow"))
	}()
	eventually(t, "the urgent place to be taken", func() bool { return h.holding() == 9 })
	within(t, func() {
		c, cancel := context.WithCancel(ctx)
		defer cancel()
		r, err := n.Send(Pause(c), key, call("pause"))
		if err != nil || r.Code != 0 {
			t.Error(r, err)
		}
	})
	h.open()
	wg.Wait()
}

func TestHoldWaitsForAPauseInFlight(t *testing.T) {
	h := newChain(t)
	n := wallet(t, h.stub, 8, testStore(t, storePath(t)), nil)
	h.hold["slow"] = true
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = n.Send(Pause(ctx), key, call("slow"))
	}()
	eventually(t, "the pause's place to be taken", func() bool { return h.holding() == 1 })
	free := make(chan error, 1)
	go func() {
		_, _, err := n.Holder(key.Public()).Hold(ctx, time.Minute)
		free <- err
	}()
	select {
	case err := <-free:
		t.Error("the wallet was given while a pause was in flight", err)
		free <- err
	case <-time.After(200 * time.Millisecond):
	}
	h.open()
	wg.Wait()
	if err := <-free; err != nil {
		t.Fatal(err)
	}
}
