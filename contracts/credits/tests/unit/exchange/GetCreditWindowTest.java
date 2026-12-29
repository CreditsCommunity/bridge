/**
 * getCreditWindow (spec §5.7, revision 9.30): applied24h|room, a free getter. The unit stubs' every API call throws,
 * the block time included; the hour is that of the contract's last recorded call (core.lastTime, which core.now sets as a
 * call does), so hours that pass without a call free no room.
 */
final class GetCreditWindowTest {

    static final long H = 3_600_000L;
    static final long U = 1_000_000L;

    static void testReadsNoBlockTime() {
        Check.eq("0.000000|200000.000000", XCreditsTest.exchange().getCreditWindow());
        Check.eq("0.000000|200000.000000", new CsUsdcExchange().getCreditWindow());
    }

    static void testRoomDoesNotGrowWithoutACall() {
        CsUsdcExchange x = XCreditsTest.exchange();
        long t0 = XCreditsTest.T0;
        x.book.add(XCreditsTest.w(9), 20_000_000_000_000L, 50_000L, t0);
        x.credit(0, 0, XCreditsTest.w(1), 100_000 * U, 0, x.core.now(t0));
        String held = "100000.000000|100000.000000";
        Check.eq(held, x.getCreditWindow());
        // however late the reader is, without a call nothing rolls out: the volume is the real one or more
        Check.eq(held, x.getCreditWindow());
        x.core.now(t0 + 23 * H);
        Check.eq(held, x.getCreditWindow());
        x.core.now(t0 + 24 * H);
        Check.eq("0.000000|200000.000000", x.getCreditWindow());
    }
}
