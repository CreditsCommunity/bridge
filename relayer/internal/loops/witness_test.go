package loops_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

// reports counts the reportMintSigs calls in Mint's history by relayer i.
func (c *cluster) reports(t *testing.T, i int) (n int) {
	t.Helper()
	rows, err := c.W.Chain().ContractTxs(ctx, c.W.Address(cert.TargetMint), 0, 100)
	must(t, err)
	for _, r := range rows {
		if r.Method == "reportMintSigs" && r.Source == c.W.Identities[i].NodeWallet {
			n++
		}
	}
	return n
}

func report(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ReportMintStep(ctx, e.L))
}

// forge is what a colluding threshold does: deposit id minted to another recipient, signed by the relayers ids.
func (c *cluster) forge(t *testing.T, id uint64, ids ...int) cert.Fact {
	t.Helper()
	f := c.W.MintFact(id)
	fields := slices.Clone(f.Fields)
	other := user(9)
	fields[1] = hexutil.Encode(other[:])
	bad, err := cert.Parse(cert.Mint, strings.Join(fields, "|"), "")
	must(t, err)
	s := c.W.Sign(bad, ids...)
	must(t, c.W.Mint(ids[0]).Mint(ctx, s.Fact, s.Sigs))
	return bad
}

// A minted deposit is compared also by a relayer that never signed it: its own data goes to reportMintSigs, which is
// what puts Mint in mismatch.
func TestForgedMintIsWitnessed(t *testing.T) {
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	bad := c.forge(t, 0, 0, 1)
	e := c.Envs[2]
	e.cycle(t)
	mine, ok := e.signed(t, cert.Mint, 0)
	if !ok || mine.FieldsText() != c.W.MintFact(0).FieldsText() || !e.alarm("mint-differs") {
		t.Fatal(ok, e.L.Alarms)
	}
	h, have, err := e.Store.SignedMint(0)
	must(t, err)
	rec, err := c.W.Mint(0).MintRecord(ctx, 0)
	must(t, err)
	if !have || h == bad.StructHash(c.W.Bridge()) || rec.Other != h || c.reports(t, 2) != 1 {
		t.Fatalf("%+v %d", rec, c.reports(t, 2))
	}
	e.cycle(t) // signed once, reported once
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 2) != 1 {
		t.Fatal("reported again")
	}
	c.Envs[0].cycle(t)
	m, open, err := c.W.Mint(0).Mismatch(ctx)
	must(t, err)
	if !open || m.DepositID != 0 {
		t.Fatal("no mismatch")
	}
}

// mintAdapter names contracts.Mint so that embedding it does not hide its method Mint.
type mintAdapter = contracts.Mint

// failingReport is a node that does not take reportMintSigs.
type failingReport struct{ mintAdapter }

func (failingReport) ReportMintSigs(context.Context, cert.Fact, [][65]byte) (string, error) {
	return "", errors.New("connection refused")
}

func (e *env) archived(t *testing.T, id uint64) bool {
	t.Helper()
	_, _, final, ok, err := e.Store.Record("mints", id)
	must(t, err)
	return ok && final
}

func TestDifferingMintNotArchivedBeforeItsReport(t *testing.T) {
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[2]
	must(t, e.L.Refresh(ctx)) // the watchdog fails: nothing is kept or signed
	must(t, loops.DepositStep(ctx, e.L))
	c.forge(t, 0, 0, 1)
	c.jump(t, 11*time.Minute)
	report(t, e)
	if e.archived(t, 0) {
		t.Fatal("archived before the comparison")
	}
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	mint := e.L.Ten.Mint
	e.L.Ten.Mint = failingReport{mint}
	if err := loops.ReportMintStep(ctx, e.L); err == nil || e.archived(t, 0) || !e.alarm("mint-differs") {
		t.Fatal(err, e.L.Alarms)
	}
	e.L.Ten.Mint = mint
	report(t, e)
	if c.reports(t, 2) != 1 {
		t.Fatal("not reported")
	}
	report(t, e)
	if !e.archived(t, 0) || c.reports(t, 2) != 1 {
		t.Fatal("not archived after the report")
	}
}

// bySigner are the identities in signer order: the bits of a mint record's mask.
func (c *cluster) bySigner() []int {
	ids := seq(len(c.Envs))
	slices.SortFunc(ids, func(a, b int) int {
		x, y := c.W.Identities[a].Signer.Address(), c.W.Identities[b].Signer.Address()
		return bytes.Compare(x[:], y[:])
	})
	return ids
}

// After a set change a mint record's mask speaks of other members: it keeps no report back.
func TestReportAfterSetChange(t *testing.T) {
	for _, forged := range []bool{true, false} {
		c := newCluster(t, 3)
		c.W.Deposit(user(1), 100*usd, 0)
		c.finalize()
		order := c.bySigner()
		first, second, last := order[0], order[1], order[2]
		e := c.Envs[last]
		if forged {
			c.forge(t, 0, first, second)
		}
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
		if !forged {
			c.mintDirect(t, 0, first, second)
		}
		c.W.AdvanceCreditsBlocks(5)
		set := c.W.SignerSetFact(1, []int{second, last}, false)
		if _, err := c.W.Mint(first).Relay(ctx, c.W.Sign(set, first, second)); err != nil {
			t.Fatalf("set: %v (%s)", err, c.W.LastRefusal())
		}
		c.W.AdvanceCreditsBlocks(5)
		e.refresh(t)
		rec, err := c.W.Mint(0).MintRecord(ctx, 0)
		must(t, err)
		if i := e.L.Self.MemberIndex[cert.TargetMint]; i != 1 || rec.Mask&(1<<i) == 0 {
			t.Fatal("the test needs the bit of another member", i, rec.Mask)
		}
		must(t, loops.ReportMintStep(ctx, e.L))
		report(t, e)
		c.W.AdvanceCreditsBlocks(2)
		if c.reports(t, last) != 1 {
			t.Fatal(forged, c.reports(t, last))
		}
	}
}

// Under a set that has not changed the mask still spares the fee.
func TestReportSparedWhenInTheMask(t *testing.T) {
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.refresh(t)
	must(t, loops.DepositStep(ctx, e.L))
	c.mintDirect(t, 0, 0, 1)
	c.W.AdvanceCreditsBlocks(2)
	report(t, e)
	c.W.AdvanceCreditsBlocks(2)
	if c.reports(t, 0) != 0 {
		t.Fatal("paid for a signature already there")
	}
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
