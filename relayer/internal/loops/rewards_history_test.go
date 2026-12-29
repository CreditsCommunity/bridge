package loops_test

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// restart is the relayer's process begun again over the same store and node: nothing in memory is kept.
func (e *env) restart() {
	o := e.L
	e.L = &loops.Env{Self: o.Self, Ten: e.Ten, Chain: o.Chain,
		Watch:   credits.NewWatch(o.Chain, e.Store, 10, 100, e.W.Clock.Now),
		Polygon: o.Polygon, Vault: o.Vault, Submitter: o.Submitter, Pipe: e.Pipe, Store: e.Store, Pub: o.Pub, Peers: o.Peers,
		Signer: o.Signer, Clock: o.Clock, Rand: o.Rand, Faults: o.Faults, Cfg: o.Cfg,
		HistoryPages: o.HistoryPages, HistoryRows: o.HistoryRows}
}

// readTo is the block of the last row of history key read.
func (e *env) readTo(t *testing.T, key string) int64 {
	t.Helper()
	raw, _, err := e.Store.Report(key)
	must(t, err)
	var s struct {
		Now struct{ Last struct{ ID credits.TxID } }
	}
	if len(raw) > 0 {
		must(t, json.Unmarshal(raw, &s))
	}
	return s.Now.Last.ID.Seq
}

// shownChain shows a contract's history without the rows hide picks.
type shownChain struct {
	credits.Chain
	hide func(credits.ContractTx) bool
}

func (c shownChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	var all []credits.ContractTx
	for off := int64(0); ; off += 100 {
		rows, err := c.Chain.ContractTxs(ctx, contract, off, 100)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < 100 {
			break
		}
	}
	all = slices.DeleteFunc(all, c.hide)
	from := min(offset, int64(len(all)))
	return all[from:min(from+limit, int64(len(all)))], nil
}

// mintedEpoch is a cluster whose Mint closed epoch 0, with what Mint shows of it.
func mintedEpoch(t *testing.T) (c *cluster, source string) {
	t.Helper()
	c = newCluster(t, 3)
	for range 5 {
		c.mint(t, 100_000_000)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	// a report of a signature already in the record: the call that closes the epoch
	s := c.W.Sign(c.W.MintFact(5-1), 0, 1, 2)
	_, err := c.W.Mint(0).ReportMintSigs(ctx, s.Fact, s.Sigs)
	must(t, err)
	source, err = c.W.Mint(0).Participation(ctx, 0)
	must(t, err)
	if source == "" {
		t.Fatal("not closed")
	}
	deepen(c.W)
	return c, source
}

// steps runs ParticipationStep, two rows a step, until the Mint participation is signed; each is after between.
func (c *cluster) signMintInSteps(t *testing.T, e *env, between func(step int)) (payload string, steps int) {
	t.Helper()
	for steps = 1; steps < 400; steps++ {
		e.run(t, participate)
		if p, ok := c.signed(t, e.I, cert.Participation, "0:9"); ok {
			return p, steps
		}
		c.W.AdvanceCreditsBlocks(1)
		between(steps)
	}
	t.Fatalf("not signed, alarms %v", e.L.Alarms)
	return "", 0
}

func TestMintHistoryAcrossStepsAndRestarts(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 4, 2
	restarts := 0
	payload, steps := c.signMintInSteps(t, e, func(step int) {
		if step%3 == 0 {
			e.restart()
			restarts++
		}
	})
	if !strings.HasSuffix(source, "|"+payload) || steps < 5 || restarts == 0 || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("%q of %q in %d steps, %d restarts", payload, source, steps, restarts)
	}
}

// mintCounts are the mints of the Mint history as read, in all and of epoch 0.
func (e *env) mintCounts(t *testing.T) (all, epoch uint64) {
	t.Helper()
	raw, _, err := e.Store.Report("rewards-inputs/mint")
	must(t, err)
	var s struct {
		Now struct {
			Counts map[string]uint64
			Mint   map[uint64]struct{ Expected uint64 }
		}
	}
	must(t, json.Unmarshal(raw, &s))
	return s.Now.Counts["mints"], s.Now.Mint[0].Expected
}

