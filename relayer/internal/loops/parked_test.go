package loops_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/merkle"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// ---- the parked lists (spec 5.5.2 "Parking", 7.10 "Parked lists") -------------------------------------------------

func parkingCluster(t *testing.T, cap int) *cluster {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, HolderCap: cap})
	for _, e := range c.Envs {
		token := e.W.Address(cert.TargetToken)
		e.L.Cfg.Contracts.Token = base58.Encode(token[:])
	}
	return c
}

// smallWallet is the i-th wallet of a row below 1 csUSDC; its amount is 20,000 + i%1000 units.
func smallWallet(i int) [32]byte { return [32]byte{0: 0xaa, 30: byte(i >> 8), 31: byte(i)} }

func smallAmount(i int) units.CsUSDC { return units.CsUSDC(20_000 + i%1000) }

// park gives Token 256 more small rows, those of bucket n, and has them parked.
func (c *cluster) park(t *testing.T, n int) {
	t.Helper()
	for i := n * 256; i < (n+1)*256; i++ {
		c.W.ForceMint(smallWallet(i), smallAmount(i))
	}
	before, err := c.W.Token(0).ParkedInfo(ctx)
	must(t, err)
	must(t, c.W.Token(0).Register(ctx))
	after, err := c.W.Token(0).ParkedInfo(ctx)
	must(t, err)
	if after.Buckets != before.Buckets+1 {
		t.Fatalf("not parked: %+v after %+v", after, before)
	}
}

func (e *env) parkedStep(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ParkedStep(ctx, e.L))
}

// takeBack unparks leaf index of bucket, whose wallet is w with amount a, with the path of the leaves as they are.
func (c *cluster) takeBack(t *testing.T, bucket uint64, index int, taken ...int) [32]byte {
	t.Helper()
	w, a := smallWallet(int(bucket)*256+index), smallAmount(int(bucket)*256+index)
	leaves := make([][32]byte, 256)
	for i := range leaves {
		if !slices.Contains(taken, i) {
			leaves[i] = leafOf(smallWallet(int(bucket)*256+i), smallAmount(int(bucket)*256+i))
		}
	}
	must(t, c.W.Unpark(w, w, bucket, index, a, merkle.Path(leaves, index), nil))
	return w
}

func leafOf(k [32]byte, a units.CsUSDC) [32]byte {
	var u [8]byte
	binary.BigEndian.PutUint64(u[:], uint64(a))
	return crypto.Keccak256Hash(k[:], u[:])
}

// served is the published list of bucket, checked: it gives the root Token holds.
func (e *env) served(t *testing.T, bucket uint64, taken ...int) publish.ParkedFile {
	t.Helper()
	f, ok, err := e.Pub.GetParked(bucket)
	must(t, err)
	if !ok {
		t.Fatalf("bucket %d is not served, alarms %v", bucket, e.L.Alarms)
	}
	list, _, err := e.Ten.Token.Parked(ctx, bucket)
	must(t, err)
	if len(f.Rows) != 256 || !slices.Equal(f.Taken, taken) || f.Root != hexutil.Encode(list.Root[:]) {
		t.Fatalf("%d rows, taken %v (want %v), root %s, Token %x", len(f.Rows), f.Taken, taken, f.Root, list.Root)
	}
	if got := merkle.Root(fileLeaves(t, f)); got != list.Root {
		t.Fatalf("the list gives %x, Token %x", got, list.Root)
	}
	return f
}

func fileLeaves(t *testing.T, f publish.ParkedFile) [][32]byte {
	t.Helper()
	out := make([][32]byte, len(f.Rows))
	for i, r := range f.Rows {
		if slices.Contains(f.Taken, i) {
			continue
		}
		k, err := base58.Decode(r.Wallet)
		must(t, err)
		v, err := strconv.ParseFloat(r.Amount, 64)
		must(t, err)
		out[i] = leafOf([32]byte(k), units.CsUSDC(v*1e6+0.5))
	}
	return out
}

func (e *env) indexed(t *testing.T, w [32]byte) [][2]uint64 {
	t.Helper()
	x, _, err := e.Pub.GetParkedPart(publish.ParkedPart(w))
	must(t, err)
	return x.Wallets[base58.Encode(w[:])]
}

// head is the buckets parked/index.json lists.
func (e *env) head(t *testing.T) (out []uint64) {
	t.Helper()
	h, ok, err := e.Pub.GetParkedHead()
	must(t, err)
	if !ok || h.Parts != 4096 {
		t.Fatal("no head", ok, h.Parts)
	}
	for _, r := range h.Buckets {
		for b := r[0]; b <= r[1]; b++ {
			out = append(out, b)
		}
	}
	return out
}

