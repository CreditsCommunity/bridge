package harness

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// PolygonUser is a test user's Polygon account.
type PolygonUser struct {
	Key     *ecdsa.PrivateKey
	Address common.Address
}

// TestUser is the Polygon account of name, the same in every run.
func TestUser(name string) PolygonUser {
	k := testKey("user " + name)
	return PolygonUser{k, crypto.PubkeyToAddress(k.PublicKey)}
}

// USDCBalance is the account's MockUsdc balance in units of 10^-6.
func (e *Env) USDCBalance(ctx context.Context, a common.Address) (uint64, error) {
	var v *big.Int
	if err := e.Anvil.view(ctx, e.usdcABI, e.USDC, &v, "balanceOf", a); err != nil {
		return 0, err
	}
	return v.Uint64(), nil
}

// DepositUSDC gives the user amount (10^-6 USDC) of MockUsdc and deposits it to creditsTo; maxCsPrice in 10^-6 csUSDC
// per CS. It returns the deposit id.
func (e *Env) DepositUSDC(ctx context.Context, user PolygonUser, amount uint64, creditsTo [32]byte,
	maxCsPrice uint64) (uint64, error) {
	if err := e.Anvil.fund(ctx, user.Address); err != nil {
		return 0, err
	}
	send := func(to common.Address, value *big.Int, contract string, method string, args ...any) error {
		parsed := e.usdcABI
		if contract == "vault" {
			parsed = e.vaultABI
		}
		data, err := parsed.Pack(method, args...)
		if err != nil {
			return err
		}
		_, err = e.Anvil.send(ctx, user.Address, &to, data, value)
		if err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		return nil
	}
	n := new(big.Int).SetUint64(amount)
	if err := send(e.USDC, nil, "usdc", "mint", user.Address, n); err != nil {
		return 0, err
	}
	if err := send(e.USDC, nil, "usdc", "approve", e.Vault, n); err != nil {
		return 0, err
	}
	var fee *big.Int
	if err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &fee, "currentGasFee"); err != nil {
		return 0, err
	}
	var id uint64
	if err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &id, "nextDepositId"); err != nil {
		return 0, err
	}
	return id, send(e.Vault, fee, "vault", "deposit", n, creditsTo, maxCsPrice)
}

