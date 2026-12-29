package evm

import (
	"errors"
	"testing"
)

type codedError string

func (e codedError) Error() string { return string(e) }
func (codedError) ErrorCode() int  { return -32000 }

// Only what says that an old state is gone is ErrNoState, and nothing of the provider's text is kept.
func TestCleanKeepsThatTheStateIsGone(t *testing.T) {
	s := &rpcSource{host: "rpc.example"}
	for _, text := range []string{"missing trie node 1f2e (path )", "historical state 0xab is not available",
		"required historical state unavailable", "state has been pruned", "old data not available due to pruning",
		"BlockOutOfRangeError: block height is 4900 but requested was 100"} {
		if err := s.clean("call", codedError(text)); !errors.Is(err, ErrNoState) ||
			err.Error() != "evm: rpc.example call: JSON-RPC error -32000: evm: the source no longer has that state" {
			t.Error(text, err)
		}
	}
	for _, text := range []string{"execution reverted", "header not found", "rate limited"} {
		if err := s.clean("call", codedError(text)); errors.Is(err, ErrNoState) {
			t.Error(text, err)
		}
	}
}