func (p clusterPeers) Parked(_ context.Context, base string, bucket uint64) (publish.ParkedFile, error) {
	i, err := strconv.Atoi(base)
	if err != nil {
		return publish.ParkedFile{}, publish.ErrBadURL
	}
	f, ok, err := p.c.Envs[i].Pub.GetParked(bucket)
	if err != nil || !ok {
		return publish.ParkedFile{}, publish.ErrPeerNotFound
	}
	return f, nil
}

// noPeers serve nothing.
type noPeers struct{ publish.PeerFetcher }

// alteredPeers serve the lists of others, changed.
type alteredPeers struct {
	clusterPeers
	alter map[string]func(*publish.ParkedFile)
}

func (p alteredPeers) Parked(ctx context.Context, base string, bucket uint64) (publish.ParkedFile, error) {
	f, err := p.clusterPeers.Parked(ctx, base, bucket)
	if fn := p.alter[base]; err == nil && fn != nil {
		f.Rows, f.Taken = slices.Clone(f.Rows), slices.Clone(f.Taken)
		fn(&f)
	}
	return f, err
}

// members gives e the URLs of the other relayers.
func (e *env) members() { e.L.MemberURLs = func() map[common.Address]string { return e.urls } }

func TestParkedListIsStoredAndServed(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	e := c.Envs[0]
	e.parkedStep(t) // nothing parked yet
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("a list of nothing")
	}
	c.park(t, 0)
	e.parkedStep(t)
	f := e.served(t, 0)
	for i, r := range f.Rows {
		w := smallWallet(i)
		if r.Wallet != base58.Encode(w[:]) || r.Amount != smallAmount(i).String() {
			t.Fatal(i, r)
		}
	}
	if got := e.indexed(t, smallWallet(7)); !slices.Equal(got, [][2]uint64{{0, 7}}) {
		t.Fatal(got)
	}

	// a take-back: its index is taken, and the list gives the new root
	w := c.takeBack(t, 0, 7)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 7)
	if got := e.indexed(t, w); got != nil {
		t.Fatal("still indexed", got)
	}
	if got := e.indexed(t, smallWallet(8)); !slices.Equal(got, [][2]uint64{{0, 8}}) {
		t.Fatal(got)
	}

	// a restart keeps the lists and the index
	e.restart()
	c.park(t, 1)
	e.parkedStep(t)
	e.served(t, 1)
	e.served(t, 0, 7)
	if got := e.indexed(t, smallWallet(8)); !slices.Equal(got, [][2]uint64{{0, 8}}) {
		t.Fatal(got)
	}
	if alarmed(e, loops.AlarmParkedListDiffers) || alarmed(e, loops.AlarmParkedTable) {
		t.Fatal(e.L.Alarms)
	}
}

// Two take-backs in one block; a take-back of a bucket Token no longer shows.
func TestParkedListFollowsTakeBacks(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	e := c.Envs[0]
	c.park(t, 0)
	e.parkedStep(t)
	c.takeBack(t, 0, 3)
	c.takeBack(t, 0, 200, 3)
	e.parkedStep(t) // not deep yet: the list is served as Token is
	e.served(t, 0, 3, 200)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 3, 200)

	for n := 1; n <= 4; n++ {
		c.park(t, n)
		e.parkedStep(t)
	}
	if info, _ := e.Ten.Token.ParkedInfo(ctx); info.FirstKept != 1 {
		t.Fatalf("%+v", info)
	}
	c.takeBack(t, 0, 5, 3, 200)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 3, 5, 200)
	if alarmed(e, loops.AlarmParkedListDiffers) {
		t.Fatal(e.L.Alarms)
	}
}

// missed is a cluster where relayer 1 stored bucket 0 and relayer 0 did not; Token no longer shows its rows, and two
// of its balances were taken back.
func missed(t *testing.T) *cluster {
	t.Helper()
	c := parkingCluster(t, 300)
	c.park(t, 0)
	c.Envs[1].parkedStep(t)
	c.Envs[2].parkedStep(t)
	for n := 1; n <= 4; n++ {
		c.park(t, n)
	}
	c.takeBack(t, 0, 9)
	c.takeBack(t, 0, 10, 9)
	deepen(c.W)
	c.Envs[1].parkedStep(t)
	c.Envs[2].parkedStep(t)
	c.Envs[1].served(t, 0, 9, 10)
	return c
}

func TestParkingMissedComesFromAPeer(t *testing.T) {
	t.Parallel()
	c := missed(t)
	e := c.Envs[0]
	e.members()
	e.parkedStep(t)
	f := e.served(t, 0, 9, 10)
	w := smallWallet(9)
	if f.Rows[9].Wallet != base58.Encode(w[:]) {
		t.Fatal(f.Rows[9])
	}
	for n := uint64(1); n <= 4; n++ {
		e.served(t, n)
	}
}

