import java.math.BigDecimal;
import java.math.BigInteger;

final class AmtTest {

    static void testNormalisesScaleAndExponent() {
        Check.eq("5.000000", CsUsdcBridge.Amt.usdc(new BigDecimal("5.000000000")).toPlainString());
        Check.eq("1000.000000", CsUsdcBridge.Amt.usdc(new BigDecimal("1E+3")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(new BigDecimal("0.0000001")));     // 7 decimals
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(new BigDecimal("0.000000001")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(BigDecimal.ZERO));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(new BigDecimal("-0")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(new BigDecimal("-1")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(new BigDecimal("1E+99")));  // > 10^15 csUSDC
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.usdc(null));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.cs(new BigDecimal("100000000.000001")));
        Check.eq("100000000.000000", CsUsdcBridge.Amt.cs(new BigDecimal("1E+8")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.cs(new BigDecimal("0.0000001")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.cs(BigDecimal.ZERO));
        Check.eq("0.000000", CsUsdcBridge.Amt.price(BigDecimal.ZERO).toPlainString());
        Check.eq("0.020000", CsUsdcBridge.Amt.price(new BigDecimal("0.02")).toPlainString());
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.price(new BigDecimal("-0.000001")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.price(new BigDecimal("0.0000001")));
    }

    static void testEmittableRoundsDownAndCaps() {
        Check.eq("100000000.000000", CsUsdcBridge.Amt.emittable(new BigDecimal("250000000.5")).toPlainString());
        Check.eq("1.234567", CsUsdcBridge.Amt.emittable(new BigDecimal("1.2345679")).toPlainString());
        BigDecimal e = CsUsdcBridge.Amt.emittable(new BigDecimal("99999999.999999"));
        Check.isTrue(BigDecimal.valueOf(e.doubleValue()).compareTo(e) <= 0);
        Check.eq("0.000000", CsUsdcBridge.Amt.emittable(BigDecimal.ZERO).toPlainString());
    }

    static void testUnitsConversion() {
        Check.eq(new BigInteger("199950000"), CsUsdcBridge.Amt.units(new BigDecimal("199.95")));
        Check.eq(BigInteger.ZERO, CsUsdcBridge.Amt.units(BigDecimal.ZERO));
        Check.eq(new BigInteger("1"), CsUsdcBridge.Amt.units(new BigDecimal("0.000001")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.units(new BigDecimal("0.0000001")));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Amt.units(new BigDecimal("-1")));
    }
}
