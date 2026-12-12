import java.util.ArrayList;
import java.util.List;

/** The asks of Exchange (plan Task 9; spec §5.7.3; legacy Book, asks only): limits, eviction, closed-form fills. */
final class BookTest {

    static byte[] w(int i) {
        return Keys.key(5, i);
    }

    static CsUsdcExchange.Book book(long... priceUnits) {
        CsUsdcExchange.Book b = new CsUsdcExchange.Book();
        for (int i = 0; i < priceUnits.length; i++) {
            b.add(w(i), 100_000_000L, priceUnits[i], 1000 + i);
        }
        return b;
    }

    static void testAskRules() {
        CsUsdcExchange.Book b = new CsUsdcExchange.Book();
        Check.throwsPrefix("amount", () -> b.check(w(1), 9_999_999L, 50_000L));
        Check.eq(-1, b.check(w(1), 10_000_000L, 50_000L));
        for (int i = 0; i < CsUsdcExchange.Book.MAX_PER_WALLET; i++) {
            b.add(w(1), 10_000_000L, 50_000L + i, i);
        }
        Check.throwsPrefix("limit", () -> b.check(w(1), 10_000_000L, 1L));
        Check.eq(-1, b.check(w(2), 10_000_000L, 1L));
        Check.eq(20 * 10_000_000L, b.escrow);
    }

    /** A full book: a strictly better price evicts the worst ask (highest price, newest of equals), else `limit`. */
    static void testFullBookEvictsWorst() {
        CsUsdcExchange.Book b = new CsUsdcExchange.Book();
        for (int i = 0; i < CsUsdcExchange.Book.MAX_ASKS; i++) {
            b.add(w(i / 20 + 10), 10_000_000L, 1000L + i % 7, i);
        }
        long worst = 1006L;
        Check.throwsPrefix("limit", () -> b.check(w(1), 10_000_000L, worst));
        Check.throwsPrefix("limit", () -> b.check(w(1), 10_000_000L, worst + 1));
        int i = b.check(w(1), 10_000_000L, worst - 1);
        Check.eq(CsUsdcExchange.Book.MAX_ASKS - 1, i);
        byte[] r = b.remove(i);
        Check.eq(worst, CsUsdcExchange.Recs.getLong(r, 0));
        Check.eq(CsUsdcExchange.Book.MAX_ASKS - 1, b.count());
    }

    static void testCostIsCeiling() {
        Check.eq(1L, CsUsdcExchange.Book.cost(1, 1));                 // 10^-12 rounds up to one unit
        Check.eq(50_000L, CsUsdcExchange.Book.cost(1_000_000L, 50_000L));
        Check.eq(50_001L, CsUsdcExchange.Book.cost(1_000_001L, 50_000L));
        // 10^8 CS at 10^4: 10^12 units; take() bounds qty by budget × 10^6 / price, so a cost never exceeds the budget
        Check.eq(1_000_000_000_000L, CsUsdcExchange.Book.cost(100_000_000_000_000L, 10_000L));
    }

    /** Lowest price first, then the oldest; each fill takes floor(left × 10^6 / price), its cost the ceiling. */
    static void testTakeLowestThenOldest() {
        CsUsdcExchange.Book b = book(60_000L, 50_000L, 50_000L);
        List<long[]> f = new ArrayList<>();
        List<byte[]> m = new ArrayList<>();
        long spent = b.take(7_000_000L, 0, CsUsdcExchange.Book.MAX_PRICE, 50, true, f, m);
        Check.eq(2, f.size());
        Check.eq(2L, f.get(0)[0]);                  // ask 2 (price 50,000, older than ask 3)
        Check.eq(100_000_000L, f.get(0)[2]);        // its 100 CS for 5 csUSDC
        Check.eq(5_000_000L, f.get(0)[3]);
        Check.eq(3L, f.get(1)[0]);
        Check.eq(40_000_000L, f.get(1)[2]);         // 2 csUSDC buy 40 CS of ask 3
        Check.eq(7_000_000L, spent);
        Check.isTrue(java.util.Arrays.equals(w(1), m.get(0)), "maker of ask 2");
        Check.eq(2, b.count());
        Check.eq(-1, b.indexOf(2));
        Check.eq(300_000_000L - 140_000_000L, b.escrow);
        // a budget that buys less than one unit stops
        Check.eq(0L, b.take(0L, 0, CsUsdcExchange.Book.MAX_PRICE, 50, true, new ArrayList<>(), new ArrayList<>()));
    }

    /** Matching starts at the first ask at or above lo and stops above hi (the band and the price limit). */
    static void testTakeInsideBand() {
        CsUsdcExchange.Book b = book(40_000L, 50_000L, 70_000L);
        List<long[]> f = new ArrayList<>();
        b.take(100_000_000L, 45_000L, 60_000L, 50, true, f, new ArrayList<>());
        Check.eq(1, f.size());
        Check.eq(2L, f.get(0)[0]);
        Check.eq(2, b.count());                    // the parked asks stay
    }

    static void testPreviewAndMaxFills() {
        long[] p = new long[60];
        java.util.Arrays.fill(p, 1_000L);
        CsUsdcExchange.Book b = new CsUsdcExchange.Book();
        for (int i = 0; i < 60; i++) {
            b.add(w(i / 20 + 20), 10_000_000L, 1_000L, i);
        }
        List<long[]> f = new ArrayList<>();
        long before = b.escrow;
        b.take(1_000_000_000L, 0, CsUsdcExchange.Book.MAX_PRICE, 50, false, f, new ArrayList<>());
        Check.eq(50, f.size());
        Check.eq(before, b.escrow);
        Check.eq(60, b.count());
        f.clear();
        b.take(1_000_000_000L, 0, CsUsdcExchange.Book.MAX_PRICE, 25, true, f, new ArrayList<>());
        Check.eq(25, f.size());
        Check.eq(35, b.count());
    }

    static void testText() {
        CsUsdcExchange.Book b = book(50_000L);
        Check.eq("1|" + Keys.wallet(5, 0) + "|0.050000|100.000000|1000", CsUsdcExchange.Book.text(b.rec(0)));
    }
}
