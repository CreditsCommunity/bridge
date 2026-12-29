import java.math.BigInteger;
import java.util.ArrayList;
import java.util.List;

/**
 * Tally's reward accounting at module level (plan Task 31; spec §5.9.2, §5.7.4, §7.11): the Participation of Mint and Attest
 * and the Payees of a member for the last ended epoch, the digests' own participation, `closeAccounting` (eligibility, the
 * split in parts per 10^9 with exact integer arithmetic, Payout parts of at most 64 wallets, `more` under the lazy budget),
 * the participation flag (reason 1) and the decision target (ownerShare, versions, block). The wiring is tested on the executor
 * (harness/tally/test_accounting.py). A copy of 14 members unless stated; epoch 0 is [T0, T0 + 7 days).
 */
final class AccountingTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long EPOCH = 7 * DAY;
    static final long NOW = T0 + EPOCH + 2 * DAY;      // epoch 1 is current: epoch 0 ended 2 days ago
    static final byte[] BRIDGE = Keys.key(1, 0);
    static final long PPB = 1_000_000_000L;
    static final long OWNER = 500_000L;

    static byte[] node(int i) {
        return Keys.key(2, i);
    }

    static CsUsdcRewards.Members members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return CsUsdcRewards.Members.parse(b.toString());
    }

    static CsUsdcRewards.Cert status(long seq, long id, byte[] node, int st) {
        return CsUsdcRewards.Cert.parse("RelayerStatus", seq + "|" + id + "|" + CsUsdcRewards.Enc.of(node) + "|" + st + "|"
                + CsUsdcRewards.Enc.of(Keys.key(3, (int) id)) + "|0|0", "", BRIDGE);
    }

    /** n members as Active records (id 100 + i, slot i). */
    static CsUsdcRewards.Mirror mirror(int n, long at) {
        CsUsdcRewards.Mirror m = new CsUsdcRewards.Mirror();
        for (int i = 0; i < n; i++) {
            Check.eq(1L, m.apply(status(i + 1, 100 + i, node(i), 1), T0)[0]);
        }
        return m;
    }

    static CsUsdcRewards.Budget budget() {
        return new CsUsdcRewards.Budget(50);
    }

    static CsUsdcRewards.Accounting acct(int n) {
        CsUsdcRewards.Accounting a = new CsUsdcRewards.Accounting();
        a.members(members(n), T0, true);
        return a;
    }

    static String b58(int i) {
        return CsUsdcRewards.Enc.encode(node(i));
    }

    /** `wallet:done:expected,...` of members 0..n-1 (sorted by raw key as the contract wants) with done/expected from f. */
    static String payload(int n, java.util.function.IntFunction<long[]> f) {
        List<Integer> ids = new ArrayList<>();
        for (int i = 0; i < n; i++) {
            ids.add(i);
        }
        ids.sort((x, y) -> java.util.Arrays.compareUnsigned(node(x), node(y)));
        StringBuilder b = new StringBuilder();
        for (int i : ids) {
            long[] v = f.apply(i);
            b.append(b.length() == 0 ? "" : ",").append(b58(i)).append(':').append(v[0]).append(':').append(v[1]);
        }
        return b.toString();
    }

    static CsUsdcRewards.Cert participation(long epoch, int source, String payload) {
        return CsUsdcRewards.Cert.parse("Participation", epoch + "|" + source + "|" + CsUsdcRewards.Enc.of(CsUsdcRewards.Enc.text(payload)),
                payload, BRIDGE);
    }

    static CsUsdcRewards.Cert payees(long epoch, int node, String payload) {
        return CsUsdcRewards.Cert.parse("Payees", epoch + "|" + CsUsdcRewards.Enc.of(node(node)) + "|"
                + CsUsdcRewards.Enc.of(CsUsdcRewards.Enc.text(payload)), payload, BRIDGE);
    }

    static String wallet(int tag, int i) {
        return Keys.wallet(tag, i);
    }

    /** n members all Active, every report in full, the three sources (Mint 9, Attest 5, Tally's digests 6) arrived. */
    static CsUsdcRewards.Accounting full(int n) {
        CsUsdcRewards.Accounting a = acct(n);
        CsUsdcRewards.Members m = members(n);
        a.participate(participation(0, 9, payload(n, i -> new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(n, i -> new long[] {10, 10})), 1, m);
        a.participate(participation(0, 6, payload(n, i -> new long[] {0, 0})), 1, m);
        return a;
    }

    static boolean close(CsUsdcRewards.Accounting a, int n, CsUsdcRewards.Mirror mir, CsUsdcRewards.Chan out, long now, long ownerPpm) {
        return a.close(0, now, T0, mir, members(n), budget(), out, BRIDGE, ownerPpm);
    }

    // ---- the split: exact integers ----------------------------------------------------------------

    static void testSplitIsExactAndSmallPartsStayInThePot() {
        Check.eq(java.util.Arrays.toString(new long[] {125_000_000L}),
                java.util.Arrays.toString(CsUsdcRewards.Accounting.split(125_000_000L, OWNER, new long[0], true)));
        long[] p = CsUsdcRewards.Accounting.split(125_000_000L, OWNER, new long[] {75, 25}, true);   // owner 62.5M, rest 62.5M: 3 : 1
        Check.eq(java.util.Arrays.toString(new long[] {62_500_000L, 46_875_000L, 15_625_000L}), java.util.Arrays.toString(p));
        // a payee part below 1,000,000 ppb goes to nobody: it stays in the pot, not at csReturn (review F2 M-2)
        p = CsUsdcRewards.Accounting.split(100_000_000L, OWNER, new long[] {1_000_000L, 1}, true);
        Check.eq(49_999_950L, p[1]);                                               // 50,000,000 x 1,000,000 / 1,000,001
        Check.eq(0L, p[2]);                                                        // 49 ppb: nobody's
        Check.eq(50_000_001L, p[0]);                                               // the owner's half and the rounding (1)
        Check.eq(100_000_000L - 49L, p[0] + p[1] + p[2]);
        // the rounding of the payees' split goes to csReturn
        p = CsUsdcRewards.Accounting.split(10_000_000L, OWNER, new long[] {1, 1, 1}, true);
        Check.eq(10_000_000L, p[0] + p[1] + p[2] + p[3]);
        Check.eq(1_666_666L, p[1]);
        Check.eq(5_000_002L, p[0]);
        // sixteen equal payees of a small share: every part is below the floor, the operator gets its share and nothing more
        long[] eq = new long[16];
        java.util.Arrays.fill(eq, 1_000L);
        p = CsUsdcRewards.Accounting.split(PPB / 32, OWNER, eq, true);              // 31,250,000: rest 15,625,000, 976,562 each
        Check.eq(15_625_000L + 8L, p[0]);                                          // 15,625,000 - 16 x 976,562 = 8 of rounding
        for (int i = 1; i <= 16; i++) {
            Check.eq(0L, p[i]);
        }
        p = CsUsdcRewards.Accounting.split(PPB / 13, 800_000L, eq, true);           // at 0.8 the floor bites from 13 eligible
        Check.eq(61_538_460L + 8L, p[0]);                                          // rest 15,384,616 = 16 x 961,538 + 8
        // the widest amounts: 16 payees of 10^12 whole CS and a share of 10^9: no overflow, the sum is the share
        long[] big = new long[16];
        java.util.Arrays.fill(big, 1_000_000_000_000L);
        p = CsUsdcRewards.Accounting.split(PPB, 500_000L, big, true);
        long sum = 0;
        for (long x : p) {
            sum += x;
        }
        Check.eq(PPB, sum);
        Check.eq(500_000_000L, p[0]);                                              // the owner half; 5e8 = 16 x 31,250,000 exactly
        Check.eq(31_250_000L, p[16]);
    }

    /** A member without a Payees list is paid its ownerShare only; an empty list is a list (review F3-2). */
    static void testMemberWithoutAListIsPaidItsOwnerShareOnly() {
        Check.eq("[62500000]", java.util.Arrays.toString(CsUsdcRewards.Accounting.split(125_000_000L, OWNER, new long[0], false)));
        Check.eq("[100000000]", java.util.Arrays.toString(CsUsdcRewards.Accounting.split(125_000_000L, 800_000L, new long[0], false)));
        Check.eq("[125000000]", java.util.Arrays.toString(CsUsdcRewards.Accounting.split(125_000_000L, OWNER, new long[0], true)));
        // at the close: member 0 sent a list, member 1 an empty one, member 2 none
        CsUsdcRewards.Accounting a = full(3);
        CsUsdcRewards.Members m = members(3);
        a.payees(payees(0, 0, wallet(6, 1) + ":5"), 1, m);
        a.payees(payees(0, 1, ""), 1, m);
        Check.isTrue(a.close(0, NOW, T0, mirror(3, T0), m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        Check.eq(166_666_666L, partOf(a, CsUsdcRewards.Enc.encode(Keys.key(3, 100))));
        Check.eq(166_666_667L, partOf(a, wallet(6, 1)));
        Check.eq(333_333_333L, partOf(a, CsUsdcRewards.Enc.encode(Keys.key(3, 101))));   // no delegators: the whole share
        Check.eq(166_666_666L, partOf(a, CsUsdcRewards.Enc.encode(Keys.key(3, 102))));   // no list: the rest stays in the pot
    }

    /** The parts never exceed the share; what is missing is exactly the payee parts below the floor (and the rest of an unlisted member). */
    static void testSplitNeverPaysMoreThanTheShare() {
        java.util.Random r = new java.util.Random(31);
        for (int k = 0; k < 2000; k++) {
            long share = 1 + (long) (r.nextDouble() * PPB);
            long owner = 500_000 + r.nextInt(300_001);
            int m = r.nextInt(17);
            long[] amounts = new long[m];
            BigInteger total = BigInteger.ZERO;
            for (int i = 0; i < m; i++) {
                amounts[i] = 1 + (long) (r.nextDouble() * 1_000_000_000_000L);
                total = total.add(BigInteger.valueOf(amounts[i]));
            }
            long[] p = CsUsdcRewards.Accounting.split(share, owner, amounts, true);
            long rest = share - share * owner / 1_000_000L;
            BigInteger sum = BigInteger.ZERO;
            BigInteger dropped = BigInteger.ZERO;
            for (int i = 0; i < p.length; i++) {
                Check.isTrue(p[i] >= 0);
                sum = sum.add(BigInteger.valueOf(p[i]));
                if (i > 0) {
                    BigInteger exact = BigInteger.valueOf(rest).multiply(BigInteger.valueOf(amounts[i - 1])).divide(total);
                    Check.isTrue(p[i] == 0 || p[i] >= CsUsdcRewards.Accounting.MIN_PPB);
                    Check.isTrue(p[i] == 0 ? exact.longValue() < CsUsdcRewards.Accounting.MIN_PPB : exact.longValue() == p[i]);
                    dropped = dropped.add(p[i] == 0 ? exact : BigInteger.ZERO);
                }
            }
            Check.eq(BigInteger.valueOf(share), sum.add(dropped));
            Check.eq(share - rest, CsUsdcRewards.Accounting.split(share, owner, new long[0], false)[0]);
        }
    }

    /** The part of `wallet` in part 0 of epoch 0's payout (0 when absent). */
    static long partOf(CsUsdcRewards.Accounting a, String wallet) {
        for (String e : payoutPayload(a, 0, 0).split(",")) {
            if (e.startsWith(wallet + ":")) {
                return Long.parseLong(e.substring(e.indexOf(':') + 1));
            }
        }
        return 0L;
    }

    /** Epoch 0 of 3 members closed with ownerPpm now, member 0 with one payee: that payee's part. */
    static long payeeAfter(java.util.function.Consumer<CsUsdcRewards.Accounting> changes, long ownerPpm) {
        CsUsdcRewards.Accounting a = full(3);
        a.payees(payees(0, 0, wallet(6, 1) + ":5"), 1, members(3));
        changes.accept(a);
        Check.isTrue(a.close(0, NOW, T0, mirror(3, T0), members(3), budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, ownerPpm));
        return partOf(a, wallet(6, 1));
    }

    /** An epoch is split with the ownerShare in force at its end: a change made after it does not reach back (review F2 M-1). */
    static void testEpochIsSplitWithTheShareAtItsEnd() {
        long half = 333_333_333L - 166_666_666L;                                    // the payees' part at 0.5
        long fifth = 333_333_333L - 266_666_666L;                                   // at 0.8
        Check.eq(fifth, payeeAfter(a -> { }, 800_000L));                            // no change recorded: the value of now
        // raised to 0.8 one day after the epoch ended: the epoch keeps 0.5
        Check.eq(half, payeeAfter(a -> a.shareChanged(500_000L, T0 + EPOCH + DAY, T0), 800_000L));
        Check.eq(half, payeeAfter(a -> a.shareChanged(500_000L, T0 + EPOCH, T0), 800_000L));         // at the end exactly: the next epoch's
        // the change came into force inside the epoch: it counts
        Check.eq(fifth, payeeAfter(a -> a.shareChanged(500_000L, T0 + EPOCH - 1, T0), 800_000L));
        // two changes after the end: the value before the first one
        Check.eq(half, payeeAfter(a -> {
            a.shareChanged(500_000L, T0 + EPOCH + 1, T0);
            a.shareChanged(600_000L, T0 + EPOCH + DAY, T0);
        }, 800_000L));
        // a cut after the end does not reach back either
        Check.eq(fifth, payeeAfter(a -> a.shareChanged(800_000L, T0 + EPOCH + DAY, T0), 500_000L));
    }

    // ---- Participation and Payees --------------------------------------------------------------

    static void testParticipationRules() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        String p = payload(14, i -> new long[] {8, 10});
        Check.throwsPrefix("state", () -> a.participate(participation(0, 1, p), 1, m));        // Token is no source
        Check.throwsPrefix("state", () -> a.participate(participation(0, 0, p), 1, m));
        Check.throwsPrefix("time", () -> a.participate(participation(1, 9, p), 1, m));         // the epoch has not ended
        Check.throwsPrefix("time", () -> a.participate(participation(0, 9, p), 2, m));         // too old: only the last ended epoch
        Check.throwsPrefix("time", () -> a.participate(participation(Long.MAX_VALUE, 9, p), 1, m));
        String[] bad = {"", "x", b58(0) + ":1", b58(0) + ":1:x", b58(0) + ":01:2", b58(0) + ":1:2," + b58(0) + ":1:2",
            b58(0) + ":-1:2", b58(0) + ":1000000000001:2", b58(0) + ":1:1000000000001"};
        for (String s : bad) {
            Check.throwsPrefix("mismatch", () -> a.participate(participation(0, 9, s), 1, m));
        }
        Check.eq("applied", a.participate(participation(0, 9, p), 1, m));
        Check.throwsPrefix("done", () -> a.participate(participation(0, 9, p), 1, m));        // (epoch, source) once
        Check.eq("applied", a.participate(participation(0, 5, payload(14, i -> new long[] {5, 10})), 1, m));
        Check.eq(3, a.ep(0).sources);
        Check.eq("applied", a.participate(participation(0, 6, payload(14, i -> new long[] {2, 2})), 1, m));   // Tally's digests: the third source
        Check.eq(7, a.ep(0).sources);
        long[] w = a.ep(0).part.get(b58(3));
        Check.eq(15L, w[0]);
        Check.eq(22L, w[1]);                                                                   // the sources add up
        Check.throwsPrefix("state", () -> a.participate(participation(0, 8, p), 1, m));
        Check.throwsPrefix("state", () -> a.participate(participation(0, 7, p), 1, m));
        // a wallet outside the copy is not kept; 64 entries are the most
        CsUsdcRewards.Accounting b = acct(14);
        List<byte[]> keys = new ArrayList<>();
        for (int i = 0; i < 14; i++) {
            keys.add(node(i));
        }
        keys.add(Keys.key(8, 1));
        keys.sort(java.util.Arrays::compareUnsigned);
        StringBuilder sb = new StringBuilder();
        for (byte[] k : keys) {
            sb.append(sb.length() == 0 ? "" : ",").append(CsUsdcRewards.Enc.encode(k)).append(":1:1");
        }
        Check.eq("applied", b.participate(participation(0, 9, sb.toString()), 1, m));
        Check.eq(14, b.ep(0).part.size());
        Check.isTrue(!b.ep(0).part.containsKey(CsUsdcRewards.Enc.encode(Keys.key(8, 1))));
    }

    /**
     * Attest can certify done above expected (a member that attests on both boundary days of an epoch): each entry's done
     * is clamped to its expected, never refusing the certificate, and the other entries count as they are.
     */
    static void testDoneAboveExpectedIsClampedPerEntry() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        String p = payload(14, i -> i == 0 ? new long[] {8, 7} : i == 1 ? new long[] {1, 0} : new long[] {5, 10});
        Check.eq("applied", a.participate(participation(0, 5, p), 1, m));
        Check.eq(java.util.Arrays.toString(new long[] {7, 7}), java.util.Arrays.toString(a.ep(0).part.get(b58(0))));
        Check.eq(java.util.Arrays.toString(new long[] {0, 0}), java.util.Arrays.toString(a.ep(0).part.get(b58(1))));
        Check.eq(java.util.Arrays.toString(new long[] {5, 10}), java.util.Arrays.toString(a.ep(0).part.get(b58(2))));
        // the clamp is per source: an excess of one source never covers another's misses
        Check.eq("applied", a.participate(participation(0, 9, payload(14, i -> new long[] {0, 3})), 1, m));
        Check.eq(java.util.Arrays.toString(new long[] {7, 10}), java.util.Arrays.toString(a.ep(0).part.get(b58(0))));
    }

    static void testParticipationAfterTheCloseIsDone() {
        CsUsdcRewards.Accounting a = full(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(close(a, 14, mir, out, NOW, OWNER));
        Check.throwsPrefix("done", () -> a.participate(participation(0, 9, payload(14, i -> new long[] {1, 1})), 1, members(14)));
        Check.throwsPrefix("done", () -> a.payees(payees(0, 1, ""), 1, members(14)));
    }

    static void testPayeesRules() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        String w1 = wallet(7, 1);
        String w2 = wallet(7, 2);
        String sorted = java.util.Arrays.compareUnsigned(Keys.key(7, 1), Keys.key(7, 2)) < 0 ? w1 : w2;
        String other = sorted.equals(w1) ? w2 : w1;
        Check.eq("applied", a.payees(payees(0, 0, sorted + ":300," + other + ":100"), 1, m));
        Check.throwsPrefix("done", () -> a.payees(payees(0, 0, sorted + ":300," + other + ":100"), 1, m));   // (epoch, node) once
        Check.throwsPrefix("time", () -> a.payees(payees(1, 1, ""), 1, m));
        Check.throwsPrefix("time", () -> a.payees(payees(0, 1, ""), 2, m));
        Check.throwsPrefix("not relayer", () -> a.payees(CsUsdcRewards.Cert.parse("Payees", "0|" + CsUsdcRewards.Enc.of(Keys.key(9, 9)) + "|"
                + CsUsdcRewards.Enc.of(CsUsdcRewards.Enc.text("")), "", BRIDGE), 1, m));
        Check.throwsPrefix("mismatch", () -> a.payees(payees(0, 1, other + ":100," + sorted + ":300"), 1, m));  // amount descending
        Check.throwsPrefix("mismatch", () -> a.payees(payees(0, 2, sorted + ":0"), 1, m));
        Check.throwsPrefix("mismatch", () -> a.payees(payees(0, 2, sorted + ":1000000000001"), 1, m));
        Check.throwsPrefix("mismatch", () -> a.payees(payees(0, 2, sorted + ":1," + sorted + ":1"), 1, m));
        Check.throwsPrefix("mismatch", () -> a.payees(payees(0, 2, "notawallet:1"), 1, m));
        // 16 payees are accepted (equal amounts by key), the 17th is `limit`
        List<String> ws = new ArrayList<>();
        for (int i = 0; i < 17; i++) {
            ws.add(Keys.wallet(6, i));
        }
        ws.sort((x, y) -> java.util.Arrays.compareUnsigned(CsUsdcRewards.Enc.key(x), CsUsdcRewards.Enc.key(y)));
        Check.eq("applied", a.payees(payees(0, 3, String.join(":5,", ws.subList(0, 16)) + ":5"), 1, m));
        Check.throwsPrefix("limit", () -> a.payees(payees(0, 4, String.join(":5,", ws) + ":5"), 1, m));
        Check.eq(2, a.ep(0).payees.size());
    }

    // ---- closeAccounting -------------------------------------------------------------------------

    static void testCloseNeedsAllThreeSourcesOrTwoDays() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        long endOfEpoch0 = T0 + EPOCH;
        Check.throwsPrefix("time", () -> close(a, 14, mir, out, endOfEpoch0 - 1, OWNER));        // not ended
        Check.throwsPrefix("time", () -> a.close(0, endOfEpoch0 + DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));   // no source, a day: wait
        a.participate(participation(0, 9, payload(14, i -> new long[] {10, 10})), 1, m);
        Check.throwsPrefix("time", () -> a.close(0, endOfEpoch0 + DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));   // one source of three: wait
        // two days after the epoch end: what arrived
        Check.isTrue(a.close(0, endOfEpoch0 + 2 * DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(1L, a.closed.contains(0L) ? 1L : 0L);
        Check.throwsPrefix("done", () -> a.close(0, endOfEpoch0 + 2 * DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));
    }

    /** All three sources in but one eligible member's Payees missing: no early close; at the epoch end + WAIT_MS it closes (that member's share goes to its csReturn); with every Payees in, the early close works. */
    static void testEarlyCloseWaitsForEligiblePayees() {
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        long end = T0 + EPOCH;
        CsUsdcRewards.Accounting a = full(14);
        for (int i = 0; i < 13; i++) {                                   // member 13 has not sent its Payees
            a.payees(payees(0, i, wallet(7, i) + ":5"), 1, m);
        }
        Check.throwsPrefix("time", () -> a.close(0, end, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        Check.throwsPrefix("time", () -> a.close(0, end + 2 * DAY - 1, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, end + 2 * DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(14, a.eligibleCount);
        // all Payees in: at once, at the epoch end
        CsUsdcRewards.Accounting b = full(14);
        for (int i = 0; i < 14; i++) {
            b.payees(payees(0, i, wallet(7, i) + ":5"), 1, m);
        }
        Check.isTrue(b.close(0, end, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        // a member that is not eligible (below 80 %) is not waited for
        CsUsdcRewards.Accounting c = acct(14);
        c.participate(participation(0, 9, payload(14, i -> i == 13 ? new long[] {1, 10} : new long[] {10, 10})), 1, m);
        c.participate(participation(0, 5, payload(14, i -> new long[] {10, 10})), 1, m);
        c.participate(participation(0, 6, payload(14, i -> new long[] {0, 0})), 1, m);
        for (int i = 0; i < 13; i++) {
            c.payees(payees(0, i, wallet(7, i) + ":5"), 1, m);
        }
        Check.isTrue(c.close(0, end, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
    }

    static void testEligibleWholeEpochAnd80Percent() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        // member 13 joined during the epoch
        a.joined.put(b58(13), T0 + DAY);
        // done / expected: 0 and 1 exactly 80 %, 2 below, 3 nothing expected, the rest full
        a.participate(participation(0, 9, payload(14, i -> i == 0 || i == 1 ? new long[] {8, 10} : i == 2 ? new long[] {79, 100}
                : i == 3 ? new long[] {0, 0} : new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(14, i -> new long[] {0, 0})), 1, m);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        // eligible: all but member 2 and member 13: 12 members, 83,333,333 ppb each; no Payees list: the owner's half to csReturn
        Check.eq(12, a.eligibleCount);
        Check.eq(1L, out.count);
        String payout = a.payout(0, 0, BRIDGE);
        Check.isTrue(payout.contains("\"epoch\":0,\"part\":0"));
        long total = 0;
        for (String e : payoutPayload(a, 0, 0).split(",")) {
            Check.eq(41_666_666L, Long.parseLong(e.substring(e.indexOf(':') + 1)));
            total += 41_666_666L;
        }
        Check.eq(12 * 41_666_666L, total);
        Check.isTrue(!payoutPayload(a, 0, 0).contains(CsUsdcRewards.Enc.encode(Keys.key(3, 102))));    // member 2's csReturn
        Check.isTrue(!payoutPayload(a, 0, 0).contains(CsUsdcRewards.Enc.encode(Keys.key(3, 113))));    // member 13's
    }

    /** The payload of part j of epoch as recorded: the `payload` of getPayout. */
    static String payoutPayload(CsUsdcRewards.Accounting a, long epoch, int part) {
        String j = a.payout(epoch, part, BRIDGE);
        int i = j.indexOf("\"payload\":\"") + 11;
        return j.substring(i, j.indexOf('"', i));
    }

    static void testInactiveOrUnknownMembersAreNotEligible() {
        CsUsdcRewards.Accounting a = full(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        Check.eq(1L, mir.apply(status(900, 100, node(0), 2), T0)[0]);   // 0 Inactive
        mir.recs[1] = null;                                                                          // 1 gone from the mirror
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, members(14), budget(), out, BRIDGE, OWNER));
        Check.eq(12, a.eligibleCount);
        // the unassigned rest is not redistributed: 12 x the owner's half of floor(1e9 / 12) (no lists), the remainder is nobody's
        long sum = 0;
        for (String e : payoutPayload(a, 0, 0).split(",")) {
            sum += Long.parseLong(e.substring(e.indexOf(':') + 1));
        }
        Check.eq(12 * (PPB / 12 / 2), sum);
    }

    static void testOwnerShareGoesToCsReturnFromTheStatusAndTheRestProRata() {
        CsUsdcRewards.Accounting a = full(3);
        CsUsdcRewards.Mirror mir = mirror(3, T0);
        CsUsdcRewards.Members m = members(3);
        String pa = wallet(6, 1);
        String pb = wallet(6, 2);
        boolean aFirst = java.util.Arrays.compareUnsigned(Keys.key(6, 1), Keys.key(6, 2)) < 0;
        String list = aFirst ? pa + ":3," + pb + ":1" : pb + ":3," + pa + ":1";   // 3 : 1 (equal-amount ties are by key: amounts differ here)
        String big = aFirst ? pa : pb;
        String small = aFirst ? pb : pa;
        a.payees(payees(0, 0, big + ":3," + small + ":1"), 1, m);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        // share = 333,333,333; owner 166,666,666 to csReturn of relayer 100; rest 166,666,667 split 3 : 1 = 125,000,000 / 41,666,666
        java.util.Map<String, Long> got = new java.util.TreeMap<>();
        for (String e : payoutPayload(a, 0, 0).split(",")) {
            got.put(e.substring(0, e.indexOf(':')), Long.parseLong(e.substring(e.indexOf(':') + 1)));
        }
        String cs0 = CsUsdcRewards.Enc.encode(Keys.key(3, 100));
        Check.eq(166_666_666L + 1L, got.get(cs0));                                 // owner + the rounding of the payees (1)
        Check.eq(125_000_000L, got.get(big));
        Check.eq(41_666_666L, got.get(small));
        Check.eq(166_666_666L, got.get(CsUsdcRewards.Enc.encode(Keys.key(3, 101))));   // no Payees list: the owner's share only
        Check.eq(166_666_666L, got.get(CsUsdcRewards.Enc.encode(Keys.key(3, 102))));
        long sum = 0;
        for (long v : got.values()) {
            sum += v;
        }
        Check.eq(333_333_333L + 2 * 166_666_666L, sum);
    }

    static void testSmallPartsArePaidToNobody() {
        CsUsdcRewards.Accounting a = full(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Members m = members(14);
        String big = wallet(6, 1);
        String dust = wallet(6, 2);
        boolean bigFirst = true;
        // share 71,428,571; rest 35,714,286: 1 : 1,000,000,000,000 gives the second wallet everything but < 1,000,000 ppb for the first
        a.payees(payees(0, 0, dust + ":1000000000000," + big + ":1"), 1, m);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.isTrue(!payoutPayload(a, 0, 0).contains(big + ":"));
        Check.isTrue(payoutPayload(a, 0, 0).contains(dust + ":"));
    }

    static void testPartsAreAtMost64WalletsAndSumAtMost1e9() {
        // 30 of the 64 eligible (the rest report 0 of 10): a share of 33,333,333 leaves each of 16 payees 1,041,666 (above the 10^6 floor)
        CsUsdcRewards.Accounting a = acct(64);
        CsUsdcRewards.Mirror mir = mirror(64, T0);
        CsUsdcRewards.Members m = members(64);
        a.participate(participation(0, 9, payload(64, i -> i < 30 ? new long[] {10, 10} : new long[] {0, 10})), 1, m);
        a.participate(participation(0, 5, payload(64, i -> new long[] {0, 0})), 1, m);
        for (int i = 0; i < 64; i++) {
            List<String> ws = new ArrayList<>();
            for (int k = 0; k < 16; k++) {
                ws.add(Keys.wallet(6, 100 * i + k));
            }
            ws.sort((x, y) -> java.util.Arrays.compareUnsigned(CsUsdcRewards.Enc.key(x), CsUsdcRewards.Enc.key(y)));
            a.payees(payees(0, i, String.join(":7,", ws) + ":7"), 1, m);
        }
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        CsUsdcRewards.Budget b = budget();
        int calls = 0;
        boolean done = false;
        while (!done) {                                                              // 1 + 64 + 30 + 8 + 1 updates: three calls of 50
            done = a.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(50), out, BRIDGE, OWNER);
            Check.isTrue(++calls < 10);
        }
        Check.isTrue(calls >= 3);
        Check.eq(30 * 17, a.planEntries());                                           // 30 eligible, 510 wallets
        Check.eq(8, a.emitted);
        Check.eq(8L, out.count);
        long total = 0;
        java.util.TreeSet<String> seen = new java.util.TreeSet<>();
        for (int j = 0; j < 8; j++) {
            String[] es = payoutPayload(a, 0, j).split(",");
            Check.isTrue(es.length <= 64);
            Check.isTrue(j == 7 ? es.length == 62 : es.length == 64);
            for (String e : es) {
                Check.isTrue(seen.add(e.substring(0, e.indexOf(':'))));              // a wallet is in one part, once
                total += Long.parseLong(e.substring(e.indexOf(':') + 1));
            }
        }
        Check.isTrue(total <= PPB);
        Check.eq(30 * (PPB / 30), total);
        // the record of a part is the Payout certificate: key epoch:part, hashStruct of its fields and payload
        CsUsdcRewards.Chan want = new CsUsdcRewards.Chan("payouts");
        for (int j = 0; j < 8; j++) {
            String pl = payoutPayload(a, 0, j);
            CsUsdcRewards.Cert c = CsUsdcRewards.Cert.parse("Payout", "0|" + j + "|" + CsUsdcRewards.Enc.of(CsUsdcRewards.Enc.text(pl)), pl, BRIDGE);
            want.add("0:" + j, CsUsdcRewards.Cert.hashStruct(c));
        }
        Check.eq(CsUsdcRewards.Enc.of(want.acc), CsUsdcRewards.Enc.of(out.acc));
    }

    static void testCloseResumesWithoutDoublePaying() {
        CsUsdcRewards.Accounting a = full(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(!a.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(5), out, BRIDGE, OWNER));      // more
        Check.eq(0L, out.count);
        Check.throwsPrefix("state", () -> a.participate(participation(0, 9, "x"), 1, m));                // closing: nothing changes
        Check.isTrue(!a.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(10), out, BRIDGE, OWNER + 100_000));  // the snapshot stays
        Check.isTrue(a.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(50), out, BRIDGE, OWNER));
        Check.eq(1L, out.count);
        long ownerPart = 0;
        for (String e : payoutPayload(a, 0, 0).split(",")) {
            ownerPart += Long.parseLong(e.substring(e.indexOf(':') + 1));
        }
        Check.eq(14 * (PPB / 14 / 2), ownerPart);                                  // the snapshot of 50 %, no lists
        Check.throwsPrefix("done", () -> a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(1L, out.count);
        // without budget nothing changes at all
        CsUsdcRewards.Accounting b = full(14);
        Check.isTrue(!b.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(0), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        Check.eq(0, b.eligibleCount);
    }

    static void testOneEpochClosesAtATimeAndNoneTwice() {
        CsUsdcRewards.Accounting a = full(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(!a.close(0, NOW, T0, mir, m, new CsUsdcRewards.Budget(3), out, BRIDGE, OWNER));
        Check.throwsPrefix("time", () -> a.close(1, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));      // epoch 1 has not ended
        // a week later epoch 0 is out of the window, but its close in progress may finish
        long later = NOW + EPOCH;
        a.prune(2);
        Check.isTrue(a.close(0, later, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(1L, out.count);
        // and once pruned (a replay after the data is gone) it is refused, never paid again
        a.prune(5);
        Check.throwsPrefix("time", () -> a.close(0, later + 3 * EPOCH, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(1L, out.count);
        Check.throwsPrefix("time", () -> a.participate(participation(0, 9, "x"), 5, m));
    }

    static void testReCreatedRecordDoesNotShedOrDoubleCount() {
        // a freed slot forgets its last totals and wish; the wallet's participation of the epoch is by wallet, not by slot
        CsUsdcRewards.Accounting a = full(14);
        a.prevD[3] = 5;
        a.free(3);
        Check.eq(0L, a.prevD[3]);
        Check.eq(20L, a.ep(0).part.get(b58(3))[0]);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, members(14), budget(), out, BRIDGE, OWNER));
        Check.eq(1L, out.count);
        // the whole epoch is paid once: a second wallet entry of the same csReturn would be summed in one entry
        String p = payoutPayload(a, 0, 0);
        Check.eq(14, p.split(",").length);
    }

    // ---- Tally's digest participation (source 6) counts in the 80 % rule ---------------------------------

    static void testDigestParticipationOfSource6CountsInTheRule() {
        CsUsdcRewards.Accounting a = acct(14);
        CsUsdcRewards.Members m = members(14);
        CsUsdcRewards.Mirror mir = mirror(14, T0);
        a.participate(participation(0, 9, payload(14, i -> new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(14, i -> new long[] {0, 0})), 1, m);
        // member 0 missed its digests: 10 of 10 plus 0 of 40 is 20 of 50 (40 %); member 1 did them: 10 + 38 of 50
        a.participate(participation(0, 6, payload(14, i -> i == 0 ? new long[] {0, 40} : i == 1 ? new long[] {38, 40} : new long[] {40, 40})), 1, m);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        Check.eq(13, a.eligibleCount);
        Check.isTrue(!payoutPayload(a, 0, 0).contains(CsUsdcRewards.Enc.encode(Keys.key(3, 100))));
        Check.isTrue(payoutPayload(a, 0, 0).contains(CsUsdcRewards.Enc.encode(Keys.key(3, 101))));
    }

    // ---- the participation flag (reason 1) ------------------------------------------------------------

    // ---- fix round 1: no zero line, exact ratios, done <= expected ----------------------------------------

    /** A payee below the floor gets no line (Exchange refuses a `:0` entry for the whole part). */
    static void testDustPayeeEmitsNoZeroLine() {
        CsUsdcRewards.Accounting a = full(3);
        CsUsdcRewards.Members m = members(3);
        CsUsdcRewards.Mirror mir = mirror(3, T0);
        for (int i = 0; i < 3; i++) {
            String big = wallet(7, i);
            String dust = wallet(8, i);
            a.payees(payees(0, i, big + ":1000000000000," + dust + ":1"), 1, m);
        }
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        long sum = 0L;
        String text = payoutPayload(a, 0, 0);
        for (String e : text.split(",")) {
            Check.isTrue(e.matches("[A-Za-z0-9]+:[1-9][0-9]{0,9}"), e);
            sum += Long.parseLong(e.substring(e.indexOf(':') + 1));
        }
        Check.eq(6, text.split(",").length);                                              // three csReturns and three payees
        Check.eq(3L * (PPB / 3), sum);
    }

    /** Two ratios the same as doubles but different exactly: the lower one is wished first, whatever its slot. */
    static void testWishRatioIsExactBeyondDoublePrecision() {
        CsUsdcRewards.Accounting a = acct(4);
        CsUsdcRewards.Members m = members(4);
        CsUsdcRewards.Mirror mir = mirror(4, T0);          // T = 3: 4 Active, floor 3: one may go
        a.participate(participation(0, 9, payload(4, i -> i == 1 ? new long[] {499999999999L, 999999999999L}
                : i == 3 ? new long[] {499999999998L, 999999999997L} : new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(4, i -> new long[] {0, 0})), 1, m);
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        Check.eq(0b1000L, a.wantLow);
    }

    /** 80 % exactly is eligible, one unit below is not, at 10^12 expected (the products do not fit a double). */
    static void testEightyPercentBoundaryAtTheLargestCounts() {
        CsUsdcRewards.Accounting a = acct(3);
        CsUsdcRewards.Members m = members(3);
        CsUsdcRewards.Mirror mir = mirror(3, T0);
        a.participate(participation(0, 9, payload(3, i -> i == 0 ? new long[] {800_000_000_000L, 1_000_000_000_000L}
                : i == 1 ? new long[] {799_999_999_999L, 1_000_000_000_000L} : new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(3, i -> new long[] {0, 0})), 1, m);
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), new CsUsdcRewards.Chan("payouts"), BRIDGE, OWNER));
        Check.eq(2, a.eligibleCount);
    }

    static void testLowParticipationFlagFloorLowestFirstAndRecovery() {
        CsUsdcRewards.Accounting a = acct(5);
        CsUsdcRewards.Members m = members(5);
        CsUsdcRewards.Mirror mir = mirror(5, T0);
        // done / expected: 0: 1/10, 1: 4/10, 2: 0/10, the rest full. floor = max(3, T = 3) = 3 of 5 Active stay
        a.participate(participation(0, 9, payload(5, i -> i == 0 ? new long[] {1, 10} : i == 1 ? new long[] {4, 10}
                : i == 2 ? new long[] {0, 10} : new long[] {10, 10})), 1, m);
        a.participate(participation(0, 5, payload(5, i -> new long[] {0, 0})), 1, m);
        CsUsdcRewards.Chan out = new CsUsdcRewards.Chan("payouts");
        Check.isTrue(a.close(0, NOW, T0, mir, m, budget(), out, BRIDGE, OWNER));
        // three are low; only two may go (5 Active, floor 3): the lowest ratios, 2 (0 %) and 0 (10 %); 1 (40 %) stays
        Check.eq(0b00101L, a.wantLow);
        // the next epoch: member 0 recovered, 1 and 2 stay low; the flag of 0 clears, a flagged one that is still low keeps it
        a.prune(2);
        a.participate(participation(1, 9, payload(5, i -> i == 0 ? new long[] {10, 10} : i == 1 ? new long[] {1, 10}
                : i == 2 ? new long[] {0, 10} : new long[] {10, 10})), 2, m);
        a.participate(participation(1, 5, payload(5, i -> new long[] {0, 0})), 2, m);
        Check.isTrue(a.close(1, T0 + 2 * EPOCH + 2 * DAY, T0, mir, m, budget(), out, BRIDGE, OWNER));
        // two epochs together: 0 is 11/20 (not low), 1 is 5/20 (low), 2 is 0/20 (low)
        Check.eq(0b00110L, a.wantLow);
    }

    static void testParticipationFlagWaitsForRoomAndOffWhenNotWanted() {
        CsUsdcRewards.Accounting a = acct(5);
        CsUsdcRewards.Mirror mir = mirror(5, T0);
        CsUsdcRewards.Flags f = new CsUsdcRewards.Flags(CsUsdcRewards.Accounting.SOURCE);
        CsUsdcRewards.Chan c = new CsUsdcRewards.Chan("flags.tally");
        for (int i = 0; i < CsUsdcRewards.Flags.MAX; i++) {                              // a full table of flags that are on
            f.set(Keys.key(9, i), 4, true, T0);
        }
        a.wantLow = 0b10L;
        a.flagWork(f, c, BRIDGE, mir, T0 + 40 * DAY, budget());                         // no room: waits, nothing throws
        Check.eq(0L, c.count);
        f.set(Keys.key(9, 0), 4, false, T0 + 40 * DAY);
        a.flagWork(f, c, BRIDGE, mir, T0 + 71 * DAY + 1, budget());                     // room: raised
        Check.eq(1L, c.count);
        Check.eq("1", f.text(node(1), 1).split("\\|")[1]);
        CsUsdcRewards.Flags g = new CsUsdcRewards.Flags(CsUsdcRewards.Accounting.SOURCE);
        CsUsdcRewards.Chan d = new CsUsdcRewards.Chan("flags.tally");
        a.wantLow = 0b10L;
        a.flagWork(g, d, BRIDGE, mir, T0, new CsUsdcRewards.Budget(0));                   // charged: nothing without budget
        Check.eq(0L, d.count);
        a.flagWork(g, d, BRIDGE, mir, T0, budget());
        Check.eq(1L, d.count);
        a.wantLow = 0L;                                                                  // recovered
        a.flagWork(g, d, BRIDGE, mir, T0 + 1, budget());
        Check.eq("2|0|" + (T0 + 1), g.text(node(1), 1));
        a.wantLow = 0b10L;
        mir.recs[1] = null;                                                              // the record is gone: no flag outlives it
        a.flagWork(g, d, BRIDGE, mir, T0 + 2, budget());
        Check.eq("2|0|" + (T0 + 1), g.text(node(1), 1));
    }

    // ---- the decision target --------------------------------------------------------------------

    /** Whether version v is admitted at now (the policy's own method is pruned: Rewards checks no version). */
    static boolean adm(CsUsdcRewards.RewardsPolicy p, String v, long now) {
        Long r = p.versions.get(v);
        return r != null && now < r;
    }

    static void testPolicyOwnerShareCapRiskAndBlock() {
        CsUsdcRewards.RewardsPolicy p = new CsUsdcRewards.RewardsPolicy();
        Check.eq(500_000L, p.ownerPpm);
        Check.eq(CsUsdcRewards.Decisions.RISK_NOW, p.risk(9, "", ""));
        Check.eq(CsUsdcRewards.Decisions.RISK_RAISE, p.risk(1, "ownerShare", "0.6"));       // more to the owners: held 7 days
        Check.eq(CsUsdcRewards.Decisions.RISK_LOWER, p.risk(1, "ownerShare", "0.5"));
        Check.eq(CsUsdcRewards.Decisions.RISK_NOW, p.risk(2, "9.0.0", ""));
        Check.eq(-1, p.risk(1, "delegationMin", "600000"));                                // not Tally's key
        Check.eq(-1, p.risk(5, "ownerShare", "0.6"));
        p.risk(1, "ownerShare", "0.8");                                                     // 50 % to 80 %, both included
        Check.throwsPrefix("cap", () -> p.risk(1, "ownerShare", "0.800001"));
        Check.throwsPrefix("cap", () -> p.risk(1, "ownerShare", "1"));
        Check.throwsPrefix("cap", () -> p.risk(1, "ownerShare", "0.499999"));
        Check.throwsPrefix("cap", () -> p.risk(1, "ownerShare", "0"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "ownerShare", "0,6"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "ownerShare", "0.1234567"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "ownerShare", ""));
        Check.eq(2, p.threshold(1, "ownerShare", 3) );
        p.apply(1, "ownerShare", "0.7", 1, T0, T0);
        Check.eq(700_000L, p.ownerPpm);
        Check.eq(CsUsdcRewards.Decisions.RISK_LOWER, p.risk(1, "ownerShare", "0.6"));
        p.apply(1, "ownerShare", "0.4", 1, T0, T0);                                        // outside the range: ignored
        p.apply(1, "ownerShare", "0.9", 1, T0, T0);
        Check.eq(700_000L, p.ownerPpm);
        p.apply(9, "", "", 2, T0, T0);
        Check.isTrue(p.blocked);
        p.apply(2, "9.0.0", "", 3, T0, T0);
        Check.isTrue(adm(p, "9.0.0", T0));
        p.apply(3, "9.0.0", "", 4, T0, T0);
        Check.isTrue(!adm(p, "9.0.0", T0 + 14 * DAY));
        Check.isTrue(adm(p, "9.0.0", T0 + DAY));
    }
}
