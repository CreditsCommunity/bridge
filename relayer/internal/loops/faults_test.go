//go:build faults

package loops_test

import (
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
)

func (e *env) fault(t *testing.T, text string) {
	t.Helper()
	s, err := faults.Parse(text)
	must(t, err)
	e.Faults = s
	e.start(t)
}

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

// signedThenMinted is a deposit every relayer signed, minted with R1's and R2's data.
func signedThenMinted(t *testing.T, c *cluster) {
	t.Helper()
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	for _, e := range c.Envs {
		e.refresh(t)
		must(t, loops.DepositStep(ctx, e.L))
	}
	c.mintDirect(t, 0, 0, 1)
}

func report(t *testing.T, e *env) {
	t.Helper()
	e.refresh(t)
	must(t, loops.ReportMintStep(ctx, e.L))
}

func TestReportMintSigsWithinTenMinutes(t *testing.T) {
	for after, want := range map[time.Duration]int{3 * time.Minute: 1, 11 * time.Minute: 0} {
		c := newCluster(t, 3)
		signedThenMinted(t, c)
		c.jump(t, after)
		for _, e := range c.Envs {
			report(t, e)
			report(t, e)
		}
		if c.reports(t, 2) != want || c.reports(t, 0) != 0 || c.reports(t, 1) != 0 {
			t.Fatal(after, c.reports(t, 0), c.reports(t, 1), c.reports(t, 2))
		}
		rec, err := c.W.Mint(0).MintRecord(ctx, 0)
		must(t, err)
		if want == 1 && rec.Mask != 7 {
			t.Fatal(rec.Mask)
		}
		// past the 10 minutes the record is archived for the participation counts
		c.jump(t, 11*time.Minute)
		report(t, c.Envs[2])
		if _, _, final, ok, _ := c.Envs[2].Store.Record("mints", 0); !ok || !final {
			t.Fatal("not archived")
		}
		if c.reports(t, 2) != want {
			t.Fatal("reported again")
		}
	}
}

func TestCrashAfterStoreRepeatsSameData(t *testing.T) {
	c := newCluster(t, 3)
	c.W.Deposit(user(1), 100*usd, 0)
	c.finalize()
	e := c.Envs[0]
	e.fault(t, "crash-after-store=sign-Mint")
	e.refresh(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("no crash")
			}
		}()
		_ = loops.DepositStep(ctx, e.L)
	}()
	before, ok, err := e.Store.Cert(cert.Mint, "0")
	must(t, err)
	if _, published, _ := e.Pub.GetCert(cert.Mint, "0"); !ok || published {
		t.Fatal("not stored before signing")
	}
	e.fault(t, "")
	e.cycle(t)
	after, _, err := e.Store.Cert(cert.Mint, "0")
	must(t, err)
	file, published, err := e.Pub.GetCert(cert.Mint, "0")
	must(t, err)
	if !published || after.Hash != before.Hash || after.Fields != before.Fields || file.Fields != before.Fields {
		t.Fatal(before, after)
	}
	e.cycle(t)
	if again, _, _ := e.Pub.GetCert(cert.Mint, "0"); again != file {
		t.Fatal("not identical")
	}
}

func TestWrongMintFaultLeavesOrphan(t *testing.T) {
	c := newCluster(t, 3)
	c.Envs[2].fault(t, "wrong-mint")
	signedThenMinted(t, c)
	f, ok := c.Envs[2].signed(t, cert.Mint, 0)
	if !ok || f.Fields[2] != "100000001" {
		t.Fatal(f.Fields)
	}
	// also long after: other data is the witness's, not participation
	c.jump(t, 11*time.Minute)
	for _, e := range c.Envs {
		report(t, e)
	}
	if !c.Envs[2].alarm("mint-differs") || c.Envs[0].alarm("mint-differs") {
		t.Fatal(c.Envs[2].L.Alarms, c.Envs[0].L.Alarms)
	}
	report(t, c.Envs[2])
	rec, err := c.W.Mint(0).MintRecord(ctx, 0)
	must(t, err)
	if c.reports(t, 2) != 1 || rec.Other != f.StructHash(c.W.Bridge()) || rec.OtherMask == 0 {
		t.Fatalf("%d %+v", c.reports(t, 2), rec)
	}
}
