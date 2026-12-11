//! module: Amt
//! requires: Err
    /** Amounts and prices (§4.2): csUSDC, CS and prices at scale 6; units of 10^-6. */
    static final class Amt {
        static final BigDecimal ZERO = BigDecimal.ZERO.setScale(6);
        static final BigDecimal UNIT = new BigDecimal("0.000001");
        /** Largest csUSDC amount accepted anywhere: far above any USDC supply, below absurd values. */
        static final BigDecimal MAX_USDC = new BigDecimal("1000000000000000");
        /** Largest CS amount in one payment or one emitted transfer (L1: a double holds 15 digits). */
        static final BigDecimal MAX_CS = new BigDecimal("100000000");
        /** Largest price (csUSDC per CS): a price times MAX_CS stays below MAX_USDC. */
        static final BigDecimal MAX_PRICE = new BigDecimal("1000000");

        private Amt() {
        }

        /**
         * The magnitude rules every argument passes before any rescaling (fix round 1: a setScale or
         * a stripTrailingZeros of a value like 1E+5000000 or 1E-5000000 costs seconds and memory on
         * the executor shared by every contract): a non-zero v with more than maxDigits integer
         * digits, or with more than 6 decimals, is refused (`amount`) from its precision and scale
         * alone (long arithmetic: the scale may be ±2^31). stripTrailingZeros runs only when the
         * scale exceeds 6 by less than the precision, so its work is bounded by the digits given.
         * Zero passes (its rescaling costs nothing; callers normalise it to ZERO).
         */
        static void sane(BigDecimal v, int maxDigits, String what) {
            if (v.signum() == 0) {
                return;
            }
            long precision = v.precision();
            if (precision - v.scale() > maxDigits) {
                throw Err.err("amount", what + " too large");
            }
            if (v.scale() > 6 && ((long) v.scale() - precision >= 6 || v.stripTrailingZeros().scale() > 6)) {
                throw Err.err("amount", what + " has more than 6 decimals");
            }
        }

        /** v at scale 6 if 0 ≤ v ≤ max with at most 6 decimals (positive when positive is set). */
        private static BigDecimal checked(BigDecimal v, BigDecimal max, boolean positive, String what) {
            if (v == null) {
                throw Err.err("amount", what + " missing");
            }
            if (positive ? v.signum() <= 0 : v.signum() < 0) {
                throw Err.err("amount", what + (positive ? " must be positive" : " must not be negative"));
            }
            if (v.signum() == 0) {
                return ZERO;
            }
            sane(v, 20, what);              // every max here is below 10^20
            if (v.compareTo(max) > 0) {
                throw Err.err("amount", what + " above " + max.toPlainString());
            }
            return v.setScale(6, RoundingMode.UNNECESSARY);
        }

        /** A csUSDC amount: positive, at most 6 decimals, at most 10^15. */
        static BigDecimal usdc(BigDecimal v) {
            return checked(v, MAX_USDC, true, "csUSDC amount");
        }

        /** A csUSDC amount that may be zero (allowances). */
        static BigDecimal usdcOrZero(BigDecimal v) {
            return checked(v, MAX_USDC, false, "csUSDC amount");
        }

        /** A CS amount: positive, at most 6 decimals, at most 10^8. */
        static BigDecimal cs(BigDecimal v) {
            return checked(v, MAX_CS, true, "CS amount");
        }

        /** A price in csUSDC per CS: at least 0 (0 = no limit where allowed), at most 6 decimals. */
        static BigDecimal price(BigDecimal v) {
            return checked(v, MAX_PRICE, false, "price");
        }

        /** csUSDC (or a price) in 10^-6 units: the EVM amount, no rescaling (D23). */
        static BigInteger units(BigDecimal v) {
            return checked(v, MAX_USDC, false, "amount").unscaledValue();
        }

        /**
         * What one emitted transfer may carry of owed CS (L1): at most 10^8, rounded down to 6
         * decimals, lowered by 10^-6 while the double would carry more than intended.
         */
        static BigDecimal emittable(BigDecimal owed) {
            if (owed == null || owed.signum() <= 0) {
                return ZERO;
            }
            BigDecimal e = owed.min(MAX_CS).setScale(6, RoundingMode.DOWN);
            for (int i = 0; i < 3 && e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0; i++) {
                e = e.subtract(UNIT);
            }
            if (e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0) {
                throw Err.err("amount", "not representable as a double: " + e.toPlainString());
            }
            return e.signum() > 0 ? e : ZERO;
        }
    }
