//! module: Emit
//! requires: Amt Err
    /**
     * The one emitted CS transfer of a call (Global "Moving CS", spec §4.2 and §5.6; L1; moved here from
     * Amt, S6): at most 10^8 CS, rounded down to 6 decimals, and the double handed to sendTransaction
     * must read back no larger than intended: BigDecimal.valueOf(d) <= intended, else the amount is
     * lowered by 0.000001. Note (kept from the legacy contract): BigDecimal.valueOf(d) is
     * new BigDecimal(Double.toString(d)), and JDK 11's Double.toString is not always the shortest
     * decimal that reads back as d (JDK-4511638, fixed in JDK 19); the check uses exactly the text the
     * executor's JDK 11 produces, so it is deterministic on every node, and a later JDK may print a
     * shorter text for the same double (never a larger value: both read back as d).
     */
    static final class Emit {
        private Emit() {
        }

        /** What one emitted transfer may carry of owed CS (L1); ZERO for nothing. */
        static BigDecimal emittable(BigDecimal owed) {
            if (owed == null || owed.signum() <= 0) {
                return Amt.ZERO;
            }
            BigDecimal e = owed.min(Amt.MAX_CS).setScale(6, RoundingMode.DOWN);
            for (int i = 0; i < 3 && e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0; i++) {
                e = e.subtract(Amt.UNIT);
            }
            if (e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0) {
                throw Err.err("amount", "not representable as a double");
            }
            return e.signum() > 0 ? e : Amt.ZERO;
        }

        /**
         * The double for sendTransaction of an emittable v: positive, at most 10^8, and
         * BigDecimal.valueOf(d) <= v (L1), else `amount` (never a larger transfer than intended).
         */
        static double toDouble(BigDecimal v) {
            double d = v.doubleValue();
            if (v.signum() <= 0 || v.compareTo(Amt.MAX_CS) > 0 || BigDecimal.valueOf(d).compareTo(v) > 0) {
                throw Err.err("amount", "not emittable");
            }
            return d;
        }
    }