func TestParkingMissedALyingPeerIsRefused(t *testing.T) {
	t.Parallel()
	for name, lie := range map[string]func(*publish.ParkedFile){
		"another amount": func(f *publish.ParkedFile) { f.Rows[1].Amount = "0.999999" },
		"another wallet": func(f *publish.ParkedFile) {
			w := smallWallet(0)
			w[30] = 1
			f.Rows[0].Wallet = base58.Encode(w[:])
		},
		"a row taken that is not": func(f *publish.ParkedFile) { f.Taken = append(f.Taken, 100) },
		"short":                   func(f *publish.ParkedFile) { f.Rows = f.Rows[:255] },
	} {
		c := missed(t)
		e := c.Envs[0]
		e.members()
		peers := alteredPeers{clusterPeers{c: c}, map[string]func(*publish.ParkedFile){"1": lie, "2": lie}}
		e.L.Peers = peers
		e.parkedStep(t)
		if _, ok, _ := e.Pub.GetParked(0); ok {
			t.Fatal(name, "served from a lying peer")
		}
		if got := e.indexed(t, smallWallet(2)); got != nil {
			t.Fatal(name, "indexed", got)
		}
		// an honest one among them is enough
		delete(peers.alter, "2")
		e.parkedStep(t)
		e.served(t, 0, 9, 10)
	}
}

// replayed gives the rows a replay of Token would; asked, when set, keeps what each call asked for.
type replayed struct {
	loops.Records
	rows  map[uint64][]contracts.ParkedRow
	asked *[][]uint64
}

func (r replayed) ParkedRows(_ context.Context, buckets []uint64) (map[uint64][]contracts.ParkedRow, error) {
	if r.asked != nil {
		*r.asked = append(*r.asked, slices.Clone(buckets))
	}
	out := map[uint64][]contracts.ParkedRow{}
	for _, b := range buckets {
		if rows, ok := r.rows[b]; ok {
			out[b] = rows
		}
	}
	return out, nil
}

func TestParkingMissedComesFromTheReplay(t *testing.T) {
	t.Parallel()
	c := missed(t)
	e := c.Envs[0]
	e.L.Peers = noPeers{}
	var rows []contracts.ParkedRow
	for i := range 256 {
		rows = append(rows, contracts.ParkedRow{Wallet: smallWallet(i), Amount: smallAmount(i)})
	}
	wrong := slices.Clone(rows)
	wrong[0].Amount++
	e.L.Records = replayed{rows: map[uint64][]contracts.ParkedRow{0: wrong}}
	e.parkedStep(t)
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("rows that do not give the root are served")
	}
	e.L.Records = replayed{rows: map[uint64][]contracts.ParkedRow{0: rows}}
	e.parkedStep(t) // a replay is long: it is not asked again at once
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("asked again at once")
	}
	c.jump(t, 2*time.Hour)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 9, 10)
}

// hidden is a history without its unpark calls.
func hidden(c credits.Chain) credits.Chain {
	return shownChain{c, func(r credits.ContractTx) bool { return r.Method == "unpark" }}
}

// A list that does not give Token's root once what explains it should be deep is an alarm, and is not served: not
// even when the history shows the call again, which was passed.
func TestParkedListThatDiffersIsNotServed(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	e := c.Envs[0]
	for n := range 5 { // bucket 0 is shown no more
		c.park(t, n)
		e.parkedStep(t)
	}
	chain := e.L.Chain
	e.L.Chain = hidden(chain)
	c.takeBack(t, 0, 4)
	e.parkedStep(t)
	if alarmed(e, loops.AlarmParkedListDiffers) {
		t.Fatal("too early")
	}
	deepen(c.W)
	for range 3 {
		e.parkedStep(t)
	}
	if !alarmed(e, loops.AlarmParkedListDiffers) {
		t.Fatal("no alarm")
	}
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("still served")
	}
	if got := e.indexed(t, smallWallet(5)); got != nil {
		t.Fatal("indexed", got)
	}
	e.served(t, 1) // the others are
	// the history shows the call again (a node that was behind): read from the start, after a restart of a lost store
	// position, the list is served again
	e.L.Chain = chain
	c.takeBack(t, 0, 6, 4)
	deepen(c.W)
	e.parkedStep(t)
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("served without the hidden take-back")
	}
}

// fullTable says Token holds n buckets.
type fullTable struct {
	contracts.Token
	n uint64
}

func (f fullTable) ParkedInfo(ctx context.Context) (contracts.ParkedInfo, error) {
	out, err := f.Token.ParkedInfo(ctx)
	out.Buckets = f.n
	return out, err
}

