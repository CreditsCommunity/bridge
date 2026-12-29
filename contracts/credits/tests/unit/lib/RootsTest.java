import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * Roots (plan Task 22, S6; spec §5.6.2, D24; from the legacy fold tests): leaves added in id order, a bucket root
 * computed when the bucket's last id is added, a fold root when its last bucket root exists, the proof paths. Every
 * test takes the bucket size as a parameter, so they hold under the WITHDRAWAL_BUCKET variant (4) as under 256.
 */
final class RootsTest {

    static byte[] leaf(long id) {
        return CsUsdcLib.Enc.hash(new byte[] {(byte) (id >> 8), (byte) id, 7});
    }

    static CsUsdcLib.Roots filled(int bucket, int fold, int maxFolds, long n) {
        CsUsdcLib.Roots r = new CsUsdcLib.Roots(bucket, fold, maxFolds);
        for (long i = 0; i < n; i++) {
            r.add(i, leaf(i));
        }
        return r;
    }

    static List<byte[]> leaves(long from, int n) {
        List<byte[]> l = new ArrayList<>();
        for (long i = from; i < from + n; i++) {
            l.add(leaf(i));
        }
        return l;
    }

    /** The siblings of the leaf at index in a full tree of leaves, bottom first. */
    static byte[][] path(List<byte[]> leaves, int index) {
        List<byte[]> sib = new ArrayList<>();
        List<byte[]> level = leaves;
        int idx = index;
        while (level.size() > 1) {
            sib.add(level.get(idx ^ 1));
            List<byte[]> up = new ArrayList<>();
            for (int i = 0; i < level.size(); i += 2) {
                up.add(CsUsdcLib.Enc.hash(level.get(i), level.get(i + 1)));
            }
            level = up;
            idx >>= 1;
        }
        return sib.toArray(new byte[0][]);
    }

    static String pathHex(byte[] leaf, byte[][] sib) {
        byte[] all = leaf;
        for (byte[] s : sib) {
            all = CsUsdcLib.Enc.concat(all, s);
        }
        return CsUsdcLib.Enc.of(all);
    }

    static void testAddInOrderOnly() {
        CsUsdcLib.Roots r = new CsUsdcLib.Roots(4, 4, 2);
        r.add(0, leaf(0));
        Check.throwsPrefix("state", () -> r.add(2, leaf(2)));      // not the next id
        Check.throwsPrefix("state", () -> r.add(0, leaf(0)));      // a repeat
        Check.throwsPrefix("state", () -> r.add(1, new byte[31])); // not a 32-byte leaf
        Check.eq(1L, r.next);
        Check.throwsPrefix("state", () -> new CsUsdcLib.Roots(3, 4, 2));   // not a power of two
        Check.throwsPrefix("state", () -> new CsUsdcLib.Roots(4, 1, 2));
    }

    static void testBucketRootWhenItsLastIdIsAdded() {
        for (int bucket : new int[] {4, 8, 256}) {
            CsUsdcLib.Roots r = filled(bucket, 4, 8, bucket - 1);
            Check.isTrue(r.root(0) == null, "bucket " + bucket + " incomplete");
            r.add(bucket - 1, leaf(bucket - 1));
            Check.eq(CsUsdcLib.Enc.of(CsUsdcLib.Merkle.root(leaves(0, bucket))), CsUsdcLib.Enc.of(r.root(0)));
            Check.eq(1L, r.buckets());
            Check.isTrue(r.root(1) == null, "only one bucket");
            Check.isTrue(r.root(-1) == null, "negative bucket");
            Check.eq(0, r.open.length);                   // only the open bucket's leaves are kept
        }
    }

    static void testFoldRootAfterItsLastBucketAndBucketRootsDrop() {
        CsUsdcLib.Roots r = filled(4, 4, 8, 4 * 4 - 4);
        Check.eq(3L, r.buckets());
        Check.isTrue(r.fold(0) == null, "fold open");
        for (long i = 12; i < 16; i++) {
            r.add(i, leaf(i));
        }
        Check.eq(1, r.folds());
        List<byte[]> bucketRoots = new ArrayList<>();
        for (int b = 0; b < 4; b++) {
            bucketRoots.add(CsUsdcLib.Merkle.root(leaves(4 * b, 4)));
        }
        Check.eq(CsUsdcLib.Enc.of(CsUsdcLib.Merkle.root(bucketRoots)), CsUsdcLib.Enc.of(r.fold(0)));
        Check.isTrue(r.root(0) == null, "a folded bucket has no bucket root any more");
        Check.isTrue(r.root(3) == null);
        Check.eq(0, r.roots.length);
        Check.isTrue(r.fold(1) == null && r.fold(-1) == null);
        for (long i = 16; i < 20; i++) {
            r.add(i, leaf(i));
        }
        Check.eq(CsUsdcLib.Enc.of(CsUsdcLib.Merkle.root(leaves(16, 4))), CsUsdcLib.Enc.of(r.root(4)));   // the next fold's first
    }

