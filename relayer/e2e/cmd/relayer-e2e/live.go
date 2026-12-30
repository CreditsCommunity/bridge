// The commands on a private test network that stays up (relayer/e2e/live.sh).

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const liveUsage = `usage: relayer-e2e live -dir DIR COMMAND    (live.sh COMMAND)
  status                     the nodes' heads, the relayers, the pause state and the hours left;
                             exits 0 only while the network can trade
  fund PUBLIC_KEY [CS]       sends test CS to a Credits wallet and waits for them (without CS: the CS of
                             3 csUSDC at the day's reference price, and 10 CS)
  deposit PUBLIC_KEY AMOUNT  mints AMOUNT test USDC, deposits it for that wallet and returns when the
                             csUSDC are in Token and the deposit's conversion is over (8 minutes at
                             most). AMOUNT is what the vault takes, before the bridge's fee: the wallet
                             is credited AMOUNT less the fee (0.5 %, at least 0.05) and less the part
                             converted into CS (2 % of the rest, 1 to 20, and a swap fee of 0.1 % of
                             it). What the conversion does not spend comes back as csUSDC: with an empty
                             book, all of it but the swap fee. It prints what it spent, what came back
                             and the CS the wallet has to collect in Exchange
  claim WITHDRAWAL_ID        collects a withdrawal with the relayers' signatures and prints the receiver's
                             USDC. It needs no key of the receiver: the vault pays the address the
                             withdrawal names, whoever sends (here another account of Anvil)
  orders                     offers 500 CS three times, from the reference price up (the network starts
                             with an empty book)
  stop                       ends every process of the network`

// csPrice is the most a test deposit pays for a CS, in 10^-6 csUSDC.
const csPrice = 30_000