func TestParkedTableAlarm(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	for n, want := range map[uint64]bool{6143: false, 6144: true} {
		e := c.Envs[0]
		e.L.Ten.Token = fullTable{e.Ten.Token, n}
		e.parkedStep(t)
		if alarmed(e, loops.AlarmParkedTable) != want {
			t.Fatal(n, e.L.Alarms)
		}
	}
}

// A path built from the stored list passes the unpark of the simulator, first and second (testvectors/parking.json).
func TestPathFromTheStoredList(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../testvectors/parking.json")
	must(t, err)
	var v struct {
		Ledger, Rows    []struct{ Key, Units string }
		AllowanceOwners []string
		Root            string
		Proofs          []struct{ Index, Key, Units, Path, RootAfter string }
	}
	must(t, json.Unmarshal(raw, &v))
	c := parkingCluster(t, 500)
	num := func(s string) int64 { n, err := strconv.ParseInt(s, 10, 64); must(t, err); return n }
	word := func(s string) [32]byte { return [32]byte(hexutil.MustDecode(s)) }
	for _, r := range v.Ledger {
		c.W.ForceMint(word(r.Key), units.CsUSDC(num(r.Units)))
	}
	for _, o := range v.AllowanceOwners {
		must(t, c.W.Approve(word(o), smallWallet(9), usd))
	}
	must(t, c.W.Token(0).Register(ctx))
	e := c.Envs[0]
	e.parkedStep(t)
	f := e.served(t, 0)
	for i, r := range v.Rows {
		k := word(r.Key)
		if f.Rows[i].Wallet != base58.Encode(k[:]) || f.Rows[i].Amount != units.CsUSDC(num(r.Units)).String() {
			t.Fatal(i, f.Rows[i])
		}
	}
	if f.Root != v.Root {
		t.Fatal(f.Root)
	}
	var taken []int
	for i, p := range v.Proofs {
		index, k := int(num(p.Index)), word(p.Key)
		path := merkle.Path(fileLeaves(t, f), index)
		var flat []byte
		for _, s := range path {
			flat = append(flat, s[:]...)
		}
		if i == 0 && hexutil.Encode(flat) != p.Path {
			t.Fatal("not the vector's path")
		}
		must(t, c.W.Unpark(k, k, 0, index, units.CsUSDC(num(p.Units)), path, nil))
		taken = append(taken, index)
		slices.Sort(taken)
		deepen(c.W)
		e.parkedStep(t)
		f = e.served(t, 0, taken...)
		if f.Root != p.RootAfter {
			t.Fatal(i, f.Root)
		}
	}
}

// ---- take-backs the history shows badly, calls not settled, what a peer says of a taken leaf -----------------------

// editedChain is a history as edit leaves it, newest first.
type editedChain struct {
	credits.Chain
	edit func([]credits.ContractTx) []credits.ContractTx
}

func (c editedChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	rows, err := c.Chain.ContractTxs(ctx, contract, offset, limit)
	if err != nil {
		return nil, err
	}
	return c.edit(slices.Clone(rows)), nil
}

// reworded gives the unpark calls with their parameters as change leaves them.
func reworded(c credits.Chain, change func(p []*general.Variant)) credits.Chain {
	return editedChain{c, func(rows []credits.ContractTx) []credits.ContractTx {
		for i := range rows {
			if rows[i].Method == "unpark" {
				rows[i].Params = slices.Clone(rows[i].Params)
				change(rows[i].Params)
			}
		}
		return rows
	}}
}

// neverApplied adds, as the newest row, an unpark still pending that names leaf index of bucket with w and a.
func neverApplied(c credits.Chain, bucket uint64, index int, w [32]byte, a units.CsUSDC) credits.Chain {
	return editedChain{c, func(rows []credits.ContractTx) []credits.ContractTx {
		if len(rows) == 0 {
			return rows
		}
		params := []*general.Variant{credits.VString(base58.Encode(w[:])), credits.VLong(int64(bucket)),
			credits.VInt(int32(index)), credits.VDecimal(a.String()), credits.VString(""), credits.VString("")}
		row := credits.ContractTx{ID: credits.TxID{Seq: rows[0].ID.Seq + 1}, Kind: credits.KindCall, Method: "unpark",
			Params: params, State: credits.StatePending}
		return append([]credits.ContractTx{row}, rows...)
	}}
}

// old is a cluster where every relayer holds the list of bucket 0, which Token shows no more.
func old(t *testing.T) *cluster {
	t.Helper()
	c := parkingCluster(t, 300)
	for n := range 5 {
		c.park(t, n)
		for _, e := range c.Envs {
			e.parkedStep(t)
		}
	}
	return c
}

