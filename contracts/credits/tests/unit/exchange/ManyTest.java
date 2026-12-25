import java.util.Collections;

/**
 * Exchange's batch parts that need no API (spec §5.4, §5.2, revision 9.19): a credit tells its fills, getCertsDone
 * never reaches the block time. relayMany itself: tests/harness/exchange/test_many.py.
 */
final class ManyTest {

    static void testCreditAnswersItsFills() {
        CsUsdcExchange x = XCreditsTest.exchange();
        for (int i = 0; i < 60; i++) {
            x.book.add(XCreditsTest.w(10 + i / 20), 10_000_000L, 50_000L, XCreditsTest.T0);
        }
        Check.eq(3, x.credit(0, 1, XCreditsTest.w(1), 1_500_000L, 0, XCreditsTest.T0));
        Check.eq(50, x.credit(1, 1, XCreditsTest.w(1), 100_000_000L, 0, XCreditsTest.T0));
        Check.eq(0, x.credit(2, 0, XCreditsTest.w(1), CsUsdcExchange.MAX_CREDIT + 1, 0, XCreditsTest.T0));
    }

    static void testCertsDone() {
        CsUsdcExchange x = XCreditsTest.exchange();
        x.credits.add(0);
        x.credits.add(5);
        Check.eq("applied\nnone\napplied", x.getCertsDone("ExchangeCredit", "0,1,5"));
        Check.eq(100, x.getCertsDone("ExchangeCredit", String.join(",", Collections.nCopies(100, "0"))).split("\n").length);
        Check.throwsPrefix("limit", () -> x.getCertsDone("ExchangeCredit", String.join(",", Collections.nCopies(101, "0"))));
        Check.throwsPrefix("limit", () -> x.getCertsDone("ExchangeCredit", ""));
        Check.throwsPrefix("state", () -> x.getCertsDone("BandDay", "1"));
    }
}
