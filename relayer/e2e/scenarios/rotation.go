package scenarios

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
	"github.com/CreditsCommunity/bridge/relayer/internal/publish"
)

// rotation has the second relayer take a new signing key while a withdrawal it signed is not claimed: Bonds and
// Registry, the new set on the nine copies and on the vault, and only then the restart with the key, as ctl status says.
// The claim is then paid with only as many relayers' files readable as the vault needs, the rotated one among them: so
// with the signature its new key made. A second restart finds neither a conflict nor a lost store.
func rotation(ctx context.Context, e *harness.Env) (string, error) {
	const i = 1
	user, polygon, recipient := harness.TestWallet("user"), harness.TestUser("depositor"), harness.TestUser("recipient")
	need := cert.ThresholdsOf(len(e.Relayers)).T
	stopped := spares(len(e.Relayers), i, need)
	var keepers []int
	for k := range e.Relayers {
		if !slices.Contains(stopped, k) {
			keepers = append(keepers, k)
		}
	}
	old, err := signerOf(ctx, e, i)
	if err != nil {
		return "", err
	}

	// the claim here is the page's own, with the signature of the rotated key: no relayer claims for the user
	if err := e.ClaimPayments(false); err != nil {
		return "", err
	}
	// recorded and signed, not claimed
	id, err := e.BurnForEvm(ctx, user, burnAmount, recipient.Address)
	if err != nil {
		return "", err
	}
	if err := e.WaitRecorded(ctx, id); err != nil {
		return "", err
	}
	for _, k := range keepers {
		var by common.Address
		if k == i {
			by = old
		}
		if err := waitClaimFile(ctx, e, k, id, by); err != nil {
			return "", err
		}
	}

	refunds, err := e.Refunds(ctx)
	if err != nil {
		return "", err
	}
	path, err := e.NewSignerKey(ctx, i)
	if err != nil {
		return "", err
	}
	out, err := e.CtlSigned(ctx, i, "rotate-signer", "--new-key", path)
	if err != nil {
		return "", fmt.Errorf("rotate-signer: %s: %w", out, err)
	}
	key, err := signerOf(ctx, e, i)
	if err != nil || key == old {
		return "", fmt.Errorf("Registry's record holds the key %s after rotate-signer, before it %s: %v", key, old, err)
	}
	early := func(said string) error {
		lacking, err := lacking(ctx, e, i, key)
		if err != nil || len(lacking) > 0 {
			return fmt.Errorf("%s said to restart while the new key is not held by %v: %v", said, lacking, err)
		}
		return nil
	}
	if saysRestart([]string{string(out)}) {
		if err := early("rotate-signer"); err != nil {
			return "", err
		}
	}
	notYet := 0
	var broken error
	err = e.Wait(ctx, 8*time.Minute, "ctl status to say restart now", func() (bool, error) {
		raw, err := e.Ctl(ctx, i, "status")
		if err != nil {
			return false, err
		}
		var status control.Status
		if err := json.Unmarshal(raw, &status); err != nil {
			return false, fmt.Errorf("ctl status printed %q: %w", raw, err)
		}
		if !saysRestart(status.Warnings) {
			notYet++
			return false, fmt.Errorf("its warnings: %q", status.Warnings)
		}
		// read after what was said: a set once held stays held
		broken = early("ctl status")
		return true, nil
	})
	if err != nil || broken != nil {
		return "", fmt.Errorf("restart now: %v %v", err, broken)
	}
	err = e.Wait(ctx, 8*time.Minute, "set 1 on the nine copies and the vault", func() (bool, error) {
		for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
			cd, err := e.Ten.Target(t).CertDone(ctx, cert.SignerSet, "1")
			if err != nil || cd.State == "none" {
				return false, fmt.Errorf("%s: %s %v", t, cd.State, err)
			}
		}
		n, err := e.VaultNonce(ctx)
		if err != nil || n < 1 {
			return false, fmt.Errorf("the vault is at set %d: %v", n, err)
		}
		after, err := e.Refunds(ctx)
		return after > refunds, fmt.Errorf("the vault has refunded %d submissions since the rotation began", after-refunds)
	})
	if err != nil {
		return "", err
	}

	// the restart with the new key, then one more
	restart := func(start func() error) error {
		since := len(e.RelayerLog(i))
		if err := start(); err != nil {
			return err
		}
		return waitRestarted(ctx, e, i, e.Now().UnixMilli(), since)
	}
	first := len(e.RelayerLog(i))
	if err := restart(func() error { return e.UseSignerKey(i, path) }); err != nil {
		return "", fmt.Errorf("the restart with the new key: %w", err)
	}
	if err := waitClaimFile(ctx, e, i, id, key); err != nil {
		return "", err
	}
	if err := restart(func() error {
		if err := e.StopRelayer(i); err != nil {
			return err
		}
		return e.StartRelayer(i, "", "")
	}); err != nil {
		return "", fmt.Errorf("the second restart: %w", err)
	}

	// the claim, which now needs the new key's signature
	for _, k := range stopped {
		if err := e.StopRelayer(k); err != nil {
			return "", err
		}
	}
	got, err := e.USDCBalance(ctx, recipient.Address)
	if err != nil {
		return "", err
	}
	claim, err := e.PageClaim(ctx, i, id, polygon)
	if err != nil {
		return "", err
	}
	want := harness.PageClaim{Outcome: "paid", Signatures: need, Need: need, Answered: need}
	if claim != want {
		return "", fmt.Errorf("the page's claim of withdrawal %d was %+v, want %+v", id, claim, want)
	}
	if err := e.WaitPaid(ctx, id); err != nil {
		return "", err
	}
	paid, err := e.USDCBalance(ctx, recipient.Address)
	if err != nil || paid-got != burnPaid {
		return "", fmt.Errorf("the recipient holds %d units of USDC, %d before the claim, want %d more: %v", paid, got,
			burnPaid, err)
	}
	for _, k := range stopped {
		if err := e.StartRelayer(k, "", ""); err != nil {
			return "", err
		}
	}
	if err := waitRestarted(ctx, e, i, e.Now().UnixMilli(), first); err != nil {
		return "", fmt.Errorf("after the claim: %w", err)
	}
	if err := e.ClaimPayments(true); err != nil {
		return "", err
	}
	return fmt.Sprintf("relayer %d signs with its new key; the nine copies and the vault hold the set; ctl status "+
		"said to restart once they did (%d looks before it did not); the submitter was refunded; withdrawal %d, signed "+
		"with the old key, was paid from the files of %d relayers, the rotated one among them; two restarts raised "+
		"neither cert-conflict nor store-lost", i+1, notYet, id, need), nil
}

