/**
 * Token's burn requests (plan Task 16; spec §5.5.1 `burns`, §5.5.4, revision 9.6 C1): ids from 0, the last 512 kept in
 * full in a ring that grows to its bound, no roots; the Burn relay fields of a kept record; the ledger's burn (fee to
 * the fund, the net burnt, I5) and EXCHANGE no longer counted as a holder (controller ruling, Task 16).
 */
final class BurnsTest {

    static final byte[] A = Keys.key(1, 0);
    static final byte[] TO = new byte[20];
    static final byte[] Z32 = new byte[32];

    static {
        TO[19] = 0x42;
    }

    private static String hex(byte[] b) {
        StringBuilder s = new StringBuilder("0x");
        for (byte x : b) {
            s.append(String.format("%02x", x & 0xff));
        }
        return s.toString();
    }

    static void testIdsFromZeroFieldsAndText() {
        CsUsdcToken.Ledger b = new CsUsdcToken.Ledger();
        Check.eq(0L, b.nextBurn);
        Check.eq("", b.burnText(0));
        Check.eq(0L, b.addBurn(0, A, TO, 4_950_000L, Z32, new byte[20], 1_000L));
        Check.eq(1L, b.nextBurn);
        String f = "0|0|" + hex(A) + "|" + hex(TO) + "|4950000|" + hex(Z32) + "|0x" + "00".repeat(20);
        Check.eq(f + "|1000", b.burnText(0));
        Check.eq("", b.burnText(1));
        Check.eq("", b.burnText(-1));
        Check.eq(CsUsdcToken.Ledger.BURN, b.ring.length);      // the ring grows one record at a time
    }

    /** Kind 1 carries creditsTo and fallback (migrate, Task 18). */
    static void testKindOneCarriesCreditsToAndFallback() {
        CsUsdcToken.Ledger b = new CsUsdcToken.Ledger();
        byte[] ct = Keys.key(3, 7);
        byte[] fb = new byte[20];
        fb[0] = 1;
        b.addBurn(1, A, TO, 7L, ct, fb, 5L);
        Check.eq("0|1|" + hex(A) + "|" + hex(TO) + "|7|" + hex(ct) + "|" + hex(fb) + "|5", b.burnText(0));
    }

    /** The last 512 kept, older ones gone (no root: the archives and replay keep them, C1); the ring stays 512. */
    static void testLast512KeptOlderEvicted() {
        CsUsdcToken.Ledger b = new CsUsdcToken.Ledger();
        int k = CsUsdcToken.Ledger.KEPT;
        for (int i = 0; i < k + 3; i++) {
            Check.eq((long) i, b.addBurn(0, A, TO, i + 1L, Z32, new byte[20], i));
        }
        Check.eq(k * CsUsdcToken.Ledger.BURN, b.ring.length);
        for (int i = 0; i < 3; i++) {
            Check.eq("", b.burnText(i));
        }
        Check.isTrue(b.burnText(3).startsWith("3|0|"), "id 3 kept");
        Check.isTrue(b.burnText(k + 2).endsWith("|" + (k + 3) + "|" + hex(Z32) + "|0x" + "00".repeat(20) + "|" + (k + 2)),
                "the newest kept");
        Check.eq("", b.burnText(k + 3));
    }

    /** The fee to the fund, the net burnt, a rest below 0.01 to the dust; every refusal before any change. */
    static void testLedgerBurn() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, 10_005_000L);
        l.burn(A, 10_000_000L, 50_000L);
        Check.eq(-1L, l.of(A));                      // 0.005 left: swept with the entry
        Check.eq(5_000L, l.dust);
        Check.eq(50_000L, l.fund);
        Check.eq(55_000L, l.supply);
        LedgerTest.i5(l);
        Check.throwsPrefix("amount", () -> l.burn(A, 1L, 0L));
        Check.throwsPrefix("address", () -> l.burn(CsUsdcToken.Ledger.EXCHANGE, 1L, 0L));
        Check.eq(55_000L, l.supply);
    }

    /** EXCHANGE is a system account: not counted among the holders, so users get the whole MAX_HOLDERS. */
    static void testExchangeNotAHolder() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(CsUsdcToken.Ledger.EXCHANGE, 5_000L);
        Check.eq(0, l.holders());
        l.credit(A, 2_000_000L);
        Check.eq(1, l.holders());
    }
}
