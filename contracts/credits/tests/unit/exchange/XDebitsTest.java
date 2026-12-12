/** Exchange's debit records (plan Task 10; spec §5.7.2, C1, N2): the last 512 in full, ids from 0, no roots. */
final class XDebitsTest {

    static void testLast512KeptIdsFromZero() {
        CsUsdcExchange x = XCreditsTest.exchange();
        byte[] w = Keys.key(6, 1);
        for (long i = 0; i < 520; i++) {
            x.debit(i, 0, w, i + 1, XCreditsTest.T0);
        }
        Check.eq(520L, x.nextDebitId);
        Check.eq(CsUsdcExchange.MAX_DEBITS, x.debits.size());
        Check.eq("", x.getDebit(7));
        Check.eq("8|8|0|" + CsUsdcExchange.Enc.encode(w) + "|0.000009|" + XCreditsTest.T0, x.getDebit(8));
        Check.eq(100, x.getDebitsFrom(0, 1000).split("\n").length + 8);
        Check.isTrue(x.getDebitsFrom(0, 10).startsWith("8|"));
        Check.eq("", x.getDebitsFrom(520, 10));
        Check.eq(520L, x.getNextDebitId());
    }

    /** The first debit of a fresh contract is id 0, as the first credit (Token Task 17 numbers from 0 too). */
    static void testFirstIdsAreZero() {
        CsUsdcExchange x = XCreditsTest.exchange();
        x.credits.add(0);
        x.credit(0, 0, Keys.key(6, 2), 5, 0, XCreditsTest.T0);
        Check.isTrue(x.getDebit(0).startsWith("0|0|0|"));
        Check.eq("0.000005|0.000000|0|0", x.getCreditApplied(0));
    }

    /** The applied credits of the window: the last 256 kept. */
    static void testCreditAppliedKeeps256() {
        CsUsdcExchange x = XCreditsTest.exchange();
        for (long i = 0; i < 300; i++) {
            x.credit(i, 0, Keys.key(6, 2), 1, 0, XCreditsTest.T0);
        }
        Check.eq(256, x.applied.size());
        Check.eq("", x.getCreditApplied(43));
        Check.eq("0.000001|0.000000|44|44", x.getCreditApplied(44));
    }
}