func wantRow(t *testing.T, f publish.ParkedFile, i int) {
	t.Helper()
	w := smallWallet(i)
	if f.Rows[i].Wallet != base58.Encode(w[:]) || f.Rows[i].Amount != smallAmount(i).String() {
		t.Fatal(i, f.Rows[i])
	}
}

// A call that succeeded has proved its leaf, however its amount or its owner were written: bucket and index take it.
func TestParkedTakeBackWrittenInAnyForm(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p []*general.Variant){
		"a long amount": func(p []*general.Variant) { p[3] = credits.VDecimal(*p[3].VBigDecimal + strings.Repeat("0", 200)) },
		"no amount":     func(p []*general.Variant) { p[3] = credits.VString("?") },
		"no owner":      func(p []*general.Variant) { p[0] = credits.VString("?") },
	} {
		c := old(t)
		e := c.Envs[0]
		e.L.Chain = reworded(e.L.Chain, change)
		c.takeBack(t, 0, 4)
		deepen(c.W)
		for range 3 {
			e.parkedStep(t)
		}
		f := e.served(t, 0, 4)
		wantRow(t, f, 4) // the row held stays
		if alarmed(e, loops.AlarmParkedListDiffers) {
			t.Fatal(name, e.L.Alarms)
		}
	}
}

// A successful unpark whose bucket cannot be read leaves the bucket to another relayer's list, asked at once.
func TestParkedTakeBackOfAnUnknownBucketIsSettledByAPeer(t *testing.T) {
	t.Parallel()
	c := old(t)
	e := c.Envs[0]
	e.members()
	e.L.Chain = reworded(e.L.Chain, func(p []*general.Variant) { p[1] = credits.VString("0") })
	c.takeBack(t, 0, 4)
	deepen(c.W)
	c.Envs[1].parkedStep(t)
	c.Envs[2].parkedStep(t)
	for range 3 {
		e.parkedStep(t)
	}
	e.served(t, 0, 4)
}

// A call still pending neither hides what the settled ones say nor writes over a row.
func TestParkedPendingCall(t *testing.T) {
	t.Parallel()
	c := old(t)
	e := c.Envs[0]
	chain := e.L.Chain
	// it names a leaf as we hold it, and is never applied
	e.L.Chain = neverApplied(chain, 0, 5, smallWallet(5), smallAmount(5))
	c.takeBack(t, 0, 4)
	deepen(c.W)
	e.parkedStep(t)
	e.served(t, 0, 4)
	// it names the leaf already taken, with another wallet
	e.L.Chain = neverApplied(chain, 0, 4, smallWallet(99), 1)
	c.takeBack(t, 0, 6, 4)
	deepen(c.W)
	e.parkedStep(t)
	f := e.served(t, 0, 4, 6)
	wantRow(t, f, 4)
	wantRow(t, f, 6)
	// one not deep yet is followed at once, beside one that names a leaf otherwise than we hold it
	e.L.Chain = neverApplied(chain, 0, 8, smallWallet(99), 1)
	c.takeBack(t, 0, 7, 4, 6)
	e.parkedStep(t)
	e.served(t, 0, 4, 6, 7)
}

// formerList is a Token that shows list for bucket 0.
type formerList struct {
	contracts.Token
	list contracts.ParkedList
}

func (f formerList) Parked(ctx context.Context, b uint64) (contracts.ParkedList, bool, error) {
	if b == 0 {
		return f.list, true, nil
	}
	return f.Token.Parked(ctx, b)
}

// A take-back that a replaced block undid leaves the list: the settled history alone explains the root.
func TestParkedTakeOfAReplacedBlock(t *testing.T) {
	t.Parallel()
	c := old(t)
	e := c.Envs[0]
	before, _, err := e.Ten.Token.Parked(ctx, 0)
	must(t, err)
	chain := e.L.Chain
	c.takeBack(t, 0, 4)
	e.parkedStep(t) // not deep: served as Token is
	e.served(t, 0, 4)
	e.L.Ten.Token = formerList{e.Ten.Token, before}
	e.L.Chain = hidden(chain)
	e.parkedStep(t)
	f, ok, err := e.Pub.GetParked(0)
	must(t, err)
	if !ok || len(f.Taken) != 0 || f.Root != hexutil.Encode(before.Root[:]) {
		t.Fatal(ok, f.Taken, f.Root)
	}
}

