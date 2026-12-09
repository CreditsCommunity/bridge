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
        for (int i = 0; i < 16; i++) {
            b.addBondDeposit("W" + i, d("10000"), bond, 1L);
        }
        Check.throwsPrefix("limit", () -> b.addBondDeposit("W16", d("10000"), bond, 1L));
        b.addBondDeposit("W3", d("10000"), bond, 5L);
        Check.eq("20000.000000", b.bondDeposits.get("W3").toPlainString());
    }
}
