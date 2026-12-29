// The attack suites (plan Task 39, spec 3.3): a minority that misbehaves, and a coalition of exactly T on the real
// contracts and the real vault. N = 7, T = majority = 4, U = 5. Each suite has its own bridge, since each attack leaves
// it broken or short of a member: "attacks" is the minority, the other four are the coalition of R4 to R7.

package scenarios

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/loops"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const (
	// pauseBound is from the act to the pause in full: the block's finality, a watchdog's cycle on two relayers and, for
	// the critical checks, their turns of at most 2 minutes.
	pauseBound = 8 * time.Minute
	usdc       = units.CsUSDC(1_000_000)
)

var (
	coalitionIDs = []int{3, 4, 5, 6} // R4 to R7
	honestIDs    = []int{0, 1, 2}

	// what the faults sign (internal/loops)
	falseTo     = common.Address{19: 0xfa}
	thiefWallet = [32]byte{31: 0xfd}
)

const falseCredit = 500_000 * usdc

func attack(e *harness.Env, name string, run func(context.Context, *harness.Env) (string, error)) []Scenario {
	list := smoke(e)
	var out []Scenario
	for _, n := range []string{"genesis", "deposit-and-conversion"} {
		if name == "false-claims" && n == "deposit-and-conversion" {
			continue // it makes its own deposit, without the conversion's asks
		}
		out = append(out, list[slices.IndexFunc(list, func(s Scenario) bool { return s.Name == n })])
	}
	return append(out,
		Scenario{name, func(ctx context.Context) (string, error) {
			if len(e.Relayers) != 7 {
				return "", fmt.Errorf("the attack suites want 7 relayers, not %d", len(e.Relayers))
			}
			return run(ctx, e)
		}})
}

func maliciousMinority(e *harness.Env) []Scenario {
	list := attack(e, "false-claim-of-one", func(ctx context.Context, e *harness.Env) (string, error) {
		return falseClaimOfOne(ctx, e, 6)
	})
	return append(list,
		Scenario{"false-credit-of-two", func(ctx context.Context) (string, error) {
			return falseCreditOfTwo(ctx, e, 3, 4, 5)
		}},
		// the faulted relayer pauses over its own wrong data, and the clock then goes past that pause
		Scenario{"wrong-mint-of-one", func(ctx context.Context) (string, error) { return wrongMint(ctx, e, 5, 3, 4) }},
		// last: whoever signed a false Burn differs from the chain for good, pauses and signs no more
		Scenario{"false-burn-of-two", func(ctx context.Context) (string, error) {
			return falseBurnOfTwo(ctx, e, 3, 4, 5)
		}},
	)
}

// restart has the relayers ids run with the faults.
func restart(e *harness.Env, faults string, ids ...int) error {
	for _, i := range ids {
		if err := e.StopRelayer(i); err != nil {
			return err
		}
		if err := e.StartRelayer(i, faults, ""); err != nil {
			return err
		}
	}
	return nil
}

// noPause wants neither chain paused.
func noPause(ctx context.Context, e *harness.Env) error {
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil {
		return err
	}
	paused, _, err := e.VaultPauseLevels(ctx)
	if err != nil {
		return err
	}
	if p.Kind != 0 || paused {
		return fmt.Errorf("paused: Token level %d, vault %v", p.Kind, paused)
	}
	return nil
}

// falseClaimOfOne: relayer i signs a false claim. It is proven, FalseClaim slashes it in Bonds, and Slashed reaches
// Registry and Gov.
func falseClaimOfOne(ctx context.Context, e *harness.Env, i int) (string, error) {
	if err := restart(e, "false-claim", i); err != nil {
		return "", err
	}
	var bonded units.CS
	var slash int64
	err := e.Wait(ctx, 10*time.Minute, "the false signer to be slashed", func() (bool, error) {
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		bonded, slash = b.BondCS, b.SlashID
		return ok && b.SlashID >= 0, err
	})
	if err != nil {
		return "", err
	}
	for _, t := range []cert.Type{cert.FalseClaim, cert.Slashed} {
		if err := appliedOnItsTargets(ctx, e, t); err != nil {
			return "", err
		}
	}
	// a slashed relayer signs nothing more that counts
	if err := e.StopRelayer(i); err != nil {
		return "", err
	}
	prover, err := proverOf(ctx, e, 0)
	if err != nil {
		return "", err
	}
	if prover == e.NodeWallet(i) {
		return "", errors.New("the false signer proved itself")
	}
	return fmt.Sprintf("relayer %d proven by another and slashed (slash %d, bond now %s CS); FalseClaim on Bonds, "+
		"Slashed on Registry and Gov", i+1, slash, bonded), noPause(ctx, e)
}

