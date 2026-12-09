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
        Check.throwsPrefix("state", () -> b.setReturn(W, X));      // D24: needs a claim or a bond deposit
        b.credit(W, d("1"));
        b.credit(W2, d("1"));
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

    private static CsUsdcBridge.CsBook fullTable() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        for (int i = 0; i < (int) CsUsdcBridge.MAX_CLAIMABLE; i++) {
            b.credit(Keys.wallet(6, i), d("10").add(BigDecimal.valueOf(i)));
        }
        return b;
    }

    /**
     * D24: a full claim table never drops or displaces a claim ≥ 0.001 CS: a credit to a new wallet
     * is refused (limit) before any change; existing entries still grow; a delivery frees a slot;
     * only undeliverable claims (< 0.001) are displaced, into the CS dust (I4 exact).
     */
    static void testFullClaimTableRefusesWithoutLoss() {
        CsUsdcBridge.CsBook b = fullTable();
        int n = (int) CsUsdcBridge.MAX_CLAIMABLE;
        b.credit(Keys.wallet(6, 7), d("0.0005"));     // an existing entry grows
        BigDecimal total = b.sumClaimable();
        Check.isTrue(!b.canCredit(A));
        Check.throwsPrefix("limit", () -> b.checkCredit(A));
        Check.throwsPrefix("limit", () -> b.credit(A, d("100000")));
        Check.eq(total, b.sumClaimable());
        Check.eq(n, b.claimableCount());
        Check.eq("0.000000", b.dust.toPlainString());
        // a delivery (deliverCs is open to anyone) frees the slot
        Check.eq("10.000000", b.takeForDelivery(Keys.wallet(6, 0)).toPlainString());
        Check.isTrue(b.canCredit(A));
        b.credit(A, d("100000"));
        Check.eq(n, b.claimableCount());
        // an undeliverable leftover is displaced into the dust: the smallest, ties to the lowest key
        b.takeForDelivery(Keys.wallet(6, 7));         // 17.0005 -> 17.000500 delivered, nothing left
        b.credit(Keys.wallet(6, 7), d("0.0004"));
        b.takeForDelivery(Keys.wallet(6, 1));
        b.credit(Keys.wallet(6, 1), d("0.0004"));     // two claims of 0.0004: wallet 1 has the lower key
        BigDecimal before = b.sumClaimable().add(b.dust);
        b.credit(W, d("3"));
        Check.eq("0.000000", b.claimableOf(Keys.wallet(6, 1)).toPlainString());
        Check.eq("0.0004", b.claimableOf(Keys.wallet(6, 7)).toPlainString());
        Check.eq(d("0.0004"), b.dust.stripTrailingZeros());
        Check.eq(before.add(d("3")), b.sumClaimable().add(b.dust));
        Check.eq(n, b.claimableCount());
    }

    /** withdrawBondDeposit's move: a full table refuses `limit` and the deposit stays whole. */
    static void testBondToClaimRefusesOnFullTable() {
        CsUsdcBridge.CsBook b = fullTable();
        b.addBondDeposit(W, d("10000"), d("100000"), 1L);
        Check.throwsPrefix("limit", () -> b.bondToClaim(W));
        Check.eq("10000.000000", b.bondDeposit(W).toPlainString());
        Check.eq(1L, b.bondDepositAt(W));
        b.takeForDelivery(Keys.wallet(6, 3));
        Check.eq("10000.000000", b.bondToClaim(W).toPlainString());
        Check.isTrue(b.bondDeposit(W) == null);
        Check.eq("10000", b.claimableOf(W).stripTrailingZeros().toPlainString());
    }

    /** A full table: an eviction skips a deposit whose wallet cannot get a claim slot. */
    static void testEvictionSkipsWalletWithoutClaimSlot() {
        CsUsdcBridge.CsBook b = fullTable();
        fill(b, 64, 1000L);
        // no depositor holds a claim entry and no claim is undeliverable: nothing can be evicted
        Check.throwsPrefix("limit", () -> b.addBondDeposit(N, d("10000"), d("100000"), 1000L + WEEK));
        Check.eq(64, b.bondDepositCount());
        // w(9) holds a claim entry: it is the one evicted (its deposit is added to that claim)
        CsUsdcBridge.CsBook c = fullTable();
        c.takeForDelivery(Keys.wallet(6, 0));
        fill(c, 64, 1000L);
        c.credit(w(9), d("1"));                       // takes the freed slot
        c.addBondDeposit(N, d("10000"), d("100000"), 1000L + WEEK);
        Check.eq(w(9), c.evictedWallet);
        Check.eq("10001", c.claimableOf(w(9)).stripTrailingZeros().toPlainString());
    }

    static void testReturnAddressBound() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        int n = CsUsdcBridge.MAX_RETURN_ADDRESSES;
        for (int i = 0; i < n + 1; i++) {
            b.credit(Keys.wallet(6, i), d("1"));
        }
        b.credit(W, d("1"));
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

    /** D24: the return address is dropped once the wallet has neither a claim nor a bond deposit. */
    static void testReturnAddressDroppedWhenIdle() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit(W, d("5"));
        b.setReturn(W, X);
        b.addBondDeposit(W, d("10000"), d("100000"), 1L);
        b.takeForDelivery(W);                         // claim gone, deposit left: kept
        Check.eq(X, b.returnOf(W));
        Check.eq("10000.000000", b.bondToClaim(W).toPlainString());   // deposit -> claim: kept
        Check.eq(X, b.returnOf(W));
        b.takeForDelivery(W);                         // neither: dropped
        Check.isTrue(!b.hasReturn(W));
        b.addBondDeposit(W2, d("10000"), d("100000"), 1L);
        b.setReturn(W2, X);
        b.removeBondDeposit(W2);                      // (applyRelayer) deposit gone, no claim: dropped
        Check.isTrue(!b.hasReturn(W2));
    }

}
