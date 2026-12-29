package contracts

import (
	"context"
	"fmt"
	"math"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
)

// Methods of CsUsdcRewards.
const (
	mCloseAccounting = "closeAccounting"
	mAccounting      = "getAccounting"
	mPayout          = "getPayout"
)

// Accounting is getAccounting: Sources is 1 Attest + 2 Mint + 4 Tally; Parts and Eligible are those of the epoch
// closed (or closing) last.
type Accounting struct {
	Epoch    uint64
	Sources  uint8
	Closed   bool
	Parts    uint64
	Eligible uint64
}

// Rewards is CsUsdcRewards.
type Rewards interface {
	Common
	// CloseAccounting answers "done" or "more".
	CloseAccounting(ctx context.Context, epoch uint64) (string, error)
	Accounting(ctx context.Context, epoch uint64) (Accounting, error)
	// Payout is the payload of a part of the epoch closed last.
	Payout(ctx context.Context, epoch uint64, part uint32) (string, bool, error)
	Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error)
}

type rewards struct{ conn }

// NewRewards is Rewards at addr, called by key; maxFee below 0.03 CS panics.
func NewRewards(n *credits.Node, key credits.Signer, addr [32]byte, maxFee uint16, opts ...Option) Rewards {
	return &rewards{newConn(n, key, addr, maxFee, cert.TargetRewards, nil, opts)}
}

func (r *rewards) CloseAccounting(ctx context.Context, epoch uint64) (string, error) {
	p, err := long(epoch)
	if err != nil {
		return "", err
	}
	return r.word(ctx, []string{"done", "more"}, mCloseAccounting, p)
}

func (r *rewards) Accounting(ctx context.Context, epoch uint64) (Accounting, error) {
	var none Accounting
	p, err := long(epoch)
	if err != nil {
		return none, err
	}
	s, err := r.text(ctx, mAccounting, p)
	if err != nil {
		return none, err
	}
	o, err := object([]byte(s), []string{"epoch", "sources", "closed", "parts", "eligible"})
	if err != nil {
		return none, err
	}
	v := Accounting{Epoch: o.u64("epoch"), Sources: uint8(o.small("sources", 7)), Closed: o.bit("closed"),
		Parts: o.u64("parts"), Eligible: o.u64("eligible")}
	if err := o.done(); err != nil {
		return none, err
	}
	if v.Epoch != epoch {
		return none, badAnswer("accounting of %d answered %d", epoch, v.Epoch)
	}
	return v, nil
}

func (r *rewards) Payout(ctx context.Context, epoch uint64, part uint32) (string, bool, error) {
	p, err := long(epoch)
	if err != nil {
		return "", false, err
	}
	if part > math.MaxInt32 {
		return "", false, fmt.Errorf("contracts: part %d", part)
	}
	s, err := r.text(ctx, mPayout, p, credits.VInt(int32(part)))
	if err != nil || s == "" {
		return "", false, err
	}
	o, err := object([]byte(s), []string{"epoch", "part", "payloadHash", "payload"})
	if err != nil {
		return "", false, err
	}
	gotEpoch, gotPart := o.u64("epoch"), o.u64("part")
	hash, payload := o.word("payloadHash"), o.str("payload", maxPayload)
	if err := o.done(); err != nil {
		return "", false, err
	}
	if gotEpoch != epoch || gotPart != uint64(part) || keccak([]byte(payload)) != hash {
		return "", false, badAnswer("payout part %d of epoch %d does not match", part, epoch)
	}
	return payload, true, nil
}

func (r *rewards) Flag(ctx context.Context, nodeWallet [32]byte, reason uint8) (Flag, error) {
	return r.flag(ctx, nodeWallet, reason)
}
