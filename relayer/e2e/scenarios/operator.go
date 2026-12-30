// The operator suite (plan Task 39): `relayer ctl` against the first three of seven founders, on the real contracts.

package scenarios

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

// operated are the relayers whose operators are at work: R1 to R3.
const operated = 3

func operatorSuite(e *harness.Env) []Scenario {
	return append(userPath(e, "genesis", "deposit-and-conversion"),
		Scenario{"status", func(ctx context.Context) (string, error) { return statusAsOnChain(ctx, e) }},
		Scenario{"pending-and-alignment", func(ctx context.Context) (string, error) { return pendingAndAlignment(ctx, e) }},
		Scenario{"deliver-cs", func(ctx context.Context) (string, error) { return deliverCs(ctx, e) }},
		Scenario{"application-count", func(ctx context.Context) (string, error) { return applicationCount(ctx, e) }},
		Scenario{"set-return", func(ctx context.Context) (string, error) { return setReturn(ctx, e, 1) }},
		Scenario{"pause-and-unpause", func(ctx context.Context) (string, error) { return pauseAndUnpause(ctx, e, 2) }},
	)
}

// ctlJSON runs `relayer ctl` against relayer i and reads what it printed into out.
func ctlJSON(ctx context.Context, e *harness.Env, i int, out any, args ...string) error {
	raw, err := e.Ctl(ctx, i, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("ctl %v printed %q: %w", args, raw, err)
	}
	return nil
}

// record is Registry's record of relayer i's node wallet.
func record(ctx context.Context, e *harness.Env, i int) (contracts.Relayer, error) {
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return contracts.Relayer{}, err
	}
	at := slices.IndexFunc(list, func(r contracts.Relayer) bool { return r.NodeWallet == e.NodeWallet(i) })
	if at < 0 {
		return contracts.Relayer{}, fmt.Errorf("Registry holds no record of relayer %d", i+1)
	}
	return list[at], nil
}

func statusAsOnChain(ctx context.Context, e *harness.Env) (string, error) {
	for i := range operated {
		var status control.Status
		if err := ctlJSON(ctx, e, i, &status, "status"); err != nil {
			return "", err
		}
		r, err := record(ctx, e, i)
		if err != nil {
			return "", err
		}
		bond, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		if err != nil || !ok {
			return "", fmt.Errorf("Bonds holds no bond of relayer %d: %v", i+1, err)
		}
		got := status.Relayer
		if got == nil || got.ID != r.ID || got.Version != r.Version || got.Status != "Active" ||
			r.Status != contracts.RelayerActive {
			return "", fmt.Errorf("relayer %d: status shows %+v, Registry holds %+v", i+1, got, r)
		}
		if b := status.Bond; b == nil || b.BondCS != bond.BondCS.String() || b.Locked != bond.Locked ||
			b.SlashID != bond.SlashID {
			return "", fmt.Errorf("relayer %d: status shows %+v, Bonds holds %+v", i+1, b, bond)
		}
	}
	return "R1 to R3: status shows what Registry and Bonds hold", nil
}

