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
            Check.isTrue(r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs, P) <= CsUsdcBridge.Rewards.MAX_ALLOCATIONS,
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
        Check.eq((allocations + 99) / 100, calls);
        Check.isTrue(calls > 1, "several calls");
        BigDecimal sum = cs.sumClaimable();
        Check.eq("6400.000000", s(sum.add(r.csHeld())));
        Check.eq("0.000000", s(r.csHeld()));
        Check.eq(n + m, cs.claimableCount());                   // 64 csReturns and the m payees shared by all
    }

    /** Decision 18: a second roll before the close finished merges the rest into the newer pot. */
    static void testLateCloseMergesPots() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("9.000000");
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        Check.eq(1, r.close(1, cs, P));                         // one allocation: relayer 0 gets 3
        Check.eq("3.000000", s(claim(cs, ret(0))));
        Check.isTrue(r.closePending(), "two relayers left");
        // epoch 1: relayer 2 does nothing (0 %), the others everything; 3 CS bought
        r.expectHour(reg.activeMask());
        r.countDone(0);
        r.countDone(1);
        r.csBought = d("3.000000");
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq("9.000000", s(r.csHeld()));                   // 6 left of epoch 0 + 3 of epoch 1
        closeAll(r, cs);
        Check.eq("7.500000", s(claim(cs, ret(0))));
        Check.eq("4.500000", s(claim(cs, ret(1))));
        Check.eq("0.000000", s(claim(cs, ret(2))));
        Check.eq("0.000000", s(r.csHeld()));
    }

    /** Ruling b: a reward that cannot be credited (full claim table) stays in a pot and is retried. */
    static void testFullClaimTableKeepsPot() {
        CsUsdcBridge.Registry reg = world(2);
        CsUsdcBridge.Rewards r = started(reg);
        fullParticipation(r, reg.activeMask());
        r.csBought = d("4.000000");
        String payee = Keys.wallet(41, 0);
        r.acceptPayees(0L, 0L, CsUsdcBridge.Rewards.parsePayees(payee + ":1"));
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(60, i), d("1"));
        }
        closeAll(r, cs);                                        // never throws
        Check.isTrue(!r.closePending(), "the close ends");
        Check.eq("4.000000", s(r.csHeld()));                   // 2 + 0.4 in pots, 1.6 of the payee carried
        Check.eq("1.600000", s(r.carry));
        Check.eq(2, r.potCount());
        cs.takeForDelivery(Keys.wallet(60, 0));
        cs.takeForDelivery(Keys.wallet(60, 1));
        Check.eq(2, r.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, cs, P));   // the pots retried
        Check.eq("0.400000", s(claim(cs, ret(0))));
        Check.eq("2.000000", s(claim(cs, ret(1))));
        Check.eq(0, r.potCount());
        Check.eq("1.600000", s(r.csHeld()));
    }

    // ---- participation -------------------------------------------------------------------------

    /** §8.6, Decision 17: below 50 % over the current and the previous epoch → Inactive (participation). */
    static void testInactivityBelow50Over14Days() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Rewards r = started(reg);
        // epoch 0: relayer 2 does 4 of 10, the others all
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask());
            r.countDone(0);
            r.countDone(1);
            if (h < 4) {
                r.countDone(2);
            }
        }
        r.roll(T0 + EPOCH, reg);
        CsUsdcBridge.Relayer x = reg.byId(2);
        Check.eq(CsUsdcBridge.IR_PARTICIPATION, x.inactiveReasons & CsUsdcBridge.IR_PARTICIPATION);
        Check.eq(1L << 2, r.touched);
        Check.eq(0, reg.byId(0).inactiveReasons);
        Check.isTrue(StatusTest.update(reg, x, T0 + EPOCH), "status changed");
        Check.eq(CsUsdcBridge.RS_INACTIVE, x.status);
        // epoch 1: relayer 1 does 2 of 10 (6 % ... over 14 days 12 of 20 = 60 %: still Active)
        for (int h = 0; h < 10; h++) {
            r.expectHour(reg.activeMask());
            r.countDone(0);
            if (h < 2) {
                r.countDone(1);
            }
        }
        r.roll(T0 + 2 * EPOCH, reg);
        Check.eq(0, reg.byId(1).inactiveReasons);
        // relayer 2 (Inactive, nothing expected for epoch 1) still below over 14 days: 4 of 10
        Check.eq(CsUsdcBridge.IR_PARTICIPATION, x.inactiveReasons);
        // epoch 2: nothing expected of relayer 2 for two epochs: the flag clears
        r.roll(T0 + 3 * EPOCH, reg);
        Check.eq(0, x.inactiveReasons);
        Check.isTrue(StatusTest.update(reg, x, T0 + 3 * EPOCH), "back to Active");
        Check.eq(CsUsdcBridge.RS_ACTIVE, x.status);
        Check.eq(T0 + 3 * EPOCH, x.activeSince);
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
}
