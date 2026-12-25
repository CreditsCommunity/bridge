package pipeline

// Turns are an order among honest relayers for one certificate to one target, so that one pays for it and not all.
// Nobody relies on another: after its own turn a relayer reads getCertDone and sends.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math/rand"
	"slices"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
)

const (
	// turnsApart is the last distance with a turn of its own; from there on a random part is added.
	turnsApart = 4
	lateSpread = time.Minute
)

// turnRun is how many consecutive ids of a strict channel share their turns (spec 7.10, revision 9.17). Such a
// channel takes one id a transaction, each only after the one before it: with a start of its own for every id, the
// relayer whose turn came learnt in its next cycle that the id before was applied, and the channel moved one id a
// cycle. With runs, the one that sent an id is the first for the next and sends it at once.
const turnRun = 16

// turnKey is what gives a certificate its place in the turns: its key, or the run of its id on a strict channel.
func turnKey(t cert.Type, key string) string {
	if t == cert.Burn || t == cert.ExchangeDebits {
		if n, err := strconv.ParseUint(key, 10, 64); err == nil {
			return "run " + strconv.FormatUint(n/turnRun, 10)
		}
	}
	return key
}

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
	h := sha256.Sum256([]byte(t.Name() + "|" + turnKey(t, key) + "|" + target.String()))
	n := uint64(len(signers))
	start := (binary.BigEndian.Uint64(h[:])%n + uint64(moved)%n) % n
	return int((uint64(at) + n - start) % n)
}

// wait is how long this relayer waits for those before it.
func (p *Pipeline) wait(members []cert.Member, k id, t cert.Target, moved int) time.Duration {
	return turnAfter(Distance(members, p.self, k.t, k.key, t, moved), p.d.Turn, p.d.Rand)
}

// turnAfter is the wait of the relayer at distance d.
func turnAfter(d int, turn time.Duration, r *rand.Rand) time.Duration {
	w := time.Duration(min(d, turnsApart)) * turn
	if d >= turnsApart {
		w += time.Duration(r.Int63n(lateSpread.Milliseconds()+1)) * time.Millisecond
	}
	return w
}

// DeliveryWait is how long self waits before it sends a deliverCs, among the members of Exchange's copy: claim is
// "<wallet base58>:<credit>", or "<wallet base58>:<untouched since, ms>" for a claim nobody waits for.
func DeliveryWait(members []cert.Member, self common.Address, claim string, turn time.Duration,
	r *rand.Rand) time.Duration {
	return turnAfter(Distance(members, self, cert.ExchangeCredit, claim, cert.TargetExchange, 0), turn, r)
}
