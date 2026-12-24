//go:build faults

package loops_test

import (
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/faults"
)

func TestDivergentDigestFault(t *testing.T) {
	t.Parallel()
	c := newCluster(t, 3)
	f, err := faults.Parse(faults.DivergentDigest)
	must(t, err)
	bad := c.Envs[2]
	bad.Faults = f
	bad.start(t)
	c.firstHourPast(t)
	h := c.atOffset(t, time.Minute)
	for _, e := range c.Envs {
		e.digest(t)
	}
	good := c.Envs[0].digestFile(t, h-1).Digest
	if bad.digestFile(t, h-1).Digest == good {
		t.Fatal("the faulty digest is the same")
	}
	got, err := c.W.Tally(0).Digests(ctx)
	must(t, err)
	p := got.Periods[0]
	i := slices.IndexFunc(p.Hashes, func(x contracts.DigestHash) bool { return hexutil.Encode(x.Hash[:]) == good })
	if i < 0 || !p.HasAccepted || hexutil.Encode(p.Accepted[:]) != good || len(p.Marked) != 1 {
		t.Fatalf("%+v", p)
	}
}
