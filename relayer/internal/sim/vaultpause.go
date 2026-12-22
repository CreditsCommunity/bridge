package sim

import (
	"context"
	"slices"
)

// The vault's getters of who may pause.

func (r vaultReader) PauseBannedUntil(_ context.Context, node [32]byte, block uint64) (v uint64, err error) {
	err = r.read(block, func(s *vaultState) { v = uint64(s.bannedUntil[node]) })
	return v, err
}

func (r vaultReader) EpisodePausers(_ context.Context, block uint64) (out [][32]byte, err error) {
	err = r.read(block, func(s *vaultState) { out = slices.Clone(s.episodeNodeWallets) })
	return out, err
}