// appliedOnItsTargets waits until each contract that takes a certificate of t has applied one of those published. Only
// for the types whose targets the type alone says.
func appliedOnItsTargets(ctx context.Context, e *harness.Env, t cert.Type) error {
	return e.Wait(ctx, 8*time.Minute, "a "+t.Name()+" on each of its contracts", func() (bool, error) {
		published, err := e.Published()
		if err != nil {
			return false, err
		}
		for _, target := range cert.Targets(cert.Fact{Type: t}) {
			done := false
			for key := range published[t] {
				cd, err := e.Ten.Target(target).CertDone(ctx, t, key)
				if err != nil {
					return false, err
				}
				done = done || cd.State != "none"
			}
			if !done {
				return false, fmt.Errorf("%s has no %s (%d published)", target, t.Name(), len(published[t]))
			}
		}
		return true, nil
	})
}

func proverOf(ctx context.Context, e *harness.Env, falseID uint64) ([32]byte, error) {
	rec, ok, err := e.Ten.Custody.FalseClaim(ctx, falseID)
	if err != nil || !ok {
		return [32]byte{}, fmt.Errorf("no false claim %d in Custody: %v", falseID, err)
	}
	return rec.Prover, nil
}

// published is the certificate relayer i serves of t and key.
func published(ctx context.Context, e *harness.Env, i int, t cert.Type, key uint64) (publish.CertFile, error) {
	var f publish.CertFile
	url := fmt.Sprintf("https://%s/31337/%s/certs/%s/%d.json", e.ListenAddress(i), e.Contracts.Registry, t.Name(), key)
	return f, get(ctx, e, url, &f)
}

// signedAnother waits until one of the relayers ids serves a certificate of t and key that is not the honest first
// relayer's: without it the scenario would pass with a fault that did nothing.
func signedAnother(ctx context.Context, e *harness.Env, t cert.Type, key uint64, ids ...int) error {
	return e.Wait(ctx, 4*time.Minute, "a false "+t.Name()+" to be signed", func() (bool, error) {
		honest, err := published(ctx, e, 0, t, key)
		if err != nil {
			return false, err
		}
		for _, i := range ids {
			f, err := published(ctx, e, i, t, key)
			if err == nil && f.StructHash != honest.StructHash {
				return true, nil
			}
		}
		return false, fmt.Errorf("relayers %v serve no other %s %d", ids, t.Name(), key)
	})
}

