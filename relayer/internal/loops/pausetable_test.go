package loops

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// Every way a read before Token's pause can fail, against what is noted of the last pause that succeeded.
func TestPauseWhateverTheReadsAnswer(t *testing.T) {
	now := int64(1) << 40
	const (
		none   = iota // nothing noted
		recent        // noted within pauseRetry
		old           // noted long ago, within the 7 days
	)
	noted := [3]int64{0, now - 1000, now - (pauseRetry + time.Hour).Milliseconds()}
	type want [3]bool // sent: none, recent, old
	for _, r := range []struct {
		name            string
		readErr         error // of Token's state; nil: it reads as not paused
		flooded         bool  // Token's history does not show whether the noted one landed
		critical, other want
	}{
		// a history that holds no success: the noted one's block was replaced
		{"all read", nil, false, want{true, false, true}, want{true, false, true}},
		{"history flooded", nil, true, want{true, false, true}, want{true, false, true}},
		{"error", credits.ErrUnreachable, false, want{true, false, true}, want{true, false, false}},
		{"late", context.DeadlineExceeded, false, want{true, false, true}, want{true, false, false}},
		{"backoff", contracts.ErrPauseBackoff, false, want{true, false, true}, want{true, false, false}},
		{"wrong answer", contracts.ErrAnswer, false, want{true, false, true}, want{true, false, false}},
		{"error, flooded", credits.ErrUnreachable, true, want{true, false, true}, want{true, false, false}},
	} {
		for _, critical := range []bool{true, false} {
			for state, done := range noted {
				expect := r.other[state]
				if critical {
					expect = r.critical[state]
				}
				name := fmt.Sprintf("%s, noted %d, critical %v", r.name, state, critical)
				chain := &floodedChain{}
				if r.flooded {
					chain.flood = pauseScanPages*wdPage + 500
				}
				token := &pauseToken{readErr: r.readErr}
				e := pauseEnv(t, chain, token, done)
				err := e.pauseToken(context.Background(), "x", critical, false, now)
				if (token.sent == 1) != expect {
					t.Error(name, "sent", token.sent)
				}
				if critical && r.readErr != nil && !errors.Is(err, r.readErr) || r.readErr == nil && err != nil {
					t.Error(name, "error", err)
				}
				tried, _ := e.Store.Cursor(curTokenTry)
				if (tried == uint64(now)) != expect {
					t.Error(name, "try noted", tried)
				}
				if expect && !credits.IsPause(token.ctx) {
					t.Error(name, "without the pause's place")
				}
			}
		}
	}
}

// A pause that never left starts no wait.
func TestAPauseThatNeverLeftStartsNoWait(t *testing.T) {
	now := int64(1) << 40
	token := &pauseToken{err: credits.ErrUnreachable}
	e := pauseEnv(t, &floodedChain{}, token, 0)
	for i := range int64(2) {
		if err := e.pauseToken(context.Background(), "x", true, false, now+i); !errors.Is(err, credits.ErrUnreachable) {
			t.Fatal(err)
		}
	}
	try, _ := e.Store.Cursor(curTokenTry)
	wall, _ := e.Store.Cursor(curTokenWall)
	if token.sent != 2 || try != 0 || wall != 0 {
		t.Fatal(token.sent, try, wall)
	}
	if err := ManualPauseToken(context.Background(), e, "x"); err == nil {
		t.Fatal("sent")
	}
	if try, _ = e.Store.Cursor(curTokenTry); try != 0 {
		t.Fatal("ctl pause left a try", try)
	}
}
