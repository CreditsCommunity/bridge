//go:build faults && acceptance

// The stress tests of the relayer on the simulated chains: everything that can go wrong around a relayer, chosen by a
// seed. A run prints its seed; CHAOS_SEED=<n> repeats it, CHAOS_SEEDS=<n> runs that many from the first, CHAOS_ROUNDS
// and CHAOS_N change its length and the number of relayers, CHAOS_STORM the chance of a new fault around each relayer in
// a round (percent, default 20) and CHAOS_LIARS how many relayers are dishonest throughout.
//
// The faults: the process ends at a write of the store (before or after the commit) or at a transaction (before it is
// sent or after it landed); reads of the node, the vault, the peers and the Polygon sources fail; one source lies; the
// node is behind; blocks are replaced on both chains; transactions are lost, late or applied twice; clocks are off;
// the whole network stands still for hours; a database is lost.
package acceptance_test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/big"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	bolt "go.etcd.io/bbolt"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/clock"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/evm"
	"github.com/CreditsCommunity/bridge/relayer/internal/relayer"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/store"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

func envInt(name string, def int64) int64 {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		panic(name + ": " + err.Error())
	}
	return n
}

// ---- one process ---------------------------------------------------------------------------------

var errDead = errors.New("chaos: the process is dead")

// vaultAll is everything a relayer asks of the vault's reader.
type vaultAll interface {
	evm.VaultReader
	evm.VaultMembers
	PauseNonceLatest(ctx context.Context, signer common.Address) (uint64, error)
	PausedLatest(ctx context.Context) (bool, bool, error)
}

// process is one life of a relayer: what it calls answers until it dies, in the weather of its relayer.
type process struct {
	// count, when set, is told every call before it is answered (the counting of reads)
	count func(class, name string)
	x     *node
	seed  uint64
	w     *weather
	dead  atomic.Bool

	mu     sync.Mutex
	counts map[string]uint64
	// the write of the store and the transaction at which it dies, 0 none; the odd half of each dies after it
	writes, sends, killWrite, killSend int
	killAfter                          bool
	diedAt                             string
}

// weather is what is wrong around one relayer now.
type weather struct {
	rate map[string]float64 // of failing answers, by class
	lie  [2]string          // of a Polygon source
	fate map[sim.FateKind]float64
	skew time.Duration
}

func hash64(parts ...any) uint64 {
	h := fnv.New64a()
	fmt.Fprintln(h, parts...)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], h.Sum64())
	h.Write(b[:])
	x := h.Sum64()
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return x
}

func (p *process) die(at string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dead.Load() {
		p.diedAt = at
		p.dead.Store(true)
	}
}

// chance is a throw that depends on the seed, the process and how often it was asked, not on the order of goroutines.
func (p *process) chance(what string) float64 {
	p.mu.Lock()
	p.counts[what]++
	n := p.counts[what]
	p.mu.Unlock()
	return float64(hash64(p.seed, what, n)>>11) / (1 << 53)
}

// call says whether a call of the process is answered.
func (p *process) call(class, name, key string) error {
	if p.count != nil {
		p.count(class, name)
	}
	if p.dead.Load() {
		return errDead
	}
	if r := p.w.rate[class]; r > 0 && p.chance(class+" "+name+" "+key) < r {
		return fmt.Errorf("chaos: %s does not answer", class)
	}
	return nil
}

// fateOf is what becomes of a transaction on Credits.
func (p *process) fateOf(method string) sim.Fate {
	if p.dead.Load() {
		return sim.Fate{Kind: sim.Lose}
	}
	p.sends++
	if p.sends == p.killSend {
		p.die("send " + method + map[bool]string{false: " before", true: " after"}[p.killAfter])
		if p.killAfter {
			return sim.Fate{Kind: sim.LandUnknown}
		}
		return sim.Fate{Kind: sim.Lose}
	}
	v := p.chance("fate")
	for _, k := range []sim.FateKind{sim.LandUnknown, sim.Lose, sim.Late, sim.LandTwice, sim.RefuseUnsent} {
		if v -= p.w.fate[k]; v < 0 {
			return sim.Fate{Kind: k, After: time.Duration(p.chance("late")*300) * time.Second}
		}
	}
	return sim.Fate{}
}

