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
	mark atomic.Int64 // of at: when the round of the reads began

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
	c.n.EnableReadCache()
	start := time.Unix(1_700_000_000, 0)
	c.n.cache.now = func() time.Time { return start.Add(time.Duration(c.at.Load())) }
	return c
}

// round begins a new round now.
func (c *cached) round() {
	c.at.Add(int64(time.Millisecond))
	c.mark.Store(c.at.Load())
}

// ctx is a context of the round, on the node's clock (Round stamps the real one).
func (c *cached) ctx() context.Context {
	return context.WithValue(ctx, roundKey{}, time.Unix(1_700_000_000, c.mark.Load()))
}

// read is a read of getN by the source 1 in the round, and must answer want.
func (c *cached) read(t *testing.T, want int64, params ...*general.Variant) {
	t.Helper()
	v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN", params...)
	if err != nil || v.GetVLong() != want {
		t.Fatalf("want %d, got %d %v", want, v.GetVLong(), err)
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

func TestReadCacheMarkerTimeout(t *testing.T) {
	c := newCached(t)
	c.n.timeout = 200 * time.Millisecond
	asked := c.hang(t, 1)
	v, err := c.n.Read(c.ctx(), [32]byte{1}, contract, "getN")
	if v != nil || !errors.Is(err, ErrUnreachable) || c.runs.Load() != 0 || asked.Load() != 1 {
		t.Fatal(v, err, c.runs.Load(), asked.Load())
	}
	// the next reads do not wait for the marker again
	c.read(t, 1)
	c.at.Store(int64(59 * time.Second))
	c.round()
	c.read(t, 2)
	if asked.Load() != 1 {
		t.Fatal(asked.Load())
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
	if took := time.Since(began); took < readCacheSecondMarker || took > readCacheSecondMarker+3*time.Second {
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
	for _, at := range []time.Duration{time.Second, 4 * time.Second, 5 * time.Second} {
		c.at.Store(int64(at))
		c.read(t, 1)
	}
	c.at.Store(int64(5*time.Second + 1))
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

func TestReadCacheRounds(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	c.read(t, 1) // of the same round
	old := c.ctx()
	c.round()
	c.read(t, 2) // of a round before
	c.read(t, 2)
	// what ran after a round began is of it, whoever asked for it
	if v, err := c.n.Read(old, [32]byte{1}, contract, "getN"); err != nil || v.GetVLong() != 2 {
		t.Fatal(v, err)
	}
}

// A state that goes from one to another and back while a getter runs (a removed block) leaves the marker as it was:
// what that getter answered is of its round only.
func TestReadCacheStateBackDuringTheGetter(t *testing.T) {
	c := newCached(t)
	c.h.onFlow = func(n int) {
		if n == 1 {
			c.setState("two")
			c.setState("one")
		}
	}
	c.read(t, 1)
	c.round()
	c.read(t, 2)
}

func TestReadCacheUnmarked(t *testing.T) {
	c := newCached(t)
	c.read(t, 1)
	asked := c.h.countCalls("SmartContractGet")
	for want := int64(2); want < 4; want++ {
		v, err := c.n.Read(ctx, [32]byte{1}, contract, "getN")
		if err != nil || v.GetVLong() != want {
			t.Fatal(want, v, err)
		}
	}
	if c.h.countCalls("SmartContractGet") != asked {
		t.Fatal("asked the state", c.h.countCalls("SmartContractGet"))
	}
	c.read(t, 1) // and what they were answered is not kept
}

func TestRoundMarks(t *testing.T) {
	if _, ok := RoundOf(ctx); ok {
		t.Fatal("marked")
	}
	before := time.Now()
	first := Round(ctx)
	a, ok := RoundOf(first)
	if !ok || a.Before(before) {
		t.Fatal(a, ok)
	}
	time.Sleep(time.Millisecond)
	if b, _ := RoundOf(Round(first)); !b.After(a) {
		t.Fatal(a, b)
	}
}

func TestReadCacheMissCauses(t *testing.T) {
	c := newCached(t)
	state := sha256.Sum256([]byte("one"))
	key, err := readKey([32]byte{1}, contract, "getN", nil)
	if err != nil {
		t.Fatal(err)
	}
	why := func(want string) {
		t.Helper()
		mark, _ := RoundOf(c.ctx())
		if _, got := c.n.cache.get(contract, state, key, mark); got != want {
			t.Fatal(want, got)
		}
	}
	why("miss new")
	c.read(t, 1)
	why("hit")
	c.round()
	why("miss round")
	c.read(t, 2)
	c.at.Add(int64(6 * time.Second))
	why("miss age")
	why("miss new")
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
	stranger.EnableReadCache()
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
				round := context.WithValue(ctx, roundKey{}, c.n.cache.now())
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
