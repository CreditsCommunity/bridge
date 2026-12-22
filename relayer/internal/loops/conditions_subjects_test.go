package loops_test

import (
	"context"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/sim"
)

// applicantCluster is four members and spares, which may apply.
func applicantCluster(t *testing.T, spares int) *cluster {
	t.Helper()
	c := newClusterOf(t, sim.Options{Relayers: 4, Founders: 4, Spares: spares, CreditsBlock: 30 * time.Second})
	for _, e := range c.Envs {
		e.L.Version = "0.1.0"
		e.L.Cfg.Relayer.FullNodeMinAge = 50
	}
	c.healthy()
	return c
}

// apply makes identity i an applicant of Registry.
func (c *cluster) apply(t *testing.T, i int) uint64 {
	t.Helper()
	id := c.W.Identities[i]
	chain := new(big.Int).SetUint64(c.W.ChainID())
	nonce, err := c.W.Registry(i).ApplyNonce(ctx, id.NodeWallet)
	must(t, err)
	d := eip712.Digest(eip712.BindDomain(chain), eip712.Bind{NodeWallet: id.NodeWallet, EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, ChainID: chain, CreditsContract: c.W.Bridge(), Nonce: nonce})
	ws, err := id.Wallet.SignDigest(d)
	must(t, err)
	ss, err := id.Signer.SignDigest(d)
	must(t, err)
	out, err := c.W.Registry(i).ApplyRelayer(ctx, contracts.Application{EvmWallet: id.Wallet.Address(),
		EvmSigner: id.Signer.Address(), CsReturn: id.CsReturn, SignatureURL: "https://r.example/s",
		NodeAPI: "https://r.example:9090", Version: "0.1.0", WalletSig: ws, SignerSig: ss})
	must(t, err)
	return out
}

// relayStatus carries the RelayerStatus fields to Attest, signed by three members.
func (c *cluster) relayStatus(t *testing.T, s cert.StatusValues) error {
	t.Helper()
	f, err := cert.NewRelayerStatus(s)
	must(t, err)
	_, err = c.W.Attest(0).Relay(ctx, c.W.Sign(f, 0, 1, 2))
	return err
}

func (c *cluster) statusOf(t *testing.T, i int) cert.StatusValues {
	t.Helper()
	s, ok, err := c.W.Registry(0).RelayerStatus(ctx, c.W.Identities[i].NodeWallet)
	must(t, err)
	if !ok {
		t.Fatal("no status of", i)
	}
	return s
}

func idText(id uint64) string { return strconv.FormatUint(id, 10) }

// submitting records what is sent and answered; with fail, the first call gets it and does not reach Attest.
type submitting struct {
	attestAPI
	payloads *[]string
	errs     *[]error
	fail     error
}

func (a submitting) Attest(ctx context.Context, period uint64, kind, payload, version string) (string, error) {
	*a.payloads = append(*a.payloads, payload)
	if a.fail != nil && len(*a.payloads) == 1 {
		*a.errs = append(*a.errs, a.fail)
		return "", a.fail
	}
	out, err := a.attestAPI.Attest(ctx, period, kind, payload, version)
	*a.errs = append(*a.errs, err)
	return out, err
}

func (c *cluster) record(i int, fail error) (payloads *[]string, errs *[]error) {
	payloads, errs = new([]string), new([]error)
	e := c.Envs[i]
	e.L.Ten.Attest = submitting{e.L.Ten.Attest, payloads, errs, fail}
	return payloads, errs
}

