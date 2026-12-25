import java.math.BigDecimal;

/**
 * Credit application of Exchange (plan Task 10; spec §5.7.2, H2, P5, N1, L7): the caps per kind, the rolling
 * 24-hour window, the new-claim rule, the slice's rest to the fund (kind 2, Task 10 ruling), one debit per maker.
 */
final class XCreditsTest {

    static final long T0 = 1_700_000_000_000L - 1_700_000_000_000L % 3_600_000L;
    static final long U = 1_000_000L;
    static final long H = 3_600_000L;

    static byte[] w(int i) {
        return Keys.key(6, i);
    }

    static CsUsdcExchange exchange() {
        CsUsdcExchange x = new CsUsdcExchange();
        x.core.now(T0);
        x.core.state = CsUsdcExchange.Core.ST_NORMAL;
        x.band.open(T0 / CsUsdcExchange.Band.DAY_MS, 50_000L);
        return x;
    }

    /** {kind, wallet index or -1 for zero, units} of the debits of credit id, checked to sum to its amount. */
    static long[][] debits(CsUsdcExchange x, long id) {
        long[] a = x.applied.get(id);
        long[][] out = new long[(int) (a[3] - a[2] + 1)][];
        long sum = 0;
        for (int i = 0; i < out.length; i++) {
            byte[] r = x.debits.get(x.debits.size() - (int) (x.nextDebitId - a[2]) + i);
            Check.eq(a[2] + i, CsUsdcExchange.Recs.getLong(r, 0));
            Check.eq(id, CsUsdcExchange.Recs.getLong(r, 8));
            out[i] = new long[] {CsUsdcExchange.Recs.getLong(r, 16), r[55], CsUsdcExchange.Recs.getLong(r, 56)};
            sum += out[i][2];
        }
        Check.eq(a[0], sum);
        return out;
    }

    static void testCapsPerKindBuyNothingOneDebit() {
        CsUsdcExchange x = exchange();
        x.book.add(w(9), 10_000_000_000_000L, 50_000L, T0);
        x.credit(0, 0, w(1), CsUsdcExchange.MAX_CREDIT + 1, 0, T0);
        x.credit(1, 1, w(1), CsUsdcExchange.CONVERSION_MAX_HARD + 1, 0, T0);
        x.credit(2, 2, CsUsdcExchange.ZERO, CsUsdcExchange.SLICE_MAX + 1, 0, T0);
        long[] kinds = {0, 0, 2};
        for (int id = 0; id < 3; id++) {
            long[][] d = debits(x, id);
            Check.eq(1, d.length);
            Check.eq(kinds[id], d[0][0]);
            Check.eq(0L, x.applied.get((long) id)[1]);
        }
        Check.eq(0L, x.claims.of(w(1)));
        Check.eq(0, x.pots.ep.size());
        Check.eq("0.000000|200000.000000", x.window(T0 / H));
        // at the caps they spend
        x.credit(3, 1, w(1), CsUsdcExchange.CONVERSION_MAX_HARD, 0, T0);
        x.credit(4, 2, CsUsdcExchange.ZERO, CsUsdcExchange.SLICE_MAX, 0, T0);
        x.credit(5, 0, w(1), CsUsdcExchange.MAX_CREDIT, 0, T0);
        Check.eq(CsUsdcExchange.CONVERSION_MAX_HARD, x.applied.get(3L)[1]);
        Check.eq(CsUsdcExchange.SLICE_MAX, x.applied.get(4L)[1]);
        Check.eq(CsUsdcExchange.BUY_WINDOW - CsUsdcExchange.CONVERSION_MAX_HARD, x.applied.get(5L)[1]);
    }

    /**
     * H2: hourly buckets of the last 24 hours; a partial spend returns the rest; the getter text rolls by hour. Buys
     * (kind 0) spend only while the window holds less than BUY_WINDOW (three quarters); conversions use all of it.
     */
    static void testWindowPartialAndRoll() {
        CsUsdcExchange x = exchange();
        x.book.add(w(9), 20_000_000_000_000L, 50_000L, T0);
        Check.eq(150_000 * U, CsUsdcExchange.BUY_WINDOW);
        x.credit(0, 0, w(1), 100_000 * U, 0, T0);
        x.credit(1, 0, w(1), 100_000 * U, 0, T0 + 12 * H);
        Check.eq(50_000 * U, x.applied.get(1L)[1]);
        long[][] d = debits(x, 1);
        Check.eq(2, d.length);
        Check.eq(50_000 * U, d[1][2]);
        Check.eq("150000.000000|50000.000000", x.window(T0 / H + 23));
        x.credit(2, 0, w(1), 10 * U, 0, T0 + 12 * H + 1);                 // a buy: the buys' share is used
        Check.eq(0L, x.applied.get(2L)[1]);
        x.credit(3, 1, w(2), 100 * U, 0, T0 + 12 * H + 1);                // a conversion still spends
        Check.eq(100 * U, x.applied.get(3L)[1]);
        Check.eq("150100.000000|49900.000000", x.window(T0 / H + 23));
        Check.eq("50100.000000|149900.000000", x.window(T0 / H + 24));
        Check.eq("0.000000|200000.000000", x.window(T0 / H + 36));
        x.credit(4, 0, w(1), 200_000 * U, 0, T0 + 24 * H);
        Check.eq(99_900 * U, x.applied.get(4L)[1]);
        x.credit(5, 0, w(1), 200_000 * U, 0, T0 + 60 * H);
        Check.eq(150_000 * U, x.applied.get(5L)[1]);
    }

