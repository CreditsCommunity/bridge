import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;
import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Random;

/** Mint approval counting (§5.7, Decision 12): CsUsdcBridge.Mints driven without an executor. */
final class MintsTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long MIN = 60_000L;
    static final long ALL3 = 0b111L;                      // slots {0,1,2}
    static final long NEXT = 1_000L;                      // attested next deposit id, far enough
    static final long NONE = -1L;                         // no block limit

    private static String wallet(int seed) {
        byte[] k = new byte[32];
        Arrays.fill(k, (byte) (seed + 1));
        return CsUsdcBridge.Base58.encode(k);
    }

    private static String tx(int seed) {
        byte[] t = new byte[32];
        Arrays.fill(t, (byte) (0x40 + seed));
        return CsUsdcBridge.Hex.of(t);
    }

    static CsUsdcBridge.MintData data(long id, String amount) {
        return CsUsdcBridge.MintData.of(id, wallet(7), new BigDecimal(amount), new BigDecimal("0.02"), tx(1));
    }

    private static CsUsdcBridge.MintResult ok(CsUsdcBridge.Mints m, CsUsdcBridge.MintData d, int slot, long mask,
                                              int t, long now) {
        return m.approve(d, slot, mask, t, now, NEXT, NONE);
    }

    private static void mint(CsUsdcBridge.Mints m, long id, long now) {
        CsUsdcBridge.MintData d = data(id, "100");
        ok(m, d, 0, ALL3, 2, now);
        Check.eq("minted", ok(m, d, 1, ALL3, 2, now).code);
    }

    static void testMintDataValidatedAndHashed() {
        CsUsdcBridge.MintData d = data(5, "1500");
        Check.eq("1500.000000", d.amount.toPlainString());
        Check.eq("0.020000", d.maxCsPrice.toPlainString());
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Eip712.mintDataHash(5, CsUsdcBridge.Addr.credits(wallet(7)),
                new BigDecimal("1500"), new BigDecimal("0.02"), CsUsdcBridge.Hex.bytes(tx(1), 32, "x"))), d.hashHex);
        Check.isTrue(!d.hashHex.equals(data(5, "1500.000001").hashHex), "the amount is in the hash");
        Check.throwsPrefix("amount", () -> CsUsdcBridge.MintData.of(1, wallet(7), new BigDecimal("0"),
                BigDecimal.ZERO, tx(1)));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.MintData.of(1, wallet(7), new BigDecimal("1.0000001"),
                BigDecimal.ZERO, tx(1)));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.MintData.of(1, wallet(7), BigDecimal.ONE,
                new BigDecimal("-1"), tx(1)));
        Check.throwsPrefix("address", () -> CsUsdcBridge.MintData.of(1, "notbase58!", BigDecimal.ONE,
                BigDecimal.ZERO, tx(1)));
        Check.throwsPrefix("address", () -> CsUsdcBridge.MintData.of(1, wallet(7), BigDecimal.ONE,
                BigDecimal.ZERO, "0x" + "AB".repeat(32)));
        Check.throwsPrefix("address", () -> CsUsdcBridge.MintData.of(1, wallet(7), BigDecimal.ONE,
                BigDecimal.ZERO, "0x12"));
        Check.throwsPrefix("limit", () -> CsUsdcBridge.MintData.of(-1, wallet(7), BigDecimal.ONE,
                BigDecimal.ZERO, tx(1)));
    }

    static void testMintAtThreshold() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData d = data(0, "100");
        CsUsdcBridge.MintResult r = ok(m, d, 0, ALL3, 2, T0);
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        Check.isTrue(r.minted == null);
        Check.isTrue(!m.isMinted(0));
        r = ok(m, d, 1, ALL3, 2, T0);
        Check.eq("minted", r.code);
        Check.eq(2, r.count);
        Check.eq(d.hashHex, r.minted.hashHex);
        Check.eq(0L, r.orphanMask);
        Check.isTrue(m.isMinted(0));
        r = ok(m, d, 2, ALL3, 2, T0 + 1);
        Check.eq("done", r.code);
        Check.isTrue(r.minted == null);
        Check.isTrue(m.pending.isEmpty(), "a minted id is no longer pending");
    }

    /** §16.2A: T = 4 on 7 slots; R7 (slot 6) approves 1,600 first, four others 1,500. */
    static void testOrphanDoesNotBlock() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all7 = 0b1111111L;
        CsUsdcBridge.MintData wrong = data(3, "1600");
        CsUsdcBridge.MintData right = data(3, "1500");
        Check.eq("pending", m.approve(wrong, 6, all7, 4, T0, NEXT, NONE).code);
        int[] slots = {0, 1, 3, 5};
        CsUsdcBridge.MintResult r = null;
        for (int i = 0; i < slots.length; i++) {
            r = m.approve(right, slots[i], all7, 4, T0 + i, NEXT, NONE);
            Check.eq(i < 3 ? "pending" : "minted", r.code);
            Check.eq(i + 1, r.count);
        }
        Check.eq("1500.000000", r.minted.amount.toPlainString());
        Check.eq(1L << 6, r.orphanMask);
    }

    static void testSecondHashOfSameRelayerOnlyFirstCounts() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData a = data(0, "100");
        CsUsdcBridge.MintData b = data(0, "101");
        CsUsdcBridge.MintResult r = ok(m, a, 0, ALL3, 2, T0);
        Check.eq(0L, r.orphanMask);
        r = ok(m, b, 0, ALL3, 2, T0);
        Check.eq("pending", r.code);
        Check.eq(0, r.count);
        Check.eq(1L, r.orphanMask);
        r = ok(m, b, 0, ALL3, 2, T0);
        Check.eq(0L, r.orphanMask);                       // one mark per relayer and id
        r = ok(m, b, 1, ALL3, 2, T0);
        Check.eq("pending", r.code);                      // slot 0's B never counts
        Check.eq(1, r.count);
        r = ok(m, a, 0, ALL3, 2, T0);                     // repeating the first changes nothing
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        r = ok(m, a, 2, ALL3, 2, T0);
        Check.eq("minted", r.code);
        Check.eq(a.hashHex, r.minted.hashHex);
        Check.eq(1L << 1, r.orphanMask);                  // slot 1 approved the other hash; slot 0 already marked
    }

    static void testInactiveApprovalsDropped() {
        // T = 2 on {0,1,2}: slot 0 approves; slot 1 leaves the active mask before its approval is
        // counted; slot 2 approves -> minted only now, counted on the current mask.
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData d = data(0, "100");
        Check.eq("pending", ok(m, d, 0, ALL3, 2, T0).code);
        CsUsdcBridge.MintResult r = ok(m, d, 1, 0b101L, 2, T0);
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        r = ok(m, d, 2, 0b101L, 2, T0);
        Check.eq("minted", r.code);
        Check.eq(2, r.count);

        // T = 3 on {0,1,2,3} (stated here): slots 0 and 1 approve while active, slot 1 leaves,
        // slot 2 approves -> still pending 2; slot 3 -> minted.
        CsUsdcBridge.Mints m2 = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData e = data(0, "100");
        Check.eq(1, m2.approve(e, 0, 0b1111L, 3, T0, NEXT, NONE).count);
        Check.eq(2, m2.approve(e, 1, 0b1111L, 3, T0, NEXT, NONE).count);
        r = m2.approve(e, 2, 0b1101L, 3, T0, NEXT, NONE);
        Check.eq("pending", r.code);
        Check.eq(2, r.count);
        r = m2.approve(e, 3, 0b1101L, 3, T0, NEXT, NONE);
        Check.eq("minted", r.code);
        Check.eq(3, r.count);
    }

    static void testOutOfOrderIdsAndWatermark() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        mint(m, 1, T0);
        Check.eq(0L, m.mintedBelow);
        mint(m, 3, T0);
        mint(m, 0, T0);
        Check.eq(2L, m.mintedBelow);
        Check.eq("[3]", m.mintedAbove.toString());
        Check.isTrue(m.isMinted(0) && m.isMinted(1) && !m.isMinted(2) && m.isMinted(3));
        mint(m, 2, T0);
        Check.eq(4L, m.mintedBelow);
        Check.isTrue(m.mintedAbove.isEmpty());
        Check.eq("done", ok(m, data(1, "100"), 2, ALL3, 2, T0).code);
    }

    static void testWindowLimits() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long ahead = CsUsdcBridge.MINT_AHEAD;
        long w = CsUsdcBridge.MINT_WINDOW;
        // id >= attestedNext + MINT_AHEAD (checked first)
        Check.isTrue(Check.throwsPrefix("limit", () -> m.approve(data(ahead, "1"), 0, ALL3, 2, T0, 0, NONE))
                .contains("attested"));
        Check.eq("pending", m.approve(data(ahead - 56, "1"), 0, ALL3, 2, T0, 0, NONE).code);
        // id >= mintedBelow + MINT_WINDOW, even with a far attested id
        Check.isTrue(Check.throwsPrefix("limit", () -> m.approve(data(w, "1"), 0, ALL3, 2, T0, 1_000_000, NONE))
                .contains("watermark"));
        Check.eq("pending", m.approve(data(w - 1, "1"), 0, ALL3, 2, T0, 1_000_000, NONE).code);
        // blocked with blockDepositLimit = 10
        Check.throwsPrefix("blocked", () -> m.approve(data(10, "1"), 0, ALL3, 2, T0, NEXT, 10));
        Check.eq("pending", m.approve(data(9, "1"), 0, ALL3, 2, T0, NEXT, 10).code);
        Check.eq(3, m.pending.size());
        // the window moves with the watermark
        for (long id = 0; id < 5; id++) {
            mint(m, id, T0);
        }
        Check.eq(5L, m.mintedBelow);
        Check.eq("pending", m.approve(data(w + 4, "1"), 0, ALL3, 2, T0, 1_000_000, NONE).code);
        Check.throwsPrefix("limit", () -> m.approve(data(w + 5, "1"), 0, ALL3, 2, T0, 1_000_000, NONE));
    }

    /** F19: data A minted by {0,1}; B later collects T approvals of other relayers -> mismatch. */
    static void testMismatchAfterMint() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all4 = 0b1111L;
        int t = 2;
        CsUsdcBridge.MintData a = data(4, "100");
        CsUsdcBridge.MintData b = data(4, "200");
        m.approve(a, 0, all4, t, T0, NEXT, NONE);
        Check.eq("minted", m.approve(a, 1, all4, t, T0, NEXT, NONE).code);
        CsUsdcBridge.MintResult r = m.approve(b, 1, all4, t, T0 + 1, NEXT, NONE);
        Check.eq("pending", r.code);
        Check.eq(0, r.count);                             // slot 1's first approval was A
        Check.eq(1L << 1, r.orphanMask);
        r = m.approve(b, 2, all4, t, T0 + 2, NEXT, NONE);
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        Check.eq(1L << 2, r.orphanMask);                  // disagrees with the minted data
        Check.isTrue(m.conflicts.isEmpty());
        r = m.approve(b, 3, all4, t, T0 + 3, NEXT, NONE);
        Check.eq("mismatch", r.code);
        Check.eq(2, r.count);
        Check.isTrue(r.newConflict, "the approval that creates the conflict starts the pause");
        Check.isTrue(r.minted == null, "a mismatch never mints again");
        String[] c = m.conflicts.get(4L);
        Check.eq(a.hashHex, c[0]);
        Check.eq(b.hashHex, c[1]);
        r = m.approve(b, 0, all4, t, T0 + 4, NEXT, NONE);   // slot 0: an orphan, still mismatch
        Check.eq("mismatch", r.code);
        Check.isTrue(!r.newConflict, "no second pause");
        r = m.approve(b, 3, all4, t, T0 + 5, NEXT, NONE);   // a B approver retries (after the pause was cleared)
        Check.eq("mismatch", r.code);
        Check.isTrue(!r.newConflict, "a retry never pauses again");
        Check.eq(1, m.conflicts.size());
        Check.eq("{\"id\":4,\"status\":\"mismatch\",\"hashes\":[{\"hash\":\"" + a.hashHex
                + "\",\"count\":2,\"slots\":[0,1]},{\"hash\":\"" + b.hashHex
                + "\",\"count\":2,\"slots\":[2,3]}],\"evicted\":[]}", m.json(4, all4));
        Check.eq("done", m.approve(a, 3, all4, t, T0 + 5, NEXT, NONE).code);
    }

    static void testExpiryAfter30Days() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData a = data(2, "100");
        CsUsdcBridge.MintData b = data(2, "101");
        ok(m, a, 0, ALL3, 2, T0);
        ok(m, b, 1, ALL3, 2, T0 + DAY);
        Check.eq(0, m.expire(T0 + 30 * DAY, 50));
        Check.isTrue(m.pending.containsKey(2L));
        Check.eq(1, m.expire(T0 + 30 * DAY + 1, 50));
        Check.isTrue(m.pending.isEmpty());
        // fresh approvals may still mint it; nobody carries a mark from the dropped entry
        CsUsdcBridge.MintResult r = ok(m, b, 0, ALL3, 2, T0 + 31 * DAY);
        Check.eq(0L, r.orphanMask);
        r = ok(m, b, 1, ALL3, 2, T0 + 31 * DAY);
        Check.eq("minted", r.code);
        Check.eq(0L, r.orphanMask);
    }

    static void testExpiryBudget() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        for (long id = 0; id < 5; id++) {
            ok(m, data(id, "1"), 0, ALL3, 2, T0);
        }
        Check.eq(3, m.expire(T0 + 31 * DAY, 3));
        Check.eq(2, m.pending.size());
        Check.eq(2, m.expire(T0 + 31 * DAY, 50));
        Check.isTrue(m.pending.isEmpty());
    }

    static void testParticipationWindow() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        mint(m, 0, T0);
        Check.eq(T0, m.mintAt(0L));
        m.expire(T0 + 10 * MIN, 50);
        Check.isTrue(m.mintAt(0L) != null, "kept at mint + 10 min");
        m.expire(T0 + 10 * MIN + 1, 50);
        Check.isTrue(m.mintAt(0L) == null, "dropped after");
        Check.isTrue(m.isMinted(0));
    }

    static void testHashesPerIdBounded() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all8 = 0xffL;
        for (int s = 0; s < 5; s++) {
            m.approve(data(0, String.valueOf(10 + s)), s, all8, 5, T0, NEXT, NONE);
        }
        long[] e = m.pending.get(0L);
        Check.eq(CsUsdcBridge.MAX_MINT_HASHES, CsUsdcBridge.Mints.hashes(e));
        // 12 then 13 were evicted (fewest approvers, newest first): slots 2 and 3 are evicted
        Check.eq(0b1100L, e[CsUsdcBridge.Mints.E_EVICTED]);
        Check.eq(-1, CsUsdcBridge.Mints.find(e, data(0, "12").words));
        Check.eq(-1, CsUsdcBridge.Mints.find(e, data(0, "13").words));
        // an evicted slot never adds a hash again: not recorded, no mark
        CsUsdcBridge.MintResult r = m.approve(data(0, "99"), 2, all8, 5, T0, NEXT, NONE);
        Check.eq("evicted", r.code);
        Check.eq(0, r.count);
        Check.eq(CsUsdcBridge.Mints.SLOT_EVICTED, m.slotState(0, 2));
        Check.eq(0L, r.orphanMask);
        Check.eq(-1, CsUsdcBridge.Mints.find(m.pending.get(0L), data(0, "99").words));
        // but it may rejoin an existing hash; the honest hash collects the threshold
        CsUsdcBridge.MintData honest = data(0, "10");
        int[] slots = {2, 3, 6, 7};
        for (int s : slots) {
            r = m.approve(honest, s, all8, 5, T0, NEXT, NONE);
            Check.eq(0L, r.orphanMask & (1L << s));
        }
        Check.eq("minted", r.code);
        Check.eq(5, r.count);
    }

    // ---- liveness under eviction: the relayer rule (README) -----------------------------------

    /**
     * Fix round 2, reviewer's schedule (N = 7, T = 4, attackers 4, 5, 6; honest 0-3): with one
     * approval per honest relayer the honest hash is stuck at pending 3; the relayer rule (re-send
     * while getMint shows the slot evicted) is needed, and one re-send is enough.
     */
    static void testReviewerScheduleNeedsAndSufficesRetry() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all7 = 0x7fL;
        int t = CsUsdcBridge.Registry.threshold(7);
        Check.eq(4, t);
        CsUsdcBridge.MintData h = data(0, "1500");
        CsUsdcBridge.MintData x = data(0, "2001");
        CsUsdcBridge.MintData y = data(0, "2002");
        CsUsdcBridge.MintData z = data(0, "2003");
        Check.eq("pending 1", code(m.approve(x, 4, all7, t, T0, NEXT, NONE)));
        Check.eq("pending 1", code(m.approve(y, 5, all7, t, T0, NEXT, NONE)));
        Check.eq("pending 1", code(m.approve(h, 0, all7, t, T0, NEXT, NONE)));
        Check.eq("pending 1", code(m.approve(z, 6, all7, t, T0, NEXT, NONE)));      // evicts H (tie, newest)
        Check.eq(CsUsdcBridge.Mints.SLOT_EVICTED, m.slotState(0, 0));
        Check.eq("pending 1", code(m.approve(h, 1, all7, t, T0, NEXT, NONE)));      // re-adds H, evicts Z
        Check.eq("pending 2", code(m.approve(x, 6, all7, t, T0, NEXT, NONE)));      // a6 rejoins X
        Check.eq("pending 2", code(m.approve(h, 2, all7, t, T0, NEXT, NONE)));
        Check.eq("pending 3", code(m.approve(h, 3, all7, t, T0, NEXT, NONE)));
        // approving once: stuck (the entry would expire after 30 days)
        Check.isTrue(!m.isMinted(0), "one approval each is not enough");
        Check.isTrue(m.json(0, all7).endsWith("\"evicted\":[0]}"), m.json(0, all7));
        // the relayer rule: slot 0 sees itself evicted and re-sends once
        CsUsdcBridge.MintResult r = m.approve(h, 0, all7, t, T0, NEXT, NONE);
        Check.eq("minted", r.code);
        Check.eq(4, r.count);
        Check.eq(h.hashHex, CsUsdcBridge.Mints.hashHex(m.records.get(0L), 0));
    }

    /** A greedy adversary after every honest action; honest relayers follow the rule, or approve once. */
    static void testRetryRuleLivenessGreedy() {
        int[][] cases = {{7, 4, 6}, {13, 7, 7, 8, 9, 10, 11, 12}, {13, 7, 0, 1, 2, 3, 4, 5}, {64, 7, 58, 59, 60, 61, 62, 63},
                {64, 7, 0, 1, 2, 3, 4, 5}};
        for (int[] c : cases) {
            int n = c[0];
            int t = c[1];
            int[] att = Arrays.copyOfRange(c, 2, c.length);
            if (n == 7) {
                att = new int[]{4, 5, 6};
            }
            Check.eq(t, CsUsdcBridge.Registry.threshold(n));
            Sim retry = new Sim(n, t, att, true, null);
            int rounds = retry.run(att.length + 2);
            System.out.println("    greedy N=" + n + " T=" + t + " attackers=" + Arrays.toString(att) + ": minted in round "
                    + rounds);
            Check.isTrue(rounds > 0, "N=" + n + ": the rule makes the honest hash mint");
            Check.isTrue(retry.mintedHonest(), "N=" + n + ": the honest hash is minted");
        }
        // the rule is needed: the same adversary blocks relayers that approve once
        Check.isTrue(new Sim(7, 4, new int[]{4, 5, 6}, false, null).run(10) < 0, "N=7 once: stuck");
        Check.isTrue(new Sim(13, 7, new int[]{7, 8, 9, 10, 11, 12}, false, null).run(10) < 0, "N=13 once: stuck");
    }

    /** Random adversaries (< T attackers, random moves after every honest action), the relayer rule. */
    static void testRetryRuleLivenessRandom() {
        for (int seed = 0; seed < 400; seed++) {
            Random rnd = new Random(seed);
            int n = 4 + rnd.nextInt(61);
            int t = CsUsdcBridge.Registry.threshold(n);
            int na = 1 + rnd.nextInt(Math.min(t - 1, n - t));
            List<Integer> all = new ArrayList<>();
            for (int i = 0; i < n; i++) {
                all.add(i);
            }
            java.util.Collections.shuffle(all, rnd);
            int[] att = new int[na];
            for (int i = 0; i < na; i++) {
                att[i] = all.get(i);
            }
            Sim sim = new Sim(n, t, att, true, rnd);
            int rounds = sim.run(na + 2);
            Check.isTrue(rounds > 0 && sim.mintedHonest(), "seed " + seed + " N=" + n + " a=" + na + ": no honest mint");
        }
    }

    private static String code(CsUsdcBridge.MintResult r) {
        return "pending".equals(r.code) ? "pending " + r.count : r.code;
    }

    /**
     * Rounds of honest relayers on deposit 0 (slots in order, the attackers left out). retry: a
     * relayer sends when its slot is not counted (evicted or absent: the README rule); otherwise
     * once, in round 1. After every honest send the adversary acts: random moves (rnd) or greedy
     * (fill the table, add a hash whenever it would evict the honest one, rejoin the weakest bogus
     * hash when evicted).
     */
    static final class Sim {
        final CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        final long active;
        final int n;
        final int t;
        final int[] att;
        final boolean retry;
        final Random rnd;
        final CsUsdcBridge.MintData h = data(0, "1500");
        final java.util.TreeMap<String, CsUsdcBridge.MintData> bogus = new java.util.TreeMap<>();
        int next = 3000;

        Sim(int n, int t, int[] att, boolean retry, Random rnd) {
            this.n = n;
            this.t = t;
            this.att = att;
            this.retry = retry;
            this.rnd = rnd;
            this.active = n == 64 ? -1L : (1L << n) - 1;
        }

        boolean mintedHonest() {
            return m.isMinted(0) && h.hashHex.equals(CsUsdcBridge.Mints.hashHex(m.records.get(0L), 0));
        }

        boolean isAttacker(int s) {
            for (int a : att) {
                if (a == s) {
                    return true;
                }
            }
            return false;
        }

        /** The round in which the honest hash was minted, or -1 after maxRounds. */
        int run(int maxRounds) {
            adversary();                                  // the attackers may move first
            for (int round = 1; round <= maxRounds; round++) {
                for (int s = 0; s < n; s++) {
                    if (m.isMinted(0)) {
                        return mintedHonest() ? round : -1;
                    }
                    if (isAttacker(s)) {
                        continue;
                    }
                    boolean send = retry ? m.slotState(0, s) < 0 : round == 1;
                    if (send) {
                        m.approve(h, s, active, t, T0, NEXT, NONE);
                        adversary();
                    }
                }
                if (m.isMinted(0)) {
                    return mintedHonest() ? round : -1;
                }
            }
            return -1;
        }

        private void adversary() {
            for (int pass = 0; pass < 3; pass++) {
                for (int a : att) {
                    if (m.isMinted(0)) {
                        Check.isTrue(mintedHonest(), "a minority never mints");
                        return;
                    }
                    if (rnd != null) {
                        switch (rnd.nextInt(5)) {
                            case 0:
                                add(a);
                                break;
                            case 1:
                                joinWeakest(a);
                                break;
                            case 2:
                                greedy(a);
                                break;
                            default:
                                break;
                        }
                    } else {
                        greedy(a);
                    }
                }
            }
        }

        private void greedy(int a) {
            long[] e = m.pending.get(0L);
            int st = m.slotState(0, a);
            if (st == CsUsdcBridge.Mints.SLOT_EVICTED) {
                joinWeakest(a);
            } else if (st == CsUsdcBridge.Mints.SLOT_NONE) {
                boolean full = e != null && CsUsdcBridge.Mints.hashes(e) >= CsUsdcBridge.MAX_MINT_HASHES;
                if (bogusIn(e) < CsUsdcBridge.MAX_MINT_HASHES - 1 && !full || full && victimIsHonest(e)) {
                    add(a);
                }
            }
        }

        private int bogusIn(long[] e) {
            int b = 0;
            for (int j = 0; e != null && j < CsUsdcBridge.Mints.hashes(e); j++) {
                if (bogus.containsKey(CsUsdcBridge.Mints.hashHex(e, j))) {
                    b++;
                }
            }
            return b;
        }

        private boolean victimIsHonest(long[] e) {
            int victim = -1;
            int fewest = Integer.MAX_VALUE;
            for (int j = 0; j < CsUsdcBridge.Mints.hashes(e); j++) {
                int c = Long.bitCount(CsUsdcBridge.Mints.mask(e, j) & active);
                if (c <= fewest) {
                    victim = j;
                    fewest = c;
                }
            }
            return h.hashHex.equals(CsUsdcBridge.Mints.hashHex(e, victim));
        }

        private void add(int a) {
            CsUsdcBridge.MintData d = data(0, String.valueOf(next++));
            bogus.put(d.hashHex, d);
            m.approve(d, a, active, t, T0, NEXT, NONE);
        }

        private void joinWeakest(int a) {
            long[] e = m.pending.get(0L);
            if (e == null) {
                return;
            }
            CsUsdcBridge.MintData best = null;
            int fewest = Integer.MAX_VALUE;
            for (int j = 0; j < CsUsdcBridge.Mints.hashes(e); j++) {
                CsUsdcBridge.MintData d = bogus.get(CsUsdcBridge.Mints.hashHex(e, j));
                int c = Long.bitCount(CsUsdcBridge.Mints.mask(e, j) & active);
                if (d != null && c < fewest) {
                    best = d;
                    fewest = c;
                }
            }
            if (best != null) {
                m.approve(best, a, active, t, T0, NEXT, NONE);
            }
        }
    }

    /** Security review B: evictions before the mint do not stop a slot from dissenting after it. */
    static void testEvictedClearedAtMint() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all8 = 0xffL;
        CsUsdcBridge.MintData a = data(0, "100");
        CsUsdcBridge.MintData c = data(0, "300");
        m.approve(a, 0, all8, 2, T0, NEXT, NONE);
        m.approve(data(0, "200"), 1, all8, 2, T0, NEXT, NONE);
        m.approve(c, 2, all8, 2, T0, NEXT, NONE);
        m.approve(data(0, "400"), 3, all8, 2, T0, NEXT, NONE);            // evicts C: slot 2 evicted
        Check.eq(CsUsdcBridge.Mints.SLOT_EVICTED, m.slotState(0, 2));
        Check.eq("evicted", m.approve(c, 2, all8, 2, T0, NEXT, NONE).code);
        Check.eq("minted", m.approve(a, 4, all8, 2, T0, NEXT, NONE).code);
        Check.eq(0L, m.records.get(0L)[CsUsdcBridge.Mints.E_EVICTED]);
        CsUsdcBridge.MintResult r = m.approve(c, 2, all8, 2, T0, NEXT, NONE);   // recorded now
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        r = m.approve(c, 5, all8, 2, T0, NEXT, NONE);
        Check.eq("mismatch", r.code);
        Check.isTrue(r.newConflict);
        Check.eq(c.hashHex, m.conflicts.get(0L)[1]);
    }

    /** Reviewer's attack: attackers fill the table and react after every honest approval. */
    static void testEvictionCannotBlockHonestMint() {
        long all64 = -1L;
        int t = CsUsdcBridge.Registry.threshold(64);
        Check.eq(7, t);
        int[] attackers = {58, 59, 60, 61, 62, 63};
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        CsUsdcBridge.MintData h = data(0, "1500");
        Adversary adv = new Adversary(m, all64, t);
        for (int a : attackers) {
            adv.create(a);                                // every attacker holds or tried a hash
        }
        CsUsdcBridge.MintResult r = null;
        for (int round = 0; round < 50 && !m.isMinted(0); round++) {
            for (int s = 0; s < 10 && !m.isMinted(0); s++) {
                r = m.approve(h, s, all64, t, T0, NEXT, NONE);
                for (int a : attackers) {
                    if (!m.isMinted(0)) {
                        adv.react(a);
                    }
                }
            }
        }
        Check.isTrue(m.isMinted(0), "the honest hash is minted");
        Check.eq(h.hashHex, CsUsdcBridge.Mints.hashHex(m.records.get(0L), 0));
        Check.isTrue(adv.created <= attackers.length, "each attacker added at most one hash");
    }

    /** Random interleavings: N active, a < T attackers, at least T honest slots retrying the true data. */
    static void testAdversarialInterleavings() {
        for (int seed = 0; seed < 300; seed++) {
            Random rnd = new Random(seed);
            int n = 4 + rnd.nextInt(61);
            int t = CsUsdcBridge.Registry.threshold(n);
            int maxA = Math.min(t - 1, n - t);
            int na = 1 + rnd.nextInt(maxA);
            long active = n == 64 ? -1L : (1L << n) - 1;
            List<Integer> slots = new ArrayList<>();
            for (int i = 0; i < n; i++) {
                slots.add(i);
            }
            java.util.Collections.shuffle(slots, rnd);
            List<Integer> attackers = slots.subList(0, na);
            List<Integer> honest = slots.subList(na, n);
            CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
            CsUsdcBridge.MintData h = data(0, "1500");
            Adversary adv = new Adversary(m, active, t);
            int steps = 0;
            while (!m.isMinted(0)) {
                Check.isTrue(++steps < 20_000, "seed " + seed + ": no mint after 20,000 steps");
                if (rnd.nextInt(3) == 0) {
                    m.approve(h, honest.get(rnd.nextInt(honest.size())), active, t, T0, NEXT, NONE);
                    if (rnd.nextBoolean()) {
                        for (int a : attackers) {         // the strategic reaction
                            if (!m.isMinted(0)) {
                                adv.react(a);
                            }
                        }
                    }
                } else {
                    int a = attackers.get(rnd.nextInt(na));
                    switch (rnd.nextInt(4)) {
                        case 0:
                            adv.create(a);
                            break;
                        case 1:
                            adv.joinWeakest(a);
                            break;
                        case 2:
                            adv.joinRandom(a, rnd);
                            break;
                        default:
                            adv.react(a);
                    }
                }
            }
            Check.eq(h.hashHex, CsUsdcBridge.Mints.hashHex(m.records.get(0L), 0));
        }
    }

    /** Attacker moves on deposit id 0 with bogus data (amounts 2000+). */
    static final class Adversary {
        final CsUsdcBridge.Mints m;
        final long active;
        final int t;
        int created;
        int next = 2000;
        final java.util.TreeMap<String, CsUsdcBridge.MintData> bogus = new java.util.TreeMap<>();

        Adversary(CsUsdcBridge.Mints m, long active, int t) {
            this.m = m;
            this.active = active;
            this.t = t;
        }

        void create(int a) {
            CsUsdcBridge.MintData d = data(0, String.valueOf(next++));
            bogus.put(d.hashHex, d);
            long[] before = m.pending.get(0L);
            CsUsdcBridge.MintResult r = m.approve(d, a, active, t, T0, NEXT, NONE);
            Check.isTrue(r.minted == null, "a minority never mints");
            long[] e = m.pending.get(0L);
            if (e != null && CsUsdcBridge.Mints.find(e, d.words) >= 0
                    && (before == null || CsUsdcBridge.Mints.find(before, d.words) < 0)) {
                created++;
            }
        }

        /** Joins the bogus hash with the fewest approvers (to make the honest hash the weakest). */
        void joinWeakest(int a) {
            long[] e = m.pending.get(0L);
            if (e == null) {
                return;
            }
            CsUsdcBridge.MintData best = null;
            int fewest = Integer.MAX_VALUE;
            for (int j = 0; j < CsUsdcBridge.Mints.hashes(e); j++) {
                CsUsdcBridge.MintData d = bogus.get(CsUsdcBridge.Mints.hashHex(e, j));
                int c = Long.bitCount(CsUsdcBridge.Mints.mask(e, j) & active);
                if (d != null && c < fewest) {
                    best = d;
                    fewest = c;
                }
            }
            if (best != null) {
                Check.isTrue(m.approve(best, a, active, t, T0, NEXT, NONE).minted == null, "a minority never mints");
            }
        }

        void joinRandom(int a, Random rnd) {
            long[] e = m.pending.get(0L);
            if (e == null) {
                return;
            }
            int j = rnd.nextInt(CsUsdcBridge.Mints.hashes(e));
            CsUsdcBridge.MintData d = bogus.get(CsUsdcBridge.Mints.hashHex(e, j));
            if (d != null) {
                Check.isTrue(m.approve(d, a, active, t, T0, NEXT, NONE).minted == null, "a minority never mints");
            }
        }

        /** Tries a new hash (to evict the honest one), else strengthens the bogus ones. */
        void react(int a) {
            create(a);
            joinWeakest(a);
        }
    }

    static void testClearSlot() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all8 = 0xffL;
        // pending: slot 5 alone on id 9 -> the entry goes; on id 8 with slot 6 the hash stays
        m.approve(data(9, "1"), 5, all8, 2, T0, NEXT, NONE);
        m.approve(data(8, "1"), 5, all8, 3, T0, NEXT, NONE);
        m.approve(data(8, "1"), 6, all8, 3, T0, NEXT, NONE);
        m.approve(data(8, "2"), 5, all8, 3, T0, NEXT, NONE);   // second hash: orphan mark
        // record: A minted by {0,1}; slot 2 dissents with B
        CsUsdcBridge.MintData a = data(4, "100");
        CsUsdcBridge.MintData b = data(4, "200");
        m.approve(a, 0, all8, 2, T0, NEXT, NONE);
        m.approve(a, 1, all8, 2, T0, NEXT, NONE);
        m.approve(b, 2, all8, 2, T0, NEXT, NONE);
        m.clearSlot(5);
        m.clearSlot(2);
        Check.isTrue(!m.pending.containsKey(9L), "an entry left without approvers is dropped");
        long[] e8 = m.pending.get(8L);
        Check.eq(1L << 6, CsUsdcBridge.Mints.seen(e8));
        Check.eq(0L, e8[CsUsdcBridge.Mints.E_ORPHANS]);
        // a new relayer on slot 5 counts from scratch
        CsUsdcBridge.MintResult r = m.approve(data(8, "1"), 5, all8, 3, T0, NEXT, NONE);
        Check.eq(2, r.count);
        Check.eq(0L, r.orphanMask);
        // slot 2 reused: the old B bit no longer counts; the new relayer's A is its first approval
        r = m.approve(b, 3, all8, 2, T0, NEXT, NONE);
        Check.eq("pending", r.code);
        Check.eq(1, r.count);
        r = m.approve(a, 2, all8, 2, T0, NEXT, NONE);
        Check.eq("done", r.code);
        Check.eq(3, r.count);
        Check.eq(0L, r.orphanMask);
    }

    /** The worst case of the Mints state: full pending window and full records, every hash slot used. */
    static void testWorstCaseSerializedSize() throws Exception {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all = -1L;
        int w = (int) CsUsdcBridge.MINT_WINDOW;
        for (long id = 0; id < w; id++) {
            CsUsdcBridge.MintData a = data(id, "100");
            m.approve(a, 0, all, 2, T0, Long.MAX_VALUE / 2, NONE);
            Check.eq("minted", m.approve(a, 1, all, 2, T0, Long.MAX_VALUE / 2, NONE).code);
            for (int k = 1; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(data(id, String.valueOf(100 + k)), 1 + k, all, 2, T0, Long.MAX_VALUE / 2, NONE);
            }
            if (id < CsUsdcBridge.MAX_CONFLICTS + 2) {
                m.approve(data(id, "101"), 40, all, 2, T0, Long.MAX_VALUE / 2, NONE);
            }
        }
        for (long id = w; id < 2L * w; id++) {
            for (int k = 0; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(data(id, String.valueOf(1 + k)), 50 + k, all, 7, T0 + id, Long.MAX_VALUE / 2, NONE);
            }
        }
        Check.eq(w, m.records.size());
        Check.eq(w, m.pending.size());
        Check.eq(w, m.recentMintCount());
        Check.eq(CsUsdcBridge.MAX_CONFLICTS, m.conflicts.size());
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(m);
        }
        int size = bytes.size();
        System.out.println("    Mints worst case serialized: " + size + " bytes (pending " + ser(m.pending)
                + ", records " + ser(m.records) + ", recentMintAt " + ser(m.recentMintAt) + ", conflicts "
                + ser(m.conflicts) + ")");
        Check.isTrue(size <= MINTS_BUDGET, "Mints worst case " + size + " > " + MINTS_BUDGET);
    }

    private static int ser(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        return bytes.size();
    }

    static final int MINTS_BUDGET = 110 * 1024;     // D24: MINT_WINDOW = MAX_MINT_RECORDS = 256

    static void testMintRecordsBounded() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        for (long id = 0; id < CsUsdcBridge.MAX_MINT_RECORDS + 3; id++) {
            mint(m, id, T0);
        }
        Check.eq(CsUsdcBridge.MAX_MINT_RECORDS, m.records.size());
        Check.isTrue(!m.records.containsKey(0L));
        Check.eq("done", ok(m, data(0, "999"), 2, ALL3, 2, T0).code);   // dropped record: done
        Check.isTrue(m.recentMintCount() <= CsUsdcBridge.MAX_MINT_RECORDS);
    }

    static void testConflictsBounded() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        for (long id = 0; id < CsUsdcBridge.MAX_CONFLICTS + 1; id++) {
            mint(m, id, T0);
            ok(m, data(id, "5"), 2, 0b1100L, 2, T0);
            Check.eq("mismatch", ok(m, data(id, "5"), 3, 0b1100L, 2, T0).code);
        }
        Check.eq(CsUsdcBridge.MAX_CONFLICTS, m.conflicts.size());
        Check.isTrue(m.conflicts.containsKey((long) CsUsdcBridge.MAX_CONFLICTS), "the newest is kept");
        Check.isTrue(!m.conflicts.containsKey(0L));
        CsUsdcBridge.MintResult r = ok(m, data(0, "5"), 3, 0b1100L, 2, T0);
        Check.eq("mismatch", r.code);
        Check.isTrue(!r.newConflict, "the record remembers its conflict after the map evicted it");
    }
}
