import java.math.BigDecimal;

/**
 * Hourly buyback slots, epochs, participation and relayer rewards (§8.4, §5.8 payees, §8.6, D1,
 * plan Decisions 17, 18, 26; Task 15): CsUsdcBridge.Rewards without an executor.
 */
final class RewardsTest {

    static final long HOUR = 3_600_000L;
    static final long DAY = 24 * HOUR;
    static final long EPOCH = 7 * DAY;
    static final long T0 = 472_222L * HOUR;                     // an hour boundary
    static final CsUsdcBridge.Params P = CsUsdcBridge.Params.initial();
    static final String SELLER = Keys.wallet(30, 0);
    static final String CONTRACT = Keys.wallet(31, 0);

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    private static String s(BigDecimal v) {
        return v.toPlainString();
    }

    /** n Active relayers (slots 0..n-1, csReturn node(1000 + i)), active since before T0. */
    static CsUsdcBridge.Registry world(int n) {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < n; i++) {
            RegistryTest.active(reg, i, T0 - DAY);
        }
        return reg;
    }

    /** A started epoch 0 at T0 (the first call in Normal). */
    static CsUsdcBridge.Rewards started(CsUsdcBridge.Registry reg) {
        CsUsdcBridge.Rewards r = new CsUsdcBridge.Rewards();
        Check.isTrue(r.roll(T0, reg), "the first call starts epoch 0");
        Check.eq(T0, r.epochStart);
        Check.eq(0L, r.epochIndex);
        return r;
    }

    /** Every active slot did everything expected of it this epoch (100 %). */
    static void fullParticipation(CsUsdcBridge.Rewards r, long mask) {
        r.expectHour(mask);
        for (long m = mask; m != 0L; m &= m - 1) {
            r.countDone(Long.numberOfTrailingZeros(m));
        }
    }

    static BigDecimal claim(CsUsdcBridge.CsBook cs, String w) {
        return cs.claimableOf(w);
    }

    static String ret(int i) {
        return RegistryTest.node(1000 + i);
    }

    static CsUsdcBridge.Band band(long day) {
        CsUsdcBridge.Band b = new CsUsdcBridge.Band();
        b.roll(day, P, d("0.02"));
        return b;
    }

    /** Runs closeEpoch to the end with the allocation bound; returns the number of calls. */
    static int closeAll(CsUsdcBridge.Rewards r, CsUsdcBridge.CsBook cs) {
        int calls = 0;
        do {
            calls++;
            Check.isTrue(r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs) <= CsUsdcBridge.Rewards.MAX_ALLOCATIONS,
                    "at most 100 allocations per call");
        } while (r.closePending() && calls < 1000);
        return calls;
    }

    // ---- epochs and slots ----------------------------------------------------------------------

    /** §8.4 step 2: epochFund = the whole buybackFund at the roll, slice = floor6(fund / 168). */
    static void testEpochRollSetsSlice() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        Check.eq("0.000000", s(r.sliceBudget));
        r.addFee(d("0.361988"));
        Check.isTrue(!r.roll(T0 + EPOCH - 1, reg), "the epoch has not ended");
        Check.eq("0.000000", s(r.sliceBudget));                 // fees wait for the next epoch
        Check.isTrue(r.roll(T0 + EPOCH, reg), "rolled");
        Check.eq(1L, r.epochIndex);
        Check.eq(T0 + EPOCH, r.epochStart);
        Check.eq("0.361988", s(r.epochFund));
        Check.eq("0.002154", s(r.sliceBudget));
        // whole epochs: three epochs later in one step
        Check.isTrue(r.roll(T0 + 4 * EPOCH + 5 * HOUR, reg), "rolled");
        Check.eq(4L, r.epochIndex);
        Check.eq(T0 + 4 * EPOCH, r.epochStart);
    }

    /** Plan review focus 3: two calls at the same now run one slot. */
    static void testSameTimeSlotRunsOnce() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        r.addFee(d("16.8"));
        r.roll(T0 + EPOCH, reg);
        Check.eq("0.100000", s(r.sliceBudget));
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        book.placeAsk(SELLER, d("1000"), d("0.02"), T0);
        long now = T0 + EPOCH + 10 * 60_000L;
        CsUsdcBridge.Band band = band(now / DAY);
        Check.isTrue(r.slotDue(now), "a new hour slot");
        CsUsdcBridge.TakeResult x = r.runSlot(now, false, book, band, P, CONTRACT);
        Check.isTrue(x != null, "the slot ran");
        Check.eq("5.000000", s(x.cs));                          // 0.1 / 0.02, no fee
        Check.eq("0.100000", s(x.usdcGross));
        Check.eq("0.000000", s(x.fee));
        Check.eq("5.000000", s(r.csBought));
        Check.eq("16.700000", s(r.buybackFund));
        Check.eq((T0 + EPOCH) / HOUR, r.lastSlot);
        Check.isTrue(!r.slotDue(now), "consumed");
        Check.isTrue(r.runSlot(now, false, book, band, P, CONTRACT) == null, "the same now: no second slot");
        Check.isTrue(r.runSlot(now + 30 * 60_000L, false, book, band, P, CONTRACT) == null, "the same hour");
        Check.eq("5.000000", s(r.csBought));
        Check.eq("995.000000", s(book.asksEscrowCs));
    }

    /** §8.4 step 3: skipped slots are not caught up; a paused slot is consumed and buys nothing. */
    static void testSkippedSlotsNotCaughtUp() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        r.addFee(d("16.8"));
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        book.placeAsk(SELLER, d("1000"), d("0.02"), T0);
        long now = T0 + EPOCH + 5 * HOUR;                       // slots 0-4 of the epoch had no call
        CsUsdcBridge.Band band = band(now / DAY);
        CsUsdcBridge.TakeResult x = r.runSlot(now, false, book, band, P, CONTRACT);
        Check.eq("0.100000", s(x.usdcGross));                   // one slice, not six
        Check.eq("16.700000", s(r.buybackFund));
        // paused: the slot is consumed, nothing bought
        x = r.runSlot(now + HOUR, true, book, band, P, CONTRACT);
        Check.isTrue(x != null && x.fills.isEmpty(), "consumed without buying");
        Check.eq((now + HOUR) / HOUR, r.lastSlot);
        Check.eq("16.700000", s(r.buybackFund));
        // no reference price (band not opened): nothing bought, no throw
        x = r.runSlot(now + 2 * HOUR, false, book, new CsUsdcBridge.Band(), P, CONTRACT);
        Check.isTrue(x != null && x.fills.isEmpty(), "no reference: nothing bought");
        // empty book: nothing bought, no throw
        x = r.runSlot(now + 3 * HOUR, false, new CsUsdcBridge.Book(), band, P, CONTRACT);
        Check.isTrue(x != null && x.fills.isEmpty(), "empty book: nothing bought");
        Check.eq("16.700000", s(r.buybackFund));
    }

    /** Plan review focus 3: a time before the last slot runs nothing and never throws. */
    static void testTimeGoingBackIsIgnored() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        r.addFee(d("16.8"));
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        book.placeAsk(SELLER, d("1000"), d("0.02"), T0);
        long now = T0 + EPOCH + 3 * HOUR;
        CsUsdcBridge.Band band = band(now / DAY);
        Check.isTrue(r.runSlot(now, false, book, band, P, CONTRACT) != null, "ran");
        Check.isTrue(!r.slotDue(now - HOUR), "an hour back: no slot");
        Check.isTrue(r.runSlot(now - HOUR, false, book, band, P, CONTRACT) == null, "no slot, no throw");
        Check.isTrue(!r.roll(now - EPOCH, reg), "an epoch back: no roll");
        Check.eq(1L, r.epochIndex);
        Check.eq(now / HOUR, r.lastSlot);
    }

    /** The slot buys at most 25 fills, within the band, from the lowest ask, oldest first. */
    static void testSlotAtMost25FillsInsideBand() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        r.addFee(d("1680"));                                    // slice 10
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        long below = book.placeAsk(SELLER, d("100"), d("0.018"), T0);   // below the band [0.019, 0.024]
        for (int i = 0; i < 30; i++) {
            book.placeAsk(Keys.wallet(32, i), d("10"), d("0.02"), T0 + i);
        }
        long now = T0 + EPOCH + 1;
        CsUsdcBridge.TakeResult x = r.runSlot(now, false, book, band(now / DAY), P, CONTRACT);
        Check.eq(CsUsdcBridge.Rewards.MAX_SLOT_FILLS, x.fills.size());
        Check.eq("250.000000", s(x.cs));
        Check.eq("5.000000", s(x.usdcGross));
        Check.eq(Keys.wallet(32, 0), x.fills.get(0).maker);     // oldest first
        Check.isTrue(book.get(below) != null, "the parked ask below the band is untouched");
        Check.eq("1675.000000", s(r.buybackFund));
    }

    // ---- close ---------------------------------------------------------------------------------

    /** §8.4 steps 5 and 7: 18 CS to 3 eligible relayers, 6 each; 20 % to csReturn, payees pro rata 3:1. */
    static void testCloseSplitsEquallyAmongEligible() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("18.000000");
        String p1 = Keys.wallet(40, 1), p2 = Keys.wallet(40, 2);
        byte[] list = CsUsdcBridge.Rewards.parsePayees(p1 + ":3," + p2 + ":1");
        r.acceptPayees(0L, 0L, list);
        Check.isTrue(r.roll(T0 + EPOCH, reg), "rolled");
        Check.isTrue(r.closePending(), "a close is due");
        Check.eq("18.000000", s(r.csHeld()));
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.eq(1, closeAll(r, cs));
        Check.eq("1.200000", s(claim(cs, ret(0))));
        Check.eq("3.600000", s(claim(cs, p1)));
        Check.eq("1.200000", s(claim(cs, p2)));
        Check.eq("6.000000", s(claim(cs, ret(1))));             // no payees attested: all to csReturn
        Check.eq("6.000000", s(claim(cs, ret(2))));
        Check.eq("0.000000", s(r.csHeld()));
        Check.isTrue(!r.closePending(), "done");
    }

    /** §5.8: without an accepted payee list the whole share goes to csReturn; rounding stays in the next pot. */
    static void testNoPayeesAllToCsReturn() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("10.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        closeAll(r, cs);
        for (int i = 0; i < 3; i++) {
            Check.eq("3.333333", s(claim(cs, ret(i))));
        }
        Check.eq("0.000001", s(r.carry));                       // the rounding remainder, never lost
        Check.eq("0.000001", s(r.csHeld()));
        // a list accepted for another epoch is not used
        r.csBought = d("3.000000");
        r.acceptPayees(1L, 0L, CsUsdcBridge.Rewards.parsePayees(Keys.wallet(40, 9) + ":5"));
        fullParticipation(r, reg.activeMask());
        r.roll(T0 + 2 * EPOCH, reg);
        closeAll(r, cs);
        Check.eq("4.333333", s(claim(cs, ret(1))));
        Check.eq("0.000000", s(claim(cs, Keys.wallet(40, 9))));
    }

    /** §8.4 step 5: below 80 % participation, or not Active the whole epoch, no share. */
    static void testBelow80PercentNotEligible() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Rewards r = started(reg);
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask());
        }
        for (int h = 0; h < 10; h++) {
            r.countDone(0);
            r.countDone(3);
        }
        for (int h = 0; h < 8; h++) {
            r.countDone(1);                                     // 80 %: eligible
        }
        for (int h = 0; h < 7; h++) {
            r.countDone(2);                                     // 70 %: not eligible
        }
        Check.eq(8L, r.participation(1)[0]);
        Check.eq(10L, r.participation(1)[1]);
        reg.byId(3).activeSince = T0 + DAY;                     // back to Active during the epoch
        r.csBought = d("12.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        closeAll(r, cs);
        Check.eq("6.000000", s(claim(cs, ret(0))));
        Check.eq("6.000000", s(claim(cs, ret(1))));
        Check.eq("0.000000", s(claim(cs, ret(2))));
        Check.eq("0.000000", s(claim(cs, ret(3))));
        // no eligible relayer: the pot carries over (Decision 18)
        r.csBought = d("5.000000");
        r.roll(T0 + 2 * EPOCH, reg);                            // nobody did anything: 0 of 0 = eligible...
        Check.isTrue(r.closePending(), "every Active relayer had nothing expected: eligible");
        CsUsdcBridge.Registry none = world(0);
        CsUsdcBridge.Rewards q = started(none);
        q.csBought = d("5.000000");
        q.roll(T0 + EPOCH, none);
        Check.isTrue(!q.closePending(), "no eligible relayer: nothing to close");
        Check.eq("5.000000", s(q.carry));
    }

    /** Decision 26 / §5.11: ≤ 100 allocations per closeEpoch call, totals equal. */
    static void testResumable100PerCall() {
        int n = CsUsdcBridge.MAX_RELAYERS;
        int m = CsUsdcBridge.Rewards.MAX_PAYEES;
        CsUsdcBridge.Registry reg = world(n);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        for (int i = 0; i < n; i++) {
            StringBuilder sb = new StringBuilder();
            for (int j = 0; j < m; j++) {
                sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(50, j)).append(':').append(1000 - j);
            }
            r.acceptPayees(reg.bySlot(i).id, 0L, CsUsdcBridge.Rewards.parsePayees(sb.toString()));
        }
        r.csBought = d("6400.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        int calls = closeAll(r, cs);
        int allocations = n * (1 + m);
        int perCall = CsUsdcBridge.Rewards.MAX_ALLOCATIONS / (1 + m);     // a relayer is allocated in one piece
        Check.eq((n + perCall - 1) / perCall, calls);
        Check.isTrue(allocations > 0, "allocations");
        Check.isTrue(calls > 1, "several calls");
        BigDecimal sum = cs.sumClaimable();
        Check.eq("6400.000000", s(sum.add(r.csHeld())));
        Check.eq("0.000000", s(r.csHeld()));
        Check.eq(n + m, cs.claimableCount());                   // 64 csReturns and the m payees shared by all
    }

    /**
     * Fix round 2: unpaid shares are never merged nor redistributed: they stay pending per relayer
     * (a later share of the same relayer is added to its entry) and later closes pay them.
     */
    static void testUnpaidSharesStayPending() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("9.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.eq(1, r.close(1, cs));                            // one credit: relayer 0 gets 3
        Check.isTrue(r.more, "the budget ran out");
        Check.eq("3.000000", s(claim(cs, ret(0))));
        Check.isTrue(r.closePending(), "two relayers left");
        // epoch 1: relayer 2 does nothing (0 %), the others everything; 3 CS bought
        r.expectHour(reg.activeMask());
        r.countDone(0);
        r.countDone(1);
        r.csBought = d("3.000000");
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq("4.500000", s(r.pendingOf(1L)));               // 3 of epoch 0 + 1.5 of epoch 1
        Check.eq("3.000000", s(r.pendingOf(2L)));               // its epoch-0 share stays its own
        Check.eq("1.500000", s(r.pendingOf(0L)));
        Check.eq("9.000000", s(r.csHeld()));
        closeAll(r, cs);
        Check.eq("4.500000", s(claim(cs, ret(0))));
        Check.eq("4.500000", s(claim(cs, ret(1))));
        Check.eq("3.000000", s(claim(cs, ret(2))));
        Check.eq("0.000000", s(r.csHeld()));
    }

    /** Ruling b, fix round 1: a part no claim slot takes is owed to its wallet, never redistributed. */
    static void testFullClaimTableKeepsPot() {
        CsUsdcBridge.Registry reg = world(2);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("4.000000");
        String payee = Keys.wallet(41, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        fill(cs);
        closeAll(r, cs);                                        // never throws
        Check.isTrue(!r.closePending(), "the close ends");
        Check.eq("4.000000", s(r.csHeld()));                   // 0.4 + 1.6 + 2 owed
        Check.eq("0.000000", s(r.carry));                       // nothing redistributed
        Check.eq(3, r.owedCount());
        Check.eq("1.600000", s(r.owedOf(payee)));
        cs.takeForDelivery(Keys.wallet(60, 0));
        cs.takeForDelivery(Keys.wallet(60, 1));
        Check.eq(2, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));      // 2 credited (failed retries cost nothing)
        Check.eq(1, r.owedCount());
        Check.eq("4.000000", s(claim(cs, ret(0)).add(claim(cs, ret(1))).add(claim(cs, payee)).add(r.csHeld())));
        cs.takeForDelivery(Keys.wallet(60, 2));
        r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs);
        Check.eq(0, r.owedCount());
        Check.eq("0.400000", s(claim(cs, ret(0))));
        Check.eq("1.600000", s(claim(cs, payee)));
        Check.eq("2.000000", s(claim(cs, ret(1))));
        Check.eq("0.000000", s(r.csHeld()));
    }

    /** MAX_CLAIMABLE claims of 1 CS (none displaceable). */
    static void fill(CsUsdcBridge.CsBook cs) {
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
    }

    /**
     * Fix round 2: a pending share that does not fit the claim and owed tables is skipped and kept;
     * the close goes on with the others (no head-of-line blocking). A new payee list of that relayer
     * is accepted meanwhile; its pending share keeps the list it was computed with.
     */
    static void testCloseSkipsWhatDoesNotFit() {
        int m = CsUsdcBridge.Rewards.MAX_PAYEES;
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        int[] tags = {60, 71, 60};                              // relayers 0 and 2: payees holding claims
        for (int i = 0; i < 3; i++) {
            StringBuilder sb = new StringBuilder();
            for (int j = 0; j < m; j++) {
                sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(tags[i], i * 100 + j)).append(':')
                        .append(100 - j);
            }
            r.acceptPayees(i, 0L, CsUsdcBridge.Rewards.parsePayees(sb.toString()));
        }
        seedOwed(r, 82, CsUsdcBridge.Rewards.MAX_OWED - m);     // room for m new owed wallets, not m + 1
        r.csBought = d("30.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        cs.credit(ret(0), d("1"));
        cs.credit(ret(2), d("1"));
        for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
        Check.eq(2 * (m + 1), r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));
        Check.isTrue(!r.more, "not stopped by the budget");
        Check.eq("0.000000", s(r.pendingOf(0L)));
        Check.eq("10.000000", s(r.pendingOf(1L)));              // skipped, kept
        Check.eq("0.000000", s(r.pendingOf(2L)));               // paid after the skip
        near(d("3"), claim(cs, ret(2)));                        // 1 + 20 % of 10 (+ the payees' rounding)
        // a new list of relayer 1 for epoch 1 is accepted; its pending share keeps the epoch-0 list
        r.acceptPayees(1L, 1L, CsUsdcBridge.Rewards.parsePayees(Keys.wallet(72, 0) + ":1"));
        fullParticipation(r, reg.activeMask());
        r.csBought = d("3.000000");
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq("11.000000", s(r.pendingOf(1L)));
        Check.eq(0L, CsUsdcBridge.Recs.getLong(r.pending.get(1L), 48));   // still the epoch-0 list
        Check.eq(m, (r.pending.get(1L).length - CsUsdcBridge.Rewards.PE) / CsUsdcBridge.Rewards.PAYEE);
        for (int i = 0; i < 400; i++) {
            cs.takeForDelivery(Keys.wallet(60, i + 300));
        }
        closeAll(r, cs);
        Check.isTrue(!r.closePending(), "everything paid");
        near(d("2.2"), claim(cs, ret(1)));                      // 20 % of 11 (+ the payees' rounding)
        Check.isTrue(claim(cs, Keys.wallet(71, 100)).signum() > 0, "an epoch-0 payee of relayer 1 paid");
        Check.eq("0.000000", s(claim(cs, Keys.wallet(72, 0)))); // the epoch-1 list was for no share
        Check.eq("0.000000", s(r.csHeld()));
    }

    /** v within [want, want + 0.00001) (the payees' rounding goes to csReturn). */
    static void near(BigDecimal want, BigDecimal v) {
        Check.isTrue(v.compareTo(want) >= 0 && v.compareTo(want.add(d("0.00001"))) < 0, v + " not near " + want);
    }

    /** n owed entries for wallets (tag, 0..n-1), 1 CS each, without claims. */
    static void seedOwed(CsUsdcBridge.Rewards r, int tag, int n) {
        int len = CsUsdcBridge.Rewards.OWED;
        r.owed = new byte[n * len];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(tag, i), 0, r.owed, i * len, 32);
            CsUsdcBridge.Recs.putLong(r.owed, i * len + 32, 1_000_000L);
        }
    }

    /**
     * Fix round 3: no amount below 0.001 CS is paid nor owed: a small csReturn part joins the first
     * payee's, a small payee part the csReturn's; a whole share below 0.001 waits for more.
     */
    static void testSubMinimumMerged() {
        CsUsdcBridge.Registry reg = world(1);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        String payee = Keys.wallet(41, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        r.csBought = d("0.001500");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.eq(1, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));
        Check.eq("0.001500", s(claim(cs, payee)));              // 0.0012 + csReturn's 0.0003
        Check.eq(0, r.owedCount());
        // a whole share below 0.001 waits in its pending entry and grows with later shares
        fullParticipation(r, reg.activeMask());
        r.csBought = d("0.000600");
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq(0, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));
        Check.eq("0.000600", s(r.pendingOf(0L)));
        fullParticipation(r, reg.activeMask());
        r.csBought = d("0.000600");
        r.roll(T0 + 3 * EPOCH, reg);
        Check.eq(1, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));     // 0.0012: its epoch-1 list
        Check.eq("0.000000", s(r.csHeld()));
    }

    /**
     * Fix round 3, the reproduced case: owed and claim tables full, list {A:1000, B:1}, share 1 CS:
     * B's part (below 0.001) joins csReturn's, so the share is paid (it stayed pending for ever).
     */
    static void testSmallPayeePartNeedsNoOwedEntry() {
        CsUsdcBridge.Registry reg = world(1);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        String a = Keys.wallet(43, 0), b = Keys.wallet(43, 1);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(a + ":1000," + b + ":1"));
        seedOwed(r, 84, CsUsdcBridge.Rewards.MAX_OWED);
        r.csBought = d("1.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        cs.credit(ret(0), d("1"));
        cs.credit(a, d("1"));
        for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
        Check.eq(2, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));
        Check.isTrue(!r.closePending(), "paid");
        Check.eq("1.799200", s(claim(cs, a)));                  // 1 + 0.8 × 1000/1001
        Check.eq("1.200800", s(claim(cs, ret(0))));             // 1 + 0.2 + rounding + B's 0.000799
        Check.eq("0", claim(cs, b).stripTrailingZeros().toPlainString());
    }

    /** Fix round 3: a wallet credited while it has an owed entry gets the owed amount too. */
    static void testOwedMergedIntoCredit() {
        CsUsdcBridge.Registry reg = world(1);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        seedOwed(r, 85, 1);
        String w = Keys.wallet(85, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(w + ":1"));
        r.csBought = d("5.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        cs.credit(w, d("2"));                                   // w has a claim: the retry pays it anyway
        r.owed = r.owed.clone();
        Check.eq(1, r.owedCount());
        Check.eq(3, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));     // 1 retry + 2 wallets
        Check.eq("7.000000", s(claim(cs, w)));                  // 2 + owed 1 + 4
        // full claim table: w's part joins its owed entry (no second entry), paid in one credit later
        CsUsdcBridge.Rewards q = started(reg);
        fullParticipation(q, reg.activeMask());
        seedOwed(q, 85, 1);
        q.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(w + ":1"));
        q.csBought = d("5.000000");
        q.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs2 = new CsUsdcBridge.CsBook();
        cs2.credit(ret(0), d("1"));
        for (int i = 0; cs2.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs2.credit(Keys.wallet(60, i), d("1"));
        }
        Check.eq(2, q.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs2));
        Check.eq(1, q.owedCount());
        Check.eq("5.000000", s(q.owedOf(w)));                   // owed 1 + 4
        cs2.takeForDelivery(Keys.wallet(60, 0));
        Check.eq(1, q.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs2));
        Check.eq("5.000000", s(claim(cs2, w)));
        Check.eq(0, q.owedCount());
    }

    /**
     * Fix round 3: pending entries are kept per slot, so every eligible relayer always has room;
     * when a slot is reused the previous holder's entry is paid at once or moved to departed
     * (at most MAX_DEPARTED: beyond, releaseSlot refuses until a close pays one); a departed share
     * below 0.001 goes to the CS dust.
     */
    static void testSlotReuseKeepsPendingShares() {
        int n = CsUsdcBridge.MAX_RELAYERS;
        CsUsdcBridge.Registry reg = world(n);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("64.000000");
        r.roll(T0 + EPOCH, reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("128.000000");
        r.roll(T0 + 2 * EPOCH, reg);                            // no close in between: no crowd-out
        for (int i = 0; i < n; i++) {
            Check.eq("3.000000", s(r.pendingOf(reg.bySlot(i).id)));
        }
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.isTrue(r.releaseSlot(0, cs), "paid at once");
        Check.eq("3.000000", s(claim(cs, ret(0))));
        for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
        seedOwed(r, 86, CsUsdcBridge.Rewards.MAX_OWED);
        for (int s = 1; s <= CsUsdcBridge.Rewards.MAX_DEPARTED; s++) {
            Check.isTrue(r.releaseSlot(s, cs), "moved to departed");
        }
        Check.eq(CsUsdcBridge.Rewards.MAX_DEPARTED, r.departed.size());
        Check.isTrue(!r.releaseSlot(CsUsdcBridge.Rewards.MAX_DEPARTED + 1, cs), "departed full: refused");
        Check.eq("3.000000", s(r.pendingOf(reg.bySlot(1).id)));   // still owed to relayer 1
        for (int i = 0; i < 300; i++) {
            cs.takeForDelivery(Keys.wallet(60, i));
        }
        closeAll(r, cs);
        Check.eq(0, r.departed.size());
        Check.eq("3.000000", s(claim(cs, ret(1))));
        Check.isTrue(r.releaseSlot(CsUsdcBridge.Rewards.MAX_DEPARTED + 1, cs), "room again");
        // a departed share below 0.001: to the CS dust
        CsUsdcBridge.Registry one = world(2);
        CsUsdcBridge.Rewards q = started(one);
        fullParticipation(q, one.activeMask());
        q.csBought = d("0.001000");
        q.roll(T0 + EPOCH, one);
        CsUsdcBridge.CsBook cs3 = new CsUsdcBridge.CsBook();
        Check.isTrue(q.releaseSlot(0, cs3), "released");
        Check.eq("0.000500", s(cs3.dust));
        Check.eq("0.000500", s(q.csHeld()));
    }

    /** Fix round 2: CsBook.credit with an exclusion set never displaces an excluded wallet's claim. */
    static void testCreditExclusionSet() {
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        int n = (int) CsUsdcBridge.MAX_CLAIMABLE;
        byte[] ex = new byte[(n - 1) * 32];
        for (int i = 0; i < n; i++) {
            cs.credit(Keys.wallet(61, i), d("0.0005"));
            if (i < n - 1) {
                System.arraycopy(Keys.key(61, i), 0, ex, i * 32, 32);
            }
        }
        cs.credit(Keys.wallet(62, 0), d("1"), ex);              // only wallet n-1 may be displaced
        Check.eq("0", cs.claimableOf(Keys.wallet(61, n - 1)).stripTrailingZeros().toPlainString());
        Check.eq("0.0005", cs.claimableOf(Keys.wallet(61, 0)).toPlainString());
        byte[] all = new byte[n * 32];
        for (int i = 0; i < n - 1; i++) {
            System.arraycopy(Keys.key(61, i), 0, all, i * 32, 32);
        }
        System.arraycopy(Keys.key(62, 0), 0, all, (n - 1) * 32, 32);
        byte[] sorted = all.clone();
        java.util.List<byte[]> ks = new java.util.ArrayList<>();
        for (int i = 0; i < n; i++) {
            ks.add(java.util.Arrays.copyOfRange(all, i * 32, i * 32 + 32));
        }
        ks.sort((x, y) -> CsUsdcBridge.Attest.compareKeys(x, 0, y, 0));
        for (int i = 0; i < n; i++) {
            System.arraycopy(ks.get(i), 0, sorted, i * 32, 32);
        }
        Check.throwsPrefix("limit", () -> cs.credit(Keys.wallet(62, 1), d("1"), sorted));
    }

    /**
     * Fix round 2 (N1): closeEpoch at maximum state: claims full (half below 0.001, displaceable),
     * 256 owed wallets, 64 pending shares of MAX_PAYEES payees each with fresh wallets. JIT-warm
     * < 300 ms per close(100) (unit runner); the -Xint figure is in the task report.
     */
    static void testCloseTimingAtMaxState() {
        long best = Long.MAX_VALUE;
        int rounds = Boolean.getBoolean("rewards.timing.once") ? 1 : 6;
        for (int round = 0; round < rounds; round++) {
            int m = CsUsdcBridge.Rewards.MAX_PAYEES;
            CsUsdcBridge.Registry reg = world(CsUsdcBridge.MAX_RELAYERS);
            CsUsdcBridge.Rewards r = started(reg);
            fullParticipation(r, reg.activeMask());
            for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
                StringBuilder sb = new StringBuilder();
                for (int j = 0; j < m; j++) {
                    sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(90, i * 100 + j)).append(':')
                            .append(100 - j);
                }
                r.acceptPayees(reg.bySlot(i).id, 0L, CsUsdcBridge.Rewards.parsePayees(sb.toString()));
            }
            seedOwed(r, 83, CsUsdcBridge.Rewards.MAX_OWED);
            r.csBought = d("6400.000000");
            r.roll(T0 + EPOCH, reg);
            CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
            for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
                cs.credit(Keys.wallet(60, i), i % 2 == 0 ? d("0.0005") : d("1"));
            }
            long t = System.nanoTime();
            int used = r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs);
            long ms = (System.nanoTime() - t) / 1_000_000L;
            best = Math.min(best, ms);
            Check.isTrue(used > 0 && used <= CsUsdcBridge.Rewards.MAX_ALLOCATIONS, "used " + used);
        }
        System.out.println("    close(100) at max state: " + best + " ms (best of " + rounds + ")");
        Check.isTrue(best < 300, "close(100) took " + best + " ms");
    }

    /**
     * Fix round 1b: the owed table never exceeds MAX_OWED, whatever mix of wallets with owed entries,
     * claims and free claim slots the closes meet; nothing is lost (deterministic pseudo-random run).
     */
    static void testOwedNeverExceedsBound() {
        int n = CsUsdcBridge.MAX_RELAYERS;
        int m = CsUsdcBridge.Rewards.MAX_PAYEES;
        CsUsdcBridge.Registry reg = world(n);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        long seed = 12345L;
        for (int i = 0; i < n; i++) {
            StringBuilder sb = new StringBuilder();
            java.util.TreeSet<Integer> pick = new java.util.TreeSet<>();
            while (pick.size() < m) {
                seed = seed * 6364136223846793005L + 1442695040888963407L;
                pick.add((int) ((seed >>> 33) % 600));          // payees shared between relayers
            }
            for (int j : pick) {
                sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(80, j)).append(":5");
            }
            r.acceptPayees(i, 0L, CsUsdcBridge.Rewards.parsePayees(sb.toString()));
        }
        seedOwed(r, 80, 250);                                  // owed entries of payee wallets, no claims
        BigDecimal seeded = r.csHeld();
        r.csBought = d("640.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE - 20; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));               // 20 free claim slots
        }
        BigDecimal before = cs.sumClaimable().add(r.csHeld());
        int delivered = 0;
        for (int call = 0; call < 500 && (r.closePending() || r.owedCount() > 0); call++) {
            r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs);
            Check.isTrue(r.owedCount() <= CsUsdcBridge.Rewards.MAX_OWED, "owed " + r.owedCount());
            BigDecimal out = d(String.valueOf(delivered));
            Check.eq(s(before), s(cs.sumClaimable().add(r.csHeld()).add(out)));
            for (int k = 0; k < 3 && delivered < CsUsdcBridge.MAX_CLAIMABLE - 20; k++) {
                cs.takeForDelivery(Keys.wallet(60, delivered++));   // a few claims delivered per call
            }
        }
        Check.isTrue(!r.closePending(), "the close ends");
        Check.eq(0, r.owedCount());
        Check.isTrue(seeded.signum() > 0, "seeded");
    }

    /**
     * Fix round 1b: failed owed retries cost no budget, so a full owed table of wallets that cannot
     * be paid (claim table full) never starves the close: a relayer whose wallets all hold claims is
     * still allocated.
     */
    static void testFailedRetriesDoNotStarveClose() {
        CsUsdcBridge.Registry reg = world(1);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        String payee = Keys.wallet(60, 5);                      // holds a claim
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        seedOwed(r, 81, CsUsdcBridge.Rewards.MAX_OWED);         // 256 wallets that cannot get a claim
        r.csBought = d("10.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        cs.credit(ret(0), d("1"));                              // csReturn holds a claim
        for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
        Check.eq(2, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));    // no retry charged, 2 parts paid
        Check.isTrue(!r.closePending(), "the close made progress and ended");
        Check.eq("3.000000", s(claim(cs, ret(0))));             // 1 + 2 (20 %)
        Check.eq("9.000000", s(claim(cs, payee)));              // 1 + 8
        Check.eq(CsUsdcBridge.Rewards.MAX_OWED, r.owedCount());
    }

    /**
     * Fix round 1c: a claim table full of claims below 0.001 CS (displaceable by CsBook.credit) does
     * not stall the close nor the owed retries: each new entry displaces one of them to the dust.
     */
    static void testDustClaimsDoNotStallClose() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        String payee = Keys.wallet(41, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        seedOwed(r, 82, 5);                                     // 5 owed wallets without claims
        r.csBought = d("9.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("0.0005"));         // undeliverable, displaceable
        }
        BigDecimal before = cs.sumClaimable().add(cs.dust).add(r.csHeld());
        Check.eq(5 + 4, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs));   // 5 retries + 4 wallets paid
        Check.isTrue(!r.closePending(), "the close made progress and ended");
        Check.eq(0, r.owedCount());
        Check.eq("0.600000", s(claim(cs, ret(0))));
        Check.eq("2.400000", s(claim(cs, payee)));
        Check.eq("3.000000", s(claim(cs, ret(1))));
        Check.eq("3.000000", s(claim(cs, ret(2))));
        Check.eq("1.000000", s(claim(cs, Keys.wallet(82, 4))));
        Check.eq((int) CsUsdcBridge.MAX_CLAIMABLE, cs.claimableCount());
        Check.eq(s(before), s(cs.sumClaimable().add(cs.dust).add(r.csHeld())));   // I4: displaced to dust
    }

    /** Fix round 1: a close opened with ownerShare 0.2 keeps it when Params change mid-close. */
    static void testOwnerShareSnapshot() {
        CsUsdcBridge.Registry reg = world(2);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        String payee = Keys.wallet(41, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        r.acceptPayees(1L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        r.csBought = d("10.000000");
        r.roll(T0 + EPOCH, reg, p);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.eq(2, r.close(2, cs));                            // relayer 0: 1 + 4
        p.ownerShare = d("0.50");                               // a governance change mid-close
        closeAll(r, cs);
        Check.eq("1.000000", s(claim(cs, ret(0))));
        Check.eq("1.000000", s(claim(cs, ret(1))));             // still 20 %
        Check.eq("8.000000", s(claim(cs, payee)));
        Check.eq("0.000000", s(r.csHeld()));
    }

    // ---- participation -------------------------------------------------------------------------

    /** §8.6, Decision 17: below 50 % over the current and the previous epoch → Inactive (participation). */
    static void testInactivityBelow50Over14Days() {
        CsUsdcBridge.Registry reg = world(5);
        CsUsdcBridge.Rewards r = started(reg);
        // epoch 0: relayer 2 does 4 of 10, the others all
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask());
            for (int s = 0; s < 5; s++) {
                if (s != 2 || h < 4) {
                    r.countDone(s);
                }
            }
        }
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.Relayer x = reg.byId(2);
        Check.eq(CsUsdcBridge.IR_PARTICIPATION, x.inactiveReasons);
        Check.eq(1L << 2, r.touched);
        Check.eq(0, reg.byId(0).inactiveReasons);
        Check.isTrue(StatusTest.update(reg, x, T0 + EPOCH), "status changed");
        Check.eq(CsUsdcBridge.RS_INACTIVE, x.status);
        Check.eq(1L << 2, reg.participationOnlyMask());
        // epoch 1: relayer 1 does 2 of 10 (over 14 days 12 of 20 = 60 %: still Active); relayer 2,
        // Inactive, has its digests expected and submits none
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask() | reg.participationOnlyMask());
            r.countDone(0);
            r.countDone(3);
            r.countDone(4);
            if (h < 2) {
                r.countDone(1);
            }
        }
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq(0, reg.byId(1).inactiveReasons);
        Check.eq(CsUsdcBridge.IR_PARTICIPATION, x.inactiveReasons);     // 4 of 20
        // epoch 2: still nothing from relayer 2: no self-clearing (fix round 1)
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask() | reg.participationOnlyMask());
        }
        r.roll(T0 + 3 * EPOCH, reg);
        Check.eq(CsUsdcBridge.IR_PARTICIPATION, x.inactiveReasons);
        // epoch 3: relayer 2 submits its digests again: measured recovery clears the flag at the
        // next roll (10 of 20 over the two epochs = 50 %, not below)
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask() | reg.participationOnlyMask());
            r.countDone(2);
        }
        r.roll(T0 + 4 * EPOCH, reg);
        Check.eq(0, x.inactiveReasons);
        Check.isTrue(StatusTest.update(reg, x, T0 + 4 * EPOCH), "back to Active");
        Check.eq(CsUsdcBridge.RS_ACTIVE, x.status);
        Check.eq(T0 + 4 * EPOCH, x.activeSince);
        // and it gets no share for epoch 3: not Active for the whole epoch
        Check.eq("0.000000", s(r.pendingOf(2L)));               // not eligible
    }

    /** Fix round 1: participation flags never take the Active relayers below max(3, T of the set). */
    static void testParticipationFloor() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        r.expectHour(reg.activeMask());                         // nobody did anything
        r.roll(T0 + EPOCH, reg);
        for (int i = 0; i < 3; i++) {
            Check.eq(0, reg.byId(i).inactiveReasons);           // a fleet-wide stop keeps 3 Active
        }
        CsUsdcBridge.Registry big = world(7);
        Check.isTrue(big.recordSignerSet(T0) != null, "a set of 7: T = 4");
        CsUsdcBridge.Rewards q = started(big);
        for (int h = 0; h < 10; h++) {
            q.expectHour(big.activeMask());
            for (int s = 0; s < 7; s++) {
                if (h < s) {
                    q.countDone(s);                             // relayer s did s of 10
                }
            }
        }
        q.roll(T0 + EPOCH, big);
        // low: slots 0-4 (0 %-40 %); max(3, T 4) = 4 must stay: the 3 lowest are flagged
        for (int s = 0; s < 7; s++) {
            Check.eq(s < 3 ? CsUsdcBridge.IR_PARTICIPATION : 0, big.byId(s).inactiveReasons);
        }
    }

    /** Ruling c, Decision 17: conditions and reports once per slot and day; divergences lower done. */
    static void testCountingOncePerKey() {
        CsUsdcBridge.Registry reg = world(2);
        CsUsdcBridge.Rewards r = started(reg);
        long today = T0 / DAY;
        r.expectDay(today, reg.activeMask());
        Check.eq(2L, r.participation(0)[1]);                    // today's conditions, yesterday's report
        Check.isTrue(r.countConditions(0, today, today), "first");
        Check.isTrue(!r.countConditions(0, today, today), "a repeat counts once");
        Check.isTrue(!r.countConditions(0, today - 1, today), "yesterday's conditions are not expected today");
        Check.isTrue(r.countReport(0, today - 1, today), "yesterday's report");
        Check.isTrue(!r.countReport(0, today - 1, today), "its other chunk or a repeat: once");
        Check.isTrue(!r.countReport(0, today - 5, today), "an old day pads nothing");
        Check.eq(2L, r.participation(0)[0]);
        r.expectDay(today, reg.activeMask());                   // the same day again: nothing
        Check.eq(2L, r.participation(0)[1]);
        r.penalize(0, 1);
        Check.eq(1L, r.participation(0)[0]);
        r.penalize(0, 5);
        Check.eq(0L, r.participation(0)[0]);                    // never below 0
        // mints: expected for the active slots, done for the approvers of the minted hash
        r.onMint(1L, 3L);
        Check.eq(1L, r.participation(0)[0]);
        Check.eq(3L, r.participation(0)[1]);
        Check.eq(0L, r.participation(1)[0]);
        Check.eq(3L, r.participation(1)[1]);
        r.clearSlot(1);
        Check.eq(0L, r.participation(1)[1]);
    }

    /** §5.8 payees: `wallet:amount,...` whole CS, amount descending then key; at most MAX_PAYEES. */
    static void testParsePayees() {
        String a = Keys.wallet(40, 1), b = Keys.wallet(40, 2);
        Check.eq(2 * CsUsdcBridge.Rewards.PAYEE, CsUsdcBridge.Rewards.parsePayees(a + ":5," + b + ":5").length);
        Check.eq(0, CsUsdcBridge.Rewards.parsePayees("").length);
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(b + ":5," + a + ":5"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a + ":1," + b + ":2"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a + ":5," + a + ":4"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a + ":0"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a + ":1.5"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a + ":05"));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Rewards.parsePayees(a));
        StringBuilder sb = new StringBuilder();
        for (int j = 0; j <= CsUsdcBridge.Rewards.MAX_PAYEES; j++) {
            sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(42, j)).append(':').append(1000 - j);
        }
        Check.throwsPrefix("limit", () -> CsUsdcBridge.Rewards.parsePayees(sb.toString()));
    }
    // ---- Task 16 carried items (Task 15 review) --------------------------------------------------

    /** A pending entry of relayerId with share units (no payee list). */
    static byte[] entry(long relayerId, long units) {
        byte[] e = new byte[CsUsdcBridge.Rewards.PE];
        System.arraycopy(CsUsdcBridge.Addr.key(ret((int) relayerId)), 0, e, 0, 32);
        CsUsdcBridge.Recs.putLong(e, 32, units);
        CsUsdcBridge.Recs.putLong(e, 56, relayerId);
        return e;
    }

    /** A live pending share below 0.001 CS waits for later shares: it does not keep the close due for ever. */
    static void testClosePendingIgnoresSmallLiveShares() {
        CsUsdcBridge.Rewards r = new CsUsdcBridge.Rewards();
        r.pending.put(0L, entry(0, 999L));
        Check.isTrue(!r.closePending(), "a live share below 0.001 CS is not a pending close");
        r.pending.put(1L, entry(1, 1000L));
        Check.isTrue(r.closePending(), "0.001 CS is");
        r.pending.remove(1L);
        r.departed.put(5L, entry(5, 1L));
        Check.isTrue(r.closePending(), "a departed entry is always closed (paid or to the dust)");
    }

    /** The departed table never grows past MAX_DEPARTED, even on the path that should not be reached. */
    static void testDepartedWriteFailsClosed() {
        CsUsdcBridge.Registry reg = world(1);
        CsUsdcBridge.Rewards r = new CsUsdcBridge.Rewards();
        r.pending.put(0L, entry(77, 5000L));        // slot 0 held by another relayer's entry
        for (int i = 0; i < CsUsdcBridge.Rewards.MAX_DEPARTED; i++) {
            r.departed.put(100L + i, entry(100 + i, 5000L));
        }
        CsUsdcBridge.Relayer x = reg.relayers.get(0L);
        Check.throwsPrefix("limit", () -> r.addPending(x, new BigDecimal("1.000000"), 0L, new BigDecimal("0.20")));
        Check.eq(CsUsdcBridge.Rewards.MAX_DEPARTED, r.departed.size());
        r.departed.remove(100L);
        r.addPending(x, new BigDecimal("1.000000"), 0L, new BigDecimal("0.20"));
        Check.eq(CsUsdcBridge.Rewards.MAX_DEPARTED, r.departed.size());
        Check.isTrue(r.departed.containsKey(77L), "the other relayer's entry moved to departed");
    }

    /** I5 with the fund: balances + fund + usdc dust = supply (no escrow here). */
    private static void i5(CsUsdcBridge.Ledger l, CsUsdcBridge.Rewards r) {
        Check.eq(0, l.sumBalances().add(r.buybackFund).add(l.dust).compareTo(l.totalSupply));
    }

    /**
     * §8.10 step 4 (Task 17): after the block, closeEpoch distributes the remaining buybackFund once,
     * in csUSDC, with the same split as the CS shares (equal per Active relayer, ownerShare and the
     * rounding to csReturn, the rest to the payees pro rata), credited to balances; whole relayers
     * within the call's credit budget; the rounding of the per-relayer share to the csUSDC dust.
     */
    static void testBlockedFundDistributedOnce() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        String p1 = Keys.wallet(40, 1), p2 = Keys.wallet(40, 2);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(p1 + ":3," + p2 + ":1"));
        l.mintOutside(d("30.000001"));
        r.addFee(d("30.000001"));
        Check.isTrue(r.fundDue(), "the fund is due once blocked");
        Check.eq(0, r.closeFund(2, reg, l, P.ownerShare));      // relayer 0 needs 3 credits: nothing paid
        Check.isTrue(r.fundDue(), "still due");
        i5(l, r);
        Check.eq(5, r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare));
        Check.eq("2.000000", s(l.balance(ret(0))));             // 20 % of 10
        Check.eq("6.000000", s(l.balance(p1)));
        Check.eq("2.000000", s(l.balance(p2)));
        Check.eq("10.000000", s(l.balance(ret(1))));            // no payees: all to csReturn
        Check.eq("10.000000", s(l.balance(ret(2))));
        Check.eq("0.000000", s(r.buybackFund));
        Check.eq("0.000001", s(l.dust));                        // 30.000001 / 3: the rounding
        Check.isTrue(!r.fundDue(), "done");
        i5(l, r);
        // once: later fees stay in the fund
        l.mintOutside(d("5"));
        r.addFee(d("5"));
        Check.isTrue(!r.fundDue(), "distributed once");
        Check.eq(0, r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare));
        Check.eq("5.000000", s(r.buybackFund));
        i5(l, r);
    }

    /** Task 17: the fund waits (not consumed) while no relayer is Active; a slot emptied later pays to the dust. */
    static void testBlockedFundEdges() {
        CsUsdcBridge.Registry none = new CsUsdcBridge.Registry();
        CsUsdcBridge.Rewards r = new CsUsdcBridge.Rewards();
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mintOutside(d("9"));
        r.addFee(d("9"));
        Check.eq(0, r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, none, l, P.ownerShare));
        Check.isTrue(r.fundDue(), "kept for a later close");
        Check.eq("9.000000", s(r.buybackFund));
        CsUsdcBridge.Registry reg = world(3);
        Check.eq(1, r.closeFund(1, reg, l, P.ownerShare));      // frozen: 3 shares of 3; relayer 0 paid
        Check.eq("3.000000", s(l.balance(ret(0))));
        Check.eq("6.000000", s(r.buybackFund));
        reg.relayers.get(2L).slot = -1;                          // relayer 2's slot is emptied (compaction)
        reg.relayers.remove(2L);
        Check.eq(1, r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare));
        Check.eq("3.000000", s(l.balance(ret(0))));
        Check.eq("3.000000", s(l.balance(ret(1))));
        Check.eq("3.000000", s(l.dust));
        Check.eq("0.000000", s(r.buybackFund));
        i5(l, r);
    }

    /**
     * Task 17 (§5.11): one closeFund call at maximum state: 64 relayers with 16 payees each, every
     * payee a new holder in a ledger of MAX_HOLDERS - 500 entries (inserts copy the array): at most
     * 100 credits, well below the 1 s call limit; at the holder cap payee parts join csReturn's (only
     * the 64 csReturn wallets may pass the cap, once).
     */
    static void testCloseFundTimingAtMaxState() {
        long best = Long.MAX_VALUE;
        int rounds = Boolean.getBoolean("rewards.timing.once") ? 1 : 4;
        for (int round = 0; round < rounds; round++) {
            CsUsdcBridge.Registry reg = world(CsUsdcBridge.MAX_RELAYERS);
            CsUsdcBridge.Rewards r = started(reg);
            for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
                StringBuilder sb = new StringBuilder();
                for (int j = 0; j < CsUsdcBridge.Rewards.MAX_PAYEES; j++) {
                    sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(91, i * 100 + j)).append(':')
                            .append(100 - j);
                }
                r.acceptPayees(reg.bySlot(i).id, 0L, CsUsdcBridge.Rewards.parsePayees(sb.toString()));
            }
            CsUsdcBridge.Ledger l = BookTest.ledgerWith(CsUsdcBridge.MAX_HOLDERS - 500);
            l.mintOutside(d("640000"));
            r.addFee(d("640000"));
            long t = System.nanoTime();
            int used = r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare);
            long ms = (System.nanoTime() - t) / 1_000_000L;
            best = Math.min(best, ms);
            Check.isTrue(used > 0 && used <= CsUsdcBridge.Rewards.MAX_ALLOCATIONS, "used " + used);
            Check.isTrue(r.fundDue(), "more calls needed");
            int calls = 1;
            while (r.fundDue()) {
                Check.isTrue(r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare) > 0, "progress");
                calls++;
            }
            Check.isTrue(l.holders() <= CsUsdcBridge.MAX_HOLDERS + CsUsdcBridge.MAX_RELAYERS,
                    "no payee beyond the holder cap: " + l.holders());
            Check.eq("0.000000", s(r.buybackFund));
            i5(l, r);
            if (round == 0) {
                System.out.println("    closeFund: " + calls + " calls for 64 relayers x 17 wallets");
            }
        }
        System.out.println("    closeFund(100) at max state: " + best + " ms (best of " + rounds + ")");
        Check.isTrue(best < 300, "closeFund(100) took " + best + " ms");
    }

    /** Fix round 1, ruling 7: a slot given to another relayer since the freeze pays its occupant nothing (dust). */
    static void testBlockedFundPaysOnlyFrozenRelayers() {
        CsUsdcBridge.Registry reg = world(2);
        CsUsdcBridge.Rewards r = started(reg);
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        l.mintOutside(d("4"));
        r.addFee(d("4"));
        Check.eq(0, r.closeFund(0, reg, l, P.ownerShare));      // frozen: slots 0 and 1, 2 each; nothing paid
        Check.isTrue(r.fundIds != null && r.fundIds[1] == 1L, "the ids of the freeze are kept");
        reg.relayers.get(1L).slot = -1;
        reg.relayers.remove(1L);
        CsUsdcBridge.Relayer n = RegistryTest.active(reg, 5, T0);
        n.slot = 1;                                             // another relayer in slot 1
        Check.eq(1, r.closeFund(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, reg, l, P.ownerShare));
        Check.eq("2.000000", s(l.balance(ret(0))));
        Check.eq("0.000000", s(l.balance(ret(5))));
        Check.eq("2.000000", s(l.dust));
        Check.isTrue(r.fundIds == null && !r.fundDue(), "done; the ids are dropped");
        i5(l, r);
    }
}