// Rows below the one reached change with a replaced block: what was read from there on is read again, from the state
// kept before it.
func TestHistoryRewindsAfterAReplacedBlock(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.mint(t, 100_000_000)
	c.mint(t, 100_000_000)
	e := c.Envs[0]
	e.run(t, participate)
	if all, epoch := e.mintCounts(t); all != 2 || epoch != 2 {
		t.Fatal(all, epoch)
	}
	kept := e.readTo(t, "rewards-inputs/mint")
	id := c.mint(t, 100_000_000)
	signed := c.W.Sign(c.W.MintFact(id), 0, 1, 2)
	_, err := c.W.Mint(0).ReportMintSigs(ctx, signed.Fact, signed.Sigs)
	must(t, err)
	c.W.AdvanceCreditsBlocks(12)
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	third := rows[slices.IndexFunc(rows, func(r credits.ContractTx) bool { return r.Method == "mint" })]
	// at first the node shows a chain without the third mint
	chain := e.L.Chain
	e.L.Chain = shownChain{chain, func(r credits.ContractTx) bool { return r.ID == third.ID || r.StartTx == third.ID }}
	e.L.ResetMintPace()
	e.run(t, participate)
	last := e.readTo(t, "rewards-inputs/mint")
	if all, _ := e.mintCounts(t); all != 2 || last <= third.ID.Seq || kept >= third.ID.Seq {
		t.Fatal(all, kept, third.ID.Seq, last)
	}
	e.L.Chain = chain
	c.W.ReplaceCreditsBlock(third.ID.Seq)
	e.run(t, participate)
	if all, epoch := e.mintCounts(t); all != 3 || epoch != 3 {
		t.Fatalf("%d mints, %d of the epoch: not read again from the replaced block", all, epoch)
	}
}

// A history that no longer shows the row reached is read again.
func TestHistoryThatLostTheRowReached(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 4, 2
	var gone credits.TxID
	chain := e.L.Chain
	payload, _ := c.signMintInSteps(t, e, func(step int) {
		if step == 3 {
			last := e.readTo(t, "rewards-inputs/mint")
			// its state row is the anchor after a step: hide it once
			e.L.Chain = shownChain{chain, func(r credits.ContractTx) bool {
				return r.Kind == credits.KindState && r.ID.Seq == last && gone == (credits.TxID{})
			}}
		}
		if step == 6 {
			e.L.Chain = chain
		}
	})
	if !strings.HasSuffix(source, "|"+payload) {
		t.Fatalf("%q of %q", payload, source)
	}
}

func TestPayoutFromAHistoryLongerThanAStep(t *testing.T) {
	t.Parallel()
	c := closed(t)
	e := c.Envs[1]
	e.L.HistoryRows, e.L.HistoryPages = 3, 2
	want, _, err := c.W.Rewards(0).Payout(ctx, 0, 0)
	must(t, err)
	for step := 1; step < 200; step++ {
		e.run(t, loops.PayoutStep)
		if got, ok := c.signed(t, 1, cert.Payout, "0:0"); ok {
			if got != want || step < 5 {
				t.Fatalf("%q after %d steps", got, step)
			}
			return
		}
		c.W.AdvanceCreditsBlocks(1)
		e.restart()
	}
	t.Fatalf("not signed, alarms %v", e.L.Alarms)
}

type otherParams struct{ contracts.Rewards }

func (p otherParams) Params(ctx context.Context) (map[string]string, error) {
	out, err := p.Rewards.Params(ctx)
	if err == nil {
		out["ownerShare"] = "0.600000"
	}
	return out, err
}

type otherSet struct{ contracts.Rewards }

func (p otherSet) CopySet(ctx context.Context, nonce int64) (contracts.CopySet, error) {
	s, err := p.Rewards.CopySet(ctx, nonce)
	s.Nonce++
	return s, err
}