    static void testLimitBeforeAnyChange() {
        CsUsdcLib.Roots r = filled(2, 2, 2, 8);
        Check.eq(8L, r.max());
        Check.eq(2, r.folds());
        Check.throwsPrefix("limit", () -> r.add(8, leaf(8)));
        Check.eq(8L, r.next);
        Check.eq(2, r.folds());
        Check.eq(256L * 1024 * 256, new CsUsdcLib.Roots(256, 1024, 256).max());   // ≈ 67 M withdrawals
    }

    static void testProofInOpenFoldAndFolded() {
        for (int bucket : new int[] {4, 8}) {
            int fold = 4;
            CsUsdcLib.Roots r = filled(bucket, fold, 8, (long) bucket * fold + 2L * bucket);   // fold 0 folded, 2 buckets of fold 1
            // folded: id in bucket 2 of fold 0
            int id = bucket * 2 + 1;
            List<byte[]> all = new ArrayList<>();
            for (int b = 0; b < fold; b++) {
                all.addAll(leaves((long) b * bucket, bucket));
            }
            List<byte[]> roots = new ArrayList<>();
            for (int b = 0; b < fold; b++) {
                roots.add(CsUsdcLib.Merkle.root(leaves((long) b * bucket, bucket)));
            }
            byte[][] sib = concat(path(leaves(2L * bucket, bucket), 1), path(roots, 2));
            Check.eq(Integer.numberOfTrailingZeros(bucket) + 2, sib.length);
            Check.eq(CsUsdcLib.Enc.of(leaf(id)), CsUsdcLib.Enc.of(r.proven(id, pathHex(leaf(id), sib))));
            // open fold: id in bucket 5 (bucket 1 of fold 1), the path stops at the bucket root
            long id2 = 5L * bucket + 3;
            byte[][] sib2 = path(leaves(5L * bucket, bucket), 3);
            Check.eq(Integer.numberOfTrailingZeros(bucket), sib2.length);
            Check.eq(CsUsdcLib.Enc.of(leaf(id2)), CsUsdcLib.Enc.of(r.proven(id2, pathHex(leaf(id2), sib2))));
        }
    }

    static byte[][] concat(byte[][] a, byte[][] b) {
        byte[][] c = Arrays.copyOf(a, a.length + b.length);
        System.arraycopy(b, 0, c, a.length, b.length);
        return c;
    }

    static void testProofRefusals() {
        CsUsdcLib.Roots r = filled(4, 4, 8, 16 + 8 + 2);        // fold 0 done, 2 buckets of fold 1, 2 open leaves
        byte[][] sib = path(leaves(20, 4), 1);
        String good = pathHex(leaf(21), sib);
        Check.eq(CsUsdcLib.Enc.of(leaf(21)), CsUsdcLib.Enc.of(r.proven(21, good)));
        // a wrong leaf, a wrong sibling, a wrong id (index), a path of the other depth, a malformed path, an id in no root
        Check.throwsPrefix("proof", () -> r.proven(21, pathHex(leaf(22), sib)));
        byte[][] bad = sib.clone();
        bad[0] = leaf(99);
        Check.throwsPrefix("proof", () -> r.proven(21, pathHex(leaf(21), bad)));
        Check.throwsPrefix("proof", () -> r.proven(20, good));
        Check.throwsPrefix("proof", () -> r.proven(21, pathHex(leaf(21), new byte[][] {sib[0], sib[1], sib[1]})));
        Check.throwsPrefix("proof", () -> r.proven(21, good.substring(0, good.length() - 2)));
        Check.throwsPrefix("proof", () -> r.proven(21, "0xzz"));
        Check.throwsPrefix("proof", () -> r.proven(24, good));            // bucket 6 is not complete
        Check.throwsPrefix("proof", () -> r.proven(26, good));
        Check.throwsPrefix("proof", () -> r.proven(-1, good));
    }
}
