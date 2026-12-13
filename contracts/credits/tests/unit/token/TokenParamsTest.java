/** Token's parameters (plan Task 15; spec §5.5.1, §11): the initial values of the Token keys and getParams. */
final class TokenParamsTest {

    static void testInitialValues() {
        CsUsdcToken.TokenParams p = new CsUsdcToken.TokenParams();
        Check.eq(50_000L, p.bridgeFee);              // 0.05 csUSDC
        Check.eq(5_000_000L, p.minWithdrawal);       // 5 csUSDC
        Check.eq(1_000L, p.swapFeePpm);              // 0.1 %
        Check.eq(1_000_000_000L, CsUsdcToken.TokenParams.DELAY_THRESHOLD);
        Check.eq("0.050000|5.000000|0.001000|1000.000000", p.text());
    }

    /** minWithdrawal ≥ bridgeFee + 1 and bridgeFee ≤ 1 (§11) hold for the initial values. */
    static void testInitialValuesWithinHardCaps() {
        CsUsdcToken.TokenParams p = new CsUsdcToken.TokenParams();
        Check.isTrue(p.bridgeFee <= 1_000_000L, "bridgeFee ≤ 1");
        Check.isTrue(p.minWithdrawal >= p.bridgeFee + 1_000_000L, "minWithdrawal ≥ bridgeFee + 1");
        Check.isTrue(p.swapFeePpm <= 10_000L, "swapFee ≤ 1 %");
    }
}
