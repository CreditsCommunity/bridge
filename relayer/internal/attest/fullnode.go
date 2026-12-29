package attest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/CreditsCommunity/bridge/relayer/internal/cert"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/credits"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

const challenges = 5

// ChallengeSeqs are the 5 blocks every relayer asks a candidate for on a day (plan Decision 10): head is the first
// block of the day and firstBlockHash its hash, seed = keccak256(be32(day) || be64(relayerID) || firstBlockHash),
// seq_k = 1 + (keccak256(seed || byte(k)) mod (head - minAge)), k = 1..5. nil while there is no block that old.
func ChallengeSeqs(day uint32, relayerID uint64, firstBlockHash []byte, head, minAge int64) []int64 {
	span := head - minAge
	if minAge < 0 || span <= 0 {
		return nil
	}
	var head12 [12]byte
	binary.BigEndian.PutUint32(head12[:4], day)
	binary.BigEndian.PutUint64(head12[4:], relayerID)
	seed := crypto.Keccak256(head12[:], firstBlockHash)
	out := make([]int64, challenges)
	for k := range out {
		h := new(big.Int).SetBytes(crypto.Keccak256(seed, []byte{byte(k + 1)}))
		out[k] = 1 + h.Mod(h, big.NewInt(span)).Int64()
	}
	return out
}

// CheckFullNode compares the hash and previous hash of blocks seqs at the candidate's node with our own: True when all
// match, False for a different or missing block of the candidate, Unknown when it cannot be told (no blocks to ask,
// the candidate unreachable or answering badly, or our own node failing). A candidate is never False for our failure.
func CheckFullNode(ctx context.Context, own, remote credits.Chain, seqs []int64) cert.Tri {
	if len(seqs) == 0 {
		return cert.Unknown
	}
	for _, s := range seqs {
		want, err := own.Block(ctx, s)
		if err != nil {
			return cert.Unknown
		}
		got, err := remote.Block(ctx, s)
		switch {
		case errors.Is(err, credits.ErrNotFound):
			return cert.False
		case err != nil:
			return cert.Unknown
		case !bytes.Equal(got.Hash, want.Hash) || !bytes.Equal(got.PrevHash, want.PrevHash):
			return cert.False
		}
	}
	return cert.True
}

// BondTri is the B condition (spec 5.9.1): a bond of bondAmount, locked, and the key Registry records for the relayer
// (registryKey) bound in Bonds to the bond's node wallet as its current key (key is Bonds' getKey of registryKey, the
// zero record for none). In Bootstrap, where nothing can be locked yet, the caller passes a bound bond as locked
// (spec 5.14 step 3). Unknown is the caller's when Bonds cannot be read.
func BondTri(b contracts.Bond, bondAmount units.CS, key contracts.KeyRec, registryKey common.Address) cert.Tri {
	if registryKey != (common.Address{}) && bondAmount > 0 && b.Locked && b.BondCS == bondAmount &&
		key.NodeWallet == b.NodeWallet && key.Until == 0 {
		return cert.True
	}
	return cert.False
}
