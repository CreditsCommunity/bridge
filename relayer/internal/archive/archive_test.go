package archive

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// ---- the live contracts: what their getters show of the world's current state -------------------------------

type liveToken struct {
	contracts.Token
	w *world
}

// pick is a list getter as the contracts answer it: the kept records among the ids id to id+n-1 (n at most 100), not
// the next n kept ones (Token's from, Exchange's getDebitsFrom).
func pick[T any](all []T, id uint64, n int, idOf func(T) uint64) (out []T) {
	for _, r := range all {
		if idOf(r) >= id && idOf(r)-id < uint64(min(n, 100)) {
			out = append(out, r)
		}
	}
	return out
}

func find[T any](all []T, id uint64, idOf func(T) uint64) (v T, ok bool, err error) {
	for _, r := range all {
		if idOf(r) == id {
			return r, true, nil
		}
	}
	return v, false, nil
}

func burnID(r contracts.BurnRecord) uint64     { return r.ID }
func creditID(r contracts.CreditRecord) uint64 { return r.ID }
func debitID(r contracts.DebitRecord) uint64   { return r.ID }
func orderID(r contracts.OrderRecord) uint64   { return r.DepositID }
func claimID(r contracts.FalseClaimRec) uint64 { return r.FalseID }
func (l liveToken) Burn(_ context.Context, id uint64) (contracts.BurnRecord, bool, error) {
	return find(l.w.state.Burns, id, burnID)
}
func (l liveToken) BurnsFrom(_ context.Context, id uint64, n int) ([]contracts.BurnRecord, error) {
	return pick(l.w.state.Burns, id, n, burnID), nil
}
func (l liveToken) Credit(_ context.Context, id uint64) (contracts.CreditRecord, bool, error) {
	return find(l.w.state.Credits, id, creditID)
}
func (l liveToken) CreditsFrom(_ context.Context, id uint64, n int) ([]contracts.CreditRecord, error) {
	return pick(l.w.state.Credits, id, n, creditID), nil
}
func (l liveToken) NextWithdrawalID(context.Context) (uint64, error)       { return l.w.state.NextBurn, nil }
func (l liveToken) NextCreditID(context.Context) (uint64, error)           { return l.w.state.NextCredit, nil }
func (l liveToken) Snapshot(context.Context) ([]contracts.Snapshot, error) { return snapshotsOf(l.w) }

func snapshotsOf(w *world) ([]contracts.Snapshot, error) {
	v, err := w.state.get(w.target, "getSnapshot", nil)
	if err != nil {
		return nil, err
	}
	return contracts.ParseSnapshots(*v.VString, w.target)
}

type liveExchange struct {
	contracts.Exchange
	w *world
}

func (l liveExchange) Debit(_ context.Context, id uint64) (contracts.DebitRecord, bool, error) {
	return find(l.w.state.Debits, id, debitID)
}
func (l liveExchange) DebitsFrom(_ context.Context, id uint64, n int) ([]contracts.DebitRecord, error) {
	return pick(l.w.state.Debits, id, n, debitID), nil
}
func (l liveExchange) NextDebitID(context.Context) (uint64, error) { return l.w.state.NextDebit, nil }
func (l liveExchange) Snapshot(context.Context) ([]contracts.Snapshot, error) {
	return snapshotsOf(l.w)
}

type mintAdapter = contracts.Mint // a field named Mint would hide the method

type liveMint struct {
	mintAdapter
	w *world
}

func (l liveMint) Order(_ context.Context, id uint64) (contracts.OrderRecord, bool, error) {
	return find(l.w.state.Orders, id, orderID)
}
func (l liveMint) OrdersFrom(_ context.Context, id uint64, n int) (out []contracts.OrderRecord, err error) {
	for _, o := range l.w.state.Orders {
		if o.DepositID >= id && o.DepositID < id+uint64(n) {
			out = append(out, o)
		}
	}
	return out, nil
}
func (l liveMint) MintedBelow(context.Context) (uint64, error)            { return l.w.state.NextOrder, nil }
func (l liveMint) Snapshot(context.Context) ([]contracts.Snapshot, error) { return snapshotsOf(l.w) }

type liveCustody struct {
	contracts.Custody
	w *world
}

func (l liveCustody) FalseClaim(_ context.Context, id uint64) (contracts.FalseClaimRec, bool, error) {
	return find(l.w.state.Claims, id, claimID)
}
func (l liveCustody) Snapshot(context.Context) ([]contracts.Snapshot, error) { return snapshotsOf(l.w) }

