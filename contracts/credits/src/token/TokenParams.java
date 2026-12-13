//! module: TokenParams
//! requires: Amt
    /**
     * Token's parameters (spec §5.5.1 `params`, §11; legacy Params, Token keys only since revision 9.6: the deposit
     * parameters live in Mint): bridgeFee (csUSDC units, burns and mint orders' fee), minWithdrawal (csUSDC units) and
     * swapFee (parts per million of the amount, toExchange, R2), with the fixed delayThreshold of the pause (D2).
     * Changed by `param` decisions from Task 18 (hard caps re-checked there).
     */
    static final class TokenParams implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        /** Burns of net amounts at or above it wait for the unpause (1,000 csUSDC, D2). */
        static final long DELAY_THRESHOLD = 1_000_000_000L;
        long bridgeFee = 50_000L;
        long minWithdrawal = 5_000_000L;
        long swapFeePpm = 1_000L;

        /** getParams: bridgeFee|minWithdrawal|swapFee|delayThreshold (swapFee as a fraction, 6 decimals). */
        String text() {
            return Amt.dec(bridgeFee) + "|" + Amt.dec(minWithdrawal) + "|" + Amt.dec(swapFeePpm) + "|" + Amt.dec(DELAY_THRESHOLD);
        }
    }
