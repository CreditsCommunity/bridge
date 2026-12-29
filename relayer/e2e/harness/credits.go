package harness

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"math"
	"time"

	"github.com/mr-tron/base58"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/api"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// maxFee of what the harness sends, in CS.
var maxFee = credits.EncodeMaxFee(1)

// Wallet is a Credits wallet of a test: a fixed test seed, never a real key.
type Wallet struct{ key ed25519.PrivateKey }

// TestWallet is the wallet of name, the same in every run.
func TestWallet(name string) Wallet {
	seed := sha256.Sum256([]byte("relayer-e2e " + name))
	return Wallet{ed25519.NewKeyFromSeed(seed[:])}
}

// Public is the wallet's address.
func (w Wallet) Public() [32]byte { return [32]byte(w.key[32:]) }

// Sign signs m.
func (w Wallet) Sign(m []byte) []byte { return ed25519.Sign(w.key, m) }

// B58 is the address in base58.
func (w Wallet) B58() string { p := w.Public(); return base58.Encode(p[:]) }

// keyFile is the wallet's key in the format of the node's NodePrivate.txt.
func (w Wallet) keyFile() []byte { return []byte(base58.Encode(w.key)) }

// Credits sends the transactions of a test through the node API.
type Credits struct {
	Node   *credits.Node
	Addr   string
	Master credits.Signer
	// confirm waits for a transfer to arrive: a real node takes it before the block (network.go)
	confirm bool
}

func (c *Credits) send(ctx context.Context, from credits.Signer, what string,
	build func(id uint64) (*api.Transaction, error)) (*general.Variant, error) {
	res, err := c.Node.Send(ctx, from, build)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("%s: status %d: %s", what, res.Code, res.Message)
	}
	return res.Result, nil
}

// Transfer sends amount from from to to.
func (c *Credits) Transfer(ctx context.Context, from credits.Signer, to [32]byte, amount units.CS) error {
	var want units.CS
	if c.confirm {
		have, err := c.Node.Balance(ctx, to)
		if err != nil {
			return err
		}
		want = have + amount
	}
	_, err := c.send(ctx, from, "transfer of "+amount.String()+" CS", func(id uint64) (*api.Transaction, error) {
		return credits.NewTransfer(from, id, to, amount, maxFee, time.Now())
	})
	if err != nil || !c.confirm {
		return err
	}
	return c.received(ctx, to, want)
}

// Delegate delegates amount from from to to until expiry.
func (c *Credits) Delegate(ctx context.Context, from credits.Signer, to [32]byte, amount units.CS, expiry time.Time) error {
	_, err := c.send(ctx, from, "delegation of "+amount.String()+" CS", func(id uint64) (*api.Transaction, error) {
		return credits.NewDelegation(from, id, to, amount, uint64(expiry.Unix()), maxFee, time.Now())
	})
	return err
}

// Pay sends amount with the user data text to a contract's payable.
func (c *Credits) Pay(ctx context.Context, from credits.Signer, contract [32]byte, amount units.CS, text string) error {
	_, err := c.send(ctx, from, "payment "+text, func(id uint64) (*api.Transaction, error) {
		return credits.NewTextTransfer(from, id, contract, amount, []byte(text), maxFee, time.Now())
	})
	return err
}

// CallLong calls a method that answers a long.
func (c *Credits) CallLong(ctx context.Context, from credits.Signer, contract [32]byte, method string,
	params ...*general.Variant) (uint64, error) {
	v, err := c.send(ctx, from, method, func(id uint64) (*api.Transaction, error) {
		return credits.NewCall(from, id, contract, method, params, maxFee, time.Now())
	})
	if err != nil {
		return 0, err
	}
	if v == nil || v.VLong == nil || *v.VLong < 0 || *v.VLong > math.MaxInt64 {
		return 0, fmt.Errorf("%s answered %v, not a long", method, v)
	}
	return uint64(*v.VLong), nil
}
