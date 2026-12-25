//go:build faults && acceptance

// A relayer with years behind it: its database holds STORE_RECORDS records before it starts beside three others with
// none. How long the start takes, how long a cycle, how much memory and disk.
//
// A record is a certificate long delivered (45 % Mint, 45 % MintOrder, 10 % Burn) with its relay state; for each Burn
// there is also the claim, signed and paid. They are written through the store's own methods, many in one transaction.
package acceptance_test

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	bolt "go.etcd.io/bbolt"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
)

// batch lets fn write to st with a commit every some thousand writes instead of each.
func batch(st *store.Store, fn func()) error {
	v := reflect.ValueOf(st).Elem()
	db := *(**bolt.DB)(unsafe.Pointer(v.FieldByName("db").UnsafeAddr()))
	update := (*func(func(*bolt.Tx) error) error)(unsafe.Pointer(v.FieldByName("update").UnsafeAddr()))
	own := *update
	defer func() { *update = own }()
	tx, err := db.Begin(true)
	if err != nil {
		return err
	}
	n := 0
	*update = func(f func(*bolt.Tx) error) error {
		if err := f(tx); err != nil {
			return err
		}
		if n++; n%5_000 == 0 {
			if err := tx.Commit(); err != nil {
				return err
			}
			if tx, err = db.Begin(true); err != nil {
				return err
			}
		}
		return nil
	}
	fn()
	return tx.Commit()
}

// past fills st with n records of relayer i, made in the two years before the world's start.
func (c *cluster) past(st *store.Store, i, n int) {
	w := c.W
	const first = uint64(1) << 40 // above every id of the run
	signer := w.Identities[i].Signer
	at := func(k int) int64 { return w.NowMs() - int64(n-k)*(2*365*86_400_000/int64(n)) - 40*86_400_000 }
	must(c.t, batch(st, func() {
		for k := range n {
			id := first + uint64(k)
			var f cert.Fact
			var err error
			switch {
			case k%10 == 9:
				f, err = cert.NewBurn(id, 0, wallet(k%60_000), evmUser(byte(k)), 20*usdc, [32]byte{}, evmUser(0))
			case k%2 == 0:
				f, err = cert.NewMint(id, wallet(k%60_000), 20*usdc, price, [32]byte{31: byte(k), 30: byte(k >> 8)})
			default:
				f, err = cert.NewMintOrder(id-1, wallet(k%60_000), 19*usdc, 50_000, usdc, price)
			}
			must(c.t, err)
			hash := f.StructHash(w.Bridge())
			sig, err := signer.SignDigest(cert.Digest(w.ChainID(), f, w.Bridge(), w.VaultAddress()))
			must(c.t, err)
			rec := store.CertRecord{Type: f.Type, Key: f.Key(), Hash: hash, Sig: sig, AtMs: at(k), Fields: f.FieldsText(),
				Payload: f.Payload, Seq: 1}
			for _, t := range cert.Targets(f) {
				rec.Targets |= 1 << t
				must(c.t, st.SetRelayState(f.Type, f.Key(), t, store.RelayRec{State: store.RelayFinal, Answer: "applied",
					TxID: strconv.Itoa(k), FeeCS: 20_000, AtMs: at(k)}))
			}
			must(c.t, st.RecordFact(rec))
			if f.Type == cert.Burn {
				must(c.t, st.RecordWithdrawal(store.Signed{ID: id, ClaimHash: hash, Seq: 1, BlockHash: hash[:], Sig: sig, AtMs: at(k)}))
				must(c.t, st.SetClaimed(id))
			}
		}
	}))
}

func megabytes(path string) (mb, files int64) {
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if s, err := d.Info(); err == nil {
				mb += s.Size()
				files++
			}
		}
		return nil
	})
	return mb >> 20, files
}

func heapMB() uint64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	return m.HeapAlloc >> 20
}

func maxRSS() int64 {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return u.Maxrss >> 10
}

