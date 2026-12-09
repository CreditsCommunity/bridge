import java.math.BigDecimal;

final class LedgerTest {

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    static void testTransferMovesAndRemovesZero() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint("A", d("5"));
        l.transfer("A", "B", d("2.5"));
        Check.eq("2.500000", l.balance("A").toPlainString());
        Check.eq("2.500000", l.balance("B").toPlainString());
        l.transfer("A", "B", d("2.500000"));
        Check.isTrue(!l.balances.containsKey("A"), "a zero balance is removed");
        Check.eq("0.000000", l.balance("A").toPlainString());
        Check.eq("5.000000", l.balance("B").toPlainString());
        Check.throwsPrefix("amount", () -> l.transfer("A", "B", d("0.000001")));
        Check.throwsPrefix("amount", () -> l.transfer("B", "A", d("5.000001")));
        Check.throwsPrefix("amount", () -> l.transfer("B", "A", d("1.0000001")));
        Check.eq("5.000000", l.totalSupply.toPlainString());
    }

    static void testTransferFromWithinAllowance() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint("A", d("10"));
        l.approve("A", "S", d("4"));
        l.transferFrom("S", "A", "B", d("3"));
        Check.eq("1.000000", l.allowance("A", "S").toPlainString());
        Check.eq("7.000000", l.balance("A").toPlainString());
        Check.eq("3.000000", l.balance("B").toPlainString());
        Check.throwsPrefix("amount", () -> l.transferFrom("S", "A", "B", d("2")));
        Check.throwsPrefix("amount", () -> l.transferFrom("X", "A", "B", d("1")));
        Check.eq("1.000000", l.allowance("A", "S").toPlainString());
        l.transferFrom("S", "A", "B", d("1"));
        Check.eq("0.000000", l.allowance("A", "S").toPlainString());
        Check.isTrue(!l.allowed.containsKey("A"), "a used-up allowance is removed");
        // within allowance but beyond the balance
        l.approve("A", "S", d("100"));
        Check.throwsPrefix("amount", () -> l.transferFrom("S", "A", "B", d("6.000001")));
        Check.eq("100.000000", l.allowance("A", "S").toPlainString());
    }

    static void testApproveSetsNotAdds() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.approve("A", "S", d("5"));
        l.approve("A", "S", d("3"));
        Check.eq("3.000000", l.allowance("A", "S").toPlainString());
        Check.throwsPrefix("amount", () -> l.approve("A", "S", d("-1")));
        Check.throwsPrefix("amount", () -> l.approve("A", "S", d("0.0000001")));
        Check.throwsPrefix("amount", () -> l.approve("A", "S", d("1E+99")));
        Check.eq("3.000000", l.allowance("A", "S").toPlainString());
    }

    static void testApproveZeroRemoves() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.approve("A", "S", d("5"));
        l.approve("A", "T", d("1"));
        l.approve("A", "S", d("0"));
        Check.isTrue(!l.allowed.get("A").containsKey("S"), "a zero allowance is removed");
        l.approve("A", "T", d("0.000"));
        Check.isTrue(!l.allowed.containsKey("A"), "an owner without allowances is removed");
        Check.eq("0.000000", l.allowance("A", "S").toPlainString());
    }

    static void testAllowanceLimit20() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        for (int i = 0; i < 20; i++) {
            l.approve("A", "S" + i, d("1"));
        }
        Check.throwsPrefix("limit", () -> l.approve("A", "S20", d("1")));
        l.approve("A", "S3", d("7"));                // changing an existing one is fine
        l.approve("A", "S20", d("0"));               // a zero for a new spender stores nothing
        Check.eq(20, l.allowed.get("A").size());
        l.approve("A", "S0", d("0"));
        l.approve("A", "S20", d("1"));               // room again
        Check.eq(20, l.allowed.get("A").size());
    }

    static void testSelfTransferNoop() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint("A", d("5"));
        l.transfer("A", "A", d("2"));
        Check.eq("5.000000", l.balance("A").toPlainString());
        Check.throwsPrefix("amount", () -> l.transfer("A", "A", d("6")));
        Check.throwsPrefix("amount", () -> l.transfer("A", "A", d("0")));
        Check.eq("5.000000", l.totalSupply.toPlainString());
    }

    static void testMintBurnSupply() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint("A", d("5"));
        l.mint("B", d("3"));
        Check.eq("8.000000", l.totalSupply.toPlainString());
        l.burn("A", d("2"));
        Check.eq("6.000000", l.totalSupply.toPlainString());
        Check.eq("3.000000", l.balance("A").toPlainString());
        Check.throwsPrefix("amount", () -> l.burn("A", d("3.000001")));
        Check.throwsPrefix("amount", () -> l.mint("A", d("0")));
        // debit and credit move funds without changing the supply (escrow, fund)
        l.debit("A", d("1"));
        Check.eq("6.000000", l.totalSupply.toPlainString());
        Check.eq("2.000000", l.balance("A").toPlainString());
        l.credit("C", d("1"));
        Check.eq("1.000000", l.balance("C").toPlainString());
        Check.throwsPrefix("amount", () -> l.debit("A", d("2.000001")));
        l.burn("A", d("2"));
        Check.isTrue(!l.balances.containsKey("A"), "a burnt-out balance is removed");
        Check.eq("4.000000", l.totalSupply.toPlainString());
    }
}