// hook has every write of the store pass the process: the field is the one the store's own tests replace.
func (p *process) hook(st *store.Store) {
	f := reflect.ValueOf(st).Elem().FieldByName("update")
	update := (*func(func(*bolt.Tx) error) error)(unsafe.Pointer(f.UnsafeAddr()))
	inner := *update
	*update = func(fn func(*bolt.Tx) error) error {
		if p.dead.Load() {
			return errDead
		}
		p.writes++
		kill := p.writes == p.killWrite
		if kill && !p.killAfter {
			p.die("write before")
			return errDead
		}
		err := inner(fn)
		if errors.Is(err, store.ErrConflict) {
			p.x.c.t.Logf("relayer %d: refused by its store: %v", p.x.i, err)
		}
		if kill {
			p.die("write after")
			return errDead
		}
		return err
	}
}

// lying is a Polygon source that answers wrongly on its own: no lie is shared by the two sources of a relayer.
type lying struct {
	evm.Source
	p *process
	i int
}

func (s lying) FinalizedHeader(ctx context.Context) (*types.Header, error) {
	h, err := s.Source.FinalizedHeader(ctx)
	if err != nil {
		return nil, err
	}
	switch s.p.w.lie[s.i] {
	case "stale": // half an hour behind
		return s.Source.HeaderByNumber(ctx, new(big.Int).Sub(h.Number, big.NewInt(900)))
	case "ahead": // says that a block is final that is not
		return s.Source.HeaderByNumber(ctx, new(big.Int).Add(h.Number, big.NewInt(3)))
	}
	return s.header(h), nil
}

func (s lying) header(h *types.Header) *types.Header {
	if s.p.w.lie[s.i] == "fork" {
		h = types.CopyHeader(h)
		h.Extra = append(h.Extra, 0xbe)
	}
	return h
}

func (s lying) HeaderByNumber(ctx context.Context, n *big.Int) (*types.Header, error) {
	h, err := s.Source.HeaderByNumber(ctx, n)
	if err != nil {
		return nil, err
	}
	return s.header(h), nil
}

func (s lying) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	logs, err := s.Source.FilterLogs(ctx, q)
	if err != nil {
		return nil, err
	}
	switch s.p.w.lie[s.i] {
	case "gap":
		return nil, nil
	case "lastgap":
		return logs[:max(0, len(logs)-1)], nil
	case "forged":
		for i := range logs {
			if n := len(logs[i].Data); n > 0 {
				logs[i].Data[n-1] ^= 1
			}
		}
	case "double":
		return append(logs, logs...), nil
	}
	return logs, nil
}

// flakySubmitter sends to the vault as the weather and the process allow.
type flakySubmitter struct {
	evm.Submitter
	p *process
	h *chaos
}

func (s flakySubmitter) Submit(ctx context.Context, u evm.SignedUpdate) (common.Hash, error) {
	if s.h.holds(u.Kind) {
		err := errors.New("chaos: the update is held back")
		s.h.sent(s.p.x.i, u.Kind, err)
		return common.Hash{}, err
	}
	if err := s.p.call("submitter", "Submit", u.Kind); err != nil {
		s.h.sent(s.p.x.i, u.Kind, err)
		return common.Hash{}, err
	}
	h, err := s.Submitter.Submit(ctx, u)
	s.h.sent(s.p.x.i, u.Kind, err)
	if err == nil && s.p.w.rate["submitter"] > 0 && s.p.chance("submit unknown") < 0.3 {
		return h, &evm.SendUnknownError{Hash: h, Hashes: []common.Hash{h}}
	}
	return h, err
}

func (s flakySubmitter) Balance(ctx context.Context) (*big.Int, error) {
	if err := s.p.call("submitter", "Balance", ""); err != nil {
		return nil, err
	}
	return s.Submitter.Balance(ctx)
}

