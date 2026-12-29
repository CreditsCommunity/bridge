package loops_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/archive"
	"github.com/CreditsCommunity/bridge/relayer/internal/attest"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/pipeline"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const week = 7 * 24 * time.Hour

// genesisT0 is the t0 of the world's genesis.
func genesisT0(t *testing.T, w *sim.World) int64 {
	t.Helper()
	v, err := strconv.ParseInt(w.GenesisFact().Fields[14], 10, 64)
	must(t, err)
	return v
}

// refresh is the start of a cycle: the genesis time comes from the genesis command, the watchdog holds.
func (e *env) freshEpoch(t *testing.T) {
	t.Helper()
	must(t, e.L.Refresh(ctx))
	// after a jump of the clock the head is uncertain until it is deep
	for i := 0; i < 10 && !e.L.Health.SafeToSign(e.L.Health.Head-e.L.Cfg.Credits.Confirmations); i++ {
		deepen(e.W)
		must(t, e.L.Refresh(ctx))
	}
	e.L.View.Genesis = &cert.GenesisValues{T0: uint64(genesisT0(t, e.W))}
	e.L.WatchdogOK = true
}

func (e *env) run(t *testing.T, steps ...func(context.Context, *loops.Env) error) {
	t.Helper()
	e.freshEpoch(t)
	for _, step := range steps {
		must(t, step(ctx, e.L))
	}
}

// advanceTo moves the world's clock to d after the start of epoch ep.
func advanceTo(t *testing.T, w *sim.World, ep int, d time.Duration) {
	t.Helper()
	target := genesisT0(t, w) + (time.Duration(ep)*week + d).Milliseconds()
	if wait := target - w.NowMs(); wait > 0 {
		w.Advance(time.Duration(wait) * time.Millisecond)
	}
}

// deepen makes what was just read deep.
func deepen(w *sim.World) { w.AdvanceCreditsBlocks(30) }

// twice runs step on e, lets the reading get deep and runs it again.
func (e *env) twice(t *testing.T, step func(context.Context, *loops.Env) error) {
	t.Helper()
	e.run(t, step)
	deepen(e.W)
	e.run(t, step)
}

func (c *cluster) signed(t *testing.T, i int, ty cert.Type, key string) (string, bool) {
	t.Helper()
	rec, ok, err := c.Envs[i].Store.Cert(ty, key)
	must(t, err)
	return rec.Payload, ok
}

func alarmed(e *env, name string) bool { return slices.Contains(e.L.Alarms, name) }

func mustFactOf(t *testing.T) func(cert.Fact, error) cert.Fact {
	return func(f cert.Fact, err error) cert.Fact {
		t.Helper()
		must(t, err)
		return f
	}
}

// relayRewards relays f to Rewards, signed by ids.
func relayRewards(t *testing.T, w *sim.World, f cert.Fact, ids ...int) {
	t.Helper()
	got, err := w.Rewards(0).Relay(ctx, w.Sign(f, ids...))
	must(t, err)
	// a raise waits its 7 days
	if got.Answer != "applied" && got.Answer != "pending" {
		t.Fatalf("relay %s: %+v", f.Key(), got)
	}
}

// entries are done of expected per identity.
func partRows(w *sim.World, expected uint64, done ...uint64) (out []cert.PartEntry) {
	for i, d := range done {
		out = append(out, cert.PartEntry{NodeWallet: w.Identities[i].NodeWallet, Done: d, Expected: expected})
	}
	return out
}

func payloadHashed(epoch uint64, source cert.Target, payload string) string {
	return fmt.Sprintf("%d|%d|0x%x|%s", epoch, int(source), crypto.Keccak256([]byte(payload)), payload)
}

// alterMint shows a Participation with one entry altered.
type mintContract = contracts.Mint

type alterMint struct {
	mintContract
	alter func(string) string
}

func (a alterMint) Participation(ctx context.Context, ep uint64) (string, error) {
	s, err := a.mintContract.Participation(ctx, ep)
	if err != nil || s == "" {
		return s, err
	}
	p := strings.SplitN(s, "|", 4)
	return payloadHashed(ep, cert.TargetMint, a.alter(p[3])), nil
}

// bump adds delta to the done of entry i.
func bump(payload string, i int, delta int) string {
	rows := strings.Split(payload, ",")
	p := strings.Split(rows[i], ":")
	n, _ := strconv.Atoi(p[1])
	p[1] = strconv.Itoa(n + delta)
	rows[i] = strings.Join(p, ":")
	return strings.Join(rows, ",")
}

func (c *cluster) mint(t *testing.T, amount units.CsUSDC) uint64 {
	t.Helper()
	id := c.W.Deposit([32]byte{31: 1}, amount, 0)
	c.W.Advance(10 * time.Second)
	for _, e := range c.Envs {
		must(t, e.Pipe.Sign(ctx, pipeline.Item{Fact: c.W.MintFact(id)}))
	}
	// the first in turn sends at once: here the relays go a minute after the signing, in the last block
	for _, e := range c.Envs {
		must(t, e.Pipe.Collect(ctx))
		must(t, e.Pipe.PostStep(ctx))
	}
	c.W.Advance(61 * time.Second)
	for _, e := range c.Envs {
		// the mint carries only the threshold, so that the tests have a member left to report
		full := e.Ten.Mint
		e.Ten.Mint = thresholdMint{full, len(c.Envs)/2 + 1}
		must(t, e.Pipe.SubmitStep(ctx))
		e.Ten.Mint = full
	}
	if !c.W.Minted(id) {
		t.Fatal("not minted")
	}
	return id
}

// thresholdMint sends a mint with its first n signatures.
type thresholdMint struct {
	mintAPI
	n int
}

func (m thresholdMint) Mint(ctx context.Context, f cert.Fact, sigs [][65]byte) error {
	return m.mintAPI.Mint(ctx, f, sigs[:min(m.n, len(sigs))])
}