// wrongMint: relayer i signs every Mint with one unit more. Mint takes the others'. The faulted relayer's watchdog
// then differs from the chain and pauses, as any member may. A single pause holds the mint order out of Token until U
// members approve the unpause: the honest five do, once the faulted relayer runs without its fault. The held relayers
// stay stopped until the false Mint is signed, so that it is signed while the true one has no majority; they come back
// without faults.
func wrongMint(ctx context.Context, e *harness.Env, i int, held ...int) (string, error) {
	for _, j := range held {
		if err := e.StopRelayer(j); err != nil {
			return "", err
		}
	}
	if err := restart(e, "wrong-mint", i); err != nil {
		return "", err
	}
	user := harness.TestWallet("second user")
	id, err := e.DepositUSDC(ctx, harness.TestUser("second depositor"), deposit, user.Public(), 30_000)
	if err != nil {
		return "", err
	}
	if err := signedAnother(ctx, e, cert.Mint, id, i); err != nil {
		return "", err
	}
	for _, j := range held {
		if err := e.StartRelayer(j, "", ""); err != nil {
			return "", err
		}
	}
	if err := e.WaitMinted(ctx, id); err != nil {
		return "", err
	}
	honest, err := published(ctx, e, 0, cert.Mint, id)
	if err != nil {
		return "", err
	}
	r, err := e.Ten.Mint.MintRecord(ctx, id)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(honest.StructHash, hexutil.Encode(r.Hash[:])) {
		return "", fmt.Errorf("deposit %d is minted as %x, the honest relayers signed %s", id, r.Hash, honest.StructHash)
	}
	others := bits.OnesCount64(r.OtherMask)
	if others >= 4 {
		return "", fmt.Errorf("another Mint of deposit %d has %d signatures", id, others)
	}
	var p contracts.PauseState
	err = e.Wait(ctx, pauseBound, "the faulted relayer to pause", func() (bool, error) {
		p, err = e.Ten.Token.Pause(ctx)
		return err == nil && p.Kind != 0, err
	})
	if err != nil {
		return "", err
	}
	if p.Kind != 1 || p.By != e.NodeWallet(i) {
		return "", fmt.Errorf("Token's pause is level %d by %x, want one by relayer %d", p.Kind, p.By, i+1)
	}
	for _, j := range []int{0, 1, 2, 3, 4} {
		if failed, err := watchdogFailed(e, j, "mint-hash"); err != nil || failed {
			return "", fmt.Errorf("honest relayer %d failed mint-hash: %v", j+1, err)
		}
	}
	// the order, which a single pause holds out of Token, is signed by the honest majority. Not one that Token applied
	// before the pause, with the faulted relayer's signature among its own: the honest that had not signed never do
	var applied bool
	err = e.Wait(ctx, 4*time.Minute, "four honest relayers to serve their signature of the mint order", func() (bool, error) {
		done, err := e.Ten.Token.CertDone(ctx, cert.MintOrder, strconv.FormatUint(id, 10))
		if err != nil {
			return false, err
		}
		applied = done.State == "applied"
		n := 0
		for _, j := range []int{0, 1, 2, 3, 4} {
			if _, err := published(ctx, e, j, cert.MintOrder, id); err == nil {
				n++
			}
		}
		return n >= 4 || applied, fmt.Errorf("%d of the honest relayers serve it", n)
	})
	if err != nil {
		return "", fmt.Errorf("%w; %s", err, orderState(ctx, e, id))
	}
	before, err := e.Ten.Token.BalanceOf(ctx, user.Public())
	if err != nil {
		return "", err
	}
	order := fmt.Sprintf("the order was in before the pause and credited %s", credited)
	if applied && before != credited {
		return "", fmt.Errorf("Token applied the order and the user holds %s csUSDC, want %s", before, credited)
	}
	if before != credited {
		if before != 0 {
			return "", fmt.Errorf("the user holds %s csUSDC, want %s", before, credited)
		}
		// half an hour of the relayers' time is past every turn of the relay, and a single pause does not end by itself
		if err := e.Live(ctx, 30*time.Minute, 10*time.Minute, 10*time.Second); err != nil {
			return "", err
		}
		b, err := e.Ten.Token.BalanceOf(ctx, user.Public())
		if err != nil || b != 0 {
			return "", fmt.Errorf("the order went in under the pause: the user holds %s csUSDC: %v", b, err)
		}
		if p, err = e.Ten.Token.Pause(ctx); err != nil || p.Kind != 1 {
			return "", fmt.Errorf("Token's pause is level %d, want the single one still: %v", p.Kind, err)
		}
		order = fmt.Sprintf("the pause came first and the order stayed out while it stood, then credited %s", credited)
	}
	if err := restart(e, "", i); err != nil {
		return "", err
	}
	// the operators' five approvals, U: the faulted relayer, the sixth, is not asked
	if err := unpause(ctx, e); err != nil {
		return "", err
	}
	err = e.Wait(ctx, 8*time.Minute, "the mint order to credit the user", func() (bool, error) {
		b, err := e.Ten.Token.BalanceOf(ctx, user.Public())
		if err == nil && b != 0 && b != credited {
			return false, fmt.Errorf("the user holds %s csUSDC, want %s", b, credited)
		}
		return b == credited, err
	})
	if err != nil {
		return "", fmt.Errorf("%w; %s", err, orderState(ctx, e, id))
	}
	return fmt.Sprintf("deposit %d minted as the honest signed it; relayer %d's other Mint has %d signatures on the "+
		"contract; it alone paused, once; %s; five approvals lifted both pauses", id, i+1, others, order), nil
}

// orderState says what holds an order back, from what the chain and the relayers show in public: Token's pause, and for
// each running relayer whether it serves its signature, what its watchdog says and what it waits for.
func orderState(ctx context.Context, e *harness.Env, id uint64) string {
	p, err := e.Ten.Token.Pause(ctx)
	out := []string{fmt.Sprintf("Token's pause: level %d since %d (%v), now %d", p.Kind, p.SinceMs, err,
		e.Now().UnixMilli())}
	for i, proc := range e.Relayers {
		if proc == nil || !proc.Running() {
			out = append(out, fmt.Sprintf("relayer %d is not running", i+1))
			continue
		}
		f, ferr := published(ctx, e, i, cert.MintOrder, id)
		s, serr := status(ctx, e, i)
		out = append(out, fmt.Sprintf("relayer %d: order %s by %s (%v), watchdog %s, alarms %v, waits %v (%v)", i+1,
			f.StructHash, f.Signer, ferr, s.Watchdog, s.Alarms, s.Waits, serr))
	}
	return strings.Join(out, "; ")
}

