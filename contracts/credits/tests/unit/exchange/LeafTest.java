/** The debit leaf of R3 (spec §5.7.2; Task 9 fix round 1) against the Python reference certs.debit_leaf. */
final class LeafTest {

    static byte[] record(long id, long creditId, long kind, byte[] wallet, long units) {
        byte[] r = new byte[72];
        CsUsdcExchange.Recs.putLong(r, 0, id);
        CsUsdcExchange.Recs.putLong(r, 8, creditId);
        CsUsdcExchange.Recs.putLong(r, 16, kind);
        System.arraycopy(wallet, 0, r, 24, 32);
        CsUsdcExchange.Recs.putLong(r, 56, units);
        CsUsdcExchange.Recs.putLong(r, 64, 1_700_000_000_000L);    // the time is not in the leaf
        return r;
    }

    /** Enc.u64 is one 32-byte big-endian word (pad32), also at 2^63 - 1. */
    static void testU64PadsTo32() {
        byte[] one = CsUsdcExchange.Enc.u64(1L);
        Check.eq(32, one.length);
        for (int i = 0; i < 31; i++) {
            Check.eq((byte) 0, one[i]);
        }
        Check.eq((byte) 1, one[31]);
        byte[] max = CsUsdcExchange.Enc.u64(Long.MAX_VALUE);
        Check.eq(32, max.length);
        Check.eq("0x0000000000000000000000000000000000000000000000007fffffffffffffff", CsUsdcExchange.Enc.of(max));
    }

    static void testLeafEqualsReference() {
        byte[] w = new byte[32];
        for (int i = 0; i < 32; i++) {
            w[i] = (byte) i;
        }
        Check.eq("0x86c60b08556d0fc25745da9434722e0492452532cb382abe34ad1af13749cacb",
                CsUsdcExchange.Enc.of(CsUsdcExchange.leaf(record(7, 3, 1, w, 475_000L))));
        byte[] ff = new byte[32];
        java.util.Arrays.fill(ff, (byte) 0xff);
        Check.eq("0x919b8712fb31118055518ddc86b822d6e581b6fe9b01a21e2fd24e3b947f9c48", CsUsdcExchange.Enc.of(
                CsUsdcExchange.leaf(record(Long.MAX_VALUE, Long.MAX_VALUE, 2, ff, Long.MAX_VALUE))));
    }
}