// membersAttest steps every member; each payload must be taken and name exactly want.
func (c *cluster) membersAttest(t *testing.T, want ...uint64) {
	t.Helper()
	for i := range 4 {
		payloads, errs := c.record(i, nil)
		c.Envs[i].conditions(t)
		c.Envs[i].L.Ten.Attest = c.Envs[i].L.Ten.Attest.(submitting).attestAPI
		if len(*payloads) != 1 || (*errs)[0] != nil {
			t.Fatal(i, *payloads, *errs)
		}
		got := entries(t, (*payloads)[0])
		if len(got) != len(want) {
			t.Fatal(i, (*payloads)[0], want)
		}
		for _, id := range want {
			if _, ok := got[idText(id)]; !ok {
				t.Fatal(i, (*payloads)[0], want)
			}
		}
	}
}

func (c *cluster) memberIDs() (out []uint64) {
	for i := range 4 {
		out = append(out, c.W.Identities[i].RelayerID)
	}
	return out
}

func (c *cluster) decidedDelegations(t *testing.T) {
	t.Helper()
	got, err := c.W.Attest(0).Conditions(ctx, c.W.Identities[1].RelayerID)
	must(t, err)
	if got.Today[0] != cert.True {
		t.Fatal("not attested", got.Today)
	}
}

// One id Attest does not hold would have the whole payload refused (Attest.java "mismatch: subject").
func TestApplicantNotYetAtAttestIsLeftOut(t *testing.T) {
	c := applicantCluster(t, 1)
	applicant := c.apply(t, 4)
	c.atDayTime(t, 10*time.Minute)
	c.membersAttest(t, c.memberIDs()...)
	c.decidedDelegations(t)

	// once its status is there, it is in
	must(t, c.relayStatus(t, c.statusOf(t, 4)))
	c.atDayTime(t, 10*time.Minute)
	c.membersAttest(t, append(c.memberIDs(), applicant)...)
}

// A full mirror refuses the statuses of later applicants: the members' conditions go on every day.
func TestFullMirrorDoesNotStopConditions(t *testing.T) {
	c := applicantCluster(t, 3)
	for i := range 60 {
		must(t, c.relayStatus(t, cert.StatusValues{Seq: uint64(1000 + i), RelayerID: uint64(1000 + i),
			NodeWallet: [32]byte{0xfe, byte(i)}, Status: contracts.RelayerCancelled}))
	}
	for i := 4; i < 7; i++ {
		c.apply(t, i)
		if err := c.relayStatus(t, c.statusOf(t, i)); err == nil || c.W.LastRefusal() != "limit: mirror" {
			t.Fatal(err, c.W.LastRefusal())
		}
	}
	for range 3 {
		c.atDayTime(t, 10*time.Minute)
		c.membersAttest(t, c.memberIDs()...)
		c.decidedDelegations(t)
	}
}

// unsettling fails the reads that would tell whether Attest holds the wallet's record.
type unsettling struct {
	attestAPI
	key string // prefix of the wallet's certificate key
	id  uint64
}

func (a unsettling) CertDone(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
	if ty == cert.RelayerStatus && len(key) > len(a.key) && key[:len(a.key)] == a.key {
		return contracts.CertDone{}, credits.ErrUnreachable
	}
	return a.attestAPI.CertDone(ctx, ty, key)
}

func (a unsettling) Conditions(ctx context.Context, id uint64) (contracts.ConditionsState, error) {
	if id == a.id {
		return contracts.ConditionsState{}, contracts.ErrTimedBudget
	}
	return a.attestAPI.Conditions(ctx, id)
}

// unsettledCluster builds a cluster whose env 0 cannot tell whether identity i is held, and whose first call fails with fail.
func unsettledCluster(t *testing.T, i int, fail error) (c *cluster, id uint64, payloads *[]string) {
	t.Helper()
	c = applicantCluster(t, 1)
	if i < 4 {
		id = c.W.Identities[i].RelayerID
	} else {
		id = c.apply(t, i)
		must(t, c.relayStatus(t, c.statusOf(t, i))) // held, but env 0 cannot see it
	}
	c.atDayTime(t, 10*time.Minute)
	e := c.Envs[0]
	e.L.Ten.Attest = unsettling{e.L.Ten.Attest, base58Of(c.W.Identities[i].NodeWallet) + ":", id}
	payloads, _ = c.record(0, fail)
	e.conditions(t)
	c.advance(t, time.Hour)
	e.conditions(t)
	return c, id, payloads
}

