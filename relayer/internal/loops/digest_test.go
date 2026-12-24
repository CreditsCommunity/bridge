package loops_test

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

const version = "0.1.0"

// the words of each contract's snapshot, channel words included (Decision 12)
var digestOrder = []cert.Target{cert.TargetToken, cert.TargetCustody, cert.TargetExchange, cert.TargetRegistry,
	cert.TargetAttest, cert.TargetTally, cert.TargetGov, cert.TargetBonds, cert.TargetMint, cert.TargetRewards}

var digestCounts = []int{21, 12, 15, 24, 13, 13, 21, 15, 16, 17}

// goldenSnaps is the input of certs.digest_words in the Credits harness: word j of contract i is i*1000+j.
func goldenSnaps() map[cert.Target]contracts.Snapshot {
	out := map[cert.Target]contracts.Snapshot{}
	for i, target := range digestOrder {
		s := contracts.Snapshot{Period: 6}
		for j := range digestCounts[i] {
			s.Words = append(s.Words, common.BigToHash(big.NewInt(int64(i*1000+j))))
		}
		out[target] = s
	}
	return out
}

var goldenVault = cert.VaultValues{UserUsdc: 10 * usd, NextDepositID: 7, Cap: 20000 * usd, DailyCap: 4000 * usd,
	SignerNonce: 3, WithdrawOnly: true}

// The expected values are certs.digest_hash of contracts/credits/tests/harness/certs.py over goldenSnaps, period 6,
// the vault values 10000000, 7, 20000000000, 4000000000, 3, 1 and invariantOk 1, with Tally's 13 words of the built
// contract.
func TestDigestHashGolden(t *testing.T) {
	t.Parallel()
	got := loops.DigestHash(6, goldenSnaps(), goldenVault, true)
	if want := "0x705ac1d17bb772a8ba813ae4b5c979c4b5c1975be6a6056ada4a7f63b3f0b13f"; hexutil.Encode(got[:]) != want {
		t.Fatalf("%x, want %s", got, want)
	}
}

func TestDigestIncludesChannelChecksums(t *testing.T) {
	t.Parallel()
	snaps := goldenSnaps()
	delete(snaps, cert.TargetGov) // zero words
	for i := range snaps[cert.TargetToken].Words[6] {
		snaps[cert.TargetToken].Words[6][i] = 0xff // copy nonce -1
	}
	last := len(snaps[cert.TargetTally].Words) - 1
	acc := func(b string) {
		snaps[cert.TargetTally].Words[last] = common.HexToHash("0x" + repeat(b, 32))
	}
	for b, want := range map[string]string{
		"ab": "0xfe21d285a4f0190d93498f4219a99e830c80991c797e1b3148547fad325649ef",
		"ac": "0xd5a547a3e7e34741ded3c81e6dc48d50a73678cb8b47a7692709195d1e5354bc",
	} {
		acc(b)
		got := loops.DigestHash(6, snaps, goldenVault, true)
		if hexutil.Encode(got[:]) != want {
			t.Fatalf("acc %s: %x, want %s", b, got, want)
		}
	}
}

func repeat(s string, n int) (out string) {
	for range n {
		out += s
	}
	return out
}

// ---- the step ------------------------------------------------------------------------------

// fixedSnap answers Snapshot with what the test gives.
type fixedSnap struct {
	contracts.Common
	snaps []contracts.Snapshot
	err   error
}

func (f fixedSnap) Snapshot(context.Context) ([]contracts.Snapshot, error) { return f.snaps, f.err }

type snapExchange struct {
	contracts.Exchange
	fixed fixedSnap
}

func (s snapExchange) Snapshot(ctx context.Context) ([]contracts.Snapshot, error) {
	return s.fixed.Snapshot(ctx)
}

type snapToken struct {
	contracts.Token
	fixed fixedSnap
}

func (s snapToken) Snapshot(ctx context.Context) ([]contracts.Snapshot, error) {
	return s.fixed.Snapshot(ctx)
}

// digestCalls counts the submissions and answers err instead of the contract when it is set.
type digestCalls struct {
	contracts.Tally
	n   int
	err error
}

func (d *digestCalls) SubmitDigest(ctx context.Context, period uint64, digest [32]byte, v string) error {
	d.n++
	if d.err != nil {
		return d.err
	}
	return d.Tally.SubmitDigest(ctx, period, digest, v)
}

// firstHourPast moves past the first full hour of the vault: the world starts in the middle of the hour it was deployed
// in, which has no vault at its start and so no digest; from the hour after the next full one, the previous hour has one.
func (c *cluster) firstHourPast(t *testing.T) {
	t.Helper()
	c.atOffset(t, time.Minute)
}

func (e *env) digestEnv(t *testing.T) {
	t.Helper()
	e.refresh(t)
	e.L.Invariant = loops.InvariantHolds
	e.L.Version = version
	e.L.Cfg.Polygon.PolygonWallet = evmUser.Hex()
}

func (e *env) digest(t *testing.T) {
	t.Helper()
	e.digestEnv(t)
	must(t, loops.DigestStep(ctx, e.L))
}