type skewed struct {
	clock.Clock
	w *weather
}

func (s skewed) Now() time.Time { return s.Clock.Now().Add(s.w.skew) }

// ---- the run -------------------------------------------------------------------------------------

type burnt struct {
	id     uint64
	to     common.Address
	amount units.CsUSDC
}

type chaos struct {
	quiet bool // rounds with no new fault and no user
	*cluster
	seed    int64
	rng     *rand.Rand
	calm    bool    // no new fault
	storm   float64 // the chance of a new fault around a relayer, each round
	procs   []*process
	weather []*weather
	// until is the round at which a relayer's trouble of a class ends; back that at which a stopped one starts.
	until []map[string]int
	back  []int
	lost  []bool // its store was taken once
	lives []int
	round int

	deposits []uint64
	burns    []burnt
	users    [][32]byte
	paid     map[uint64]bool

	// signed is every (type, key) → fact hash each signing key has recorded, over all its lives and lost stores.
	signed  map[string][32]byte
	facts   map[string]map[[32]byte][]int
	cursor  []uint64
	claims  map[string][32]byte
	events  map[string]int
	refusal map[string]int
	broken  []string
	liars   map[int]bool // relayers a scenario has slashed on purpose
	trace   uint64

	// the queue payments (chaos_queue_test.go); drains: the run ends by paying the queue
	drains bool
	qmu    sync.Mutex
	late   []lateQueue
	unsent map[int]waitingSend
	// holding is the round until which updates of heldKind are not taken
	holding int
	// proposed is the round in which that update was passed, and beside whether the queue was still open some rounds later
	proposed int
	beside   bool
}

func newChaos(t *testing.T, seed int64, o options) *chaos {
	t.Helper()
	t.Logf("CHAOS_SEED=%d relayers=%d", seed, o.Relayers)
	n := o.Relayers
	if o.runSpares {
		n += o.Spares
	}
	h := &chaos{storm: 0.2, seed: seed, rng: rand.New(rand.NewSource(seed)), procs: make([]*process, n), back: make([]int, n), lost: make([]bool, n),
		lives: make([]int, n), cursor: make([]uint64, n), signed: map[string][32]byte{},
		facts: map[string]map[[32]byte][]int{}, claims: map[string][32]byte{}, events: map[string]int{},
		refusal: map[string]int{}, paid: map[uint64]bool{}, liars: map[int]bool{}, unsent: map[int]waitingSend{}}
	for range n {
		h.weather = append(h.weather, &weather{rate: map[string]float64{}, fate: map[sim.FateKind]float64{}})
		h.until = append(h.until, map[string]int{})
	}
	o.wire = h.wire
	h.cluster = newCluster(t, o)
	h.W.SetFate(func(i int, method string) sim.Fate { return h.procs[i].fateOf(method) })
	return h
}

func (h *chaos) event(name string) { h.events[name]++ }

// wire puts the process and its weather between a relayer and all it talks to.
func (h *chaos) wire(x *node, d *relayer.Deps) {
	w := h.weather[x.i]
	h.lives[x.i]++
	p := &process{x: x, w: w, seed: hash64(h.seed, x.i, h.lives[x.i]), counts: map[string]uint64{}}
	h.procs[x.i] = p
	p.hook(d.Store)
	world := x.c.W
	d.Ten = flakyTen(d.Ten, p)
	d.Chain = flakyChain{world.ChainOf(x.i), p, "chain"}
	var sources []evm.Source
	for i := range 2 {
		sources = append(sources, flakySource{lying{world.Source(i), p, i}, p, "polygon" + strconv.Itoa(i)})
	}
	polygon, err := evm.NewMulti(sources)
	must(x.c.t, err)
	d.Polygon = polygon
	d.Vault = flakyVault{d.Vault.(vaultAll), p, "vault"}
	d.Submitter = flakySubmitter{d.Submitter, p, h}
	d.Peers, d.Own = flakyPeers{d.Peers, p, "peers"}, flakyPeers{d.Own, p, "peers"}
	d.Clock = skewed{d.Clock, w}
}

