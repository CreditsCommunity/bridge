/** BandDay on Exchange (plan Task 11; spec §5.7.3): newer day, today or yesterday, the compounding ratchet. */
final class BandDayTest {

    static final long D = 19_000;

    static CsUsdcExchange.Band band(long ref) {
        CsUsdcExchange.Band b = new CsUsdcExchange.Band();
        b.open(D, ref);
        return b;
    }

    static long down(long ref, long n) {
        for (long i = 0; i < n && ref > 1; i++) {
            ref = ref * 80 / 100;
        }
        return Math.max(1, ref);
    }

    static void certify(CsUsdcExchange.Band b, long d, long today, long r, long f, long c) {
        b.certify(d, today, r, f, c, CsUsdcExchange.BAND_DOWN_MAX, CsUsdcExchange.BAND_UP_MAX);
    }

    static void testRatchetEdgesOverDays() {
        for (long n = 1; n <= 3; n++) {
            final long nn = n;
            long lo = down(50_000, n);
            long hi = 50_000L << n;
            Check.throwsPrefix("cap", () -> certify(band(50_000), D + nn, D + nn, lo - 1, lo - 1, lo));
            Check.throwsPrefix("cap", () -> certify(band(50_000), D + nn, D + nn, hi + 1, hi + 1, hi + 2));
            CsUsdcExchange.Band b = band(50_000);
            certify(b, D + n, D + n, lo, lo, lo + 1);
            Check.eq(lo, b.ref);
            b = band(50_000);
            certify(b, D + n, D + n, hi, hi, 2 * hi);
            Check.eq(2 * hi, b.ceil);
        }
        // floor and ceil at their bounds
        long r = 60_000;
        long fl = (r * 80 + 99) / 100;
        Check.throwsPrefix("cap", () -> certify(band(50_000), D + 1, D + 1, r, fl - 1, r + 1));
        Check.throwsPrefix("cap", () -> certify(band(50_000), D + 1, D + 1, r, r + 1, r + 2));
        Check.throwsPrefix("cap", () -> certify(band(50_000), D + 1, D + 1, r, r, r));
        Check.throwsPrefix("cap", () -> certify(band(50_000), D + 1, D + 1, r, r, 2 * r + 1));
        CsUsdcExchange.Band b = band(50_000);
        certify(b, D + 1, D + 1, r, fl, 2 * r);
        Check.eq("0.060000|0.048000|0.120000|" + (D + 1) + "|0.000000|0.000000", b.text(D + 1));
    }

    static void testLimitsOfThePrice() {
        CsUsdcExchange.Band b = band(1);
        Check.throwsPrefix("cap", () -> certify(b, D + 1, D + 1, 0, 0, 1));
        certify(b, D + 1, D + 1, 1, 1, 2);
        CsUsdcExchange.Band t = band(CsUsdcExchange.Band.MAX_PRICE);
        Check.throwsPrefix("cap", () -> certify(t, D + 1, D + 1, CsUsdcExchange.Band.MAX_PRICE + 1,
                CsUsdcExchange.Band.MAX_PRICE + 1, CsUsdcExchange.Band.MAX_PRICE + 2));
        certify(t, D + 1, D + 1, CsUsdcExchange.Band.MAX_PRICE, CsUsdcExchange.Band.MAX_PRICE,
                CsUsdcExchange.Band.MAX_PRICE + 1);
    }

    static void testDayRulesAndDone() {
        CsUsdcExchange.Band b = band(50_000);
        Check.throwsPrefix("done", () -> certify(b, D, D + 1, 50_000, 50_000, 50_001));
        Check.throwsPrefix("time", () -> certify(b, D + 2, D + 1, 50_000, 50_000, 50_001));     // tomorrow
        Check.throwsPrefix("time", () -> certify(b, D + 1, D + 3, 50_000, 50_000, 50_001));     // 2 days back
        Check.eq("stale", b.done(D, D + 3));                       // the genesis band is not a BandDay
        Check.eq("stale", b.done(D + 1, D + 3));
        Check.eq("none", b.done(D + 2, D + 3));
        Check.eq("none", b.done(D + 3, D + 3));
        certify(b, D + 2, D + 3, 50_000, 50_000, 50_001);
        Check.eq("applied", b.done(D + 2, D + 3));
        Check.eq("stale", b.done(D + 1, D + 3));                   // missed: below the held day
        certify(b, D + 3, D + 3, 50_000, 50_000, 50_001);
        Check.eq("applied", b.done(D + 2, D + 3));
        Check.throwsPrefix("done", () -> certify(b, D + 3, D + 3, 50_000, 50_000, 50_001));
        Check.throwsPrefix("done", () -> certify(b, D + 2, D + 3, 50_000, 50_000, 50_001));
    }
}
