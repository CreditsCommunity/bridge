package credits

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// cached is a stub contract with a state, and a node that caches its reads. Every getter run answers the count of the
// runs so far, so that a kept answer is told from a new one.
type cached struct {
	h    *stub
	n    *Node
	runs atomic.Int64
	at   atomic.Int64 // of the node's clock, ns after the start
	low  atomic.Int64 // the low mark of the round of the reads

	mu    sync.Mutex
	state string
}

func (c *cached) setState(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state = s
}

func stateAnswer(state string) *api.SmartContractGetResult_ {
	return &api.SmartContractGetResult_{Status: ok(), SmartContract: &api.SmartContract{ObjectState: []byte(state)}}
}

// noState is the node's refusal to tell a state.
func noState() *api.SmartContractGetResult_ {
	r := stateAnswer("one")
	r.Status = &general.APIResponse{Code: 1, Message: "no"}
	return r
}

func (c *cached) states(*connStub) *api.SmartContractGetResult_ {
	c.mu.Lock()
	defer c.mu.Unlock()
	return stateAnswer(c.state)
}

func newCached(t *testing.T) *cached {
	t.Helper()
	c := &cached{h: newStub(t), state: "one"}
	c.h.states = c.states
	c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ { return value(VLong(c.runs.Add(1))) }
	c.n = dial(c.h)
	c.n.EnableReadCache(10)
	start := time.Unix(1_700_000_000, 0)
	c.n.cache.now = func() time.Time { return start.Add(time.Duration(c.at.Load())) }
	c.n.latest.Store(100)
	c.round(0)
	return c
}

// blocks lets k blocks pass, as Sync sees them.
func (c *cached) blocks(k int64) { c.n.latest.Add(k) }

// round begins a new round, of a step whose head is head (0: none).
func (c *cached) round(head int64) {
	low, _ := RoundOf(c.n.Round(ctx, head))
	c.low.Store(low)
}

// later is a round a confirmation depth later.
func (c *cached) later() {
	c.blocks(10)
	c.round(0)
}

// ctx is a context of the round.
func (c *cached) ctx() context.Context { return context.WithValue(ctx, roundKey{}, c.low.Load()) }

// read is a read of getN by the source 1 in the round, and must answer want.
func (c *cached) read(t *testing.T, want int64, params ...*general.Variant) {
	t.Helper()
	v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN", params...)
	if err != nil || v.GetVLong() != want {
		t.Fatalf("want %d, got %v %v", want, v, err)
	}
}

func TestReadCacheHitRunsNoGetter(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	c.read(t, 1)
	c.read(t, 1)
	// one marker for each read, and one after the getter
	if c.runs.Load() != 1 || c.h.countCalls("SmartContractGet") != 4 {
		t.Fatal(c.runs.Load(), c.h.countCalls("SmartContractGet"))
	}
}

func TestReadCacheStateChange(t *testing.T) {
	c := newCached(t)
	c.read(t, 1, VString("a"))
	c.read(t, 2, VString("b"))
	c.setState("two")
	c.read(t, 3, VString("a"))
	c.read(t, 3, VString("a"))
	// the entries of the state before are gone, not only passed over
	if n, _ := c.n.cache.size(); n != 1 {
		t.Fatal("entries", n)
	}
	c.setState("one")
	c.read(t, 4, VString("b"))
}

// What a getter answered while the state changed is of no known state: it is kept neither for the state before,
// should the contract be back at it, nor for the state after.
func TestReadCacheChangedDuringTheRead(t *testing.T) {
	for _, when := range []string{"before the getter ran", "after the getter ran"} {
		for _, then := range []string{"one", "two"} {
			t.Run(when+", then "+then, func(t *testing.T) {
				c := newCached(t)
				var markers atomic.Int64
				if when == "before the getter ran" {
					c.h.onFlow = func(n int) {
						if n == 1 {
							c.setState("two")
						}
					}
				} else {
					c.h.states = func(s *connStub) *api.SmartContractGetResult_ {
						if markers.Add(1) == 2 {
							c.setState("two")
						}
						return c.states(s)
					}
				}
				c.read(t, 1)
				c.setState(then)
				c.read(t, 2)
				c.read(t, 2)
			})
		}
	}
}

