/** Mint's decision target (plan Task 21; spec §5.5b, §11): risk class, thresholds, hard caps and the apply of each kind. */
final class MintParamsTest {

    static CsUsdcMint.MintParams params() {
        CsUsdcMint x = new CsUsdcMint();
        return x.params;
    }

    static void testRiskRaiseLowerAndMinDepositAtOnce() {
        CsUsdcMint.MintParams p = params();
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "bridgeFee", "0.06"));
        Check.eq(CsUsdcMint.Decisions.RISK_LOWER, p.risk(1, "bridgeFee", "0.04"));
        Check.eq(CsUsdcMint.Decisions.RISK_LOWER, p.risk(1, "bridgeFee", "0.05"));
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "conversionRate", "0.03"));
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "conversionMin", "2"));
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "conversionMax", "21"));
        Check.eq(CsUsdcMint.Decisions.RISK_LOWER, p.risk(1, "swapFee", "0.0005"));
        Check.eq(CsUsdcMint.Decisions.RISK_NOW, p.risk(7, "", "10"));
        Check.eq(CsUsdcMint.Decisions.RISK_NOW, p.risk(1, "minDeposit", "10"));
        Check.eq(CsUsdcMint.Decisions.RISK_NOW, p.risk(9, "", ""));
        Check.eq(-1, p.risk(1, "minWithdrawal", "6"));
        Check.eq(-1, p.risk(10, "", ""));
        Check.eq(-1, p.risk(13, "", "1"));
    }

    static void testHardCapsRefusedCap() {
        CsUsdcMint.MintParams p = params();
        for (String[] kv : new String[][] {{"bridgeFee", "1.000001"}, {"conversionRate", "0.100001"},
            {"conversionMax", "100.000001"}, {"conversionMax", "0.5"}, {"conversionMin", "20.000001"},
            {"swapFee", "0.010001"}, {"minDeposit", "1.999999"}, {"minDeposit", "1000.000001"}, {"minDeposit", "0.04"}}) {
            Check.throwsPrefix("cap", () -> p.risk(1, kv[0], kv[1]));
        }
        Check.eq(CsUsdcMint.Decisions.RISK_RAISE, p.risk(1, "bridgeFee", "1"));
        Check.eq(CsUsdcMint.Decisions.RISK_NOW, p.risk(7, "", "1000"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "bridgeFee", "1e-1"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "bridgeFee", ".5"));
        Check.throwsPrefix("mismatch", () -> p.risk(1, "bridgeFee", "0.0000001"));
    }

    static void testBridgeFeeStaysBelowMinDeposit() {
        CsUsdcMint.MintParams p = params();
        p.minDeposit = 2_000_000L;
        Check.throwsPrefix("cap", () -> p.risk(1, "bridgeFee", "2"));   // minDeposit must stay above bridgeFee
        Check.throwsPrefix("cap", () -> p.risk(7, "", "0.05"));
        p.bridgeFee = 1_000_000L;
        Check.throwsPrefix("cap", () -> p.risk(7, "", "1"));            // not above bridgeFee 1 and below 2 besides
    }

    static void testThresholds() {
        CsUsdcMint.MintParams p = params();
        Check.eq(4, p.threshold(1, "bridgeFee", 7));
        Check.eq(5, p.threshold(7, "", 7));
        Check.eq(5, p.threshold(1, "minDeposit", 7));
        Check.eq(4, p.threshold(11, "3", 7));
        Check.eq(4, p.threshold(9, "", 7));
    }

    static void testApplyRechecksCaps() {
        CsUsdcMint.MintParams p = params();
        p.apply(1, "bridgeFee", "0.06", 1, 0, 0);
        Check.eq(60_000L, p.bridgeFee);
        p.apply(1, "bridgeFee", "2", 1, 0, 0);                     // above the cap: skipped, never throws
        Check.eq(60_000L, p.bridgeFee);
        p.apply(7, "", "10", 2, 0, 0);
        Check.eq(10_000_000L, p.minDeposit);
        p.apply(1, "conversionRate", "0.03", 3, 0, 0);
        p.apply(1, "conversionMin", "2", 4, 0, 0);
        p.apply(1, "conversionMax", "30", 5, 0, 0);
        p.apply(1, "swapFee", "0.002", 6, 0, 0);
        Check.eq("0.060000|10.000000|0.030000|2.000000|30.000000|0.002000|0.005000", p.text());
    }

    static void testBlockAndConflict() {
        CsUsdcMint x = new CsUsdcMint();
        CsUsdcMint.MintParams p = x.params;
        p.apply(9, "", "", 1, 1234L, 5000L);
        Check.isTrue(x.mints.blocked);
        Check.eq(1234L, x.mints.blockedAt);
        p.apply(9, "", "", 2, 9999L, 9999L);
        Check.eq(1234L, x.mints.blockedAt);
        Check.throwsPrefix("state", () -> p.risk(11, "5", "0x00"));         // no conflict open
        x.mints.mismatch = 5;
        x.mints.mmA = Keys.key(1, 1);
        x.mints.mmB = Keys.key(1, 2);
        Check.throwsPrefix("state", () -> p.risk(11, "6", "0x" + MintsTest.hex(Keys.key(1, 1))));
        Check.throwsPrefix("mismatch", () -> p.risk(11, "5", "0x" + MintsTest.hex(Keys.key(1, 3))));
        Check.eq(CsUsdcMint.Decisions.RISK_NOW, p.risk(11, "5", "0x" + MintsTest.hex(Keys.key(1, 2))));
        p.apply(11, "5", "0x" + MintsTest.hex(Keys.key(1, 2)), 3, 0, 0);
        Check.eq(-1L, x.mints.mismatch);
        Check.eq("", x.mints.mismatchText());
    }

    /** Fix 1: a resolved conflict closes the record's other hashes: the same id cannot open a mismatch again. */
    static void testConflictResolvedRecordCannotReopen() {
        CsUsdcMint x = new CsUsdcMint();
        CsUsdcMint.Members m = WitnessTest.members(5);
        x.mints.add(5, WitnessTest.H, 0b111, 100, 0);
        x.witness.report(x.mints, 5, WitnessTest.O1, 0b00111, m, 3, 100, 0, 0);
        Check.eq(5L, x.mints.mismatch);
        x.params.apply(11, "5", "0x" + MintsTest.hex(WitnessTest.O1), 1, 0, 0);
        Check.eq(-1L, x.mints.mismatch);
        long[] r = x.witness.report(x.mints, 5, WitnessTest.O1, 0b11111, m, 3, 200, 0, 0);
        Check.eq(0L, r[2]);
        r = x.witness.report(x.mints, 5, WitnessTest.O2, 0b11111, m, 3, 200, 0, 0);
        Check.eq(0L, r[2]);
        Check.eq(-1L, x.mints.mismatch);
    }
}
