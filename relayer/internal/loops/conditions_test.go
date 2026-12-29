package loops_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const anniSeconds = 366 * 86400

func (c *cluster) delegations(wallet [32]byte, amounts ...int64) {
	var ds []credits.Delegation
	for i, a := range amounts {
		ds = append(ds, credits.Delegation{From: [32]byte{0xd0, byte(i)}, Sum: units.CS(a * 1_000_000),
			ValidUntil: c.W.NowMs()/1000 + anniSeconds, Coeff: 4})
	}
	c.W.SetDelegations(wallet, ds)
}

// healthy gives every relayer good delegations and a candidate node that answers as ours.
func (c *cluster) healthy() {
	for i, e := range c.Envs {
		c.delegations(c.W.Identities[i].NodeWallet, 300_000, 200_000)
		e.L.DialRemote = func(string) credits.Chain { return c.W.Chain() }
	}
}

func (e *env) conditions(t *testing.T) {
	t.Helper()
	e.refresh(t)
	must(t, e.L.ConditionsStep(ctx))
}

// entries reads a payload of conditions into id -> DTFB.
func entries(t *testing.T, payload string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, row := range strings.Split(payload, ",") {
		id, v, ok := strings.Cut(row, ":")
		if !ok {
			t.Fatal(payload)
		}
		out[id] = v
	}
	return out
}

func TestConditionsWindowUsesBlockTime(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	c.atDayTime(t, time.Hour) // 01:00: not
	e := c.Envs[0]
	e.conditions(t)
	if p, _ := c.attestCalls(t, 0, "conditions"); len(p) != 0 {
		t.Fatal(p)
	}
	c.atDayTime(t, 30*time.Minute)
	e.conditions(t)
	periods, payloads := c.attestCalls(t, 0, "conditions")
	if len(periods) != 1 || periods[0] != c.today() {
		t.Fatal(periods)
	}
	got := entries(t, payloads[0])
	self := strconv.FormatUint(c.W.Identities[0].RelayerID, 10)
	if len(got) != 4 || got[self] != "uuuu" {
		t.Fatal(payloads[0])
	}
	for id, v := range got {
		// no report yet, so trusted is unknown
		if id != self && v != "1u11" {
			t.Fatal(payloads[0])
		}
	}
	// once a day
	c.advance(t, 10*time.Minute)
	e.conditions(t)
	if p, _ := c.attestCalls(t, 0, "conditions"); len(p) != 1 {
		t.Fatal(p)
	}
}

// The attest call of a day is repeated hourly while its outcome is not known.
func TestConditionsRetriedHourly(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	calls := new(int)
	e.L.Ten.Attest = lostAttest{attestAPI: e.L.Ten.Attest, period: c.today(), calls: calls}
	e.conditions(t)
	e.conditions(t)
	if *calls != 1 {
		t.Fatal(*calls)
	}
	c.advance(t, time.Hour) // outside the window: the stored payload still goes
	e.conditions(t)
	if p, _ := c.attestCalls(t, 0, "conditions"); len(p) != 1 || *calls != 2 {
		t.Fatal(p, *calls)
	}
}

type failingChain struct{ credits.Chain }

func (failingChain) Block(context.Context, int64) (credits.Block, error) {
	return credits.Block{}, credits.ErrUnreachable
}

type failingDelegations struct {
	credits.Chain
	of [32]byte
}

func (f failingDelegations) Delegations(ctx context.Context, w [32]byte) ([]credits.Delegation, error) {
	if w == f.of {
		return nil, credits.ErrBadResponse
	}
	return f.Chain.Delegations(ctx, w)
}

// A source of ours or of a candidate that fails gives u, never 0, and stops nothing else.
func TestUnreachableIsUnknown(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	ids := c.W.Identities
	e.L.Chain = failingDelegations{c.W.Chain(), ids[1].NodeWallet}
	rec, err := e.L.Ten.Registry.Relayer(ctx, ids[2].RelayerID)
	must(t, err)
	e.L.DialRemote = func(addr string) credits.Chain {
		if addr == rec.NodeAPI {
			return failingChain{c.W.Chain()}
		}
		return c.W.Chain()
	}
	rec3, err := e.L.Ten.Registry.Relayer(ctx, ids[3].RelayerID)
	must(t, err)
	if rec3.NodeAPI == rec.NodeAPI {
		e.L.DialRemote = nil
		t.Fatal("the seeded records share a node API: ", rec.NodeAPI)
	}
	c.delegations(ids[3].NodeWallet, 499_999) // below the minimum
	e.conditions(t)
	_, payloads := c.attestCalls(t, 0, "conditions")
	got := entries(t, payloads[0])
	want := map[int]string{1: "uu11", 2: "1uu1", 3: "0u11"}
	for i, v := range want {
		if got[strconv.FormatUint(ids[i].RelayerID, 10)] != v {
			t.Fatal(i, payloads[0])
		}
	}
}

type failingBonds struct{ contracts.Bonds }

func (failingBonds) Params(context.Context) (map[string]string, error) {
	return nil, errors.New("unreachable")
}

