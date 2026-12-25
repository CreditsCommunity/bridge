import java.math.BigDecimal;
import java.math.BigInteger;

/**
 * Token's ledger (plan Task 15; spec §5.5.2, D24): the legacy LedgerTest on keys and 10^-6 units, plus the EXCHANGE
 * account (never an argument, never swept) and credit beyond MAX_HOLDERS (N1).
 */
final class LedgerTest {

    static final byte[] A = Keys.key(1, 0), B = Keys.key(1, 1), C = Keys.key(1, 2), S = Keys.key(2, 0), T = Keys.key(2, 1),
            X = Keys.key(2, 2);
    static final byte[] EX = CsUsdcToken.Ledger.EXCHANGE;

    private static long u(String s) {
        return CsUsdcToken.Ledger.units(new BigDecimal(s));
    }

    private static BigInteger bi(String s) {
        return BigInteger.valueOf(u(s));
    }

    private static String dec(long units) {
        return BigDecimal.valueOf(units, 6).toPlainString();
    }

    private static String bal(CsUsdcToken.Ledger l, byte[] k) {
        return dec(l.balance(k));
    }

    /** A ledger where each owner holds 100 csUSDC (a new allowance needs a balance, D24). */
    private static CsUsdcToken.Ledger funded(byte[]... owners) {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        for (byte[] o : owners) {
            l.credit(o, u("100"));
        }
        return l;
    }

    /** I5 of the ledger: Σ balances (EXCHANGE included) + dust + fund = supply. */
    static void i5(CsUsdcToken.Ledger l) {
        long s = 0;
        for (int off = 32; off < l.bal.length; off += CsUsdcToken.Ledger.BAL) {
            s += CsUsdcToken.Recs.getLong(l.bal, off);
        }
        Check.eq(l.supply, s + l.dust + l.fund);
    }

    static void testUnitsBounds() {
        Check.eq(1_500_000L, u("1.5"));
        Check.throwsPrefix("amount", () -> u("0"));
        Check.throwsPrefix("amount", () -> u("-1"));
        Check.throwsPrefix("amount", () -> u("0.0000001"));
        Check.throwsPrefix("amount", () -> u("1E+99"));
        Check.throwsPrefix("amount", () -> u("5000000000000"));       // 5 * 10^18 units > 2^62
        Check.eq(4_000_000_000_000_000_000L, u("4000000000000"));
    }

