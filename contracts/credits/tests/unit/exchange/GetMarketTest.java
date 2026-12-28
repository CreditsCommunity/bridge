/**
 * getMarket (spec §5.7.3, revision 9.30): ref|floor|ceil|day|lastPrice|vwap7, a free getter. The unit stubs' every API
 * call throws, the block time included, so an answer here is an answer that read none of it: vwap7 is that of the 7 days
 * before the day of the contract's last recorded call (core.lastTime, which core.now sets as a call does).
 */
final class GetMarketTest {

    static void testReadsNoBlockTime() {
        CsUsdcExchange x = XCreditsTest.exchange();
        long day = XCreditsTest.T0 / CsUsdcExchange.Band.DAY_MS;
        Check.eq("0.050000|0.047500|0.060000|" + day + "|0.000000|0.000000", x.getMarket());
    }

    static void testVwap7IsThatOfTheDayOfTheLastCall() {
        CsUsdcExchange x = XCreditsTest.exchange();
        long day = XCreditsTest.T0 / CsUsdcExchange.Band.DAY_MS;
        x.band.addFill(day, XCreditsTest.w(1), XCreditsTest.w(9), 1_000_000_000L, 50_000_000L);
        // the fill's own day is not among the 7 before it
        String held = "0.050000|0.047500|0.060000|" + day + "|0.050000|";
        Check.eq(held + "0.000000", x.getMarket());
        // a day change without a call: nothing moves the day
        Check.eq(held + "0.000000", x.getMarket());
        x.core.now((day + 1) * CsUsdcExchange.Band.DAY_MS);
        Check.eq(held + "0.050000", x.getMarket());
        x.core.now((day + 8) * CsUsdcExchange.Band.DAY_MS);
        Check.eq(held + "0.000000", x.getMarket());
    }
}
