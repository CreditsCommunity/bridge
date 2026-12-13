/**
 * Token's applied mint orders (plan Task 15; spec §5.5.3, Decision 24): the window of 256 over depositId, no strict
 * order, `limit` (never `done`, never recorded) beyond it, the hard caps and the recipient; and the kind-1 credit
 * records of their conversions (Credits).
 */
final class OrdersTest {

    static final byte[] TO = Keys.key(1, 0);

    static void testOnceAnyOrderWindow256() {
        CsUsdcToken.Orders o = new CsUsdcToken.Orders();
        Check.eq("0|0", o.text());
        o.apply(5, TO, 1, 0, 0);
        Check.eq("0|6", o.text());
        Check.throwsPrefix("done", () -> o.apply(5, TO, 1, 0, 0));
        o.apply(255, TO, 1, 0, 0);                   // the last id of the window
        Check.eq("limit: window", Check.throwsPrefix("limit", () -> o.apply(256, TO, 1, 0, 0)));
        Check.isTrue(!o.done.has(256), "beyond the window: not recorded");
        for (long i = 0; i < 5; i++) {
            o.apply(i, TO, 1, 0, 0);
        }
        Check.eq("6|256", o.text());                 // 0..5 applied: the watermark moves past them
        o.apply(256, TO, 1, 0, 0);                   // the window moved
        o.apply(261, TO, 1, 0, 0);
        Check.throwsPrefix("limit", () -> o.apply(262, TO, 1, 0, 0));
        Check.throwsPrefix("done", () -> o.apply(3, TO, 1, 0, 0));    // below the watermark: done
        Check.eq("6|262", o.text());
    }

    static void testHardCapsChangeNothing() {
        CsUsdcToken.Orders o = new CsUsdcToken.Orders();
        long max = CsUsdcToken.Orders.MAX_DEPOSIT;
        o.apply(0, TO, max - 102_000_000L, 2_000_000L, 100_000_000L);   // exactly MAX_DEPOSIT: fine
        Check.throwsPrefix("cap", () -> o.apply(1, TO, max - 102_000_000L + 1, 2_000_000L, 100_000_000L));
        Check.throwsPrefix("cap", () -> o.apply(1, TO, 1, 2_000_001L, 0));
        Check.throwsPrefix("cap", () -> o.apply(1, TO, 1, 0, 100_000_001L));
        Check.throwsPrefix("cap", () -> o.apply(1, TO, Long.MAX_VALUE, 0, 0));
        Check.throwsPrefix("cap", () -> o.apply(1, TO, 0, 0, 0));
        Check.throwsPrefix("address", () -> o.apply(1, CsUsdcToken.Ledger.EXCHANGE, 1, 0, 0));
        Check.eq("1|1", o.text());
        o.apply(1, TO, 0, 1, 0);                     // a fee alone is an order
        Check.eq("2|2", o.text());
    }

    static void testCreditRecordsOpenAndKept() {
        CsUsdcToken.Credits c = new CsUsdcToken.Credits();
        Check.eq(0L, c.open(1, TO, 5_000_000L, 70_000L, 1_000L));
        Check.eq(1L, c.open(1, TO, 1L, 0L, 2_000L));
        Check.eq(2, c.open);
        Check.eq(5_000_001L, c.residuals);
        Check.eq(Keys.wallet(1, 0), c.text(0).split("\\|")[2]);
        Check.eq("0|1|" + Keys.wallet(1, 0) + "|5.000000|0.070000|1000|5.000000", c.text(0));
        Check.eq("", c.text(2));
        Check.eq("1|1|0x" + hex(TO) + "|1|0", CsUsdcToken.Credits.fields(1, c.recs.get(1L)));
        Check.isTrue(!c.full());
        c.open = CsUsdcToken.Credits.MAX_OPEN;
        Check.isTrue(c.full());
    }

    /** An open record stays past the last 512; a settled one older than them goes. */
    static void testSettledEvictedOpenKept() {
        CsUsdcToken.Credits c = new CsUsdcToken.Credits();
        c.open(1, TO, 7L, 0L, 0L);
        c.open(1, TO, 9L, 0L, 0L);
        CsUsdcToken.Recs.putLong(c.recs.get(1L), CsUsdcToken.Credits.RESIDUAL, 0L);   // credit 1 settled (Task 18)
        for (int i = 2; i < CsUsdcToken.Credits.KEPT + 2; i++) {
            c.open(1, TO, 1L, 0L, 0L);
        }
        Check.isTrue(c.recs.containsKey(0L), "open credit 0 kept");
        Check.isTrue(!c.recs.containsKey(1L), "settled credit 1 evicted");
        Check.eq(CsUsdcToken.Credits.KEPT + 1, c.recs.size());
    }

    private static String hex(byte[] b) {
        StringBuilder s = new StringBuilder();
        for (byte x : b) {
            s.append(String.format("%02x", x & 0xff));
        }
        return s.toString();
    }
}
