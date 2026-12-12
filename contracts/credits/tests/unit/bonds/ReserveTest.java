/**
 * The slash reserve (spec §5.6.1, §5.6.4; plan Tasks 12-14), merged into Bonds and packed (Task 13): slash records
 * in slashId order, the last 256 kept, the prover share (10 % rounded down, 0 for a self-proof), the getSlash and
 * getReserve texts.
 */
final class ReserveTest {

    static final int SL = CsUsdcBonds.Bonds.SL;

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
        CsUsdcBonds.Recs.putLong(r.slashes, o + 112, 5);
        System.arraycopy(Keys.key(4, 0), 0, r.slashes, o + 120, 32);
        r.slashes[o + 152] |= CsUsdcBonds.Bonds.UPHELD;
        Check.isTrue(r.slashText(0).endsWith("|5|" + CsUsdcBonds.Enc.of(Keys.key(4, 0)) + "|1"), r.slashText(0));
        Check.eq(1L, add(r, 1, 50_000_000_000L, true, -1));                 // a self-proof by slashUnbound
        Check.isTrue(r.slashText(1).endsWith("|50000.000000|50000.000000|0.000000|0|-1|0||0"), r.slashText(1));
    }

    /** The last 256 records: the 257th evicts slashId 0; ids keep counting; the total keeps every slash. */
    static void testLast256() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        for (int i = 0; i < 257; i++) {
            Check.eq((long) i, add(r, i, 10, false, i));
        }
        Check.eq(256 * SL, r.slashes.length);
        Check.eq("", r.slashText(0));
        Check.isTrue(r.slashText(1).startsWith("1|" + Keys.wallet(2, 1) + "|"), r.slashText(1));
        Check.isTrue(r.slashText(256).startsWith("256|" + Keys.wallet(2, 256) + "|"), r.slashText(256));
        Check.eq(2570L, r.total);
        Check.eq(257L, r.nextId);
    }

    static void testReserveText() {
        CsUsdcBonds.Bonds r = new CsUsdcBonds.Bonds();
        Check.eq("0.000000|0.000000|", r.reserveText());
        add(r, 0, 100_000_000_000L, false, 0);
        add(r, 1, 50_000_000_000L, false, 1);
        add(r, 2, 70_000_000_000L, true, 2);
        r.slashes[r.slashAt(1) + 152] |= CsUsdcBonds.Bonds.PAID;
        Check.eq(10_000_000_000L, r.unpaidShares());
        byte[] l = new byte[3 * CsUsdcBonds.Bonds.PAY];
        l[CsUsdcBonds.Bonds.PAY + 40] = 1;
        r.payouts.put(9L, l);
        Check.eq("220000.000000|10000.000000|9:1/3", r.reserveText());
    }
}