func TestLargeStore(t *testing.T) {
	n := int(envInt("STORE_RECORDS", 0))
	if n == 0 {
		t.Skip("a stress test: give STORE_RECORDS")
	}
	const old = 0
	filled := false
	var c *cluster
	o := options{Options: sim.Options{Relayers: 4}, wire: func(x *node, d *relayer.Deps) {
		if x.i == old && !filled {
			filled = true
			from := time.Now()
			x.c.past(d.Store, old, n)
			t.Logf("%d records written in %s", n, time.Since(from).Round(time.Second))
		}
	}}
	c = newCluster(t, o)
	x := c.N[old]
	recovered := func() bool { return !x.alarm(relayer.AlarmRestartUnchecked) }
	var dead []string
	// start runs cycles until the restart checks have passed, and says how long the longest cycle took.
	start := func(what string) {
		t.Helper()
		from := time.Now()
		x.start()
		opened := time.Since(from)
		var longest time.Duration
		for k := 1; ; k++ {
			at := time.Now()
			x.cycle()
			took := time.Since(at)
			longest = max(longest, took)
			t.Logf("%s: cycle %d took %s", what, k, took.Round(time.Millisecond))
			c.W.Advance(round)
			if recovered() {
				t.Logf("%s: opened in %s, the restart checks passed after %d cycles, %s; heap %d MB, peak RSS %d MB", what,
					opened.Round(time.Millisecond), k, time.Since(from).Round(time.Millisecond), heapMB(), maxRSS())
				return
			}
			if k == 3 {
				dead = append(dead, what)
				t.Errorf("%s: the restart checks do not pass in 3 cycles, %s: %s", what, time.Since(from).Round(time.Second),
					x.logs.tail(3))
				return
			}
		}
	}
	start("first start, no published files")
	db, _ := megabytes(filepath.Join(x.dir, "db"))
	pub, files := megabytes(filepath.Join(x.dir, "pub"))
	t.Logf("store %d MB, %d published files of %d MB", db, files, pub)

	// the same work at each relayer, with and without the past
	times := make([][]time.Duration, len(c.N))
	for k := range 60 {
		if k%4 == 0 {
			c.W.Deposit(user(byte(1+k)), 50*usdc, 0)
		}
		if k == 30 {
			if _, err := c.W.BurnForEvm(user(1), 10*usdc, evmUser(1)); err != nil && len(dead) == 0 {
				t.Error("no withdrawal:", err)
			}
		}
		for i, y := range c.N {
			at := time.Now()
			y.cycle()
			times[i] = append(times[i], time.Since(at))
		}
		c.W.Advance(round)
	}
	for i, d := range times {
		slices.Sort(d)
		t.Logf("relayer %d (past %v): cycle median %s, longest %s", i, i == old, d[len(d)/2].Round(time.Millisecond),
			d[len(d)-1].Round(time.Millisecond))
	}
	t.Logf("after 60 cycles: heap %d MB, %d goroutines, peak RSS %d MB, alarms %v", heapMB(), runtime.NumGoroutine(),
		maxRSS(), x.r.Alarms())
	seen := map[string]bool{}
	for _, l := range strings.Split(x.logs.String(), "\n") {
		if _, m, ok := strings.Cut(l, "level=ERROR "); ok && strings.Contains(m, "watchdog") && !seen[m[:min(len(m), 90)]] {
			seen[m[:min(len(m), 90)]] = true
			t.Logf("relayer %d: %.400s", old, m)
		}
	}
	// one transaction in flight at the stop, as there is with any traffic: the restart checks ask the contract about it
	inFlight := false
	list, err := x.st.CertsAfter(0, n+10_000)
	must(t, err)
	for _, r := range list {
		if id, err := strconv.ParseUint(r.Key, 10, 64); err != nil || id >= 1<<40 || r.Type != cert.MintOrder {
			continue
		}
		for _, on := range []cert.Target{cert.TargetToken} {
			rec, ok, err := x.st.RelayState(r.Type, r.Key, on)
			must(t, err)
			if ok {
				rec.State, inFlight = store.RelaySent, true
				must(t, x.st.SetRelayState(r.Type, r.Key, on, rec))
			}
		}
	}
	if !inFlight {
		t.Error("harness: no transaction was made to be in flight")
	}
	x.stop()
	start("second start, files published, a transaction in flight")
}