func TestParticipationAfterEpochEndRederived(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	// the third signature comes within the 10 minutes for the first mint, after them for the second
	report := func(id uint64) {
		s := c.W.Sign(c.W.MintFact(id), 0, 1, 2)
		got, err := c.W.Mint(2).ReportMintSigs(ctx, s.Fact, s.Sigs)
		must(t, err)
		t.Log(got)
	}
	report(c.mint(t, 100_000_000))
	// a new set of the same members: the history carries it
	_, err0 := c.W.Mint(0).Relay(ctx, c.W.Sign(c.W.SignerSetFact(1, []int{0, 1, 2}, false), 0, 1, 2))
	must(t, err0)
	late := c.mint(t, 100_000_000)
	c.W.Advance(11 * time.Minute)
	report(late)
	advanceTo(t, c.W, 1, 20*time.Minute)
	// no call has closed Mint's epoch: the relayer wakes it
	c.Envs[0].run(t, participate)
	deepen(c.W)
	c.Envs[0].run(t, participate)
	source, err := c.W.Mint(0).Participation(ctx, 0)
	must(t, err)
	if source == "" {
		t.Fatal("Mint's epoch did not close")
	}
	deepen(c.W)
	c.Envs[0].twice(t, participate)
	payload, ok := c.signed(t, 0, cert.Participation, "0:9")
	if !ok || !strings.HasSuffix(source, "|"+payload) {
		t.Fatalf("signed %v %q of %q, alarms %v", ok, payload, source, c.Envs[0].L.Alarms)
	}
	own, err := loops.ParticipationPayload(cert.TargetMint, 0, c.Envs[0].Store)
	must(t, err)
	if own != payload || !strings.Contains(own, ":2:2") || !strings.Contains(own, ":1:2") {
		t.Fatalf("rebuilt %q", own)
	}
	// an altered entry is never signed
	e := c.Envs[1]
	e.L.Ten.Mint = alterMint{e.Ten.Mint, func(s string) string { return bump(s, 2, 1) }}
	e.twice(t, participate)
	e.twice(t, participate)
	if _, ok := c.signed(t, 1, cert.Participation, "0:9"); ok || !alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("an altered entry: signed %v, alarms %v", ok, e.L.Alarms)
	}
	// with the second relayer honest, a majority of 3 reaches Rewards
	e.L.Ten.Mint = e.Ten.Mint
	e.twice(t, participate)
	c.pipe(t)
	acc, err := c.W.Rewards(0).Accounting(ctx, 0)
	must(t, err)
	if acc.Sources&2 == 0 {
		t.Fatalf("source 9 not applied: %+v", acc)
	}
	// Attest's payload cannot be rebuilt: not at hand, not an alarm
	if _, err := loops.ParticipationPayload(cert.TargetAttest, 0, e.Store); !errors.Is(err, loops.ErrNotAtHand) {
		t.Fatal(err)
	}
}

// digests has every relayer submit each hour of epoch 0; in the hour odd the third submits another hash.
func digests(t *testing.T, c *cluster, odd int, observe ...*env) {
	t.Helper()
	for hour := 0; hour <= 168+3; hour++ {
		advanceTo(t, c.W, 0, time.Duration(hour)*time.Hour+time.Minute)
		// the submissions go on into the next epoch: one of them closes this one
		{
			period := uint64(c.W.NowMs() / 3_600_000)
			for i := range c.Envs {
				hash := [32]byte{1, byte(hour)}
				if i == 2 && hour == odd {
					hash[1] ^= 0xff
				}
				must(t, c.W.Tally(i).SubmitDigest(ctx, period, hash, "0.1.0"))
			}
		}
		// read after the next hour's start, when the hour before is final
		for _, e := range observe {
			e.run(t, participate)
		}
	}
}

type alterTally struct {
	contracts.Tally
	alter func(string) string
}

func (a alterTally) Participation(ctx context.Context, ep uint64) (string, error) {
	s, err := a.Tally.Participation(ctx, ep)
	if err != nil || s == "" {
		return s, err
	}
	p := strings.SplitN(s, "|", 4)
	return payloadHashed(ep, cert.TargetTally, a.alter(p[3])), nil
}

func TestDigestParticipationRederived(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	digests(t, c, 30, c.Envs[0], c.Envs[1])
	source, err := c.W.Tally(0).Participation(ctx, 0)
	must(t, err)
	if source == "" {
		t.Fatal("Tally's epoch did not close")
	}
	// the divergent digest is not done
	third := c.W.Identities[2].NodeWallet
	row := ""
	for _, r := range strings.Split(strings.SplitN(source, "|", 4)[3], ",") {
		if strings.HasPrefix(r, base58Of(third)+":") {
			row = r
		}
	}
	p := strings.Split(row, ":")
	done, _ := strconv.Atoi(p[1])
	expected, _ := strconv.Atoi(p[2])
	if done != expected-1 {
		t.Fatalf("row %q", row)
	}
	// a source that counts it as done contradicts the archived periods
	i := slices.IndexFunc(strings.Split(strings.SplitN(source, "|", 4)[3], ","),
		func(r string) bool { return strings.HasPrefix(r, base58Of(third)+":") })
	e := c.Envs[1]
	e.L.Ten.Tally = alterTally{e.Ten.Tally, func(s string) string { return bump(s, i, 1) }}
	e.twice(t, participate)
	if _, ok := c.signed(t, 1, cert.Participation, "0:6"); ok || !alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("a digest too many: signed %v, alarms %v", ok, e.L.Alarms)
	}
	c.Envs[0].twice(t, participate)
	if _, ok := c.signed(t, 0, cert.Participation, "0:6"); !ok {
		t.Fatalf("not signed, alarms %v", c.Envs[0].L.Alarms)
	}
	// a relayer that did not see the epoch cannot tell: no signature, no alarm
	late := c.Envs[2]
	late.twice(t, participate)
	if _, ok := c.signed(t, 2, cert.Participation, "0:6"); ok || alarmed(late, loops.AlarmParticipationDiffers) {
		t.Fatalf("a late relayer: signed %v, alarms %v", ok, late.L.Alarms)
	}
}

