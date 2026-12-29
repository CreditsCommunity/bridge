import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * Custody's withdrawal records (plan Task 22; spec §5.6.2, D24): packed records created from Burn fields in id order,
 * the claim hash recomputed (never stored), the keep rule (256-511 records), compaction into bucket roots and fold
 * roots, the getters' text and the claim hash against the vault's Claim struct.
 */
final class WithdrawalsTest {

    static final long T0 = 1_700_000_000_000L;
    static final int BUCKET = (int) CsUsdcCustody.WITHDRAWAL_BUCKET;
    static final byte[] FROM = Keys.key(1, 1);
    static final byte[] TO = addr(0xb0b);
    static final byte[] ZERO32 = new byte[32];
    static final byte[] ZERO20 = new byte[20];

    static byte[] addr(int v) {
        byte[] a = new byte[20];
        a[18] = (byte) (v >> 8);
        a[19] = (byte) v;
        return a;
    }

    static long add(CsUsdcCustody.Withdrawals w, long id) {
        w.add(id, 0, FROM, TO, 1_000_000L, ZERO32, ZERO20, T0 + id);
        return id;
    }

    static CsUsdcCustody.Withdrawals filled(long n) {
        CsUsdcCustody.Withdrawals w = new CsUsdcCustody.Withdrawals();
        for (long i = 0; i < n; i++) {
            add(w, i);
        }
        return w;
    }

    /** The claim hash of the record add(w, id) writes: Claim(id, 0, BOB, 1 csUSDC). */
    static byte[] leaf(long id) {
        return CsUsdcCustody.Claims.hashClaimUnits(id, 0, CsUsdcCustody.Enc.of(TO), java.math.BigInteger.valueOf(1_000_000L), null, null);
    }

    static void testSequentialIdsAndText() {
        CsUsdcCustody.Withdrawals w = new CsUsdcCustody.Withdrawals();
        Check.eq(0L, w.next());
        for (long i = 0; i < 5; i++) {
            Check.eq(i, add(w, i));
        }
        Check.eq(5L, w.next());
        String h = CsUsdcCustody.Enc.of(leaf(3));
        Check.eq("3|0|" + CsUsdcCustody.Enc.encode(FROM) + "|" + CsUsdcCustody.Enc.of(TO) + "|||1.000000|" + (T0 + 3) + "|" + h,
                w.text(3));
        Check.eq("", w.text(5));
        Check.eq("", w.text(-1));
        Check.eq(5, w.from(0, 10).split("\n").length);
        Check.eq(2, w.from(3, 10).split("\n").length);
        Check.eq("", w.from(5, 10));
        Check.eq(2, w.from(-4, 2).split("\n").length);
        Check.throwsPrefix("state", () -> add(w, 7));              // not the next id
        Check.throwsPrefix("state", () -> add(w, 4));
        Check.eq(5L, w.next());
    }

    static void testKind1RoundTripAndChecks() {
        CsUsdcCustody.Withdrawals w = new CsUsdcCustody.Withdrawals();
        byte[] ct = Keys.key(2, 2);
        byte[] fb = addr(0xfb);
        long big = Long.MAX_VALUE;
        w.add(0, 1, FROM, TO, big, ct, fb, T0);
        byte[] h = CsUsdcCustody.Claims.hashClaimUnits(0, 1, CsUsdcCustody.Enc.of(TO), java.math.BigInteger.valueOf(big), ct,
                CsUsdcCustody.Enc.of(fb));
        Check.eq("0|1|" + CsUsdcCustody.Enc.encode(FROM) + "|" + CsUsdcCustody.Enc.of(TO) + "|" + CsUsdcCustody.Enc.encode(ct)
                + "|" + CsUsdcCustody.Enc.of(fb) + "|9223372036854.775807|" + T0 + "|" + CsUsdcCustody.Enc.of(h), w.text(0));
        // net <= 0 is refused (`amount`), whatever the kind; mismatching kind fields are `mismatch`
        Check.throwsPrefix("amount", () -> w.add(1, 0, FROM, TO, 0, ZERO32, ZERO20, T0));
        Check.throwsPrefix("amount", () -> w.add(1, 0, FROM, TO, -5, ZERO32, ZERO20, T0));
        Check.throwsPrefix("mismatch", () -> w.add(1, 0, FROM, TO, 5, ct, ZERO20, T0));      // kind 0 with creditsTo
        Check.throwsPrefix("mismatch", () -> w.add(1, 0, FROM, TO, 5, ZERO32, fb, T0));      // kind 0 with fallback
        Check.throwsPrefix("mismatch", () -> w.add(1, 1, FROM, TO, 5, ZERO32, fb, T0));      // kind 1 without creditsTo
        Check.throwsPrefix("mismatch", () -> w.add(1, 1, FROM, TO, 5, ct, ZERO20, T0));      // kind 1 without fallback
        Check.throwsPrefix("mismatch", () -> w.add(1, 2, FROM, TO, 5, ZERO32, ZERO20, T0));  // unknown kind
        Check.eq(1L, w.next());
    }