func TestBondElement(t *testing.T) {
	c := attestCluster(t, 4)
	e := c.Envs[0]
	e.refresh(t)
	ids := c.W.Identities
	node, key := ids[1].NodeWallet, ids[1].Signer.Address()
	if got := e.L.BondElement(ctx, node, key, common.Address{}, false); got != cert.True {
		t.Fatal("locked bond", got)
	}
	// an applicant's wallet in Registry against the bond's
	if got := e.L.BondElement(ctx, node, key, ids[1].Wallet.Address(), false); got != cert.True {
		t.Fatal("same wallet", got)
	}
	if got := e.L.BondElement(ctx, node, key, ids[2].Wallet.Address(), false); got != cert.False {
		t.Fatal("other wallet", got)
	}
	// Bonds holds another key for that wallet than Registry's
	if got := e.L.BondElement(ctx, node, ids[2].Signer.Address(), common.Address{}, false); got != cert.False {
		t.Fatal("other key", got)
	}
	e.L.Ten.Bonds = failingBonds{e.L.Ten.Bonds}
	if got := e.L.BondElement(ctx, node, key, common.Address{}, false); got != cert.Unknown {
		t.Fatal("unreachable", got)
	}

	// before the genesis the bonds are bound and not locked
	o := newClusterOf(t, sim.Options{Relayers: 3, Founders: 3, NoGenesis: true})
	l, w := o.Envs[0].L, o.W.Identities[1]
	if got := l.BondElement(ctx, w.NodeWallet, w.Signer.Address(), common.Address{}, false); got != cert.False {
		t.Fatal("unlocked", got)
	}
	if got := l.BondElement(ctx, w.NodeWallet, w.Signer.Address(), common.Address{}, true); got != cert.True {
		t.Fatal("bootstrap", got)
	}
}

func TestExpiringDelegationWarns(t *testing.T) {
	c := attestCluster(t, 4)
	e := c.Envs[0]
	self := c.W.Identities[0].NodeWallet
	c.delegations(self, 300_000, 200_000)
	c.atDayTime(t, 3*time.Hour)
	e.conditions(t)
	if slices.Contains(e.L.Alarms, "delegation-expiring") {
		t.Fatal(e.L.Alarms)
	}
	c.W.SetDelegations(self, []credits.Delegation{{From: [32]byte{1}, Sum: 1_000_000,
		ValidUntil: c.W.NowMs()/1000 + 29*86400, Coeff: 4}})
	e.conditions(t)
	if !slices.Contains(e.L.Alarms, "delegation-expiring") {
		t.Fatal(e.L.Alarms)
	}
}

type countingTally struct {
	contracts.Tally
	payloads *[]string
	lose     *int
}

func (x countingTally) SubmitVoters(ctx context.Context, day uint64, chunk int, payload, version string) (string, error) {
	*x.payloads = append(*x.payloads, payload)
	if *x.lose > 0 {
		*x.lose--
		return "", credits.ErrOutcomeUnknown
	}
	return x.Tally.SubmitVoters(ctx, day, chunk, payload, version)
}

func TestVotersToTally(t *testing.T) {
	c := attestCluster(t, 4)
	c.healthy()
	a, b, d := [32]byte{0xaa}, [32]byte{0xbb}, [32]byte{0xcc}
	for _, w := range [][32]byte{b, a, d} {
		_, err := c.W.RegisterVoter(w)
		must(t, err)
	}
	c.delegations(a, 400_000, 200_000)
	c.delegations(b, 100)
	c.atDayTime(t, 10*time.Minute)
	sent := make([]*[]string, len(c.Envs))
	lose := make([]*int, len(c.Envs))
	for i, e := range c.Envs {
		sent[i], lose[i] = new([]string), new(int)
		e.L.Chain = failingDelegations{c.W.Chain(), d}
		e.L.Ten.Tally = countingTally{e.L.Ten.Tally, sent[i], lose[i]}
	}
	step := func(e *env) {
		t.Helper()
		e.refresh(t)
		must(t, e.L.VotersStep(ctx))
	}
	*lose[0] = 1
	step(c.Envs[0])
	want := "0|1|" + base58Of(a) + ":1," + base58Of(b) + ":0," + base58Of(d) + ":u"
	if len(*sent[0]) != 1 || (*sent[0])[0] != want {
		t.Fatal(*sent[0])
	}
	step(c.Envs[0])
	if len(*sent[0]) != 1 {
		t.Fatal("again within the hour")
	}
	c.advance(t, time.Hour)
	step(c.Envs[0]) // the lost one goes again: "pending 1"
	if len(*sent[0]) != 2 || (*sent[0])[1] != want {
		t.Fatal(*sent[0])
	}
	c.atDayTime(t, 10*time.Minute)
	for _, e := range c.Envs {
		step(e)
	}
	v, err := c.W.Ten(0).Tally.Voter(ctx, a)
	must(t, err)
	if v.Eligible != 1 {
		t.Fatal(v)
	}
	// decided as this relayer sees it: nothing more is sent
	n := len(*sent[0])
	c.advance(t, time.Hour)
	step(c.Envs[0])
	c.advance(t, time.Hour)
	step(c.Envs[0])
	if len(*sent[0]) != n {
		t.Fatal(*sent[0])
	}
	// never to Attest
	for i := range c.Envs {
		if p, _ := c.attestCalls(t, i, "voters"); len(p) != 0 {
			t.Fatal(p)
		}
	}
}