func delegation(from byte, cs int64, until int64) credits.Delegation {
	return credits.Delegation{From: [32]byte{0: 0xd0, 31: from}, Sum: units.CS(cs * 1_000_000), ValidUntil: until, FromTime: 1,
		Coeff: 4}
}

// donors gives each member 20 donors of different sums, two equal ones and some that do not count.
func donors(c *cluster) {
	year := c.W.NowMs()/1000 + 365*86400
	for _, id := range c.W.Identities {
		var ds []credits.Delegation
		for i := range 20 {
			ds = append(ds, delegation(byte(i), int64(100*(i+1)), year))
		}
		ds = append(ds, delegation(40, 1900, year), delegation(41, 9999, 1),
			credits.Delegation{From: id.NodeWallet, Sum: 5_000_000_000, ValidUntil: year, FromTime: 1, Coeff: 4},
			credits.Delegation{From: [32]byte{31: 9}, Sum: 5_000_000_000, ValidUntil: year, Coeff: 1})
		c.W.SetDelegations(id.NodeWallet, ds)
	}
}

func payeesKey(c *cluster, ep int, member int) string {
	return strconv.Itoa(ep) + ":" + base58Of(c.W.Identities[member].NodeWallet)
}

func TestPayeesTop16DuringEpoch(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, 20*time.Minute)
	c.Envs[0].run(t, loops.PayeesStep)
	for member := range 3 {
		payload, ok := c.signed(t, 0, cert.Payees, payeesKey(c, 0, member))
		rows := strings.Split(payload, ",")
		if !ok || len(rows) != 16 {
			t.Fatalf("member %d: %v, %d rows", member, ok, len(rows))
		}
		last, lastKey := int64(1<<62), ""
		for _, r := range rows {
			w, a, _ := strings.Cut(r, ":")
			n, err := strconv.ParseInt(a, 10, 64)
			must(t, err)
			if n > last || n == last && w == lastKey || n > 2000 {
				t.Fatalf("order: %q", payload)
			}
			last, lastKey = n, w
		}
	}
	got, err := attest.Payees([]credits.Delegation{delegation(2, 5, 100), delegation(1, 5, 100), delegation(3, 9, 100),
		{From: [32]byte{31: 7}, Sum: 1_900_000, ValidUntil: 100, FromTime: 1, Coeff: 4},
		{From: [32]byte{31: 8}, Sum: 999_999, ValidUntil: 100, FromTime: 1, Coeff: 4}}, [32]byte{31: 99}, 50_000, 99_000,
		attest.DefaultRule)
	must(t, err)
	want := []cert.Payee{{Wallet: delegation(3, 0, 0).From, WholeCS: 9}, {Wallet: delegation(1, 0, 0).From, WholeCS: 5},
		{Wallet: delegation(2, 0, 0).From, WholeCS: 5}, {Wallet: [32]byte{31: 7}, WholeCS: 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	// one per member per epoch
	before := c.Envs[0].Pipe.Pending()
	advanceTo(t, c.W, 0, 2*time.Hour)
	c.Envs[0].run(t, loops.PayeesStep)
	if len(c.Envs[0].Pipe.Pending()) != len(before) || len(before) != 3 {
		t.Fatalf("pending %d then %d", len(before), len(c.Envs[0].Pipe.Pending()))
	}
}

func TestPayeesSubmittedAfterEpochEnd(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	c.pipe(t)
	if n := len(c.W.Relays(cert.Payees)); n != 0 {
		t.Fatalf("%d relayed before the epoch ended", n)
	}
	advanceTo(t, c.W, 1, time.Minute)
	c.pipe(t)
	if n := len(c.W.Relays(cert.Payees)); n != 3 {
		t.Fatalf("%d relayed after the epoch end", n)
	}
	// signed in epoch 1, no relay until epoch 2 ended: never sent
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	advanceTo(t, c.W, 3, time.Minute)
	c.pipe(t)
	if n := len(c.W.Relays(cert.Payees)); n != 3 {
		t.Fatalf("%d relayed, a list of a closed window among them", n)
	}
	if !slices.Contains(c.Envs[0].Pipe.Alarms(), pipeline.AlarmEpochExpired) {
		t.Fatalf("alarms %v", c.Envs[0].Pipe.Alarms())
	}
}

func TestPayeesFirstSignedStands(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	c.Envs[0].run(t, loops.PayeesStep)
	before, _ := c.signed(t, 0, cert.Payees, payeesKey(c, 0, 1))
	c.W.SetDelegations(c.W.Identities[1].NodeWallet,
		[]credits.Delegation{delegation(77, 5_000, c.W.NowMs()/1000+365*86400)})
	advanceTo(t, c.W, 0, 2*time.Hour)
	c.Envs[0].run(t, loops.PayeesStep)
	after, _ := c.signed(t, 0, cert.Payees, payeesKey(c, 0, 1))
	if before == "" || after != before || alarmed(c.Envs[0], pipeline.AlarmCertConflict) {
		t.Fatalf("%q then %q, alarms %v", before, after, c.Envs[0].L.Alarms)
	}
}

type closingRewards struct {
	contracts.Rewards
	answers []string
	calls   *int
}

func (r closingRewards) CloseAccounting(ctx context.Context, ep uint64) (string, error) {
	*r.calls++
	if len(r.answers) == 0 {
		return r.Rewards.CloseAccounting(ctx, ep)
	}
	return r.answers[min(*r.calls, len(r.answers))-1], nil
}

// sourcesIn relays the three participations of epoch 0 to Rewards, everyone at 100 of 100.
func sourcesIn(t *testing.T, w *sim.World, done []uint64, sources ...cert.Target) {
	t.Helper()
	for _, src := range sources {
		relayRewards(t, w, mustFactOf(t)(cert.NewParticipation(0, src, partRows(w, 100, done...))), 0, 1)
	}
}

var allSources = []cert.Target{cert.TargetAttest, cert.TargetTally, cert.TargetMint}

func (e *env) closeAfterDelay(t *testing.T) {
	t.Helper()
	e.run(t, loops.CloseStep)
	e.W.Advance(61 * time.Second)
	e.run(t, loops.CloseStep)
}

func TestCloseAccountingUntilDone(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	sourcesIn(t, c.W, []uint64{100, 100, 100}, allSources...)
	e := c.Envs[0]
	calls := 0
	e.L.Ten.Rewards = closingRewards{e.Ten.Rewards, []string{"more", "more", "done"}, &calls}
	e.closeAfterDelay(t)
	if calls != 0 {
		t.Fatalf("%d calls while the payees are missing", calls)
	}
	c.pipe(t) // the payees go to Rewards
	e.closeAfterDelay(t)
	if calls != 3 {
		t.Fatalf("%d calls", calls)
	}
	calls = 0
	e.L.Ten.Rewards = closingRewards{e.Ten.Rewards, []string{"more"}, &calls}
	e.run(t, loops.CloseStep)
	if calls != 5 {
		t.Fatalf("%d calls in one cycle", calls)
	}
}

func TestCloseAfterTwoDaysWithWhatArrived(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	advanceTo(t, c.W, 1, 20*time.Minute)
	sourcesIn(t, c.W, []uint64{100, 100, 100}, cert.TargetAttest)
	e := c.Envs[0]
	e.closeAfterDelay(t)
	acc, err := c.W.Rewards(0).Accounting(ctx, 0)
	must(t, err)
	if acc.Closed {
		t.Fatal("closed early")
	}
	advanceTo(t, c.W, 1, 49*time.Hour)
	e.closeAfterDelay(t)
	if acc, err = c.W.Rewards(0).Accounting(ctx, 0); err != nil || !acc.Closed || acc.Eligible != 3 {
		t.Fatalf("%+v %v", acc, err)
	}
}

func TestPayoutSplitVectors(t *testing.T) {
	t.Parallel()
	w := func(b byte) [32]byte { return [32]byte{31: b} }
	line := func(b byte, ppb uint64) cert.Share { return cert.Share{Wallet: w(b), Ppb: ppb} }
	payload := func(shares ...cert.Share) string {
		return mustFactOf(t)(cert.NewPayout(5, 0, shares)).Payload
	}
	member := func(node, cs byte, done uint64, payees ...cert.Payee) (loops.RewardMember, cert.PartEntry) {
		return loops.RewardMember{NodeWallet: w(node), Active: true, CsReturn: w(cs), Payees: payees},
			cert.PartEntry{NodeWallet: w(node), Done: done, Expected: 100}
	}
	in := func(owner uint64, pairs ...any) loops.RewardInputs {
		out := loops.RewardInputs{Epoch: 5, EpochStartMs: 1000, OwnerPpm: owner}
		var part []cert.PartEntry
		for i := 0; i < len(pairs); i += 2 {
			out.Members = append(out.Members, pairs[i].(loops.RewardMember))
			part = append(part, pairs[i+1].(cert.PartEntry))
		}
		out.Participation = [][]cert.PartEntry{part}
		return out
	}
	check := func(name string, in loops.RewardInputs, want ...string) {
		t.Helper()
		got, err := loops.PayoutParts(contracts.Accounting{Epoch: 5}, in)
		must(t, err)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
	}
	pay := func(b byte, n int64) cert.Payee { return cert.Payee{Wallet: w(b), WholeCS: n} }
	// the owner's 50 % and the payees pro rata, floored; the rounding goes to csReturn
	a, ae := member(1, 11, 80, pay(21, 1), pay(22, 2))
	check("split", in(500_000, a, ae),
		payload(line(11, 500_000_001), line(21, 166_666_666), line(22, 333_333_333)))
	// 80 %: the second is not eligible, nor the inactive, nor the one that joined during the epoch
	b, be := member(2, 12, 79)
	x, xe := member(3, 13, 100)
	x.Active = false
	y, ye := member(4, 14, 100)
	y.JoinedMs = 1001
	z, ze := member(5, 15, 100)
	z.JoinedMs = 1000
	check("eligibility", in(500_000, a, ae, b, be, x, xe, y, ye, z, ze),
		payload(line(11, 250_000_001), line(15, 250_000_000), line(21, 83_333_333), line(22, 166_666_666)))
	// a payee part below 10^6 ppb is nobody's: it stays in the pot, csReturn gets the owner's share alone
	d, de := member(1, 11, 100, pay(21, 999_999), pay(22, 1))
	check("dust", in(500_000, d, de), payload(line(11, 500_000_000), line(21, 499_999_500)))
	// no list: the owner's share alone to csReturn, the rest stays in the pot; an empty list is a list: the whole
	// share; a wallet in two lists is summed
	e1, ee1 := member(1, 11, 100)
	e2, ee2 := member(2, 12, 100, pay(11, 1))
	e3, ee3 := member(3, 13, 100)
	e3.Listed = true
	check("no payees", in(500_000, e1, ee1, e2, ee2, e3, ee3),
		payload(line(11, 166_666_666+166_666_667), line(12, 166_666_666), line(13, 333_333_333)))
	// nobody eligible: no part
	check("nobody", in(500_000, b, be))
	// 64 wallets per part
	var many []any
	for i := range 40 {
		m, p := member(byte(i), byte(100+i), 100, pay(byte(200), 1), pay(byte(150+i), 1))
		many = append(many, m, p)
	}
	got, err := loops.PayoutParts(contracts.Accounting{Epoch: 5}, in(500_000, many...))
	must(t, err)
	if len(got) != 2 || strings.Count(got[0], ":") != 64 || strings.Count(got[1], ":") != 17 {
		t.Fatalf("%d parts", len(got))
	}
	// a closed accounting that counted otherwise is refused
	if _, err := loops.PayoutParts(contracts.Accounting{Epoch: 5, Closed: true, Eligible: 2, Parts: 1},
		in(500_000, a, ae)); err == nil {
		t.Fatal("a different count was taken")
	}
	// an ownerShare outside 50 % to 80 % is not one Rewards can hold
	for _, owner := range []uint64{499_999, 800_001} {
		if _, err := loops.PayoutParts(contracts.Accounting{Epoch: 5}, in(owner, a, ae)); err == nil {
			t.Fatalf("ownerShare %d was taken", owner)
		}
	}
}

// waitingExchange answers pending for the Payout while full.
type waitingExchange struct {
	contracts.Exchange
	full  *bool
	calls *int
}

func (x waitingExchange) Relay(ctx context.Context, s cert.Signed) (contracts.RelayResult, error) {
	if s.Fact.Type == cert.Payout {
		*x.calls++
		if *x.full {
			return contracts.RelayResult{Answer: "pending"}, nil
		}
	}
	return x.Exchange.Relay(ctx, s)
}

type alterRewards struct {
	contracts.Rewards
}

func (a alterRewards) Payout(ctx context.Context, ep uint64, n uint32) (string, bool, error) {
	s, ok, err := a.Rewards.Payout(ctx, ep, n)
	if !ok || err != nil {
		return s, ok, err
	}
	rows := strings.Split(s, ",")
	w, v, _ := strings.Cut(rows[0], ":")
	ppb, _ := strconv.Atoi(v)
	rows[0] = w + ":" + strconv.Itoa(ppb-1)
	return strings.Join(rows, ","), true, nil
}

type countedPayout struct {
	contracts.Rewards
	reads *int
}

func (r countedPayout) Payout(ctx context.Context, ep uint64, n uint32) (string, bool, error) {
	*r.reads++
	return r.Rewards.Payout(ctx, ep, n)
}

// closed is a cluster whose epoch 0 Rewards has closed with payees of every member.
func closed(t *testing.T) *cluster {
	t.Helper()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	sourcesIn(t, c.W, []uint64{100, 100, 79}, allSources...)
	c.pipe(t)
	c.Envs[0].closeAfterDelay(t)
	acc, err := c.W.Rewards(0).Accounting(ctx, 0)
	must(t, err)
	if !acc.Closed || acc.Eligible != 2 || acc.Parts != 1 {
		t.Fatalf("%+v, alarms %v", acc, c.Envs[0].L.Alarms)
	}
	deepen(c.W)
	return c
}

func TestPayoutPartsRederivedAndPendingRetried(t *testing.T) {
	t.Parallel()
	c := closed(t)
	// another payload than the split gives is never signed
	bad := c.Envs[2]
	bad.L.Ten.Rewards = alterRewards{bad.Ten.Rewards}
	bad.twice(t, loops.PayoutStep)
	bad.run(t, loops.PayoutStep)
	if _, ok := c.signed(t, 2, cert.Payout, "0:0"); ok || !alarmed(bad, loops.AlarmPayoutDiffers) {
		t.Fatalf("signed %v, alarms %v", ok, bad.L.Alarms)
	}
	full, calls := true, 0
	for _, e := range c.Envs[:2] {
		e.Ten.Exchange = waitingExchange{e.Ten.Exchange, &full, &calls}
		e.L.Ten.Exchange = e.Ten.Exchange
		e.twice(t, loops.PayoutStep)
		e.run(t, loops.PayoutStep)
		want, ok, err := c.W.Rewards(0).Payout(ctx, 0, 0)
		must(t, err)
		if got, signed := c.signed(t, e.I, cert.Payout, "0:0"); !ok || !signed || got != want {
			t.Fatalf("relayer %d signed %q, Rewards %q, alarms %v", e.I, got, want, e.L.Alarms)
		}
	}
	// what is signed is not read or signed again, whatever the source shows afterwards
	for _, e := range c.Envs[:2] {
		before, _ := c.signed(t, e.I, cert.Payout, "0:0")
		reads := 0
		e.L.Ten.Rewards = countedPayout{alterRewards{e.Ten.Rewards}, &reads}
		e.L.Alarms = nil
		e.twice(t, loops.PayoutStep)
		if after, _ := c.signed(t, e.I, cert.Payout, "0:0"); after != before || reads != 0 || len(e.L.Alarms) != 0 {
			t.Fatalf("read %d times, alarms %v", reads, e.L.Alarms)
		}
	}
	c.pipe(t)
	first := calls
	if first == 0 {
		t.Fatal("not relayed")
	}
	c.pipe(t)
	if calls != first {
		t.Fatalf("sent again within the hour: %d then %d", first, calls)
	}
	full = false
	c.W.Advance(time.Hour + time.Minute)
	c.pipe(t)
	c.pipe(t)
	cd, err := c.W.Exchange(0).CertDone(ctx, cert.Payout, "0:0")
	must(t, err)
	// the one part paid closes the pot: stale
	if calls <= first || cd.State != "stale" {
		t.Fatalf("%d calls, %+v", calls, cd)
	}
}

type countedToken struct {
	contracts.Token
	calls *int
}

func (x countedToken) Register(ctx context.Context) error {
	*x.calls++
	return x.Token.Register(ctx)
}

func TestSliceTriggeredOncePerSlot(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	calls := 0
	e.L.Ten.Token = countedToken{e.Ten.Token, &calls}
	advanceTo(t, c.W, 0, 3*time.Hour+time.Second)
	e.run(t, loops.SliceStep)
	c.W.Advance(121 * time.Second)
	e.run(t, loops.SliceStep)
	c.W.Advance(time.Minute)
	e.run(t, loops.SliceStep)
	if calls != 1 {
		t.Fatalf("%d calls in one slot", calls)
	}
	defer func() {
		if calls != 1 {
			t.Errorf("%d calls, the second slot was taken by another", calls)
		}
	}()
	// the next slot is taken by another call before the delay ends
	advanceTo(t, c.W, 0, 4*time.Hour+time.Second)
	e.run(t, loops.SliceStep)
	must(t, c.W.Token(1).Register(ctx))
	c.W.Advance(121 * time.Second)
	e.run(t, loops.SliceStep)
}

// A paused Token takes no slice, but a replay of its records is confirmed only by a snapshot of a later hour: the
// call is made once in an hour that has no snapshot, and not again in that hour.
func TestPausedTokenIsCalledOnlyForTheHourlySnapshot(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	calls := 0
	e.L.Ten.Token = countedToken{e.Ten.Token, &calls}
	advanceTo(t, c.W, 0, 3*time.Hour+time.Second)
	hourOfSnapshot := func() uint64 {
		snaps, err := e.Ten.Token.Snapshot(ctx)
		must(t, err)
		if len(snaps) == 0 {
			return 0
		}
		return snaps[len(snaps)-1].Period
	}
	for hour := range 2 {
		before := calls
		had := hourOfSnapshot() == uint64(c.W.NowMs())/3_600_000
		for range 4 {
			e.freshEpoch(t)
			e.L.View.TokenPause.Kind = 1
			must(t, loops.SliceStep(ctx, e.L))
			c.W.Advance(121 * time.Second)
		}
		want := 1
		if had {
			want = 0
		}
		if calls-before != want || hourOfSnapshot() != uint64(c.W.NowMs())/3_600_000 {
			t.Fatalf("hour %d: %d calls while paused, want %d; snapshot of hour %d", hour, calls-before, want,
				hourOfSnapshot())
		}
		c.W.Advance(time.Hour - 484*time.Second)
	}
	if calls == 0 {
		t.Fatal("no call in two paused hours")
	}
}

type waitingRecords struct {
	loops.Records
	waits *bool
}

func (w waitingRecords) AwaitsSnapshot(src archive.Source) bool {
	return *w.waits && src == archive.Debits
}

type countedExchange struct {
	contracts.Exchange
	calls *int
}

func (x countedExchange) Register(ctx context.Context) error {
	*x.calls++
	return x.Exchange.Register(ctx)
}

// Exchange has no hourly call of its own. When a replay of its debits waits for a snapshot of a later hour, a relayer
// calls its register() once in an hour that has no snapshot; never otherwise.
func TestExchangeIsWokenOnlyWhenAReplayOfItsDebitsWaitsForASnapshot(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	e := c.Envs[0]
	calls, waits := 0, false
	e.L.Ten.Exchange = countedExchange{e.Ten.Exchange, &calls}
	e.L.Records = waitingRecords{e.L.Records, &waits}
	advanceTo(t, c.W, 0, 3*time.Hour+time.Second)
	hourOfSnapshot := func() uint64 {
		snaps, err := e.Ten.Exchange.Snapshot(ctx)
		must(t, err)
		if len(snaps) == 0 {
			return 0
		}
		return snaps[len(snaps)-1].Period
	}
	steps := func() {
		for range 4 {
			e.freshEpoch(t)
			must(t, loops.ExchangeWakeStep(ctx, e.L))
			c.W.Advance(121 * time.Second)
		}
	}
	steps()
	if calls != 0 {
		t.Fatalf("%d calls with no replay waiting", calls)
	}
	c.W.Advance(time.Hour - 484*time.Second)
	waits = true
	for hour := range 2 {
		before := calls
		had := hourOfSnapshot() == uint64(c.W.NowMs())/3_600_000
		steps()
		want := 1
		if had {
			want = 0
		}
		if calls-before != want || hourOfSnapshot() != uint64(c.W.NowMs())/3_600_000 {
			t.Fatalf("hour %d: %d calls, want %d; snapshot of hour %d", hour, calls-before, want, hourOfSnapshot())
		}
		c.W.Advance(time.Hour - 484*time.Second)
	}
	if calls == 0 {
		t.Fatal("Exchange was never called")
	}
}

// decide relays a change of ownerShare to Rewards.
func decide(t *testing.T, w *sim.World, seq uint64, value string) {
	t.Helper()
	d := mustFactOf(t)(cert.NewDecision(cert.DecisionValues{ProposalID: seq, Kind: 1, Seq: seq,
		ExecutedAt: uint64(w.NowMs()), Targets: []cert.Target{cert.TargetRewards}}, "ownerShare", value))
	relayRewards(t, w, d, 0, 1, 2)
}

// A raise of ownerShare applies after 7 days and a cut at once: the split follows both.
func TestPayoutAfterOwnerShareDecisions(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	donors(c)
	advanceTo(t, c.W, 0, time.Minute)
	for _, e := range c.Envs {
		e.run(t, loops.PayeesStep)
	}
	decide(t, c.W, 1, "0.600000")
	// the set changes and the members stay: their tenure is read back through the sets
	relayRewards(t, c.W, c.W.SignerSetFact(1, []int{0, 1, 2}, false), 0, 1, 2)
	advanceTo(t, c.W, 1, 20*time.Minute)
	decide(t, c.W, 2, "0.550000")
	sourcesIn(t, c.W, []uint64{100, 100, 100}, allSources...)
	c.pipe(t)
	c.Envs[0].closeAfterDelay(t)
	deepen(c.W)
	e := c.Envs[1]
	e.twice(t, loops.PayoutStep)
	want, ok, err := c.W.Rewards(0).Payout(ctx, 0, 0)
	must(t, err)
	if got, signed := c.signed(t, 1, cert.Payout, "0:0"); !ok || !signed || got != want {
		t.Fatalf("signed %q, Rewards %q, alarms %v", got, want, e.L.Alarms)
	}
}

// swallowReports takes a witness report and loses it.
type swallowReports struct {
	mintContract
	calls *int
}

func (s swallowReports) ReportMintSigs(context.Context, cert.Fact, [][65]byte) (string, error) {
	*s.calls++
	return "applied", nil
}

func TestLostMintReportSentAgainOnce(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	id := c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	for _, e := range c.Envs[:2] {
		e.cycle(t)
	}
	c.pipe(t)
	if !c.W.Minted(id) {
		t.Fatal("not minted")
	}
	e := c.Envs[2]
	deepen(c.W)
	calls := 0
	e.L.Ten.Mint = swallowReports{e.Ten.Mint, &calls}
	e.cycle(t)
	e.cycle(t)
	if calls != 1 {
		t.Fatalf("%d reports", calls)
	}
	for range 2 {
		c.W.AdvanceCreditsBlocks(1)
		e.refresh(t)
		c.W.ReplaceCreditsBlock(e.L.Health.Head)
		e.freshEpoch(t) // until the head is deep again
		e.cycle(t)
		e.cycle(t)
	}
	if calls != 2 {
		t.Fatalf("%d reports after a replaced block", calls)
	}
}

// alterAttest shows the payload of the test as Attest's record.
type alterAttest struct {
	attestAPI
	payload string
}

func (a alterAttest) Participation(_ context.Context, ep uint64) (string, error) {
	return payloadHashed(ep, cert.TargetAttest, a.payload), nil
}

func TestAttestParticipationConditions(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3})
	advanceTo(t, c.W, 1, 20*time.Minute)
	row := func(node [32]byte, done, expected int) string {
		return fmt.Sprintf("%s:%d:%d", base58Of(node), done, expected)
	}
	node := func(i int) [32]byte { return c.W.Identities[i].NodeWallet }
	sign := func(payload string) (*env, bool) {
		t.Helper()
		e := c.Envs[0]
		must(t, e.Store.DeleteReport("rewards/seen/participation/0:5"))
		e.L.Alarms = nil
		e.L.Ten.Attest = alterAttest{e.Ten.Attest, payload}
		e.twice(t, participate)
		_, ok := c.signed(t, 0, cert.Participation, "0:5")
		return e, ok
	}
	for name, payload := range map[string]string{
		"not a member":          row([32]byte{31: 9}, 1, 2),
		"expected above 16":     row(node(0), 1, 17),
		"done far above":        row(node(0), 9, 4),
		"done above 16 a week":  row(node(0), 17, 14),
		"not canonical numbers": base58Of(node(0)) + ":01:2",
	} {
		if e, ok := sign(payload); ok || !alarmed(e, loops.AlarmParticipationDiffers) {
			t.Fatalf("%s: signed %v, alarms %v", name, ok, e.L.Alarms)
		}
	}
	// done above expected within the boundary days: what Attest itself certifies
	good := row(node(0), 8, 7) + "," + row(node(1), 1, 0) + "," + row(node(2), 14, 14)
	if e, ok := sign(good); !ok || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("signed %v, alarms %v", ok, e.L.Alarms)
	}
}