// fail notes a broken invariant; the run goes on, so that one seed shows all it breaks.
func (h *chaos) fail(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if !slices.Contains(h.broken, s) {
		h.broken = append(h.broken, s)
		h.t.Errorf("seed %d round %d: %s", h.seed, h.round, s)
	}
}

// lifespan is a number of writes or sends after which a process dies, from the first few to some thousands.
func (h *chaos) lifespan(most float64) int { return int(math.Exp(h.rng.Float64()*math.Log(most))) + 1 }

var sourceLies = []string{"stale", "ahead", "fork", "gap", "lastgap", "forged", "double"}

// trouble starts new faults and ends those whose time is over.
func (h *chaos) trouble() {
	r := h.rng
	for i, x := range h.N {
		w := h.weather[i]
		ended := func(k string) bool { return h.calm || h.round >= h.until[i][k] }
		for _, k := range []string{"ten", "chain", "vault", "peers", "submitter", "polygon0", "polygon1"} {
			if w.rate[k] > 0 && ended(k) {
				w.rate[k] = 0
			}
		}
		for s := range w.lie {
			if w.lie[s] != "" && ended("lie") {
				w.lie[s] = ""
			}
		}
		if len(w.fate) > 0 && ended("fate") {
			clear(w.fate)
		}
		if w.skew != 0 && ended("skew") {
			w.skew = 0
		}
		if h.until[i]["lag"] > 0 && ended("lag") {
			h.W.UnlagNode(i)
			h.until[i]["lag"] = 0
		}
		if !x.up && (h.calm || h.round >= h.back[i]) {
			x.start()
		}
		if h.calm || !x.up || r.Float64() > h.storm {
			continue
		}
		lasts := func(k string, most int) { h.until[i][k] = h.round + 1 + r.Intn(most) }
		switch n := r.Intn(12); n {
		case 0, 1, 2:
			k := []string{"ten", "chain", "vault", "peers", "submitter"}[r.Intn(5)]
			w.rate[k] = []float64{0.01, 0.05, 0.3, 1}[r.Intn(4)]
			lasts(k, 15)
			h.event("flaky " + k)
		case 3:
			k := "polygon" + strconv.Itoa(r.Intn(2))
			w.rate[k] = []float64{0.05, 0.3, 1}[r.Intn(3)]
			lasts(k, 20)
			h.event("silent source")
		case 4, 5:
			w.lie = [2]string{}
			w.lie[r.Intn(2)] = sourceLies[r.Intn(len(sourceLies))]
			lasts("lie", 20)
			h.event("lying source")
		case 6:
			h.W.LagNode(i, r.Intn(2) == 0)
			lasts("lag", 5)
			h.event("node lag")
		case 7, 8:
			for _, k := range []sim.FateKind{sim.LandUnknown, sim.Lose, sim.Late, sim.LandTwice, sim.RefuseUnsent} {
				w.fate[k] = r.Float64() * 0.18
			}
			lasts("fate", 20)
			h.event("transactions")
		case 9, 10:
			p := h.procs[i]
			p.killAfter = r.Intn(2) == 0
			if r.Intn(3) == 0 {
				p.killSend = p.sends + h.lifespan(30)
			} else {
				p.killWrite = p.writes + h.lifespan(1000)
			}
			h.event("kill armed")
		case 11:
			if r.Intn(2) == 0 {
				w.skew = time.Duration(r.Intn(7200)-3600) * time.Second
				lasts("skew", 10)
				h.event("clock skew")
			} else {
				x.stop()
				h.back[i] = h.round + r.Intn(12)
				h.event("stopped")
			}
		}
	}
	if h.calm {
		return
	}
	if r.Float64() < h.storm/2 {
		must(h.t, h.W.PolygonReorg(1+uint64(r.Intn(3))))
		h.event("polygon reorg")
	}
	if r.Float64() < h.storm/10 {
		head, err := h.W.Chain().Sync(ctx)
		must(h.t, err)
		h.W.ReplaceCreditsBlock(head.LastBlock - int64(r.Intn(30)))
		h.event("credits block replaced")
	}
	if r.Float64() < h.storm/20 {
		h.W.Advance(time.Duration(5+r.Intn(300)) * time.Minute)
		h.event("network stood still")
	}
	if i := r.Intn(len(h.N)); r.Float64() < h.storm/20 {
		if files := r.Intn(2) == 0; h.mayLose(i) {
			h.lose(i, files)
		}
	}
}

