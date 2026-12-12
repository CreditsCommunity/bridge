/**
 * The slimmed reserve of Task 12 (spec §5.6.1, §5.6.4; plan Tasks 12-14): the getSlash and getReserve texts over
 * slash records and payout lists (filled by Tasks 13-14), and the unpaid prover shares.
 */
final class ReserveTest {

    static CsUsdcBonds.Slash slash(long id, long cs, boolean paid) {
        CsUsdcBonds.Slash s = new CsUsdcBonds.Slash();
        s.id = id;
        s.node = Keys.key(2, (int) id);
        s.signer = String.format("0x%040x", id + 1);
        s.at = 1_700_000_000_000L + id;
        s.prover = Keys.key(3, (int) id);
        s.cs = cs;
        s.left = cs;
        s.proverShare = cs / 10;
        s.proverPaid = paid;
        return s;
    }

    static void testSlashText() {
        CsUsdcBonds.Reserve r = new CsUsdcBonds.Reserve();
        Check.eq("", r.text(0));
        CsUsdcBonds.Slash s = slash(0, 100_000_000_000L, false);
        s.falseId = 7;
        r.slashes.put(0L, s);
        Check.eq("0|" + Keys.wallet(2, 0) + "|0x0000000000000000000000000000000000000001|1700000000000|" + Keys.wallet(3, 0)
                + "|100000.000000|100000.000000|10000.000000|0|7|0||0", r.text(0));
        s.evidence = Keys.key(4, 0);
        s.appealAt = 5;
        s.upheld = true;
        Check.isTrue(r.text(0).endsWith("|5|" + CsUsdcBonds.Enc.of(Keys.key(4, 0)) + "|1"), r.text(0));
    }

    static void testReserveText() {
        CsUsdcBonds.Reserve r = new CsUsdcBonds.Reserve();
        Check.eq("0.000000|0.000000|", r.text());
        r.total = 150_000_000_000L;
        r.slashes.put(0L, slash(0, 100_000_000_000L, false));
        r.slashes.put(1L, slash(1, 50_000_000_000L, true));
        Check.eq(10_000_000_000L, r.unpaidShares());
        byte[] l = new byte[3 * CsUsdcBonds.Reserve.PAY];
        l[CsUsdcBonds.Reserve.PAY + 40] = 1;
        r.payouts.put(9L, l);
        Check.eq("150000.000000|10000.000000|9:1/3", r.text());
    }
}
