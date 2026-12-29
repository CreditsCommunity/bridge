package loops_test

// Review of the night's fixes, M-8: a member that joined after an epoch's first day has no list for it and can get
// none, so it is not reported as missing one.

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func TestNoPayeesAreMissedForAMemberThatJoinedAfterTheFirstDay(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	advanceTo(t, c.W, 1, 25*time.Hour) // nothing was read in the first day of epoch 1
	e := c.Envs[0]
	late := base58.Encode(c.W.Identities[1].NodeWallet[:])
	early := base58.Encode(c.W.Identities[2].NodeWallet[:])
	joined := func(at time.Duration) int64 { return c.W.NowMs() - (25 * time.Hour).Milliseconds() + at.Milliseconds() }
	// as Rewards' history says since when each wallet is in its set
	raw, err := json.Marshal(map[string]any{"Now": map[string]any{"Joined": map[string]int64{
		late: joined(24*time.Hour + time.Minute), early: joined(23 * time.Hour)}}})
	must(t, err)
	must(t, e.Store.PutReport("rewards-inputs/rewards", raw))
	var log bytes.Buffer
	e.L.Log = slog.New(slog.NewTextHandler(&log, nil))
	e.run(t, loops.PayeesReadStep)
	missing := log.String()
	if !alarmed(e, loops.AlarmPayeesUnsigned) {
		t.Fatal("no alarm", e.L.Alarms)
	}
	if strings.Contains(missing, late) || !strings.Contains(missing, early) {
		t.Errorf("missing %q: late member %s, early member %s", missing, late, early)
	}
}