// What a peer says of a taken leaf, which no root covers, is not served unless we know it.
func TestParkedPeerRowsOfTakenLeaves(t *testing.T) {
	t.Parallel()
	c := missed(t)
	e := c.Envs[0]
	e.members()
	e.L.Chain = hidden(e.L.Chain)
	lie := func(f *publish.ParkedFile) {
		w := smallWallet(1000)
		f.Rows[9] = publish.ParkedRow{Wallet: base58.Encode(w[:]), Amount: "0.500000"}
	}
	e.L.Peers = alteredPeers{clusterPeers{c: c}, map[string]func(*publish.ParkedFile){"1": lie, "2": lie}}
	e.parkedStep(t)
	f := e.served(t, 0, 9, 10)
	if f.Rows[9] != (publish.ParkedRow{}) || f.Rows[10] != (publish.ParkedRow{}) {
		t.Fatal(f.Rows[9], f.Rows[10])
	}
}

// An answer of a bad form is the peer's failure, not ours, and the next peer is asked.
func TestParkedPeerAnswerOfABadForm(t *testing.T) {
	t.Parallel()
	c := missed(t)
	e := c.Envs[0]
	e.members()
	beyond := func(f *publish.ParkedFile) { f.Taken = append(f.Taken, 300) }
	peers := alteredPeers{clusterPeers{c: c}, map[string]func(*publish.ParkedFile){"1": beyond, "2": beyond}}
	e.L.Peers = peers
	e.parkedStep(t) // no error
	if _, ok, _ := e.Pub.GetParked(0); ok {
		t.Fatal("served")
	}
	delete(peers.alter, "2")
	e.parkedStep(t)
	e.served(t, 0, 9, 10)
}

// Every bucket that is missing is asked of one replay at once, whatever a step looks at.
func TestParkedReplayIsAskedForAllMissingAtOnce(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	for n := range 25 {
		c.park(t, n)
	}
	e := c.Envs[0]
	e.L.Peers = noPeers{}
	var asked [][]uint64
	rows := map[uint64][]contracts.ParkedRow{}
	for b := range 25 {
		for i := range 256 {
			rows[uint64(b)] = append(rows[uint64(b)], contracts.ParkedRow{Wallet: smallWallet(b*256 + i),
				Amount: smallAmount(b*256 + i)})
		}
	}
	e.L.Records = replayed{rows: rows, asked: &asked}
	e.parkedStep(t)
	if len(asked) != 1 || len(asked[0]) != 21 {
		t.Fatal("asked", asked)
	}
	for b := range uint64(25) {
		e.served(t, b)
	}
}

// ---- fewer buckets, the index, and what a step costs ------------------------------------------------------------------

// fewerToken shows n buckets.
type fewerToken struct {
	contracts.Token
	n uint64
}

func (f fewerToken) ParkedInfo(ctx context.Context) (contracts.ParkedInfo, error) {
	out, err := f.Token.ParkedInfo(ctx)
	out.Buckets, out.FirstKept = f.n, min(out.FirstKept, f.n)
	return out, err
}

// A bucket above Token's count is no longer served, once that is deep; its list and its take-backs stay, and it is
// served again when the bucket is back.
func TestParkedBucketAboveTheCountIsKept(t *testing.T) {
	t.Parallel()
	c := old(t)
	e := c.Envs[0]
	deepen(c.W)
	e.parkedStep(t)
	real := e.L.Ten.Token
	e.L.Peers = noPeers{}
	e.L.Ten.Token = fewerToken{real, 0}
	// a node that is not in sync says nothing of what is deep: all stays served
	e.refresh(t)
	health := e.L.Health
	e.L.Health = credits.Health{}
	must(t, loops.ParkedStep(ctx, e.L))
	e.served(t, 0)
	e.served(t, 4)
	e.L.Health = health
	e.parkedStep(t)
	// a take-back while the buckets are not shown is not lost
	c.takeBack(t, 0, 4)
	deepen(c.W)
	e.parkedStep(t)
	for b := range uint64(5) {
		if _, ok, _ := e.Pub.GetParked(b); ok {
			t.Fatal("served", b)
		}
	}
	if got := e.head(t); len(got) != 0 || e.indexed(t, smallWallet(5)) != nil {
		t.Fatal(got, e.indexed(t, smallWallet(5)))
	}
	e.L.Ten.Token = real
	e.parkedStep(t)
	e.served(t, 0, 4)
	for b := range uint64(4) {
		e.served(t, b+1)
	}
	if got := e.head(t); !slices.Equal(got, []uint64{0, 1, 2, 3, 4}) || e.indexed(t, smallWallet(4)) != nil {
		t.Fatal(got)
	}
	if got := e.indexed(t, smallWallet(5)); !slices.Equal(got, [][2]uint64{{0, 5}}) {
		t.Fatal(got)
	}
}

