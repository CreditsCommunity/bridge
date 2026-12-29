import java.math.BigDecimal;

/** The conversion of part of each deposit into CS at mint (§5.7.1, M3, D1; Task 13). */
final class ConversionTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 20_000L;
    static final String ALICE = Keys.wallet(22, 0), BOB = Keys.wallet(22, 1), CAROL = Keys.wallet(22, 2);

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    private static String s(BigDecimal v) {
        return v.toPlainString();
    }

    private static CsUsdcBridge.Band band(String ref) {
        CsUsdcBridge.Band b = new CsUsdcBridge.Band();
        b.roll(DAY, CsUsdcBridge.Params.initial(), d(ref));
        return b;
    }

    /** §5.7.1 step 2: 2 % of net, at most 20; at least 1 when net ≥ 10 × 1; below that the rate alone (M3). */
    static void testBudget() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        Check.eq("1.999000", s(CsUsdcBridge.Band.conversionBudget(d("99.95"), p)));
        Check.eq("20.000000", s(CsUsdcBridge.Band.conversionBudget(d("1499.95"), p)));
        Check.eq("0.099000", s(CsUsdcBridge.Band.conversionBudget(d("4.95"), p)));
        Check.eq("1.000000", s(CsUsdcBridge.Band.conversionBudget(d("40"), p)));
        Check.eq("1.000000", s(CsUsdcBridge.Band.conversionBudget(d("10"), p)));
        Check.eq("0.199999", s(CsUsdcBridge.Band.conversionBudget(d("9.999999"), p)));
        Check.eq("1.000000", s(CsUsdcBridge.Band.conversionBudget(d("50"), p)));
        Check.eq("1.000001", s(CsUsdcBridge.Band.conversionBudget(d("50.00005"), p)));
        Check.eq("0.000000", s(CsUsdcBridge.Band.conversionBudget(d("0"), p)));
        Check.eq("0.000000", s(CsUsdcBridge.Band.conversionBudget(d("0.000049"), p)));   // rounded down
    }

    /** §16.1 steps 3a and 6: asks of 50,000 CS at 0.020; deposits of 100 and 500 (net 99.95 and 499.95). */
    static void testScenario161Vectors() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Band band = band("0.02");
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        long id = book.placeAsk(BOB, d("50000"), d("0.020"), T0);
        CsUsdcBridge.TakeResult r = band.convert(book, p, ALICE, d("99.95"), d("0"));
        Check.eq("99.850100", s(r.cs));
        Check.eq(1, r.fills.size());
        Check.eq(BOB, r.fills.get(0).maker);
        Check.eq("1.997002", s(r.fills.get(0).usdc));
        Check.eq("1.997002", s(r.usdcGross));
        Check.eq("0.001998", s(r.fee));
        Check.eq("97.951000", s(d("99.95").subtract(r.usdcGross).subtract(r.fee)));
        Check.eq("0.000000", s(r.unspent));
        r = band.convert(book, p, CAROL, d("499.95"), d("0"));
        Check.eq("499.450500", s(r.cs));
        Check.eq("9.989010", s(r.fills.get(0).usdc));
        Check.eq("0.009990", s(r.fee));
        Check.eq("489.951000", s(d("499.95").subtract(r.usdcGross).subtract(r.fee)));
        Check.eq("49400.699400", s(book.get(id).remaining));
        Check.eq("49400.699400", s(book.asksEscrowCs));
    }

    /** maxCsPrice 0.019 with the only ask at 0.02: nothing bought, the user gets the whole net. */
    static void testMaxCsPriceRespected() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Band band = band("0.02");
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        book.placeAsk(BOB, d("50000"), d("0.02"), T0);
        CsUsdcBridge.TakeResult r = band.convert(book, p, ALICE, d("99.95"), d("0.019"));
        Check.eq("0.000000", s(r.cs));
        Check.eq(0, r.fills.size());
        Check.eq("99.950000", s(d("99.95").subtract(r.usdcGross).subtract(r.fee)));
        Check.eq("50000.000000", s(book.asksEscrowCs));
        r = band.convert(book, p, ALICE, d("99.95"), d("0.02"));         // at the limit: bought
        Check.eq("99.850100", s(r.cs));
    }

    static void testEmptyBookMintsAll() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Band band = band("0.02");
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        CsUsdcBridge.TakeResult r = band.convert(book, p, ALICE, d("99.95"), d("0"));
        Check.eq("0.000000", s(r.cs));
        Check.eq("0.000000", s(r.usdcGross.add(r.fee)));
        Check.eq(0, r.fills.size());
    }

    /** The conversion buys only inside the band (§5.9, D1): an ask parked above the ceiling is skipped. */
    static void testConversionInsideBand() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Band band = band("0.02");
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        book.placeAsk(BOB, d("50000"), d("0.0241"), T0);                // placed under an earlier band
        CsUsdcBridge.TakeResult r = band.convert(book, p, ALICE, d("99.95"), d("0"));
        Check.eq(0, r.fills.size());
        CsUsdcBridge.Band closed = new CsUsdcBridge.Band();             // ref 0: no conversion at all
        r = closed.convert(book, p, ALICE, d("99.95"), d("0"));
        Check.eq(0, r.fills.size());
        book.placeAsk(CAROL, d("10"), d("0.02"), T0);                  // the budget outlasts the asks: unspent
        r = band.convert(book, p, ALICE, d("99.95"), d("0"));
        Check.eq("10.000000", s(r.cs));
        Check.eq("0.200000", s(r.usdcGross));
        Check.eq("0.000200", s(r.fee));
        Check.eq("1.798800", s(r.unspent));
        Check.isTrue(!r.fills.get(0).self, "two wallets");
    }
}
