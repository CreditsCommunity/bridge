/**
 * The bridge fee of Token (spec §5.5.4, §11): max(bridgeFee, floor(amount × bridgeFeeRate)), never above the amount; the
 * rate's vote range, the rule that a withdrawal keeps 1 csUSDC after the fee, and the bound of a mint order's fee.
 */
final class FeeTest {

    static final byte[] A = Keys.key(1, 0);
    static final byte[] TO = Keys.key(1, 1);
    static final long ONE = 1_000_000L;

    static void testVectors() throws Exception {
        for (long[] v : FeeVectors.rows("fee")) {
            Check.eq(v[3], CsUsdcToken.Amt.bridgeFee(v[0], v[1], v[2]));
        }
    }

    static void testInitialRate() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq(5_000L, l.bridgeFeeRate);                                  // 0.5 %
        Check.eq("0.050000|5.000000|0.001000|1000.000000|0.005000", l.paramsText());
    }

    /** 0 to 0.01, majority; a raise waits, a cut and a no-op apply at once; apply re-checks. */
    static void testRateRange() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq(CsUsdcToken.Decisions.RISK_RAISE, l.risk(1, "bridgeFeeRate", "0.01"));
        Check.eq(CsUsdcToken.Decisions.RISK_LOWER, l.risk(1, "bridgeFeeRate", "0.005"));
        Check.eq(CsUsdcToken.Decisions.RISK_LOWER, l.risk(1, "bridgeFeeRate", "0"));
        Check.throwsPrefix("cap", () -> l.risk(1, "bridgeFeeRate", "0.010001"));
        Check.eq(4, l.threshold(1, "bridgeFeeRate", 7));
        l.apply(1, "bridgeFeeRate", "0", 1, 0L, 0L);
        Check.eq(0L, l.bridgeFeeRate);
        l.apply(1, "bridgeFeeRate", "0.02", 2, 0L, 0L);
        Check.eq(0L, l.bridgeFeeRate);
        l.apply(1, "bridgeFeeRate", "0.01", 3, 0L, 0L);
        Check.eq(10_000L, l.bridgeFeeRate);
        Check.eq(50_000L, l.bridgeFee);
        Check.eq(1_000L, l.swapFeePpm);
        Check.eq(5_000_000L, l.minWithdrawal);
    }

    /** At least 1 csUSDC is left of the minimum withdrawal after the fee, whatever changes: the rate included. */
    static void testMinimumLeavesOne() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.bridgeFee = 0;
        l.bridgeFeeRate = 0;
        l.apply(1, "minWithdrawal", "1", 1, 0L, 0L);
        Check.eq(ONE, l.minWithdrawal);
        Check.throwsPrefix("cap", () -> l.risk(1, "bridgeFeeRate", "0.000001"));   // 1 - 0.000001 would be left
        l.apply(1, "minWithdrawal", "1.010101", 2, 0L, 0L);
        Check.eq(CsUsdcToken.Decisions.RISK_RAISE, l.risk(1, "bridgeFeeRate", "0.01"));
        l.bridgeFeeRate = 10_000L;
        Check.throwsPrefix("cap", () -> l.risk(1, "minWithdrawal", "1.01"));       // fee 0.010100, 0.999900 left
        Check.eq(CsUsdcToken.Decisions.RISK_LOWER, l.risk(1, "minWithdrawal", "1.010101"));
        l.minWithdrawal = 200_000_000L;
        Check.throwsPrefix("cap", () -> l.risk(1, "bridgeFee", "1.000001"));
        Check.eq(CsUsdcToken.Decisions.RISK_RAISE, l.risk(1, "bridgeFee", "1"));
    }

    /** A burn's fee goes to the fund: supply = minted − burnt, the fee still in it. */
    static void testBurnSupply() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, 1_000 * ONE);
        long fee = CsUsdcToken.Amt.bridgeFee(200 * ONE, l.bridgeFee, l.bridgeFeeRate);
        Check.eq(ONE, fee);
        l.burn(A, 200 * ONE, fee);
        Check.eq(1_000 * ONE - (200 * ONE - fee), l.supply);
        Check.eq(fee, l.fund);
        LedgerTest.i5(l);
    }

    /** fee ≤ 2 csUSDC + 1 % of net + fee + conversion, floored; one unit more is refused and nothing recorded. */
    static void testOrderFeeBound() {
        for (long total : new long[] {2_000_000L, 2_000_099L, 100 * ONE, 1_000_000 * ONE}) {
            CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
            long max = Math.min(total, 2 * ONE + total / 100);
            if (max < total) {
                Check.throwsPrefix("cap", () -> l.order(0, TO, total - max - 1, max + 1, 0));
            }
            Check.isTrue(!l.done.has(0), "nothing recorded");
            l.order(0, TO, total - max, max, 0);
        }
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        long top = 1_000_000 * ONE;
        long max = 2 * ONE + top / 100;                                 // the largest order: 0.5 % of it passes
        Check.throwsPrefix("cap", () -> l.order(0, TO, top - max - 1 - 100 * ONE, max + 1, 100 * ONE));
        l.order(0, TO, top - max - 100 * ONE, max, 100 * ONE);
        Check.throwsPrefix("cap", () -> l.order(1, TO, 1, Long.MAX_VALUE, 0));
        Check.throwsPrefix("cap", () -> l.order(1, TO, Long.MAX_VALUE, Long.MAX_VALUE, 0));
    }

    /** An order waiting while the parameters change keeps its fee: the bound does not depend on them. */
    static void testWaitingOrderAfterCutAndRaise() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.apply(1, "bridgeFeeRate", "0", 1, 0L, 0L);
        l.order(0, TO, 99_000 * ONE, 1_000 * ONE, 0);                   // computed at 1 %
        l.apply(1, "bridgeFeeRate", "0.01", 2, 0L, 0L);
        l.order(1, TO, 100_000 * ONE - 50_000L, 50_000L, 0);            // computed at the minimum
    }
}