// DepositViaPage is DepositUSDC made with the deposit page's own code (claimpage/deposit.js, run by node), with the
// amount and the price as a person types them: the approval of the amount, then the deposit, from the account user.
func (e *Env) DepositViaPage(ctx context.Context, user PolygonUser, amount uint64, creditsTo [32]byte,
	maxCsPrice uint64) (uint64, error) {
	if err := e.Anvil.fund(ctx, user.Address); err != nil {
		return 0, err
	}
	data, err := e.usdcABI.Pack("mint", user.Address, new(big.Int).SetUint64(amount))
	if err != nil {
		return 0, err
	}
	if _, err := e.Anvil.send(ctx, user.Address, &e.USDC, data, nil); err != nil {
		return 0, fmt.Errorf("mint: %w", err)
	}
	decimal := func(v uint64) string { return fmt.Sprintf("%d.%06d", v/1_000_000, v%1_000_000) }
	price := ""
	if maxCsPrice != 0 {
		price = decimal(maxCsPrice)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	out, err := run(ctx, "", nil, nil, "node", filepath.Join(e.opts.repo, "relayer", "e2e", "harness", "depositpage.mjs"),
		filepath.Join(e.opts.repo, "relayer", "claimpage"), e.Anvil.URL, strconv.Itoa(chainID), e.Vault.Hex(),
		e.Contracts.Registry, strings.Join(e.Contracts10(), " "), user.Address.Hex(), decimal(amount),
		base58.Encode(creditsTo[:]), price)
	if err != nil {
		return 0, err
	}
	var got struct {
		ID uint64 `json:"id,string"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		return 0, fmt.Errorf("depositpage.mjs printed %q: %w", out, err)
	}
	return got.ID, nil
}

// Ask offers cs CS for sale in Exchange at price (csUSDC per CS, decimal).
func (e *Env) Ask(ctx context.Context, seller Wallet, cs units.CS, price string) error {
	exchange, err := Key(e.Contracts.Exchange)
	if err != nil {
		return err
	}
	return e.Credits.Pay(ctx, seller, exchange, cs, "ask|"+price)
}

func (e *Env) tokenCall(ctx context.Context, user Wallet, method, amount, second string) (uint64, error) {
	token, err := Key(e.Contracts.Token)
	if err != nil {
		return 0, err
	}
	return e.Credits.CallLong(ctx, user, token, method, credits.VDecimal(amount), credits.VString(second))
}

// BurnForEvm burns amount csUSDC of the user for USDC to the Polygon address to; the withdrawal id.
func (e *Env) BurnForEvm(ctx context.Context, user Wallet, amount string, to common.Address) (uint64, error) {
	return e.tokenCall(ctx, user, "burnForEvm", amount, strings.ToLower(to.Hex()))
}

// ToExchange sends amount csUSDC of the user to buy CS at up to maxPrice; the credit id.
func (e *Env) ToExchange(ctx context.Context, user Wallet, amount, maxPrice string) (uint64, error) {
	token, err := Key(e.Contracts.Token)
	if err != nil {
		return 0, err
	}
	return e.Credits.CallLong(ctx, user, token, "toExchange", credits.VDecimal(amount), credits.VDecimal(maxPrice))
}

// PageClaim is what the claim page saw of a withdrawal when it sent the claim.
type PageClaim struct {
	// what the vault did with the claim sent: "paid" or "queued"; "already-paid" or "already-queued" when it had the
	// withdrawal claimed before, by a relayer
	Outcome    string `json:"outcome"`
	Signatures int    `json:"signatures"` // the members' signatures it sent
	Need       int    `json:"need"`       // the vault's threshold
	Answered   int    `json:"answered"`   // the relayers whose files it read
}

// ClaimViaPage looks withdrawal id up with the claim page's own code (claimpage/claim.js, run by node) from the files of
// relayer i and those it names, and sends the claim from the account from. It returns what the vault
// did: "paid" or "queued".
func (e *Env) ClaimViaPage(ctx context.Context, i int, id uint64, from PolygonUser) (string, error) {
	c, err := e.PageClaim(ctx, i, id, from)
	return c.Outcome, err
}

// PageClaim is ClaimViaPage with all that the page saw.
func (e *Env) PageClaim(ctx context.Context, i int, id uint64, from PolygonUser) (PageClaim, error) {
	return e.pageClaim(ctx, "https://"+e.founders[i].spec.Listen+"/", id, from)
}

func (e *Env) pageClaim(ctx context.Context, root string, id uint64, from PolygonUser) (PageClaim, error) {
	var r PageClaim
	if err := e.Anvil.fund(ctx, from.Address); err != nil {
		return r, err
	}
	bridge := e.Contracts.Registry
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	out, err := run(ctx, "", []string{"NODE_EXTRA_CA_CERTS=" + e.caPEM}, nil, "node",
		filepath.Join(e.opts.repo, "relayer", "e2e", "harness", "claimpage.mjs"),
		filepath.Join(e.opts.repo, "relayer", "claimpage"), e.Anvil.URL, strconv.Itoa(chainID), e.Vault.Hex(), bridge,
		strconv.FormatUint(id, 10), root, from.Address.Hex())
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return r, fmt.Errorf("claimpage.mjs printed %q: %w", out, err)
	}
	if r.Outcome == "claimed" {
		_, _, queued, err := e.QueuedInVault(ctx, id)
		if err != nil {
			return r, err
		}
		if r.Outcome = "already-paid"; queued {
			r.Outcome = "already-queued"
		}
	}
	return r, nil
}

// WaitMinted waits until Mint holds deposit id as minted.
func (e *Env) WaitMinted(ctx context.Context, id uint64) error {
	return e.wait(ctx, 5*time.Minute, "the mint of deposit "+strconv.FormatUint(id, 10), func() (bool, error) {
		r, err := e.Ten.Mint.MintRecord(ctx, id)
		return err == nil && r.Status != 0, err
	})
}

// WaitRecorded waits until Custody holds withdrawal id.
func (e *Env) WaitRecorded(ctx context.Context, id uint64) error {
	return e.wait(ctx, 5*time.Minute, "Custody's record of withdrawal "+strconv.FormatUint(id, 10), func() (bool, error) {
		_, ok, err := e.Ten.Custody.Withdrawal(ctx, id)
		return ok, err
	})
}

// WaitPaid waits until the vault has withdrawal id claimed.
func (e *Env) WaitPaid(ctx context.Context, id uint64) error {
	return e.wait(ctx, 2*time.Minute, "the payment of withdrawal "+strconv.FormatUint(id, 10), func() (bool, error) {
		var claimed bool
		err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &claimed, "claimed", id)
		return claimed, err
	})
}

// queueEntry is IUsdcVault.QueuedClaim, field by field: it is filled by position.
type queueEntry struct {
	WithdrawalId          uint64
	Kind                  uint8
	Delayed, Paid         bool
	UnlockTime, FirstSeen uint64
	To, FallbackTo        common.Address
	Amount                *big.Int
	CreditsTo             [32]byte
}

// QueuedInVault is what the vault's queue holds for withdrawal id and has not paid; false when it holds nothing.
func (e *Env) QueuedInVault(ctx context.Context, id uint64) (to common.Address, amount *big.Int, found bool, err error) {
	var tail *big.Int
	if err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &tail, "queueTail"); err != nil {
		return to, nil, false, err
	}
	for i := tail.Int64() - 1; i >= 0; i-- {
		var out struct{ Entry queueEntry }
		if err := e.Anvil.view(ctx, e.vaultABI, e.Vault, &out, "queued", big.NewInt(i)); err != nil {
			return to, nil, false, err
		}
		if out.Entry.WithdrawalId == id && !out.Entry.Paid {
			return out.Entry.To, out.Entry.Amount, true, nil
		}
	}
	return to, nil, false, nil
}

// Wait waits up to timeout for cond; it ends early when a relayer exits.
func (e *Env) Wait(ctx context.Context, timeout time.Duration, what string, cond func() (bool, error)) error {
	return e.wait(ctx, timeout, what, cond)
}

// RegistryState is Registry's state word.
func (e *Env) RegistryState(ctx context.Context) (string, error) { return e.registryState(ctx) }

// ListenAddress is where relayer i serves its published files (https).
func (e *Env) ListenAddress(i int) string { return e.founders[i].spec.Listen }

// NodeWallet is the node wallet of relayer i.
func (e *Env) NodeWallet(i int) [32]byte { return e.founders[i].node.Public() }