// ---- peers --------------------------------------------------------------------------------------------------

type fakePeers struct {
	publish.PeerFetcher
	files map[string]publish.ArchiveFile // base/source/id
}

func peerKey(base, source string, id uint64) string {
	return base + "/" + source + "/" + strconv.FormatUint(id, 10)
}

func (p *fakePeers) Archive(_ context.Context, base, source string, id uint64) (publish.ArchiveFile, error) {
	f, ok := p.files[peerKey(base, source, id)]
	if !ok {
		return f, publish.ErrPeerNotFound
	}
	return f, nil
}

func (p *fakePeers) serve(t *testing.T, base string, src Source, id uint64, record any) {
	t.Helper()
	data, err := json.Marshal(record)
	must(t, err)
	p.files[peerKey(base, string(src), id)] = publish.ArchiveFile{Source: string(src), ID: id, Record: data, Seq: 1}
}

// ---- the archive under test ---------------------------------------------------------------------------------

type depth struct{ w *world }

func (d depth) SafeToSign(seq int64) bool { return d.w.head-seq >= 10 }
func (d depth) Uncertain() int64          { return d.w.uncertain }

type rig struct {
	t      *testing.T
	w      *world
	a      *Archive
	st     StoreAPI
	pub    *publish.Publisher
	peers  *fakePeers
	urls   []string
	alarms []string
	// details of the alarms
	details []string
}

var bridgeKey = [32]byte{5: 5}

func newRig(t *testing.T, target cert.Target) *rig {
	t.Helper()
	w := newWorld(target)
	r := &rig{t: t, w: w, st: openStore(t), peers: &fakePeers{files: map[string]publish.ArchiveFile{}}}
	var err error
	r.pub, err = publish.New(fastDir(t), 31337, bridgeKey)
	must(t, err)
	r.open()
	return r
}

// open makes a new archive on the rig's store (as a restart does).
func (r *rig) open() {
	ten := contracts.Ten{}
	switch r.w.target {
	case cert.TargetToken:
		ten.Token = liveToken{w: r.w}
	case cert.TargetExchange:
		ten.Exchange = liveExchange{w: r.w}
	case cert.TargetMint:
		ten.Mint = liveMint{w: r.w}
	case cert.TargetCustody:
		ten.Custody = liveCustody{w: r.w}
	}
	r.a = New(r.st, r.pub, r.peers, func() contracts.Ten { return ten }, Options{Chain: r.w, Replayer: r.w.replayer(),
		Bridge: bridgeKey, Contracts: map[cert.Target][32]byte{r.w.target: r.w.contract},
		PeerURLs: func() []string { return r.urls },
		Alarm: func(name string, _ bool, details string) {
			r.alarms, r.details = append(r.alarms, name), append(r.details, details)
		}})
}

// step is a Step and the replays it started.
func (r *rig) step() {
	r.t.Helper()
	must(r.t, r.a.Step(context.Background(), depth{r.w}))
	r.a.wg.Wait()
}

// drain steps until the replayed records that are deep are final: a Step takes a bounded number.
func (r *rig) drain() {
	r.t.Helper()
	for range 40 {
		r.step()
		if len(r.a.due(depth{r.w})) == 0 {
			return
		}
	}
	r.t.Fatal("replayed records stay not final")
}

// try is Get once no replay is running.
func (r *rig) try(src Source, id uint64) (Record, error) {
	rec, err := r.a.Get(context.Background(), src, id)
	if errors.Is(err, ErrReplaying) {
		r.a.wg.Wait()
		rec, err = r.a.Get(context.Background(), src, id)
	}
	return rec, err
}

// settle archives everything and lets it become final.
func (r *rig) settle() {
	r.t.Helper()
	r.step()
	r.w.deepen(10)
	r.step()
}

// wipe is a relayer whose store and published files are lost.
func (r *rig) wipe() {
	r.t.Helper()
	r.st = openStore(r.t)
	var err error
	r.pub, err = publish.New(fastDir(r.t), 31337, bridgeKey)
	must(r.t, err)
	r.open()
}

func (r *rig) leaf(rec Record) [32]byte {
	r.t.Helper()
	h, err := rec.Leaf(bridgeKey)
	must(r.t, err)
	return h
}

