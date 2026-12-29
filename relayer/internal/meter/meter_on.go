//go:build faults

package meter

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/mr-tron/base58"
)

type inKey struct{}

// sum is what one name took in a window.
type sum struct {
	N     int   `json:"n"`
	Ms    int64 `json:"ms"`
	MaxMs int64 `json:"max"`
}

type table struct {
	mu   sync.Mutex
	sums map[[2]string]*sum // by kind and name
}

var (
	on  = start(os.Getenv("RELAYER_METER"), os.Stderr)
	all table
)

func start(every string, out io.Writer) bool {
	s, err := strconv.Atoi(every)
	if err != nil || s <= 0 {
		return false
	}
	go func() {
		for range time.Tick(time.Duration(s) * time.Second) {
			all.report(out, time.Now())
		}
	}()
	return true
}

func (t *table) add(kind, name string, took time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sums == nil {
		t.sums = map[[2]string]*sum{}
	}
	s := t.sums[[2]string{kind, name}]
	if s == nil {
		s = &sum{}
		t.sums[[2]string{kind, name}] = s
	}
	s.N++
	s.Ms += took.Milliseconds()
	s.MaxMs = max(s.MaxMs, took.Milliseconds())
}

// report writes the window's sums, a line each (short, so that lines of others do not come between), and begins anew.
func (t *table) report(out io.Writer, now time.Time) {
	t.mu.Lock()
	sums := t.sums
	t.sums = nil
	t.mu.Unlock()
	for k, s := range sums {
		line, err := json.Marshal(struct {
			Time string `json:"time"`
			Msg  string `json:"msg"`
			Kind string `json:"kind"`
			Name string `json:"name"`
			*sum
		}{now.UTC().Format(time.RFC3339), "meter", k[0], k[1], s})
		if err == nil {
			_, _ = out.Write(append(line, '\n'))
		}
	}
}

// In marks what is read with the context it returns as name's; the function it returns ends name's time.
func In(ctx context.Context, name string) (context.Context, func()) {
	if !on {
		return ctx, func() {}
	}
	began := time.Now()
	return context.WithValue(ctx, inKey{}, name), func() { Since(name, began) }
}

// Since records that name took the time since began.
func Since(name string, began time.Time) {
	if on {
		all.add("time", name, time.Since(began))
	}
}

// Read records one read that began at began: of method of contract, or of a server when contract is zero.
func Read(ctx context.Context, contract [32]byte, method string, began time.Time) {
	if !on {
		return
	}
	took := time.Since(began)
	who, _ := ctx.Value(inKey{}).(string)
	name := method
	if contract != ([32]byte{}) {
		name = base58.Encode(contract[:])[:6] + " " + method
	}
	all.add("read", name, took)
	kind := "reads of"
	if contract == ([32]byte{}) {
		kind = method + " of"
	}
	all.add(kind, who, took)
}

// Cache records one thing the read cache did for contract: what is "marker" (the state asked), "hit confirmed",
// "hit provisional", "miss new", "miss blocks", "miss age", "miss behind" or "changed" (the state changed during a
// read, so nothing was kept). None of them counts as a getter run.
func Cache(contract [32]byte, what string, began time.Time) {
	if on {
		all.add("cache", base58.Encode(contract[:])[:6]+" "+what, time.Since(began))
	}
}

// events are the moments, written as they happen: unlike the sums they say when.
var events struct {
	mu   sync.Mutex
	out  io.Writer // os.Stderr when nil
	seen map[[2]string]bool
}

func write(name, id string, at int64) {
	line, err := json.Marshal(struct {
		Time string `json:"time"`
		Msg  string `json:"msg"`
		Kind string `json:"kind"`
		Name string `json:"name"`
		ID   string `json:"id"`
		At   int64  `json:"at"`
	}{time.Now().UTC().Format(time.RFC3339Nano), "meter", "event", name, id, at})
	if err != nil {
		return
	}
	var out io.Writer = os.Stderr
	if events.out != nil {
		out = events.out
	}
	_, _ = out.Write(append(line, '\n'))
}

// Event writes that name happened now to id, with a number of it (a block).
func Event(name, id string, at int64) {
	if !on {
		return
	}
	events.mu.Lock()
	defer events.mu.Unlock()
	write(name, id, at)
}

// First is Event, only the first time for name and id in the process's life.
func First(name, id string, at int64) {
	if !on {
		return
	}
	events.mu.Lock()
	defer events.mu.Unlock()
	if events.seen[[2]string{name, id}] {
		return
	}
	if events.seen == nil {
		events.seen = map[[2]string]bool{}
	}
	events.seen[[2]string{name, id}] = true
	write(name, id, at)
}