func TestPayoutNotAtHand(t *testing.T) {
	t.Parallel()
	c := closed(t)
	e := c.Envs[1]
	chain, rewards := e.L.Chain, e.L.Ten.Rewards
	method := func(name string) func(credits.ContractTx) bool {
		return func(r credits.ContractTx) bool { return r.Method == name }
	}
	participationRow := func(r credits.ContractTx) bool {
		return r.Method == "relay" && r.Params[0].VString != nil && *r.Params[0].VString == "Participation"
	}
	statusRow := func(r credits.ContractTx) bool {
		return r.Method == "relay" && r.Params[0].VString != nil && *r.Params[0].VString == "RelayerStatus"
	}
	for name, break_ := range map[string]func(){
		"a participation missing": func() { e.L.Chain = shownChain{chain, participationRow} },
		"a status missing":        func() { e.L.Chain = shownChain{chain, statusRow} },
		"no closing call":         func() { e.L.Chain = shownChain{chain, method("closeAccounting")} },
		"another ownerShare":      func() { e.L.Ten.Rewards = otherParams{rewards} },
		"another set":             func() { e.L.Ten.Rewards = otherSet{rewards} },
		"not read to its end":     func() { e.L.HistoryRows, e.L.HistoryPages = 2, 1 },
	} {
		must(t, e.Store.DeleteReport("rewards-inputs/rewards"))
		e.L.Chain, e.L.Ten.Rewards, e.L.HistoryRows, e.L.HistoryPages = chain, rewards, 0, 0
		break_()
		e.L.Alarms = nil
		e.run(t, loops.PayoutStep)
		deepen(c.W)
		e.run(t, loops.PayoutStep)
		if _, ok := c.signed(t, 1, cert.Payout, "0:0"); ok || alarmed(e, loops.AlarmPayoutDiffers) {
			t.Fatalf("%s: signed %v, alarms %v", name, ok, e.L.Alarms)
		}
	}
	// with everything at hand it is signed
	must(t, e.Store.DeleteReport("rewards-inputs/rewards"))
	e.L.Chain, e.L.Ten.Rewards, e.L.HistoryRows, e.L.HistoryPages = chain, rewards, 0, 0
	e.twice(t, loops.PayoutStep)
	if _, ok := c.signed(t, 1, cert.Payout, "0:0"); !ok {
		t.Fatalf("not signed, alarms %v", e.L.Alarms)
	}
}

// oneDonorEach gives each member one delegator of 100 CS, the same for all.
func oneDonorEach(c *cluster) {
	for _, id := range c.W.Identities[:3] {
		c.W.SetDelegations(id.NodeWallet, []credits.Delegation{delegation(1, 100, c.W.NowMs()/1000+365*86400)})
	}
}

// signedPayout closes epoch 0 (all three sources in, everyone at 100) and returns the shares of the Payout relayer 1
// signs, which must be getPayout's.
func (c *cluster) signedPayout(t *testing.T, at time.Duration) map[string]uint64 {
	t.Helper()
	advanceTo(t, c.W, 1, at)
	sourcesIn(t, c.W, []uint64{100, 100, 100}, allSources...)
	c.pipe(t)
	c.Envs[0].closeAfterDelay(t)
	deepen(c.W)
	e := c.Envs[1]
	e.twice(t, loops.PayoutStep)
	want, ok, err := c.W.Rewards(0).Payout(ctx, 0, 0)
	must(t, err)
	got, signed := c.signed(t, 1, cert.Payout, "0:0")
	if !ok || !signed || got != want {
		t.Fatalf("signed %q, Rewards %q, alarms %v", got, want, e.L.Alarms)
	}
	out := map[string]uint64{}
	for _, row := range strings.Split(got, ",") {
		w, v, _ := strings.Cut(row, ":")
		n, err := strconv.ParseUint(v, 10, 64)
		must(t, err)
		out[w] = n
	}
	return out
}

// Epoch 0 is split with the ownerShare in force when it ended (0.5): a raise takes 7 days, so it falls due in epoch 1
// at the earliest, and neither it nor a cut decided after the end reaches back, though both are in force at the close.
func TestOwnerShareRaiseAndCutInThePayout(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		value   string
		decided time.Duration // after the genesis
		cut     string        // decided 90 minutes into epoch 1, when value is in force
		close   time.Duration // after the start of epoch 1
		owner   uint64        // of each member's 333,333,333
	}{
		"raise fallen due after the end, in force at the close": {"0.600000", time.Hour, "", 2 * time.Hour, 166_666_666},
		"raise not yet due":           {"0.600000", 3 * time.Hour, "", 2 * time.Hour, 166_666_666},
		"raise and cut after the end": {"0.700000", time.Hour, "0.550000", 2 * time.Hour, 166_666_666},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			oneDonorEach(c)
			advanceTo(t, c.W, 0, time.Minute)
			for _, e := range c.Envs {
				e.run(t, loops.PayeesStep)
			}
			advanceTo(t, c.W, 0, x.decided)
			decide(t, c.W, 1, x.value)
			if x.cut != "" {
				advanceTo(t, c.W, 1, 90*time.Minute)
				decide(t, c.W, 2, x.cut)
			}
			got := c.signedPayout(t, x.close)
			// the one donor of all three gets the three rests, each member its owner share
			cs, donor := base58Of(c.W.Identities[0].CsReturn), base58Of(delegation(1, 0, 0).From)
			if got[cs] != x.owner || got[donor] != 3*(333_333_333-x.owner) {
				t.Fatalf("owner %d donor %d: %v", got[cs], got[donor], got)
			}
		})
	}
}

