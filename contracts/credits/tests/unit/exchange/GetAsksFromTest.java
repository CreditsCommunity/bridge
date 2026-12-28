/** getAsksFrom (spec §5.7.3, revision 9.30): the open asks from an index of the book's order, lines as getAsks. */
final class GetAsksFromTest {

    /** A book of n asks at prices that fall as they are added, the lowest below the band's floor (0.047500). */
    static CsUsdcExchange book(int n) {
        CsUsdcExchange x = XCreditsTest.exchange();
        for (int i = 0; i < n; i++) {
            x.book.add(XCreditsTest.w(i % 50), 10_000_000L + i, 10_000L + (n - i) / 3 * 100L, XCreditsTest.T0 + i);
        }
        return x;
    }

    static String lines(CsUsdcExchange x, int from, int to) {
        StringBuilder b = new StringBuilder();
        for (int i = from; i < to; i++) {
            b.append(i == from ? "" : "\n").append(CsUsdcExchange.Book.text(x.book.rec(i)));
        }
        return b.toString();
    }

    static void testFullBookInTenPagesIsTheBook() {
        CsUsdcExchange x = book(1000);
        StringBuilder all = new StringBuilder();
        for (int p = 0; p < 10; p++) {
            all.append(p == 0 ? "" : "\n").append(x.getAsksFrom(p * 100, 100));
        }
        Check.eq(lines(x, 0, 1000), all.toString());
        Check.eq(1000, all.toString().split("\n").length);
        // offers below the floor are in it, first
        Check.eq("0.010000", all.toString().split("\n")[0].split("\\|")[2]);
    }

    static void testPageEdges() {
        CsUsdcExchange x = book(150);
        Check.eq(lines(x, 0, 1), x.getAsksFrom(0, 1));
        Check.eq(lines(x, 0, 100), x.getAsksFrom(0, 500));               // at most 100
        Check.eq(lines(x, 100, 150), x.getAsksFrom(100, 100));
        Check.eq(lines(x, 149, 150), x.getAsksFrom(149, Integer.MAX_VALUE));
        Check.eq("", x.getAsksFrom(150, 100));
        Check.eq("", x.getAsksFrom(Integer.MAX_VALUE, 100));
        Check.eq("", x.getAsksFrom(0, 0));
        Check.eq("", x.getAsksFrom(-1, 100));
        Check.eq("", x.getAsksFrom(0, -1));
        Check.eq("", x.getAsksFrom(Integer.MIN_VALUE, Integer.MIN_VALUE));
        Check.eq("", new CsUsdcExchange().getAsksFrom(0, 100));
        Check.eq(x.getAsks(100), x.getAsksFrom(0, 100));
    }
}
