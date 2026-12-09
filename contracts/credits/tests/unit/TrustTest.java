import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/** Participation reports and trusted days (§5.1 recentTrusted/reportDays, §5.8): CsUsdcBridge.Trust. */
final class TrustTest {

    static String wallet(int i) {
        byte[] k = new byte[32];
        Arrays.fill(k, (byte) 0x37);
        k[0] = (byte) (i >> 8);
        k[1] = (byte) i;
        return CsUsdcBridge.Base58.encode(k);
    }

    static List<String> list(int... ws) {
        List<String> l = new ArrayList<>();
        for (int w : ws) {
            l.add(wallet(w));
        }
        return l;
    }

    static void testDaysIndependentAnyOrder() {
        CsUsdcBridge.Trust t = new CsUsdcBridge.Trust();
        long today = 100;
        Check.isTrue(t.acceptReport(95, list(1), today));
        Check.isTrue(t.acceptReport(92, list(1, 2), today));
        Check.eq("[92, 95]", t.days(today).toString());
        Check.eq(2, t.trustedDays(wallet(1), today));
        Check.eq(1, t.trustedDays(wallet(2), today));
        Check.eq(0, t.trustedDays(wallet(3), today));
        // a further report of a day adds its wallets (any report counts, §5.8); the day bit is unchanged
        Check.isTrue(!t.acceptReport(95, list(3), today));
        Check.eq(1, t.trustedDays(wallet(3), today));
        Check.eq(2, t.reportDayCount(today));
        // the next day: the bits moved with the window
        Check.isTrue(t.acceptReport(100, list(4), 101));
        Check.eq("[92, 95, 100]", t.days(101).toString());
        Check.eq(2, t.trustedDays(wallet(1), 101));
    }

    static void testTwentyOfThirtyRule() {
        CsUsdcBridge.Trust t = new CsUsdcBridge.Trust();
        long today = 200;
        for (long d = 199; d > 180; d--) {          // 19 days without wallet 1
            t.acceptReport(d, list(2), today);
        }
        Check.eq(19, t.reportDayCount(today));
        Check.eq(-1, t.trusted(wallet(1), today));
        Check.eq(1, t.trusted(wallet(2), today));
        t.acceptReport(180, list(2), today);       // 20 days
        Check.eq(0, t.trusted(wallet(1), today));
        t.acceptReport(175, list(1, 2), today);    // wallet 1 in one report
        Check.eq(1, t.trusted(wallet(1), today));
        // the getter view moves with time without changing the state: 30 days later nothing is left
        Check.eq(-1, t.trusted(wallet(1), today + 30));
        Check.eq(-1, t.trusted(wallet(2), today + 30));
    }

    static void testShiftDropsOldDays() {
        CsUsdcBridge.Trust t = new CsUsdcBridge.Trust();
        t.acceptReport(99, list(1), 100);
        t.shift(129);                               // day 99 is the oldest of the window 99..128
        Check.eq(1, t.trustedDays(wallet(1), 129));
        Check.isTrue(t.recentTrusted.containsKey(wallet(1)));
        t.shift(130);                               // 31 days after the report: gone
        Check.isTrue(!t.recentTrusted.containsKey(wallet(1)));
        Check.eq(0, t.reportDays);
        Check.eq(130L, t.baseDay);
        // the window: the 30 days before today
        Check.throwsPrefix("time", () -> t.acceptReport(130, list(1), 130));
        Check.throwsPrefix("time", () -> t.acceptReport(99, list(1), 130));
        Check.isTrue(t.acceptReport(100, list(1), 130));
        // time never goes back: an older today shifts nothing
        t.shift(120);
        Check.eq(130L, t.baseDay);
    }

    static void testLimit1024() {
        CsUsdcBridge.Trust t = new CsUsdcBridge.Trust();
        long today = 1000;
        for (int d = 0; d < 8; d++) {
            List<String> l = new ArrayList<>();
            for (int w = 0; w < 128; w++) {
                l.add(wallet(128 * d + w));
            }
            t.acceptReport(today - 1 - d, l, today);
        }
        Check.eq(CsUsdcBridge.MAX_RECENT_TRUSTED, t.recentTrusted.size());
        Check.throwsPrefix("limit", () -> t.acceptReport(today - 20, list(5, 2000), today));
        Check.isTrue((t.reportDays & (1 << 19)) == 0, "the refused report left no bit");
        Check.isTrue(t.acceptReport(today - 20, list(5, 6), today));     // known wallets only
        // after the window moves past the first days, room again
        t.shift(today + 23);
        Check.isTrue(t.acceptReport(today + 22, list(2000), today + 23));
    }
}