// A list unserved with the alarm comes back when another relayer's explains the root.
func TestParkedListServedAgainAfterTheAlarm(t *testing.T) {
	t.Parallel()
	c := old(t)
	e := c.Envs[0]
	e.L.Peers = noPeers{}
	e.L.Chain = hidden(e.L.Chain)
	c.takeBack(t, 0, 4)
	e.parkedStep(t)
	deepen(c.W)
	for range 3 {
		e.parkedStep(t)
	}
	if _, ok, _ := e.Pub.GetParked(0); ok || !alarmed(e, loops.AlarmParkedListDiffers) {
		t.Fatal("still served")
	}
	c.Envs[1].parkedStep(t)
	e.members()
	e.L.Peers = clusterPeers{c: c}
	for range 3 {
		e.parkedStep(t)
	}
	e.served(t, 0, 4)
	if got := e.indexed(t, smallWallet(5)); !slices.Equal(got, [][2]uint64{{0, 5}}) || !slices.Contains(e.head(t), 0) {
		t.Fatal(got, e.head(t))
	}
}

// A bucket made again with other rows, which Token shows no more: a peer's list replaces ours, the taken leaves too.
func TestParkedBucketMadeAgainIsTakenFromAPeer(t *testing.T) {
	t.Parallel()
	c := missed(t)
	e := c.Envs[0]
	// what we hold is of a parking that was replaced: wallets 1 to 256
	var rows []contracts.ParkedRow
	leaves := make([][32]byte, 256)
	for i := range 256 {
		rows = append(rows, contracts.ParkedRow{Wallet: smallWallet(i + 1), Amount: smallAmount(i + 1)})
		leaves[i] = leafOf(smallWallet(i+1), smallAmount(i+1))
	}
	real := e.L.Ten.Token
	e.L.Ten.Token = fewerToken{formerList{real, contracts.ParkedList{Rows: rows, Root: merkle.Root(leaves)}}, 1}
	e.L.Peers = noPeers{}
	e.L.Chain = hidden(e.L.Chain) // nothing says what the taken leaves held
	e.parkedStep(t)
	e.L.Ten.Token, e.L.Peers = real, clusterPeers{c: c}
	e.members()
	for range 4 {
		deepen(c.W)
		e.parkedStep(t)
	}
	f := e.served(t, 0, 9, 10)
	wantRow(t, f, 8)
	if f.Rows[9] != (publish.ParkedRow{}) || f.Rows[10] != (publish.ParkedRow{}) {
		t.Fatal("rows of the replaced bucket", f.Rows[9], f.Rows[10])
	}
}

// Pending calls, which their senders pay once each, add only so many buckets to a step.
func TestParkedPendingCallsAreBounded(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	for n := range 60 {
		c.park(t, n)
	}
	e := c.Envs[0]
	for range 4 {
		e.parkedStep(t)
	}
	deepen(c.W)
	for range 4 {
		e.parkedStep(t)
	}
	asked := 0
	e.L.Ten.Token = askedToken{e.Ten.Token, &asked}
	chain := e.L.Chain
	for b := range 50 {
		chain = neverApplied(chain, uint64(b), 1, smallWallet(b*256+1), smallAmount(b*256+1))
	}
	e.L.Chain = chain
	e.parkedStep(t)
	// the newest 4, 16 older open ones, 4 in turn, and 16 that pending calls name
	if asked > 40 {
		t.Fatal(asked, "buckets looked at")
	}
}

type askedToken struct {
	contracts.Token
	n *int
}

func (c askedToken) Parked(ctx context.Context, b uint64) (contracts.ParkedList, bool, error) {
	*c.n++
	return c.Token.Parked(ctx, b)
}

// deafPeers answer nothing, and count who was asked.
type deafPeers struct {
	publish.PeerFetcher
	mu    *sync.Mutex
	asked map[string]int
}

func (p deafPeers) Parked(_ context.Context, base string, _ uint64) (publish.ParkedFile, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked[base]++
	return publish.ParkedFile{}, context.DeadlineExceeded
}

// A member that does not answer is waited for once a step, and rows the replay has handed over are used before the
// others are asked.
func TestParkedDeafPeerIsAskedOnceAStep(t *testing.T) {
	t.Parallel()
	c := parkingCluster(t, 300)
	for n := range 10 {
		c.park(t, n)
	}
	e := c.Envs[0]
	e.members()
	peers := deafPeers{mu: &sync.Mutex{}, asked: map[string]int{}}
	e.L.Peers = peers
	e.parkedStep(t)
	if len(peers.asked) != 2 {
		t.Fatal(peers.asked)
	}
	for url, n := range peers.asked {
		if n != 1 {
			t.Fatal(url, "asked", n, "times")
		}
	}
	rows := map[uint64][]contracts.ParkedRow{}
	for b := range 10 {
		rows[uint64(b)] = bucketRows(b)
	}
	clear(peers.asked)
	e.L.Records = replayed{rows: rows}
	e.parkedStep(t)
	for b := range uint64(10) {
		e.served(t, b)
	}
}