func (r *rig) get(src Source, id uint64) Record {
	r.t.Helper()
	rec, err := r.try(src, id)
	if errors.Is(err, ErrNotFinal) { // a replayed record becomes final at the next Step
		r.drain()
		rec, err = r.try(src, id)
	}
	must(r.t, err)
	if rec.ID != id || rec.Source != src || !rec.Final {
		r.t.Fatalf("%s %d: %+v", src, id, rec)
	}
	return rec
}

func burns(w *world, n int) {
	for i := range n {
		w.call("burnForEvm", str(strconv.Itoa(1+i)))
	}
}

func TestArchiveStoresAtFirstSight(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	for range 12 {
		burns(r.w, 50) // about a minute for 600
		r.step()
	}
	r.w.deepen(10)
	r.step()
	if len(r.w.state.Burns) != 512 {
		t.Fatalf("the source keeps %d", len(r.w.state.Burns))
	}
	for id := range uint64(600) {
		_, _, final, ok, err := r.st.Record("burns", id)
		must(t, err)
		f, published, err := r.pub.GetArchive("burns", id)
		must(t, err)
		if !ok || !final || !published || f.ID != id {
			t.Fatalf("burn %d: stored %v final %v published %v", id, ok, final, published)
		}
	}
	if r.w.engines != 0 {
		t.Error("replayed, though every record was seen")
	}
	if rec := r.get(Burns, 3); rec.Burn == nil || rec.Burn.Amount != 1003 {
		t.Errorf("burn 3: %+v", rec)
	}
}

func TestArchiveNeitherServesNorPublishesBeforeDepth(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 1)
	r.step()
	_, seq, final, ok, err := r.st.Record("burns", 0)
	must(t, err)
	if !ok || final || seq != r.w.head {
		t.Fatalf("first sight: ok %v final %v seq %d head %d", ok, final, seq, r.w.head)
	}
	if _, published, _ := r.pub.GetArchive("burns", 0); published {
		t.Error("published at first sight")
	}
	if _, err := r.a.Get(context.Background(), Burns, 0); !errors.Is(err, ErrNotFinal) {
		t.Errorf("Get: %v", err)
	}
	r.w.deepen(9)
	r.step()
	if _, err := r.a.Get(context.Background(), Burns, 0); !errors.Is(err, ErrNotFinal) {
		t.Errorf("9 blocks deep: %v", err)
	}
	r.w.deepen(1)
	r.step()
	r.get(Burns, 0)
	if _, err := r.a.Get(context.Background(), Burns, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("a burn that does not exist: %v", err)
	}
	if r.w.engines != 0 {
		t.Error("replayed for a record that does not exist yet")
	}
}

// Until a record is final, a changed block may give its id to another record.
func TestArchiveReplacesARecordThatChangedBeforeItWasDeep(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 1)
	r.step()
	r.w.state.Burns[0].Amount = 77
	r.w.deepen(10)
	r.step()
	if _, _, final, _, _ := r.st.Record("burns", 0); final {
		t.Fatal("the changed record is final at once")
	}
	r.w.deepen(10)
	r.step()
	if rec := r.get(Burns, 0); rec.Burn.Amount != 77 {
		t.Errorf("%+v", rec.Burn)
	}
}

func TestArchiveBurstBetweenTwoStepsComesFromTheReplay(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 700)
	r.w.nextHour()
	r.settle()
	for _, id := range []uint64{0, 100, 187, 188, 699} {
		if rec := r.get(Burns, id); rec.Burn.ID != id || uint64(rec.Burn.Amount) != 1000+id {
			t.Errorf("burn %d: %+v", id, rec.Burn)
		}
	}
}

func TestArchiveRefusesRecordReplayDisagrees(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 520)
	r.w.nextHour()
	replayed, err := r.a.replayer.Replay(context.Background(), r.w.contract, func(s ReplayState) bool {
		return s.Transactions() == 5 // the deploy and four burns
	})
	must(t, err)
	l, err := replayed.Burns(context.Background(), 3, 1)
	must(t, err)
	original := l[0]
	replayed.Close()

	altered := original
	altered.Amount++
	r.urls = []string{"https://bad.example", "https://good.example"}
	r.peers.serve(t, r.urls[0], Burns, 3, altered)
	r.peers.serve(t, r.urls[1], Burns, 3, original)
	r.w.deepen(10)
	r.step() // the depth of the relayer
	rec := r.get(Burns, 3)
	if *rec.Burn != original {
		t.Errorf("got %+v", rec.Burn)
	}

	// no good peer: the replayed record, not a gap
	r.wipe()
	r.urls = r.urls[:1]
	r.peers.serve(t, r.urls[0], Burns, 3, altered)
	r.a.depth = depth{r.w}
	r.alarms = nil
	rec = r.get(Burns, 3)
	if *rec.Burn != original || !slices.Contains(r.alarms, AlarmPeerRecord) || slices.Contains(r.alarms, AlarmArchiveGap) {
		t.Errorf("got %+v, alarms %v", rec.Burn, r.alarms)
	}
}