// An epoch of 7 days from a t0 inside a day touches 8 UTC days, and Attest adds 2 expected at the first call of each:
// its own record of such an epoch says 16.
func TestAttestParticipationOfEightUTCDays(t *testing.T) {
	t.Parallel()
	c := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, Start: time.Date(2027, 1, 4, 13, 0, 0, 0, time.UTC)})
	end := genesisT0(t, c.W) + week.Milliseconds()
	for c.W.NowMs() < end {
		day := c.W.NowMs() / 86_400_000
		yesterday := uint64(day - 1)
		subject := [32]byte{31: 9}
		_, err := c.W.Attest(0).Attest(ctx, yesterday, "participation",
			fmt.Sprintf("%d|0|1|0x%x|%s", yesterday, crypto.Keccak256(subject[:]), base58Of(subject)), "0.1.0")
		must(t, err)
		// one hour after the next midnight
		c.W.Advance(time.Duration((day+1)*86_400_000-c.W.NowMs())*time.Millisecond + time.Hour)
	}
	advanceTo(t, c.W, 1, 20*time.Minute)
	today := uint64(c.W.NowMs() / 86_400_000)
	_, err := c.W.Attest(0).Attest(ctx, today-1, "participation",
		fmt.Sprintf("%d|0|1|0x%x|%s", today-1, crypto.Keccak256(make([]byte, 32)), base58Of([32]byte{})), "0.1.0")
	must(t, err) // the call that closes the epoch
	record, err := c.W.Attest(0).Participation(ctx, 0)
	must(t, err)
	if !strings.Contains(record, ":16") {
		t.Fatalf("Attest's record of the epoch: %q", record)
	}
	e := c.Envs[0]
	e.twice(t, participate)
	if _, ok := c.signed(t, 0, cert.Participation, "0:5"); !ok || alarmed(e, loops.AlarmParticipationDiffers) {
		t.Fatalf("%s: signed %v, alarms %v", record, ok, e.L.Alarms)
	}
}

