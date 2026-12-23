package archive

import (
	"context"
	"fmt"

	"github.com/CreditsCommunity/bridge/relayer/internal/credits/gen/general"
)

// Try replays contract to the end of its history and runs one more call of caller there, which changes nothing on
// the chain. message is what the contract threw, "" when it took the call.
func (r *Replayer) Try(ctx context.Context, contract, caller [32]byte, method string,
	params []*general.Variant, timeMs int64) (message string, ok bool, err error) {
	s, err := r.Replay(ctx, contract, func(ReplayState) bool { return false })
	if err != nil {
		return "", false, err
	}
	defer s.Close()
	rs, is := s.(*replayState)
	if !is {
		return "", false, fmt.Errorf("archive: no replayed state to call")
	}
	out, err := rs.engine.Call(ctx, caller, rs.state, method, params, timeMs)
	if err != nil {
		return "", false, fmt.Errorf("archive: %s: %w", method, err)
	}
	if err := rs.engine.Check(); err != nil {
		return "", false, fmt.Errorf("archive: %w", err)
	}
	return out.Err, out.OK, nil
}