// mayLose says that no relayer but i is still blind after losing its store. These chains have no replayer: once the
// contracts keep the old records no more, a lost store is never rebuilt, and with three such members of six no fact
// has its signatures (life run 52156627883). A real relayer replays them: the suite recovery.
func (h *chaos) mayLose(i int) bool {
	for j, x := range h.N {
		if j != i && (x.alarm(archive.AlarmArchiveGap) || h.lost[j] && !(x.up && x.r.Verdict())) {
			return false
		}
	}
	return true
}

// lose takes the database of relayer i, with or without the files it published.
func (h *chaos) lose(i int, files bool) {
	x := h.N[i]
	x.stop()
	must(h.t, os.RemoveAll(filepath.Join(x.dir, "db")))
	if files {
		must(h.t, os.RemoveAll(filepath.Join(x.dir, "pub")))
	}
	h.cursor[i] = 0
	h.lost[i] = true
	h.back[i] = h.round + h.rng.Intn(5)
	h.event("store lost")
}

// act is what the users do in a round.
func (h *chaos) act() {
	r := h.rng
	note := func(err error) bool {
		if err != nil {
			h.refusal[strings.SplitN(h.W.LastRefusal(), ":", 2)[0]]++
		}
		return err == nil
	}
	if r.Float64() < 0.35 {
		u := user(byte(100 + r.Intn(60)))
		amount := units.CsUSDC(5+r.Intn(60)) * usdc
		if id, err := h.W.TryDeposit(u, amount, units.Price(r.Intn(2)*price)); err == nil {
			h.deposits = append(h.deposits, id)
			if !slices.Contains(h.users, u) {
				h.users = append(h.users, u)
			}
		} else {
			h.refusal["deposit"]++
		}
	}
	if len(h.users) == 0 {
		return
	}
	u := h.users[r.Intn(len(h.users))]
	switch have := h.balance(u); {
	case r.Float64() < 0.3 && have > 2*usdc:
		amount := 2*usdc + units.CsUSDC(r.Int63n(int64(have-2*usdc)+1))
		to := evmUser(byte(1 + r.Intn(200)))
		if id, err := h.W.BurnForEvm(u, amount, to); note(err) {
			h.burns = append(h.burns, burnt{id, to, amount})
		}
	case r.Float64() < 0.25 && have > 2*usdc:
		_, err := h.W.ToExchange(u, usdc+units.CsUSDC(r.Int63n(int64(have-usdc))), price)
		note(err)
	case r.Float64() < 0.2:
		maker := user(byte(200 + r.Intn(20)))
		h.W.SetBalance(maker, 2_000*cs)
		_, err := h.W.Ask(maker, units.CS(10+r.Intn(500))*cs, price)
		note(err)
	}
	h.payOne()
}

// payOne has the owner of an unpaid withdrawal claim it with what the relayers publish.
func (h *chaos) payOne() {
	for _, b := range h.burns {
		if h.paid[b.id] || h.W.Paid(b.id) {
			h.paid[b.id] = true
			continue
		}
		if len(h.claimFiles(b.id)) > 0 {
			// a queued claim waits for its day: the user behind it does not
			if err := h.pay(b.id); err != nil && strings.Contains(err.Error(), "AlreadyClaimed") {
				continue
			}
		}
		if h.calm && !h.W.Paid(b.id) {
			continue
		}
		return
	}
}