    static void testTransferMovesAndRemovesZero() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("5"));
        l.transfer(A, B, u("2.5"));
        Check.eq("2.500000", bal(l, A));
        Check.eq("2.500000", bal(l, B));
        l.transfer(A, B, u("2.5"));
        Check.eq(1, l.holders());                    // a zero balance is removed
        Check.eq("0.000000", bal(l, A));
        Check.eq("5.000000", bal(l, B));
        Check.throwsPrefix("amount", () -> l.transfer(A, B, 1));
        Check.throwsPrefix("amount", () -> l.transfer(B, A, u("5.000001")));
        Check.eq(u("5"), l.supply);
        i5(l);
    }

    static void testTransferFromWithinAllowance() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("10"));
        l.approve(A, S, bi("4"));
        l.transferFrom(S, A, B, u("3"));
        Check.eq(bi("1"), l.allowance(A, S));
        Check.eq("7.000000", bal(l, A));
        Check.eq("3.000000", bal(l, B));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, u("2")));
        Check.throwsPrefix("amount", () -> l.transferFrom(X, A, B, u("1")));
        l.transferFrom(S, A, B, u("1"));
        Check.eq(BigInteger.ZERO, l.allowance(A, S));
        Check.eq(0, l.allow.length);                 // a used-up allowance is removed
        l.approve(A, S, bi("100"));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, u("6.000001")));
        Check.eq(bi("100"), l.allowance(A, S));
    }

    /** transferFrom from = to: nothing moves, the allowance is spent (legacy); the rest rule still applies. */
    static void testTransferFromToSelf() {
        CsUsdcToken.Ledger l = funded(A);
        l.approve(A, S, bi("10"));
        l.transferFrom(S, A, A, u("4"));
        Check.eq("100.000000", bal(l, A));
        Check.eq(bi("6"), l.allowance(A, S));
        l.approve(A, S, bi("200"));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, A, u("99.995")));
        Check.eq(bi("200"), l.allowance(A, S));
    }

    static void testApproveSetsNotAddsAndZeroRemoves() {
        CsUsdcToken.Ledger l = funded(A);
        l.approve(A, S, bi("5"));
        l.approve(A, S, bi("3"));
        Check.eq(bi("3"), l.allowance(A, S));
        l.approve(A, T, bi("1"));
        l.approve(A, S, BigInteger.ZERO);
        Check.eq(1, l.spenders(A));
        l.approve(A, T, BigInteger.ZERO);
        Check.eq(0, l.spenders(A));
        Check.eq(0, l.allow.length);
    }

    static void testAllowanceLimit20() {
        CsUsdcToken.Ledger l = funded(A, B, Keys.key(0, 0));
        for (int i = 0; i < 20; i++) {
            l.approve(A, Keys.key(3, i), bi("1"));
        }
        l.approve(B, Keys.key(3, 99), bi("1"));      // other owners do not count
        l.approve(Keys.key(0, 0), Keys.key(3, 98), bi("1"));
        Check.throwsPrefix("limit", () -> l.approve(A, Keys.key(3, 20), bi("1")));
        l.approve(A, Keys.key(3, 3), bi("7"));       // changing an existing one is fine
        l.approve(A, Keys.key(3, 20), BigInteger.ZERO);
        Check.eq(20, l.spenders(A));
        l.approve(A, Keys.key(3, 0), BigInteger.ZERO);
        l.approve(A, Keys.key(3, 20), bi("1"));      // room again
        Check.eq(20, l.spenders(A));
        Check.eq(22, l.allow.length / CsUsdcToken.Ledger.ALW);
    }

    /** Allowances up to Amt.MAX_USDC (10^21 units, 9 bytes) round-trip exactly. */
    static void testLargeAllowanceRoundTrip() {
        CsUsdcToken.Ledger l = funded(A);
        BigInteger max = new BigInteger("1000000000000000000000");
        l.approve(A, S, max);
        Check.eq(max, l.allowance(A, S));
        l.approve(A, S, max.subtract(BigInteger.ONE));
        Check.eq(max.subtract(BigInteger.ONE), l.allowance(A, S));
        l.approve(A, T, BigInteger.ONE);
        Check.eq(BigInteger.ONE, l.allowance(A, T));
        Check.eq(BigInteger.ZERO, l.allowance(S, A));
    }

    static void testSelfTransferNoop() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("5"));
        l.transfer(A, A, u("2"));
        Check.eq("5.000000", bal(l, A));
        Check.throwsPrefix("amount", () -> l.transfer(A, A, u("6")));
        l.transfer(A, A, u("4.995"));                // no sweep: nothing moved
        Check.eq("5.000000", bal(l, A));
        Check.eq(u("5"), l.supply);
    }

    /** Records stay sorted by key whatever the insertion order; binary search finds every one. */
    static void testBalancesSortedAndFound() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        int n = 300;
        for (int j = 0; j < n; j++) {
            int i = (j * 7919) % n;
            l.credit(Keys.key(4, i), u("1") + i);
        }
        Check.eq(n, l.holders());
        for (int r = 1; r < l.holders(); r++) {
            Check.isTrue(CsUsdcToken.Recs.cmp(l.bal, (r - 1) * CsUsdcToken.Ledger.BAL,
                    CsUsdcToken.Recs.slice(l.bal, r * CsUsdcToken.Ledger.BAL, 32), 32) < 0, "ascending keys");
        }
        for (int i = 0; i < n; i++) {
            Check.eq(u("1") + i, l.balance(Keys.key(4, i)));
        }
        Check.eq(0L, l.balance(Keys.key(4, n)));
        l.transfer(Keys.key(4, 150), Keys.key(4, 5), l.balance(Keys.key(4, 150)));
        Check.eq(n - 1, l.holders());
        Check.eq(u("2") + 155, l.balance(Keys.key(4, 5)));
        i5(l);
    }

    /** A balance is a long of 10^-6 units: a credit past the ledger bound is refused, nothing changes. */
    static void testBalanceBound() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("4000000000000"));
        Check.throwsPrefix("amount", () -> l.credit(B, u("1000000000000")));
        Check.throwsPrefix("amount", () -> l.toFund(u("1000000000000")));
        Check.eq(u("4000000000000"), l.supply);
        Check.eq(1, l.holders());
    }

    // ---- holder policy (D24) ------------------------------------------------------------------

    static void testNewHolderNeedsOneCsUsdc() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("10"));
        l.approve(A, S, bi("10"));
        Check.eq("amount: new holder", Check.throwsPrefix("amount", () -> l.transfer(A, B, u("0.999999"))));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, u("0.5")));
        Check.eq("10.000000", bal(l, A));
        Check.eq(bi("10"), l.allowance(A, S));
        Check.eq(1, l.holders());
        l.transfer(A, B, u("1"));                    // exactly 1 creates the holder
        l.transfer(A, B, u("0.01"));                 // an existing holder may receive less than 1
        l.transferFrom(S, A, B, 1);
        Check.eq("1.010001", bal(l, B));
        l.transfer(B, C, u("1"));                    // B keeps 0.010001 (≥ 0.01)
        Check.eq("0.010001", bal(l, B));
        l.transfer(A, B, u("0.5"));                  // topping up below 1 is allowed
        Check.eq("0.510001", bal(l, B));
        i5(l);
    }

    static void testRemainderBelowCentGoesToDust() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.credit(A, u("5"));
        l.credit(B, u("5"));
        l.transfer(A, B, u("4.990001"));             // A would keep 0.009999
        Check.eq("0.000000", bal(l, A));
        Check.eq("9.990001", bal(l, B));
        Check.eq(u("0.009999"), l.dust);
        Check.eq(1, l.holders());
        i5(l);
        l.transfer(B, A, u("1"));
        l.transfer(A, B, u("0.99"));                 // A keeps exactly 0.01: no sweep
        Check.eq("0.010000", bal(l, A));
        // transferFrom never sweeps the owner (D24): refused; emptying it is fine and drops its allowances
        l.approve(B, S, bi("100"));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, B, A, u("9.98")));
        Check.eq("9.980001", bal(l, B));
        l.transferFrom(S, B, A, u("9.980001"));
        Check.eq("0.000000", bal(l, B));
        Check.eq(u("0.009999"), l.dust);
        Check.eq(BigInteger.ZERO, l.allowance(B, S));
        Check.eq(0, l.allow.length);
        i5(l);
    }

    /** Receiving and sending in one transfer: the receiver is new, the sender is swept, the count is unchanged. */
    static void testHolderCap() {
        CsUsdcToken.Ledger l = full();
        int cap = CsUsdcToken.Ledger.MAX_HOLDERS;
        byte[] h0 = Keys.key(5, 0);
        byte[] h1 = Keys.key(5, 1);
        Check.eq("limit: holders", Check.throwsPrefix("limit", () -> l.transfer(h0, A, u("1"))));
        Check.eq(cap, l.holders());
        l.transfer(h0, h1, u("1"));                  // between existing holders: fine
        l.transfer(h0, A, u("1"));                   // h0 leaves the table in the same transfer: room for A
        Check.eq(cap, l.holders());
        Check.eq("1.000000", bal(l, A));
        i5(l);
    }

    /** The table at MAX_HOLDERS, 2 csUSDC each. */
    private static CsUsdcToken.Ledger full() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        int cap = CsUsdcToken.Ledger.MAX_HOLDERS;
        byte[] b = new byte[cap * CsUsdcToken.Ledger.BAL];
        for (int i = 0; i < cap; i++) {
            System.arraycopy(Keys.key(5, i), 0, b, i * CsUsdcToken.Ledger.BAL, 32);
            CsUsdcToken.Recs.putLong(b, i * CsUsdcToken.Ledger.BAL + 32, 2_000_000L);
        }
        l.bal = b;
        l.supply = 2_000_000L * cap;
        return l;
    }

    /** credit (a mint order, N1) and pay (a debit) never refuse for the holder policy; below 0.01 to the dust. */
    static void testCreditBeyondMaxHolders() {
        CsUsdcToken.Ledger l = full();
        int cap = CsUsdcToken.Ledger.MAX_HOLDERS;
        Check.eq(22_000, cap);                       // the final MAX_HOLDERS (Task 19, StateBudgetTest: 1.2 MB)
        l.credit(B, u("0.5"));                       // beyond the cap and below 1: created
        Check.eq(cap + 1, l.holders());
        l.pay(C, u("3"));                            // a debit's payment (supply unchanged: Task 18 takes it from EXCHANGE)
        l.supply += u("3");
        Check.eq(cap + 2, l.holders());
        l.credit(X, u("0.009999"));                  // below 0.01: dust, no entry
        Check.eq(u("0.009999"), l.dust);
        Check.eq(cap + 2, l.holders());
        l.credit(B, 1);                              // an existing holder receives any amount
        Check.eq("0.500001", bal(l, B));
        Check.throwsPrefix("limit", () -> l.transfer(C, A, u("1")));     // a transfer still respects it
        i5(l);
    }

    private static byte[] holder(int i) {
        byte[] k = new byte[32];
        k[0] = 1;
        k[1] = (byte) (i >>> 24);
        k[2] = (byte) (i >>> 16);
        k[3] = (byte) (i >>> 8);
        k[4] = (byte) i;
        return k;
    }

    /** A ledger of n holders with 2 csUSDC each (the table written directly). */
    private static CsUsdcToken.Ledger holders(int n) {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        int w = CsUsdcToken.Ledger.BAL;
        l.bal = new byte[n * w];
        for (int i = 0; i < n; i++) {
            System.arraycopy(holder(i), 0, l.bal, i * w, 32);
            CsUsdcToken.Recs.putLong(l.bal, i * w + 32, 2_000_000L);
        }
        l.supply = n * 2_000_000L;
        return l;
    }

    /**
     * S1-4: from KEEP_FROM (40,000) holders on a wallet keeps at least 1 csUSDC or nothing. A send or a burn that
     * would leave less is refused `amount`; a mint order or a debit of less than 1 csUSDC to a wallet without an entry
     * goes to the buyback fund. Below KEEP_FROM nothing changes. I5 (supply = balances + dust + fund) after each.
     */
    static void testKeepOneCsUsdcFrom40000Holders() {
        int from = CsUsdcToken.Ledger.KEEP_FROM;
        Check.eq(40_000, from);
        byte[] fresh = Keys.key(3, 7);
        for (int n : new int[] {from - 1, from, from + 1}) {
            boolean on = n >= from;
            // a mint order below 1 csUSDC to a new wallet
            CsUsdcToken.Ledger l = holders(n);
            l.credit(fresh, u("0.5"));
            Check.eq(on ? n : n + 1, l.holders());
            Check.eq(on ? u("0.5") : 0L, l.fund);
            Check.eq(n * 2_000_000L + u("0.5"), l.supply);
            i5(l);
            // a mint order of 1 csUSDC always opens its entry
            l = holders(n);
            l.credit(fresh, u("1"));
            Check.eq(n + 1, l.holders());
            Check.eq(0L, l.fund);
            i5(l);
            // a debit's payment below 1 csUSDC to a new wallet
            l = holders(n);
            l.pay(fresh, u("0.999999"));
            l.supply += u("0.999999");                // the test's stand-in for the EXCHANGE side
            Check.eq(on ? n : n + 1, l.holders());
            Check.eq(on ? u("0.999999") : 0L, l.fund);
            i5(l);
            // a payment to a wallet that has an entry is credited, whatever the amount
            l = holders(n);
            l.credit(holder(5), 1);
            Check.eq(2_000_001L, l.balance(holder(5)));
            i5(l);
            // a transfer that leaves a rest below 1 csUSDC
            CsUsdcToken.Ledger t = holders(n);
            if (on) {
                Check.throwsPrefix("amount", () -> t.transfer(holder(0), holder(1), u("1.5")));
                Check.throwsPrefix("amount", () -> t.transfer(holder(0), holder(1), u("1.000001")));
            } else {
                t.transfer(holder(0), holder(1), u("1.5"));
                Check.eq(u("0.5"), t.balance(holder(0)));
            }
            i5(t);
            // ... one that leaves 1 csUSDC, and one that sends everything, pass
            CsUsdcToken.Ledger k = holders(n);
            k.transfer(holder(0), holder(1), u("1"));
            k.transfer(holder(2), holder(1), u("2"));
            Check.eq(n - 1, k.holders());
            i5(k);
            // a burn that leaves a rest below 1 csUSDC
            CsUsdcToken.Ledger b = holders(n);
            if (on) {
                Check.throwsPrefix("amount", () -> b.burn(holder(0), u("1.5"), u("0.05")));
            } else {
                b.burn(holder(0), u("1.5"), u("0.05"));
                Check.eq(u("0.5"), b.balance(holder(0)));
            }
            b.burn(holder(3), u("2"), u("0.05"));
            b.burn(holder(4), u("1"), u("0.05"));
            i5(b);
        }
    }

    /** EXCHANGE is never a user argument (`address`), and never swept to the dust (review M-5). */
    static void testExchangeKeyNeverAnArgument() {
        CsUsdcToken.Ledger l = funded(A);
        l.credit(EX, u("5"));
        Check.throwsPrefix("address", () -> l.transfer(A, EX, u("1")));
        Check.throwsPrefix("address", () -> l.transfer(EX, A, u("1")));
        Check.throwsPrefix("address", () -> l.transferFrom(S, EX, A, u("1")));
        Check.throwsPrefix("address", () -> l.transferFrom(EX, A, B, u("1")));
        Check.throwsPrefix("address", () -> l.transferFrom(S, A, EX, u("1")));
        Check.throwsPrefix("address", () -> l.approve(A, EX, bi("1")));
        Check.throwsPrefix("address", () -> l.approve(EX, A, bi("1")));
        Check.eq(0L, l.balance(EX));                 // not an owner argument: balanceOf answers 0
        Check.eq(u("5"), l.of(EX));
        Check.eq("105.000000|5.000000|0.000000|0.000000", l.text());
        CsUsdcToken.Ledger m = new CsUsdcToken.Ledger();
        m.credit(EX, u("0.005"));                    // a few thousandths stay in EXCHANGE
        m.pay(EX, 1);
        m.supply += 1;
        Check.eq(5_001L, m.of(EX));
        Check.eq(0L, m.dust);
        i5(m);
    }

    /** The fund (a mint order's fee) is supply held outside the balances (I5). */
    static void testFund() {
        CsUsdcToken.Ledger l = funded(A);
        l.toFund(u("0.05"));
        Check.eq(u("0.05"), l.fund);
        Check.eq(u("100.05"), l.supply);
        Check.eq("100.050000|0.000000|0.000000|0.050000", l.text());
        i5(l);
    }

    /** Per-call cost at the cap: one insert and one removal copy the whole balance array. */
    static void testInsertCostAtCap() {
        CsUsdcToken.Ledger l = full();
        byte[] first = Keys.key(5, 0);
        byte[] to = Keys.key(5, 0x7fffff);
        l.transfer(Keys.key(5, 1), first, u("2"));
        long best = Long.MAX_VALUE;
        for (int r = 0; r < 20; r++) {
            long t0 = System.nanoTime();
            l.transfer(first, to, u("2"));
            l.transfer(to, first, u("2"));
            best = Math.min(best, System.nanoTime() - t0);
        }
        System.out.println("  ledger at " + CsUsdcToken.Ledger.MAX_HOLDERS + " holders: two transfers " + best / 1000 + " us");
        Check.isTrue(best < 20_000_000L, "two transfers at the cap under 20 ms");
        i5(l);
    }

    /** D24: at most 512 non-zero allowances in all; changing or zeroing one is always fine. */
    static void testGlobalAllowanceBound() {
        CsUsdcToken.Ledger l = funded(A);
        int n = CsUsdcToken.Ledger.MAX_ALLOWANCES;
        for (int a = 0; a < n / 10 + 1; a++) {
            l.credit(Keys.key(8, a), u("1"));
        }
        for (int a = 0; a < n; a++) {
            l.approve(Keys.key(8, a / 10), Keys.key(9, a), bi("1"));
        }
        Check.throwsPrefix("limit", () -> l.approve(A, S, bi("1")));
        l.approve(A, S, BigInteger.ZERO);
        l.approve(Keys.key(8, 0), Keys.key(9, 3), bi("5"));
        l.approve(Keys.key(8, 0), Keys.key(9, 0), BigInteger.ZERO);
        l.approve(A, S, bi("1"));
        Check.eq(n, l.allow.length / CsUsdcToken.Ledger.ALW);
    }

    /** D24: a new allowance needs a balance entry; the owner's allowances go when the entry goes. */
    static void testAllowancesBelongToHolders() {
        CsUsdcToken.Ledger l = funded(A);
        Check.eq("state: no balance", Check.throwsPrefix("state", () -> l.approve(B, S, bi("1"))));
        l.approve(B, S, BigInteger.ZERO);
        l.approve(A, S, bi("5"));
        l.approve(A, T, bi("6"));
        l.credit(B, u("3"));
        l.approve(B, S, bi("1"));
        l.transfer(A, C, u("99.995"));               // A keeps 0.005: swept, its allowances dropped
        Check.eq(BigInteger.ZERO, l.allowance(A, S));
        Check.eq(BigInteger.ZERO, l.allowance(A, T));
        Check.eq(bi("1"), l.allowance(B, S));
        Check.eq(1, l.allow.length / CsUsdcToken.Ledger.ALW);
        i5(l);
    }
}
