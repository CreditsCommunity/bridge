import java.math.BigDecimal;

final class CsBookTest {

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    static void testDeliverRoundsDownKeepsRest() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit("A", d("1.2345679"));
        Check.eq("1.234567", b.takeForDelivery("A").toPlainString());
        Check.eq("0.0000009", b.claimableOf("A").toPlainString());
    }

    static void testDeliverBelowDustRefused() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit("A", d("0.0009"));
        Check.throwsPrefix("amount", () -> b.takeForDelivery("A"));
        Check.eq("0.0009", b.claimableOf("A").toPlainString());
        Check.throwsPrefix("amount", () -> b.takeForDelivery("nobody"));
        b.credit("A", d("0.0001"));
        Check.eq("0.001000", b.takeForDelivery("A").toPlainString());
        Check.isTrue(!b.claimable.containsKey("A"), "a zero claim is removed");
    }

    static void testDeliverCapsAt1e8() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        b.credit("A", d("150000000.5"));
        Check.eq("100000000.000000", b.takeForDelivery("A").toPlainString());
        Check.eq("50000000.500000", b.claimableOf("A").toPlainString());
    }

    static void testReturnAddressDefaultsToWallet() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        Check.eq("W", b.returnOf("W"));
        b.setReturn("W", "X");
        Check.eq("X", b.returnOf("W"));
        Check.eq("W2", b.returnOf("W2"));
        b.setReturn("W", "W");
        Check.isTrue(!b.returnAddr.containsKey("W"), "returning to itself is the default");
    }

    static void testBondDepositRules() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        BigDecimal bond = d("100000");
        Check.throwsPrefix("bond", () -> b.addBondDeposit("A", d("9999"), bond, 1L));
        Check.isTrue(b.bondDeposits.isEmpty());
        Check.eq("60000.000000", b.addBondDeposit("A", d("60000"), bond, 1L).toPlainString());
        Check.throwsPrefix("bond", () -> b.addBondDeposit("A", d("50000"), bond, 2L));
        Check.eq("60000.000000", b.bondDeposits.get("A").toPlainString());
        Check.eq(1L, b.bondDepositAt.get("A"));
        Check.eq("100000.000000", b.addBondDeposit("A", d("40000"), bond, 3L).toPlainString());
        Check.eq(3L, b.bondDepositAt.get("A"));
        Check.eq("100000.000000", b.removeBondDeposit("A").toPlainString());
        Check.isTrue(b.bondDeposits.isEmpty() && b.bondDepositAt.isEmpty());
        Check.throwsPrefix("bond", () -> b.removeBondDeposit("A"));
        fill(b, 64, 1L);
        Check.throwsPrefix("limit", () -> b.addBondDeposit("W64", d("10000"), bond, 1L));
        b.addBondDeposit("W03", d("10000"), bond, 5L);
        Check.eq("20000.000000", b.bondDeposits.get("W03").toPlainString());
    }

    private static void fill(CsUsdcBridge.CsBook b, int n, long at) {
        for (int i = 0; i < n; i++) {
            b.addBondDeposit(String.format("W%02d", i), d("10000"), d("100000"), at);
        }
    }

    private static final long WEEK = 7L * 24 * 3600 * 1000;

    static void testFullTableEvictsStaleUnappliedDeposit() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 2000L);
        b.bondDepositAt.put("W07", 1000L);
        long now = 1000L + WEEK;
        Check.eq("10000.000000", b.addBondDeposit("N", d("10000"), d("100000"), now).toPlainString());
        Check.eq("W07", b.evictedWallet);
        Check.eq("10000.000000", b.evictedAmount.toPlainString());
        Check.eq("10000.000000", b.claimableOf("W07").toPlainString());
        Check.isTrue(!b.bondDeposits.containsKey("W07") && !b.bondDepositAt.containsKey("W07"));
        Check.eq(64, b.bondDeposits.size());
        Check.eq(now, b.bondDepositAt.get("N"));
        // a payment that fails validation evicts nothing
        CsUsdcBridge.CsBook c = new CsUsdcBridge.CsBook();
        fill(c, 64, 1000L);
        Check.throwsPrefix("bond", () -> c.addBondDeposit("N", d("9999"), d("100000"), 1000L + WEEK));
        Check.eq(64, c.bondDeposits.size());
        Check.isTrue(c.claimable.isEmpty());
    }

    static void testFullTableWithOnlyFreshDepositsRefuses() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 1000L);
        Check.throwsPrefix("limit", () -> b.addBondDeposit("N", d("10000"), d("100000"), 1000L + WEEK - 1));
        Check.eq(64, b.bondDeposits.size());
        Check.isTrue(b.claimable.isEmpty());
        Check.isTrue(b.evictedWallet == null);
    }

    static void testEvictionOrderAndApplicants() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        fill(b, 64, 1000L);
        b.bondDepositAt.put("W10", 500L);
        CsUsdcBridge.CsBook.Applied applied = w -> w.equals("W00") || w.equals("W01") || w.equals("W10");
        long now = 1000L + WEEK;
        b.addBondDeposit("N1", d("10000"), d("100000"), now, applied);
        Check.eq("W02", b.evictedWallet);                 // W10 has an application; tie goes to wallet order, W00/W01 applied
        b.addBondDeposit("N2", d("10000"), d("100000"), now, applied);
        Check.eq("W03", b.evictedWallet);
        CsUsdcBridge.CsBook.Applied none = w -> false;
        b.addBondDeposit("N3", d("10000"), d("100000"), now, none);
        Check.eq("W10", b.evictedWallet);                 // oldest last payment first
        b.addBondDeposit("N4", d("10000"), d("100000"), now, none);
        Check.eq("W00", b.evictedWallet);
        // an existing depositor never evicts anyone
        b.addBondDeposit("W05", d("10000"), d("100000"), now, none);
        Check.isTrue(b.evictedWallet == null);
    }
}
