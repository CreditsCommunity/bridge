// The faults suites (plan Task 39): relayers that are down, silent, cut off or wrong, on the real contracts, in two
// suites on their own networks since one does not fit a job: `faults` is about signatures that are missing or late,
// `faults-chain` about what a relayer reads or is being wrong. What only needs the relayers' own rules is in internal/acceptance on simulated chains; here are the cases that real processes,
// the real contracts and the two Polygon sources add.

package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/e2e/rpcproxy"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// quiet is how long something that must not move is watched.
const quiet = 2 * time.Minute

func faultsSuite(e *harness.Env) []Scenario {
	f := &faulty{e: e}
	return append(userPath(e, "genesis", "deposit-and-conversion"),
		Scenario{"withheld-relays", f.withheldRelays},
		Scenario{"withheld-per-channel", f.withheldBurns},
		// before https-down, which restarts R6 and R7: see postsAlone
		Scenario{"unreadable-signature-url", f.postsAlone},
		Scenario{"https-down", f.httpsDown},
		Scenario{"withheld-mint-order", f.withheldMintOrder},
		Scenario{"kill-between-store-and-send", f.killedAfterStore},
	)
}

func chainFaultsSuite(e *harness.Env) []Scenario {
	f := &faulty{e: e}
	return append(userPath(e, "genesis", "deposit-and-conversion"),
		Scenario{"unadmitted-version", f.unadmitted},
		Scenario{"forked-log", f.forkedLog},
		Scenario{"evm-reorg", f.reorg},
		Scenario{"lagging-copy", f.laggingCopy},
		Scenario{"spurious-pause", f.spuriousPause},
		Scenario{"digest-divergence", f.divergentDigest},
	)
}

// faulty is what the scenarios of the suite share: how many deposits have been made.
type faulty struct {
	e        *harness.Env
	deposits int
	// restarted are the relayers a scenario has stopped and started again
	restarted map[int]bool
}

// restart stops each of the relayers and starts it with the fault.
func (f *faulty) restart(fault string, relayers ...int) error {
	for _, i := range relayers {
		if err := f.e.StopRelayer(i); err != nil {
			return err
		}
		if err := f.e.StartRelayer(i, fault, ""); err != nil {
			return err
		}
		if f.restarted == nil {
			f.restarted = map[int]bool{}
		}
		f.restarted[i] = true
	}
	return nil
}

func (f *faulty) stop(relayers ...int) error {
	for _, i := range relayers {
		if err := f.e.StopRelayer(i); err != nil {
			return err
		}
	}
	return nil
}

// newcomer deposits for a wallet of its own, and returns the deposit and the wallet.
func (f *faulty) newcomer(ctx context.Context) (uint64, harness.Wallet, error) {
	f.deposits++
	name := fmt.Sprintf("newcomer %d", f.deposits)
	user := harness.TestWallet(name)
	id, err := f.e.DepositUSDC(ctx, harness.TestUser(name), deposit, user.Public(), 0)
	return id, user, err
}

// credit waits until the deposit is minted and its order has credited the user.
func (f *faulty) credit(ctx context.Context, id uint64, user harness.Wallet) error {
	if err := f.e.WaitMinted(ctx, id); err != nil {
		return err
	}
	return f.e.Wait(ctx, 8*time.Minute, fmt.Sprintf("the order of deposit %d to credit the user", id),
		func() (bool, error) {
			b, err := f.e.Ten.Token.BalanceOf(ctx, user.Public())
			return b > 0, err
		})
}

// burn burns csUSDC of the smoke's user, the least Token takes; it holds what the first deposit left.
func (f *faulty) burn(ctx context.Context) (uint64, error) {
	return f.e.BurnForEvm(ctx, harness.TestWallet("user"), "6", harness.TestUser("recipient").Address)
}