    static void testKeepRuleAndCompaction() {
        CsUsdcCustody.Withdrawals w = filled(2 * BUCKET - 1);
        Check.eq(0L, w.firstKept);
        Check.eq(1L, w.roots.buckets());                          // the root exists when the bucket's last id is created
        Check.isTrue(!w.text(5).isEmpty(), "kept until the KEEP-th record");
        add(w, 2 * BUCKET - 1);                                   // KEEP records: the oldest bucket goes
        Check.eq((long) BUCKET, w.firstKept);
        Check.eq(2L, w.roots.buckets());
        Check.eq(BUCKET, w.recent.size());
        Check.eq("", w.text(5));
        Check.eq("", w.text(BUCKET - 1));
        Check.isTrue(!w.text(BUCKET).isEmpty());
        List<byte[]> leaves = new ArrayList<>();
        for (long i = 0; i < BUCKET; i++) {
            leaves.add(leaf(i));
        }
        Check.eq(CsUsdcCustody.Enc.of(CsUsdcCustody.Merkle.root(leaves)), CsUsdcCustody.Enc.of(w.roots.root(0)));
        // between 256 and 511 records are kept at any time
        for (long i = 2 * BUCKET; i < 5 * BUCKET; i++) {
            add(w, i);
            Check.isTrue(w.recent.size() >= BUCKET && w.recent.size() < 2 * BUCKET, "kept " + w.recent.size());
        }
        Check.eq(4L, w.firstKept / BUCKET);               // 5 buckets created, the oldest 4 compacted
    }

    static void testClaimHashMatchesVaultStruct() {
        byte[] to = addr(0xabc);
        String hex = CsUsdcCustody.Enc.of(to);
        Check.eq(CsUsdcCustody.Enc.of(CsUsdcCustody.Claims.hashClaimUnits(9, 0, hex, java.math.BigInteger.valueOf(12_500_000L), null, null)),
                CsUsdcCustody.Enc.of(CsUsdcCustody.Withdrawals.claimHash(9, 0, hex, new BigDecimal("12.5"), "", "")));
        String ct = CsUsdcCustody.Enc.encode(Keys.key(3, 3));
        Check.eq(CsUsdcCustody.Enc.of(CsUsdcCustody.Claims.hashClaimUnits(9, 1, hex,
                java.math.BigInteger.valueOf(12_500_000L), Keys.key(3, 3), hex)),
                CsUsdcCustody.Enc.of(CsUsdcCustody.Withdrawals.claimHash(9, 1, hex, new BigDecimal("12.5"), ct, hex)));
        // refusals: the kind (`proof`), the amount (`amount`: zero, negative, 7 decimals, huge), kind-0 extras (`address`)
        Check.throwsPrefix("proof", () -> CsUsdcCustody.Withdrawals.claimHash(1, 2, hex, BigDecimal.ONE, "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, BigDecimal.ZERO, "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, new BigDecimal("-1"), "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, new BigDecimal("0.0000001"), "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, new BigDecimal("1E+90"), "", ""));
        Check.throwsPrefix("address", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, BigDecimal.ONE, ct, ""));
        Check.throwsPrefix("address", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, hex, BigDecimal.ONE, "", hex));
        Check.throwsPrefix("address", () -> CsUsdcCustody.Withdrawals.claimHash(1, 1, hex, BigDecimal.ONE, "", hex));
        Check.throwsPrefix("address", () -> CsUsdcCustody.Withdrawals.claimHash(1, 0, "0x12", BigDecimal.ONE, "", ""));
    }

    static void testDerivedSizes() {
        Check.eq(2 * BUCKET, CsUsdcCustody.Withdrawals.KEEP);
        Check.eq(BUCKET, CsUsdcCustody.Withdrawals.BUCKET);
        Check.eq(1024, CsUsdcCustody.Withdrawals.ROOT_FOLD);
        Check.eq(256, CsUsdcCustody.Withdrawals.MAX_FOLDS);
        Check.eq(100, CsUsdcCustody.Withdrawals.MAX_LIST);
    }

    static void testFromCapsAtHundred() {
        CsUsdcCustody.Withdrawals w = filled(150);
        Check.eq(100, w.from(0, 1000).split("\n").length);
        Check.eq(50, w.from(100, 1000).split("\n").length);
    }
}