// rebuilt wipes the relayer and rebuilds ids from..to of src, which must give the leaves archived before.
func rebuilt(r *rig, src Source, from, to uint64) []Record {
	r.t.Helper()
	want := map[uint64][32]byte{}
	for id := from; id <= to; id++ {
		rec, err := r.try(src, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		must(r.t, err)
		want[id] = r.leaf(rec)
	}
	r.wipe()
	got, err := r.a.Rebuild(context.Background(), src, from, to)
	must(r.t, err)
	if len(got) != len(want) || len(want) == 0 {
		r.t.Fatalf("%d records rebuilt, %d were archived", len(got), len(want))
	}
	for _, rec := range got {
		if r.leaf(rec) != want[rec.ID] {
			r.t.Fatalf("%s %d: another leaf", src, rec.ID)
		}
	}
	return got
}

// archived steps after every batch, so that the whole history is archived at first sight.
func archived(r *rig, batches int, batch func(i int)) {
	for i := range batches {
		batch(i)
		r.step()
	}
	r.w.nextHour()
	r.settle()
}

func TestRebuildBurnsFromCallHistory(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(int) { burns(r.w, 100) })
	rebuilt(r, Burns, 0, 599) // 0..87 left Token; the rest overlaps what Token keeps
}

func TestRebuildCreditsFromCallHistory(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(i int) {
		for range 40 {
			r.w.call("toExchange", str("1"))
			r.w.call("relayOrder")
			r.w.call("slice")
		}
	})
	got := rebuilt(r, Credits, 0, 599)
	kinds := map[uint8]bool{}
	for _, rec := range got[:3] {
		kinds[rec.Credit.Kind] = true
	}
	if len(got) != 600 || len(kinds) != 3 {
		t.Errorf("%d credits, kinds %v", len(got), kinds)
	}
}

func TestRebuildDebitsFromCallHistory(t *testing.T) {
	r := newRig(t, cert.TargetExchange)
	archived(r, 8, func(int) {
		for range 10 {
			r.w.call("debit", str("7"))
		}
	})
	rebuilt(r, Debits, 0, 559)
}

func TestRebuildOrdersFromCallHistory(t *testing.T) {
	r := newRig(t, cert.TargetMint)
	mint := func(id int) { r.w.call("mint", str(strconv.Itoa(id)+"|x")) }
	// deposit ids are not minted in order
	for i := range 11 {
		for j := range 100 {
			mint(100*i + 99 - j)
		}
		r.step()
	}
	r.w.nextHour()
	r.settle()
	rebuilt(r, Orders, 30, 60) // beyond Mint's 1,024
}

func TestRebuildFalseClaimsFromCallHistory(t *testing.T) {
	r := newRig(t, cert.TargetCustody)
	archived(r, 6, func(int) {
		for range 50 {
			r.w.call("proveFalseSignature")
		}
	})
	rebuilt(r, FalseClaims, 0, 299)
}

func TestRebuildStartsAtACheckpointBeforeTheRecords(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	r.a.replayer.every = 100
	for range 6 {
		r.w.hours(1)
		burns(r.w, 100)
		r.step() // archives the snapshot of the hour
	}
	r.w.nextHour()
	r.settle()
	_, err := r.a.Rebuild(context.Background(), Burns, 0, 500) // leaves checkpoints on the way
	must(t, err)
	r.w.executed = nil
	got, err := r.a.Rebuild(context.Background(), Burns, 450, 460)
	must(t, err)
	if len(got) != 11 || len(r.w.executed) >= 250 {
		t.Errorf("%d records, %d transactions executed of 600", len(got), len(r.w.executed))
	}
}

func TestRebuildOfARecordThatDoesNotExist(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 3)
	r.w.nextHour()
	got, err := r.a.Rebuild(context.Background(), Burns, 1, 5)
	if !errors.Is(err, ErrNotFound) || got != nil {
		t.Fatalf("got %d records, %v", len(got), err)
	}
}