// wideWallet is the i-th wallet of rows whose keys differ in their first three hex digits, i below 4,096.
func wideWallet(i int) [32]byte { return [32]byte{0: byte(i >> 4), 1: byte(i << 4), 31: 1} }

// wide is a cluster where every relayer holds two buckets of wide wallets.
func wide(t *testing.T) *cluster {
	t.Helper()
	c := parkingCluster(t, 300)
	for n := range 2 {
		for i := n * 256; i < (n+1)*256; i++ {
			c.W.ForceMint(wideWallet(i), smallAmount(i))
		}
		must(t, c.W.Token(0).Register(ctx))
		for _, e := range c.Envs {
			e.parkedStep(t)
		}
	}
	return c
}

// takeWide unparks leaf index of bucket 0 of wide.
func (c *cluster) takeWide(t *testing.T, index int) [32]byte {
	t.Helper()
	leaves := make([][32]byte, 256)
	for i := range leaves {
		leaves[i] = leafOf(wideWallet(i), smallAmount(i))
	}
	w := wideWallet(index)
	must(t, c.W.Unpark(w, w, 0, index, smallAmount(index), merkle.Path(leaves, index), nil))
	return w
}

// partFiles are the published parts of the index with the times they were written.
func (e *env) partFiles(t *testing.T) map[string]time.Time {
	t.Helper()
	out := map[string]time.Time{}
	must(t, filepath.WalkDir(e.PubDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(filepath.Dir(path)) != "index" {
			return err
		}
		i, err := d.Info()
		out[path] = i.ModTime()
		return err
	}))
	return out
}

func changedFiles(a, b map[string]time.Time) (n int) {
	for path, at := range b {
		if !a[path].Equal(at) {
			n++
		}
	}
	return n
}

// A change writes the parts of the leaves that changed and no other, and a start writes none.
func TestParkedIndexWritesOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	c := wide(t)
	e := c.Envs[0]
	first := e.partFiles(t)
	if len(first) != 512 {
		t.Fatal(len(first), "parts")
	}
	time.Sleep(20 * time.Millisecond)
	e.restart()
	for range 3 {
		e.parkedStep(t)
	}
	if n := changedFiles(first, e.partFiles(t)); n != 0 {
		t.Fatal("a start rewrote", n)
	}
	w := c.takeWide(t, 4)
	e.parkedStep(t)
	if n := changedFiles(first, e.partFiles(t)); n != 1 {
		t.Fatal("a take-back rewrote", n)
	}
	if e.indexed(t, w) != nil || !slices.Equal(e.indexed(t, wideWallet(300)), [][2]uint64{{1, 44}}) {
		t.Fatal(e.indexed(t, w), e.indexed(t, wideWallet(300)))
	}
}

// The parts are written again from what is stored when what was published is gone.
func TestParkedIndexIsBuiltAgain(t *testing.T) {
	t.Parallel()
	c := wide(t)
	e := c.Envs[0]
	c.takeWide(t, 4)
	deepen(c.W)
	e.parkedStep(t)
	must(t, removeParkedTree(e.PubDir))
	e.restart()
	e.parkedStep(t)
	for _, i := range []int{5, 200, 256 + 7, 511} {
		if got := e.indexed(t, wideWallet(i)); !slices.Equal(got, [][2]uint64{{uint64(i / 256), uint64(i % 256)}}) {
			t.Fatal(i, got)
		}
	}
	if got := e.head(t); !slices.Equal(got, []uint64{0, 1}) || e.indexed(t, wideWallet(4)) != nil {
		t.Fatal(got)
	}
}

func removeParkedTree(root string) error {
	var trees []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == "parked" {
			trees = append(trees, path)
			return fs.SkipDir
		}
		return err
	})
	for _, p := range trees {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return err
}

// The parts cannot be written while their directory is a file: what a crash between a list and its parts leaves.
func TestParkedIndexIsRepairedAfterACrash(t *testing.T) {
	t.Parallel()
	c := wide(t)
	e := c.Envs[0]
	var part string
	for path := range e.partFiles(t) {
		part = filepath.Dir(path)
		break
	}
	must(t, os.Rename(part, part+".away"))
	must(t, os.WriteFile(part, nil, 0o644))
	w := c.takeWide(t, 4)
	e.refresh(t)
	if err := loops.ParkedStep(ctx, e.L); err == nil {
		t.Fatal("no error")
	}
	must(t, os.Remove(part))
	must(t, os.Rename(part+".away", part))
	e.restart()
	e.parkedStep(t)
	if got := e.indexed(t, w); got != nil {
		t.Fatal("not repaired", got)
	}
}
