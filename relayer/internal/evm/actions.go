package evm

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/eip712"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

// The reads that say which approved vault action the vault can take next.

// ActionEvent is one vault event of an action that Gov approves: cap, gasparams, migration or mindeposit. Message is
// the applied message with nonce 0, to compare it with an approved action.
type ActionEvent struct {
	Kind        string
	Block, Time uint64
	Message     eip712.Message
}

// PendingCaps are the cap and daily cap raises the vault has not applied yet.
type PendingCaps struct {
	Cap, DailyCap     units.CsUSDC
	CapAt, DailyCapAt uint64
}

var actionEvents = map[string]string{"CapSet": "cap", "GasParamsSet": "gasparams", "MigrationSet": "migration",
	"MinDepositSet": "mindeposit"}

// Actions implements VaultReader.
func (r *vaultReader) Actions(ctx context.Context, from, to uint64) ([]ActionEvent, error) {
	names := map[common.Hash]string{}
	var topics []common.Hash
	for name := range actionEvents {
		id := vaultABI.Events[name].ID
		names[id] = name
		topics = append(topics, id)
	}
	logs, err := r.m.Logs(ctx, ethereum.FilterQuery{FromBlock: new(big.Int).SetUint64(from),
		ToBlock: new(big.Int).SetUint64(to), Addresses: []common.Address{r.vault}, Topics: [][]common.Hash{topics}})
	if err != nil {
		return nil, err
	}
	out := make([]ActionEvent, 0, len(logs))
	for _, l := range logs {
		bad := fmt.Errorf("%w: malformed %s log in block %d", ErrBadData, names[l.Topics[0]], l.BlockNumber)
		name := names[l.Topics[0]]
		data, err := unpack(vaultABI.Events[name].Inputs.NonIndexed(), l.Data)
		if err != nil {
			return nil, bad
		}
		var n []*big.Int
		for _, v := range data {
			if x, ok := v.(*big.Int); ok {
				n = append(n, x)
			}
		}
		e := ActionEvent{Kind: actionEvents[name], Block: l.BlockNumber}
		switch {
		case name == "CapSet" && len(n) == 2:
			e.Message = eip712.Cap{Cap: n[0], DailyCap: n[1]}
		case name == "GasParamsSet" && len(n) == 5:
			e.Message = eip712.GasParams{GasFee: n[0], GasPoolTarget: n[1], MaxRefundPerTx: n[2],
				MaxRefundGasPrice: n[3], MaxRefundPerHour: n[4]}
		case name == "MigrationSet" && len(l.Topics) == 2:
			e.Message = eip712.Migration{Target: common.BytesToAddress(l.Topics[1].Bytes())}
		case name == "MinDepositSet" && len(n) == 1:
			e.Message = eip712.MinDeposit{Amount: n[0]}
		default:
			return nil, bad
		}
		h, err := r.m.header(ctx, l.BlockNumber)
		if err != nil {
			return nil, err
		}
		e.Time = h.Time
		out = append(out, e)
	}
	return out, nil
}

// Founders implements VaultReader.
func (r *vaultReader) Founders(ctx context.Context, block uint64) ([]common.Address, error) {
	list, err := call[[]common.Address](ctx, r, block, "founders")
	if err == nil && len(list) > maxSigs {
		list, err = nil, fmt.Errorf("%w: vault has %d founders", ErrBadData, len(list))
	}
	return list, err
}

// PendingCaps implements VaultReader.
func (r *vaultReader) PendingCaps(ctx context.Context, block uint64) (p PendingCaps, err error) {
	one := func(method string) (units.CsUSDC, uint64, error) {
		data, err := vaultABI.Pack(method)
		if err != nil {
			return 0, 0, fmt.Errorf("evm: vault %s: %w", method, err)
		}
		out, err := r.m.Call(ctx, ethereum.CallMsg{To: &r.vault, Data: data}, new(big.Int).SetUint64(block))
		if err != nil {
			return 0, 0, fmt.Errorf("evm: vault %s: %w", method, err)
		}
		if v, err := unpack(vaultABI.Methods[method].Outputs, out); err == nil && len(v) == 2 {
			value, ok := v[0].(*big.Int)
			at, ok2 := v[1].(uint64)
			if ok && ok2 && value.IsInt64() && value.Sign() >= 0 {
				return units.CsUSDC(value.Int64()), at, nil
			}
		}
		return 0, 0, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
	}
	if p.Cap, p.CapAt, err = one("pendingCap"); err != nil {
		return PendingCaps{}, err
	}
	if p.DailyCap, p.DailyCapAt, err = one("pendingDailyCap"); err != nil {
		return PendingCaps{}, err
	}
	return p, nil
}

// HasCode implements VaultReader.
func (r *vaultReader) HasCode(ctx context.Context, a common.Address, block uint64) (bool, error) {
	all, err := ask(ctx, r.m, "code", func(ctx context.Context, s Source) (bool, error) {
		code, err := s.CodeAt(ctx, a, new(big.Int).SetUint64(block))
		return len(code) > 0, err
	})
	if err != nil {
		return false, err
	}
	for i, has := range all {
		if has != all[0] {
			return false, fmt.Errorf("%w: code of %s at block %d, sources 1 and %d", ErrDisagree, a, block, i+1)
		}
	}
	return all[0], nil
}
