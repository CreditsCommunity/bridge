import java.math.BigDecimal;
import java.util.Arrays;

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
        // id >= attestedNext + 256
        Check.throwsPrefix("limit", () -> m.approve(data(266, "1"), 0, ALL3, 2, T0, 10, NONE));
        Check.eq("pending", m.approve(data(265, "1"), 0, ALL3, 2, T0, 10, NONE).code);
        // id >= mintedBelow + 1024, even with a far attested id
        Check.throwsPrefix("limit", () -> m.approve(data(1024, "1"), 0, ALL3, 2, T0, 1_000_000, NONE));
        Check.eq("pending", m.approve(data(1023, "1"), 0, ALL3, 2, T0, 1_000_000, NONE).code);
        // blocked with blockDepositLimit = 10
        Check.throwsPrefix("blocked", () -> m.approve(data(10, "1"), 0, ALL3, 2, T0, NEXT, 10));
        Check.eq("pending", m.approve(data(9, "1"), 0, ALL3, 2, T0, NEXT, 10).code);
        Check.eq(3, m.pending.size());
        // the window moves with the watermark
        for (long id = 0; id < 5; id++) {
            mint(m, id, T0);
        }
        Check.eq(5L, m.mintedBelow);
        Check.eq("pending", m.approve(data(1028, "1"), 0, ALL3, 2, T0, 1_000_000, NONE).code);
        Check.throwsPrefix("limit", () -> m.approve(data(1029, "1"), 0, ALL3, 2, T0, 1_000_000, NONE));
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
        Check.isTrue(r.minted == null, "a mismatch never mints again");
        String[] c = m.conflicts.get(4L);
        Check.eq(a.hashHex, c[0]);
        Check.eq(b.hashHex, c[1]);
        Check.eq("mismatch", m.approve(b, 0, all4, t, T0 + 4, NEXT, NONE).code);   // slot 0: an orphan, still mismatch
        Check.eq(1, m.conflicts.size());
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
        Check.eq(T0, m.recentMintAt.get(0L));
        m.expire(T0 + 10 * MIN, 50);
        Check.isTrue(m.recentMintAt.containsKey(0L), "kept at mint + 10 min");
        m.expire(T0 + 10 * MIN + 1, 50);
        Check.isTrue(!m.recentMintAt.containsKey(0L), "dropped after");
        Check.isTrue(m.isMinted(0));
    }

    static void testHashesPerIdBounded() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all8 = 0xffL;
        for (int s = 0; s < 6; s++) {
            m.approve(data(0, String.valueOf(10 + s)), s, all8, 5, T0, NEXT, NONE);
        }
        Check.eq(CsUsdcBridge.MAX_MINT_HASHES, m.pending.get(0L).hashes.size());
        // slots 3 and 4 were evicted (fewest approvals, newest first) and may approve again
        Check.isTrue(!m.pending.get(0L).hashes.containsKey(data(0, "13").hashHex));
        Check.isTrue(!m.pending.get(0L).hashes.containsKey(data(0, "14").hashHex));
        CsUsdcBridge.MintData honest = data(0, "10");
        int[] slots = {3, 4, 6, 7};
        CsUsdcBridge.MintResult r = null;
        for (int s : slots) {
            r = m.approve(honest, s, all8, 5, T0, NEXT, NONE);
            Check.eq(0L, r.orphanMask & (1L << s));
        }
        Check.eq("minted", r.code);
        Check.eq(5, r.count);
    }

    static void testMintRecordsBounded() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        for (long id = 0; id < CsUsdcBridge.MAX_MINT_RECORDS + 3; id++) {
            mint(m, id, T0);
        }
        Check.eq(CsUsdcBridge.MAX_MINT_RECORDS, m.records.size());
        Check.isTrue(!m.records.containsKey(0L));
        Check.eq("done", ok(m, data(0, "999"), 2, ALL3, 2, T0).code);   // dropped record: done
        Check.isTrue(m.recentMintAt.size() <= CsUsdcBridge.MAX_MINT_RECORDS);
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
    }
}
