import java.util.ArrayList;
import java.util.List;

/** The rules of proveFalseSignature (plan Task 23; spec §5.6.4): when a signed claim hash is false. */
final class ProofTest {

    static final int BUCKET = CsUsdcCustody.Withdrawals.BUCKET;
    static final long T0 = WithdrawalsTest.T0;

    static byte[][] path(List<byte[]> leaves, int index) {
        List<byte[]> sib = new ArrayList<>();
        List<byte[]> level = leaves;
        int idx = index;
        while (level.size() > 1) {
            sib.add(level.get(idx ^ 1));
            List<byte[]> up = new ArrayList<>();
            for (int i = 0; i < level.size(); i += 2) {
                up.add(CsUsdcCustody.Enc.hash(level.get(i), level.get(i + 1)));
            }
            level = up;
            idx >>= 1;
        }
        return sib.toArray(new byte[0][]);
    }

    static String pathHex(byte[] leaf, byte[][] sib) {
        byte[] all = leaf;
        for (byte[] s : sib) {
            byte[] c = java.util.Arrays.copyOf(all, all.length + 32);
            System.arraycopy(s, 0, c, all.length, 32);
            all = c;
        }
        return CsUsdcCustody.Enc.of(all);
    }

    static byte[] other(long id) {
        return CsUsdcCustody.Enc.hash(new byte[] {9, (byte) id});
    }

    static void testDepth() {
        Check.eq(200_000L, CsUsdcCustody.Proof.depthMs(10));
        Check.eq(200_000L, CsUsdcCustody.Proof.depthMs(1));           // at least 100 blocks
        Check.eq(240_000L, CsUsdcCustody.Proof.depthMs(12));
        Check.eq(200_000_000L, CsUsdcCustody.Proof.depthMs(10_000));
    }

    static void testMarginAndUnsignedIds() {
        CsUsdcCustody.Withdrawals w = WithdrawalsTest.filled(5);
        long now = T0 + 10_000_000L;
        Check.isTrue(!CsUsdcCustody.Proof.isFalse(5, other(5), w, now, 200_000, ""), "next, inside the margin");
        Check.isTrue(!CsUsdcCustody.Proof.isFalse(68, other(68), w, now, 200_000, ""), "next + 63");
        Check.isTrue(CsUsdcCustody.Proof.isFalse(69, other(69), w, now, 200_000, ""), "next + 64");
        Check.isTrue(CsUsdcCustody.Proof.isFalse(-1L, other(1), w, now, 200_000, ""), "uint64 above the margin");
    }

    static void testKeptRecordNeedsAgeAndDifferentHash() {
        CsUsdcCustody.Withdrawals w = WithdrawalsTest.filled(5);            // record i created at T0 + i
        byte[] real = WithdrawalsTest.leaf(2);
        long created = T0 + 2;
        Check.isTrue(!CsUsdcCustody.Proof.isFalse(2, real, w, created + 10_000_000L, 200_000, ""), "the true hash is never false");
        Check.isTrue(!CsUsdcCustody.Proof.isFalse(2, other(2), w, created + 199_999, 200_000, ""), "younger than proofDepth");
        Check.isTrue(CsUsdcCustody.Proof.isFalse(2, other(2), w, created + 200_000, 200_000, ""), "exactly proofDepth");
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.isFalse(2, other(2), w, created + 300_000, 200_000, "0x00"));
    }

    static void testCompactedRecordProvedByPath() {
        CsUsdcCustody.Withdrawals w = WithdrawalsTest.filled(2 * BUCKET);
        long now = T0 + 10_000_000L;
        List<byte[]> leaves = new ArrayList<>();
        for (long i = 0; i < BUCKET; i++) {
            leaves.add(WithdrawalsTest.leaf(i));
        }
        int id = 5;
        byte[][] sib = path(leaves, id);
        String good = pathHex(WithdrawalsTest.leaf(id), sib);
        // the signed hash is another leaf: false; the signed hash is the true leaf: not false
        Check.isTrue(CsUsdcCustody.Proof.isFalse(id, other(id), w, now, 200_000, good));
        Check.isTrue(!CsUsdcCustody.Proof.isFalse(id, WithdrawalsTest.leaf(id), w, now, 200_000, good));
        // no path, a path for another leaf or index, a short path: `proof`
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.isFalse(id, other(id), w, now, 200_000, ""));
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.isFalse(id + 1, other(id), w, now, 200_000, good));
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.isFalse(id, other(id), w, now, 200_000,
                good.substring(0, good.length() - 64)));
    }

    static void testSignerRefusals() {
        byte[] d = other(1);
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.signer(d, "0x00"));
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.signer(d, "0x" + "00".repeat(65)));
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Proof.signer(d, "zz"));
    }
}