// A member removed and added again during the epoch is new: it is not paid.
func TestRemovedMemberLosesItsTenure(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	oneDonorEach(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	advanceTo(t, c.W, 0, time.Hour)
	// set 1 leaves the third out, set 2 takes it back
	relayRewards(t, c.W, c.W.SignerSetFact(1, []int{0, 1}, false), 0, 1, 2)
	advanceTo(t, c.W, 0, 2*time.Hour)
	relayRewards(t, c.W, c.W.SignerSetFact(2, []int{0, 1, 2}, false), 0, 1)
	got := c.signedPayout(t, 2*time.Hour)
	if _, paid := got[base58Of(c.W.Identities[2].CsReturn)]; paid {
		t.Fatalf("the member taken back is paid: %v", got)
	}
	// two eligible, 500,000,000 each, 50 % to each and the rest to the donor
	if got[base58Of(c.W.Identities[0].CsReturn)] != 250_000_000 || got[base58Of(delegation(1, 0, 0).From)] != 500_000_000 {
		t.Fatalf("%v", got)
	}
}

// The notes of certificates of old epochs and of closed mint records are dropped.
func TestRewardNotesPruned(t *testing.T) {
	t.Parallel()
	c, _ := mintedEpoch(t)
	e := c.Envs[0]
	e.twice(t, participate)
	has := func(key string) bool {
		_, ok, err := e.Store.Report(key)
		must(t, err)
		return ok
	}
	if !has("rewards/seen/participation/0:9") {
		t.Fatal("no note")
	}
	advanceTo(t, c.W, 4, time.Hour)
	e.run(t, participate)
	if has("rewards/seen/participation/0:9") {
		t.Fatal("kept")
	}
}

// Rows added between steps push the row reached further down than a page: it is found again and nothing is read twice.
func TestMintHistoryGrowingBetweenSteps(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 4, 6
	more := c.W.Sign(c.W.MintFact(0), 0, 1, 2)
	grow := func(n int) {
		for range n {
			_, err := c.W.Mint(0).ReportMintSigs(ctx, more.Fact, more.Sigs)
			must(t, err)
		}
	}
	payload, _ := c.signMintInSteps(t, e, func(step int) {
		if step <= 2 {
			grow(6) // twelve rows, three pages
		}
	})
	if all, _ := e.mintCounts(t); !strings.HasSuffix(source, "|"+payload) || all != 5 {
		t.Fatalf("%d mints, %q of %q", all, payload, source)
	}
}

// cutChain is a node that answers only so many pages of a contract's history in a step, and fails the next.
type cutChain struct {
	credits.Chain
	left *int
}

func (c cutChain) ContractTxs(ctx context.Context, contract [32]byte, offset, limit int64) ([]credits.ContractTx, error) {
	if *c.left <= 0 {
		return nil, context.DeadlineExceeded
	}
	*c.left--
	return c.Chain.ContractTxs(ctx, contract, offset, limit)
}

// Review F3-9: a history pass in which one page failed (the step's time ended) dropped everything the step had read:
// on a node too slow for the whole pass in one step the reading never moved.
func TestHistoryKeepsWhatACutPassRead(t *testing.T) {
	t.Parallel()
	c, source := mintedEpoch(t)
	e := c.Envs[0]
	e.L.HistoryRows, e.L.HistoryPages = 4, 20
	left := 0
	e.L.Chain = cutChain{e.L.Chain, &left}
	for step := 0; step < 400; step++ {
		left = 3
		e.freshEpoch(t)
		_ = participate(ctx, e.L)
		if p, ok := c.signed(t, e.I, cert.Participation, "0:9"); ok {
			if !strings.HasSuffix(source, "|"+p) {
				t.Fatalf("%q of %q", p, source)
			}
			return
		}
		c.W.AdvanceCreditsBlocks(1)
	}
	t.Fatalf("400 steps of three pages each and Mint's history is read to block %d", e.readTo(t, "rewards-inputs/mint"))
}