func pendingAndAlignment(ctx context.Context, e *harness.Env) (string, error) {
	channels := 0
	for i := range operated {
		err := e.Wait(ctx, 8*time.Minute, fmt.Sprintf("relayer %d to have nothing pending", i+1), func() (bool, error) {
			var p control.Pending
			if err := ctlJSON(ctx, e, i, &p, "pending"); err != nil {
				return false, err
			}
			// the founders' payees are signed and wait for the first epoch's close
			open := slices.DeleteFunc(p.Certificates, func(c control.PendingCert) bool {
				return c.Type == cert.Payees.Name() &&
					!slices.ContainsFunc(c.Targets, func(t control.PendingTarget) bool { return t.State != "waiting" })
			})
			p.Certificates = open
			left, _ := json.Marshal(p)
			return len(open)+len(p.Updates)+len(p.Claims)+len(p.Unread) == 0, fmt.Errorf("%s", left)
		})
		if err != nil {
			return "", err
		}
		if channels, err = aligned(ctx, e, i); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("R1 to R3: nothing pending, %d channel ends aligned", channels), nil
}

// deliverCs has R1's operator deliver what the user bought, before the relayers do: they leave it alone for a minute.
func deliverCs(ctx context.Context, e *harness.Env) (string, error) {
	user := harness.TestWallet("user")
	if _, err := e.ToExchange(ctx, user, "5", harness.ConservativePrice); err != nil {
		return "", err
	}
	err := e.Wait(ctx, 8*time.Minute, "the CS bought to be claimable", func() (bool, error) {
		claim, err := e.Ten.Exchange.CsClaimable(ctx, user.Public())
		return claim > 0, err
	})
	if err != nil {
		return "", err
	}
	before, err := e.Credits.Node.Balance(ctx, user.Public())
	if err != nil {
		return "", err
	}
	pub := user.Public()
	if _, err := e.Ctl(ctx, 0, "deliver-cs", base58.Encode(pub[:])); err != nil {
		return "", err
	}
	var bought string
	err = e.Wait(ctx, 4*time.Minute, "the delivered CS", func() (bool, error) {
		after, err := e.Credits.Node.Balance(ctx, user.Public())
		bought = (after - before).String()
		return after > before, err
	})
	if err != nil {
		return "", err
	}
	return bought + " CS delivered by R1's operator", nil
}

// applicationCount: after one relayer's vote the pending view of another counts one.
func applicationCount(ctx context.Context, e *harness.Env) (string, error) {
	id, err := e.Apply(ctx)
	if err != nil {
		return "", err
	}
	err = e.Wait(ctx, 8*time.Minute, "Tally to take R1's vote for the application", func() (bool, error) {
		_, err := e.Ctl(ctx, 0, "vote", "application", strconv.FormatUint(id, 10), "yes")
		return err == nil, err
	})
	if err != nil {
		return "", err
	}
	var seen control.Application
	err = e.Wait(ctx, 4*time.Minute, "R2 to see the vote", func() (bool, error) {
		var p control.Pending
		if err := ctlJSON(ctx, e, 1, &p, "pending"); err != nil {
			return false, err
		}
		at := slices.IndexFunc(p.Applications, func(a control.Application) bool { return a.ID == id })
		if at < 0 {
			return false, fmt.Errorf("no application %d is pending", id)
		}
		seen = p.Applications[at]
		return seen.YesRelayers == 1, fmt.Errorf("%+v", seen)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("application %d: %s", id, seen.Counts()), nil
}

// setReturn has relayer i change its CS return wallet, signed by its Polygon wallet over the typed data ctl prints.
func setReturn(ctx context.Context, e *harness.Env, i int) (string, error) {
	to := harness.TestWallet("new return").Public()
	if out, err := e.CtlSigned(ctx, i, "set-return", base58.Encode(to[:])); err != nil {
		return "", fmt.Errorf("set-return: %s: %w", out, err)
	}
	err := e.Wait(ctx, 8*time.Minute, "Registry and Bonds to hold the new return wallet", func() (bool, error) {
		r, err := record(ctx, e, i)
		if err != nil {
			return false, err
		}
		b, ok, err := e.Ten.Bonds.Bond(ctx, e.NodeWallet(i))
		return ok && r.CsReturn == to && b.CsReturn == to,
			fmt.Errorf("Registry holds %x, Bonds %x: %v", r.CsReturn, b.CsReturn, err)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("relayer %d returns to %s in Registry and Bonds", i+1, base58.Encode(to[:])), nil
}

// unpause has every relayer's operator approve the unpause until Token's and the vault's pauses are lifted.
func unpause(ctx context.Context, e *harness.Env) error {
	lifted := func() (bool, error) {
		state, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return false, err
		}
		vault, err := e.VaultPaused(ctx)
		return state.Kind == 0 && !vault, err
	}
	// each operator approves once; a refusal (not yet read, or lifted meanwhile) is tried again while either stands
	for n := range e.Relayers {
		err := e.Wait(ctx, 8*time.Minute, fmt.Sprintf("relayer %d to approve the unpause", n+1), func() (bool, error) {
			if done, err := lifted(); err != nil || done {
				return done, err
			}
			_, err := e.Ctl(ctx, n, "unpause", "--contract", "all")
			return err == nil, err
		})
		if err != nil {
			return err
		}
	}
	return e.Wait(ctx, 8*time.Minute, "both pauses to be lifted", lifted)
}

// unfoundedPause is Token's flag reason for a pause declared unfounded.
const unfoundedPause = 16

// marksDue lets the time pass in which a mark of a lifted pause would come: Token raises its flag at its next calls, so
// a user makes one, and the certificate is then the operators' to relay, so they are waited for until nothing is left.
func marksDue(ctx context.Context, e *harness.Env) error {
	if _, err := e.ToExchange(ctx, harness.TestWallet("user"), "1", harness.ConservativePrice); err != nil {
		return err
	}
	// two cycles of every relayer
	if err := e.Live(ctx, time.Second, time.Second, 0); err != nil {
		return err
	}
	_, err := pendingAndAlignment(ctx, e)
	return err
}

// pauseAndUnpause has relayer i's operator pause both chains on evidence of its own, and every relayer's operator
// approve the unpause until both are lifted.
func pauseAndUnpause(ctx context.Context, e *harness.Env, i int) (string, error) {
	path, err := e.WriteAs(ctx, i, "evidence.json", []byte(`{"why":"the operator suite"}`))
	if err != nil {
		return "", err
	}
	if _, err := e.Ctl(ctx, i, "pause", "--evidence", path, "--contract", "all"); err != nil {
		return "", err
	}
	paused := func() (token, vault bool, err error) {
		state, err := e.Ten.Token.Pause(ctx)
		if err != nil {
			return false, false, err
		}
		vault, err = e.VaultPaused(ctx)
		return state.Kind != 0, vault, err
	}
	err = e.Wait(ctx, 4*time.Minute, "Token and the vault to be paused", func() (bool, error) {
		token, vault, err := paused()
		return token && vault, err
	})
	if err != nil {
		return "", err
	}
	if err := unpause(ctx, e); err != nil {
		return "", err
	}
	if err := marksDue(ctx, e); err != nil {
		return "", err
	}
	flag, err := e.Ten.Token.Flag(ctx, e.NodeWallet(i), unfoundedPause)
	if err != nil || flag.On {
		return "", fmt.Errorf("Token flags the relayer that paused: %+v %v", flag, err)
	}
	r, err := record(ctx, e, i)
	if err != nil {
		return "", err
	}
	if r.Status != contracts.RelayerActive || r.InactiveReasons != 0 {
		return "", fmt.Errorf("the relayer that paused is marked: %+v", r)
	}
	return fmt.Sprintf("relayer %d paused both chains; the operators lifted the pauses; it is not marked", i+1), nil
}