func (e *env) digestFile(t *testing.T, period uint64) publish.DigestFile {
	t.Helper()
	f, ok, err := e.Pub.GetDigest(period)
	must(t, err)
	if !ok {
		t.Fatalf("no digest %d: %v", period, e.L.Alarms)
	}
	return f
}

func (c *cluster) countDigests(e *env) *digestCalls {
	d := &digestCalls{Tally: e.L.Ten.Tally}
	e.L.Ten.Tally = d
	return d
}

func TestDigestPreviousPeriodOnly(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.W.SetPOL(evmUser, new(big.Int).SetUint64(1_500_000_000_000_000_000))
	c.firstHourPast(t)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	calls := c.countDigests(e)
	e.digest(t)
	e.digest(t)
	if calls.n != 1 {
		t.Fatalf("%d submissions", calls.n)
	}
	f := e.digestFile(t, h-1)
	if f.Period != h-1 || f.Version != version || !f.Invariant || f.POL["polygonWallet"] != "1.500000000000000000" ||
		f.POL["submitter"] != "10.000000000000000000" {
		t.Fatalf("%+v", f)
	}
	if _, ok, err := e.Pub.GetDigest(h); ok || err != nil {
		t.Fatal("digest of the running hour", err)
	}
	got, err := c.W.Tally(0).Digests(ctx)
	must(t, err)
	if len(got.Periods) != 1 || got.Periods[0].Period != h-1 || got.Periods[0].Hashes[0].Count != 1 ||
		hexutil.Encode(got.Periods[0].Hashes[0].Hash[:]) != f.Digest {
		t.Fatalf("%+v", got)
	}
	// every word is in the file, and the others agree
	if f.Values["vault.cap"] != "20000000000" || f.Values["Token.totalSupply"] == "" ||
		f.Values["Token.burns.source.acc"] == "" || f.Values["Exchange.askEscrow"] == "" {
		t.Fatalf("%v", f.Values)
	}
	words := 0
	for _, n := range digestCounts {
		words += n
	}
	if len(f.Values) != words+6 {
		t.Fatalf("%d values, want %d", len(f.Values), words+6)
	}
	for _, o := range c.Envs[1:] {
		o.digest(t)
		if o.digestFile(t, h-1).Digest != f.Digest {
			t.Fatal("relayers differ")
		}
	}
	// restarted: nothing again
	e.start(t)
	calls = c.countDigests(e)
	e.digest(t)
	if calls.n != 0 {
		t.Fatal("submitted after a restart")
	}
}

func TestDigestUsesLatestSnapshotAtOrBefore(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	h := c.atOffset(t, 4*time.Hour)
	e := c.Envs[0]
	e.digestEnv(t)
	marked := func(p uint64, mark int64, n int) contracts.Snapshot {
		s := contracts.Snapshot{Period: p}
		for range n {
			s.Words = append(s.Words, common.BigToHash(big.NewInt(mark)))
		}
		return s
	}
	ex := snapExchange{Exchange: e.L.Ten.Exchange, fixed: fixedSnap{snaps: []contracts.Snapshot{marked(h-3, 77, 15)}}}
	tok := snapToken{Token: e.L.Ten.Token, fixed: fixedSnap{}}
	e.L.Ten.Exchange, e.L.Ten.Token = ex, tok
	must(t, loops.DigestStep(ctx, e.L))
	f := e.digestFile(t, h-1)
	if f.Values["Exchange.askEscrow"] != "77" || f.Values["Token.totalSupply"] != "0" {
		t.Fatalf("%v", f.Values)
	}
	// a snapshot of the running hour is not of the period
	o := c.Envs[1]
	o.digestEnv(t)
	o.L.Ten.Exchange = snapExchange{Exchange: o.L.Ten.Exchange,
		fixed: fixedSnap{snaps: []contracts.Snapshot{marked(h-1, 5, 15), marked(h, 6, 15)}}}
	must(t, loops.DigestStep(ctx, o.L))
	if v := o.digestFile(t, h-1).Values["Exchange.askEscrow"]; v != "5" {
		t.Fatal(v)
	}
}

// A contract that cannot be read holds back the digest, not the others' reads; it goes out in a later cycle.
func TestDigestWithAnUnreadableContract(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.firstHourPast(t)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	e.digestEnv(t)
	calls := c.countDigests(e)
	broken := errors.New("no answer")
	was := e.L.Ten.Token
	read := 0
	e.L.Ten.Token = snapToken{Token: was, fixed: fixedSnap{err: broken}}
	e.L.Ten.Rewards = countedRewards{e.L.Ten.Rewards, &read}
	if err := loops.DigestStep(ctx, e.L); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if _, ok, err := e.Pub.GetDigest(h - 1); ok || err != nil || calls.n != 0 || read != 1 {
		t.Fatalf("published %v %v, %d calls, %d reads", ok, err, calls.n, read)
	}
	e.L.Ten.Token = was
	must(t, loops.DigestStep(ctx, e.L))
	if calls.n != 1 {
		t.Fatal("not submitted")
	}
}

type countedRewards struct {
	contracts.Rewards
	n *int
}

