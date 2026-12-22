package evm

import (
	"cmp"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// SentTx is what the submitter knows about one of its nonces.
type SentTx struct {
	Nonce uint64
	Kind  string // of the update Tx carries
	// ID tells updates apart: the message digest, of a pause the calldata hash
	ID [32]byte
	Tx *types.Transaction
	// Hashes are all the transactions sent for the nonce that may still be
	// mined, oldest first, whatever they carry.
	Hashes []common.Hash
	At     time.Time // when Tx was signed
	// Of a pause: when a source first accepted its full gas limit, and the lowest price of a full-limit transaction a
	// source may hold at the nonce. See SubmitPause.
	Accepted  time.Time
	FullPrice *big.Int `json:",omitempty"`
}

// MaxCost is what the transaction can cost at most, in wei: of the
// transactions of one nonce only one is mined.
func (t SentTx) MaxCost() *big.Int {
	return new(big.Int).Mul(t.Tx.GasPrice(), new(big.Int).SetUint64(t.Tx.Gas()))
}

// SentLog keeps the SentTx of the nonces not yet mined. Save returns only when
// the record is kept: a transaction that cannot be recorded is not sent.
type SentLog interface {
	Load() ([]SentTx, error) // ascending by nonce
	Save(SentTx) error       // replaces the record of the same nonce
	Delete(nonce uint64) error
}

// memoryLog is a SentLog that a restart empties.
type memoryLog struct {
	mu  sync.Mutex
	byN map[uint64]SentTx
}

// NewMemorySentLog keeps the records in memory. After a restart the submitter
// knows only the chain's nonces: a pause takes the first nonce not mined,
// raising its price while a source says it is too low; every other kind is queued at the pending nonce and replaces nothing, since what waits
// there may be a pause.
func NewMemorySentLog() SentLog { return &memoryLog{byN: map[uint64]SentTx{}} }

func (l *memoryLog) Load() ([]SentTx, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]SentTx, 0, len(l.byN))
	for _, t := range l.byN {
		t.Hashes = slices.Clone(t.Hashes)
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b SentTx) int { return cmp.Compare(a.Nonce, b.Nonce) })
	return out, nil
}

func (l *memoryLog) Save(t SentTx) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	t.Hashes = slices.Clone(t.Hashes)
	l.byN[t.Nonce] = t
	return nil
}

func (l *memoryLog) Delete(nonce uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byN, nonce)
	return nil
}
