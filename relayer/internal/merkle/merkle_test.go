package merkle

import (
	"encoding/binary"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func leaf(i int) [32]byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(i))
	return crypto.Keccak256Hash(b[:])
}

func h(l, r [32]byte) [32]byte { return crypto.Keccak256Hash(l[:], r[:]) }

func TestRootHashesPairsAndPromotesAnOddNode(t *testing.T) {
	a, b, c := leaf(0), leaf(1), leaf(2)
	if got := Root([][32]byte{a, b}); got != h(a, b) {
		t.Error("two leaves")
	}
	if got := Root([][32]byte{a, b, c}); got != h(h(a, b), c) {
		t.Error("three leaves: the odd node is promoted unchanged")
	}
	if got := Root([][32]byte{a}); got != a {
		t.Error("one leaf")
	}
	if got := Root(nil); got != ([32]byte{}) {
		t.Error("no leaves")
	}
}

func TestMerkleFullBucketAndFold(t *testing.T) {
	leaves := make([][32]byte, 256)
	for i := range leaves {
		leaves[i] = leaf(i)
	}
	root := Root(leaves)
	for i := range leaves {
		p := Path(leaves, i)
		if len(p) != 8 || !Verify(leaves[i], uint64(i), p, root) {
			t.Fatalf("leaf %d: path of %d does not verify", i, len(p))
		}
		if Verify(leaf(1000), uint64(i), p, root) || Verify(leaves[i], uint64(i^1), p, root) {
			t.Fatalf("leaf %d: a wrong leaf or index verifies", i)
		}
	}
	roots := make([][32]byte, 1024)
	for i := range roots {
		roots[i] = leaf(5000 + i)
	}
	roots[3] = root
	fold := Fold(roots)
	if fold != Root(roots) {
		t.Error("fold is the root of the bucket roots")
	}
	foldPath := Path(roots, 3)
	if len(foldPath) != 10 || !Verify(root, 3, foldPath, fold) {
		t.Fatal("bucket root under the fold")
	}
	id := 3*256 + 17
	whole := append(Path(leaves, 17), foldPath...)
	if !Verify(leaves[17], uint64(id%(256*1024)), whole, fold) {
		t.Fatal("leaf under the fold, index id mod bucket x fold")
	}
	if n := len(ProofBytes(leaves[17], Path(leaves, 17), nil)); n != 32+8*32 {
		t.Errorf("bucket proof of %d bytes", n)
	}
	b := ProofBytes(leaves[17], Path(leaves, 17), foldPath)
	if len(b) != 32+18*32 || [32]byte(b[:32]) != leaves[17] || [32]byte(b[len(b)-32:]) != foldPath[9] {
		t.Errorf("fold proof of %d bytes", len(b))
	}
}

func TestVerifyRefusesAnIndexBeyondThePath(t *testing.T) {
	leaves := [][32]byte{leaf(0), leaf(1)}
	if Verify(leaves[0], 2, Path(leaves, 0), Root(leaves)) {
		t.Error("index 2 with one sibling")
	}
	if Path(leaves, 2) != nil || Path(leaves, -1) != nil {
		t.Error("path of an index out of range")
	}
	if Path([][32]byte{leaf(0), leaf(1), leaf(2)}, 2) != nil {
		t.Error("a promoted leaf has no path")
	}
}