// step is one round of the storm.
func (h *chaos) step() {
	h.round++
	if !h.quiet {
		h.trouble()
		h.act()
	}
	h.mineLate()
	for i, x := range h.N {
		if !x.up {
			continue
		}
		p := h.procs[i]
		err := x.r.Cycle(ctx)
		if p.dead.Load() {
			h.event("died at " + p.diedAt)
			h.look(i)
			x.stop()
			h.back[i] = h.round + h.rng.Intn(4)
			if h.rng.Intn(6) == 0 {
				h.back[i] += h.rng.Intn(30)
			}
			continue
		}
		if err != nil {
			h.fail("relayer %d: the cycle ended the process: %v", i, err)
		}
		h.look(i)
	}
	h.money()
	h.W.Advance(time.Duration(20+h.rng.Intn(60)) * time.Second)
	h.mark()
}

// mark takes the state of the run into its trace: two runs of a seed have the same.
func (h *chaos) mark() {
	h.trace = hash64(h.trace, h.W.NowMs(), len(h.deposits), len(h.burns), h.fees())
	if h.round%25 == 0 {
		h.t.Logf("round %d trace %016x", h.round, h.trace)
	}
}

func (h *chaos) fees() (sum units.CS) {
	for i := range h.N {
		sum += h.W.RelayFees(i)
	}
	return sum
}

// look holds what relayer i has signed against all it ever signed, and its claims against the users' burns.
func (h *chaos) look(i int) {
	if h.liars[i] {
		return
	}
	x := h.N[i]
	if x.alarm(relayer.AlarmStepPanic) {
		h.fail("relayer %d: a step panicked: %s", i, x.logs.tail(3))
	}
	st := x.st
	for {
		list, err := st.CertsAfter(h.cursor[i], 200)
		if err != nil {
			return // a store that failed at the death: read at the next start
		}
		for _, c := range list {
			h.cursor[i] = c.Seq
			h.note(i, c.Type, c.Key, c.Hash)
		}
		if len(list) < 200 {
			break
		}
	}
	unpaid, err := st.Unpaid()
	if err != nil {
		return
	}
	for _, id := range unpaid {
		s, ok, err := st.SignedWithdrawal(id)
		if err != nil || !ok {
			continue
		}
		h.claim(i, s)
	}
}

func (h *chaos) note(i int, t cert.Type, key string, hash [32]byte) {
	fact := t.Name() + " " + key
	own := ownFact(h.N[i].signer(), fact)
	if old, ok := h.signed[own]; ok && old != hash {
		h.fail("relayer %d signed a second fact for %s", i, fact)
	}
	h.signed[own] = hash
	m := h.facts[fact]
	if m == nil {
		m = map[[32]byte][]int{}
		h.facts[fact] = m
	}
	if !slices.Contains(m[hash], i) {
		m[hash] = append(m[hash], i)
	}
}

func ownFact(a common.Address, fact string) string { return a.Hex() + " " + fact }

// claim checks a signed claim against the burn a user made.
func (h *chaos) claim(i int, s store.Signed) {
	k := h.N[i].signer().Hex() + " " + strconv.FormatUint(s.ID, 10)
	if old, ok := h.claims[k]; ok {
		if old != s.ClaimHash {
			h.fail("relayer %d signed two claims for withdrawal %d", i, s.ID)
		}
		return
	}
	h.claims[k] = s.ClaimHash
	for _, b := range h.burns {
		if b.id != s.ID {
			continue
		}
		rec, ok := h.W.Record(s.ID)
		if !ok {
			h.fail("relayer %d signed the claim of withdrawal %d before Custody recorded it", i, s.ID)
			return
		}
		want := eip712.Claim{WithdrawalID: s.ID, To: b.to, Amount: big.NewInt(int64(rec.Amount))}
		if eip712.HashStruct(want) != s.ClaimHash || rec.Amount > b.amount {
			h.fail("relayer %d signed a false claim for withdrawal %d", i, s.ID)
		}
		return
	}
	h.fail("relayer %d signed a claim for withdrawal %d that nobody made", i, s.ID)
}