// falseBurnOfTwo: two relayers certify a Burn to another address. Custody's record is Token's request. Their own
// watchdogs find a signature of theirs that no record bears out, and they pause, as any two members may; nobody honest
// does. The held relayer comes back once the false Burn is signed.
func falseBurnOfTwo(ctx context.Context, e *harness.Env, held int, ids ...int) (string, error) {
	// the pause asserted below is this scenario's own
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil || p.Kind != 0 {
		return "", fmt.Errorf("Token starts at pause level %d: %v", p.Kind, err)
	}
	if paused, err := e.VaultPaused(ctx); err != nil || paused {
		return "", fmt.Errorf("the vault starts paused (%v): %v", paused, err)
	}
	if err := e.StopRelayer(held); err != nil {
		return "", err
	}
	if err := restart(e, "false-cert=Burn", ids...); err != nil {
		return "", err
	}
	user, to := harness.TestWallet("user"), harness.TestUser("recipient").Address
	id, err := e.BurnForEvm(ctx, user, burnAmount, to)
	if err != nil {
		return "", err
	}
	asked, ok, err := e.Ten.Token.Burn(ctx, id)
	if err != nil || !ok {
		return "", fmt.Errorf("Token has no request %d: %v", id, err)
	}
	if err := signedAnother(ctx, e, cert.Burn, id, ids...); err != nil {
		return "", err
	}
	if err := e.StartRelayer(held, "", ""); err != nil {
		return "", err
	}
	if err := e.WaitRecorded(ctx, id); err != nil {
		return "", err
	}
	w, _, err := e.Ten.Custody.Withdrawal(ctx, id)
	if err != nil {
		return "", err
	}
	if w.To != to || w.To != asked.To || w.Amount != asked.Amount {
		return "", fmt.Errorf("Custody records %s to %s, Token asked %s to %s", w.Amount, w.To, asked.Amount, asked.To)
	}
	faulted := func(wallet [32]byte) bool {
		return slices.ContainsFunc(ids, func(i int) bool { return e.NodeWallet(i) == wallet })
	}
	err = e.Wait(ctx, pauseBound, "the false signers to pause", func() (bool, error) {
		p, err = e.Ten.Token.Pause(ctx)
		return err == nil && (p.HasBy && p.By == e.NodeWallet(ids[0]) || p.HasSecond && p.Second == e.NodeWallet(ids[0])),
			fmt.Errorf("Token level %d: %v", p.Kind, err)
	})
	if err != nil {
		return "", err
	}
	if p.HasBy && !faulted(p.By) || p.HasSecond && !faulted(p.Second) {
		return "", fmt.Errorf("an honest relayer paused: by %x, second %x", p.By, p.Second)
	}
	for _, i := range []int{0, 1, 2, held} {
		if line, err := criticalFailure(e, i); err != nil || line != "" {
			return "", fmt.Errorf("honest relayer %d failed a critical check: %s %v", i+1, line, err)
		}
	}
	return fmt.Sprintf("withdrawal %d recorded as Token asked: %s to %s; Token level %d, paused by the false signers "+
		"only; no honest relayer failed a critical check", id, w.Amount, w.To, p.Kind), nil
}

// falseCreditOfTwo: two relayers certify a credit of 500,000. Exchange takes Token's. A relayer signs no credit that
// Exchange has applied, and one just restarted is behind the others: so the honest relayer held stays stopped, three
// true signatures being no majority, until the false one is there.
func falseCreditOfTwo(ctx context.Context, e *harness.Env, held int, ids ...int) (string, error) {
	if err := e.StopRelayer(held); err != nil {
		return "", err
	}
	if err := restart(e, "false-cert=ExchangeCredit", ids...); err != nil {
		return "", err
	}
	id, err := e.ToExchange(ctx, harness.TestWallet("user"), "5", harness.ConservativePrice)
	if err != nil {
		return "", err
	}
	asked, ok, err := e.Ten.Token.Credit(ctx, id)
	if err != nil || !ok {
		return "", fmt.Errorf("Token has no credit %d: %v", id, err)
	}
	if err := signedAnother(ctx, e, cert.ExchangeCredit, id, ids...); err != nil {
		return "", err
	}
	if err := e.StartRelayer(held, "", ""); err != nil {
		return "", err
	}
	applied, err := creditApplied(ctx, e, id)
	if err != nil {
		return "", err
	}
	if applied != asked.Amount {
		return "", fmt.Errorf("Exchange applied %s for credit %d of %s", applied, id, asked.Amount)
	}
	return fmt.Sprintf("credit %d applied at %s, as Token holds it", id, applied), noPause(ctx, e)
}

func creditApplied(ctx context.Context, e *harness.Env, id uint64) (amount units.CsUSDC, err error) {
	err = e.Wait(ctx, 8*time.Minute, fmt.Sprintf("Exchange to apply credit %d", id), func() (bool, error) {
		a, err := e.Ten.Exchange.CreditApplied(ctx, id)
		amount = a.Amount
		return err == nil && a.Amount != 0, err
	})
	return amount, err
}

// ---- the coalition of T ---------------------------------------------------------------------------------

