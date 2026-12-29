package publish

import (
	"context"
	"errors"
	"time"
)

// Ask calls get for each of urls at once, each within perPeer and all within ctx, and gives each answer to got, on
// the caller's goroutine, as it arrives, until got reports that there are enough: the calls still running are then
// cancelled. A url in down is not asked, and one that cannot be reached or does not answer in time is put in it, so
// that a caller that asks several times with the same map waits for such a peer once.
func Ask[T any](ctx context.Context, urls []string, down map[string]bool, perPeer time.Duration,
	get func(ctx context.Context, url string) (T, error), got func(url string, v T) (enough bool)) {
	if ctx.Err() != nil {
		return
	}
	type answer struct {
		url string
		v   T
		err error
	}
	calls, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan answer, len(urls))
	waiting := 0
	for _, url := range urls {
		if down[url] {
			continue
		}
		waiting++
		go func() {
			one, done := context.WithTimeout(calls, perPeer)
			defer done()
			v, err := get(one, url)
			answers <- answer{url, v, err}
		}()
	}
	for ; waiting > 0; waiting-- {
		select {
		case <-ctx.Done():
			return
		case a := <-answers:
			switch {
			case a.err == nil:
				if got(a.url, a.v) {
					return
				}
			case errors.Is(a.err, ErrPeerNotFound), errors.Is(a.err, ErrBadAnswer), errors.Is(a.err, ErrTooLarge):
				// reachable: the file is missing or bad
			case ctx.Err() == nil:
				down[a.url] = true
			}
		}
	}
}
