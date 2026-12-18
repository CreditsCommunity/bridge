/**
 * The report window (plan Task 27; spec §5.9.1): accepted days in any order, wallets OR-ed, the window moving with
 * the day, `trusted` false only with at least 20 report days and none holding the wallet, 1,024 wallets at most.
 */
final class TrustTest {

    static final long TODAY = 20_000L;

    static byte[] keys(int tag, int from, int n) {
        byte[] k = new byte[32 * n];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(tag, from + i), 0, k, 32 * i, 32);
        }
        return k;
    }

    static void testTrustedFalseOnlyWithTwentyReportDays() {
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        byte[] w = Keys.key(1, 1);
        Check.eq(-1, t.trusted(w, TODAY));
        for (int d = 1; d <= 19; d++) {
            t.acceptReport(TODAY - d, keys(2, 0, 1), TODAY);
        }
        Check.eq(19, t.reportDayCount(TODAY));
        Check.eq(-1, t.trusted(w, TODAY));              // 19 days without it: unknown
        t.acceptReport(TODAY - 20, keys(2, 0, 1), TODAY);
        Check.eq(0, t.trusted(w, TODAY));               // 20 days, none holds it: not trusted
        t.acceptReport(TODAY - 25, keys(1, 1, 1), TODAY);
        Check.eq(1, t.trusted(w, TODAY));               // any report holding it
        Check.eq(1, t.trustedDays(w, TODAY));
    }

    static void testWindowMovesWithTheDayAndDropsOldDays() {
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        t.acceptReport(TODAY - 30, keys(1, 1, 1), TODAY);
        t.acceptReport(TODAY - 1, keys(1, 2, 1), TODAY);
        Check.eq(2, t.reportDayCount(TODAY));
        Check.eq("[" + (TODAY - 30) + "," + (TODAY - 1) + "]", t.days(TODAY));
        // the next day the oldest has left the window, without any call changing the state
        Check.eq(1, t.reportDayCount(TODAY + 1));
        Check.eq(0, t.trustedDays(Keys.key(1, 1), TODAY + 1));
        Check.eq(1, t.trustedDays(Keys.key(1, 2), TODAY + 1));
        Check.eq(2, t.recentTrusted.length / CsUsdcAttest.Trust.TR);
        // a report moves the stored window and removes the empty entries
        t.acceptReport(TODAY, keys(1, 3, 1), TODAY + 1);
        Check.eq(2, t.recentTrusted.length / CsUsdcAttest.Trust.TR);
        Check.eq(TODAY + 1, t.baseDay);
        // time: today, the future and older than 30 days are refused
        Check.throwsPrefix("time", () -> t.acceptReport(TODAY + 1, keys(1, 4, 1), TODAY + 1));
        Check.throwsPrefix("time", () -> t.acceptReport(TODAY - 30, keys(1, 4, 1), TODAY + 1));
        // the window never moves back
        t.acceptReport(TODAY - 5, keys(1, 4, 1), TODAY - 3);
        Check.eq(TODAY + 1, t.baseDay);
    }

    static void testOneThousandTwentyFourWalletsAtMost() {
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        for (int d = 0; d < 16; d++) {
            t.acceptReport(TODAY - 1 - d, keys(1, 64 * d, 64), TODAY);
        }
        Check.eq(1024, t.recentTrusted.length / CsUsdcAttest.Trust.TR);
        // the wallets already held may report again, a new one is `limit`
        t.acceptReport(TODAY - 20, keys(1, 0, 64), TODAY);
        Check.throwsPrefix("limit", () -> t.acceptReport(TODAY - 21, keys(1, 5000, 1), TODAY));
        // wallets leave with their days: 30 days later none of the old reports is in the window, so there is room
        t.acceptReport(TODAY + 29, keys(1, 5000, 1), TODAY + 30);
        Check.eq(1, t.recentTrusted.length / CsUsdcAttest.Trust.TR);
        Check.eq(1, t.trusted(Keys.key(1, 5000), TODAY + 30));
    }
}
