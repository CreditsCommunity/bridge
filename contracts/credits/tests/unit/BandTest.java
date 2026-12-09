import java.math.BigDecimal;

/** The daily price band (§5.9, D11, D17; Task 13): opening, reference from qualifying fills, anti-freeze. */
final class BandTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 20_000L;
    static final BigDecimal FEE = new BigDecimal("0.001");
    static final String CAROL = Keys.wallet(21, 0), ALICE = Keys.wallet(21, 1), BOB = Keys.wallet(21, 2),
            GRACE = Keys.wallet(21, 3);

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    private static String s(BigDecimal v) {
        return v.toPlainString();
    }

    private static CsUsdcBridge.Params params() {
        return CsUsdcBridge.Params.initial();
    }

    private static CsUsdcBridge.Band opened(String price) {
        CsUsdcBridge.Band b = new CsUsdcBridge.Band();
        b.roll(DAY, params(), d(price));
        return b;
    }

    /** A fill of cs CS at price (usdc = cs × price) by taker from maker. */
    static CsUsdcBridge.Fill fill(String maker, String taker, String price, String cs) {
        CsUsdcBridge.Fill f = new CsUsdcBridge.Fill();
        f.orderId = 1L;
        f.maker = maker;
        f.taker = taker;
        f.price = d(price);
        f.cs = d(cs);
        f.usdc = d(price).multiply(d(cs)).setScale(6, java.math.RoundingMode.CEILING);
        f.fee = f.usdc.multiply(FEE).setScale(6, java.math.RoundingMode.CEILING);
        f.self = maker.equals(taker);
        return f;
    }

    private static void record(CsUsdcBridge.Band b, CsUsdcBridge.Fill f, long day) {
        b.record(f, f.taker, day, params().bandMinTrade);
    }

    /** Opening (§5.9, §16.1): ref = the conservative price 0.02 → floor 0.019000, ceil 0.024000. */
    static void testOpeningAtConservative() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = new CsUsdcBridge.Band();
        Check.eq("0.000000", s(b.refPrice));
        Check.throwsPrefix("state", () -> b.check(d("0.02"), p));        // ref 0: no order
        b.roll(DAY, p, null);                                          // no conservative price yet
        Check.eq("0.000000", s(b.refPrice));
        Check.eq(-1L, b.refDay);
        b.roll(DAY, p, d("0.02"));
        Check.eq("0.020000", s(b.refPrice));
        Check.eq(DAY, b.refDay);
        Check.eq(0, b.idleDays);
        Check.eq("0.019000", s(b.floor(p)));
        Check.eq("0.024000", s(b.ceil(p)));
        b.check(d("0.019"), p);
        b.check(d("0.024"), p);
        b.check(d("0.020001"), p);
        Check.throwsPrefix("limit", () -> b.check(d("0.018999"), p));
        Check.throwsPrefix("limit", () -> b.check(d("0.024001"), p));
        Check.throwsPrefix("limit", () -> b.check(d("0.015"), p));      // §16.2E: Grace at 0.015
        Check.throwsPrefix("amount", () -> b.check(d("0.0190001"), p)); // more than 6 decimals
        Check.throwsPrefix("amount", () -> b.check(d("0"), p));
        b.roll(DAY, p, d("0.05"));                                     // same day: nothing changes
        Check.eq("0.020000", s(b.refPrice));
    }

    /** §16.2E: qualifying fills averaging 0.0195 → the next day's ref 0.019500, floor 0.018525. */
    static void testRefFromQualifyingVwap() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        record(b, fill(GRACE, ALICE, "0.019", "10000"), DAY);         // 190 csUSDC
        record(b, fill(CAROL, BOB, "0.02", "10000"), DAY);            // 200 csUSDC
        Check.eq("0.020000", s(b.lastPrice));
        Check.eq("0.020000", s(b.refPrice));                           // the day's own fills do not move it
        b.roll(DAY + 1, p, d("0.02"));
        Check.eq("0.019500", s(b.refPrice));
        Check.eq("0.018525", s(b.floor(p)));
        Check.eq("0.023400", s(b.ceil(p)));
        Check.eq(0, b.idleDays);
        Check.eq(DAY + 1, b.refDay);
        Check.eq("0.019500", s(b.vwap7()));
        // VWAP rounded down to 6 decimals: 1 CS at 0.02 + 2 CS at 0.01 = 0.04 / 3
        CsUsdcBridge.Band c = opened("0.02");
        CsUsdcBridge.Params q = params();
        q.bandMinTrade = d("0.01");
        c.record(fill(GRACE, ALICE, "0.02", "6000"), ALICE, DAY, q.bandMinTrade);
        c.record(fill(GRACE, ALICE, "0.01", "12000"), ALICE, DAY, q.bandMinTrade);
        c.roll(DAY + 1, q, d("0.02"));
        Check.eq("0.013333", s(c.refPrice));
    }

    /** A fill below bandMinTrade (100 csUSDC) never qualifies; one of exactly 100 does. */
    static void testSmallFillsIgnored() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        CsUsdcBridge.Fill f = fill(GRACE, ALICE, "0.024", "4166.25");
        Check.eq("99.990000", s(f.usdc));
        record(b, f, DAY);
        Check.eq("0.024000", s(b.lastPrice));                          // still the last price
        b.roll(DAY + 1, p, d("0.02"));
        Check.eq("0.020000", s(b.refPrice));
        Check.eq(1, b.idleDays);
        CsUsdcBridge.Fill g = fill(GRACE, ALICE, "0.021", "4761.904762");
        Check.eq("100.000001", s(g.usdc));
        CsUsdcBridge.Fill h = fill(GRACE, ALICE, "0.0225", "4444.4444");
        Check.eq("99.999999", s(h.usdc));
        record(b, g, DAY + 1);
        record(b, h, DAY + 1);
        b.roll(DAY + 2, p, d("0.02"));
        Check.eq("0.021000", s(b.refPrice));
        Check.eq(0, b.idleDays);
    }

    /** D17: a fill between the same taker and maker wallet never qualifies (also when the flag is not set). */
    static void testSelfFillNotQualifying() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        CsUsdcBridge.Fill f = fill(ALICE, ALICE, "0.024", "41666.666667");
        Check.isTrue(f.self, "a self-fill");
        Check.isTrue(f.usdc.compareTo(d("1000")) >= 0, "1,000 csUSDC");
        record(b, f, DAY);
        CsUsdcBridge.Fill g = fill(BOB, CAROL, "0.024", "41666.666667");
        b.record(g, BOB, DAY, p.bandMinTrade);                          // taker given as the maker
        b.roll(DAY + 1, p, d("0.02"));
        Check.eq("0.020000", s(b.refPrice));
        Check.eq(1, b.idleDays);
    }

    /** Anti-freeze: idle days 1–3 keep the ref; day 4 → ×0.95; day 5 → ×0.95². */
    static void testAntiFreezeAfter3IdleDays() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        for (int k = 1; k <= 3; k++) {
            b.roll(DAY + k, p, d("0.02"));
            Check.eq("0.020000", s(b.refPrice));
            Check.eq(k, b.idleDays);
        }
        b.roll(DAY + 4, p, d("0.02"));
        Check.eq("0.019000", s(b.refPrice));
        Check.eq(4, b.idleDays);
        b.roll(DAY + 5, p, d("0.02"));
        Check.eq("0.018050", s(b.refPrice));
        // the same 5 days skipped in one roll give the same values
        CsUsdcBridge.Band c = opened("0.02");
        c.roll(DAY + 5, p, d("0.02"));
        Check.eq("0.018050", s(c.refPrice));
        Check.eq(5, c.idleDays);
        // a regressing day is treated as equal: nothing changes
        c.roll(DAY + 2, p, d("0.02"));
        Check.eq("0.018050", s(c.refPrice));
        Check.eq(DAY + 5, c.refDay);
    }

    /** Long gaps: at most 60 daily steps, then one power; never below one tick, never throws. */
    static void testLongGapBounded() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band a = opened("0.02");
        a.roll(DAY + 63, p, d("0.02"));                    // 60 steps, then the remaining 3 as one power
        CsUsdcBridge.Band b = opened("0.02");
        for (int k = 1; k <= 63; k++) {
            b.roll(DAY + k, p, d("0.02"));
        }
        Check.eq(63, a.idleDays);
        Check.eq(63, b.idleDays);
        BigDecimal diff = a.refPrice.subtract(b.refPrice).abs();
        Check.isTrue(diff.compareTo(d("0.000003")) <= 0, "power vs daily rounding: " + a.refPrice + " " + b.refPrice);
        CsUsdcBridge.Band c = opened("0.02");
        c.roll(DAY + 100_000L, p, d("0.02"));
        Check.eq("0.000001", s(c.refPrice));               // one tick: the band never closes
        Check.eq("0.000001", s(c.floor(p)));
        Check.eq("0.000002", s(c.ceil(p)));                 // ref + 1 tick (Task 13 ruling b(i))
        c.check(d("0.000001"), p);
        c.roll(Long.MAX_VALUE / 2, p, d("0.02"));
        Check.eq("0.000001", s(c.refPrice));
        CsUsdcBridge.Band e = opened("999999.999999");
        Check.eq(0, CsUsdcBridge.Book.clamp(e.ceil(p)).compareTo(CsUsdcBridge.Amt.MAX_PRICE));
        Check.isTrue(e.ceil(p).compareTo(CsUsdcBridge.Amt.MAX_PRICE) > 0, "unclamped ceil above the price range");
    }

    /** A qualifying fill after a decay resets idleDays and sets the ref to its VWAP. */
    static void testQualifyingFillResetsIdle() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        b.roll(DAY + 5, p, d("0.02"));
        Check.eq("0.018050", s(b.refPrice));
        record(b, fill(GRACE, ALICE, "0.0175", "10000"), DAY + 5);
        b.roll(DAY + 6, p, d("0.02"));
        Check.eq("0.017500", s(b.refPrice));
        Check.eq(0, b.idleDays);
        b.roll(DAY + 9, p, d("0.02"));                     // 3 idle days: unchanged
        Check.eq("0.017500", s(b.refPrice));
        Check.eq(3, b.idleDays);
    }

    /** §5.9: an ask below the new floor stays in the book; matching starts at the first ask ≥ floor. */
    static void testParkedOrdersNotFilled() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band band = opened("0.02");
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        long low = book.placeAsk(GRACE, d("1000"), d("0.019"), T0);
        long mid = book.placeAsk(CAROL, d("1000"), d("0.0195"), T0);
        record(band, fill(GRACE, ALICE, "0.021", "10000"), DAY);        // ref 0.021: floor 0.01995
        band.roll(DAY + 1, p, d("0.02"));
        Check.eq("0.019950", s(band.floor(p)));
        Check.throwsPrefix("limit", () -> band.check(d("0.0195"), p));
        CsUsdcBridge.TakeResult r = book.takeAsks(BOB, d("100"), null, CsUsdcBridge.Book.clamp(band.floor(p)),
                CsUsdcBridge.Book.clamp(band.ceil(p)), FEE, 50);
        Check.eq(0, r.fills.size());                                     // both parked
        long ok = book.placeAsk(CAROL, d("1000"), d("0.02"), T0);
        r = book.takeAsks(BOB, d("10.01"), null, band.floor(p), band.ceil(p), FEE, 50);
        Check.eq(1, r.fills.size());
        Check.eq(ok, r.fills.get(0).orderId);
        Check.eq("500.000000", s(r.cs));
        Check.eq("1000.000000", s(book.get(low).remaining));
        Check.eq("1000.000000", s(book.get(mid).remaining));
    }

    /** The day records stay ≤ 8 (the current day and 7 complete days); vwap7 over the 7 complete days. */
    static void testDaysBoundedAndVwap7() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        Check.eq("0.000000", s(b.vwap7()));
        for (int k = 0; k < 20; k++) {
            record(b, fill(GRACE, ALICE, "0.02", "100"), DAY + k);          // 2 csUSDC: not qualifying
            b.roll(DAY + k + 1, p, d("0.02"));
            Check.isTrue(b.days.size() <= 8, "days " + b.days.size());
        }
        Check.eq("0.020000", s(b.vwap7()));
        record(b, fill(GRACE, ALICE, "0.03", "700"), DAY + 20);             // today: not in vwap7
        Check.eq("0.020000", s(b.vwap7()));
        Check.isTrue(b.days.size() <= 8, "days " + b.days.size());
        b.roll(DAY + 21, p, d("0.02"));
        // 6 days of 100 CS at 0.02 + 1 day of 700 at 0.03: (12 + 21) / 1,300 = 0.0253846...
        Check.eq("0.025384", s(b.vwap7()));
        b.roll(DAY + 40, p, d("0.02"));
        Check.eq("0.000000", s(b.vwap7()));
        Check.isTrue(b.days.size() <= 8, "days " + b.days.size());
    }

    /**
     * Task 13 ruling b(ii): idle days do not count while paused. A UTC day counts as paused when the
     * contract was paused for the whole of it (pausedFrom = the first such day of the open pause):
     * neither idle nor a reset; a partly paused day counts as usual.
     */
    static void testIdleDaysStopWhileFullyPaused() {
        CsUsdcBridge.Params p = params();
        CsUsdcBridge.Band b = opened("0.02");
        b.roll(DAY + 3, p, d("0.02"));                     // 3 idle days: no decay yet
        Check.eq(3, b.idleDays);
        // a pause from the middle of DAY + 3 on: DAY + 3 counts, DAY + 4 ... DAY + 9 are paused
        b.roll(DAY + 10, p, d("0.02"), DAY + 4);
        Check.eq(4, b.idleDays);
        Check.eq("0.019000", s(b.refPrice));               // one decay (the 4th idle day), none for the pause
        Check.eq(DAY + 10, b.refDay);
        // still paused: the days since stay paused
        b.roll(DAY + 12, p, d("0.02"), DAY + 4);
        Check.eq(4, b.idleDays);
        Check.eq("0.019000", s(b.refPrice));
        // after the unpause (on DAY + 12) the days count again
        b.roll(DAY + 13, p, d("0.02"));
        Check.eq(5, b.idleDays);
        Check.eq("0.018050", s(b.refPrice));
        // the same with no pause decays every day
        CsUsdcBridge.Band c = opened("0.02");
        c.roll(DAY + 10, p, d("0.02"));
        Check.eq(10, c.idleDays);
        // a qualifying day before the pause still sets the reference
        CsUsdcBridge.Band e = opened("0.02");
        record(e, fill(GRACE, ALICE, "0.021", "10000"), DAY);
        e.roll(DAY + 5, p, d("0.02"), DAY + 1);
        Check.eq("0.021000", s(e.refPrice));
        Check.eq(0, e.idleDays);
    }

    /** Task 13 ruling b(i): the ceiling is at least ref + 1 tick, so a market at ≤ 4 ticks can rise. */
    static void testCeilAtLeastOneTickAboveRef() {
        CsUsdcBridge.Params p = params();
        for (String ref : new String[] {"0.000001", "0.000004", "0.000005", "0.000010"}) {
            CsUsdcBridge.Band b = opened(ref);
            Check.isTrue(b.ceil(p).compareTo(d(ref).add(CsUsdcBridge.Amt.UNIT)) >= 0, ref + " ceil " + s(b.ceil(p)));
            b.check(d(ref).add(CsUsdcBridge.Amt.UNIT), p);
        }
        Check.eq("0.000002", s(opened("0.000001").ceil(p)));
        Check.eq("0.024000", s(opened("0.02").ceil(p)));   // unchanged where the percentage is larger
        Check.eq("0.000000", s(new CsUsdcBridge.Band().ceil(p)));     // 0 before the opening
    }
}