func liveCommand(ctx context.Context, args []string, out io.Writer) error {
	usage := errors.New(liveUsage)
	if len(args) < 3 || args[0] != "-dir" || !filepath.IsAbs(args[1]) {
		return usage
	}
	dir, name, rest := filepath.Clean(args[1]), args[2], args[3:]
	var key [32]byte
	var amount int64
	var id uint64
	var from, to int64
	var err error
	switch {
	case (name == "status" || name == "stop" || name == "orders") && len(rest) == 0:
	case name == "fund" && (len(rest) == 1 || len(rest) == 2):
		if key, err = harness.Key(rest[0]); err != nil {
			return usage
		}
		if len(rest) == 2 {
			v, err := units.ParseCS(rest[1])
			if err != nil || v <= 0 {
				return usage
			}
			amount = int64(v)
		}
	case name == "deposit" && len(rest) == 2:
		v, verr := units.ParseCsUSDC(rest[1])
		if key, err = harness.Key(rest[0]); err != nil || verr != nil || v <= 0 {
			return usage
		}
		amount = int64(v)
	case name == "claim" && len(rest) == 1:
		if id, err = strconv.ParseUint(rest[0], 10, 64); err != nil {
			return usage
		}
	case name == "figures" && len(rest) == 2: // the CI job's: the load between two Unix times
		var ferr error
		from, ferr = strconv.ParseInt(rest[0], 10, 64)
		if to, err = strconv.ParseInt(rest[1], 10, 64); err != nil || ferr != nil {
			return usage
		}
	default:
		return usage
	}

	say := func(v any) error {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(v)
	}
	switch name {
	case "stop":
		return stopLive(dir)
	case "figures":
		m, err := harness.FiguresOf(filepath.Join(dir, "net", "e2e", "logs", "machine.jsonl"), time.Unix(from, 0),
			time.Unix(to, 0))
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(out, m)
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	e, info, err := harness.OpenLive(ctx, dir, os.Getenv("E2E_REPO"), filepath.Dir(self))
	if err != nil {
		return err
	}
	cs := func() (units.CS, error) { return e.Credits.Node.Balance(ctx, key) }
	switch name {
	case "status":
		s, err := e.Status(ctx, dir, info)
		if err != nil {
			return err
		}
		if err := say(s); err != nil {
			return err
		}
		return s.Ready()
	case "orders":
		prices, err := e.PlaceOrders(ctx)
		if err != nil {
			return err
		}
		var said []string
		for _, p := range prices {
			said = append(said, p.String())
		}
		return say(map[string]any{"cs_each": "500", "prices": said})
	case "fund":
		send := units.CS(amount)
		if send == 0 {
			band, err := e.Ten.Exchange.HeldBand(ctx)
			if err != nil {
				return err
			}
			if send, err = harness.DefaultFundCS(band.Ref); err != nil {
				return err
			}
		}
		if err := e.Credits.Transfer(ctx, e.Master, key, send); err != nil {
			return err
		}
		have, err := cs()
		if err != nil {
			return err
		}
		return say(map[string]string{"sent_cs": send.String(), "cs": have.String()})
	case "deposit":
		before, err := e.Ten.Token.BalanceOf(ctx, key)
		if err != nil {
			return err
		}
		fromCredit, err := e.Ten.Token.NextCreditID(ctx)
		if err != nil {
			return err
		}
		deposit, err := e.DepositUSDC(ctx, harness.TestUser("live depositor"), uint64(amount), key, csPrice)
		if err != nil {
			return err
		}
		var conversion harness.Conversion
		waiting := "Token to apply the mint order"
		err = e.Wait(ctx, 8*time.Minute, fmt.Sprintf("deposit %d to be credited and converted", deposit),
			func() (bool, error) {
				c, w, err := e.DepositConversion(ctx, deposit, key, fromCredit)
				if err != nil {
					return false, err
				}
				conversion, waiting = c, w
				return w == "", nil
			})
		if err != nil {
			return fmt.Errorf("%w (waiting for %s)", err, waiting)
		}
		after, err := e.Ten.Token.BalanceOf(ctx, key)
		if err != nil {
			return err
		}
		claimable, err := e.Ten.Exchange.CsClaimable(ctx, key)
		if err != nil {
			return err
		}
		have, err := cs()
		if err != nil {
			return err
		}
		what := "none"
		if conversion.Credits > 0 {
			what = "over"
		}
		return say(map[string]string{"deposit_id": strconv.FormatUint(deposit, 10),
			"credited_csusdc": (after - before).String(), "csusdc": after.String(), "cs": have.String(),
			"conversion": what, "conversion_spent_csusdc": conversion.Spent.String(),
			"conversion_returned_csusdc": conversion.Returned.String(), "cs_to_collect": claimable.String()})
	default: // claim
		w, ok, err := e.Ten.Custody.Withdrawal(ctx, id)
		if err != nil || !ok {
			return fmt.Errorf("Custody holds no withdrawal %d: %w", id, err)
		}
		before, err := e.USDCBalance(ctx, w.To)
		if err != nil {
			return err
		}
		claim, err := e.ClaimFrom(ctx, strings.TrimSuffix(info.ClaimPage, "claim/"), id, harness.TestUser("live claimer"))
		if err != nil {
			return err
		}
		// a relayer may have claimed it first: then the page sent nothing
		if claim.Outcome != "paid" && claim.Outcome != "already-paid" {
			// a large one, or one above the day's limit: the relayers pay the vault's queue when it can be paid
			err = e.Wait(ctx, 8*time.Minute, "the queued claim to be paid (a delayed one takes 24 hours)", func() (bool, error) {
				_, _, queued, err := e.QueuedInVault(ctx, id)
				return err == nil && !queued, err
			})
			if err != nil {
				return err
			}
		}
		got, err := e.USDCBalance(ctx, w.To)
		if err != nil {
			return err
		}
		// nobody has the key of the test's address: what it holds, claims paid it
		if got == 0 || claim.Outcome == "paid" && got <= before {
			return fmt.Errorf("the claim of withdrawal %d paid %s nothing", id, w.To)
		}
		return say(map[string]string{"withdrawal": rest[0], "receiver": w.To.Hex(), "usdc": units.CsUSDC(got).String()})
	}
}

// stopLive asks the holding suite to end, which stops the relayers and the nodes, and then ends what is left.
func stopLive(dir string) error {
	if len(harness.Owned(dir)) > 0 {
		if err := os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600); err != nil {
			return err
		}
	}
	// a network that is not ready yet is not holding: there is nobody to ask
	if _, err := harness.ReadLive(dir); err == nil {
		for until := time.Now().Add(3 * time.Minute); len(harness.Owned(dir)) > 0 && time.Now().Before(until); {
			time.Sleep(time.Second)
		}
	}
	left := harness.StopOwned(dir, 30*time.Second)
	harness.RemoveLiveFiles(dir)
	if len(left) > 0 {
		return fmt.Errorf("processes left: %v", left)
	}
	return nil
}