func TestReadCacheStoresNoError(t *testing.T) {
	c := newCached(t)
	good := c.h.decide
	for _, a := range []struct {
		a    *api.TransactionFlowResult_
		want error
	}{
		{answer(1, "contract is blacklisted"), ErrRefused},
		{answer(0, "Success: "), ErrBadResponse},
		{value(VString("Credits Node error: Failure: ")), ErrGetterFailed},
	} {
		c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ { c.runs.Add(1); return a.a }
		before := c.runs.Load()
		for range 2 {
			if v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN"); !errors.Is(err, a.want) || v != nil {
				t.Fatal(v, err)
			}
		}
		if c.runs.Load() != before+2 {
			t.Fatal("an error was kept", a.want)
		}
	}
	c.h.decide = good
	c.read(t, 7)
}

func TestReadCacheEmptyState(t *testing.T) {
	c := newCached(t)
	c.setState("")
	c.read(t, 1)
	c.read(t, 2)
	if n, _ := c.n.cache.size(); n != 0 || c.h.countCalls("SmartContractGet") != 2 {
		t.Fatal(n, c.h.countCalls("SmartContractGet"))
	}
	// no marker is no failure: the next read asks again
	c.setState("one")
	c.read(t, 3)
	c.read(t, 3)
}

// hang has the markers from the n-th on stay unanswered; it counts those asked.
func (c *cached) hang(t *testing.T, from int64) *atomic.Int64 {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	asked := &atomic.Int64{}
	c.h.states = func(s *connStub) *api.SmartContractGetResult_ {
		if asked.Add(1) >= from {
			<-release
		}
		return c.states(s)
	}
	return asked
}

// A state that does not come ends at its own limit, the socket's or that of the request: the getter runs in its
// place, and the next reads do not wait for it.
func TestReadCacheMarkerTimeout(t *testing.T) {
	for name, socket := range map[string]time.Duration{"socket": 200 * time.Millisecond, "own limit": 20 * time.Second} {
		t.Run(name, func(t *testing.T) {
			c := newCached(t)
			c.n.timeout = socket
			asked := c.hang(t, 1)
			began := time.Now()
			c.read(t, 1)
			if took, limit := time.Since(began), min(socket, readCacheMarker); took < limit || took > limit+3*time.Second {
				t.Fatal("waited", took)
			}
			c.at.Store(int64(59 * time.Second))
			c.later()
			c.read(t, 2)
			if asked.Load() != 1 {
				t.Fatal(asked.Load())
			}
		})
	}
}

func TestReadCacheCallerGoneIsNoBackOff(t *testing.T) {
	c := newCached(t)
	asked := c.hang(t, 1)
	for i, gone := range []func() (context.Context, context.CancelFunc){
		func() (context.Context, context.CancelFunc) { return context.WithTimeout(c.ctx(), 50*time.Millisecond) },
		func() (context.Context, context.CancelFunc) {
			of, stop := context.WithCancel(c.ctx())
			time.AfterFunc(50*time.Millisecond, stop)
			return of, stop
		},
	} {
		of, stop := gone()
		_, err := c.n.Read(of, [32]byte{1}, contract, "getN")
		stop()
		if err == nil || c.runs.Load() != 0 || asked.Load() != int64(i+1) {
			t.Fatal(i, err, c.runs.Load(), asked.Load())
		}
	}
}

func TestReadCacheSecondMarkerHangs(t *testing.T) {
	c := newCached(t)
	c.n.timeout = 20 * time.Second
	asked := c.hang(t, 2)
	began := time.Now()
	c.read(t, 1)
	if took := time.Since(began); took < readCacheMarker || took > readCacheMarker+3*time.Second {
		t.Fatal("waited", took)
	}
	c.read(t, 2) // not stored, and the marker is left alone
	if n, _ := c.n.cache.size(); n != 0 || asked.Load() != 2 {
		t.Fatal(n, asked.Load())
	}
}

