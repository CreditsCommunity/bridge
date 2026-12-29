package loops_test

import (
	"math/big"

	"github.com/mr-tron/base58"
)

func bigInt(v uint64) *big.Int { return new(big.Int).SetUint64(v) }

func base58Of(k [32]byte) string { return base58.Encode(k[:]) }
