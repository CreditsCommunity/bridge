/**
 * Mint's records and the conversion arithmetic (plan Task 20; spec §5.5b): the window of 256 over the vault's next
 * deposit id and over mintedBelow, minted once in any order, the last 256 records, the block with its deposit limit,
 * and MintParams.split (net + fee + conversion = amount; the swap fee on the budget, R2; N8; blocked).
 */
final class MintsTest {

    static final byte[] H = Keys.key(1, 0);

    static void testWindowOnceAnyOrder() {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        Check.eq("0|0", mintedText(m));
        m.check(5, 0);
        m.add(5, H, 3, 100, 0);
        Check.throwsPrefix("done", () -> m.check(5, 0));
        Check.eq("0|6", mintedText(m));
        m.check(255, 0);                              // the last id of both windows
        Check.eq("limit: window", Check.throwsPrefix("limit", () -> m.check(256, 0)));
        Check.throwsPrefix("limit", () -> m.check(300, 100));          // inside the vault's window, beyond mintedBelow + 256
        m.check(200, 0);                                               // inside both
        for (long i = 0; i < 5; i++) {
            m.add(i, H, 1, 100, 0);
        }
        Check.eq("6|6", mintedText(m));               // 0..5 minted: the watermark passes them
        m.check(256, 1000);                           // the window moved
        m.check(261, 100);                            // 255 above mintedBelow, 161 above the vault's next id
        m.check(261, 0);                              // the vault's window is 4,096, not 256
        Check.throwsPrefix("limit", () -> m.check(262, 100));          // beyond mintedBelow + 256 alone
        Check.throwsPrefix("done", () -> m.check(3, 1000));            // below the watermark
        Check.isTrue(m.done.has(2));
        Check.isTrue(!m.done.has(6));
    }

    /** 4,096 over the vault's next deposit id, on its own: mintedBelow is past it. */
    static void testWindowOverTheVaultsNextId() {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        for (long i = 0; i < 3_856; i++) {
            m.add(i, H, 1, 100, 0);
        }
        m.check(4_095, 0);                            // the last id of the view's window
        Check.eq("limit: window", Check.throwsPrefix("limit", () -> m.check(4_096, 0)));
        m.check(4_096, 1);
        Check.throwsPrefix("limit", () -> m.check(3_856 + 256, 100));  // mintedBelow + 256 on its own
    }

    static void testBlockedLimit() {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        m.blocked = true;
        m.check(255, 0);                              // no limit set yet: any id inside the window
        m.blockLimit = 7;
        m.check(6, 0);
        Check.throwsPrefix("blocked", () -> m.check(7, 0));
        Check.throwsPrefix("blocked", () -> m.check(200, 0));
        m.blocked = false;
        m.check(200, 0);                              // not blocked: the limit means nothing
    }

    static void testLast256RecordsKept() {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        for (long i = 0; i < 300; i++) {
            m.add(i, Keys.key(2, (int) i), i, 1000 + i, 0);
        }
        Check.eq(256, m.recs.size());
        Check.eq(44L, (long) m.recs.firstKey());
        Check.eq(299L, (long) m.recs.lastKey());
        Check.eq("43|2|||0||0", m.text(43));          // minted, record evicted
        Check.eq("300|0|||0||0", m.text(300));        // not minted
        Check.eq("-1|0|||0||0", m.text(-1));
        Check.eq("44|1|0x" + hex(Keys.key(2, 44)) + "|44|1044||0", m.text(44));
        m.recs.get(44L).oh = Keys.key(3, 0);
        m.recs.get(44L).om = new long[] {6};
        m.recs.get(44L).otherAll = 6;
        Check.eq("44|1|0x" + hex(Keys.key(2, 44)) + "|44|1044|0x" + hex(Keys.key(3, 0))+ "|6", m.text(44));
    }

