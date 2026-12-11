//! module: Merkle
//! requires: Eip712 Err Keccak
    /** Merkle trees of keccak(left ‖ right) over 32-byte leaves (Decision 13). */
    static final class Merkle {
        private Merkle() {
        }

        /** The root; an odd last node is promoted to the next level unchanged. */
        static byte[] root(List<byte[]> leaves) {
            if (leaves == null || leaves.isEmpty()) {
                throw Err.err("proof", "no leaves");
            }
            byte[][] level = new byte[leaves.size()][];
            for (int i = 0; i < level.length; i++) {
                level[i] = Eip712.b32(leaves.get(i), "leaf");
            }
            while (level.length > 1) {
                byte[][] up = new byte[(level.length + 1) / 2][];
                for (int i = 0; i < up.length; i++) {
                    up[i] = 2 * i + 1 < level.length ? Keccak.hash(level[2 * i], level[2 * i + 1]) : level[2 * i];
                }
                level = up;
            }
            return level[0];
        }

        /**
         * True when leaf at index, hashed up with the siblings (bottom first), gives root. Full trees
         * only: every level must have a sibling, so a leaf that root promoted unchanged (an odd last
         * node) has no path here and never verifies.
         */
        static boolean verify(byte[] leaf, int index, byte[][] siblings, byte[] root) {
            if (leaf == null || leaf.length != 32 || root == null || root.length != 32 || siblings == null
                    || siblings.length > 30 || index < 0 || index >= (1 << siblings.length)) {
                return false;
            }
            byte[] node = leaf;
            for (int d = 0; d < siblings.length; d++) {
                byte[] s = siblings[d];
                if (s == null || s.length != 32) {
                    return false;
                }
                node = ((index >> d) & 1) == 0 ? Keccak.hash(node, s) : Keccak.hash(s, node);
            }
            return Arrays.equals(node, root);
        }
    }
