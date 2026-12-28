/**
 * getBand (spec §5.7.3, revision 9.25): day|ref|floor|ceil as held, a free getter. The unit stubs' every API call
 * throws, the block time included, so an answer here is an answer that read none of it.
 */
final class GetBandTest {

    static final long D = 19_000;

    static void testBeforeTheGenesisWhatIsHeld() {
        Check.eq("-1|0.000000|0.000000|0.000000", new CsUsdcExchange().getBand());
    }

    static void testReadsNoBlockTime() {
        CsUsdcExchange x = XCreditsTest.exchange();
        String held = XCreditsTest.T0 / CsUsdcExchange.Band.DAY_MS + "|0.050000|0.047500|0.060000";
        Check.eq(held, x.getBand());
        // the control: getBandDay needs the block time, which these stubs refuse
        boolean refused = false;
        try {
            x.getBandDay(D);
        } catch (UnsupportedOperationException e) {
            refused = true;
        }
        Check.eq(true, refused);
    }

    static void testHeldValuesOnlyABandDayMovesThem() {
        CsUsdcExchange x = XCreditsTest.exchange();
        x.band.day = D;
        x.band.certify(D + 1, D + 1, 60_000, 48_000, 120_000, CsUsdcExchange.BAND_DOWN_MAX,
                CsUsdcExchange.BAND_UP_MAX);
        String held = (D + 1) + "|0.060000|0.048000|0.120000";
        Check.eq(held, x.getBand());
        x.band.addFill(D + 5, XCreditsTest.w(1), XCreditsTest.w(9), 1_000_000_000L, 50_000_000L);
        Check.eq(held, x.getBand());
        Check.eq(D + 1, x.band.day);
    }
}