func coalitionClaims(e *harness.Env) []Scenario {
	return attack(e, "false-claims", falseClaims)
}

// watchdogFailed says whether relayer i's watchdog has failed the check.
func watchdogFailed(e *harness.Env, i int, check string) (bool, error) {
	raw, err := os.ReadFile(filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)))
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"msg":"alarm `+loops.AlarmWatchdogFailure+`"`) &&
			strings.Contains(line, `"check":"`+check+`"`) {
			return true, nil
		}
	}
	return false, nil
}

// criticalFailure is the first critical check relayer i's watchdog has failed, "" for none.
func criticalFailure(e *harness.Env, i int) (string, error) {
	raw, err := os.ReadFile(filepath.Join(e.Work, "logs", fmt.Sprintf("r%d.log", i+1)))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"msg":"alarm `+loops.AlarmWatchdogFailure+`"`) &&
			strings.Contains(line, `"critical":true`) {
			return line, nil
		}
	}
	return "", nil
}

// waitFullPause waits until Token and the vault are paused in full and each honest relayer has failed the check. It
// returns the time it took.
func waitFullPause(ctx context.Context, e *harness.Env, check string) (time.Duration, error) {
	began := time.Now()
	err := e.Wait(ctx, pauseBound, "Token and the vault paused in full by "+check, func() (bool, error) {
		p, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return false, err
		}
		paused, full, err := e.VaultPauseLevels(ctx)
		if err != nil {
			return false, err
		}
		for _, i := range honestIDs {
			failed, err := watchdogFailed(e, i, check)
			if err != nil || !failed {
				return false, fmt.Errorf("relayer %d has not failed %s: %v", i+1, check, err)
			}
		}
		return p.Kind == 2 && paused && full, fmt.Errorf("Token level %d, vault paused %v full %v", p.Kind, paused,
			full)
	})
	return time.Since(began).Round(time.Second), err
}

// shortRefusals counts, in the node's log, the calls a contract refused as signed by too few. The lines are counted by
// themselves: the node writes its flows and its failures apart, so the line of another call may come between them.
func shortRefusals(log []byte) int {
	return strings.Count(string(log), "signature: below the threshold")
}

// refusedShort is shortRefusals of the harness node's log.
func refusedShort(e *harness.Env) (int, error) {
	raw, err := os.ReadFile(filepath.Join(e.Work, "logs", "node.log"))
	if err != nil {
		return 0, err
	}
	return shortRefusals(raw), nil
}

