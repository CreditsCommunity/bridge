/** The bridge fee in Mint's order (spec §5.5b step 3, §11): the shared vectors and the rate as a parameter. */
final class FeeTest {

    static void testVectors() throws Exception {
        for (long[] v : FeeVectors.rows("split")) {
            CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
            p.bridgeFee = v[1];
            p.bridgeFeeRate = v[2];
            long[] o = p.split(v[0], v[3] != 0, false);
            Check.eq(java.util.Arrays.toString(new long[] {v[4], v[5], v[6]}), java.util.Arrays.toString(o));
        }
    }

    static void testRateParameter() {
        CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
        Check.eq(5_000L, p.bridgeFeeRate);
        Check.eq("0.050000|5.000000|0.020000|1.000000|20.000000|0.001000|0.005000", p.text());
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "bridgeFeeRate", "0.01"));
        Check.eq(CsUsdcMint.Decisions.RISK_LOWER, p.risk(1, "bridgeFeeRate", "0"));
        Check.throwsPrefix("cap", () -> p.risk(1, "bridgeFeeRate", "0.010001"));
        Check.eq(4, p.threshold(1, "bridgeFeeRate", 7));
        p.apply(1, "bridgeFeeRate", "0.02", 1, 0, 0);
        Check.eq(5_000L, p.bridgeFeeRate);
        p.apply(1, "bridgeFeeRate", "0.01", 2, 0, 0);
        Check.eq(10_000L, p.bridgeFeeRate);
        Check.eq(1_000L, p.swapFee);                               // the swap fee is another parameter
    }

    /** minDeposit ≥ 2 and bridgeFee ≤ 1: at least 1 csUSDC is left after the fee at every legal rate. */
    static void testMinDepositLeavesOne() {
        CsUsdcMint.MintParams p = new CsUsdcMint.MintParams();
        p.bridgeFee = 1_000_000L;
        p.bridgeFeeRate = 10_000L;
        p.minDeposit = 2_000_000L;
        long[] o = p.split(p.minDeposit, false, true);            // the bridge fee alone, no conversion
        Check.eq(1_000_000L, o[0]);
    }
}