// Nothing above the last id asked is collected, compared or stored.
func TestRebuildStopsAtTheLastIDAsked(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(int) { burns(r.w, 100) })
	// what lies outside the range is not looked at
	r.w.state.Burns[len(r.w.state.Burns)-1].Amount++
	r.urls = []string{"https://bad.example"}
	r.peers.serve(t, r.urls[0], Burns, 200, contracts.BurnRecord{ID: 200, Amount: 1})
	r.wipe()
	got, err := r.a.Rebuild(context.Background(), Burns, 0, 10)
	must(t, err)
	if len(got) != 11 {
		t.Errorf("%d records, want 11", len(got))
	}
	for _, id := range []uint64{11, 99, 599} {
		if _, _, _, ok, err := r.st.Record("burns", id); err != nil || ok {
			t.Errorf("burn %d stored (%v)", id, err)
		}
	}
}

func TestRebuildMismatchAlarm(t *testing.T) {
	cases := map[string]func(r *rig){
		"a record the source keeps": func(r *rig) { r.w.state.Burns[2].Amount++ }, // burn 90: the first kept is 88
		"a record the contract never made": func(r *rig) {
			r.w.state.Burns = r.w.state.Burns[:len(r.w.state.Burns)-1]
			r.w.state.NextBurn-- // the next id says what the contract made: it drops old records
		},
		"the own archive": func(r *rig) {
			rec := *r.get(Burns, 3).Burn
			rec.Amount++
			r.wipe()
			data, err := json.Marshal(rec)
			must(r.t, err)
			must(r.t, r.st.PutRecord("burns", 3, data, 1, true))
		},
		"a replay that gives another record": func(r *rig) {
			r.wipe()
			r.w.tamperReplay = func(s *fakeState) {
				if len(s.Burns) > 0 {
					s.Burns[len(s.Burns)-1].Amount++
				}
			}
		},
	}
	for name, alter := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, cert.TargetToken)
			archived(r, 6, func(int) { burns(r.w, 100) })
			alter(r)
			r.alarms = nil
			last := uint64(100)
			if name == "a record the contract never made" {
				last = 599
			}
			got, err := r.a.Rebuild(context.Background(), Burns, 0, last)
			if !errors.Is(err, ErrRebuildMismatch) || got != nil {
				t.Fatalf("got %d records, %v", len(got), err)
			}
			if !slices.Contains(r.alarms, AlarmRebuildMismatch) {
				t.Errorf("alarms %v", r.alarms)
			}
		})
	}
}

func TestArchiveGapOnlyWhenHistoryUnreadable(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	archived(r, 6, func(int) { burns(r.w, 100) })
	r.wipe()
	r.a.depth = depth{r.w}
	// readable: the record comes from the replay
	r.get(Burns, 3)

	for name, breakIt := range map[string]func(){
		"TransactionsGet":  func() { r.w.txsErr = errors.New("down") },
		"SmartContractGet": func() { r.w.codeErr = errors.New("down") },
		"a pruned node":    func() { r.w.pruned = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			r.wipe()
			r.a.depth = depth{r.w}
			r.w.txsErr, r.w.codeErr, r.w.pruned, r.alarms = nil, nil, 0, nil
			breakIt()
			// a peer alone is not enough: nothing confirms its copy
			r.urls = []string{"https://peer.example"}
			r.peers.serve(t, r.urls[0], Burns, 3, contracts.BurnRecord{ID: 3})
			_, err := r.try(Burns, 3)
			if !errors.Is(err, ErrArchiveGap) || !slices.Contains(r.alarms, AlarmArchiveGap) {
				t.Errorf("got %v, alarms %v", err, r.alarms)
			}
		})
	}
}

// ---- the sources without replay ----------------------------------------------------------------------------

type liveTally struct {
	contracts.Tally
	periods *[]contracts.DigestPeriod
}

func (l liveTally) Digests(context.Context) (contracts.DigestsState, error) {
	return contracts.DigestsState{Periods: *l.periods}, nil
}

type liveRegistry struct {
	contracts.Registry
	nonce *uint64
}

func (l liveRegistry) CopySet(context.Context, int64) (contracts.CopySet, error) {
	return contracts.CopySet{Nonce: *l.nonce, Members: []cert.Member{{}}}, nil
}