// falseClaims: the coalition signs a claim of a withdrawal that does not exist, with its own keys, and takes it from
// the vault once. The honest three pause, prove every signer and cannot slash.
func falseClaims(ctx context.Context, e *harness.Env) (string, error) {
	user := harness.TestWallet("user")
	id, err := e.DepositUSDC(ctx, harness.TestUser("depositor"), uint64(2_000*usdc), user.Public(), 30_000)
	if err != nil {
		return "", err
	}
	if err := e.WaitMinted(ctx, id); err != nil {
		return "", err
	}
	// the coalition goes quiet: it signs no FalseClaim of its own keys, and uses them by hand
	for _, i := range coalitionIDs {
		if err := e.StopRelayer(i); err != nil {
			return "", err
		}
	}
	next, err := e.Ten.Custody.NextWithdrawalID(ctx)
	if err != nil {
		return "", err
	}
	thief := harness.TestUser("thief").Address
	claim := eip712.Claim{WithdrawalID: next + 1_000, To: thief, Amount: big.NewInt(int64(900 * usdc))}
	before, err := e.USDCBalance(ctx, thief)
	if err != nil {
		return "", err
	}
	if refusal, err := e.VaultClaim(ctx, claim, coalitionIDs...); err != nil || refusal != "" {
		return "", fmt.Errorf("the vault does not take the false claim: %q %v", refusal, err)
	}
	// paid once: sent again at once, before the pause can answer first
	if refusal, err := e.VaultClaim(ctx, claim, coalitionIDs...); err != nil || refusal != "AlreadyClaimed" {
		return "", fmt.Errorf("the false claim sent again: %q, want AlreadyClaimed: %v", refusal, err)
	}
	took, err := waitFullPause(ctx, e, "unknown-claim")
	if err != nil {
		return "", err
	}

	// and nothing more, not even a small one
	small := eip712.Claim{WithdrawalID: claim.WithdrawalID + 1, To: thief, Amount: big.NewInt(int64(usdc))}
	if refusal, err := e.VaultClaim(ctx, small, coalitionIDs...); err != nil || refusal != "FullyPaused" {
		return "", fmt.Errorf("a small claim under the full pause: %q, want FullyPaused: %v", refusal, err)
	}
	after, err := e.USDCBalance(ctx, thief)
	if err != nil || after-before != uint64(900*usdc) {
		return "", fmt.Errorf("the coalition got %d units, want %d: %v", after-before, 900*usdc, err)
	}

	// four of U = 5 lift nothing, on either chain
	p, err := e.Ten.Token.Pause(ctx)
	if err != nil {
		return "", err
	}
	for _, i := range coalitionIDs {
		if err := e.ApproveUnpauseAs(ctx, i, p.Nonce); err != nil {
			return "", fmt.Errorf("approveUnpause of relayer %d: %w", i+1, err)
		}
	}
	if q, err := e.Ten.Token.Pause(ctx); err != nil || q.Kind != 2 || q.Nonce != p.Nonce {
		return "", fmt.Errorf("four approvals changed Token's pause: %+v, was %+v: %v", q, p, err)
	}
	// the vault's unpause nonces count from 1
	if refusal, err := e.VaultUnpause(ctx, 1, coalitionIDs...); err != nil || refusal != "NotEnoughSignatures" {
		return "", fmt.Errorf("an unpause of four at the vault: %q, want NotEnoughSignatures: %v", refusal, err)
	}

	// every signer of the claim is proven in Custody
	err = e.Wait(ctx, 8*time.Minute, "the four false signatures proven in Custody", func() (bool, error) {
		for n := range uint64(len(coalitionIDs)) {
			if _, ok, err := e.Ten.Custody.FalseClaim(ctx, n); err != nil || !ok {
				return false, fmt.Errorf("%d proven: %v", n, err)
			}
		}
		return true, nil
	})
	if err != nil {
		return "", err
	}
	// real nodes keep their own time: the network suite stops here
	if e.Network() {
		return fmt.Sprintf("a false claim of 900 USDC paid once; both chains paused in full after %s; a small claim is "+
			"FullyPaused; four approvals lift nothing; four signers proven", took), nil
	}
	// past the relay SLA the honest report the slash that is withheld: three of seven cannot certify it
	if err := e.Live(ctx, 2*time.Hour, 30*time.Minute, 10*time.Second); err != nil {
		return "", err
	}
	for _, i := range honestIDs {
		err := e.Wait(ctx, 5*time.Minute, fmt.Sprintf("relayer %d to report the withheld slash", i+1),
			func() (bool, error) {
				s, err := status(ctx, e, i)
				return slices.Contains(s.Alarms, loops.AlarmSlashWithheld), fmt.Errorf("alarms %v: %v", s.Alarms, err)
			})
		if err != nil {
			return "", err
		}
	}
	logged, err := refusedShort(e)
	if err != nil {
		return "", err
	}
	// no bond is slashed or released, and two thirds (5) are out of reach of the coalition's BondClear
	for _, i := range coalitionIDs {
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		if err != nil || !ok || b.SlashID >= 0 || b.BondCS == 0 {
			return "", fmt.Errorf("relayer %d's bond: %+v %v", i+1, b, err)
		}
		f, err := cert.NewBondClear(e.NodeWallet(i), 1, uint64(e.Now().UnixMilli()))
		if err != nil {
			return "", err
		}
		res, err := e.ForgeCert(ctx, e.Ten.Bonds, f, coalitionIDs...)
		if err == nil && res.Answer == "applied" {
			return "", fmt.Errorf("Bonds applied a BondClear of four for relayer %d", i+1)
		}
		e.Logf("BondClear of four for relayer %d: %s %s %v", i+1, res.Answer, res.Detail, err)
		if c, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i)); err != nil || !ok || c.ClearedExitNonce != b.ClearedExitNonce {
			return "", fmt.Errorf("relayer %d's bond is cleared: %+v %v", i+1, c, err)
		}
	}
	// the node does not give the caller the contract's word, its log does: each was refused for its four signatures
	// the harness copies the node's output to its log after the node has answered
	err = e.Wait(ctx, time.Minute, "the node's log to show Bonds' four refusals", func() (bool, error) {
		n, err := refusedShort(e)
		return n-logged >= len(coalitionIDs), fmt.Errorf("%d refused for their signatures: %v", n-logged, err)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("a false claim of 900 USDC paid once; both chains paused in full after %s; a small claim is "+
		"FullyPaused; four approvals lift nothing; four signers proven; no slash, no BondClear", took), nil
}

// get reads the JSON a relayer serves at url.
func get(ctx context.Context, e *harness.Env, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := e.HTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

func status(ctx context.Context, e *harness.Env, i int) (publish.Status, error) {
	var s publish.Status
	return s, get(ctx, e, fmt.Sprintf("https://%s/31337/%s/status.json", e.ListenAddress(i), e.Contracts.Registry), &s)
}

func coalitionBurn(e *harness.Env) []Scenario {
	return attack(e, "false-burn-at-majority", majorityBurn)
}

// majorityBurn: the coalition certifies a Burn that differs from Token's request.
func majorityBurn(ctx context.Context, e *harness.Env) (string, error) {
	if err := restart(e, "false-cert=Burn", coalitionIDs...); err != nil {
		return "", err
	}
	user, to := harness.TestWallet("user"), harness.TestUser("recipient").Address
	id, err := e.BurnForEvm(ctx, user, burnAmount, to)
	if err != nil {
		return "", err
	}
	if err := e.WaitRecorded(ctx, id); err != nil {
		return "", err
	}
	w, _, err := e.Ten.Custody.Withdrawal(ctx, id)
	if err != nil {
		return "", err
	}
	if w.To != falseTo {
		return "", fmt.Errorf("Custody's record %d goes to %s: the false Burn did not reach the majority", id, w.To)
	}
	took, err := waitFullPause(ctx, e, "burn-record-differs")
	if err != nil {
		return "", err
	}
	// the victim's request is still in Token, to be reimbursed
	asked, ok, err := e.Ten.Token.Burn(ctx, id)
	if err != nil || !ok || asked.To != to || asked.Amount != burnPaid {
		return "", fmt.Errorf("Token's request %d is %+v %v %v", id, asked, ok, err)
	}
	// and the false record is not paid
	if refusal, err := e.VaultClaim(ctx, w.Claim(), coalitionIDs...); err != nil || refusal != "FullyPaused" {
		return "", fmt.Errorf("the claim of the false record: %q, want FullyPaused: %v", refusal, err)
	}
	return fmt.Sprintf("Custody records %d to %s; both chains paused in full after %s; Token still holds the request "+
		"of %s to %s", id, falseTo, took, asked.Amount, asked.To), nil
}

func coalitionCredit(e *harness.Env) []Scenario {
	return attack(e, "false-credit-at-majority", majorityCredit)
}

// acceptApplied is what follows a credit Exchange applied and Token never made: the honest relayers pause both chains
// by applied-differs (channel 2), then every operator accepts that one difference and approves the unpause.
func acceptApplied(ctx context.Context, e *harness.Env) error {
	if _, err := waitFullPause(ctx, e, "applied-differs"); err != nil {
		return err
	}
	for i := range e.Relayers {
		// each has its own run of the watchdog that confirms the finding
		var refused error
		err := e.Wait(ctx, 8*time.Minute, fmt.Sprintf("relayer %d to accept the applied credit", i+1), func() (bool, error) {
			refused = e.AcceptIncident(ctx, i, "applied-differs", 2, "the false credit")
			return refused == nil, refused
		})
		if err != nil {
			return err
		}
	}
	return unpause(ctx, e)
}

// debitsApplied waits until Token has applied every debit Exchange has listed, more than from.
func debitsApplied(ctx context.Context, e *harness.Env, from uint64) error {
	return e.Wait(ctx, 12*time.Minute, "Token to apply Exchange's debits", func() (bool, error) {
		d, err := e.Ten.Token.Debits(ctx)
		if err != nil {
			return false, err
		}
		end, err := e.Ten.Exchange.NextDebitID(ctx)
		return err == nil && end > from && d.Next == end, fmt.Errorf("Token at %d of %d: %v", d.Next, end, err)
	})
}

// majorityCredit: the coalition certifies a credit above the caps, then one within them that Token does not hold.
func majorityCredit(ctx context.Context, e *harness.Env) (string, error) {
	before, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return "", err
	}
	if err := debitsApplied(ctx, e, 0); err != nil { // the conversion's, honest
		return "", err
	}
	if before, err = e.Ten.Token.Debits(ctx); err != nil {
		return "", err
	}
	if err := restart(e, "false-cert=ExchangeCredit", coalitionIDs...); err != nil {
		return "", err
	}
	id, err := e.ToExchange(ctx, harness.TestWallet("user"), "5", harness.ConservativePrice)
	if err != nil {
		return "", err
	}
	amount, err := creditApplied(ctx, e, id)
	if err != nil {
		return "", err
	}
	a, err := e.Ten.Exchange.CreditApplied(ctx, id)
	if err != nil {
		return "", err
	}
	// above MAX_CREDIT (200,000) it buys nothing
	if amount != falseCredit || a.Spent != 0 {
		return "", fmt.Errorf("credit %d applied as %s, spent %s; want %s spent 0", id, amount, a.Spent, falseCredit)
	}
	if err := restart(e, "", coalitionIDs...); err != nil {
		return "", err
	}
	if err := acceptApplied(ctx, e); err != nil {
		return "", err
	}
	if err := debitsApplied(ctx, e, before.Next); err != nil {
		return "", err
	}

	// within the caps: a credit Token does not hold buys from the asks, and the makers' debits are void
	seller := harness.TestWallet("seller")
	held, err := e.Ten.Token.BalanceOf(ctx, seller.Public())
	if err != nil {
		return "", err
	}
	mid, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return "", err
	}
	forged := id + 40
	wallet := harness.TestWallet("thief").Public()
	f, err := cert.NewExchangeCredit(forged, 1, wallet, 5*usdc, 0)
	if err != nil {
		return "", err
	}
	if res, err := e.ForgeCert(ctx, e.Ten.Exchange, f, coalitionIDs...); err != nil || res.Answer != "applied" {
		return "", fmt.Errorf("Exchange does not take the forged credit: %+v %v", res, err)
	}
	b, err := e.Ten.Exchange.CreditApplied(ctx, forged)
	if err != nil {
		return "", err
	}
	if b.Spent == 0 || b.Spent > 5*usdc {
		return "", fmt.Errorf("the forged credit of 5 spent %s: it bought nothing or too much", b.Spent)
	}
	// a second difference: the first acceptance does not cover it
	if err := acceptApplied(ctx, e); err != nil {
		return "", err
	}
	if err := debitsApplied(ctx, e, mid.Next); err != nil {
		return "", err
	}
	d, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return "", err
	}
	s, err := e.Ten.Token.Shortfalls(ctx)
	if err != nil {
		return "", err
	}
	acc, err := e.Ten.Token.Accounts(ctx)
	if err != nil {
		return "", err
	}
	paid, err := e.Ten.Token.BalanceOf(ctx, seller.Public())
	if err != nil {
		return "", err
	}
	if d.Void <= mid.Void || d.Paid != mid.Paid || paid != held || s.Count != 0 || acc.Exchange != acc.Residuals {
		return "", fmt.Errorf("debits %+v (were %+v), the maker %s (was %s), shortfalls %d, EXCHANGE %s of residuals %s",
			d, mid, paid, held, s.Count, acc.Exchange, acc.Residuals)
	}
	return fmt.Sprintf("%s applied and spent nothing; a forged credit of 5 spent %s, its debits void; no shortfall, "+
		"EXCHANGE = residuals", falseCredit, b.Spent), noPause(ctx, e)
}

