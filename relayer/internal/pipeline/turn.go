package pipeline

// Turns are an order among honest relayers for one certificate to one target, so that one pays for it and not all.
// Nobody relies on another: after its own turn a relayer reads getCertDone and sends.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

const (
	// turnsApart is the last distance with a turn of its own; from there on a random part is added.
	turnsApart = 4
	lateSpread = time.Minute
)

// Distance is self's place in the turns of a certificate at a target, among the members of its copy in the order of
// the set: 0 sends first. moved is how often the start has moved on (a refusal or a lost relay). One that is not a
// member comes last.
func Distance(members []cert.Member, self common.Address, t cert.Type, key string, target cert.Target, moved int) int {
	signers := make([]common.Address, len(members))
	for i, m := range members {
		signers[i] = m.Signer
	}
	slices.SortFunc(signers, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	at := slices.Index(signers, self)
	if at < 0 {
		return len(signers)
	}
	h := sha256.Sum256([]byte(t.Name() + "|" + key + "|" + target.String()))
	n := uint64(len(signers))
	start := (binary.BigEndian.Uint64(h[:])%n + uint64(moved)%n) % n
	return int((uint64(at) + n - start) % n)
}

// wait is how long this relayer waits for those before it.
func (p *Pipeline) wait(members []cert.Member, k id, t cert.Target, moved int) time.Duration {
	d := Distance(members, p.self, k.t, k.key, t, moved)
	w := time.Duration(min(d, turnsApart)) * p.d.Turn
	if d >= turnsApart {
		w += time.Duration(p.d.Rand.Int63n(lateSpread.Milliseconds()+1)) * time.Millisecond
	}
	return w
}
