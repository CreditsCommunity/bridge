//! module: MintParams
    /**
     * Mint's parameters and the conversion arithmetic of a mint order (spec §5.5b step 3, revision 8 §5.7.1 step 2, R2).
     * Amounts are 10^-6 csUSDC units; rate and swapFee are parts per million. The decision kinds that change them come
     * with the witness (Task 21).
     *
     * split(a): bridge = min(bridgeFee, a) (none while blocked); n = a - bridge; budget = min(floor(rate x n),
     * conversionMax), raised to conversionMin when n >= 10 x conversionMin (none while blocked, nor for a recipient that
     * can never be delivered a claim, N8); swap = ceil(swapFee x budget) is charged on the budget whether or not it fills
     * (R2). The order is fee = bridge + swap, conversion = budget - swap, net = a - bridge - budget, so net + fee +
     * conversion = a.
     */
    static final class MintParams implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        /** Hard cap of a mint order (spec §11: MAX_DEPOSIT 1,000,000 csUSDC). */
        static final long MAX_DEPOSIT = 1_000_000_000_000L;
        static final long PPM = 1_000_000L;
        long bridgeFee = 50_000L;
        long minDeposit = 5_000_000L;
        long rate = 20_000L;
        long convMin = 1_000_000L;
        long convMax = 20_000_000L;
        long swapFee = 1_000L;

        /** {net, fee, conversion} of a deposit of a units. */
        long[] split(long a, boolean blocked, boolean noConversion) {
            long bridge = blocked ? 0 : Math.min(bridgeFee, a);
            long n = a - bridge;
            long budget = 0;
            long swap = 0;
            if (!blocked && !noConversion) {
                budget = Math.min(n * rate / PPM, convMax);
                if (budget < convMin && n >= 10 * convMin) {
                    budget = convMin;
                }
                swap = (budget * swapFee + PPM - 1) / PPM;
            }
            return new long[] {n - budget, bridge + swap, budget - swap};
        }

        /** getParams: bridgeFee|minDeposit|conversionRate|conversionMin|conversionMax|swapFee, as decimals. */
        String text() {
            return Amt.dec(bridgeFee) + "|" + Amt.dec(minDeposit) + "|" + Amt.dec(rate) + "|" + Amt.dec(convMin) + "|"
                    + Amt.dec(convMax) + "|" + Amt.dec(swapFee);
        }
    }