// money holds the csUSDC there is against the USDC of the vault's users.
func (h *chaos) money() {
	f, err := h.W.Source(0).FinalizedHeader(ctx)
	must(h.t, err)
	v, err := h.W.VaultReader().Values(ctx, f.Number.Uint64())
	must(h.t, err)
	a, err := h.W.Token(0).Accounts(ctx)
	must(h.t, err)
	if a.Supply > v.UserUsdc {
		h.fail("more csUSDC (%s) than USDC (%s)", a.Supply, v.UserUsdc)
	}
	if h.stopped() {
		h.event("rounds paused")
	}
}

// served says what is still owed to the users.
func (h *chaos) served() (missing []string) {
	for _, id := range h.deposits {
		if !h.W.Credited(id) {
			missing = append(missing, "deposit "+strconv.FormatUint(id, 10))
		}
	}
	for _, b := range h.burns {
		// a queued claim waits for the daily window: drain has its own check
		if !h.W.Paid(b.id) && !(h.drains && h.queued(b.id)) {
			missing = append(missing, "withdrawal "+strconv.FormatUint(b.id, 10))
		}
	}
	return missing
}

// settle ends every fault and gives the bridge rounds to serve everyone.
func (h *chaos) settle(rounds int) {
	h.calm = true
	storm := h.round
	for len(h.served()) > 0 || h.round-storm < 20 || h.stopped() {
		if h.round-storm > rounds {
			break
		}
		h.step()
		if h.stopped() && h.round-storm > 10 && h.round%3 == 0 {
			h.unpause(false)
		}
	}
	h.t.Logf("settled %d rounds after the storm", h.round-storm)
	if m := h.served(); len(m) > 0 {
		h.dump()
		h.fail("%d not served %d rounds after the last fault: %v", len(m), h.round-storm, m[:min(len(m), 10)])
	}
	if h.stopped() {
		h.dump()
		h.fail("the pause does not end: %+v, vault %v", h.W.PauseState(), h.vaultStopped())
	}
}

// vaultStopped says that the vault is paused, in its latest block.
func (h *chaos) vaultStopped() bool {
	paused, _, err := h.W.VaultReader().(vaultAll).PausedLatest(ctx)
	must(h.t, err)
	return paused
}

func (h *chaos) stopped() bool { return h.paused() || h.vaultStopped() }

// unpause is every operator approving the end of a pause its own relayer no longer sees a reason for.
func (h *chaos) unpause(unfounded bool) {
	for i, x := range h.N {
		if x.up && x.r.Verdict() {
			s := h.operator(x)
			p, err := s.Prepare(ctx, control.Op{Kind: "unpause", Contract: "all", Unfounded: unfounded})
			if err == nil {
				var sig []byte
				if len(p.TypedData) > 0 {
					sig, err = signTyped(h.W.Identities[i].Wallet, p.TypedData)
					must(h.t, err)
				}
				_, err = s.Execute(ctx, p.ID, sig)
			}
			if err != nil {
				h.t.Logf("relayer %d: unpause: %v", i, err)
			}
		}
	}
}