func has(t *testing.T, payload string, id uint64) bool {
	t.Helper()
	_, ok := entries(t, payload)[idText(id)]
	return ok
}

func TestUnsettledSubjects(t *testing.T) {
	refusedCall := &contracts.CallError{NodeCode: 1, NodeMessage: "call to contract failed"}

	// a member stays on the first send and goes off the next when the first was refused
	_, id, p := unsettledCluster(t, 1, refusedCall)
	if len(*p) != 2 || !has(t, (*p)[0], id) || has(t, (*p)[1], id) {
		t.Fatal(*p)
	}
	// an outcome that is unknown is not a refusal: the member stays
	_, id, p = unsettledCluster(t, 1, credits.ErrOutcomeUnknown)
	if len(*p) != 2 || (*p)[0] != (*p)[1] || !has(t, (*p)[1], id) {
		t.Fatal(*p)
	}
	// an applicant is left out at once
	_, id, p = unsettledCluster(t, 4, nil)
	if len(*p) != 1 || has(t, (*p)[0], id) || len(entries(t, (*p)[0])) != 4 {
		t.Fatal(*p)
	}
}

// paidOnly counts getConditions; hidden has no free evidence.
type paidOnly struct {
	attestAPI
	paid   *int
	hidden bool
}

func (a paidOnly) CertDone(ctx context.Context, ty cert.Type, key string) (contracts.CertDone, error) {
	if a.hidden {
		return contracts.CertDone{State: "none"}, nil
	}
	return a.attestAPI.CertDone(ctx, ty, key)
}

func (a paidOnly) Conditions(ctx context.Context, id uint64) (contracts.ConditionsState, error) {
	*a.paid++
	return a.attestAPI.Conditions(ctx, id)
}

// getCertDone settles an applied status for free; only the rest is asked with the paid getConditions.
func TestPaidReadOnlyWhenNeeded(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		c := applicantCluster(t, 1)
		id := c.apply(t, 4)
		must(t, c.relayStatus(t, c.statusOf(t, 4)))
		c.atDayTime(t, 10*time.Minute)
		e := c.Envs[0]
		paid := new(int)
		e.L.Ten.Attest = paidOnly{e.L.Ten.Attest, paid, hidden}
		payloads, _ := c.record(0, nil)
		e.conditions(t)
		if len(*payloads) != 1 || !has(t, (*payloads)[0], id) || len(entries(t, (*payloads)[0])) != 5 {
			t.Fatal(*payloads)
		}
		if want := map[bool]int{false: 0, true: 5}[hidden]; *paid != want {
			t.Fatal(hidden, *paid)
		}
	}
}

// manyRelayers lists n applicants, of which ids 33 to 40 are Active.
type manyRelayers struct {
	contracts.Registry
	n int
}

func crowdWallet(id uint64) [32]byte { return [32]byte{0xc0, byte(id)} }

func (m manyRelayers) Relayers(context.Context) (out []contracts.Relayer, err error) {
	for id := uint64(1); id <= uint64(m.n); id++ {
		status := contracts.RelayerApplied
		if id > 32 && id <= 40 {
			status = contracts.RelayerActive
		}
		out = append(out, contracts.Relayer{ID: id, NodeWallet: crowdWallet(id), Status: status,
			NodeAPI: "node-" + idText(id)})
	}
	return out, nil
}

func (m manyRelayers) RelayerStatus(context.Context, [32]byte) (cert.StatusValues, bool, error) {
	return cert.StatusValues{}, false, nil
}

// holdsAll holds every id of manyRelayers and takes any payload.
type holdsAll struct {
	attestAPI
	payloads *[]string
}

