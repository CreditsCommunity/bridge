package control_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
)

// cycleWaits counts how often a command waits for the running cycle to end.
type cycleWaits struct {
	*relayer.Relayer
	n int
}

func (h *cycleWaits) Locked(f func() error) error {
	h.n++
	return h.Relayer.Locked(f)
}

// A status waits for the end of one cycle, not of two: between two waits it reads the contracts, and when that takes
// longer than the pause between two cycles the second wait is a whole cycle (the suite epoch, run 51744227560: about a
// minute for a status). However many days have passed, and with every part of the status still there.
func TestStatusWaitsForOneCycle(t *testing.T) {
	t.Parallel()
	g := three(t)
	h := &cycleWaits{Relayer: g.Nodes[0].r}
	s := control.NewService(h, control.Options{})
	for day := range 4 {
		h.n = 0
		st, err := s.Status(ctx)
		must(t, err)
		if h.n != 1 {
			t.Errorf("day %d: a status waited for %d cycles", day, h.n)
		}
		if st.Bond == nil || st.Bond.BondCS == "" || st.Bond.Clear != "none" || st.Relayer == nil {
			t.Fatalf("day %d: %s", day, marshal(t, st))
		}
		g.jump(t, 24*time.Hour)
		g.run(t, 2)
	}
}