    static void testSplitDefaults() {
        CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
        Check.eq("[97510000, 501990, 1988010]", java.util.Arrays.toString(p.split(100_000_000L, false, false)));
        Check.eq("[2891000, 50059, 58941]", java.util.Arrays.toString(p.split(3_000_000L, false, false)));
        Check.eq("[975100000, 5019900, 19880100]", java.util.Arrays.toString(p.split(1_000_000_000L, false, false)));
        Check.eq("[18949750, 101250, 999000]", java.util.Arrays.toString(p.split(20_050_000L, false, false)));
        Check.eq("[100000000, 0, 0]", java.util.Arrays.toString(p.split(100_000_000L, true, false)));
        Check.eq("[99500000, 500000, 0]", java.util.Arrays.toString(p.split(100_000_000L, false, true)));
        Check.eq("[0, 40000, 0]", java.util.Arrays.toString(p.split(40_000L, false, false)));
    }

    /** conversionMax caps the budget; conversionMin raises it only from 10 x conversionMin; the swap fee is on the budget. */
    static void testSplitCapsAndFloor() {
        CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
        p.rate = 100_000L;                             // 10 %
        p.convMax = 100_000_000L;
        p.bridgeFeeRate = 0;                           // the minimum fee alone: the conversion's figures
        long[] o = p.split(MAX, false, false);
        Check.eq(100_000_000L, o[2] + (o[1] - p.bridgeFee) );         // budget = conversion + swap = the maximum
        Check.eq(MAX, o[0] + o[1] + o[2]);
        p.convMin = 2_000_000L;
        long[] r = p.split(20_000_000L + p.bridgeFee, false, false);  // n = 20 = 10 x min: the minimum
        Check.eq(2_000_000L, r[2] + (r[1] - p.bridgeFee));
        long[] q = p.split(19_999_999L + p.bridgeFee, false, false);  // n just below: the rate alone
        Check.eq(1_999_999L, q[2] + (q[1] - p.bridgeFee));
        p.swapFee = 10_000L;                           // 1 %, rounded up
        long[] s = p.split(2_000_001L + p.bridgeFee, false, false);   // budget floor(0.1 x 2.000001) = 200,000
        Check.eq(2_000L, s[1] - p.bridgeFee);
        Check.eq(198_000L, s[2]);
        long[] t = p.split(5_000_001L + p.bridgeFee, false, false);   // budget 500,000, swap 5,000
        Check.eq(5_000L, t[1] - p.bridgeFee);
        long[] u = p.split(5_000_011L + p.bridgeFee, false, false);   // budget 500,001, swap ceil(5,000.01) = 5,001
        Check.eq(5_001L, u[1] - p.bridgeFee);
    }

    static final long MAX = 1_000_000_000_000L;

    static void testSplitSumsToAmount() {
        CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
        long[] amounts = {1, 49_999, 50_000, 50_001, 999_999, 3_000_000, 20_050_000, 999_999_999, MAX};
        for (long a : amounts) {
            for (int k = 0; k < 4; k++) {
                long[] o = p.split(a, (k & 1) != 0, (k & 2) != 0);
                Check.eq(a, o[0] + o[1] + o[2]);
                Check.isTrue(o[0] >= 0 && o[1] >= 0 && o[2] >= 0, "no negative part for " + a);
                Check.isTrue(o[1] <= 2_000_000L + a / 100 && o[2] <= 100_000_000L, "within the order's hard caps for " + a);
            }
        }
    }

    static void testText() {
        Check.eq("0.050000|5.000000|0.020000|1.000000|20.000000|0.001000|0.005000", new CsUsdcMint.MintParams().text());
    }

    private static String mintedText(CsUsdcMint.Mints m) {
        return m.done.below + "|" + m.above;
    }

    static String hex(byte[] b) {
        StringBuilder s = new StringBuilder();
        for (byte x : b) {
            s.append(String.format("%02x", x & 0xff));
        }
        return s.toString();
    }
}