// The expected lines are the contract's own (contracts/credits, Accounting.close run with the fixtures of
// tests/unit/rewards/AccountingTest.java): members 0..n-1 with csReturn key(3, 100+i), payees key(6, i).
func TestPayoutSplitAsTheContractPays(t *testing.T) {
	t.Parallel()
	key := func(s string) [32]byte {
		b, err := base58.Decode(s)
		must(t, err)
		return [32]byte(b)
	}
	const (
		payeeBig   = "74QzxQaDtHsSjFbix8wz6XL6LJFS6sNdRRu4JJ1s8SKC"
		payeeSmall = "74QzxQapV4yyVbWSKvvTqgw1ZeXYAHTqCtRTyU3FTpA6"
	)
	cs := []string{"74NM51TzRZXykDRf4jV6CTFFQj5nKAV3J5Bv4rJUJMAA", "74NM51Ub2LeWWZLNSXTZwcrAe5MtNaaF5XiKk2Krdj14",
		"74NM51VBd7m3GuF5pKS3gnT5sRdzRzfSrzEjRCMEy6qx", "74NM51VnDtsa3F9oC7QXRx416mv6VQkeeSm96NNdJUgr",
		"74NM51WNpfz6ob4WZuP1B7evL8CCYpqrRuHYmYQ1drXk", "74NM51WyRT6dZvyDwhMUvHFqZUUJcEw4DMoxSiRPyENe",
		"74NM51Xa2EDALGswKVKxfSrknpkQff2FzpLN7tSnJcDY", "74NM51YAd1Kh6cnehHJSQcTg2B2Wj57TnGrmo4UAdz4S",
		"74NM51YmDnSDrxhN55Gv9n4bFXJcnVCfZjPBUEVYyMuL", "74NM51ZMpZYkdJc5SsFPtwfWUsaiquHsMBub9QWwJjkE",
		"74NM51ZxRLfHPeWnpfDse7GRiDrpuKP58eRzpaYKe7b8", "74NM51aZ27mp9zRWCTCMPGsLwa8vxjUGv6xQVkZhyVS2",
		"74NM51b9cttLvLLDaFAq8SUGAvR329ZUhZUpAvb6JsGv", "74NM51bkDfzsggEvx39Jsc5BQGh95ZegV21Dr6cUeF7p"}
	members := func(n int, done func(i int) (uint64, uint64)) loops.RewardInputs {
		in := loops.RewardInputs{Epoch: 0, EpochStartMs: 1000, OwnerPpm: 500_000}
		var part []cert.PartEntry
		for i := range n {
			node := [32]byte{0: 2, 31: byte(i + 1)}
			d, x := done(i)
			part = append(part, cert.PartEntry{NodeWallet: node, Done: d, Expected: x})
			in.Members = append(in.Members, loops.RewardMember{NodeWallet: node, Active: true, CsReturn: key(cs[i])})
		}
		in.Participation = [][]cert.PartEntry{part}
		return in
	}
	full := func(int) (uint64, uint64) { return 10, 10 }
	check := func(name string, in loops.RewardInputs, want map[string]uint64) {
		t.Helper()
		parts, err := loops.PayoutParts(contracts.Accounting{}, in)
		must(t, err)
		got := map[string]uint64{}
		for _, row := range strings.Split(strings.Join(parts, ","), ",") {
			w, v, _ := strings.Cut(row, ":")
			n, err := strconv.ParseUint(v, 10, 64)
			must(t, err)
			got[w] = n
		}
		if !maps.Equal(got, want) {
			t.Fatalf("%s: %v", name, got)
		}
	}
	// uneven stakes 3:1
	in := members(3, full)
	in.Members[0].Payees = []cert.Payee{{Wallet: key(payeeBig), WholeCS: 3}, {Wallet: key(payeeSmall), WholeCS: 1}}
	check("uneven", in, map[string]uint64{cs[0]: 166_666_667, cs[1]: 166_666_666, cs[2]: 166_666_666,
		payeeBig: 125_000_000, payeeSmall: 41_666_666})
	// dust: a payee of 1 beside 10^12 gets nothing (its floor is 0); the members without a list get their half
	in = members(14, full)
	in.Members[0].Payees = []cert.Payee{{Wallet: key(payeeSmall), WholeCS: 1_000_000_000_000}, {Wallet: key(payeeBig), WholeCS: 1}}
	want := map[string]uint64{cs[0]: 35_714_286, payeeSmall: 35_714_285}
	for _, w := range cs[1:] {
		want[w] = 35_714_285
	}
	check("dust", in, want)
	// no Payees, 12 of 14 eligible: below 80 % and joined during the epoch get nothing
	in = members(14, func(i int) (uint64, uint64) {
		switch i {
		case 0, 1:
			return 8, 10
		case 2:
			return 79, 100
		case 3:
			return 0, 0
		}
		return 10, 10
	})
	in.Members[13].JoinedMs = 1001
	want = map[string]uint64{}
	for i, w := range cs {
		if i != 2 && i != 13 {
			want[w] = 41_666_666
		}
	}
	check("no payees", in, want)
}

