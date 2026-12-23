package credits

import (
	"context"
	"testing"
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