// spares are the last n-need of the n relayers, keep left out.
func spares(n, keep, need int) []int {
	var out []int
	for k := n - 1; k >= 0 && len(out) < n-need; k-- {
		if k != keep {
			out = append(out, k)
		}
	}
	slices.Reverse(out)
	return out
}

// saysRestart reports that one of the warnings says to restart with the record's key now.
func saysRestart(warnings []string) bool {
	return slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "restart now") })
}

// signerOf is the signing key of the Registry record of relayer i.
func signerOf(ctx context.Context, e *harness.Env, i int) (common.Address, error) {
	list, err := e.Ten.Registry.Relayers(ctx)
	if err != nil {
		return common.Address{}, err
	}
	node := e.NodeWallet(i)
	for _, r := range list {
		if r.NodeWallet == node {
			return r.EvmSigner, nil
		}
	}
	return common.Address{}, fmt.Errorf("Registry has no record of relayer %d", i+1)
}

// lacking are the contracts, and "vault", whose set does not hold relayer i with key.
func lacking(ctx context.Context, e *harness.Env, i int, key common.Address) ([]string, error) {
	node := e.NodeWallet(i)
	var out []string
	for _, t := range cert.Targets(cert.Fact{Type: cert.SignerSet}) {
		c, err := e.Ten.Target(t).CopySet(ctx, -1)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		if !slices.ContainsFunc(c.Members, func(m cert.Member) bool { return m.NodeWallet == node && m.Signer == key }) {
			out = append(out, t.String())
		}
	}
	signers, err := e.VaultSigners(ctx)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	if !slices.Contains(signers, key) {
		out = append(out, "vault")
	}
	return out, nil
}

// getPublished reads file name of the tree that relayer i serves.
func getPublished(e *harness.Env, client *http.Client, i int, name string, out any) error {
	res, err := client.Get(fmt.Sprintf("https://%s/31337/%s/%s", e.ListenAddress(i), e.Contracts.Registry, name))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s of relayer %d: %s", name, i+1, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// waitClaimFile waits until relayer i serves its claim file of withdrawal id, signed by by unless that is zero.
func waitClaimFile(ctx context.Context, e *harness.Env, i int, id uint64, by common.Address) error {
	client := e.HTTPClient()
	defer client.CloseIdleConnections()
	return e.Wait(ctx, 6*time.Minute, fmt.Sprintf("relayer %d's claim file of withdrawal %d", i+1, id),
		func() (bool, error) {
			var f publish.ClaimFile
			if err := getPublished(e, client, i, fmt.Sprintf("claims/%d.json", id), &f); err != nil {
				return false, err
			}
			return by == common.Address{} || common.HexToAddress(f.Signer) == by,
				fmt.Errorf("signed by %s, want %s", f.Signer, by)
		})
}

// restarted reports that s was published after after, by a run whose restart checks have passed and whose watchdog
// is complete.
func restarted(s publish.Status, after int64) bool {
	return s.AtMs > after && s.Watchdog == "ok" && s.Phase == "" && !slices.Contains(s.Alarms, "restart-unchecked")
}

// noLoss is an error if s or log tells of a conflict with what was signed, or of a lost store.
func noLoss(s publish.Status, log []byte) error {
	for _, name := range []string{"cert-conflict", "store-lost"} {
		if slices.Contains(s.Alarms, name) || bytes.Contains(log, []byte("alarm "+name)) {
			return fmt.Errorf("alarm %s: status.json has %v", name, s.Alarms)
		}
	}
	return nil
}

// waitRestarted waits for the restart checks of the run of relayer i, and fails if it, or anything logged from since
// on, tells of a conflict or a lost store.
func waitRestarted(ctx context.Context, e *harness.Env, i int, after int64, since int) error {
	client := e.HTTPClient()
	defer client.CloseIdleConnections()
	var s publish.Status
	err := e.Wait(ctx, 6*time.Minute, fmt.Sprintf("relayer %d to pass its restart checks", i+1), func() (bool, error) {
		if err := getPublished(e, client, i, "status.json", &s); err != nil {
			return false, err
		}
		if err := noLoss(s, e.RelayerLog(i)[since:]); err != nil {
			return false, err
		}
		return restarted(s, after), fmt.Errorf("status of %d: watchdog %s, alarms %v", s.AtMs, s.Watchdog, s.Alarms)
	})
	if err != nil {
		return err
	}
	return noLoss(s, e.RelayerLog(i)[since:])
}