func TestReadCacheMarkerErrorBacksOff(t *testing.T) {
	for name, fail := range map[string]func(*connStub) *api.SmartContractGetResult_{
		"status": func(*connStub) *api.SmartContractGetResult_ { return noState() },
		"closed": func(s *connStub) *api.SmartContractGetResult_ {
			s.conn.Close()
			return stateAnswer("one")
		},
		"too large": func(*connStub) *api.SmartContractGetResult_ {
			return stateAnswer(strings.Repeat("x", maxElementSize+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCached(t)
			c.h.states = fail
			c.read(t, 1)
			c.read(t, 2)
			c.at.Store(int64(59 * time.Second))
			c.read(t, 3)
			asked := c.h.countCalls("SmartContractGet")
			if n, _ := c.n.cache.size(); asked != 1 || n != 0 {
				t.Fatal("markers", asked, "entries", n)
			}
			c.h.mu.Lock()
			c.h.states = c.states
			c.h.mu.Unlock()
			// another contract is asked all along
			if _, err := c.n.Read(c.ctx(), [32]byte{1}, [32]byte{8}, "getN"); err != nil ||
				c.h.countCalls("SmartContractGet") != asked+2 {
				t.Fatal(err, c.h.countCalls("SmartContractGet"))
			}
			c.at.Store(int64(61 * time.Second))
			c.read(t, 5)
			c.read(t, 5)
		})
	}
}

func TestReadCacheSecondMarkerFails(t *testing.T) {
	c := newCached(t)
	var markers atomic.Int64
	c.h.states = func(s *connStub) *api.SmartContractGetResult_ {
		if markers.Add(1) == 2 {
			return noState()
		}
		return c.states(s)
	}
	c.read(t, 1) // the answer just read
	c.read(t, 2)
	if n, _ := c.n.cache.size(); n != 0 || markers.Load() != 2 {
		t.Fatal(n, markers.Load())
	}
}

func TestReadCacheAge(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	for _, at := range []time.Duration{time.Second, 4 * time.Second, 5*time.Second - 1} {
		c.at.Store(int64(at))
		c.read(t, 1)
	}
	c.at.Store(int64(5 * time.Second))
	c.read(t, 2)
	c.read(t, 2)
}

func TestReadCacheAgeFromTheGetterRun(t *testing.T) {
	c := newCached(t)
	c.h.onFlow = func(n int) { c.at.Add(int64(4 * time.Second)) }
	c.read(t, 1) // run at 0, answered at 4 s
	c.at.Store(int64(6 * time.Second))
	c.read(t, 2)
}

func TestReadCacheBlocksApart(t *testing.T) {
	c := newCached(t)
	c.read(t, 1) // of a round at block 100
	c.blocks(4)
	c.round(0)
	c.read(t, 1)
	c.blocks(1) // the round at 104 was given it too: 5 blocks from the first
	c.round(0)
	c.read(t, 2)
	// a round that goes on: the blocks count up to the lookup
	c.blocks(5)
	c.read(t, 3)
}

// A round dates what it sees by the head of its step, which may be far behind the node: here an observation dated 100
// while the node is at 108, and the round that confirms it at 110.
// A step whose head is a confirmation depth behind the node asks the state and is given no provisional answer; what
// it runs is noted, and is not given to a round at the node's head.
func TestReadCacheStepBehindTheNode(t *testing.T) {
	c := newCached(t)
	c.blocks(8)
	c.round(100)
	c.read(t, 1)
	c.read(t, 2)
	if n, _ := c.n.cache.size(); n != 1 || c.h.countCalls("SmartContractGet") != 4 {
		t.Fatal(n, c.h.countCalls("SmartContractGet"))
	}
	c.blocks(2)
	c.round(110)
	c.read(t, 3)
}

// A step whose head is behind is not given what a round at the node's head ran, though the answer is recent; its own
// run takes its place.
func TestReadCacheAskingStepBehindTheNode(t *testing.T) {
	c := newCached(t)
	c.read(t, 1) // of a round at block 100
	c.round(95)
	c.read(t, 2)
	if asked := c.h.countCalls("SmartContractGet"); asked != 4 {
		t.Fatal(asked)
	}
	c.round(0)
	c.read(t, 3)
}

func TestReadCacheHitLowersTheAnswer(t *testing.T) {
	c := newCached(t)
	c.read(t, 1) // low 100
	c.blocks(3)
	c.round(99)
	c.read(t, 1) // given to a round of low 99
	c.blocks(1)
	c.round(0)
	c.read(t, 2) // 104 is 5 from 99, not only 4 from 100
}

// A state that goes from one to another and back while a getter runs (a removed block) leaves the marker as it was:
// what that getter answered does not reach a round a confirmation depth later.
func TestReadCacheStateBackDuringTheGetter(t *testing.T) {
	c := newCached(t)
	c.h.onFlow = func(n int) {
		if n == 1 {
			c.setState("two")
			c.setState("one")
		}
	}
	c.read(t, 1)
	c.later()
	c.read(t, 2)
}

// sync is a reading of the node's head that answers last.
func (c *cached) sync(t *testing.T, last int64) {
	t.Helper()
	c.h.mu.Lock()
	c.h.sync = &api.SyncStateResult_{Status: ok(), LastBlock: last, CurrRound: last}
	c.h.mu.Unlock()
	if _, err := c.n.Sync(ctx); err != nil {
		t.Error(err)
	}
}

// A node that answers a lower head than before may be on another chain: nothing kept or being read stays. latest is
// not lowered.
func TestReadCacheNodeWentBack(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	c.sync(t, 100)
	c.read(t, 1)
	c.sync(t, 99)
	if n, b := c.n.cache.size(); n != 0 || b != 0 || c.n.latest.Load() != 100 {
		t.Fatal(n, b, c.n.latest.Load())
	}
	c.read(t, 2)
	c.read(t, 2)
}

func TestReadCacheNodeWentBackDuringTheGetter(t *testing.T) {
	c := newCached(t)
	c.h.onFlow = func(n int) {
		if n == 1 {
			c.sync(t, 99)
		}
	}
	c.read(t, 1)
	if n, _ := c.n.cache.size(); n != 0 {
		t.Fatal("kept", n)
	}
	c.read(t, 2)
	c.read(t, 2)
}

func TestReadCacheUnmarked(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	asked := c.h.countCalls("SmartContractGet")
	want := int64(2)
	for _, of := range []context.Context{ctx, NoRound(c.ctx())} {
		v, err := c.n.Read(of, [32]byte{1}, contract, "getN")
		if err != nil || v.GetVLong() != want {
			t.Fatal(want, v, err)
		}
		want++
	}
	// a node that has read no head yet caches nothing
	c.n.latest.Store(0)
	for range 2 {
		v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN")
		if err != nil || v.GetVLong() != want {
			t.Fatal(want, v, err)
		}
		want++
	}
	if c.h.countCalls("SmartContractGet") != asked {
		t.Fatal("asked the state", c.h.countCalls("SmartContractGet"))
	}
	c.n.latest.Store(100)
	c.read(t, 1) // and what they were answered is not kept
}

func TestRoundMarks(t *testing.T) {
	h := newStub(t)
	n := dial(h)
	low := func(of context.Context, want int64) {
		t.Helper()
		if got, ok := RoundOf(of); got != want || ok != (want > 0) {
			t.Fatal(got, ok, want)
		}
	}
	low(ctx, 0)
	low(n.Round(ctx, 7), 0) // no head of the node read yet
	for _, step := range []struct{ answered, latest int64 }{{50, 50}, {40, 50}, {60, 60}} {
		h.sync = &api.SyncStateResult_{Status: ok(), LastBlock: step.answered, CurrRound: step.answered}
		if _, err := n.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		low(n.Round(ctx, 0), step.latest)
	}
	low(n.Round(ctx, 55), 55)
	low(n.Round(ctx, 70), 60)
	low(n.Round(n.Round(ctx, 55), 0), 60)
	low(NoRound(n.Round(ctx, 0)), 0)
}

func TestReadCacheMissCauses(t *testing.T) {
	c := newCached(t)
	c.constant()
	state := sha256.Sum256([]byte("one"))
	key, err := readKey([32]byte{1}, contract, "getN", nil)
	if err != nil {
		t.Fatal(err)
	}
	why := func(want string) {
		t.Helper()
		low, _ := RoundOf(c.ctx())
		if _, got := c.n.cache.get(contract, state, key, low, c.n.latest.Load()); got != want {
			t.Fatal(want, got)
		}
	}
	why("miss new")
	c.read(t, 7)
	why("hit provisional")
	c.blocks(5)
	why("miss behind")
	c.round(0)
	why("miss blocks")
	why("miss blocks") // the run stays, for a later one to confirm
	c.after(5, 10*time.Second)
	c.read(t, 7)
	why("hit confirmed")
	c.round(50)
	why("hit confirmed")
	c.after(0, time.Minute)
	why("miss age")
}

// constant has every getter run answer 7 until the returned value is changed; runs counts them.
func (c *cached) constant() *atomic.Int64 {
	answer := &atomic.Int64{}
	answer.Store(7)
	c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ {
		c.runs.Add(1)
		return value(VLong(answer.Load()))
	}
	return answer
}

// after lets blocks and time pass and begins a round at the node's head.
func (c *cached) after(blocks int64, d time.Duration) {
	c.blocks(blocks)
	c.at.Add(int64(d))
	c.round(0)
}

// ran reads the constant answer and says whether a getter ran for it.
func (c *cached) ran(t *testing.T, answer int64) bool {
	t.Helper()
	runs := c.runs.Load()
	c.read(t, answer)
	return c.runs.Load() != runs
}

// confirmed says whether a round far after every run so far, and past the age of a provisional answer, is given the
// answer kept.
func (c *cached) confirmed(t *testing.T) bool {
	t.Helper()
	c.after(100, 6*time.Second)
	return !c.ran(t, 7)
}

// A run that begins at least the gap in blocks and 10 s after the first ended, and answers the same, confirms it.
func TestReadCacheTwoRuns(t *testing.T) {
	for _, x := range []struct {
		gap, blocks int64
		after       time.Duration
		confirms    bool
	}{
		{10, 10, 10 * time.Second, true},
		{10, 9, time.Minute, false},
		{10, 10, 10*time.Second - 1, false}, // the node's head jumped
		{30, 29, time.Minute, false},
		{30, 30, 10 * time.Second, true},
	} {
		c := newCached(t)
		c.n.cache.gap = x.gap
		c.constant()
		c.read(t, 7)
		c.after(x.blocks, x.after)
		if !c.ran(t, 7) {
			t.Fatal(x, "no second run")
		}
		if got := c.confirmed(t); got != x.confirms {
			t.Fatal(x, got)
		}
	}
}

// The gap is counted from the end of the first run.
func TestReadCacheGapFromTheEnd(t *testing.T) {
	for name, passes := range map[string]func(*cached){
		"blocks": func(c *cached) { c.blocks(1) },
		"time":   func(c *cached) { c.at.Add(int64(time.Second)) },
	} {
		c := newCached(t)
		c.constant()
		decide := c.h.decide
		c.h.decide = func(tx *api.Transaction) *api.TransactionFlowResult_ {
			if c.runs.Load() == 0 {
				passes(c)
			}
			return decide(tx)
		}
		c.read(t, 7)
		c.after(10, 10*time.Second)
		switch name {
		case "blocks":
			c.blocks(-1)
		case "time":
			c.at.Add(-int64(time.Second))
		}
		c.round(0)
		c.ran(t, 7)
		if c.confirmed(t) {
			t.Fatal(name, "confirmed")
		}
	}
}

// An equal run that comes too early is the latest the provisional answer is counted from; the gap is still counted
// from the first.
func TestReadCacheEarlyRun(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	c.after(5, 6*time.Second)
	if !c.ran(t, 7) {
		t.Fatal("no second run")
	}
	c.after(4, 4*time.Second) // within 5 blocks and 5 s of the second
	if c.ran(t, 7) {
		t.Fatal("the early run did not renew the answer")
	}
	c.after(1, time.Second)
	if !c.ran(t, 7) {
		t.Fatal("no third run")
	}
	if !c.confirmed(t) {
		t.Fatal("not confirmed from the first run")
	}
}

// A round behind the node is given a confirmed answer and not a provisional one, and its run is evidence like any.
func TestReadCacheBehindRounds(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.blocks(20)
	c.round(100)
	c.read(t, 7)
	c.at.Add(int64(time.Second))
	if !c.ran(t, 7) {
		t.Fatal("given a provisional answer")
	}
	c.after(10, 10*time.Second)
	c.read(t, 7)
	c.blocks(50)
	c.round(100)
	if c.ran(t, 7) {
		t.Fatal("not given the confirmed answer")
	}
}

// A confirmed answer is given for 60 s from the start of the last run that confirmed it, and a later equal run renews
// it.
func TestReadCacheConfirmedFor60s(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	c.after(10, 10*time.Second)
	decide := c.h.decide
	c.h.decide = func(tx *api.Transaction) *api.TransactionFlowResult_ {
		if c.runs.Load() == 1 {
			c.at.Add(int64(3 * time.Second)) // the confirming run takes its time
		}
		return decide(tx)
	}
	c.read(t, 7)
	c.after(1000, 57*time.Second-1)
	if c.ran(t, 7) {
		t.Fatal("not for 60 s")
	}
	c.after(0, 1)
	if !c.ran(t, 7) {
		t.Fatal("longer than 60 s from the start of the run")
	}
	c.after(1000, time.Minute-1)
	if c.ran(t, 7) {
		t.Fatal("not renewed")
	}
	c.after(0, 1)
	if !c.ran(t, 7) {
		t.Fatal("renewed by a hit")
	}
}

// A run that began before the one that confirmed last, and is noted after it, does not shorten the 60 s.
func TestReadCacheLateRunDoesNotShorten(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	key, err := readKey([32]byte{1}, contract, "getN", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.after(10, 10*time.Second)
	early := c.n.stamp()
	c.after(1, time.Second)
	c.read(t, 7) // confirms
	e := c.n.cache.byKey[key].Value.(*keptAnswer)
	confirmed := e.confirmed
	c.n.cache.put(contract, sha256.Sum256([]byte("one")), key, e.value, early, early, early.block, 0)
	if confirmed.IsZero() || !e.confirmed.Equal(confirmed) {
		t.Fatal(confirmed, e.confirmed)
	}
}

// A different answer takes the place of the kept one, confirmed or not: it is provisional, and the run is its first.
func TestReadCacheDifferentAnswer(t *testing.T) {
	c := newCached(t)
	answer := c.constant()
	c.read(t, 7)
	c.after(10, 10*time.Second)
	c.read(t, 7)
	answer.Store(8)
	c.after(10, time.Minute)
	c.read(t, 8)
	answer.Store(7)
	c.after(10, 10*time.Second)
	if !c.ran(t, 7) {
		t.Fatal("given")
	}
	c.after(5, 6*time.Second)
	if !c.ran(t, 7) {
		t.Fatal("confirmed against a run before the different one")
	}
}

// One wrong answer between two right ones: none confirms another.
func TestReadCacheOneWrongAnswerBetween(t *testing.T) {
	c := newCached(t)
	answer := c.constant()
	c.read(t, 7)
	for _, a := range []int64{8, 7} {
		answer.Store(a)
		c.after(10, 10*time.Second)
		c.read(t, a)
	}
	c.after(5, 6*time.Second)
	if !c.ran(t, 7) {
		t.Fatal("confirmed")
	}
}

// Two runs under way at once do not confirm each other, though the state was A at both their markers, both ran while
// it was B, and far more than the gap passed before the first ended and again before the second did.
func TestReadCacheOverlappingRuns(t *testing.T) {
	c := newCached(t)
	var running atomic.Int64
	release := make(chan struct{})
	c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ {
		if c.runs.Add(1) <= 2 {
			running.Add(1)
			<-release
		}
		return value(VLong(7)) // of B
	}
	done := make(chan struct{})
	for range 2 {
		go func() {
			defer func() { done <- struct{}{} }()
			v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN")
			if err != nil || v.GetVLong() != 7 {
				t.Error(v, err)
			}
		}()
	}
	for i := 0; running.Load() < 2; i++ {
		if i > 1000 {
			t.Fatal("the getters do not run at once", running.Load())
		}
		time.Sleep(time.Millisecond)
	}
	for range 2 {
		c.blocks(100)
		c.at.Add(int64(11 * time.Second)) // and within the 60 s of a confirmed answer
		release <- struct{}{}
		<-done
	}
	if c.confirmed(t) {
		t.Fatal("confirmed")
	}
}

// An equal run that began more than 2 minutes after the one before is a first run: what was answered hours ago
// confirms nothing now.
func TestReadCacheOldEvidence(t *testing.T) {
	for _, x := range []struct {
		after    time.Duration
		confirms bool
	}{{2 * time.Minute, true}, {2*time.Minute + 1, false}, {3 * time.Hour, false}} {
		c := newCached(t)
		c.constant()
		c.read(t, 7)
		c.after(100, x.after)
		c.read(t, 7)
		c.after(5, 6*time.Second)
		if got := !c.ran(t, 7); got != x.confirms {
			t.Fatal(x, got)
		}
		// the old run being left, the new one is confirmed as any first run is
		c.after(10, 10*time.Second)
		c.read(t, 7)
		if !c.confirmed(t) {
			t.Fatal(x, "not confirmed again")
		}
	}
}

// A key read again as its 60 s end stays confirmed, however long ago its first run was.
func TestReadCacheRegularlyReadStaysConfirmed(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	c.after(10, 10*time.Second)
	c.read(t, 7)
	for i := range 10 {
		c.after(60, time.Duration(60+i)*time.Second)
		if !c.ran(t, 7) {
			t.Fatal(i, "not expired")
		}
		c.after(30, 50*time.Second)
		if c.ran(t, 7) {
			t.Fatal(i, "provisional again")
		}
		c.at.Add(-int64(50 * time.Second)) // the next begins 60 to 70 s after the run
	}
}

// A confirmed answer is of its state: a changed one has the getter run.
func TestReadCacheConfirmedAndStateChange(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	c.after(10, 10*time.Second)
	c.read(t, 7)
	if c.ran(t, 7) {
		t.Fatal("not confirmed")
	}
	c.setState("two")
	if !c.ran(t, 7) {
		t.Fatal("given under another state")
	}
}

// A step back of the node spares no confirmed answer.
func TestReadCacheConfirmedAndNodeWentBack(t *testing.T) {
	c := newCached(t)
	c.constant()
	c.read(t, 7)
	c.after(10, 10*time.Second)
	c.read(t, 7)
	if c.ran(t, 7) {
		t.Fatal("not confirmed")
	}
	c.sync(t, 99)
	if !c.ran(t, 7) {
		t.Fatal("given after the node went back")
	}
}

// Two Syncs under way may answer out of order: that is no step back.
func TestReadCacheSyncOutOfOrder(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	answer := func(last int64) *api.SyncStateResult_ {
		return &api.SyncStateResult_{Status: ok(), LastBlock: last, CurrRound: last}
	}
	var calls atomic.Int64
	c.h.syncs = func() *api.SyncStateResult_ {
		if calls.Add(1) > 1 {
			return answer(101)
		}
		// the other begins after this one and answers before it
		if _, err := c.n.Sync(ctx); err != nil {
			t.Error(err)
		}
		return answer(100)
	}
	if _, err := c.n.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := c.n.cache.size(); n != 1 || c.n.latest.Load() != 101 {
		t.Fatal("dropped", n, c.n.latest.Load())
	}
	// one that begins after latest was raised and answers lower is a step back
	if _, err := c.n.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	c.h.syncs = func() *api.SyncStateResult_ { return answer(100) }
	if _, err := c.n.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := c.n.cache.size(); n != 0 {
		t.Fatal("kept", n)
	}
}

func TestReadCacheKeys(t *testing.T) {
	c := newCached(t)
	reads := []struct {
		source byte
		method string
		params []*general.Variant
	}{
		{1, "getN", nil},
		{2, "getN", nil},
		{1, "getM", nil},
		{1, "getN", []*general.Variant{VString("1")}},
		{1, "getN", []*general.Variant{VLong(1)}},
		{1, "getN", []*general.Variant{VInt(1)}},
		{1, "getN", []*general.Variant{VDecimal("1")}},
		{1, "getN", []*general.Variant{VString("")}},
		{1, "getN", []*general.Variant{VString("ab"), VString("c")}},
		{1, "getN", []*general.Variant{VString("a"), VString("bc")}},
		{1, "getN", []*general.Variant{VString("abc")}},
		{1, "getNa", []*general.Variant{VString("bc")}},
	}
	for round := range 2 {
		for i, r := range reads {
			v, err := c.n.Read(c.ctx(), [32]byte{r.source}, contract, r.method, r.params...)
			if err != nil || v.GetVLong() != int64(i+1) {
				t.Fatal(round, i, v, err)
			}
		}
	}
	if _, err := c.n.Read(c.ctx(), [32]byte{1}, [32]byte{8}, "getN"); err != nil || c.runs.Load() != int64(len(reads))+1 {
		t.Fatal("another contract", err, c.runs.Load())
	}
}

func TestReadCacheCopies(t *testing.T) {
	c := newCached(t)
	c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ {
		c.runs.Add(1)
		return value(&general.Variant{VArray: []*general.Variant{VString("kept")}})
	}
	for range 3 {
		v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN")
		if err != nil || len(v.VArray) != 1 || v.VArray[0].GetVString() != "kept" {
			t.Fatal(v, err)
		}
		*v.VArray[0].VString = "spoilt"
		v.VArray = append(v.VArray, VLong(1))
	}
	if c.runs.Load() != 1 {
		t.Fatal(c.runs.Load())
	}
}

func TestReadCacheBounds(t *testing.T) {
	t.Run("entries", func(t *testing.T) {
		c := newCached(t)
		for i := range readCacheEntries + 50 {
			c.read(t, int64(i+1), VLong(int64(i)))
		}
		if n, _ := c.n.cache.size(); n != readCacheEntries {
			t.Fatal(n)
		}
		c.read(t, readCacheEntries+50, VLong(readCacheEntries+49)) // the newest is kept
		c.read(t, readCacheEntries+51, VLong(0))                   // the oldest was evicted
	})
	big := func(c *cached, parts int) {
		c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ {
			c.runs.Add(1)
			list := make([]*general.Variant, parts)
			for i := range list {
				list[i] = VString(strings.Repeat("x", 200<<10))
			}
			return value(&general.Variant{VArray: list})
		}
	}
	get := func(t *testing.T, c *cached, i int) {
		t.Helper()
		if _, err := c.n.Read(c.ctx(), [32]byte{1}, contract, fmt.Sprint("get", i)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("bytes", func(t *testing.T) {
		c := newCached(t)
		big(c, 4)
		for i := range 30 {
			get(t, c, i)
		}
		n, b := c.n.cache.size()
		if b > readCacheBytes || b < readCacheBytes-(1<<20) || n >= 30 {
			t.Fatal(n, b)
		}
		get(t, c, 29)
		if c.runs.Load() != 30 {
			t.Fatal("the newest is not kept", c.runs.Load())
		}
	})
	t.Run("one answer too large", func(t *testing.T) {
		c := newCached(t)
		big(c, 6)
		get(t, c, 0)
		get(t, c, 0)
		if n, b := c.n.cache.size(); c.runs.Load() != 2 || n != 0 || b != 0 {
			t.Fatal(c.runs.Load(), n, b)
		}
	})
}

func TestReadCacheOffAndStrangers(t *testing.T) {
	c := newCached(t)
	off := dial(c.h)
	stranger := DialStranger(c.h.addr, 5*time.Second, nil)
	stranger.EnableReadCache(10)
	for i, n := range []*Node{off, stranger} {
		if n.CachesReads() {
			t.Fatal(i)
		}
		for range 2 {
			if _, err := n.Read(c.ctx(), [32]byte{1}, contract, "getN"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !c.n.CachesReads() || c.runs.Load() != 4 || c.h.countCalls("SmartContractGet") != 0 {
		t.Fatal(c.runs.Load(), c.h.countCalls("SmartContractGet"))
	}
}

func TestReadCacheConcurrent(t *testing.T) {
	c := newCached(t)
	// a getter answers the state it ran on
	var version atomic.Int64
	c.setState("0")
	c.h.decide = func(*api.Transaction) *api.TransactionFlowResult_ { return value(VLong(version.Load())) }
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range 40 {
				if i == 0 && k%4 == 0 {
					next := version.Load() + 1
					version.Store(next)
					c.setState(fmt.Sprint(next))
				}
				least := version.Load()
				if i == 1 && k%2 == 0 {
					c.blocks(4)
					c.at.Add(int64(3 * time.Second))
				}
				round := c.n.Round(ctx, 0)
				v, err := c.n.Read(round, [32]byte{1}, contract, "getN", VLong(int64(k%3)))
				if err != nil {
					t.Error(err)
					return
				}
				// between the two stores of a change the state may still be the one before
				if v.GetVLong() < least-1 {
					t.Error("stale", v.GetVLong(), least)
					return
				}
				*v.VLong = -1
			}
		}()
	}
	wg.Wait()
}