// A report counted and then possibly lost with a replaced block is read again once, and sent again.
func TestAttestReportReadAgainAfterAReplacedBlock(t *testing.T) {
	c := attestCluster(t, 4)
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	yesterday := c.today() - 1
	e.reports(t, 5)
	sent := func() (n int) {
		periods, _ := c.attestCalls(t, 0, "participation")
		for _, d := range periods {
			if d == yesterday {
				n++
			}
		}
		return n
	}
	c.advance(t, 2*time.Hour)
	e.reports(t, 3)
	if sent() != 1 {
		t.Fatalf("%d reports", sent())
	}
	lost, slot := true, uint8(0)
	cond, err := e.Ten.Attest.Conditions(ctx, c.relayerOf(t, 0).ID)
	must(t, err)
	slot = cond.Slot
	replace := func() {
		e.refresh(t)
		c.W.ReplaceCreditsBlock(e.L.Health.Head)
		c.advance(t, 2*time.Hour)
	}
	e.L.Ten.Attest = evictedAttest{attestAPI: e.Ten.Attest, slot: slot, on: &lost}
	replace()
	e.reports(t, 1)
	lost = false
	e.reports(t, 1)
	if sent() != 2 {
		t.Fatalf("%d reports after a replaced block", sent())
	}
	// once: a second replaced block sends nothing
	c.advance(t, 2*time.Hour)
	e.reports(t, 2)
	lost = true
	replace()
	e.reports(t, 2)
	if sent() != 2 {
		t.Fatalf("%d reports after a second one", sent())
	}
}

// participate is Mint's history read on and the participations signed from what is kept, as a cycle does both.
func participate(ctx context.Context, e *loops.Env) error {
	return errors.Join(loops.MintHistoryStep(ctx, e), loops.ParticipationStep(ctx, e))
}
