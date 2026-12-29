// Package merkle is the tree of Custody's withdrawal roots (contracts/credits/src/lib/Merkle.java): nodes are
// keccak256(left ‖ right) and an odd last node is promoted unchanged. Only full trees have paths.
package merkle

import "github.com/ethereum/go-ethereum/crypto"

func node(l, r [32]byte) [32]byte { return crypto.Keccak256Hash(l[:], r[:]) }

func up(level [][32]byte) [][32]byte {
	out := make([][32]byte, (len(level)+1)/2)
	for i := range out {
		if 2*i+1 < len(level) {
			out[i] = node(level[2*i], level[2*i+1])
		} else {
			out[i] = level[2*i]
		}
	}
	return out
}

// Root is the root of the leaves, zero for none.
func Root(leaves [][32]byte) [32]byte {
	if len(leaves) == 0 {
		return [32]byte{}
	}
	level := leaves
	for len(level) > 1 {
		level = up(level)
	}
	return level[0]
}

// Path is the siblings of the leaf at index, bottom first. It is nil for an index out of range, and for a leaf
// that has no sibling at some level (no contract accepts such a proof).
func Path(leaves [][32]byte, index int) [][32]byte {
	if index < 0 || index >= len(leaves) {
		return nil
	}
	out := [][32]byte{}
	for level := leaves; len(level) > 1; level, index = up(level), index/2 {
		if index^1 >= len(level) {
			return nil
		}
		out = append(out, level[index^1])
	}
	return out
}

// Verify reports whether leaf at index, hashed up with path, gives root.
func Verify(leaf [32]byte, index uint64, path [][32]byte, root [32]byte) bool {
	if len(path) > 30 || index >= 1<<len(path) {
		return false
	}
	n := leaf
	for d, s := range path {
		if index>>d&1 == 0 {
			n = node(n, s)
		} else {
			n = node(s, n)
		}
	}
	return n == root
}

// Fold is the root of a fold of bucket roots (1,024 of them).
func Fold(roots [][32]byte) [32]byte { return Root(roots) }

// ProofBytes is the merklePath of proveFalseSignature: the true leaf, the siblings up to the bucket root and,
// for a folded bucket, those up to the fold root.
func ProofBytes(leaf [32]byte, bucketPath, foldPath [][32]byte) []byte {
	out := append([]byte{}, leaf[:]...)
	for _, path := range [][][32]byte{bucketPath, foldPath} {
		for _, s := range path {
			out = append(out, s[:]...)
		}
	}
	return out
}
