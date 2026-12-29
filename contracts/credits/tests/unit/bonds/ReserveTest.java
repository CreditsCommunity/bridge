/**
 * The slash reserve (spec §5.6.1, §5.6.4; plan Tasks 12-14), merged into Bonds and packed (Task 13): slash records
 * in slashId order with their ids, the prover share (10 % rounded down, 0 for a self-proof), the free reserve, the
 * oldest-first spending, the settlement that compacts a slashed bond, the eviction of settled records only (Task 14),
 * the getSlash and getReserve texts.
 */
final class ReserveTest {

    static final int SL = CsUsdcBonds.Bonds.SL;
    static final int F = CsUsdcBonds.Bonds.FLAGS;

    static long add(CsUsdcBonds.Bonds r, int i, long cs, boolean self, long falseId) {
        return r.addSlash(Keys.key(2, i), CsUsdcBonds.Enc.evm20(String.format("0x%040x", i + 1)), 1_700_000_000_000L + i,
                Keys.key(3, i), cs, self, falseId);
    }

    static void testSlashText() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        Check.eq("", r.slashText(0));
        Check.eq(0L, add(r, 0, 100_000_000_001L, false, 7));
        Check.eq("0|" + Keys.wallet(2, 0) + "|0x0000000000000000000000000000000000000001|1700000000000|" + Keys.wallet(3, 0)
                + "|100000.000001|100000.000001|10000.000000|0|7|0||0", r.slashText(0));
        Check.eq(100_000_000_001L, r.total);
        Check.eq("", r.slashText(1));
        Check.eq("", r.slashText(-1));
        int o = r.slashAt(0);
        r.appeal(0, Keys.key(2, 0), Keys.key(4, 0), 1_700_000_000_005L);
        r.slashes[o + F] |= CsUsdcBonds.Bonds.UPHELD;
        Check.isTrue(r.slashText(0).endsWith("|1700000000005|" + CsUsdcBonds.Enc.of(Keys.key(4, 0)) + "|1"), r.slashText(0));
        Check.eq(1L, add(r, 1, 50_000_000_000L, true, -1));                 // a self-proof by slashUnbound
        Check.isTrue(r.slashText(1).endsWith("|50000.000000|50000.000000|0.000000|0|-1|0||0"), r.slashText(1));
    }

    /** The appeal: the slashed node wallet only (`state`), once (`done`), within 30 days (`time`). */
    static void testAppealRules() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        add(r, 0, 1000, false, 0);
        long at = 1_700_000_000_000L;
        Check.throwsPrefix("state", () -> r.appeal(0, Keys.key(2, 1), Keys.key(4, 0), at));
        Check.throwsPrefix("state", () -> r.appeal(1, Keys.key(2, 0), Keys.key(4, 0), at));
        Check.throwsPrefix("time", () -> r.appeal(0, Keys.key(2, 0), Keys.key(4, 0), at + 30 * BondsTest.DAY));
        r.appeal(0, Keys.key(2, 0), Keys.key(4, 0), at + 30 * BondsTest.DAY - 1);
        Check.throwsPrefix("done", () -> r.appeal(0, Keys.key(2, 0), Keys.key(4, 0), at + 1));
        Check.isTrue(r.appealed(r.slashAt(0)), "under appeal");
    }

    /**
     * Task 14 carry: the 257th slash evicts the oldest settled record (nothing left), never one with a leftover or an
     * unpaid share; with none settled it throws `limit` (unreachable: an unsettled slash keeps one of 64 bond records).
     */
    static void testEvictsOnlySettled() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        for (int i = 0; i < 256; i++) {
            Check.eq((long) i, add(r, i, 10, false, i));
        }
        Check.throwsPrefix("limit", () -> add(r, 256, 10, false, 256));
        Check.eq(256 * SL, r.slashes.length);
        r.lower(r.slashAt(5), 10);                                          // slash 5 settled
        r.lower(r.slashAt(9), 10);
        Check.eq(256L, add(r, 256, 10, false, 256));
        Check.eq("", r.slashText(5));
        Check.isTrue(r.slashText(0).startsWith("0|"), "the oldest, unsettled, stays");
        Check.isTrue(r.slashText(9).startsWith("9|"), "a later settled one stays");
        Check.isTrue(r.slashText(256).startsWith("256|" + Keys.wallet(2, 256) + "|"), r.slashText(256));
        Check.eq(2550L, r.total);
        Check.eq(257L, r.nextId);
    }

    /**
     * Review M-6: the free reserve leaves out the unpaid shares and every slash under appeal; a reimbursement spends
     * the slashes oldest first, never below an unpaid share, never one under appeal; a settled slash compacts its bond.
     */
    static void testFreeAndSpendOldestFirst() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b0 = BondsTest.bound(r, 0, BondsTest.T0);
        b0.slashId = add(r, 0, 1000, true, 0);                              // self: no share
        b0.cs = 0;
        add(r, 1, 2000, false, 1);                                          // share 200
        add(r, 2, 3000, false, 2);                                          // share 300, appealed below
        r.appeal(2, Keys.key(2, 2), Keys.key(4, 0), 1_700_000_000_002L);
        Check.eq(6000L, r.total);
        Check.eq(500L, r.unpaidShares());
        Check.eq(1000L + 1800L, r.free());
        r.spend(1500);
        Check.eq(0L, r.left(r.slashAt(0)));
        Check.eq(1500L, r.left(r.slashAt(1)));
        Check.isTrue(r.bond(Keys.key(2, 0)) == null, "the settled slash's bond record is compacted");
        r.spend(10_000);                                                    // capped by the caller; never below a share
        Check.eq(200L, r.left(r.slashAt(1)));
        Check.eq(3000L, r.left(r.slashAt(2)));
        Check.eq(3200L, r.total);
        Check.eq(0L, r.free());
        r.slashes[r.slashAt(2) + F] |= CsUsdcBonds.Bonds.UPHELD;           // an uphold frees it
        Check.eq(2700L, r.free());
    }

    static void testReserveText() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        Check.eq("0.000000|0.000000|", r.reserveText());
        add(r, 0, 100_000_000_000L, false, 0);
        add(r, 1, 50_000_000_000L, false, 1);
        add(r, 2, 70_000_000_000L, true, 2);
        r.slashes[r.slashAt(1) + F] |= CsUsdcBonds.Bonds.PAID;
        Check.eq(10_000_000_000L, r.unpaidShares());
        byte[] l = new byte[CsUsdcBonds.Bonds.HEAD + 3 * CsUsdcBonds.Bonds.PAY];
        l[CsUsdcBonds.Bonds.HEAD + CsUsdcBonds.Bonds.PAY + 40] = 1;
        r.payouts.put(9L, l);
        Check.eq("220000.000000|10000.000000|9:1/3", r.reserveText());
    }
}
