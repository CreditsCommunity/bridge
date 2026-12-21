import java.util.Map;
import java.math.BigDecimal;
import java.math.BigInteger;

final class AmtTest {

    static void testNormalisesScaleAndExponent() {
        Check.eq("5.000000", CsUsdcLib.Amt.usdc(new BigDecimal("5.000000000")).toPlainString());
        Check.eq("1000.000000", CsUsdcLib.Amt.usdc(new BigDecimal("1E+3")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(new BigDecimal("0.0000001")));     // 7 decimals
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(new BigDecimal("0.000000001")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(BigDecimal.ZERO));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(new BigDecimal("-0")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(new BigDecimal("-1")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(new BigDecimal("1E+99")));  // > 10^15 csUSDC
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.usdc(null));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.cs(new BigDecimal("100000000.000001")));
        Check.eq("100000000.000000", CsUsdcLib.Amt.cs(new BigDecimal("1E+8")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.cs(new BigDecimal("0.0000001")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.cs(BigDecimal.ZERO));
        Check.eq("0.000000", CsUsdcLib.Amt.price(BigDecimal.ZERO).toPlainString());
        Check.eq("0.020000", CsUsdcLib.Amt.price(new BigDecimal("0.02")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.price(new BigDecimal("-0.000001")));
        // C-1: the vectors' clamp (testvectors/certs.json mintPrice): the vault maximum is Amt's, and every signed value prices
        Map<String, Object> mp = TestJson.obj(TestJson.vectors("certs.json").get("mintPrice"));
        long max = Long.parseLong((String) mp.get("max"));
        CsUsdcLib.Amt.price(BigDecimal.valueOf(max, 6));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.price(BigDecimal.valueOf(max + 1, 6)));
        for (Object o : TestJson.list(mp.get("clamp"))) {
            Map<String, Object> v = TestJson.obj(o);
            java.math.BigInteger dep = new java.math.BigInteger((String) v.get("deposit"));
            java.math.BigInteger signed = dep.min(java.math.BigInteger.valueOf(max));
            Check.eq(v.get("signed"), signed.toString());
            CsUsdcLib.Amt.price(new BigDecimal(signed, 6));
        }
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.price(new BigDecimal("0.0000001")));
    }

    static void testUnitsConversion() {
        Check.eq(new BigInteger("199950000"), CsUsdcLib.Amt.units(new BigDecimal("199.95")));
        Check.eq(BigInteger.ZERO, CsUsdcLib.Amt.units(BigDecimal.ZERO));
        Check.eq(new BigInteger("1"), CsUsdcLib.Amt.units(new BigDecimal("0.000001")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.units(new BigDecimal("0.0000001")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Amt.units(new BigDecimal("-1")));
    }
}
