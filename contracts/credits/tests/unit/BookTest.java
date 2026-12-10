import java.math.BigDecimal;
import java.math.RoundingMode;

/** The CS/csUSDC order book (§5.9, Task 12): placing, matching with the closed-form fill, limits, cancels. */
final class BookTest {

    static final long T0 = 1_700_000_000_000L;
    static final BigDecimal FEE = new BigDecimal("0.001");      // swapFee 0.1 % (§11)
    static final BigDecimal ZERO = CsUsdcBridge.Amt.ZERO;
    static final String CAROL = Keys.wallet(20, 0), ALICE = Keys.wallet(20, 1), BOB = Keys.wallet(20, 2),
            DAVE = Keys.wallet(20, 3);

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    private static String s(BigDecimal v) {
        return v.toPlainString();
    }

    /** §8.3: ask 10,000 CS at 0.01, buy(101) → 10,000 CS for 100 + 0.1 fee, 0.9 unspent. */
    static void testBuyScenario83() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long id = b.placeAsk(CAROL, d("10000"), d("0.01"), T0);
        Check.eq("10000.000000", s(b.asksEscrowCs));
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, d("101"), null, ZERO, null, FEE, 50);
        Check.eq("10000.000000", s(r.cs));
        Check.eq("100.000000", s(r.usdcGross));
        Check.eq("0.100000", s(r.fee));
        Check.eq("0.900000", s(r.unspent));
        Check.eq(1, r.fills.size());
        CsUsdcBridge.Fill f = r.fills.get(0);
        Check.eq(id, f.orderId);
        Check.eq(CAROL, f.maker);
        Check.eq("100.000000", s(f.usdc));
        Check.isTrue(!f.self, "a fill between two wallets is not a self-fill");
        Check.isTrue(b.get(id) == null, "a filled ask is removed");
        Check.eq("0.000000", s(b.asksEscrowCs));
        Check.eq(0, b.orderCount());
    }

    /** §16.1 step 7: ask remaining 49,400.699400 at 0.02, buy(200.2, max 0.02) → 10,000 CS, 200 + 0.2. */
    static void testCarolBuy161Step7() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long id = b.placeAsk(CAROL, d("49400.699400"), d("0.02"), T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(BOB, d("200.2"), d("0.02"), ZERO, null, FEE, 50);
        Check.eq("10000.000000", s(r.cs));
        Check.eq("200.000000", s(r.usdcGross));
        Check.eq("0.200000", s(r.fee));
        Check.eq("0.000000", s(r.unspent));
        Check.eq("39400.699400", s(b.get(id).remaining));
        Check.eq("39400.699400", s(b.asksEscrowCs));
    }

    /** F9: at a price of 0.000001 the budget-limited fill is closed-form (≤ 4 corrective steps), cost + fee ≤ budget. */
    static void testLowPriceFillBounded() {
        BigDecimal p = d("0.000001");
        BigDecimal budget = d("50.123457");
        BigDecimal[] f = CsUsdcBridge.Book.budgetFill(budget, p, FEE, d("100000000"));
        BigDecimal qty = f[0], cost = f[1], fee = f[2];
        Check.isTrue(f[3].intValue() <= 4, "at most 4 corrective steps, got " + f[3]);
        Check.isTrue(cost.add(fee).compareTo(budget) <= 0, "cost + fee within the budget");
        Check.eq(cost, qty.multiply(p).setScale(6, RoundingMode.CEILING));
        Check.eq(fee, cost.multiply(FEE).setScale(6, RoundingMode.CEILING));
        BigDecimal more = qty.add(CsUsdcBridge.Amt.UNIT).multiply(p).setScale(6, RoundingMode.CEILING);
        Check.isTrue(more.add(more.multiply(FEE).setScale(6, RoundingMode.CEILING)).compareTo(budget) > 0,
                "one more 0.000001 CS would exceed the budget");
        // through the book, with a huge ask at that price: one fill, the same values
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        b.placeAsk(CAROL, d("100000000"), p, T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, budget, null, ZERO, null, FEE, 50);
        Check.eq(s(qty), s(r.cs));
        Check.eq(s(cost), s(r.usdcGross));
        Check.eq(budget.subtract(cost).subtract(fee), r.unspent);
        // many budgets at many prices: never above, never one unit short (largest qty)
        String[] prices = {"0.000001", "0.000003", "0.000007", "0.013", "0.02", "1.999999", "999999.999999"};
        String[] rates = {"0", "0.001", "0.01", "0.0037"};
        for (String ps : prices) {
            for (String rs : rates) {
                for (long u = 1; u < 400_000_000L; u = u * 7 + 3) {
                    BigDecimal bud = BigDecimal.valueOf(u, 6);
                    BigDecimal pr = d(ps), rate = d(rs);
                    BigDecimal[] g = CsUsdcBridge.Book.budgetFill(bud, pr, rate, d("100000000"));
                    Check.isTrue(g[3].intValue() <= 4, "steps " + g[3]);
                    Check.isTrue(g[1].add(g[2]).compareTo(bud) <= 0, "within budget " + bud + " at " + ps);
                    if (g[0].compareTo(d("100000000")) < 0) {
                        BigDecimal c2 = g[0].add(CsUsdcBridge.Amt.UNIT).multiply(pr).setScale(6, RoundingMode.CEILING);
                        Check.isTrue(c2.add(c2.multiply(rate).setScale(6, RoundingMode.CEILING)).compareTo(bud) > 0,
                                "largest qty for " + bud + " at " + ps + " rate " + rs);
                    }
                }
            }
        }
    }

    /** Asks by price ascending then id; bids by price descending then id (§5.9). */
    static void testPriceThenIdOrder() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long a1 = b.placeAsk(CAROL, d("10"), d("0.02"), T0);
        long a2 = b.placeAsk(BOB, d("10"), d("0.01"), T0);
        long a3 = b.placeAsk(CAROL, d("10"), d("0.01"), T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, d("1000"), null, ZERO, null, FEE, 50);
        Check.eq(3, r.fills.size());
        Check.eq(a2, r.fills.get(0).orderId);
        Check.eq(a3, r.fills.get(1).orderId);
        Check.eq(a1, r.fills.get(2).orderId);
        long b1 = b.placeBid(CAROL, d("1"), d("0.01"), T0);
        long b2 = b.placeBid(BOB, d("1"), d("0.02"), T0);
        long b3 = b.placeBid(CAROL, d("1"), d("0.02"), T0);
        CsUsdcBridge.TakeResult s = b.sellIntoBids(ALICE, d("1000"), ZERO, ZERO, null, FEE, 50);
        Check.eq(3, s.fills.size());
        Check.eq(b2, s.fills.get(0).orderId);
        Check.eq(b3, s.fills.get(1).orderId);
        Check.eq(b1, s.fills.get(2).orderId);
        Check.eq("200.000000", s(s.cs));        // 50 + 50 + 100
        Check.eq("800.000000", s(s.unspent));
    }

    /** At most 50 fills per call; the rest of the budget is returned. */
    static void testFiftyFillsMax() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        for (int i = 0; i < 60; i++) {
            b.placeAsk(Keys.wallet(21, i / 20), d("10"), d("0.01"), T0);
        }
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, d("1000"), null, ZERO, null, FEE, 50);
        Check.eq(50, r.fills.size());
        Check.eq("500.000000", s(r.cs));
        Check.eq("5.000000", s(r.usdcGross));
        Check.eq("0.005000", s(r.fee));          // ceil6(0.1 × 0.001) = 0.0001 per fill
        Check.eq("994.995000", s(r.unspent));
        Check.eq(10, b.orderCount());
    }

    /** Bid 10 csUSDC at 0.02, sell 500 CS → the seller gets 9.99, fee 0.01; the bid holds the CS. */
    static void testSellIntoBidsFeeFromSeller() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long id = b.placeBid(CAROL, d("10"), d("0.02"), T0);
        Check.eq("10.000000", s(b.bidEscrow));
        CsUsdcBridge.TakeResult r = b.sellIntoBids(ALICE, d("500"), ZERO, ZERO, null, FEE, 50);
        Check.eq("500.000000", s(r.cs));
        Check.eq("10.000000", s(r.usdcGross));
        Check.eq("0.010000", s(r.fee));
        Check.eq("9.990000", s(r.usdcGross.subtract(r.fee)));
        Check.eq("0.000000", s(r.unspent));
        Check.eq("0.000000", s(b.bidEscrow));
        CsUsdcBridge.Order o = b.get(id);           // closed, kept for its filled CS (ruling b)
        Check.isTrue(o != null, "a filled bid is kept until its maker collects the CS");
        Check.eq("0.000000", s(o.remaining));
        Check.eq("500.000000", s(o.filledCs));
        Check.eq("500.000000", s(b.bidFilledCs));
        Check.eq("500.000000", s(b.claimFills(id, CAROL)));
        Check.isTrue(b.get(id) == null, "collected and closed: removed");
        Check.eq("0.000000", s(b.bidFilledCs));
    }

    /** A bid whose remainder cannot buy 0.000001 CS is closed; the remainder is refunded through the fill. */
    static void testBidRemainderRefunded() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long id = b.placeBid(CAROL, d("0.100001"), d("0.02"), T0);
        CsUsdcBridge.TakeResult r = b.sellIntoBids(ALICE, d("100"), ZERO, ZERO, null, FEE, 50);
        Check.eq("5.000050", s(r.cs));               // floor6(0.100001 / 0.02) = 5.00005
        Check.eq(1, r.fills.size());
        CsUsdcBridge.Fill f = r.fills.get(0);
        Check.eq("5.000050", s(f.cs));
        Check.eq("0.100001", s(f.usdc));
        Check.eq("0.000000", s(f.refund));
        Check.eq("0.000000", s(b.get(id).remaining));
        CsUsdcBridge.Book c = new CsUsdcBridge.Book();
        long id2 = c.placeBid(CAROL, d("0.100003"), d("0.03"), T0);
        CsUsdcBridge.TakeResult r2 = c.sellIntoBids(ALICE, d("100"), ZERO, ZERO, null, FEE, 50);
        CsUsdcBridge.Fill g = r2.fills.get(0);
        Check.eq("3.333433", s(g.cs));               // floor6(0.100003 / 0.03)
        Check.eq("0.100003", s(g.usdc));             // ceil6(3.333433 × 0.03) = 0.10000299 → 0.100003
        Check.eq("0.000000", s(g.refund));
        CsUsdcBridge.Book e = new CsUsdcBridge.Book();
        long id3 = e.placeBid(CAROL, d("0.15"), d("0.07"), T0);
        CsUsdcBridge.TakeResult r3 = e.sellIntoBids(ALICE, d("100"), ZERO, ZERO, null, FEE, 50);
        CsUsdcBridge.Fill h = r3.fills.get(0);
        Check.eq("2.142857", s(h.cs));               // floor6(0.15 / 0.07)
        Check.eq("0.150000", s(h.usdc));             // ceil6(0.14999999) = 0.150000: nothing left
        Check.eq("0.000000", s(e.bidEscrow));
        Check.isTrue(e.get(id3).remaining.signum() == 0, "closed");
        Check.isTrue(c.get(id2).remaining.signum() == 0, "closed");
        // a partial sell that leaves less than one unit's price: closed and refunded
        CsUsdcBridge.Book k = new CsUsdcBridge.Book();
        long id4 = k.placeBid(CAROL, d("10.500003"), d("5"), T0);
        CsUsdcBridge.TakeResult r4 = k.sellIntoBids(ALICE, d("2.1"), ZERO, ZERO, null, FEE, 50);
        CsUsdcBridge.Fill m = r4.fills.get(0);
        Check.eq("2.100000", s(m.cs));
        Check.eq("10.500000", s(m.usdc));
        Check.eq("0.000003", s(m.refund));           // 0.000003 cannot buy 0.000001 CS at 5
        Check.eq("0.000000", s(k.bidEscrow));
        Check.eq("0.000000", s(k.get(id4).remaining));
    }

    /** §5.1 order limits: 20 per wallet, 2,000 in all, 10 CS and 0.10 csUSDC minimum. */
    static void testLimits() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        for (int i = 0; i < 10; i++) {
            b.placeAsk(CAROL, d("10"), d("0.01"), T0);
            b.placeBid(CAROL, d("0.1"), d("0.01"), T0);
        }
        Check.throwsPrefix("limit", () -> b.placeAsk(CAROL, d("10"), d("0.01"), T0));
        Check.throwsPrefix("limit", () -> b.placeBid(CAROL, d("0.1"), d("0.01"), T0));
        Check.throwsPrefix("amount", () -> b.placeAsk(BOB, d("9.999999"), d("0.01"), T0));
        Check.throwsPrefix("amount", () -> b.placeBid(BOB, d("0.099999"), d("0.01"), T0));
        Check.throwsPrefix("amount", () -> b.placeAsk(BOB, d("10"), ZERO, T0));
        Check.throwsPrefix("amount", () -> b.placeBid(BOB, d("0.1"), d("0.0000001"), T0));
        Check.throwsPrefix("amount", () -> b.placeBid(BOB, d("0.1"), d("1000000"), T0));   // buys < 0.000001 CS
        CsUsdcBridge.Book c = new CsUsdcBridge.Book();
        for (int i = 0; i < CsUsdcBridge.MAX_ORDERS; i++) {
            String w = Keys.wallet(22, i / CsUsdcBridge.MAX_ORDERS_PER_WALLET);
            if (i % 2 == 0) {
                c.placeAsk(w, d("10"), d("0.01"), T0);
            } else {
                c.placeBid(w, d("0.1"), d("0.01"), T0);
            }
        }
        Check.eq(CsUsdcBridge.MAX_ORDERS, c.orderCount());
        Check.throwsPrefix("limit", () -> c.placeAsk(DAVE, d("10"), d("0.01"), T0));
        Check.throwsPrefix("limit", () -> c.placeBid(DAVE, d("0.1"), d("0.01"), T0));
        Check.eq(CsUsdcBridge.MAX_ORDERS, c.orderCount());
        Check.eq(2000, CsUsdcBridge.MAX_ORDERS);
        Check.eq(20, CsUsdcBridge.MAX_ORDERS_PER_WALLET);
    }

    /** cancel returns the order with its escrow; only the owner; only the right side. */
    static void testCancelReturnsEscrow() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        long a = b.placeAsk(CAROL, d("10000"), d("0.01"), T0);
        long bid = b.placeBid(BOB, d("5"), d("0.01"), T0);
        Check.throwsPrefix("state", () -> b.cancel(a, BOB, true));
        Check.throwsPrefix("state", () -> b.cancel(a, CAROL, false));
        Check.throwsPrefix("state", () -> b.cancel(999, CAROL, true));
        b.takeAsks(ALICE, d("20.02"), null, ZERO, null, FEE, 50);           // 2,000 CS bought
        CsUsdcBridge.Order o = b.cancel(a, CAROL, true);
        Check.eq("8000.000000", s(o.remaining));
        Check.isTrue(o.ask, "an ask");
        Check.eq("0.000000", s(b.asksEscrowCs));
        b.sellIntoBids(ALICE, d("100"), ZERO, ZERO, null, FEE, 50);          // 100 CS for 1 csUSDC
        CsUsdcBridge.Order ob = b.cancel(bid, BOB, false);
        Check.eq("4.000000", s(ob.remaining));
        Check.eq("100.000000", s(ob.filledCs));
        Check.eq("0.000000", s(b.bidEscrow));
        Check.eq("0.000000", s(b.bidFilledCs));
        Check.eq(0, b.orderCount());
        Check.isTrue(b.get(bid) == null, "removed");
    }

    /** Self-fills are allowed and marked (D17: Task 13 counts only taker ≠ maker). */
    static void testSelfFillMarked() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        b.placeAsk(CAROL, d("100"), d("0.01"), T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(CAROL, d("2"), null, ZERO, null, FEE, 50);
        Check.isTrue(r.fills.get(0).self, "self-fill marked");
        Check.eq(CAROL, r.fills.get(0).taker);
        b.placeBid(BOB, d("1"), d("0.01"), T0);
        CsUsdcBridge.TakeResult s = b.sellIntoBids(BOB, d("10"), ZERO, ZERO, null, FEE, 50);
        Check.isTrue(s.fills.get(0).self, "self-fill marked");
    }

    /** maxPrice / minPrice and the band edges stop or skip the matching (§5.9; band of Task 13). */
    static void testLimitsAndBandEdges() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        b.placeAsk(CAROL, d("100"), d("0.01"), T0);
        b.placeAsk(CAROL, d("100"), d("0.02"), T0);
        b.placeAsk(CAROL, d("100"), d("0.03"), T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, d("100"), d("0.02"), ZERO, null, FEE, 50);
        Check.eq("200.000000", s(r.cs));
        CsUsdcBridge.Book c = new CsUsdcBridge.Book();
        c.placeAsk(CAROL, d("100"), d("0.01"), T0);
        c.placeAsk(CAROL, d("100"), d("0.02"), T0);
        c.placeAsk(CAROL, d("100"), d("0.03"), T0);
        CsUsdcBridge.TakeResult t = c.takeAsks(ALICE, d("100"), null, d("0.015"), d("0.025"), FEE, 50);
        Check.eq(1, t.fills.size());
        Check.eq("0.020000", s(t.fills.get(0).price));
        CsUsdcBridge.Book e = new CsUsdcBridge.Book();
        e.placeBid(CAROL, d("1"), d("0.03"), T0);
        e.placeBid(CAROL, d("1"), d("0.02"), T0);
        e.placeBid(CAROL, d("1"), d("0.01"), T0);
        CsUsdcBridge.TakeResult u = e.sellIntoBids(ALICE, d("1000"), ZERO, d("0.015"), d("0.025"), FEE, 50);
        Check.eq(1, u.fills.size());
        Check.eq("0.020000", s(u.fills.get(0).price));
        CsUsdcBridge.TakeResult v = e.sellIntoBids(ALICE, d("1000"), d("0.025"), ZERO, null, FEE, 50);
        Check.eq(1, v.fills.size());
        Check.eq("0.030000", s(v.fills.get(0).price));
    }

    /** Getters: best first; a closed bid is not listed but getOrder shows it. */
    static void testListsBestFirst() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        b.placeAsk(CAROL, d("10"), d("0.02"), T0);
        long cheap = b.placeAsk(BOB, d("10"), d("0.01"), T0);
        Check.eq(cheap, b.list(true, 1).get(0).id);
        Check.eq(2, b.list(true, 100).size());
        long hi = b.placeBid(BOB, d("0.2"), d("0.02"), T0);
        b.placeBid(CAROL, d("0.2"), d("0.01"), T0);
        Check.eq(hi, b.list(false, 5).get(0).id);
        b.sellIntoBids(ALICE, d("10"), d("0.02"), ZERO, null, FEE, 50);
        Check.eq(1, b.list(false, 5).size());
        Check.isTrue(b.get(hi) != null, "closed with CS to collect");
    }
    /** A ledger with n holders Keys.wallet(30, i) of 100 csUSDC each, built directly (keys ascending). */
    static CsUsdcBridge.Ledger ledgerWith(int n) {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int len = CsUsdcBridge.Ledger.BAL;
        byte[] bal = new byte[n * len];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(30, i), 0, bal, i * len, 32);
            CsUsdcBridge.Recs.putLong(bal, i * len + 32, 100_000_000L);
        }
        l.bal = bal;
        l.totalSupply = new BigDecimal("100.000000").multiply(BigDecimal.valueOf(n));
        return l;
    }

    static String h(int i) {
        return Keys.wallet(30, i);
    }

    /**
     * Fix round 1 (critical): entry-less ask makers reserve holder slots; transfers, new sellers and
     * further entry-less makers respect them; the fills settle into the reserved slots, so holders()
     * never passes MAX_HOLDERS.
     */
    static void testHolderBoundAsksAndSells() {
        int max = CsUsdcBridge.MAX_HOLDERS;
        CsUsdcBridge.Ledger led = ledgerWith(max - 2);
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        String m1 = Keys.wallet(31, 0), m2 = Keys.wallet(31, 1), m3 = Keys.wallet(31, 2), x = Keys.wallet(31, 3),
                seller = Keys.wallet(31, 4);
        CsUsdcBridge.Book.admitPayee(led, b, m1, null);
        b.placeAsk(m1, d("10"), d("0.2"), T0);
        CsUsdcBridge.Book.admitPayee(led, b, m1, null);              // its own slot: a second ask is fine
        b.placeAsk(m1, d("10"), d("0.3"), T0);
        CsUsdcBridge.Book.admitPayee(led, b, m2, null);
        b.placeAsk(m2, d("10"), d("0.2"), T0);
        Check.eq(2, b.reservedHolders(led, null, null));
        Check.throwsPrefix("limit", () -> CsUsdcBridge.Book.admitPayee(led, b, m3, null));
        Check.throwsPrefix("limit", () -> led.transfer(h(0), x, d("5"), b));
        led.transfer(h(0), h(1), d("5"), b);                           // between holders: fine
        b.placeAsk(h(3), d("10"), d("0.5"), T0);                       // a holder's ask: no reservation
        Check.throwsPrefix("limit", () -> led.transfer(h(3), x, d("100"), b));  // emptied: its ask then reserves
        b.placeBid(h(2), d("10"), d("0.01"), T0);
        CsUsdcBridge.TakeResult pre = b.previewSell(seller, d("500"), ZERO, ZERO, null, FEE, 50);
        Check.eq("5.000000", s(pre.usdcGross));
        Check.eq("10.000000", s(b.bidEscrow));                         // the preview changed nothing
        Check.eq(0, b.get(5).filledCs.signum());
        Check.throwsPrefix("limit", () -> CsUsdcBridge.Book.admitPayee(led, b, seller,
                pre.usdcGross.subtract(pre.fee)));
        CsUsdcBridge.Book.admitPayee(led, b, h(5), d("0.5"));          // a holder may sell any amount
        // the fills settle into the reserved slots
        CsUsdcBridge.TakeResult r = b.takeAsks(h(0), d("20"), d("0.3"), ZERO, null, FEE, 50);
        Check.eq(3, r.fills.size());
        for (CsUsdcBridge.Fill f : r.fills) {
            led.settle(f.maker, f.usdc);
        }
        led.debit(h(0), r.usdcGross.add(r.fee));
        Check.eq(max, led.holders());
        Check.eq(0, b.reservedHolders(led, null, null));
        Check.throwsPrefix("limit", () -> CsUsdcBridge.Book.admitPayee(led, b, m3, null));
        Check.isTrue(led.holders() <= max, "holders within the bound");
    }

    /** A new seller needs a net of at least 1 csUSDC; nothing sold needs nothing. */
    static void testSellerNewHolderRule() {
        CsUsdcBridge.Ledger led = ledgerWith(3);
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        String seller = Keys.wallet(31, 9);
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Book.admitPayee(led, b, seller, d("0.999999")));
        CsUsdcBridge.Book.admitPayee(led, b, seller, d("1"));
        CsUsdcBridge.Book.admitPayee(led, b, seller, ZERO);
    }

    /** A full side evicts its worst ask (highest price, then newest) for a strictly better one (per-side cap). */
    static void testEvictWorstAskWhenFull() {
        int n = CsUsdcBridge.MAX_SIDE_ORDERS;
        Check.eq(1000, n);
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        for (int i = 0; i < n; i++) {
            BigDecimal p = d("0.01").add(BigDecimal.valueOf(Math.min(i, n - 2), 6));   // the last two share the worst price
            b.placeAsk(Keys.wallet(40, i / 20), d("10"), p, T0);
        }
        String worstOwner = Keys.wallet(40, (n - 1) / 20);
        Check.throwsPrefix("limit", () -> b.placeAsk(DAVE, d("10"), d("0.010998"), T0));     // equal: not better
        Check.throwsPrefix("limit", () -> b.placeAsk(DAVE, d("10"), d("0.5"), T0));
        CsUsdcBridge.CsBook claims = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            claims.credit(Keys.wallet(41, i), d("1"));
        }
        Check.throwsPrefix("limit", () -> b.ask(DAVE, d("10"), d("0.005"), T0, claims));  // no slot for the worst's CS
        Check.eq(n, b.orderCount());
        Check.eq("10000.000000", s(b.asksEscrowCs));
        claims.takeForDelivery(Keys.wallet(41, 0));
        CsUsdcBridge.Book.Placed p = b.ask(DAVE, d("10"), d("0.005"), T0, claims);
        Check.eq((long) n, p.evicted.id);                                // the newest of the two worst
        Check.eq(worstOwner, p.evicted.owner);
        Check.eq("10.000000", s(p.evicted.remaining));
        Check.isTrue(p.evicted.ask && p.evictedClosed == null, "an ask evicted");
        Check.eq(n, b.orderCount());
        Check.eq("10000.000000", s(b.asksEscrowCs));
        Check.isTrue(b.get(n - 1) != null && b.get(n) == null, "tie broken by the newest id");
        Check.eq(p.id, b.list(true, 1).get(0).id);
        // a full ask side never blocks the bid side
        CsUsdcBridge.Book.Placed q = b.bid(BOB, d("1"), d("0.001"), T0, claims);
        Check.isTrue(q.evicted == null && q.evictedClosed == null, "nothing evicted");
        Check.eq(n + 1, b.orderCount());
    }

    /** The worst bid (lowest price, then newest) is evicted: remaining refunded, filled CS kept as a closed bid. */
    static void testEvictWorstBidRefundsAndKeepsFills() {
        int n = CsUsdcBridge.MAX_SIDE_ORDERS;
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        for (int i = 0; i < n; i++) {
            b.placeBid(Keys.wallet(42, i / 20), d("1"), d("0.5").subtract(BigDecimal.valueOf(i, 6)), T0);
        }
        // the worst bid (id 1000, price 0.499001) gets 1 CS: 0.499001 paid, 0.500999 left
        int last = b.bids.length / CsUsdcBridge.Book.BID - 1;
        CsUsdcBridge.Recs.putLong(b.bids, last * CsUsdcBridge.Book.BID + CsUsdcBridge.Book.FILLED, 1_000_000L);
        CsUsdcBridge.Recs.putLong(b.bids, last * CsUsdcBridge.Book.BID + CsUsdcBridge.Book.REM, 500_999L);
        b.bidEscrow = b.bidEscrow.subtract(d("0.499001"));
        b.bidFilledCs = d("1.000000");
        Check.throwsPrefix("limit", () -> b.placeBid(DAVE, d("1"), d("0.499001"), T0));
        CsUsdcBridge.Book.Placed p = b.bid(DAVE, d("1"), d("0.6"), T0, null);
        Check.eq((long) n, p.evicted.id);
        Check.eq("0.500999", s(p.evicted.remaining));                    // refunded by the outer method
        Check.eq("1.000000", s(p.evicted.filledCs));
        CsUsdcBridge.Order closed = b.get(n);
        Check.eq("0.000000", s(closed.remaining));
        Check.eq("1.000000", s(closed.filledCs));
        Check.eq(n, b.orderCount());
        Check.eq(n + 1, b.records());
        Check.eq("1000.000000", s(b.bidEscrow));                         // 1,000 − 0.499001 − 0.500999 + 1
        // a bid without fills is removed when evicted
        CsUsdcBridge.Book.Placed q = b.bid(DAVE, d("1"), d("0.6"), T0, null);
        Check.eq((long) n - 1, q.evicted.id);
        Check.isTrue(b.get(n - 1) == null, "removed");
        // a full bid side never blocks the ask side
        CsUsdcBridge.Book.Placed r = b.ask(CAROL, d("10"), d("5"), T0, null);
        Check.isTrue(r.evicted == null, "nothing evicted");
        Check.eq(n + 1, b.orderCount());
    }

    /** Closed bids are off the open caps; at MAX_BOOK_RECORDS the oldest closed bid with a claim slot is evicted. */
    static void testClosedBidsOffTheCap() {
        int n = CsUsdcBridge.MAX_SIDE_ORDERS;
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        int closedN = CsUsdcBridge.MAX_BOOK_RECORDS - CsUsdcBridge.MAX_ORDERS;
        for (int i = 0; i < closedN; i++) {
            b.placeBid(Keys.wallet(43, i / 20), d("0.1"), d("0.01"), T0);
        }
        b.sellIntoBids(ALICE, d("1000000"), ZERO, ZERO, null, FEE, 1000);
        Check.eq(0, b.orderCount());
        Check.eq(closedN, b.records());
        for (int i = 0; i < n; i++) {
            b.placeAsk(Keys.wallet(44, i / 20), d("10"), d("0.1"), T0);
            b.placeBid(Keys.wallet(46, i / 20), d("0.1"), d("0.01"), T0);
        }
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, b.records());
        Check.eq(CsUsdcBridge.MAX_ORDERS, b.orderCount());
        b.sellIntoBids(ALICE, d("10"), ZERO, ZERO, null, FEE, 50);       // closes one open bid: 999 open bids
        Check.eq(n - 1, b.openBids());
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, b.records());
        CsUsdcBridge.CsBook claims = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            claims.credit(Keys.wallet(45, i), d("1"));
        }
        claims.takeForDelivery(Keys.wallet(45, 0));
        claims.credit(Keys.wallet(43, 1), d("1"));                       // wallet 43/1 has a claim; 43/0 none: full
        BigDecimal filledBefore = b.bidFilledCs;
        CsUsdcBridge.Book.Placed p = b.bid(DAVE, d("0.1"), d("0.01"), T0, claims);
        Check.eq(21L, p.evictedClosed.id);                               // the oldest closed bid whose owner has a slot
        Check.eq(Keys.wallet(43, 1), p.evictedClosed.owner);
        Check.eq("10.000000", s(p.evictedClosed.filledCs));
        Check.eq(filledBefore.subtract(d("10")), b.bidFilledCs);
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, b.records());
        Check.isTrue(p.evicted == null, "no open order evicted");
        Check.eq(1L, b.get(1L).id);                                      // 43/0's closed bids stay
    }

    /**
     * Task 13 ruling e: at the record bound with a full claim table (no free slot, nothing
     * undeliverable) and no closed-bid owner holding a claim entry, both sides refuse new orders
     * (`limit`, the documented freeze until anyone's deliverCs frees a slot); the claim table is
     * scanned once per placement, not once per closed bid.
     */
    static void testBothSidesFreezeAtRecordBoundWithFullClaims() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        int closedN = CsUsdcBridge.MAX_BOOK_RECORDS - CsUsdcBridge.MAX_SIDE_ORDERS;
        for (int i = 0; i < closedN; i++) {
            if (b.openBids() >= CsUsdcBridge.MAX_SIDE_ORDERS) {
                b.sellIntoBids(ALICE, d("10000000"), ZERO, ZERO, null, FEE, 2000);
            }
            b.placeBid(Keys.wallet(47, i / 20), d("0.1"), d("0.01"), T0);
        }
        b.sellIntoBids(ALICE, d("10000000"), ZERO, ZERO, null, FEE, 2000);
        Check.eq(0, b.openBids());
        for (int i = 0; i < CsUsdcBridge.MAX_SIDE_ORDERS; i++) {
            b.placeAsk(Keys.wallet(48, i / 20), d("10"), d("0.1"), T0);
        }
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, b.records());
        CsUsdcBridge.CsBook claims = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            claims.credit(Keys.wallet(49, i), d("1"));
        }
        long t = System.nanoTime();
        Check.throwsPrefix("limit", () -> b.bid(DAVE, d("0.1"), d("0.01"), T0, claims));
        Check.throwsPrefix("limit", () -> b.ask(DAVE, d("10"), d("0.01"), T0, claims));
        System.out.println("    makeRoom at the record bound, full claim table: " + (System.nanoTime() - t) / 1000
                + " us for two refused placements");
        claims.takeForDelivery(Keys.wallet(49, 0));                     // a slot frees: the oldest closed bid goes
        CsUsdcBridge.Book.Placed p = b.bid(DAVE, d("0.1"), d("0.01"), T0, claims);
        Check.eq(1L, p.evictedClosed.id);
    }

    /** Fix round 1 item 3: band edges outside [0, MAX_PRICE] are clamped, not refused. */
    static void testBandClampedToPriceRange() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        b.placeAsk(CAROL, d("100"), d("0.01"), T0);
        b.placeBid(BOB, d("1"), d("0.01"), T0);
        CsUsdcBridge.TakeResult r = b.takeAsks(ALICE, d("1"), null, d("-5"), d("1E+30"), FEE, 50);
        Check.eq(1, r.fills.size());
        CsUsdcBridge.TakeResult t = b.sellIntoBids(ALICE, d("10"), ZERO, d("-0.0000001"), d("99999999999.5"), FEE, 50);
        Check.eq(1, t.fills.size());
        CsUsdcBridge.TakeResult u = b.takeAsks(ALICE, d("1"), null, d("0.0000005"), d("0.0100004"), FEE, 50);
        Check.eq(1, u.fills.size());
    }

    /**
     * Task 15 fix round 3: an evicted ask whose remainder is below 1 CS and whose owner holds no
     * claim is emitted (or dusted) by the outer method, so a full claim table no longer blocks
     * the eviction; a larger remainder still needs a claim slot.
     */
    static void testSmallEvictedAskNeedsNoClaimSlot() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        CsUsdcBridge.CsBook claims = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            claims.credit(Keys.wallet(60, i), d("1"));
        }
        String small = Keys.wallet(21, 0);
        b.placeAsk(small, d("10"), d("0.03"), T0);              // the worst ask, bought down to 0.5 CS
        Check.eq("9.500000", s(b.takeAsks(ALICE, d("0.285"), null, ZERO, null, ZERO, 50).cs));
        for (int i = 1; i < CsUsdcBridge.MAX_SIDE_ORDERS; i++) {
            b.placeAsk(Keys.wallet(22, i), d("10"), d("0.02"), T0 + i);
        }
        CsUsdcBridge.Book.Placed p = b.ask(CAROL, d("10"), d("0.02"), T0 + 5000, claims);
        Check.eq(small, p.evicted.owner);
        Check.eq("0.500000", s(p.evicted.remaining));
        // a worst ask with 2 CS of an owner without a claim still needs a slot
        CsUsdcBridge.Book c = new CsUsdcBridge.Book();
        c.placeAsk(small, d("10"), d("0.03"), T0);
        Check.eq("8.000000", s(c.takeAsks(ALICE, d("0.24"), null, ZERO, null, ZERO, 50).cs));
        for (int i = 1; i < CsUsdcBridge.MAX_SIDE_ORDERS; i++) {
            c.placeAsk(Keys.wallet(22, i), d("10"), d("0.02"), T0 + i);
        }
        Check.throwsPrefix("limit", () -> c.ask(CAROL, d("10"), d("0.02"), T0 + 5000, claims));
    }
}
