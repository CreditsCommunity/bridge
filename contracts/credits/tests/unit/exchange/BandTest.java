/** The held band and the accumulator (plan Task 9; spec §5.7.3, revisions 9.6-9.8). */
final class BandTest {

    static final byte[] A = Keys.key(6, 1);
    static final byte[] B = Keys.key(6, 2);
    static final long D = 20_455L;

    static void testOpensAtConservativePrice() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.open(D, 50_000L);
        Check.eq(D, b.day);
        Check.eq(50_000L, b.ref);
        Check.eq(47_500L, b.floorCeil()[0]);       // ceil6(ref × 0.95)
        Check.eq(60_000L, b.floorCeil()[1]);       // floor6(ref × 1.2)
        b.open(D, 33_333L);
        Check.eq(31_667L, b.floor);                // 31,666.35 up
        Check.eq(39_999L, b.ceil);                 // 39,999.6 down
        b.open(D, 1L);
        Check.eq(1L, b.floor);
        Check.eq(2L, b.ceil);                      // at least ref + 1 tick
        b.open(D, 0L);
        Check.eq(1L, b.ref);                       // never below one tick
    }

    /** Fills of 10, 100, 1,000 and 10,000 csUSDC count at every threshold they reach; taker = maker never counts. */
    static void testFourThresholdsTakerNeMaker() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.addFill(D, A, B, 200_000_000L, 9_999_999L);         // below 10: nothing
        b.addFill(D, A, B, 200_000_000L, 10_000_000L);        // 10
        b.addFill(D, A, B, 2_000_000_000L, 100_000_000L);     // 10, 100
        b.addFill(D, A, B, 20_000_000_000L, 1_000_000_000L);  // 10, 100, 1,000
        b.addFill(D, A, B, 200_000_000_000L, 10_000_000_000L); // all four
        b.addFill(D, A, A, 200_000_000_000L, 10_000_000_000L); // self: none
        Check.eq(D + "|222200.000000|11110.000000|4|" + D + "|222000.000000|11100.000000|3|" + D
                + "|220000.000000|11000.000000|2|" + D + "|200000.000000|10000.000000|1|" + D, b.dayText(D, D));
        Check.eq(D - 1 + NONE, b.dayText(D - 1, D));          // in range, no fill, nothing qualified before
        Check.eq("", b.dayText(D - 3, D));
        Check.eq("", b.dayText(D + 1, D));
    }

    /** The last qualifying day is kept per threshold, also after its day left the three days kept. */
    static void testLastQualifyingDayPerThreshold() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.addFill(D, A, B, 1, 10_000_000_000L);
        b.addFill(D + 2, A, B, 1, 100_000_000L);
        b.addFill(D + 5, A, B, 1, 5_000_000L);
        Check.eq(D + 5 + "|0.000000|0.000000|0|" + (D + 2) + "|0.000000|0.000000|0|" + (D + 2)
                + "|0.000000|0.000000|0|" + D + "|0.000000|0.000000|0|" + D, b.dayText(D + 5, D + 5));
    }

    /** Today, yesterday and the day before are kept (spec 9.8, review L-a); a fourth day back is gone. */
    static void testThreeDaysKept() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        for (int k = 0; k < 4; k++) {
            b.addFill(D + k, A, B, 1_000_000L, 10_000_000L * (k + 1));
        }
        Check.eq("", b.dayText(D, D + 3));
        Check.isTrue(b.dayText(D + 1, D + 3).startsWith(D + 1 + "|1.000000|20.000000|1|"), b.dayText(D + 1, D + 3));
        Check.isTrue(b.dayText(D + 3, D + 3).startsWith(D + 3 + "|1.000000|40.000000|1|"), b.dayText(D + 3, D + 3));
        // a gap: the days in between carry D + 3, which is out of range
        b.addFill(D + 10, A, B, 1_000_000L, 10_000_000L);
        Check.eq("", b.dayText(D + 3, D + 10));
        Check.isTrue(b.dayText(D + 9, D + 10).startsWith(D + 9 + "|0.000000|0.000000|0|" + (D + 3)), b.dayText(D + 9, D + 10));
        Check.isTrue(b.dayText(D + 10, D + 10).startsWith(D + 10 + "|1.000000|10.000000|1|" + (D + 10)),
                b.dayText(D + 10, D + 10));
    }

    static final String NONE = "|0.000000|0.000000|0|-1|0.000000|0.000000|0|-1|0.000000|0.000000|0|-1|0.000000|0.000000|0|-1";

    /** Fix round 1: lastQualifying is a pure on-chain input; a fill today never changes yesterday's answer. */
    static void testLaterFillDoesNotChangeEarlierDays() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.addFill(D, A, B, 1, 10_000_000L);                   // day D qualifies at 10
        b.addFill(D + 1, A, B, 1, 1_000_000L);                // D + 1: a fill below every threshold
        String before2 = b.dayText(D, D + 2);
        String before1 = b.dayText(D + 1, D + 2);
        b.addFill(D + 2, A, B, 1, 10_000_000_000L);           // today qualifies at every threshold
        Check.eq(before2, b.dayText(D, D + 2));
        Check.eq(before1, b.dayText(D + 1, D + 2));
        Check.eq(D + 1 + "|0.000000|0.000000|0|" + D + "|0.000000|0.000000|0|-1|0.000000|0.000000|0|-1"
                + "|0.000000|0.000000|0|-1", before1);
        Check.isTrue(b.dayText(D + 2, D + 2).endsWith("|" + (D + 2)), b.dayText(D + 2, D + 2));
    }

    /** An idle day (no fill, not even a written slot) answers zero sums and the carried value. */
    static void testIdleDayCarries() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.addFill(D, A, B, 2, 100_000_000L);
        String idle = D + 2 + "|0.000000|0.000000|0|" + D + "|0.000000|0.000000|0|" + D
                + "|0.000000|0.000000|0|-1|0.000000|0.000000|0|-1";
        Check.eq(idle, b.dayText(D + 2, D + 2));              // not yet rolled to: answered from the newest slot
        Check.eq(idle.replaceFirst("^" + (D + 2), Long.toString(D + 1)), b.dayText(D + 1, D + 2));
        b.addFill(D + 3, A, B, 1, 1L);                        // rolls: D + 2 is now a written slot
        Check.eq(idle, b.dayText(D + 2, D + 3));
        Check.eq("", b.dayText(D + 5, D + 3));
    }

    static void testDisplayValues() {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.open(D, 50_000L);
        b.addFill(D - 2, A, B, 2_000_000L, 100_000L);         // 0.05
        b.addFill(D - 1, A, A, 2_000_000L, 140_000L);         // 0.07, self: display counts it
        b.addFill(D, A, B, 1_000_000L, 90_000L);              // today: not in vwap7
        Check.eq(90_000L, b.lastPrice);
        Check.eq(60_000L, b.vwap7(D));
        Check.eq("0.050000|0.047500|0.060000|" + D + "|0.090000|0.060000", b.text(D));
    }
}