func (r countedRewards) Snapshot(ctx context.Context) ([]contracts.Snapshot, error) {
	*r.n++
	return r.Rewards.Snapshot(ctx)
}

// A call that certainly sent nothing is made again; one that may have been paid for is not.
func TestDigestAttempts(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]struct {
		err   error
		calls int
	}{
		"not sent": {errors.New("no connection"), 2},
		"refused":  {contracts.ErrRefused, 1},
		"unknown":  {credits.ErrOutcomeUnknown, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCluster(t, 3)
			c.firstHourPast(t)
			c.atOffset(t, time.Minute)
			e := c.Envs[0]
			e.digestEnv(t)
			calls := c.countDigests(e)
			calls.err = want.err
			if err := loops.DigestStep(ctx, e.L); !errors.Is(err, want.err) {
				t.Fatal(err)
			}
			calls.err = nil
			must(t, loops.DigestStep(ctx, e.L))
			if calls.n != want.calls {
				t.Fatalf("%d calls, want %d", calls.n, want.calls)
			}
		})
	}
}

// While the watchdog has not said, nothing is built, published or sent; only a violated invariant is hashed as 0,
// and what is stored for the period keeps its value.
func TestDigestInvariant(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.firstHourPast(t)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	e.digestEnv(t)
	calls := c.countDigests(e)
	// a refresh forgets the last cycle's result; WatchdogOK does not stand for it
	e.refresh(t)
	if e.L.Invariant != loops.InvariantUnknown {
		t.Fatal("not reset", e.L.Invariant)
	}
	e.L.Version = version
	must(t, loops.DigestStep(ctx, e.L))
	if _, ok, err := e.Pub.GetDigest(h - 1); ok || err != nil || calls.n != 0 || len(e.L.Alarms) != 0 {
		t.Fatalf("%v %v %d %v", ok, err, calls.n, e.L.Alarms)
	}
	e.L.Invariant = loops.InvariantHolds
	calls.err = errors.New("no connection")
	if err := loops.DigestStep(ctx, e.L); !errors.Is(err, calls.err) {
		t.Fatal(err)
	}
	first := e.digestFile(t, h-1)
	// the retry sends the stored digest, whatever the watchdog says by then
	calls.err, e.L.Invariant = nil, loops.InvariantViolated
	must(t, loops.DigestStep(ctx, e.L))
	got, err := c.W.Tally(0).Digests(ctx)
	must(t, err)
	if f := e.digestFile(t, h-1); !first.Invariant || !f.Invariant || f.Digest != first.Digest || calls.n != 2 ||
		hexutil.Encode(got.Periods[0].Hashes[0].Hash[:]) != first.Digest {
		t.Fatalf("%+v %+v %d", first, f, calls.n)
	}
	// violated is hashed as 0 and sent
	o := c.Envs[1]
	o.digestEnv(t)
	o.L.WatchdogOK, o.L.Invariant = false, loops.InvariantViolated
	must(t, loops.DigestStep(ctx, o.L))
	f := o.digestFile(t, h-1)
	got, err = c.W.Tally(0).Digests(ctx)
	must(t, err)
	if f.Invariant || f.Digest == first.Digest || len(got.Periods[0].Hashes) != 2 {
		t.Fatalf("%+v %+v", f, got)
	}
}

// A finalized block before the start of the period is no result and no alarm.
func TestDigestWaitsForTheFinalizedPeriod(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	c.atOffset(t, time.Minute)
	h := c.atOffset(t, time.Minute)
	e := c.Envs[0]
	e.digestEnv(t)
	old, err := c.W.Source(0).HeaderByNumber(ctx, big.NewInt(deployBlock))
	must(t, err)
	e.L.Finalized = old
	must(t, loops.DigestStep(ctx, e.L))
	if _, ok, err := e.Pub.GetDigest(h - 1); ok || err != nil || len(e.L.Alarms) != 0 {
		t.Fatalf("%v %v %v", ok, err, e.L.Alarms)
	}
	e.digest(t)
	e.digestFile(t, h-1)
}

// The words of Exchange's snapshot are those of the built contract (Outer.java): next debit id, ask escrow, CS claims,
// CS dust, CS held in pots, band reference and copy nonce, then count and acc of its four ends. Decision 12 names an
// applied-credit watermark there; the built contract has none.
func TestExchangeSnapshotWords(t *testing.T) {
	t.Parallel()
	x := newExchange(t, 3)
	x.sell(t, wallet(1), 25_000_000, 100_000)
	h := x.atOffset(t, time.Minute)
	x.sell(t, wallet(2), 11_000_000, 100_000)
	h = x.atOffset(t, time.Minute)
	x.sell(t, wallet(3), 12_000_000, 100_000)
	e := x.Envs[0]
	e.digest(t)
	v := e.digestFile(t, h-1).Values
	if v["Exchange.askEscrow"] != "25000000" || v["Exchange.nextDebitId"] != "0" || v["Exchange.bandRef"] != "100000" ||
		v["Exchange.copyNonce"] != "0" || v["Exchange.csClaims"] != "0" {
		t.Fatalf("%v", v)
	}
}