func (a holdsAll) Conditions(_ context.Context, id uint64) (contracts.ConditionsState, error) {
	return contracts.ConditionsState{ID: id, NodeWallet: crowdWallet(id), Status: contracts.RelayerApplied}, nil
}

func (a holdsAll) Attest(_ context.Context, _ uint64, _, payload, _ string) (string, error) {
	*a.payloads = append(*a.payloads, payload)
	return "accepted", nil
}

// slowChain answers no block before its caller gives up.
type slowChain struct{ credits.Chain }

func (slowChain) Block(ctx context.Context, _ int64) (credits.Block, error) {
	<-ctx.Done()
	return credits.Block{}, credits.ErrUnreachable
}

const partBudget = 100 * time.Millisecond

type crowd struct {
	c        *cluster
	mu       sync.Mutex
	dialled  []string
	payloads []string
}

func (x *crowd) wire() {
	e := x.c.Envs[0]
	e.L.PartBudget = partBudget
	e.L.Ten.Registry = manyRelayers{e.L.Ten.Registry, 64}
	e.L.Ten.Attest = holdsAll{e.L.Ten.Attest, &x.payloads}
	e.L.DialRemote = func(addr string) credits.Chain {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.dialled = append(x.dialled, addr)
		return slowChain{x.c.W.Chain()}
	}
}

// step runs one ConditionsStep, which must stay near the budget of a part; it gives what it dialled.
func (x *crowd) step(t *testing.T) []string {
	t.Helper()
	e := x.c.Envs[0]
	e.refresh(t)
	before, start := len(x.dialled), time.Now()
	must(t, e.L.ConditionsStep(ctx))
	if took := time.Since(start); took > partBudget+2*time.Second {
		t.Fatal("step held the cycle", took)
	}
	return slices.Clone(x.dialled[before:])
}

// 64 candidates that never answer: parts of at most 8, Active first then by id, one payload at the end, and the
// progress survives a restart.
func TestSlowCandidatesAreReadInParts(t *testing.T) {
	x := &crowd{c: applicantCluster(t, 0)}
	x.c.atDayTime(t, 10*time.Minute)
	x.wire()
	first := x.step(t)
	slices.Sort(first)
	want := []string{"node-33", "node-34", "node-35", "node-36", "node-37", "node-38", "node-39", "node-40"}
	if !slices.Equal(first, want) || len(x.payloads) != 0 {
		t.Fatal(first, x.payloads)
	}
	e := x.c.Envs[0]
	e.start(t) // restart
	e.L.Version, e.L.Cfg.Relayer.FullNodeMinAge = "0.1.0", 50
	x.wire()
	second := x.step(t)
	if len(second) == 0 || len(second) > 8 || !slices.Contains(second, "node-1") {
		t.Fatal(second)
	}
	for steps := 2; len(x.payloads) == 0; steps++ {
		if steps > 20 {
			t.Fatal("never complete")
		}
		if got := x.step(t); len(got) > 8 {
			t.Fatal(got)
		}
	}
	got := entries(t, x.payloads[0])
	if len(got) != 64 || got["1"] != "0uu0" || got["64"] != "0uu0" || len(x.dialled) != 64 {
		t.Fatal(len(x.dialled), x.payloads[0])
	}
}

// What is not read when the hour ends is unknown.
func TestHourEndLeavesUnread(t *testing.T) {
	x := &crowd{c: applicantCluster(t, 0)}
	x.c.atDayTime(t, 10*time.Minute)
	x.wire()
	read := len(x.step(t))
	x.c.advance(t, time.Hour)
	if got := x.step(t); len(got) != 0 || len(x.payloads) != 1 {
		t.Fatal(got, x.payloads)
	}
	got := entries(t, x.payloads[0])
	unread := 0
	for _, v := range got {
		if v == "uuuu" {
			unread++
		}
	}
	if len(got) != 64 || unread != 64-read {
		t.Fatal(read, unread, x.payloads[0])
	}
}
