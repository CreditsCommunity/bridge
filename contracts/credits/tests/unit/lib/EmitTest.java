import java.math.BigDecimal;

/**
 * The one emitted CS transfer (plan Task 8, S6; Global "Moving CS"; L1): at most 10^8, rounded down to
 * 6 decimals, and BigDecimal.valueOf(d) <= intended for the double sent (moved from AmtTest).
 */
final class EmitTest {

    static void testEmittableRoundsDownAndCaps() {
        Check.eq("100000000.000000", CsUsdcLib.Emit.emittable(new BigDecimal("250000000.5")).toPlainString());
        Check.eq("1.234567", CsUsdcLib.Emit.emittable(new BigDecimal("1.2345679")).toPlainString());
        BigDecimal e = CsUsdcLib.Emit.emittable(new BigDecimal("99999999.999999"));
        Check.isTrue(BigDecimal.valueOf(e.doubleValue()).compareTo(e) <= 0);
        Check.eq("0.000000", CsUsdcLib.Emit.emittable(BigDecimal.ZERO).toPlainString());
        Check.eq("0.000000", CsUsdcLib.Emit.emittable(null).toPlainString());
        Check.eq("0.000000", CsUsdcLib.Emit.emittable(new BigDecimal("-1")).toPlainString());
        Check.eq("0.000000", CsUsdcLib.Emit.emittable(new BigDecimal("0.0000009")).toPlainString());
    }

    static void testToDoubleNeverAboveIntended() {
        Check.eq(1.234567, CsUsdcLib.Emit.toDouble(new BigDecimal("1.234567")));
        Check.eq(1.0E8, CsUsdcLib.Emit.toDouble(new BigDecimal("100000000.000000")));
        // every emittable amount passes the L1 check, over a spread of magnitudes and digits
        BigDecimal v = new BigDecimal("0.000001");
        for (int i = 0; i < 2000; i++) {
            BigDecimal e = CsUsdcLib.Emit.emittable(v);
            double d = CsUsdcLib.Emit.toDouble(e);
            Check.isTrue(BigDecimal.valueOf(d).compareTo(e) <= 0, "L1 at " + e);
            Check.isTrue(e.subtract(BigDecimal.valueOf(d)).compareTo(new BigDecimal("0.000003")) <= 0, "close at " + e);
            v = v.multiply(new BigDecimal("1.0137")).add(new BigDecimal("0.000013")).setScale(6, java.math.RoundingMode.DOWN);
            if (v.compareTo(new BigDecimal("100000000")) > 0) {
                v = new BigDecimal("0.000007");
            }
        }
        // an amount whose double reads back above it is refused, never sent larger
        Check.throwsPrefix("amount", () -> CsUsdcLib.Emit.toDouble(new BigDecimal("0.0999999999999999999")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Emit.toDouble(new BigDecimal("-1")));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Emit.toDouble(BigDecimal.ZERO));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Emit.toDouble(new BigDecimal("100000000.000001")));
    }
}
