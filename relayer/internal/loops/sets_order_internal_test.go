package loops

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
)

// turning is a set that changes, at Registry and at every copy, when a copy is read for the first time.
type turning struct{ now contracts.CopySet }

func turned() contracts.CopySet {
	return contracts.CopySet{Nonce: 1, Members: []cert.Member{{Signer: common.Address{19: 2}}}}
}

type turningCopy struct {
	contracts.Token
	s *turning
}

func (c turningCopy) CopySet(context.Context, int64) (contracts.CopySet, error) {
	c.s.now = turned()
	return c.s.now, nil
}

type turningRegistry struct {
	contracts.Registry
	s *turning
}

func (c turningRegistry) CopySet(context.Context, int64) (contracts.CopySet, error) {
	return c.s.now, nil
}

// Registry is read after the copies, and anew: a rotation that lands at a copy's read, or one that a reading of
// Registry made earlier in the run has not seen, is not a set ahead.
func TestRegistryReadAfterTheCopies(t *testing.T) {
	t.Parallel()
	old := contracts.CopySet{Members: []cert.Member{{Signer: common.Address{19: 1}}}}
	for name, cached := range map[string]bool{"read by the comparison": false, "read earlier in the run": true} {
		s := &turning{now: old}
		r := &wdRun{e: &Env{Ten: contracts.Ten{Token: turningCopy{s: s}, Registry: turningRegistry{s: s}}}}
		if cached {
			r.sets = map[cert.Target]contracts.CopySet{cert.TargetRegistry: old}
		}
		got, _, err := r.comparedSets(context.Background())
		if got[cert.TargetToken].diff != ([32]byte{}) || !got[cert.TargetToken].judged || err != nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}
