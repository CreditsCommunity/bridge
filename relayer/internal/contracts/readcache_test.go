package contracts

import "github.com/CreditsCommunity/bridge/relayer/internal/credits"

// An answer of the read cache reaches no round as far from the one that first saw it as an older pause state has to
// stand before it is believed.
const _ = uint(rolledBackBlocks - credits.ReadCacheBlocks - 1)
