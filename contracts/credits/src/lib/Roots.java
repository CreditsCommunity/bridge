//! module: Roots
//! requires: Enc Err Merkle
    /**
     * Source roots of records with sequential ids (plan Decision 8, S6; spec §5.6.2, D24). Leaves are
     * added in id order from 0; when a bucket's last id is added, its `bucket` leaves become one bucket
     * root (always full: depth log2(bucket), no promoted leaf), and every `fold` bucket roots become one
     * fold root; at most `maxFolds` folds (`limit`, before any change). Roots holds only the leaves of
     * the open bucket, the bucket roots of the open fold and the fold roots: which records a contract
     * keeps in full is its own keep rule (Custody: 256-511 withdrawals; Token: the open credits).
     * Proof of id: its leaf, then log2(bucket) siblings up to the bucket root (index id mod bucket)
     * while its fold is open, or log2(bucket) + log2(fold) siblings up to the fold root (index id mod
     * bucket x fold) once folded.
     */
    static final class Roots implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        final int bucket;
        final int fold;
        final int maxFolds;
        /** Leaves added so far: the next id. */
        long next;
        byte[] open = new byte[0];
        byte[] roots = new byte[0];
        byte[] folds = new byte[0];

        /** bucket and fold are powers of two of at least 2 (`state` otherwise). */
        Roots(int bucket, int fold, int maxFolds) {
            if (Integer.bitCount(bucket) != 1 || bucket < 2 || Integer.bitCount(fold) != 1 || fold < 2) {
                throw Err.err("state", "bucket");
            }
            this.bucket = bucket;
            this.fold = fold;
            this.maxFolds = maxFolds;
        }

        /** The ids that can ever be added. */
        long max() {
            return (long) maxFolds * fold * bucket;
        }

        /** Adds the 32-byte leaf of id, which must be next (`state`); `limit` beyond max(), before any change. */
        void add(long id, byte[] leaf) {
            if (id != next || leaf.length != 32) {
                throw Err.err("state", "leaf");
            }
            if (next >= max()) {
                throw Err.err("limit", "roots");
            }
            open = cat(open, leaf);
            next++;
            if (open.length == 32 * bucket) {
                roots = cat(roots, top(open));
                open = new byte[0];
                if (roots.length == 32 * fold) {
                    folds = cat(folds, top(roots));
                    roots = new byte[0];
                }
            }
        }

        private static byte[] cat(byte[] a, byte[] b) {
            byte[] x = java.util.Arrays.copyOf(a, a.length + b.length);
            System.arraycopy(b, 0, x, a.length, b.length);
            return x;
        }

        private static byte[] top(byte[] packed) {
            java.util.List<byte[]> l = new java.util.ArrayList<>();
            for (int i = 0; i < packed.length; i += 32) {
                l.add(java.util.Arrays.copyOfRange(packed, i, i + 32));
            }
            return Merkle.root(l);
        }

        /** Complete buckets (folded or not). */
        long buckets() {
            return next / bucket;
        }

        int folds() {
            return folds.length / 32;
        }

        /** The root of complete bucket b while its fold is open, else null. */
        byte[] root(long b) {
            long i = b - (long) folds() * fold;
            return i < 0 || b >= buckets() ? null : java.util.Arrays.copyOfRange(roots, 32 * (int) i, 32 * (int) i + 32);
        }

        /** The root of fold f, else null. */
        byte[] fold(long f) {
            return f < 0 || f >= folds() ? null : java.util.Arrays.copyOfRange(folds, 32 * (int) f, 32 * (int) f + 32);
        }

        /**
         * The leaf of id (in a complete bucket, `proof` otherwise) that path proves: 0x + hex of
         * leaf(32) ‖ the siblings, bottom first, exactly as many as the bucket's case needs; anything that
         * does not verify throws `proof`.
         */
        byte[] proven(long id, String path) {
            long b = id / bucket;
            if (id < 0 || b >= buckets()) {
                throw Err.err("proof", "not in a root");
            }
            boolean folded = b < (long) folds() * fold;
            int depth = Integer.numberOfTrailingZeros(bucket) + (folded ? Integer.numberOfTrailingZeros(fold) : 0);
            byte[] p = Enc.bytes(path, 32 * (1 + depth), "proof");
            byte[][] sib = new byte[depth][];
            for (int d = 0; d < depth; d++) {
                sib[d] = java.util.Arrays.copyOfRange(p, 32 * (1 + d), 32 * (2 + d));
            }
            byte[] leaf = java.util.Arrays.copyOf(p, 32);
            byte[] t = folded ? fold(b / fold) : root(b);
            long index = folded ? id % ((long) bucket * fold) : id % bucket;
            if (!Merkle.verify(leaf, (int) index, sib, t)) {
                throw Err.err("proof", "path");
            }
            return leaf;
        }
    }
