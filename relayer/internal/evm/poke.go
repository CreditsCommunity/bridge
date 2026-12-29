package evm

import (
	"context"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum"
)

// pendingGetters are the vault's pending changes that pokePending applies once matured; each returns the value and the
// time it matures, 0 if none.
var pendingGetters = []string{"pendingCap", "pendingDailyCap", "pendingWhitelist"}

// PokeMatured implements Poker. The call is simulated like any other update and needs no signature.
func (s *submitter) PokeMatured(ctx context.Context) (bool, error) {
	rctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	h, err := s.multi.CommonFinalized(rctx)
	if err != nil {
		return false, err
	}
	matured := false
	for _, method := range pendingGetters {
		data, err := vaultABI.Pack(method)
		if err != nil {
			return false, fmt.Errorf("evm: vault %s: %w", method, err)
		}
		out, err := s.multi.Call(rctx, ethereum.CallMsg{To: &s.vault, Data: data}, new(big.Int).Set(h.Number))
		if err != nil {
			return false, fmt.Errorf("evm: vault %s: %w", method, err)
		}
		values, err := unpack(vaultABI.Methods[method].Outputs, out)
		if err != nil || len(values) != 2 {
			return false, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
		}
		at, ok := values[1].(uint64)
		if !ok {
			return false, fmt.Errorf("%w: vault %s: result does not decode", ErrBadData, method)
		}
		matured = matured || at != 0 && at <= h.Time
	}
	if !matured {
		return false, nil
	}
	data, err := vaultABI.Pack("pokePending")
	if err != nil {
		return false, fmt.Errorf("evm: vault pokePending: %w", err)
	}
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	case <-ctx.Done():
		return false, fmt.Errorf("evm: pokePending not sent: %w", ctx.Err())
	}
	_, err = s.submitOther(ctx, request{kind: "poke", id: [32]byte{31: 1}, data: data}, s.pauses.Load())
	return err == nil, err
}