// holds fails if moved says that something moved within quiet.
func (f *faulty) holds(ctx context.Context, what string, moved func() (bool, error)) error {
	for end := time.Now().Add(quiet); time.Now().Before(end); {
		if ok, err := moved(); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("%s, with too few to sign it", what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}

func (f *faulty) minted(ctx context.Context, id uint64) func() (bool, error) {
	return func() (bool, error) {
		r, err := f.e.Ten.Mint.MintRecord(ctx, id)
		return r.Status != 0, err
	}
}

func (f *faulty) recorded(ctx context.Context, id uint64) func() (bool, error) {
	return func() (bool, error) {
		_, ok, err := f.e.Ten.Custody.Withdrawal(ctx, id)
		return ok, err
	}
}

// Three silent members leave T of seven, and everything moves; with a fourth nothing does, and nothing wrong does.
func (f *faulty) withheldRelays(ctx context.Context) (string, error) {
	if err := f.restart("withhold=all", 0, 1, 2); err != nil {
		return "", err
	}
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	burned, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	if err := f.e.WaitRecorded(ctx, burned); err != nil {
		return "", err
	}
	if err := f.restart("withhold=all", 3); err != nil {
		return "", err
	}
	id, user, err = f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.holds(ctx, "the deposit was minted", f.minted(ctx, id)); err != nil {
		return "", err
	}
	if err := f.restart("", 3); err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	return fmt.Sprintf("with 3 silent a deposit was minted and burn %d recorded; with 4 a deposit waited %s and was "+
		"minted when the fourth came back", burned, quiet), f.restart("", 0, 1, 2)
}

// Four members that sign no Burn hold the requests: the balances stay as the requests left them, the lag shows and is
// alarmed, and the requests are recorded once they sign.
func (f *faulty) withheldBurns(ctx context.Context) (string, error) {
	if err := f.restart("withhold=Burn", 0, 1, 2, 3); err != nil {
		return "", err
	}
	user := harness.TestWallet("user")
	before, err := f.e.Ten.Token.BalanceOf(ctx, user.Public())
	if err != nil {
		return "", err
	}
	first, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	second, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	if err := f.holds(ctx, "a burn was recorded", f.recorded(ctx, first)); err != nil {
		return "", err
	}
	after, err := f.e.Ten.Token.BalanceOf(ctx, user.Public())
	if err != nil || before-after != 12*units.CsUSDC(1_000_000) {
		return "", fmt.Errorf("the balance went from %s to %s with two burns of 6: %v", before, after, err)
	}
	err = f.e.Wait(ctx, 6*time.Minute, "an honest relayer to show the lag and alarm it", func() (bool, error) {
		var status control.Status
		if err := ctlJSON(ctx, f.e, 4, &status, "status"); err != nil {
			return false, err
		}
		out, err := f.e.Ctl(ctx, 4, "alignment")
		if err != nil {
			return false, err
		}
		var list []struct {
			Channel string
			Lag     uint64
		}
		if err := json.Unmarshal(out, &list); err != nil {
			return false, err
		}
		lagging := slices.ContainsFunc(list, func(a struct {
			Channel string
			Lag     uint64
		}) bool {
			return strings.EqualFold(a.Channel, "burns") && a.Lag >= 2
		})
		alarmed := slices.ContainsFunc(status.Alarms, func(a string) bool { return strings.HasPrefix(a, "relay-lag") })
		return lagging && alarmed, fmt.Errorf("alarms %v, alignment %s", status.Alarms, out)
	})
	if err != nil {
		return "", err
	}
	if err := f.restart("", 0, 1, 2, 3); err != nil {
		return "", err
	}
	for _, id := range []uint64{first, second} {
		if err := f.e.WaitRecorded(ctx, id); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("burns %d and %d waited, alarmed, and were recorded once signed", first, second), nil
}

// postsOf counts the posts Registry took of the relayers.
func (f *faulty) postsOf(ctx context.Context, relayers ...int) (n int, err error) {
	for _, i := range relayers {
		p, err := f.e.Posts(ctx, i)
		if err != nil {
			return 0, err
		}
		n += p
	}
	return n, nil
}

// A relayer that publishes nothing still reads the others' files and completes a certificate with its own signature,
// so a post is needed only when those that publish are two fewer than the threshold.

// R5 to R7 publish nothing and R1 and R2 are down: two signatures can be read over HTTPS, nobody can gather four
// without a post in Registry, and a deposit is still minted and credited.
func (f *faulty) httpsDown(ctx context.Context) (string, error) {
	before, err := f.postsOf(ctx, 4, 5, 6)
	if err != nil {
		return "", err
	}
	if err := f.restart("no-https", 4, 5, 6); err != nil {
		return "", err
	}
	if err := f.stop(0, 1); err != nil {
		return "", err
	}
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	after, err := f.postsOf(ctx, 4, 5, 6)
	if err != nil || after <= before {
		return "", fmt.Errorf("Registry took no post of R5 to R7: %d before, %d after: %v", before, after, err)
	}
	for _, i := range []int{0, 1} {
		if err := f.e.StartRelayer(i, "", ""); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("with R5 to R7 on post alone and R1 and R2 down, so that without posts no relayer holds more "+
		"than 3 of the 4 signatures, deposit %d was minted and credited, %d posts taken",
		id, after-before), f.restart("", 4, 5, 6)
}

// With R1 to R3 down every one of the four left is needed, and the URLs of R6 and R7 answer nobody: their signatures
// reach the others only if each finds that its own published files cannot be read, and posts them in Registry. A deposit
// is minted and ordered, a burn recorded and paid.
//
// A relayer signs nothing new after a restart until it has read its own claim index through its public URL (spec 7.9),
// and nothing it logs or serves says when it has: so R6 and R7 must not have been restarted before their URLs break.
func (f *faulty) postsAlone(ctx context.Context) (string, error) {
	broken := []int{5, 6}
	for _, i := range broken {
		if f.restarted[i] {
			return "", fmt.Errorf("R%d was restarted: it may not have read its claim index yet", i+1)
		}
	}
	var before [2]int
	var since [2]int
	for n, i := range broken {
		p, err := f.e.Posts(ctx, i)
		if err != nil {
			return "", err
		}
		before[n], since[n] = p, len(f.e.RelayerLog(i))
	}
	if err := f.stop(0, 1, 2); err != nil {
		return "", err
	}
	var mends []func() error
	mend := func() (errs error) {
		for _, m := range mends {
			errs = errors.Join(errs, m())
		}
		return errs
	}
	defer func() { _ = mend() }()
	for _, i := range broken {
		m, err := f.e.BreakURL(ctx, i)
		if m != nil {
			mends = append(mends, m)
		}
		if err != nil {
			return "", err
		}
	}
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	burned, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	if err := f.e.WaitRecorded(ctx, burned); err != nil {
		return "", err
	}
	posted := 0
	for n, i := range broken {
		after, err := f.e.Posts(ctx, i)
		if err != nil || after <= before[n] {
			return "", fmt.Errorf("Registry took no post of R%d: %d before, %d after: %v", i+1, before[n], after, err)
		}
		posted += after - before[n]
		if !bytes.Contains(f.e.RelayerLog(i)[since[n]:], []byte("own published file not readable")) {
			return "", fmt.Errorf("R%d has not noticed that its URL cannot be read", i+1)
		}
	}
	// the claim page reads the relayers' published files
	if err := mend(); err != nil {
		return "", err
	}
	for _, i := range []int{0, 1, 2} {
		if err := f.e.StartRelayer(i, "", ""); err != nil {
			return "", err
		}
	}
	outcome, err := f.e.ClaimViaPage(ctx, 0, burned, harness.TestUser("depositor"))
	// the relayers, back, may have claimed it before the page does
	if err != nil || outcome != "paid" && outcome != "already-paid" {
		return "", fmt.Errorf("the claim of withdrawal %d was %q: %v", burned, outcome, err)
	}
	if err := f.e.WaitPaid(ctx, burned); err != nil {
		return "", err
	}
	return fmt.Sprintf("with the URLs of R6 and R7 answering nobody and R1 to R3 down, so that without posts no "+
		"relayer holds more than 3 of the 4 signatures: each of the two noticed it and posted, deposit %d was minted "+
		"and ordered, burn %d recorded and paid, %d posts taken", id, burned, posted), nil
}

// Four members that sign no MintOrder leave the deposit minted and not credited.
func (f *faulty) withheldMintOrder(ctx context.Context) (string, error) {
	if err := f.restart("withhold=MintOrder", 0, 1, 2, 3); err != nil {
		return "", err
	}
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if err := f.e.WaitMinted(ctx, id); err != nil {
		return "", err
	}
	err = f.holds(ctx, "the user was credited", func() (bool, error) {
		b, err := f.e.Ten.Token.BalanceOf(ctx, user.Public())
		return b > 0, err
	})
	if err != nil {
		return "", err
	}
	if err := f.restart("", 0, 1, 2, 3); err != nil {
		return "", err
	}
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	return fmt.Sprintf("deposit %d waited in Mint for its order, and was credited once it was signed", id), nil
}

// A relayer killed between storing its signature and sending it takes up where it was. R2 to R4 are down, so that of
// the other three none can do without its signature: the burn waits while it is dead, and is recorded once it is back.
func (f *faulty) killedAfterStore(ctx context.Context) (string, error) {
	if err := f.stop(1, 2, 3); err != nil {
		return "", err
	}
	since := len(f.e.RelayerLog(0))
	if err := f.restart("crash-after-store=sign-Burn", 0); err != nil {
		return "", err
	}
	burned, err := f.burn(ctx)
	if err != nil {
		return "", err
	}
	// the fault is a panic where a process would die: the step's recovery keeps the process, which is killed once it has
	// got there, with the burn stored and nothing signed
	err = f.e.Wait(ctx, 6*time.Minute, "R1 to reach the crash after storing the burn", func() (bool, error) {
		return bytes.Contains(f.e.RelayerLog(0)[since:], []byte("fault: crash-after-store Burn")), nil
	})
	if err != nil {
		return "", err
	}
	f.e.KillRelayer(0)
	if err := f.holds(ctx, "the burn was recorded", f.recorded(ctx, burned)); err != nil {
		return "", err
	}
	if err := f.e.StartRelayer(0, "", ""); err != nil {
		return "", err
	}
	if err := f.e.WaitRecorded(ctx, burned); err != nil {
		return "", err
	}
	for _, i := range []int{1, 2, 3} {
		if err := f.e.StartRelayer(i, "", ""); err != nil {
			return "", err
		}
	}
	if _, err := aligned(ctx, f.e, 0); err != nil {
		return "", err
	}
	return fmt.Sprintf("R1 was killed with burn %d stored and not signed; with R2 to R4 down the burn waited %s, and "+
		"was recorded once R1 was back", burned, quiet), nil
}

// A relayer of a version the bridge has not admitted has its digest refused while the others' is taken. Its
// certificates carry no version, so its signatures still count.
func (f *faulty) unadmitted(ctx context.Context) (string, error) {
	if err := f.e.StopRelayer(0); err != nil {
		return "", err
	}
	since := len(f.e.RelayerLog(0))
	if err := f.e.StartRelayer(0, "", "relayer-unadmitted"); err != nil {
		return "", err
	}
	// the digest is the hourly call that names the version
	if err := f.e.Live(ctx, 2*time.Hour, time.Hour, 0); err != nil {
		return "", err
	}
	var status control.Status
	if err := ctlJSON(ctx, f.e, 0, &status, "status"); err != nil {
		return "", err
	}
	if status.Build.Admitted == nil || *status.Build.Admitted || !slices.Contains(status.Alarms, loops.AlarmVersionUnadmitted) {
		return "", fmt.Errorf("R1's status does not say that its build is not admitted: %+v, alarms %v", status.Build,
			status.Alarms)
	}
	var period uint64
	err := f.e.Wait(ctx, 8*time.Minute, "R1's digest to be refused and the others' taken", func() (bool, error) {
		// the clock's jump of two hours may leave a digest too old for everybody: the one looked for was taken from others
		refused := map[uint64]bool{}
		for _, m := range refusedDigest.FindAllSubmatch(f.e.RelayerLog(0)[since:], -1) {
			p, err := strconv.ParseUint(string(m[1]), 10, 64)
			if err != nil {
				return false, err
			}
			refused[p] = true
		}
		if len(refused) == 0 {
			return false, fmt.Errorf("R1 has had no digest refused")
		}
		d, err := f.e.Ten.Tally.Digests(ctx)
		if err != nil {
			return false, err
		}
		for _, p := range d.Periods {
			if refused[p.Period] && p.HasAccepted {
				period = p.Period
				return true, nil
			}
		}
		return false, fmt.Errorf("no digest refused to R1 (%v) is accepted by Tally", refused)
	})
	if err != nil {
		return "", err
	}
	if err := f.e.StopRelayer(0); err != nil {
		return "", err
	}
	return fmt.Sprintf("R1 ran a version that is not admitted: its digest %d was refused, the others' accepted", period),
		f.e.StartRelayer(0, "", "relayer")
}

var refusedDigest = regexp.MustCompile(`digest ([0-9]+): contracts: refused`)

// One Polygon source leaves a deposit's log out: the relayers sign nothing from sources that disagree, and do once
// they agree again.
func (f *faulty) forkedLog(ctx context.Context) (string, error) {
	next, err := f.e.NextDepositID(ctx)
	if err != nil {
		return "", err
	}
	f.e.Proxies[0].SetFault(rpcproxy.DropDepositLog{ID: next})
	defer f.e.Proxies[0].ClearFaults()
	id, user, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if id != next {
		return "", fmt.Errorf("the deposit is %d, not %d", id, next)
	}
	if err := f.holds(ctx, "the deposit was minted", f.minted(ctx, id)); err != nil {
		return "", err
	}
	f.e.Proxies[0].ClearFaults()
	if err := f.credit(ctx, id, user); err != nil {
		return "", err
	}
	return fmt.Sprintf("deposit %d waited while one source left its log out, and was minted after", id), nil
}

// A deposit in a block that is not final is replaced by another with the same id: nothing is signed for the first, the
// second is minted as the finalized chain holds it, and no watchdog is left failing.
func (f *faulty) reorg(ctx context.Context) (string, error) {
	replace, final, err := f.e.Unfinalized(ctx)
	if err != nil {
		return "", err
	}
	defer final()
	gone, first, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	key := strconv.FormatUint(gone, 10)
	// shorter than quiet: what the relayers' submitters send meanwhile is taken away too
	for end := time.Now().Add(45 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Second) {
		published, err := f.e.Published()
		if err != nil {
			return "", err
		}
		if _, signed := published[cert.Mint][key]; signed {
			return "", fmt.Errorf("a Mint of deposit %d is signed while its block is not final", gone)
		}
		if ok, err := f.minted(ctx, gone)(); err != nil || ok {
			return "", fmt.Errorf("deposit %d was minted while its block is not final: %v", gone, err)
		}
	}
	if err := replace(); err != nil {
		return "", err
	}
	id, second, err := f.newcomer(ctx)
	if err != nil {
		return "", err
	}
	if id != gone {
		return "", fmt.Errorf("the deposit after the reorg is %d, not %d again", id, gone)
	}
	final()
	if err := f.credit(ctx, id, second); err != nil {
		return "", err
	}
	if b, err := f.e.Ten.Token.BalanceOf(ctx, first.Public()); err != nil || b != 0 {
		return "", fmt.Errorf("the recipient of the deposit that is gone holds %s csUSDC: %v", b, err)
	}
	for i := range f.e.Relayers {
		err := f.e.Wait(ctx, 6*time.Minute, fmt.Sprintf("relayer %d's watchdog to be well", i+1), func() (bool, error) {
			var status control.Status
			if err := ctlJSON(ctx, f.e, i, &status, "status"); err != nil {
				return false, err
			}
			return status.Watchdog == "ok", fmt.Errorf("watchdog %s, alarms %v", status.Watchdog, status.Alarms)
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("deposit %d was replaced before it was final: nothing was signed for the first recipient, the "+
		"second was minted and every watchdog is well", id), nil
}

// Every relayer withholds a new signer set from Tally: the others follow it, Tally is alarmed as lagging and the bridge
// pauses; once the set is relayed the operators lift the pause.
func (f *faulty) laggingCopy(ctx context.Context) (string, error) {
	all := []int{0, 1, 2, 3, 4, 5, 6}
	if err := f.restart("drop-copy=Tally", all...); err != nil {
		return "", err
	}
	const i = 1
	path, err := f.e.NewSignerKey(ctx, i)
	if err != nil {
		return "", err
	}
	// NewSignerKey started it again without the fault
	if err := f.restart("drop-copy=Tally", i); err != nil {
		return "", err
	}
	if out, err := f.e.CtlSigned(ctx, i, "rotate-signer", "--new-key", path); err != nil {
		return "", fmt.Errorf("rotate-signer: %s: %w", out, err)
	}
	if err := f.e.UseSignerKey(i, path); err != nil {
		return "", err
	}
	if err := f.restart("drop-copy=Tally", i); err != nil {
		return "", err
	}
	err = f.e.Wait(ctx, 8*time.Minute, "the other copies to take the new set", func() (bool, error) {
		c, err := f.e.Ten.Token.CopySet(ctx, -1)
		return c.Nonce == 1, err
	})
	if err != nil {
		return "", err
	}
	if c, err := f.e.Ten.Tally.CopySet(ctx, -1); err != nil || c.Nonce != 0 {
		return "", fmt.Errorf("Tally holds set %d, want the old one: %v", c.Nonce, err)
	}
	err = f.e.Wait(ctx, 12*time.Minute, "Token to be paused for Tally's lag", func() (bool, error) {
		p, err := f.e.Ten.Token.Pause(ctx)
		return p.Kind != 0, err
	})
	if err != nil {
		return "", err
	}
	// the pause is the lag's: an honest relayer alarmed it, and the watchdog's check of the copies failed
	err = f.e.Wait(ctx, 4*time.Minute, "the copy lag to be alarmed and checked", func() (bool, error) {
		var status control.Status
		if err := ctlJSON(ctx, f.e, 0, &status, "status"); err != nil {
			return false, err
		}
		failed, err := watchdogFailed(f.e, 0, "copies")
		if err != nil {
			return false, err
		}
		err = lagSeen(status.Alarms, failed)
		return err == nil, err
	})
	if err != nil {
		return "", err
	}
	if err := f.restart("", all...); err != nil {
		return "", err
	}
	err = f.e.Wait(ctx, 8*time.Minute, "Tally to take the new set", func() (bool, error) {
		c, err := f.e.Ten.Tally.CopySet(ctx, -1)
		return c.Nonce == 1, err
	})
	if err != nil {
		return "", err
	}
	return "Tally kept the old set, the lag was alarmed, failed the check copies and paused the bridge, and the set " +
			"and the unpause followed",
		unpause(ctx, f.e)
}

// One relayer that pauses for no reason holds the bridge until the operators lift it.
func (f *faulty) spuriousPause(ctx context.Context) (string, error) {
	// Token takes one pause a relayer in 7 days, and the lag before this scenario was paused for by one of them
	i, err := f.neverPaused(ctx)
	if err != nil {
		return "", err
	}
	if err := f.restart("spurious-pause", i); err != nil {
		return "", err
	}
	err = f.e.Wait(ctx, 6*time.Minute, fmt.Sprintf("R%d's pause", i+1), func() (bool, error) {
		p, err := f.e.Ten.Token.Pause(ctx)
		return p.Kind != 0, err
	})
	if err != nil {
		return "", err
	}
	if err := f.restart("", i); err != nil {
		return "", err
	}
	// watched, since a relayer that joined would do so in one of its next cycles
	for end := time.Now().Add(quiet); time.Now().Before(end); time.Sleep(5 * time.Second) {
		p, err := f.e.Ten.Token.Pause(ctx)
		if err != nil {
			return "", err
		}
		if err := lonePause(p, f.e.NodeWallet(i)); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("R%d paused alone, nobody joined in %s, and the operators lifted it", i+1, quiet),
		unpause(ctx, f.e)
}

// neverPaused is a relayer whose pause Token has not taken.
func (f *faulty) neverPaused(ctx context.Context) (int, error) {
	for _, i := range []int{2, 4, 5, 6} {
		n, err := f.e.Pauses(ctx, i)
		if err != nil || n == 0 {
			return i, err
		}
	}
	return 0, fmt.Errorf("every relayer it could be has paused")
}

// A relayer whose digest differs from the others' is marked, and after three periods flagged.
func (f *faulty) divergentDigest(ctx context.Context) (string, error) {
	if err := f.restart("divergent-digest", 3); err != nil {
		return "", err
	}
	for hours := 0; ; hours++ {
		if err := f.e.Live(ctx, time.Hour, time.Hour, 0); err != nil {
			return "", err
		}
		if err := digestsSent(ctx, f.e, uint64(f.e.Now().UnixMilli()/3_600_000)-1, 4*time.Minute); err != nil {
			return "", err
		}
		// from the third mark on the flag takes signatures, and a jump of the clock ends the verdict they need: the clock
		// stands for a while before the next hour
		if hours >= 3 {
			err := f.e.Wait(ctx, 4*time.Minute, "R4 to be flagged", func() (bool, error) {
				r, err := record(ctx, f.e, 3)
				return r.InactiveReasons != 0, err
			})
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if err != nil {
				f.e.Logf("after %d hours: %v", hours+1, err)
			}
		}
		r, err := record(ctx, f.e, 3)
		if err != nil {
			return "", err
		}
		if r.InactiveReasons != 0 {
			reasons := make([]uint64, len(f.e.Relayers))
			for i := range reasons {
				other, err := record(ctx, f.e, i)
				if err != nil {
					return "", err
				}
				reasons[i] = other.InactiveReasons
			}
			if err := onlyDigestFlag(reasons, 3); err != nil {
				return "", err
			}
			return fmt.Sprintf("R4's digests differed; flagged after %d hours (reasons %d), nobody else", hours+1,
				r.InactiveReasons), f.restart("", 3)
		}
		if hours == 12 {
			published, err := f.e.Published()
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("R4 is not flagged after 12 hours; %d flags published",
				len(published[cert.RelayerFlag]))
		}
	}
}