// finish checks what must hold at the end of a run and reports it.
func (h *chaos) finish() {
	h.checkQueue()
	credited := map[string]int{}
	for _, r := range h.W.Relays(cert.MintOrder) {
		if r.Outcome == "applied" {
			credited[r.Key]++
		}
	}
	for k, n := range credited {
		if n != 1 {
			h.fail("mint order %s applied %d times", k, n)
		}
	}
	if len(credited) != len(h.deposits) && len(h.served()) == 0 {
		h.fail("%d deposits, %d orders applied", len(h.deposits), len(credited))
	}
	for i := range h.N {
		if h.W.Slashed(h.N[i].wallet()) && !h.liars[i] {
			h.fail("honest relayer %d was slashed", i)
		}
	}
	a, err := h.W.Token(0).Accounts(ctx)
	must(h.t, err)
	if held := units.CsUSDC(h.userUsdc()); len(h.served()) == 0 && held != a.Supply {
		h.fail("the vault holds %s for %s csUSDC", held, a.Supply)
	}
	var twice []string
	for fact, m := range h.facts {
		if len(m) > 1 {
			twice = append(twice, fmt.Sprintf("%s: %d facts %v", fact, len(m), groups(m)))
		}
	}
	sort.Strings(twice)
	for _, s := range twice {
		h.t.Log("honest relayers disagree:", s)
	}
	h.t.Logf("seed %d: %d rounds, %d deposits, %d withdrawals, %d facts signed, trace %016x", h.seed, h.round,
		len(h.deposits), len(h.burns), len(h.signed), h.trace)
	h.t.Log("faults:", counts(h.events))
	h.t.Log("users refused:", counts(h.refusal))
	alarms := map[string]int{}
	for _, x := range h.N {
		if x.up {
			for _, a := range x.r.Alarms() {
				alarms[a]++
			}
		}
	}
	h.t.Log("alarms at the end:", counts(alarms))
	refused := map[string]int{}
	for ty := range cert.TypeStrings {
		for _, r := range h.W.Relays(cert.Type(ty)) {
			if r.Outcome != "applied" {
				refused[cert.Type(ty).Name()+" "+r.Outcome]++
			}
		}
	}
	h.t.Log("relays not applied:", counts(refused))
	// the lines of what a relayer should never find of its own
	for i, x := range h.N {
		for _, l := range strings.Split(x.logs.String(), "\n") {
			if !h.liars[i] && (strings.Contains(l, "cert-conflict") && !strings.Contains(l, "posted, and not stored") ||
				strings.Contains(l, "step-panic") || strings.Contains(l, "relay-refused")) {
				h.t.Logf("relayer %d: %.500s", i, l)
			}
		}
	}
}

// groups are the relayers of each version of a fact.
func groups(m map[[32]byte][]int) (out [][]int) {
	for _, who := range m {
		out = append(out, who)
	}
	slices.SortFunc(out, slices.Compare[[]int])
	return out
}

func counts(m map[string]int) string {
	var out []string
	for k, n := range m {
		out = append(out, fmt.Sprintf("%s=%d", k, n))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// dishonest are the faults a relayer may have throughout a run: fewer than T of them sign the same.
var dishonest = []string{"wrong-mint", "withhold=all", "withhold=Mint,Burn,MintOrder", "no-https", "divergent-digest",
	"spurious-pause", "false-cert=Burn", "false-cert=ExchangeCredit", "false-cert=ExchangeDebits", "false-cert=BandDay",
	"false-cert=Mint", "false-claim", "drop-copy=Token"}

// TestChaos is the storm, then the calm in which everyone must be served.
func TestChaos(t *testing.T) {
	if os.Getenv("CHAOS_SEED") == "" && os.Getenv("CHAOS_SEEDS") == "" {
		t.Skip("a stress test: give CHAOS_SEED or CHAOS_SEEDS")
	}
	n, rounds := int(envInt("CHAOS_N", 7)), int(envInt("CHAOS_ROUNDS", 120))
	first, seeds := envInt("CHAOS_SEED", 1), envInt("CHAOS_SEEDS", 1)
	for seed := first; seed < first+seeds; seed++ {
		t.Run(strconv.FormatInt(seed, 10), func(t *testing.T) {
			t.Parallel()
			// a low daily cap, so that claims are queued and the relayers pay them
			o := options{Options: sim.Options{Relayers: n, DailyCap: units.CsUSDC(envInt("CHAOS_DAILY_CAP", 100)) * usdc},
				noPrime: true, faults: map[int]string{}}
			r := rand.New(rand.NewSource(seed + 1<<40))
			for i := range int(envInt("CHAOS_LIARS", 0)) {
				o.faults[n-1-i] = dishonest[r.Intn(len(dishonest))]
			}
			h := newChaos(t, seed, o)
			t.Log("dishonest:", o.faults)
			h.storm = float64(envInt("CHAOS_STORM", 20)) / 100
			for i := range o.faults {
				h.liars[i] = true
			}
			for range rounds {
				h.step()
			}
			h.drains = true
			h.settle(200)
			h.drain(int(envInt("CHAOS_DRAIN", 600)))
			h.finish()
		})
	}
}