func (l liveRegistry) SignerSetRecord(_ context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	return contracts.SetRecord{Nonce: uint64(nonce), Kept: true, Hash: [32]byte{byte(nonce + 1)}}, true, nil
}

func TestArchiveDigestsAndSignerSets(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	periods := []contracts.DigestPeriod{{Period: 7}}
	nonce := uint64(1)
	ten := contracts.Ten{Tally: liveTally{periods: &periods}, Registry: liveRegistry{nonce: &nonce}}
	r.a = New(r.st, r.pub, r.peers, func() contracts.Ten { return ten }, Options{Chain: r.w, Bridge: bridgeKey})
	r.settle()
	for id := range uint64(2) {
		if rec := r.get(SignerSets, id); rec.Set == nil || rec.Set.Nonce != id {
			t.Errorf("set %d: %+v", id, rec)
		}
	}
	// the newest period still takes submissions: not final
	if _, err := r.a.Get(context.Background(), Digests, 7); !errors.Is(err, ErrNotFinal) {
		t.Errorf("open period: %v", err)
	}
	periods = []contracts.DigestPeriod{{Period: 7, Accepted: [32]byte{1}, HasAccepted: true}, {Period: 8}}
	nonce = 2
	r.settle()
	r.w.deepen(10)
	r.step()
	if rec := r.get(Digests, 7); rec.Digest == nil || !rec.Digest.HasAccepted {
		t.Errorf("period 7: %+v", rec.Digest)
	}
	r.get(SignerSets, 2)
}

// agedRegistry keeps its sets as Registry does: the newest 64 in full, of the 256 before them the hash alone.
type agedRegistry struct {
	contracts.Registry
	nonce *uint64
	reads *int
}

func (l agedRegistry) CopySet(context.Context, int64) (contracts.CopySet, error) {
	return contracts.CopySet{Nonce: *l.nonce, Members: []cert.Member{{}}}, nil
}

func (l agedRegistry) SignerSetRecord(_ context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	*l.reads++
	n := uint64(nonce)
	if n > *l.nonce || n+64+256 <= *l.nonce {
		return contracts.SetRecord{}, false, nil
	}
	return contracts.SetRecord{Nonce: n, Kept: n+64 > *l.nonce, Hash: [32]byte{byte(n + 1)}}, true, nil
}

// A store that begins when Registry has dropped old sets does not read every nonce again in every Step.
func TestSignerSetCursorPassesTheSetsRegistryNoLongerKeeps(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	nonce, reads := uint64(500), 0
	ten := contracts.Ten{Registry: agedRegistry{nonce: &nonce, reads: &reads}}
	r.a = New(r.st, r.pub, r.peers, func() contracts.Ten { return ten }, Options{Chain: r.w, Bridge: bridgeKey})
	r.settle()
	r.w.deepen(10)
	r.step()
	if cur, err := r.st.Cursor(cursorName(SignerSets)); err != nil || cur != 501 {
		t.Fatalf("cursor %d, %v", cur, err)
	}
	for _, id := range []uint64{437, 500} {
		if rec := r.get(SignerSets, id); rec.Set == nil || rec.Set.Nonce != id {
			t.Errorf("set %d: %+v", id, rec)
		}
	}
	reads = 0
	r.step()
	if reads > 2 {
		t.Errorf("%d sets read in a Step with nothing new", reads)
	}
	// and one whose cursor stopped among sets that have left since
	must(t, r.st.SetCursor(cursorName(SignerSets), 300))
	nonce = 520
	r.settle()
	r.w.deepen(10)
	r.step()
	if cur, _ := r.st.Cursor(cursorName(SignerSets)); cur != 521 {
		t.Errorf("cursor %d", cur)
	}
}

func TestGetWithoutTheContractIsAnError(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	if _, err := r.a.Get(context.Background(), Debits, 0); err == nil {
		t.Fatal("no error")
	}
}

// hangingPeers never answers for the bases of hang.
type hangingPeers struct {
	*fakePeers
	hang func(base string) bool
}

func (p hangingPeers) Archive(ctx context.Context, base, source string, id uint64) (publish.ArchiveFile, error) {
	if p.hang(base) {
		<-ctx.Done()
		return publish.ArchiveFile{}, ctx.Err()
	}
	return p.fakePeers.Archive(ctx, base, source, id)
}

