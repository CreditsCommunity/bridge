import java.math.BigDecimal;

final class LedgerTest {

    static final String A = Keys.wallet(1, 0), B = Keys.wallet(1, 1), C = Keys.wallet(1, 2), S = Keys.wallet(2, 0),
            T = Keys.wallet(2, 1), X = Keys.wallet(2, 2);

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    /** A ledger where each owner holds 100 csUSDC (a new allowance needs a balance, D24). */
    private static CsUsdcBridge.Ledger funded(String... owners) {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        for (String o : owners) {
            l.mint(o, d("100"));
        }
        return l;
    }

    /** I5 of the ledger alone: Σ balances + dust = supply (no fund here). */
    private static void i5(CsUsdcBridge.Ledger l) {
        Check.eq(l.totalSupply, l.sumBalances().add(l.dust));
    }

    static void testTransferMovesAndRemovesZero() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("5"));
        l.transfer(A, B, d("2.5"));
        Check.eq("2.500000", l.balance(A).toPlainString());
        Check.eq("2.500000", l.balance(B).toPlainString());
        l.transfer(A, B, d("2.500000"));
        Check.eq(1, l.holders());                    // a zero balance is removed
        Check.eq("0.000000", l.balance(A).toPlainString());
        Check.eq("5.000000", l.balance(B).toPlainString());
        Check.throwsPrefix("amount", () -> l.transfer(A, B, d("0.000001")));
        Check.throwsPrefix("amount", () -> l.transfer(B, A, d("5.000001")));
        Check.throwsPrefix("amount", () -> l.transfer(B, A, d("1.0000001")));
        Check.throwsPrefix("address", () -> l.transfer(B, "A", d("1")));
        Check.eq("5.000000", l.totalSupply.toPlainString());
        i5(l);
    }

    static void testTransferFromWithinAllowance() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("10"));
        l.approve(A, S, d("4"));
        l.transferFrom(S, A, B, d("3"));
        Check.eq("1.000000", l.allowance(A, S).toPlainString());
        Check.eq("7.000000", l.balance(A).toPlainString());
        Check.eq("3.000000", l.balance(B).toPlainString());
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, d("2")));
        Check.throwsPrefix("amount", () -> l.transferFrom(X, A, B, d("1")));
        Check.eq("1.000000", l.allowance(A, S).toPlainString());
        l.transferFrom(S, A, B, d("1"));
        Check.eq("0.000000", l.allowance(A, S).toPlainString());
        Check.eq(0, l.allowanceCount());             // a used-up allowance is removed
        // within allowance but beyond the balance
        l.approve(A, S, d("100"));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, d("6.000001")));
        Check.eq("100.000000", l.allowance(A, S).toPlainString());
    }

    static void testApproveSetsNotAdds() {
        CsUsdcBridge.Ledger l = funded(A);
        l.approve(A, S, d("5"));
        l.approve(A, S, d("3"));
        Check.eq("3.000000", l.allowance(A, S).toPlainString());
        Check.throwsPrefix("amount", () -> l.approve(A, S, d("-1")));
        Check.throwsPrefix("amount", () -> l.approve(A, S, d("0.0000001")));
        Check.throwsPrefix("amount", () -> l.approve(A, S, d("1E+99")));
        Check.eq("3.000000", l.allowance(A, S).toPlainString());
    }

    static void testApproveZeroRemoves() {
        CsUsdcBridge.Ledger l = funded(A);
        l.approve(A, S, d("5"));
        l.approve(A, T, d("1"));
        l.approve(A, S, d("0"));
        Check.eq(1, l.spenders(A));                  // a zero allowance is removed
        l.approve(A, T, d("0.000"));
        Check.eq(0, l.spenders(A));
        Check.eq(0, l.allowanceCount());
        Check.eq("0.000000", l.allowance(A, S).toPlainString());
    }

    static void testAllowanceLimit20() {
        CsUsdcBridge.Ledger l = funded(A, B, Keys.wallet(0, 0));
        for (int i = 0; i < 20; i++) {
            l.approve(A, Keys.wallet(3, i), d("1"));
        }
        l.approve(B, Keys.wallet(3, 99), d("1"));    // other owners do not count
        l.approve(Keys.wallet(0, 0), Keys.wallet(3, 98), d("1"));
        Check.throwsPrefix("limit", () -> l.approve(A, Keys.wallet(3, 20), d("1")));
        l.approve(A, Keys.wallet(3, 3), d("7"));     // changing an existing one is fine
        l.approve(A, Keys.wallet(3, 20), d("0"));    // a zero for a new spender stores nothing
        Check.eq(20, l.spenders(A));
        l.approve(A, Keys.wallet(3, 0), d("0"));
        l.approve(A, Keys.wallet(3, 20), d("1"));    // room again
        Check.eq(20, l.spenders(A));
        Check.eq(22, l.allowanceCount());
    }

    /** Allowances up to Amt.MAX_USDC (10^21 units, 9 bytes) round-trip exactly. */
    static void testLargeAllowanceRoundTrip() {
        CsUsdcBridge.Ledger l = funded(A);
        l.approve(A, S, d("1000000000000000"));
        Check.eq("1000000000000000.000000", l.allowance(A, S).toPlainString());
        l.approve(A, S, d("999999999999999.999999"));
        Check.eq("999999999999999.999999", l.allowance(A, S).toPlainString());
        l.approve(A, T, d("0.000001"));
        Check.eq("0.000001", l.allowance(A, T).toPlainString());
        Check.eq("0.000000", l.allowance(S, A).toPlainString());
        Check.eq("0.000000", l.allowance("not an address", A).toPlainString());
    }

    static void testSelfTransferNoop() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("5"));
        l.transfer(A, A, d("2"));
        Check.eq("5.000000", l.balance(A).toPlainString());
        Check.throwsPrefix("amount", () -> l.transfer(A, A, d("6")));
        Check.throwsPrefix("amount", () -> l.transfer(A, A, d("0")));
        l.transfer(A, A, d("4.995"));                // no sweep: nothing moved
        Check.eq("5.000000", l.balance(A).toPlainString());
        Check.eq("5.000000", l.totalSupply.toPlainString());
    }

    static void testMintBurnSupply() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("5"));
        l.mint(B, d("3"));
        Check.eq("8.000000", l.totalSupply.toPlainString());
        l.burn(A, d("2"));
        Check.eq("6.000000", l.totalSupply.toPlainString());
        Check.eq("3.000000", l.balance(A).toPlainString());
        Check.throwsPrefix("amount", () -> l.burn(A, d("3.000001")));
        Check.throwsPrefix("amount", () -> l.mint(A, d("0")));
        // debit and settle move funds without changing the supply (escrow, fund)
        l.debit(A, d("1"));
        Check.eq("6.000000", l.totalSupply.toPlainString());
        Check.eq("2.000000", l.balance(A).toPlainString());
        l.settle(C, d("1"));
        Check.eq("1.000000", l.balance(C).toPlainString());
        Check.throwsPrefix("amount", () -> l.debit(A, d("2.000001")));
        l.burn(A, d("2"));
        Check.eq(2, l.holders());                    // a burnt-out balance is removed
        Check.eq("4.000000", l.totalSupply.toPlainString());
    }

    // ---- encoding ---------------------------------------------------------------------------

    /** Records stay sorted by key whatever the insertion order; binary search finds every one. */
    static void testBalancesSortedAndFound() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int n = 300;
        for (int j = 0; j < n; j++) {
            int i = (j * 7919) % n;                   // a permutation of 0..n-1
            l.mint(Keys.wallet(4, i), d("1").add(BigDecimal.valueOf(i, 6)));
        }
        l.mint(Keys.wallet(0, 0), d("2"));           // below every other key
        l.mint(Keys.wallet(255, 0xffffff), d("3"));  // above
        Check.eq(n + 2, l.holders());
        for (int r = 1; r < l.holders(); r++) {
            Check.isTrue(CsUsdcBridge.Recs.cmp(l.bal, (r - 1) * CsUsdcBridge.Ledger.BAL,
                    CsUsdcBridge.Recs.slice(l.bal, r * CsUsdcBridge.Ledger.BAL, 32), 32) < 0, "ascending keys");
        }
        for (int i = 0; i < n; i++) {
            Check.eq(d("1").add(BigDecimal.valueOf(i, 6)).setScale(6), l.balance(Keys.wallet(4, i)));
        }
        Check.eq("2.000000", l.balance(Keys.wallet(0, 0)).toPlainString());
        Check.eq("3.000000", l.balance(Keys.wallet(255, 0xffffff)).toPlainString());
        Check.eq("0.000000", l.balance(Keys.wallet(4, n)).toPlainString());
        Check.eq("0.000000", l.balance(Keys.wallet(0, 1)).toPlainString());
        Check.eq("0.000000", l.balance("nope").toPlainString());
        Check.eq("0.000000", l.balance(null).toPlainString());
        // removals at the first, a middle and the last record
        l.transfer(Keys.wallet(0, 0), Keys.wallet(4, 5), d("2"));
        l.transfer(Keys.wallet(255, 0xffffff), Keys.wallet(4, 5), d("3"));
        l.transfer(Keys.wallet(4, 150), Keys.wallet(4, 5), l.balance(Keys.wallet(4, 150)));
        Check.eq(n - 1, l.holders());
        Check.eq("0.000000", l.balance(Keys.wallet(4, 150)).toPlainString());
        Check.eq(d("1.000005").add(d("5")).add(d("1.000150")), l.balance(Keys.wallet(4, 5)));
        i5(l);
    }

    /** Recs edges: empty array, before the first, after the last, exact hits. */
    static void testRecsBinarySearchEdges() {
        byte[] none = CsUsdcBridge.Recs.EMPTY;
        Check.eq(-1, CsUsdcBridge.Recs.find(none, 4, new byte[]{1}, 1));
        byte[] a = {10, 0, 0, 0, 20, 0, 0, 0, (byte) 200, 0, 0, 0};
        Check.eq(-1, CsUsdcBridge.Recs.find(a, 4, new byte[]{5}, 1));
        Check.eq(0, CsUsdcBridge.Recs.find(a, 4, new byte[]{10}, 1));
        Check.eq(-2, CsUsdcBridge.Recs.find(a, 4, new byte[]{15}, 1));
        Check.eq(1, CsUsdcBridge.Recs.find(a, 4, new byte[]{20}, 1));
        Check.eq(2, CsUsdcBridge.Recs.find(a, 4, new byte[]{(byte) 200}, 1));   // unsigned: 200 > 20
        Check.eq(-4, CsUsdcBridge.Recs.find(a, 4, new byte[]{(byte) 255}, 1));
        byte[] b = CsUsdcBridge.Recs.insert(a, 4, 3, new byte[]{(byte) 255, 1, 2, 3});
        Check.eq(3, CsUsdcBridge.Recs.find(b, 4, new byte[]{(byte) 255}, 1));
        b = CsUsdcBridge.Recs.remove(b, 4, 0);
        Check.eq(-1, CsUsdcBridge.Recs.find(b, 4, new byte[]{10}, 1));
        Check.eq(3, CsUsdcBridge.Recs.count(b, 4));
        byte[] r = new byte[12];
        CsUsdcBridge.Recs.putLong(r, 2, -2L);
        Check.eq(-2L, CsUsdcBridge.Recs.getLong(r, 2));
        CsUsdcBridge.Recs.putInt(r, 0, 0x80000001);
        Check.eq(0x80000001, CsUsdcBridge.Recs.getInt(r, 0));
    }

    /** A balance is a long of 10^-6 units: a mint above the ledger bound is refused, nothing changes. */
    static void testBalanceBound() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("4000000000000"));               // 4 * 10^18 units < 2^62
        Check.throwsPrefix("amount", () -> l.mint(B, d("1000000000000")));   // supply would pass 2^62
        Check.throwsPrefix("amount", () -> l.mint(A, d("1000000000000000")));
        Check.eq("4000000000000.000000", l.totalSupply.toPlainString());
        Check.eq(1, l.holders());
    }

    // ---- holder policy (D24) ------------------------------------------------------------------

    static void testNewHolderNeedsOneCsUsdc() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("10"));
        l.approve(A, S, d("10"));
        Check.eq("amount: new holder needs at least 1 csUSDC",
                Check.throwsPrefix("amount", () -> l.transfer(A, B, d("0.999999"))));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, A, B, d("0.5")));
        Check.eq("10.000000", l.balance(A).toPlainString());
        Check.eq("10.000000", l.allowance(A, S).toPlainString());
        Check.eq(1, l.holders());
        l.transfer(A, B, d("1"));                    // exactly 1 creates the holder
        Check.eq("1.000000", l.balance(B).toPlainString());
        l.transfer(A, B, d("0.01"));                 // an existing holder may receive less than 1
        l.transferFrom(S, A, B, d("0.000001"));
        Check.eq("1.010001", l.balance(B).toPlainString());
        l.transfer(B, C, d("1"));                    // B keeps 0.010001 (≥ 0.01): stays below 1
        Check.eq("0.010001", l.balance(B).toPlainString());
        l.transfer(A, B, d("0.5"));                  // topping up below 1 is allowed
        Check.eq("0.510001", l.balance(B).toPlainString());
        i5(l);
    }

    static void testRemainderBelowCentGoesToDust() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("5"));
        l.mint(B, d("5"));
        l.transfer(A, B, d("4.990001"));             // A would keep 0.009999
        Check.eq("0.000000", l.balance(A).toPlainString());
        Check.eq("9.990001", l.balance(B).toPlainString());
        Check.eq("0.009999", l.dust.toPlainString());
        Check.eq(1, l.holders());
        i5(l);
        l.transfer(B, A, d("1"));
        l.transfer(A, B, d("0.99"));                 // A keeps exactly 0.01: no sweep
        Check.eq("0.010000", l.balance(A).toPlainString());
        Check.eq("0.009999", l.dust.toPlainString());
        // transferFrom never sweeps the owner (D24): refused; emptying it is fine and drops its allowances
        l.approve(B, S, d("100"));
        Check.throwsPrefix("amount", () -> l.transferFrom(S, B, A, d("9.98")));     // would keep 0.000001
        Check.eq("9.980001", l.balance(B).toPlainString());
        l.transferFrom(S, B, A, d("9.980001"));
        Check.eq("0.000000", l.balance(B).toPlainString());
        Check.eq("0.009999", l.dust.toPlainString());
        Check.eq("0.000000", l.allowance(B, S).toPlainString());
        Check.eq(0, l.allowanceCount());
        // debit and burn sweep
        l.debit(A, d("9.985"));                      // A had 9.990001: keeps 0.005001
        Check.eq("0.015000", l.dust.toPlainString());
        Check.eq(0, l.holders());
        Check.eq("10.000000", l.totalSupply.toPlainString());
        Check.eq("0.000000", l.sumBalances().toPlainString());
        l.mint(C, d("2"));
        l.burn(C, d("1.995"));
        Check.eq("0.020000", l.dust.toPlainString());
        Check.eq("10.005000", l.totalSupply.toPlainString());
        Check.eq(l.totalSupply, l.dust.add(d("9.985")));         // 9.985 left the balances by debit (escrow)
    }

    /** Receiving and sending in one transfer: the receiver is new, the sender is swept, the count is unchanged. */
    static void testHolderCap() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int cap = CsUsdcBridge.MAX_HOLDERS;
        // fill the table directly (one record per holder, keys ascending, 1 csUSDC each)
        byte[] bal = new byte[cap * CsUsdcBridge.Ledger.BAL];
        for (int i = 0; i < cap; i++) {
            System.arraycopy(Keys.key(5, i), 0, bal, i * CsUsdcBridge.Ledger.BAL, 32);
            CsUsdcBridge.Recs.putLong(bal, i * CsUsdcBridge.Ledger.BAL + 32, 2_000_000L);
        }
        l.bal = bal;
        l.totalSupply = d("2").multiply(BigDecimal.valueOf(cap)).setScale(6);
        String h0 = Keys.wallet(5, 0);
        String h1 = Keys.wallet(5, 1);
        Check.eq("limit: at most " + cap + " csUSDC holders",
                Check.throwsPrefix("limit", () -> l.transfer(h0, A, d("1"))));
        Check.eq(cap, l.holders());
        l.transfer(h0, h1, d("1"));                  // between existing holders: fine
        l.transfer(h0, A, d("1"));                   // h0 leaves the table in the same transfer: room for A
        Check.eq(cap, l.holders());
        Check.eq("1.000000", l.balance(A).toPlainString());
        Check.eq("0.000000", l.balance(h0).toPlainString());
        l.mint(B, d("5"));                           // the bridge mint is exempt from the cap
        Check.eq(cap + 1, l.holders());
        Check.throwsPrefix("limit", () -> l.transfer(B, C, d("1")));
        i5(l);
    }

    /** The mint never refuses for the holder policy: below 1 it creates the holder, below 0.01 it goes to dust. */
    static void testMintExemptFromNewHolderRule() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mint(A, d("0.5"));
        Check.eq("0.500000", l.balance(A).toPlainString());
        l.mint(B, d("0.009999"));
        Check.eq("0.000000", l.balance(B).toPlainString());
        Check.eq("0.009999", l.dust.toPlainString());
        Check.eq(1, l.holders());
        Check.eq("0.509999", l.totalSupply.toPlainString());
        l.mint(A, d("0.000001"));                    // an existing holder receives any amount
        Check.eq("0.500001", l.balance(A).toPlainString());
        i5(l);
    }

    /** Per-call cost at the cap: one insert and one removal copy the whole balance array. */
    static void testInsertCostAtCap() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int cap = CsUsdcBridge.MAX_HOLDERS;
        byte[] bal = new byte[(cap - 1) * CsUsdcBridge.Ledger.BAL];
        for (int i = 0; i < cap - 1; i++) {
            System.arraycopy(Keys.key(5, 2 * i + 2), 0, bal, i * CsUsdcBridge.Ledger.BAL, 32);
            CsUsdcBridge.Recs.putLong(bal, i * CsUsdcBridge.Ledger.BAL + 32, 2_000_000L);
        }
        l.bal = bal;
        l.totalSupply = d("2").multiply(BigDecimal.valueOf(cap - 1)).setScale(6);
        String first = Keys.wallet(5, 2);
        long best = Long.MAX_VALUE;
        for (int r = 0; r < 20; r++) {
            String to = Keys.wallet(5, 1);           // inserted before every record, then removed again
            long t0 = System.nanoTime();
            l.transfer(first, to, d("1"));
            l.transfer(to, first, d("1"));
            best = Math.min(best, System.nanoTime() - t0);
        }
        System.out.println("  ledger at " + cap + " holders: insert + remove at the front, two transfers "
                + best / 1000 + " us");
        Check.isTrue(best < 20_000_000L, "two transfers at the cap under 20 ms");
        i5(l);
    }

    /** D24: at most MAX_ALLOWANCE_ENTRIES non-zero allowances in all; changing or zeroing one is always fine. */
    static void testGlobalAllowanceBound() {
        CsUsdcBridge.Ledger l = funded(A);
        int n = CsUsdcBridge.MAX_ALLOWANCE_ENTRIES;
        for (int a = 0; a < n / 10 + 1; a++) {
            l.mint(Keys.wallet(8, a), d("1"));
        }
        for (int a = 0; a < n; a++) {
            l.approve(Keys.wallet(8, a / 10), Keys.wallet(9, a), d("1"));
        }
        Check.eq(n, l.allowanceCount());
        Check.eq("limit: at most " + n + " allowances in all",
                Check.throwsPrefix("limit", () -> l.approve(A, S, d("1"))));
        l.approve(A, S, d("0"));                     // a zero stores nothing: fine
        l.approve(Keys.wallet(8, 0), Keys.wallet(9, 3), d("5"));   // changing an existing one: fine
        l.approve(Keys.wallet(8, 0), Keys.wallet(9, 0), d("0"));   // room again
        l.approve(A, S, d("1"));
        Check.eq(n, l.allowanceCount());
    }

    /** D24: a new allowance needs a balance entry; the owner's allowances go when the entry goes. */
    static void testAllowancesBelongToHolders() {
        CsUsdcBridge.Ledger l = funded(A);
        Check.eq("state: a new allowance needs a csUSDC balance",
                Check.throwsPrefix("state", () -> l.approve(B, S, d("1"))));
        l.approve(B, S, d("0"));                     // a zero stores nothing: fine
        l.approve(A, S, d("5"));
        l.approve(A, T, d("6"));
        l.mint(B, d("3"));
        l.approve(B, S, d("1"));
        l.transfer(A, C, d("99.995"));               // A keeps 0.005: swept, its allowances dropped
        Check.eq("0.000000", l.allowance(A, S).toPlainString());
        Check.eq("0.000000", l.allowance(A, T).toPlainString());
        Check.eq("1.000000", l.allowance(B, S).toPlainString());
        Check.eq(1, l.allowanceCount());
        l.burn(B, d("3"));                           // emptied by burn: dropped too
        Check.eq(0, l.allowanceCount());
        Check.throwsPrefix("amount", () -> l.transferFrom(S, B, C, d("1")));
    }

    /** settle (escrow returns, fills): no 1-csUSDC rule, no cap; a new entry below 0.01 goes to dust. */
    static void testSettleExemptFromHolderPolicy() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int cap = CsUsdcBridge.MAX_HOLDERS;
        byte[] bal = new byte[cap * CsUsdcBridge.Ledger.BAL];
        for (int i = 0; i < cap; i++) {
            System.arraycopy(Keys.key(5, i), 0, bal, i * CsUsdcBridge.Ledger.BAL, 32);
            CsUsdcBridge.Recs.putLong(bal, i * CsUsdcBridge.Ledger.BAL + 32, 2_000_000L);
        }
        l.bal = bal;
        l.totalSupply = d("2").multiply(BigDecimal.valueOf(cap)).setScale(6);
        l.debit(Keys.wallet(5, 0), d("1"));          // 1 csUSDC in escrow
        l.debit(Keys.wallet(5, 1), d("1"));
        l.settle(A, d("0.5"));                       // at the cap, below 1: settled
        Check.eq("0.500000", l.balance(A).toPlainString());
        Check.eq(cap + 1, l.holders());
        l.settle(B, d("0.005"));                     // below 0.01: dust, no entry
        Check.eq("0.005000", l.dust.toPlainString());
        Check.eq(cap + 1, l.holders());
        l.settle(A, d("1.495"));
        Check.eq("1.995000", l.balance(A).toPlainString());
        Check.eq(l.totalSupply, l.sumBalances().add(l.dust));
    }
}
