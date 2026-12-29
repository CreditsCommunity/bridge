import java.util.Collections;

/**
 * Mint's batch parts that need no API (spec §5.4, §5.5b, revision 9.19): the check of a mint asked without a throw,
 * getCertsDone and getMintsFrom. mintMany and reportMany themselves: tests/harness/mint/test_many.py.
 */
final class ManyTest {

    static final byte[] H = Keys.key(1, 0);

    static void testRefusalIsTheCheckWithoutAThrow() {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        m.add(5, H, 3, 100, 0);
        Check.eq(null, m.refusal(4, 0));
        Check.eq("done", m.refusal(5, 0));
        Check.eq("limit", m.refusal(256, 0));
        Check.eq("limit", m.refusal(300, 100));
        m.blocked = true;
        m.blockLimit = 7;
        Check.eq(null, m.refusal(6, 0));
        Check.eq("blocked", m.refusal(7, 0));
        Check.eq("done", m.refusal(5, 0));            // done before blocked, as check
        Check.eq("limit", m.refusal(256, 0));         // the window before both
    }

    static CsUsdcMint minted(long... ids) {
        CsUsdcMint c = new CsUsdcMint();
        for (long id : ids) {
            c.mints.add(id, H, 3, 100, 0);
        }
        return c;
    }

    static String lines(CsUsdcMint c, long from, long to) {
        StringBuilder b = new StringBuilder();
        for (long i = from; i < to; i++) {
            b.append(i == from ? "" : "\n").append(c.mints.text(i));
        }
        return b.toString();
    }

    static void testMintsFromShowsEveryId() {
        CsUsdcMint c = minted(0, 2, 5);
        Check.eq(lines(c, 0, 6), c.getMintsFrom(0, 100));
        Check.eq(lines(c, 0, 6), c.getMintsFrom(-7, 100));
        Check.eq(lines(c, 1, 3), c.getMintsFrom(1, 2));
        Check.eq(lines(c, 5, 6), c.getMintsFrom(5, 100));
        Check.eq("", c.getMintsFrom(6, 100));
        Check.eq("", c.getMintsFrom(Long.MAX_VALUE, 100));
        Check.eq("", c.getMintsFrom(0, 0));
        Check.eq("", c.getMintsFrom(0, -1));
        Check.eq("", minted().getMintsFrom(0, 100));
    }

    static void testMintsFromAtMostAHundred() {
        CsUsdcMint c = new CsUsdcMint();
        for (long id = 0; id < 150; id++) {
            c.mints.add(id, H, 3, 100, 0);
        }
        Check.eq(lines(c, 0, 100), c.getMintsFrom(0, 1000));
        Check.eq(lines(c, 120, 150), c.getMintsFrom(120, 100));
    }

    static void testCertsDone() {
        CsUsdcMint c = minted(0, 2);
        Check.eq("applied\nnone\napplied", c.getCertsDone("Mint", "0,1,2"));
        Check.throwsPrefix("limit", () -> c.getCertsDone("Mint", String.join(",", Collections.nCopies(101, "0"))));
        Check.throwsPrefix("limit", () -> c.getCertsDone("Mint", ""));
        Check.throwsPrefix("state", () -> c.getCertsDone("Burn", "0"));
    }
}
