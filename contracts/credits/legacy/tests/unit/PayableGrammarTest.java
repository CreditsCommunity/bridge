import java.nio.charset.StandardCharsets;

final class PayableGrammarTest {

    private static byte[] u(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    static void testParsesCommands() {
        CsUsdcBridge.Payable.Cmd bond = CsUsdcBridge.Payable.parse(u("bond"));
        Check.eq(CsUsdcBridge.Payable.BOND, bond.kind);
        CsUsdcBridge.Payable.Cmd ask = CsUsdcBridge.Payable.parse(u("ask|0.02"));
        Check.eq(CsUsdcBridge.Payable.ASK, ask.kind);
        Check.eq("0.020000", ask.price.toPlainString());
        CsUsdcBridge.Payable.Cmd sell = CsUsdcBridge.Payable.parse(u("sell|0"));
        Check.eq(CsUsdcBridge.Payable.SELL, sell.kind);
        Check.isTrue(sell.price.signum() == 0, "sell|0 is any price");
        Check.eq("12.500000", CsUsdcBridge.Payable.parse(u("sell|12.5")).price.toPlainString());
        Check.eq("0.000001", CsUsdcBridge.Payable.parse(u("ask|0.000001")).price.toPlainString());
    }

    static void testRejectsMalformed() {
        byte[][] bad = {
            new byte[0],
            new byte[129],
            new byte[] {(byte) 0xff, (byte) 0xfe},
            u("ask"), u("ask|"), u("ask|0.02|x"), u("ask| 0.02"), u("ask|1e-2"), u("ask|-0.02"),
            u("ask|0.0000001"), u("ask|0.000000001"), u("ASK|0.02"), u("buy|1"), u("bond|x"),
            u("ask|0"), u("ask|.5"), u("ask|1."), u("ask|+1"), u("sell|"), u("sell|2000000"),
            u("bond "), u(" bond"), u("sell"), u("|"), u("bond|"),
        };
        for (int i = 0; i < bad.length; i++) {
            final byte[] b = bad[i];
            final int n = i;
            try {
                CsUsdcBridge.Payable.parse(b);
                throw new AssertionError("case " + n + " was accepted");
            } catch (IllegalStateException e) {
                String m = e.getMessage();
                Check.isTrue(m.startsWith("amount:") || m.startsWith("state:"), "case " + n + ": " + m);
            }
        }
        Check.isTrue(CsUsdcBridge.Payable.parse(u("sell|" + "0".repeat(123))).price.signum() == 0, "128 bytes is allowed");
    }
}
