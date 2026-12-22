import java.math.BigDecimal;

/** The reward pots and Payout parts of Exchange (plan Task 11; spec §5.7.4, M10, I28). */
final class PotsTest {

    static final long T = 1_700_000_000_000L;

    static byte[] w(int i) {
        return Keys.key(7, i);
    }

    /** `wallet:ppb` entries sorted by key. */
    static String payload(long[] ppb, int first) {
        java.util.TreeMap<String, String> m = new java.util.TreeMap<>();
        byte[][] ks = new byte[ppb.length][];
        for (int i = 0; i < ppb.length; i++) {
            ks[i] = w(first + i);
        }
        java.util.Arrays.sort(ks, (a, b) -> CsUsdcExchange.Recs.cmp(a, 0, b, 32));
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < ks.length; i++) {
            b.append(i == 0 ? "" : ",").append(CsUsdcExchange.Enc.encode(ks[i])).append(':').append(ppb[i]);
        }
        return b.toString();
    }

    static void testCreditFloor6AndRoundingToNextPot() {
        CsUsdcExchange.Pots p = new CsUsdcExchange.Pots();
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        p.add(0, 1_000_000L);                               // 1 CS
        Check.eq("applied", p.payout(T, 1, 0, 0, payload(new long[] {333_333_333L, 333_333_333L}, 0), c));
        Check.eq(666_666L, c.sum());
        Check.eq("0|1.000000|0.666666|1|0", p.text(0));
        Check.eq("applied", p.payout(T, 1, 0, 1, payload(new long[] {333_333_334L}, 10), c));
        Check.eq(999_999L, c.sum());
        Check.eq("0|1.000000|0.999999|2|1", p.text(0));    // 10^9 reached, nothing pending: closed
        Check.eq("1|0.000001|0.000000|0|0", p.text(1));    // the rounding joins the current pot
        Check.eq(1L, p.held());
        Check.throwsPrefix("done", () -> p.payout(T, 1, 0, 2, payload(new long[] {1}, 20), c));
        Check.eq("stale", p.done(0, 0));
    }

    static void testSumOfPartsAtMost1e9AndCanonical() {
        CsUsdcExchange.Pots p = new CsUsdcExchange.Pots();
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        p.add(0, 1_000L);
        p.payout(T, 1, 0, 0, payload(new long[] {600_000_000L}, 0), c);
        Check.throwsPrefix("cap", () -> p.payout(T, 1, 0, 1, payload(new long[] {400_000_001L}, 5), c));
        Check.throwsPrefix("done", () -> p.payout(T, 1, 0, 0, payload(new long[] {600_000_000L}, 0), c));
        Check.throwsPrefix("time", () -> p.payout(T, 1, 1, 0, payload(new long[] {1}, 0), c));
        Check.throwsPrefix("limit", () -> p.payout(T, 1, 0, 64, payload(new long[] {1}, 0), c));
        String two = payload(new long[] {1, 1}, 30);
        String[] e = two.split(",");
        Check.throwsPrefix("mismatch", () -> p.payout(T, 1, 0, 2, e[1] + "," + e[0], c));      // not sorted
        Check.throwsPrefix("mismatch", () -> p.payout(T, 1, 0, 2, e[0] + "," + e[0], c));      // duplicate
        Check.throwsPrefix("mismatch", () -> p.payout(T, 1, 0, 2, e[0].replace(":1", ":01"), c));
        Check.throwsPrefix("mismatch", () -> p.payout(T, 1, 0, 2, e[0].replace(":1", ":0"), c));
        Check.throwsPrefix("mismatch", () -> p.payout(T, 1, 0, 2, "", c));
        long[] many = new long[65];
        java.util.Arrays.fill(many, 1L);
        Check.throwsPrefix("limit", () -> p.payout(T, 1, 0, 3, payload(many, 100), c));
        Check.eq("applied", p.payout(T, 1, 0, 3, payload(java.util.Arrays.copyOf(many, 64), 100), c));
    }

    /** A full claim table: entries stay pending in their part, retried by the same part later; never redistributed. */
    static void testPendingRetriedAndBounded() {
        CsUsdcExchange.Pots p = new CsUsdcExchange.Pots();
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        for (int i = 0; i < CsUsdcExchange.CsClaims.MAX; i++) {
            c.credit(Keys.key(8, i), BigDecimal.valueOf(2_000L, 6), T, true);
        }
        p.add(0, 1_000_000_000L);
        Check.eq("pending", p.payout(T, 1, 0, 0, payload(new long[] {500_000_000L, 1_000_000L}, 0), c));
        Check.eq(2, p.pending());
        Check.eq("pending", p.payout(T, 1, 0, 0, "", c));             // retry: still no slot
        Check.eq("0|1000.000000|0.000000|1|0", p.text(0));
        Check.eq("pending", p.done(0, 0));
        c.take(Keys.key(8, 0), T);
        c.take(Keys.key(8, 1), T);
        Check.eq("applied", p.payout(T, 1, 0, 0, "", c));             // both entries paid now
        Check.eq(501_000_000L, p.ep.get(0L)[1]);
        Check.eq(0, p.pending());
        // the pending bound: 256 entries in all, checked before any change
        for (int k = 1; k <= 4; k++) {
            long[] many = new long[64];
            java.util.Arrays.fill(many, 1_000_000L);                // 1 CS each: never a claim below 0.001
            if (k < 4) {
                Check.eq("pending", p.payout(T, 1, 0, k, payload(many, 1000 + 64 * k), c));
            } else {
                Check.eq(192, p.pending());
                Check.eq("pending", p.payout(T, 1, 0, k, payload(many, 1000 + 64 * k), c));
                Check.eq(256, p.pending());
                Check.throwsPrefix("limit", () -> p.payout(T, 1, 0, 5, payload(new long[] {1_000_000L}, 9000), c));
            }
        }
    }

    /** Four open epochs: at the roll to e every epoch below e - 3 closes; its rest (pending included) joins pot e. */
    static void testRollClosesAfterFourEpochs() {
        CsUsdcExchange.Pots p = new CsUsdcExchange.Pots();
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        p.add(0, 100L);
        p.add(1, 200L);
        p.payout(T, 2, 1, 0, payload(new long[] {500_000_000L}, 0), c);
        p.roll(3);
        Check.eq(2, p.ep.size());
        Check.eq(0L, p.closedBelow);
        p.roll(4);                                                  // epoch 0 never started: its pot joins pot 4
        Check.eq("4|0.000100|0.000000|0|0", p.text(4));
        Check.eq("0|0.000000|0.000000|0|1", p.text(0));
        Check.throwsPrefix("done", () -> p.payout(T, 4, 0, 0, payload(new long[] {1}, 0), c));
        p.roll(5);                                                  // epoch 1 started: its rest joins pot 5
        Check.eq("5|0.000100|0.000000|0|0", p.text(5));
        Check.eq(300L - 100L, p.held() + 100L - 100L);
        Check.eq(200L, p.held());
        Check.eq(2, p.ep.size());
        Check.isTrue(p.ep.size() <= CsUsdcExchange.Pots.OPEN);
    }
}