// 40 of 63 peers hang: a record taken from the history waits for them once, not once each, and the copy of a peer
// that answers is still compared.
func TestHangingPeersDoNotStallGet(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 520)
	r.w.nextHour()
	r.w.deepen(10)
	for i := range 63 {
		r.urls = append(r.urls, "https://peer"+strconv.Itoa(i)+".example")
	}
	r.peers.serve(t, r.urls[62], Burns, 3, contracts.BurnRecord{ID: 3, Amount: 1})
	r.a.peers = hangingPeers{r.peers, func(base string) bool { return slices.Index(r.urls, base) < 40 }}
	r.step()
	r.wipe()
	r.a.peers = hangingPeers{r.peers, func(base string) bool { return slices.Index(r.urls, base) < 40 }}
	r.a.depth = depth{r.w}
	r.alarms = nil
	start := time.Now()
	r.get(Burns, 3)
	if took := time.Since(start); took > 9*time.Second || !slices.Contains(r.alarms, AlarmPeerRecord) {
		t.Fatalf("took %v, alarms %v", took, r.alarms)
	}
}

// oddRegistry gives one answer that does not show the set of nonce.
type oddRegistry struct {
	liveRegistry
	missing *int64
}

func (l oddRegistry) SignerSetRecord(ctx context.Context, nonce int64) (contracts.SetRecord, bool, error) {
	if nonce == *l.missing {
		return contracts.SetRecord{}, false, nil
	}
	return l.liveRegistry.SignerSetRecord(ctx, nonce)
}

// Review of the night's fixes, M-2: the newest 64 sets Registry always keeps, so one of them that is not shown is not
// passed for ever.
func TestSignerSetCursorStopsAtARecentSetThatIsNotShown(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	nonce, missing := uint64(70), int64(7) // 7 is the oldest of the 64 kept at nonce 70
	ten := contracts.Ten{Registry: oddRegistry{liveRegistry{nonce: &nonce}, &missing}}
	r.a = New(r.st, r.pub, r.peers, func() contracts.Ten { return ten }, Options{Chain: r.w, Bridge: bridgeKey})
	r.settle()
	r.w.deepen(10)
	r.step()
	if cur, err := r.st.Cursor(cursorName(SignerSets)); err != nil || cur != 7 {
		t.Fatalf("cursor %d, %v", cur, err)
	}
	missing = -1
	r.settle()
	r.w.deepen(10)
	r.step()
	if cur, _ := r.st.Cursor(cursorName(SignerSets)); cur != 71 {
		t.Errorf("cursor %d", cur)
	}
	r.get(SignerSets, 7)
}

// One replay gives every order that left Mint from the one asked for on; an id without an order is told apart.
func TestOneReplayGivesTheEvictedOrders(t *testing.T) {
	r := newRig(t, cert.TargetMint)
	for i := range 12 {
		for j := range 100 {
			if id := 100*i + j; id != 40 {
				r.w.call("mint", str(strconv.Itoa(id)+"|x"))
			}
		}
		r.step()
	}
	r.w.nextHour()
	r.settle()
	r.wipe()
	_, err := r.try(Orders, 30)
	if err != nil && !errors.Is(err, ErrNotFinal) {
		t.Fatal(err)
	}
	for id := uint64(31); id < 100; id++ {
		if _, err := r.a.Get(context.Background(), Orders, id); errors.Is(err, ErrReplaying) && id != 40 {
			t.Fatal("another replay for order", id)
		}
	}
	if _, err := r.try(Orders, 40); !errors.Is(err, ErrNotFound) {
		t.Fatal("an order never made:", err)
	}
	r.drain()
	if rec, err := r.try(Orders, 99); err != nil || rec.Order == nil || rec.Order.DepositID != 99 {
		t.Fatal(rec.Order, err)
	}
}

// Final gives what is stored as final and reads nothing from any chain.
func TestArchiveFinalIsStoredAndFinalOnly(t *testing.T) {
	r := newRig(t, cert.TargetToken)
	burns(r.w, 1)
	r.step()
	if _, ok, err := r.a.Final(Burns, 0); ok || err != nil {
		t.Fatalf("at first sight: %v %v", ok, err)
	}
	r.w.deepen(10)
	r.step()
	rec, ok, err := r.a.Final(Burns, 0)
	if !ok || err != nil || rec.Burn == nil || !rec.Final {
		t.Fatalf("deep: %v %v %+v", ok, err, rec)
	}
	if _, ok, err := r.a.Final(Burns, 1); ok || err != nil {
		t.Fatalf("none: %v %v", ok, err)
	}
}