    /**
     * F1-3: buys of one's own asks cannot use up the conversions' part. With the buys' share spent, 500 conversions
     * of 100 csUSDC still go through; then the window is full for both, and the total stays MAX_CREDIT (item 17).
     */
    static void testBuysLeaveAQuarterToConversions() {
        CsUsdcExchange x = exchange();
        x.book.add(w(9), 20_000_000_000_000L, 50_000L, T0);
        x.credit(0, 0, w(9), 200_000 * U, 0, T0);                          // the maker buys its own asks
        Check.eq(150_000 * U, x.applied.get(0L)[1]);
        x.credit(1, 0, w(9), 200_000 * U, 0, T0 + H);
        Check.eq(0L, x.applied.get(1L)[1]);
        long id = 2;
        for (int i = 0; i < 500; i++, id++) {
            x.credit(id, 1, w(100 + i % 50), 100 * U, 0, T0 + H);
            Check.eq(100 * U, x.applied.get(id)[1]);
        }
        Check.eq("200000.000000|0.000000", x.window(T0 / H + 1));
        x.credit(id, 1, w(1), 100 * U, 0, T0 + H);
        Check.eq(0L, x.applied.get(id)[1]);
        // conversions first: they take from the whole window, and buys get what is left below BUY_WINDOW
        CsUsdcExchange y = exchange();
        y.book.add(w(9), 20_000_000_000_000L, 50_000L, T0);
        for (int i = 0; i < 10; i++) {
            y.credit(i, 1, w(100 + i), 100 * U, 0, T0);
        }
        y.credit(10, 0, w(1), 200_000 * U, 0, T0);
        Check.eq(149_000 * U, y.applied.get(10L)[1]);
    }

    /** A slice: no price limit, at most 25 fills, the CS to the pot, its rest one debit of kind 2 (to the fund). */
    static void testSliceToPotRestToFund() {
        CsUsdcExchange x = exchange();
        for (int i = 0; i < 30; i++) {
            x.book.add(w(10 + i / 20), 10_000_000L, 50_000L, T0);
        }
        x.credit(0, 2, CsUsdcExchange.ZERO, 1000 * U, 1, T0);
        Check.eq(250_000_000L, x.pots.ep.get(0L)[0]);
        long[][] d = debits(x, 0);
        Check.eq(3, d.length);
        Check.eq(10 * U, d[0][2]);
        Check.eq(2_500_000L, d[1][2]);
        Check.eq(2L, d[2][0]);
        Check.eq(0L, d[2][1]);
        Check.eq(5, x.book.count());
        Check.eq(0, x.claims.count());
        x.book.remove(0);
        x.book.remove(0);
        x.book.remove(0);
        x.book.remove(0);
        x.book.remove(0);
        x.credit(1, 2, w(1), 5 * U, 0, T0);                    // a slice naming a wallet: still to the fund
        long[][] e = debits(x, 1);
        Check.eq(1, e.length);
        Check.eq(2L, e[0][0]);
        Check.eq(0, x.claims.count());
    }

    static void testOneDebitPerMakerSumToAmount() {
        CsUsdcExchange x = exchange();
        x.book.add(w(1), 10_000_000L, 50_000L, T0);
        x.book.add(w(2), 10_000_000L, 50_500L, T0);
        x.book.add(w(1), 10_000_000L, 51_000L, T0);
        x.credit(0, 0, w(3), 2 * U, 0, T0);
        long[][] d = debits(x, 0);
        Check.eq(3, d.length);
        Check.eq(1_010_000L, d[0][2]);
        Check.eq(505_000L, d[1][2]);
        Check.eq(0L, d[2][0]);
        Check.eq(485_000L, d[2][2]);
        Check.eq(30_000_000L, x.claims.of(w(3)));
    }

    /** Outer.credit's preview: a buy that would open a claim below 1 CS is skipped; conversions are exempt. */
    static void testNewClaimBelowOneCsSkipped() {
        CsUsdcExchange x = exchange();
        x.book.add(w(9), 100_000_000L, 50_000L, T0);
        x.credit(0, 0, w(1), 49_999L, 0, T0);
        Check.eq(0L, x.applied.get(0L)[1]);
        Check.eq(100_000_000L, x.book.escrow);
        Check.eq("0.000000|200000.000000", x.window(T0 / H));
        x.credit(1, 0, w(1), 50_000L, 0, T0);
        Check.eq(1_000_000L, x.claims.of(w(1)));
        x.credit(2, 1, w(2), 1L, 0, T0);
        Check.eq(20L, x.claims.of(w(2)));
        Check.isTrue(x.claims.credit(w(2), BigDecimal.ZERO, T0, false));
    }
}
