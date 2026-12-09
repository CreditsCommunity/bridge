import java.math.BigDecimal;

final class CsBookTest {

    static final String A = Keys.wallet(1, 0), W = Keys.wallet(1, 1), X = Keys.wallet(1, 2), W2 = Keys.wallet(1, 3),
            NOBODY = Keys.wallet(1, 4), N = Keys.wallet(9, 0), N1 = Keys.wallet(9, 1), N2 = Keys.wallet(9, 2),
            N3 = Keys.wallet(9, 3), N4 = Keys.wallet(9, 4);

    /** Wallet i of the deposit table: text order = i order (Keys). */
    static String w(int i) {
        return Keys.wallet(7, i);
    }

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    static void testDeliverRoundsDownKeepsRest() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit(A, d("1.2345679"));
        Check.eq("1.234567", b.takeForDelivery(A).toPlainString());
        Check.eq("0.0000009", b.claimableOf(A).toPlainString());
    }

    static void testDeliverBelowDustRefused() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit(A, d("0.0009"));
        Check.throwsPrefix("amount", () -> b.takeForDelivery(A));
        Check.eq("0.0009", b.claimableOf(A).toPlainString());
        Check.throwsPrefix("amount", () -> b.takeForDelivery(NOBODY));
        b.credit(A, d("0.0001"));
        Check.eq("0.001000", b.takeForDelivery(A).toPlainString());
        Check.eq(0, b.claimableCount());                 // a zero claim is removed
    }

    static void testDeliverCapsAt1e8() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit(A, d("150000000.5"));
        Check.eq("100000000.000000", b.takeForDelivery(A).toPlainString());
        Check.eq("50000000.500000", b.claimableOf(A).toPlainString());
    }

    static void testReturnAddressDefaultsToWallet() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        Check.eq(W, b.returnOf(W));
        b.setReturn(W, X);
        Check.eq(X, b.returnOf(W));
        Check.eq(W2, b.returnOf(W2));
        b.setReturn(W2, A);
        b.setReturn(W, W2);
        Check.eq(W2, b.returnOf(W));
        Check.eq(A, b.returnOf(W2));
        b.setReturn(W, W);
        Check.isTrue(!b.hasReturn(W), "returning to itself is the default");
        Check.eq(A, b.returnOf(W2));
    }

    static void testBondDepositRules() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        BigDecimal bond = d("100000");
        Check.throwsPrefix("bond", () -> b.addBondDeposit(A, d("9999"), bond, 1L));
        Check.eq(0, b.bondDepositCount());
        Check.eq("60000.000000", b.addBondDeposit(A, d("60000"), bond, 1L).toPlainString());
        Check.throwsPrefix("bond", () -> b.addBondDeposit(A, d("50000"), bond, 2L));
        Check.eq("60000.000000", b.bondDeposit(A).toPlainString());
        Check.eq(1L, b.bondDepositAt(A));
        Check.eq("100000.000000", b.addBondDeposit(A, d("40000"), bond, 3L).toPlainString());
        Check.eq(3L, b.bondDepositAt(A));
        Check.eq("100000.000000", b.removeBondDeposit(A).toPlainString());
        Check.isTrue(b.bondDepositCount() == 0 && b.bondDepositAt(A) == null);
        Check.throwsPrefix("bond", () -> b.removeBondDeposit(A));
        fill(b, 64, 1L);
        Check.throwsPrefix("limit", () -> b.addBondDeposit(w(64), d("10000"), bond, 1L));
        b.addBondDeposit(w(3), d("10000"), bond, 5L);
        Check.eq("20000.000000", b.bondDeposit(w(3)).toPlainString());
    }

    private static void fill(CsUsdcBridge.CsBook b, int n, long at) {
        for (int i = 0; i < n; i++) {
            b.addBondDeposit(w(i), d("10000"), d("100000"), at);
        }
    }

    private static final long WEEK = 7L * 24 * 3600 * 1000;

    static void testFullTableEvictsStaleUnappliedDeposit() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 2000L);
        b.putBondDeposit(w(7), b.bondDeposit(w(7)), 1000L);
        long now = 1000L + WEEK;
        Check.eq("10000.000000", b.addBondDeposit(N, d("10000"), d("100000"), now).toPlainString());
        Check.eq(w(7), b.evictedWallet);
        Check.eq("10000.000000", b.evictedAmount.toPlainString());
        Check.eq("10000.000000", b.claimableOf(w(7)).toPlainString());
        Check.isTrue(b.bondDeposit(w(7)) == null && b.bondDepositAt(w(7)) == null);
        Check.eq(64, b.bondDepositCount());
        Check.eq(now, b.bondDepositAt(N));
        // a payment that fails validation evicts nothing
        CsUsdcBridge.CsBook c = new CsUsdcBridge.CsBook();
        fill(c, 64, 1000L);
        Check.throwsPrefix("bond", () -> c.addBondDeposit(N, d("9999"), d("100000"), 1000L + WEEK));
        Check.eq(64, c.bondDepositCount());
        Check.isTrue(c.claimableCount() == 0);
    }

    static void testFullTableWithOnlyFreshDepositsRefuses() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 1000L);
        Check.throwsPrefix("limit", () -> b.addBondDeposit(N, d("10000"), d("100000"), 1000L + WEEK - 1));
        Check.eq(64, b.bondDepositCount());
        Check.isTrue(b.claimableCount() == 0);
        Check.isTrue(b.evictedWallet == null);
    }

    static void testEvictionOrderAndApplicants() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 1000L);
        b.putBondDeposit(w(10), b.bondDeposit(w(10)), 500L);
        CsUsdcBridge.CsBook.Applied applied = x -> x.equals(w(0)) || x.equals(w(1)) || x.equals(w(10));
        long now = 1000L + WEEK;
        b.addBondDeposit(N1, d("10000"), d("100000"), now, applied);
        Check.eq(w(2), b.evictedWallet);                 // W10 has an application; tie goes to wallet order, W00/W01 applied
        b.addBondDeposit(N2, d("10000"), d("100000"), now, applied);
        Check.eq(w(3), b.evictedWallet);
        CsUsdcBridge.CsBook.Applied none = x -> false;
        b.addBondDeposit(N3, d("10000"), d("100000"), now, none);
        Check.eq(w(10), b.evictedWallet);                 // oldest last payment first
        b.addBondDeposit(N4, d("10000"), d("100000"), now, none);
        Check.eq(w(0), b.evictedWallet);
        // an existing depositor never evicts anyone
        b.addBondDeposit(w(5), d("10000"), d("100000"), now, none);
        Check.isTrue(b.evictedWallet == null);
    }

    /** Claims keep their exact BigDecimal (scale and value) through the 49-byte record. */
    static void testClaimEncodingRoundTrip() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        String[] v = {"0.0000009", "1E+3", "123456789012345678901234.123456789012", "0.000000000001", "5"};
        for (int i = 0; i < v.length; i++) {
            b.credit(Keys.wallet(6, v.length - i), d(v[i]));
        }
        for (int i = 0; i < v.length; i++) {
            BigDecimal got = b.claimableOf(Keys.wallet(6, v.length - i));
            Check.eq(d(v[i]), got);
            Check.eq(d(v[i]).scale(), got.scale());
        }
        b.credit(Keys.wallet(6, 1), d("0.1"));
        Check.eq("5.1", b.claimableOf(Keys.wallet(6, 1)).toPlainString());
        Check.throwsPrefix("amount", () -> b.credit(A, new BigDecimal(java.math.BigInteger.ONE.shiftLeft(127), 0)));
        Check.throwsPrefix("amount", () -> b.credit(A, new BigDecimal(java.math.BigInteger.ONE, 200)));
        Check.throwsPrefix("address", () -> b.credit("A", d("1")));
        Check.eq(v.length, b.claimableCount());
        Check.eq(d("0.0000009").add(d("1E+3")).add(d("123456789012345678901234.123456789012"))
                .add(d("0.000000000001")).add(d("5.1")), b.sumClaimable());
    }

    /** Ties in the eviction go to the base58 text order, as with the former TreeMap, not to the key bytes. */
    static void testEvictionTieUsesTextOrder() {
        // two keys whose byte order and text order differ: 58^43 - 1 is "zzz...z" (43 characters), 58^43
        // is "2111...1" (44 characters): larger as a number, smaller as text
        java.math.BigInteger p = java.math.BigInteger.valueOf(58).pow(43);
        String sLo = CsUsdcBridge.Base58.encode(key32(p.subtract(java.math.BigInteger.ONE)));
        String sHi = CsUsdcBridge.Base58.encode(key32(p));
        Check.isTrue(sLo.compareTo(sHi) > 0, "text order differs from byte order for this pair: " + sLo + " " + sHi);
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 62, 2000L);
        b.addBondDeposit(sLo, d("10000"), d("100000"), 1000L);
        b.addBondDeposit(sHi, d("10000"), d("100000"), 1000L);
        b.addBondDeposit(N, d("10000"), d("100000"), 1000L + WEEK);
        Check.eq(sHi, b.evictedWallet);
    }

    private static byte[] key32(java.math.BigInteger v) {
        byte[] b = v.toByteArray();
        byte[] k = new byte[32];
        int n = Math.min(b.length, 32);
        System.arraycopy(b, b.length - n, k, 32 - n, n);
        return k;
    }

    /**
     * D24: a full claimable table never refuses a credit: the smallest claim gives way (to the
     * overflow) when the new one is larger, else the new one goes to the overflow; existing
     * entries always grow; the CS total (claims + overflow) is exact.
     */
    static void testFullClaimTableNeverRefuses() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        int n = CsUsdcBridge.MAX_CLAIMABLE;
        for (int i = 0; i < n; i++) {
            b.credit(Keys.wallet(6, i), d("10").add(BigDecimal.valueOf(i)));
        }
        b.credit(Keys.wallet(6, 7), d("0.0005"));     // existing entry grows: 17.0005
        BigDecimal total = b.sumClaimable();
        Check.eq(n, b.claimableCount());
        b.credit(A, d("5"));                          // smaller than every claim: overflow
        Check.eq("5", b.overflow.stripTrailingZeros().toPlainString());
        Check.eq("0.000000", b.claimableOf(A).toPlainString());
        b.credit(W, d("100000"));                     // larger: the smallest (wallet 0, 10 CS) gives way
        Check.eq("100000", b.claimableOf(W).toPlainString());
        Check.eq("0.000000", b.claimableOf(Keys.wallet(6, 0)).toPlainString());
        Check.eq("15", b.overflow.stripTrailingZeros().toPlainString());
        Check.eq(n, b.claimableCount());
        Check.eq(total.add(d("5")).add(d("100000")), b.sumClaimable().add(b.overflow));
        // ties on the smallest amount: the lowest key gives way
        b.credit(Keys.wallet(6, 0), d("11"));         // equals wallet 1's 11 CS: not larger -> overflow
        Check.eq("26", b.overflow.stripTrailingZeros().toPlainString());
        b.credit(X, d("11.5"));
        Check.eq("0.000000", b.claimableOf(Keys.wallet(6, 1)).toPlainString());
        Check.eq("11.5", b.claimableOf(X).toPlainString());
        // a delivery frees an entry
        b.takeForDelivery(W);
        Check.eq(n - 1, b.claimableCount());
        b.credit(N, d("0.000001"));
        Check.eq(n, b.claimableCount());
    }

    static void testReturnAddressBound() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        int n = CsUsdcBridge.MAX_RETURN_ADDRESSES;
        for (int i = 0; i < n; i++) {
            b.setReturn(Keys.wallet(6, i), A);
        }
        Check.throwsPrefix("limit", () -> b.setReturn(W, X));
        b.setReturn(Keys.wallet(6, 3), X);           // changing an existing one: fine
        Check.eq(X, b.returnOf(Keys.wallet(6, 3)));
        b.setReturn(W, W);                           // the default: stores nothing
        b.setReturn(Keys.wallet(6, 0), Keys.wallet(6, 0));
        b.setReturn(W, X);                           // room again
        Check.eq(X, b.returnOf(W));
    }
}