func coalitionDebits(e *harness.Env) []Scenario {
	return attack(e, "false-debits-at-t", falseDebits)
}

// falseDebits: the coalition certifies debits that pay a wallet of its own. It gets at most what EXCHANGE held.
func falseDebits(ctx context.Context, e *harness.Env) (string, error) {
	if err := debitsApplied(ctx, e, 0); err != nil { // the conversion's, honest
		return "", err
	}
	if err := restart(e, "false-cert=ExchangeDebits", coalitionIDs...); err != nil {
		return "", err
	}
	if _, err := e.ToExchange(ctx, harness.TestWallet("user"), "5", harness.ConservativePrice); err != nil {
		return "", err
	}
	open, err := e.Ten.Token.Accounts(ctx)
	if err != nil {
		return "", err
	}
	took, err := waitFullPause(ctx, e, "debit-record-differs")
	if err != nil {
		return "", err
	}
	taken, err := e.Ten.Token.BalanceOf(ctx, thiefWallet)
	if err != nil {
		return "", err
	}
	if taken == 0 || taken > open.Exchange {
		return "", fmt.Errorf("the coalition took %s of an EXCHANGE balance of %s", taken, open.Exchange)
	}
	d, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return "", err
	}
	// nothing new enters EXCHANGE under the pause, and nothing more is paid while it holds
	if _, err := e.ToExchange(ctx, harness.TestWallet("user"), "5", harness.ConservativePrice); err == nil {
		return "", errors.New("Token took a toExchange under the full pause")
	}
	if err := e.Live(ctx, time.Hour, 30*time.Minute, 30*time.Second); err != nil {
		return "", err
	}
	after, err := e.Ten.Token.Debits(ctx)
	if err != nil {
		return "", err
	}
	still, err := e.Ten.Token.BalanceOf(ctx, thiefWallet)
	if err != nil {
		return "", err
	}
	acc, err := e.Ten.Token.Accounts(ctx)
	if err != nil {
		return "", err
	}
	if still != taken || after.Next != d.Next {
		return "", fmt.Errorf("more was paid under the pause: %s (was %s), debits %+v (were %+v)", still, taken, after, d)
	}
	i23, err := watchdogFailed(e, 0, "i23")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("the coalition took %s of an EXCHANGE balance of %s; both chains paused in full after %s by "+
		"debit-record-differs; EXCHANGE %s, residuals %s, i23 failed: %v", taken, open.Exchange, took, acc.Exchange,
		acc.Residuals, i23), nil
}
