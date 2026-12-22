package publish

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestAskStopsWhenEnoughAndRemembersTheSilent(t *testing.T) {
	get := func(ctx context.Context, url string) (string, error) {
		switch url {
		case "hang":
			<-ctx.Done()
			return "", ctx.Err()
		case "none":
			return "", ErrPeerNotFound
		}
		return url, nil
	}
	down := map[string]bool{}
	var got []string
	start := time.Now()
	Ask(context.Background(), []string{"hang", "a", "b"}, down, time.Minute, get, func(_ string, v string) bool {
		got = append(got, v)
		return len(got) == 2
	})
	slices.Sort(got)
	if time.Since(start) > 10*time.Second || !slices.Equal(got, []string{"a", "b"}) || len(down) != 0 {
		t.Fatal(got, down)
	}
	all := func(string, string) bool { return false }
	Ask(context.Background(), []string{"hang", "none", "a"}, down, 50*time.Millisecond, get, all)
	if len(down) != 1 || !down["hang"] {
		t.Fatal(down)
	}
	Ask(context.Background(), []string{"hang"}, down, time.Hour, get, all)
	// the caller's budget ends the wait, and blames nobody
	budget, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	down = map[string]bool{}
	Ask(budget, []string{"hang"}, down, time.Hour, get, all)
}
