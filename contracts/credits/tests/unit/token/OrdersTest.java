/**
 * Token's applied mint orders, held by the ledger since lever 3 (plan Tasks 15-16; spec §5.5.3, Decision 24): the window of 256 over depositId, no strict
 * order, `limit` (never `done`, never recorded) beyond it, the hard caps and the recipient; and the kind-1 credit
 * records of their conversions (Credits).
 */
final class OrdersTest {

    static final byte[] TO = Keys.key(1, 0);

    static void testOnceAnyOrderWindow256() {
        CsUsdcToken.Ledger o = new CsUsdcToken.Ledger();
        Check.eq("0|0", o.ordersText());
        o.order(5, TO, 1, 0, 0);
        Check.eq("0|6", o.ordersText());
        Check.throwsPrefix("done", () -> o.order(5, TO, 1, 0, 0));
        o.order(255, TO, 1, 0, 0);                   // the last id of the window
        Check.eq("limit: window", Check.throwsPrefix("limit", () -> o.order(256, TO, 1, 0, 0)));
        Check.isTrue(!o.done.has(256), "beyond the window: not recorded");
        for (long i = 0; i < 5; i++) {
            o.order(i, TO, 1, 0, 0);
        }
        Check.eq("6|256", o.ordersText());                 // 0..5 applied: the watermark moves past them
        o.order(256, TO, 1, 0, 0);                   // the window moved
        o.order(261, TO, 1, 0, 0);
        Check.throwsPrefix("limit", () -> o.order(262, TO, 1, 0, 0));
        Check.throwsPrefix("done", () -> o.order(3, TO, 1, 0, 0));    // below the watermark: done
        Check.eq("6|262", o.ordersText());
    }

    static void testHardCapsChangeNothing() {
        CsUsdcToken.Ledger o = new CsUsdcToken.Ledger();
        long max = CsUsdcToken.Ledger.MAX_DEPOSIT;
        o.order(0, TO, max - 102_000_000L, 2_000_000L, 100_000_000L);   // exactly MAX_DEPOSIT: fine
        Check.throwsPrefix("cap", () -> o.order(1, TO, max - 102_000_000L + 1, 2_000_000L, 100_000_000L));
        Check.throwsPrefix("cap", () -> o.order(1, TO, 96_999_999L, 3_000_001L, 0));   // above 2 + 1 % of 100
        Check.throwsPrefix("cap", () -> o.order(1, TO, 1, 0, 100_000_001L));
        Check.throwsPrefix("cap", () -> o.order(1, TO, Long.MAX_VALUE, 0, 0));
        Check.throwsPrefix("cap", () -> o.order(1, TO, 0, 0, 0));
        Check.throwsPrefix("address", () -> o.order(1, CsUsdcToken.Ledger.EXCHANGE, 1, 0, 0));
        Check.eq("1|1", o.ordersText());
        o.order(1, TO, 0, 1, 0);                     // a fee alone is an order
        Check.eq("2|2", o.ordersText());
    }

    static void testCreditRecordsOpenAndKept() {
        CsUsdcToken.Ledger c = new CsUsdcToken.Ledger();
        Check.eq(0L, c.open(1, TO, 5_000_000L, 70_000L, 1_000L));
        Check.eq(1L, c.open(1, TO, 1L, 0L, 2_000L));
        Check.eq(2, c.open);
        Check.eq(5_000_001L, c.residuals);
        Check.eq("0x" + hex(TO), c.creditText(0).split("\\|")[2]);
        Check.eq("0|1|0x" + hex(TO) + "|5000000|70000|1000|5000000", c.creditText(0));
        Check.eq("", c.creditText(2));
        Check.eq("1|1|0x" + hex(TO) + "|1|0", c.creditFields(1));
        Check.isTrue(!c.full());
        c.open = CsUsdcToken.Ledger.MAX_OPEN;
        Check.isTrue(c.full());
    }

    /** An open record stays past the last 512; a settled one older than them goes. */
    static void testSettledEvictedOpenKept() {
        CsUsdcToken.Ledger c = new CsUsdcToken.Ledger();
        c.open(1, TO, 7L, 0L, 0L);
        c.open(1, TO, 9L, 0L, 0L);
        CsUsdcToken.Recs.putLong(c.recs.get(1L), CsUsdcToken.Ledger.RESIDUAL, 0L);   // credit 1 settled (Task 18)
        for (int i = 2; i < CsUsdcToken.Ledger.KEPT + 2; i++) {
            c.open(1, TO, 1L, 0L, 0L);
        }
        Check.isTrue(c.recs.containsKey(0L), "open credit 0 kept");
        Check.isTrue(!c.recs.containsKey(1L), "settled credit 1 evicted");
        Check.eq(CsUsdcToken.Ledger.KEPT + 1, c.recs.size());
    }

    private static String hex(byte[] b) {
        StringBuilder s = new StringBuilder();
        for (byte x : b) {
            s.append(String.format("%02x", x & 0xff));
        }
        return s.toString();
    }
}
