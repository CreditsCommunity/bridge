/**
 * Token's debits, shortfalls and decisions, folded into the ledger (plan Task 18; spec §5.5.2, §5.4 `ExchangeDebits`,
 * H2, P3, review M-4 and M-5, Q9, §5.9.3, §11): the payment rules (a kind-0 debit only against a credit of kind 0 or
 * 1 and only to its wallet, a kind-1 debit to its maker, a kind-2 debit only against a kind-2 credit and only to
 * buybackFund; any other, a settled credit or more than the residual void), the backing of each debit (EXCHANGE − the
 * residuals of the other open credits), the shortfall of a dry run that changes nothing, the write-off of the debits a
 * voidShortfall names, and Token's decision kinds: param (caps, raise 7 days, lowering and no-op at once, two thirds
 * for minWithdrawal), migration, voidShortfall (≤ 64 ids, two thirds, 7 days), block.
 */
final class DebitsTest {

    static final byte[] A = Keys.key(1, 0);
    static final byte[] B = Keys.key(1, 1);
    static final byte[] C = Keys.key(1, 2);
    static final byte[] EX = CsUsdcToken.Ledger.EXCHANGE;
    static final long ONE = 1_000_000L;

    /** Credits 0 (kind 0, A, 10), 1 (kind 1, B, 5), 2 (kind 2, zero, 3), their 18 csUSDC in EXCHANGE (I23). */
    static CsUsdcToken.Ledger three() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, A, 10 * ONE, 0L, 0L);
        l.open(1, B, 5 * ONE, 0L, 0L);
        l.open(2, EX, 3 * ONE, 0L, 0L);
        l.credit(EX, 18 * ONE);
        return l;
    }

    static long[] d(long id, long credit, long kind, long units) {
        return new long[] {id, credit, kind, units};
    }

    static void i5i23(CsUsdcToken.Ledger l, byte[]... holders) {
        long s = l.dust + l.fund + Math.max(0, l.of(EX));
        for (byte[] h : holders) {
            s += Math.max(0, l.of(h));
        }
        Check.eq(l.supply, s);
        Check.eq(l.residuals, Math.max(0, l.of(EX)) + 0L);
    }

    /** The payment rules, case by case; a dry run changes nothing, the applied run pays, voids and counts. */
    static void testPaymentRules() {
        CsUsdcToken.Ledger l = three();
        long[][] r = {
            d(0, 0, 0, 4 * ONE),      // paid to A
            d(1, 0, 0, ONE),          // void: kind 0 to another wallet than the credit's
            d(2, 1, 0, ONE),          // paid: kind 0 against a kind-1 credit, to its wallet
            d(3, 2, 0, ONE),          // void: kind 0 against a kind-2 credit
            d(4, 0, 2, ONE),          // void: kind 2 against a kind-0 credit
            d(5, 2, 2, ONE),          // paid to buybackFund
            d(6, 1, 1, 2 * ONE),      // paid to the maker C
            d(7, 9, 0, ONE),          // void: a credit never recorded
            d(8, 0, 0, 7 * ONE),      // void: above the residual (6 left)
            d(9, 0, 1, ONE),          // void: a maker of the zero key
            d(10, 1, 1, 2 * ONE),     // paid: the rest of credit 1, settled
            d(11, 1, 1, 1),           // void: credit 1 is settled
        };
        byte[][] w = {A, B, B, EX, EX, EX, C, A, A, EX, C, C};
        String before = l.text() + l.residuals + l.creditText(0) + l.creditText(1) + l.creditText(2);
        Check.eq(-1L, l.debits(r, w, false));
        Check.eq(before, l.text() + l.residuals + l.creditText(0) + l.creditText(1) + l.creditText(2));
        Check.eq(0L, l.nextDebit);
        Check.eq(-1L, l.debits(r, w, true));
        Check.eq(12L, l.nextDebit);
        Check.eq(7L, l.voids);
        Check.eq(5L, l.paid);
        Check.eq(4 * ONE, l.of(A));
        Check.eq(ONE, l.of(B));
        Check.eq(4 * ONE, l.of(C));
        Check.eq(ONE, l.fund);
        Check.eq(6 * ONE, l.residual(0));
        Check.eq(0L, l.residual(1));
        Check.eq(2 * ONE, l.residual(2));
        Check.eq(2, l.openCount());
        Check.eq(8 * ONE, l.of(EX));
        i5i23(l, A, B, C);
        Check.eq("12|7|5", CsUsdcToken.bar(l.nextDebit, l.voids, l.paid));
    }

    /** A false kind-0 certificate that reuses a real slice credit's id never pays its wallet (kind 0 vs kind 2). */
    static void testFalseKind0ReusingSliceIdNeverPaysAttacker() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(2, EX, 3 * ONE, 0L, 0L);
        l.credit(EX, 3 * ONE);
        byte[] attacker = Keys.key(9, 9);
        Check.eq(-1L, l.debits(new long[][] {d(0, 0, 0, 3 * ONE), d(1, 0, 0, ONE)}, new byte[][] {attacker, attacker}, true));
        Check.eq(-1L, l.of(attacker));
        Check.eq(2L, l.voids);
        Check.eq(3 * ONE, l.residual(0));
        Check.eq(3 * ONE, l.of(EX));
    }

    /** A rest below 0.01 stays in EXCHANGE between two ranges and is paid by the second (review M-5). */
    static void testRestBelow001AcrossTwoRanges() {
        CsUsdcToken.Ledger l = three();
        l.credit(A, 50 * ONE);
        Check.eq(-1L, l.debits(new long[][] {d(0, 0, 1, 9_995_000L)}, new byte[][] {C}, true));
        Check.eq(5_000L, l.residual(0));
        Check.eq(8_005_000L, l.of(EX));
        Check.eq(-1L, l.debits(new long[][] {d(1, 0, 0, 5_000L)}, new byte[][] {A}, true));
        Check.eq(50_005_000L, l.of(A));
        Check.eq(0L, l.residual(0));
        Check.eq(0L, l.dust);
        i5i23(l, A, C);
    }

    /** A payout below 0.01 to a wallet with no entry is swept to the dust (the holder policy, Task 15 note). */
    static void testSmallPayoutToEmptiedWalletSwept() {
        CsUsdcToken.Ledger l = three();
        Check.eq(-1L, l.debits(new long[][] {d(0, 0, 0, 9_000L), d(1, 1, 1, 1_000L)}, new byte[][] {A, C}, true));
        Check.eq(-1L, l.of(A));
        Check.eq(-1L, l.of(C));
        Check.eq(10_000L, l.dust);
        Check.eq(2L, l.paid);
        i5i23(l);
    }

    /** A valid debit its credit's backing does not cover: the dry run names it and changes nothing (M-4). */
    static void testShortfallOnlyFromOwnBacking() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(1, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);                       // the injected bug: one unit short
        long[][] r = {d(0, 0, 1, 400_000L), d(1, 0, 0, 600_000L)};
        byte[][] w = {C, B};
        Check.eq(1L, l.debits(r, w, false));
        Check.eq(-1L, l.of(C));
        Check.eq(ONE, l.residual(0));
        l.open(0, A, 9 * ONE, 0L, 0L);               // a new user's credit and its csUSDC
        l.credit(EX, 9 * ONE);
        Check.eq(1L, l.debits(r, w, false));         // never paid with another credit's backing
        l.shortfall(0, 1);
        l.shortfall(0, 1);                           // the same refusal again: counted once
        Check.eq("1|0|1||0.000000", l.shortfallsText());
        l.shortfall(0, 0);
        Check.eq("2|0|0||0.000000", l.shortfallsText());
    }

    /**
     * voidShortfall: a named debit short of its backing pays what its backing holds, min(u, backing), and writes off
     * only the rest from its credit's residual (controller ruling, Task 18 fix round 1); the range applies.
     */
    static void testVoidedWrittenOff() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(1, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);
        long[][] r = {d(0, 0, 1, 400_000L), d(1, 0, 0, 600_000L)};
        byte[][] w = {C, B};
        l.shortfall(0, 1);
        decide(l, "7", 1);       // another id: still short
        Check.eq(1L, l.debits(r, w, false));
        decide(l, "1,9", 2);
        Check.eq("1|0|1|1,9|0.000000", l.shortfallsText());
        Check.eq(-1L, l.debits(r, w, true));
        Check.eq(400_000L, l.of(C));
        Check.eq(599_999L, l.of(B));                                     // the available part
        Check.eq(0L, l.residual(0));
        Check.eq(0, l.openCount());
        Check.eq(-1L, l.of(EX));
        Check.eq("1|0|1||0.000001", l.shortfallsText());                 // the named ids end with the refused range
        Check.eq(0L, l.voids);
        Check.eq(2L, l.paid);
        Check.eq(l.residuals + l.writtenOff, Math.max(0, l.of(EX)) + 1); // I23 after a bug: + the loss = + written off
        i5i23Loss(l, 1, B, C);
    }

    /** A voidShortfall that arrived (risk, which binds it to the refused range) and is applied. */
    static void decide(CsUsdcToken.Ledger l, String ids, long proposal) {
        l.risk(CsUsdcToken.K_VOID_SHORTFALL, "", ids);
        l.apply(CsUsdcToken.K_VOID_SHORTFALL, "", ids, proposal, 0L, 0L);
    }

    /**
     * A decision that arrived while refused range 0..1 was pending is bound to it: it names 2; once 0..1 applied and a
     * later shortfall at debit 2 made a new range pending, it applies as a no-op (Task 18 review).
     */
    static void testVoidShortfallBoundToItsRange() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);
        long[][] r = {d(0, 0, 1, 400_000L), d(1, 0, 0, 600_000L)};
        byte[][] w = {C, B};
        l.shortfall(0, 1);
        l.risk(CsUsdcToken.K_VOID_SHORTFALL, "", "2");                  // D arrives under range 0 (names 2)
        l.credit(EX, 1);                                                 // the bug is repaired
        Check.eq(-1L, l.debits(r, w, true));                             // 0..1 applies
        Check.eq(2L, l.nextDebit);
        l.open(1, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);
        Check.eq(2L, l.debits(new long[][] {d(2, 1, 0, ONE)}, new byte[][] {B}, false));
        l.shortfall(2, 2);                                               // a later range is pending
        l.apply(CsUsdcToken.K_VOID_SHORTFALL, "", "2", 2, 0L, 0L);       // D (names 2) applies now
        Check.eq(0, l.voided.length);
        Check.eq("2|2|2||0.000000", l.shortfallsText());
        Check.eq(2L, l.debits(new long[][] {d(2, 1, 0, ONE)}, new byte[][] {B}, false));   // still refused
    }

    /** I5 exact, and EXCHANGE + loss = Σ residuals + written off (spec l.3177). */
    static void i5i23Loss(CsUsdcToken.Ledger l, long loss, byte[]... holders) {
        long s = l.dust + l.fund + Math.max(0, l.of(EX));
        for (byte[] h : holders) {
            s += Math.max(0, l.of(h));
        }
        Check.eq(l.supply, s);
        Check.eq(Math.max(0, l.of(EX)) + loss, l.residuals + l.writtenOff);
    }

    /** A named debit its backing covers is paid in full, nothing written off (voidShortfall is for bugs only). */
    static void testNamedCoveredDebitPaid() {
        CsUsdcToken.Ledger l = three();
        l.shortfall(0, 0);
        decide(l, "0,1", 1);
        Check.eq(2, l.voided.length);
        Check.eq(-1L, l.debits(new long[][] {d(0, 0, 0, 4 * ONE), d(1, 2, 2, ONE)}, new byte[][] {A, EX}, true));
        Check.eq(4 * ONE, l.of(A));
        Check.eq(ONE, l.fund);
        Check.eq(0L, l.writtenOff);
        Check.eq(2L, l.paid);
        Check.eq(0L, l.voids);
        i5i23(l, A, B, C);
    }

    /**
     * Partial write-off: each named short debit pays min(u, backing), with kind 2 to buybackFund; a debit with no
     * backing left pays nothing (void, all written off); I5 exact and EXCHANGE + loss = Σ residuals + written off.
     */
    static void testPartialWriteOff() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, A, 2 * ONE, 0L, 0L);
        l.open(2, EX, ONE, 0L, 0L);
        l.credit(EX, 2 * ONE);                                           // the bug: one csUSDC short
        long[][] r = {d(0, 0, 0, ONE), d(1, 0, 0, ONE), d(2, 1, 2, 400_000L), d(3, 1, 2, 600_000L)};
        byte[][] w = {A, A, EX, EX};
        Check.eq(1L, l.debits(r, w, false));                             // credit 0's backing: 2 − 1 = 1 for debit 0
        l.shortfall(0, 1);
        decide(l, "1,2,3", 1);
        Check.eq(-1L, l.debits(r, w, false));
        Check.eq(-1L, l.debits(r, w, true));
        // debit 0: backing 2 − 1 = 1, paid 1; debit 1: backing 1 − 1 = 0, nothing; debit 2: backing 1, paid 0.4;
        // debit 3: backing 0.6, paid 0.6.
        Check.eq(ONE, l.of(A));
        Check.eq(ONE, l.fund);
        Check.eq(ONE, l.writtenOff);
        Check.eq(0L, l.residuals);
        Check.eq(3L, l.paid);
        Check.eq(1L, l.voids);
        i5i23Loss(l, ONE, A);
    }

    /** Named ids end with the refused range: an id beyond its end is not pre-named afterwards, so a later shortfall refuses. */
    static void testVoidedEndsWithRange() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);
        long[][] r = {d(0, 0, 1, 400_000L), d(1, 0, 0, 600_000L)};
        byte[][] w = {C, B};
        l.shortfall(0, 1);
        decide(l, "1,2", 1);     // 2 lies beyond the range 0..1
        Check.eq(2, l.voided.length);
        Check.eq(-1L, l.debits(r, w, true));
        Check.eq(0, l.voided.length);
        l.open(1, B, ONE, 0L, 0L);
        l.credit(EX, ONE - 1);                                           // a second short credit
        long[][] r2 = {d(2, 1, 0, ONE)};
        Check.eq(2L, l.debits(r2, new byte[][] {B}, false));             // refused, not written off
        l.shortfall(2, 2);
        Check.eq(2L, l.shortfalls);
        Check.eq("2|2|2||0.000001", l.shortfallsText());
    }

    /** A partial write-off clearly above dust: u = 5, backing 2: pays 2, writes off 3; I5 and I23 hold. */
    static void testPartialWriteOffLarge() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, B, 5 * ONE, 0L, 0L);
        l.credit(EX, 2 * ONE);                                           // the bug: 3 csUSDC short
        long[][] r = {d(0, 0, 0, 5 * ONE)};
        byte[][] w = {B};
        Check.eq(0L, l.debits(r, w, false));
        l.shortfall(0, 0);
        decide(l, "0", 1);
        Check.eq(-1L, l.debits(r, w, true));
        Check.eq(2 * ONE, l.of(B));
        Check.eq(3 * ONE, l.writtenOff);
        Check.eq(0L, l.residuals);
        Check.eq(1L, l.paid);
        Check.eq(0L, l.voids);
        i5i23Loss(l, 3 * ONE, B);
    }

    /**
     * voidShortfall is bugs only: refused `state` at arrival unless a range is refused and pending (sfFrom = the next
     * debit) and every id lies in that range [sfFrom, sfFrom + 63]; applied, only those ids are kept.
     */
    static void testVoidShortfallNeedsRefusedRange() {
        CsUsdcToken.Ledger l = three();
        Check.throwsPrefix("state", () -> l.risk(13, "", "0"));          // no refused range
        Check.eq(-1L, l.debits(new long[][] {d(0, 0, 0, ONE)}, new byte[][] {A}, true));
        l.shortfall(1, 3);
        Check.eq(CsUsdcToken.Decisions.RISK_RAISE, l.risk(13, "", "1,3,64"));
        Check.throwsPrefix("state", () -> l.risk(13, "", "0"));          // below the refused range
        Check.throwsPrefix("state", () -> l.risk(13, "", "3,65"));       // beyond fromId + 63
        Check.throwsPrefix("limit", () -> l.risk(13, "", "1,".repeat(64) + "1"));
        Check.throwsPrefix("mismatch", () -> l.risk(13, "", "1,"));
        l.shortfall(0, 0);                                               // an older refusal: not pending
        Check.throwsPrefix("state", () -> l.risk(13, "", "1"));
        l.apply(13, "", "1,3", 1, 0L, 0L);                               // applied with no pending range: nothing kept
        Check.eq(0, l.voided.length);
        l.shortfall(1, 3);
        l.risk(13, "", "1,3,64");
        l.apply(13, "", "0,1,3,64,65", 2, 0L, 0L);
        Check.eq("1,3,64", l.shortfallsText().split("\\|")[3]);
    }

    /** param: Token's three keys, the hard caps (`cap`), raise 7 days, lowering and no-op at once; others -1. */
    static void testParamRisk() {
        CsUsdcToken.Ledger t = new CsUsdcToken.Ledger();
        int lower = CsUsdcToken.Decisions.RISK_LOWER;
        int raise = CsUsdcToken.Decisions.RISK_RAISE;
        Check.eq(raise, t.risk(1, "bridgeFee", "0.1"));
        Check.eq(lower, t.risk(1, "bridgeFee", "0.05"));                  // no-op: lowering
        Check.eq(lower, t.risk(1, "bridgeFee", "0"));
        Check.eq(raise, t.risk(1, "bridgeFee", "1"));
        Check.throwsPrefix("cap", () -> t.risk(1, "bridgeFee", "1.000001"));
        Check.eq(raise, t.risk(1, "swapFee", "0.01"));
        Check.throwsPrefix("cap", () -> t.risk(1, "swapFee", "0.010001"));
        Check.eq(lower, t.risk(1, "minWithdrawal", "1.05"));
        Check.throwsPrefix("cap", () -> t.risk(1, "minWithdrawal", "1.049999"));
        Check.eq(raise, t.risk(1, "minWithdrawal", "5.000001"));
        Check.throwsPrefix("mismatch", () -> t.risk(1, "bridgeFee", "0.0000001"));
        Check.throwsPrefix("mismatch", () -> t.risk(1, "bridgeFee", "-1"));
        Check.throwsPrefix("mismatch", () -> t.risk(1, "bridgeFee", "1e3"));
        Check.eq(-1, t.risk(1, "minDeposit", "5"));                       // Mint's key (L4: `state`)
        Check.eq(-1, t.risk(1, "conversionRate", "0.02"));
        Check.eq(-1, t.risk(11, "", ""));                                  // conflict targets Mint
        Check.eq(-1, t.risk(8, "", ""));                                   // bond targets Bonds
        Check.eq(CsUsdcToken.Decisions.RISK_NOW, t.risk(9, "", ""));
        Check.eq(4, t.threshold(1, "bridgeFee", 7));
        Check.eq(5, t.threshold(1, "minWithdrawal", 7));                  // two thirds
        Check.eq(5, t.threshold(13, "", 7));
        Check.eq(4, t.threshold(9, "", 7));
        Check.eq(4, t.threshold(10, "x", 7));
        t.apply(1, "minWithdrawal", "2", 1, 0L, 0L);
        Check.eq(2 * ONE, t.minWithdrawal);
        t.apply(1, "bridgeFee", "1.5", 2, 0L, 0L);                       // a pending value that no longer fits: skipped
        Check.eq(50_000L, t.bridgeFee);
        t.apply(1, "bridgeFee", "1", 3, 0L, 0L);
        t.apply(1, "swapFee", "0.0025", 4, 0L, 0L);
        Check.eq("1.000000|2.000000|0.002500|1000.000000|0.005000", t.paramsText());
        Check.throwsPrefix("cap", () -> t.risk(1, "minWithdrawal", "1.999999"));
    }

    /** voidShortfall: 1 to 64 canonical ids (`limit` above, `mismatch` otherwise); MAX_VALUE holds 64 ids of 19 digits. */
    static void testVoidShortfallIds() {
        CsUsdcToken.Ledger t = new CsUsdcToken.Ledger();
        long base = Long.MAX_VALUE - 63;
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < 64; i++) {
            b.append(i == 0 ? "" : ",").append(Long.MAX_VALUE - i);
        }
        Check.eq(1279, b.length());
        Check.isTrue(b.length() <= CsUsdcToken.Decisions.MAX_VALUE, "64 ids fit MAX_VALUE");
        t.nextDebit = base;
        t.shortfall(base, base);
        Check.eq(CsUsdcToken.Decisions.RISK_RAISE, t.risk(13, "", b.toString()));
        Check.throwsPrefix("limit", () -> t.risk(13, "", b + "," + base));
        for (String bad : new String[] {"", "1,", ",1", "01", "1 ", "+1", "9223372036854775808", "a"}) {
            Check.throwsPrefix("mismatch", () -> t.risk(13, "", bad));
        }
        t.apply(13, "", b.toString(), 1, 0L, 0L);
        Check.eq(64, t.voided.length);
    }

    /** migration: once, a canonical non-zero key and a Polygon address (`address`); it blocks, and records when. */
    static void testMigrationDecision() {
        CsUsdcToken.Ledger t = new CsUsdcToken.Ledger();
        String token = Keys.wallet(4, 1);
        String vault = "0x" + "ab".repeat(20);
        Check.throwsPrefix("address", () -> t.risk(10, Keys.base58(new byte[32]), vault));
        Check.throwsPrefix("address", () -> t.risk(10, "x", vault));
        Check.throwsPrefix("address", () -> t.risk(10, token, "0x" + "00".repeat(20)));
        Check.throwsPrefix("address", () -> t.risk(10, token, "0xAB" + "ab".repeat(19)));
        Check.eq(CsUsdcToken.Decisions.RISK_NOW, t.risk(10, token, vault));
        t.apply(10, token, vault, 5, 111L, 222L);
        Check.isTrue(t.blocked, "a migration blocks");
        Check.eq(111L, t.blockedAt);
        Check.eq(222L, t.migrationAt);
        Check.eq(token, Keys.base58(t.migrationToken));
        Check.throwsPrefix("state", () -> t.risk(10, token, vault));       // set once
        // a second migration that arrived while Token was paused applies after the first: skipped (F1-6)
        String other = Keys.wallet(4, 2);
        t.apply(10, other, "0x" + "cd".repeat(20), 6, 333L, 444L);
        Check.eq(222L, t.migrationAt);
        Check.eq(token, Keys.base58(t.migrationToken));
        Check.eq((byte) 0xab, t.migrationVault[0]);
    }
}
