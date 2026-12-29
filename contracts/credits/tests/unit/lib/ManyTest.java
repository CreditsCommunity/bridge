import java.util.Collections;

/** Cert.many (spec §5.4 "Several certificates in one call"): the bounds and the format of a batch, before anything is applied. */
final class ManyTest {

    static final byte[] BRIDGE = Keys.key(1, 0);
    static final String SIG = "0x" + repeat("a", 130);

    static String repeat(String s, int n) {
        return String.join("", Collections.nCopies(n, s));
    }

    static String fields(int id) {
        return id + "|0|0x" + repeat("01", 32) + "|1000000|0";
    }

    static String entry(int id, int sigs) {
        return fields(id) + "#" + repeat(SIG, sigs);
    }

    static String entries(int n, int sigs) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : "\n").append(entry(i, sigs));
        }
        return b.toString();
    }

    static CsUsdcLib.Cert[] many(String text, String[] sigs) {
        return CsUsdcLib.Cert.many("ExchangeCredit", text, BRIDGE, sigs);
    }

    static void refused(String prefix, String text) {
        Check.throwsPrefix(prefix, () -> many(text, new String[16]));
    }

    static void testSixteenEntriesInOrder() {
        String[] sigs = new String[16];
        CsUsdcLib.Cert[] c = many(entries(16, 1), sigs);
        Check.eq(16, c.length);
        for (int i = 0; i < 16; i++) {
            Check.eq((long) i, c[i].u64(0));
            Check.eq(SIG, sigs[i]);
        }
        Check.eq(1, many(entry(7, 0), sigs).length);
        Check.eq("", sigs[0]);
    }

    static void testSeventeenEntries() {
        refused("limit", entries(17, 1));
        refused("limit", repeat("\n", 16));            // counted before any line is looked at
    }

    static void testSixtyFourSignaturesInAll() {
        Check.eq(16, many(entries(16, 4), new String[16]).length);
        Check.eq(1, many(entry(0, 64), new String[16]).length);
        refused("limit", entries(15, 4) + "\n" + entry(15, 5));
        refused("limit", entry(0, 65));
        refused("limit", entry(0, 64) + "\nbad#" + SIG);     // the sum before the line is parsed
    }

    static void testLengthOfTheText() {
        refused("limit", repeat("x", 20_481));
        refused("mismatch", repeat("x", 20_480));
    }

    static void testMalformed() {
        refused("mismatch", null);
        refused("mismatch", "");
        refused("mismatch", fields(0));                                   // no #
        refused("mismatch", entry(0, 1) + "#");                           // two #
        refused("mismatch", entry(0, 1) + "\n\n" + entry(1, 1));          // an empty line
        refused("mismatch", entry(0, 1) + "\n");                          // a trailing newline
        refused("mismatch", "0|0#" + SIG);                                // fields of no certificate
        refused("signature", fields(0) + "#" + SIG.substring(1));
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.many("Nothing", entry(0, 1), BRIDGE, new String[16]));
    }
}
