package loops_test

// Registry founds whoever is qualified when activateBootstrap runs, by that day's values or the day before's: in the
// last minutes of a day it is not sent while a founder is qualified only by yesterday's (re-review G7 N-6).

import (
	"context"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// lateToday's values of the current day do not have the applicant id qualified.
type lateToday struct {
	contracts.Registry
	today func() uint64
	id    uint64
}

func (r lateToday) Bootstrap(c context.Context, day uint64) ([]cert.BootEntry, error) {
	out, err := r.Registry.Bootstrap(c, day)
	for i := range out {
		if day == r.today() && out[i].RelayerID == r.id {
			out[i].F = cert.False
		}
	}
	return out, err
}

func TestActivationNotSentBeforeMidnightOnYesterdaysValues(t *testing.T) {
	t.Parallel()
	a := newActivation(t, 7, 7)
	a.qualify(7)
	a.e.L.Ten.Registry = lateToday{a.e.L.Ten.Registry,
		func() uint64 { return uint64(a.c.W.NowMs() / dayMs) }, a.id(0)}
	a.c.atDayTime(t, 24*time.Hour-8*time.Minute)
	a.after(t, 0)
	if a.sent != 0 {
		t.Fatal("sent just before midnight")
	}
	a.after(t, 30*time.Minute)
	a.goes(t)
}
