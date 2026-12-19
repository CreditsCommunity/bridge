/**
 * Tally's digests at module level (plan Task 30; spec §5.9.2, §7.6, §7.7; legacy DigestsTest moved): one digest per member and
 * period (current or previous hour), the first hash to reach T active submitters is the period's digest and every other hash
 * gets a divergence mark, an Inactive relayer's digest is compared and not counted, the same hash again is judged by the T of
 * now, marks in 3 of the last 24 periods raise the divergence flag (reason 4; it waits for room, is charged to the budget and
 * never refuses a call), a freed slot forgets everything. The wiring is tested on the executor (harness/tally/test_digests.py).
 */
final class DigestsTest {

    static final long T0 = VotersTest.T0;
    static final long HOUR = 3_600_000L;
    static final long H = T0 / HOUR;
    static final byte[] BRIDGE = VotersTest.BRIDGE;
    static final int T = 7;

    static byte[] h(int i) {
        return Keys.key(0x44, i);
    }

    static long mask(int... slots) {
        long m = 0L;
        for (int s : slots) {
            m |= 1L << s;
        }
        return m;
    }

    static long all(int n) {
        return n == 64 ? -1L : (1L << n) - 1;
    }

    static CsUsdcTally.Budget budget() {
        return new CsUsdcTally.Budget(50);
    }

    static String flag(CsUsdcTally.Flags f, int slot) {
        return f.text(VotersTest.node(slot), CsUsdcTally.Digests.REASON);
    }

    static long marked(CsUsdcTally.Digests d, long period) {
        long[] e = d.tallies.get(period);
        return e == null ? 0L : e[CsUsdcTally.Digests.D_MARKED];
    }

    static int hashes(CsUsdcTally.Digests d, long period) {
        long[] e = d.tallies.get(period);
        return e == null ? 0 : (e.length - CsUsdcTally.Digests.D_HASHES) / CsUsdcTally.Digests.D_LEN;
    }

    /** The accepted hash of period, null when none. */
    static byte[] accepted(CsUsdcTally.Digests d, long period) {
        long[] e = d.tallies.get(period);
        if (e == null || e[CsUsdcTally.Digests.D_ACCEPTED] == 0) {
            return null;
        }
        int o = CsUsdcTally.Digests.D_HASHES + CsUsdcTally.Digests.D_LEN * ((int) e[CsUsdcTally.Digests.D_ACCEPTED] - 1);
        byte[] b = new byte[32];
        for (int k = 0; k < 32; k++) {
            b[k] = (byte) (e[o + k / 8] >>> (56 - 8 * (k % 8)));
        }
        return b;
    }

    // ---- who, when, how often ------------------------------------------------------------------

    static void testCurrentOrPreviousHourOneDigestPerSlot() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14);
        Check.eq("pending 1", d.submit(H, h(1), 0, H, active, T));
        Check.eq("pending 1", d.submit(H - 1, h(1), 0, H, active, T));              // another period: its own submission
        Check.throwsPrefix("time", () -> d.submit(H - 2, h(1), 1, H, active, T));
        Check.throwsPrefix("time", () -> d.submit(H + 1, h(1), 1, H, active, T));
        Check.throwsPrefix("time", () -> d.submit(Long.MIN_VALUE, h(1), 1, H, active, T));   // 2^63 as uint64
        Check.throwsPrefix("time", () -> d.submit(-1L, h(1), 1, H, active, T));              // 2^64 - 1
        Check.eq("pending 1", d.submit(H, h(1), 0, H, active, T));                  // the same hash again records nothing
        Check.throwsPrefix("limit", () -> d.submit(H, h(2), 0, H, active, T));      // another hash: one digest per period
        Check.eq("pending 2", d.submit(H, h(1), 1, H, active, T));
        Check.eq(2, d.tallies.size());
    }

    /** A `done` is earned only by agreeing with the accepted digest: early agreeing slots when the period is decided, later ones at once, once each. */
    static void testCreditOnlyForTheAcceptedDigest() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14);
        long[] cr = new long[1];
        d.submit(H, h(2), 0, H, active, T, cr);
        Check.eq(0L, cr[0]);                                                      // pending: nothing yet
        for (int s = 1; s < 7; s++) {
            d.submit(H, h(1), s, H, active, T, cr);
            Check.eq(0L, cr[0]);
        }
        d.submit(H, h(1), 7, H, active, T, cr);                                          // the 7th reaches T
        Check.eq(mask(1, 2, 3, 4, 5, 6, 7), cr[0]);                                // the agreeing slots, not slot 0
        d.submit(H, h(1), 8, H, active, T, cr);
        Check.eq(mask(8), cr[0]);                                                  // later: at once
        d.submit(H, h(1), 8, H, active, T, cr);
        Check.eq(0L, cr[0]);                                                       // a repeat: nothing
        d.submit(H, h(3), 9, H, active, T, cr);
        Check.eq(0L, cr[0]);                                                       // divergent: nothing
    }

    static void testTActiveSubmittersFixTheDigestOthersAreMarked() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14);
        for (int s = 0; s < 3; s++) {                                              // three differ, early
            Check.eq("pending " + (s + 1), d.submit(H, h(2), s, H, active, T));
        }
        for (int s = 3; s < 9; s++) {
            Check.eq("pending " + (s - 2), d.submit(H, h(1), s, H, active, T));
        }
        Check.eq(0L, marked(d, H));
        Check.eq("accepted", d.submit(H, h(1), 9, H, active, T));                  // the 7th reaches T: h(1) is the digest
        Check.eq(mask(0, 1, 2), marked(d, H));                                       // the others: a divergence mark each
        Check.eq(1, d.marks(0, H));
        Check.eq(0, d.marks(5, H));
        Check.eq("accepted", d.submit(H, h(1), 10, H, active, T));                  // after it: the digest again
        Check.eq("divergent", d.submit(H, h(3), 11, H, active, T));                  // later and different: marked, not kept
        Check.eq(mask(0, 1, 2, 11), marked(d, H));
        Check.throwsPrefix("limit", () -> d.submit(H, h(3), 11, H, active, T));      // again: its hash was not kept, one digest
        Check.eq("divergent", d.submit(H, h(2), 0, H, active, T));                   // an early differing digest again: nothing new
        Check.eq(mask(0, 1, 2, 11), marked(d, H));
        Check.eq(1, d.marks(11, H));
        Check.eq(2, hashes(d, H));                                                    // h(2) and h(1) are kept, h(3) is not
        // the first to reach T wins, not the most: h(1) holds, even when later h(2) would have had more
        for (int s = 12; s < 14; s++) {
            Check.eq("divergent", d.submit(H, h(2), s, H, active, T));
        }
        Check.eq(mask(0, 1, 2, 11, 12, 13), marked(d, H));
        Check.isTrue(java.util.Arrays.equals(accepted(d, H), h(1)));
    }

    static void testInactiveComparedNotCounted() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14) & ~mask(0, 1, 2);                                     // 0, 1, 2 are Inactive
        for (int s = 0; s < 3; s++) {
            Check.eq("pending 0", d.submit(H, h(1), s, H, active, T));              // compared, not counted
        }
        for (int s = 3; s < 9; s++) {
            Check.eq("pending " + (s - 2), d.submit(H, h(1), s, H, active, T));
        }
        Check.eq("accepted", d.submit(H, h(1), 9, H, active, T));                  // 7 Active submitters, not 10
        // an Inactive relayer's differing digest is marked all the same
        Check.eq("divergent", d.submit(H, h(5), 13, H, all(14) & ~mask(13), T));
        Check.eq(mask(13), marked(d, H));
        // an Inactive submitter of the accepted hash is not marked, and nobody who sent it
        Check.eq(0L, marked(d, H) & mask(0, 1, 2, 3));
    }

    static void testSameHashAgainRecountsAfterATDrop() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14);
        for (int s = 0; s < 6; s++) {
            Check.eq("pending " + (s + 1), d.submit(H, h(1), s, H, active, 7));
        }
        Check.eq("pending 6", d.submit(H, h(1), 0, H, active, 7));                  // nothing new at T = 7
        Check.eq("accepted", d.submit(H, h(1), 0, H, active, 6));                   // the copy shrank: T = 6, the re-send decides
        Check.eq("accepted", d.submit(H, h(1), 1, H, active, 6));                   // decided once
        Check.eq(0L, marked(d, H));
        Check.isTrue(accepted(d, H) != null);
    }

    // ---- divergence: 3 of the last 24 periods -----------------------------------------------------

    static void markPeriod(CsUsdcTally.Digests d, long period, long hour, int slot) {
        d.submit(period, h(1), 3, hour, all(14), 1);                                // T = 1 (a tiny copy): the first fixes it
        d.submit(period, h(1), 4, hour, all(14), 1);
        Check.eq("divergent", d.submit(period, h(9), slot, hour, all(14), 1));
    }

    static void testDivergenceThreeOf24() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        markPeriod(d, H, H, 0);
        markPeriod(d, H + 1, H + 1, 0);
        Check.eq(2, d.marks(0, H + 1));
        Check.eq(0, d.marks(1, H + 1));
        markPeriod(d, H + 23, H + 23, 0);                                           // 3 in the 24 periods H .. H + 23
        Check.eq(3, d.marks(0, H + 23));
        Check.eq(2, d.marks(0, H + 24));                                            // period H leaves the window
        Check.eq(1, d.marks(0, H + 25));
        Check.eq(1, d.marks(0, H + 26));
        Check.eq(0, d.marks(0, H + 47));                                            // the last one leaves 24 periods after H + 23
        Check.eq(3, d.marks(0, H + 23));
        // a mark for the previous hour counts for that hour: marks in an older period than the newest
        CsUsdcTally.Digests e = new CsUsdcTally.Digests();
        markPeriod(e, H + 1, H + 1, 2);
        markPeriod(e, H, H + 1, 2);                                                 // H is the previous hour of H + 1
        markPeriod(e, H + 2, H + 2, 2);
        Check.eq(3, e.marks(2, H + 2));
        Check.eq(2, e.marks(2, H + 24));
        Check.eq(1, e.marks(2, H + 25));
        // only two periods are kept: the third drops the oldest, never more than 2 x 64 hashes
        Check.eq(2, e.tallies.size());
    }

    static CsUsdcTally.Mirror mirror14() {
        return VotersTest.mirror(14, T0);
    }

    static void testDivergenceFlagSeqOnAndOffWithTheWindow() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        CsUsdcTally.Mirror m = mirror14();
        CsUsdcTally.Flags f = new CsUsdcTally.Flags(CsUsdcTally.Digests.SOURCE);
        CsUsdcTally.Chan c = new CsUsdcTally.Chan("flags.tally");
        markPeriod(d, H, H, 0);
        markPeriod(d, H + 1, H + 1, 0);
        d.flagWork(f, c, BRIDGE, m, T0 + HOUR, budget());
        Check.eq(0L, c.count);
        Check.eq("0|0|0", flag(f, 0));
        markPeriod(d, H + 2, H + 2, 0);
        d.flagWork(f, c, BRIDGE, m, T0 + 2 * HOUR, budget());                       // the third mark in 24 periods: on, seq 1
        Check.eq(1L, c.count);
        Check.eq("1|1|" + (T0 + 2 * HOUR), flag(f, 0));
        d.flagWork(f, c, BRIDGE, m, T0 + 3 * HOUR, budget());                       // level-triggered: nothing again
        Check.eq(1L, c.count);
        // a second relayer is flagged too: its record takes seq 2 (one counter of the source, S1)
        markPeriod(d, H + 3, H + 3, 5);
        markPeriod(d, H + 4, H + 4, 5);
        markPeriod(d, H + 5, H + 5, 5);
        d.flagWork(f, c, BRIDGE, m, T0 + 5 * HOUR, budget());
        Check.eq("2|1|" + (T0 + 5 * HOUR), flag(f, 5));
        Check.eq(2L, c.count);
        // H + 24: period H is out of the window of relayer 0 (2 marks left): off, seq 3
        d.flagWork(f, c, BRIDGE, m, T0 + 24 * HOUR, budget());
        Check.eq("3|0|" + (T0 + 24 * HOUR), flag(f, 0));
        Check.eq("2|1|" + (T0 + 5 * HOUR), flag(f, 5));
        Check.eq(3L, c.count);
        // the record leaves the mirror: no `on` flag outlives it
        m.recs[5] = null;
        d.free(5);
        d.flagWork(f, c, BRIDGE, m, T0 + 25 * HOUR, budget());
        Check.eq("4|0|" + (T0 + 25 * HOUR), flag(f, 5));
        Check.eq(0, d.marks(5, H + 25));
    }

    static void testDivergenceFlagWaitsForRoomAndNeverRefuses() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        CsUsdcTally.Mirror m = mirror14();
        CsUsdcTally.Flags f = new CsUsdcTally.Flags(CsUsdcTally.Digests.SOURCE);
        CsUsdcTally.Chan c = new CsUsdcTally.Chan("flags.tally");
        for (int i = 0; i < CsUsdcTally.Flags.MAX; i++) {                            // a full table of flags that are on
            f.set(Keys.key(9, i), 1, true, T0);
        }
        markPeriod(d, H, H, 0);
        markPeriod(d, H + 1, H + 1, 0);
        markPeriod(d, H + 2, H + 2, 0);
        d.flagWork(f, c, BRIDGE, m, T0 + 3 * HOUR, budget());                       // no room: the change waits, nothing throws
        Check.eq(0L, c.count);
        Check.eq("0|0|0", flag(f, 0));
        f.set(Keys.key(9, 0), 1, false, T0 + 3 * HOUR);                              // one goes off: kept 30 days, then evictable
        d.flagWork(f, c, BRIDGE, m, T0 + 4 * HOUR, budget());
        Check.eq(0L, c.count);
        // the marks leave the window long before: use a fresh digest object for the later hour
        CsUsdcTally.Digests late = new CsUsdcTally.Digests();
        long hour = (T0 + 34 * 86_400_000L) / HOUR;
        markPeriod(late, hour - 2, hour - 2, 0);
        markPeriod(late, hour - 1, hour - 1, 0);
        markPeriod(late, hour, hour, 0);
        late.flagWork(f, c, BRIDGE, m, T0 + 34 * 86_400_000L, budget());            // room now: the waiting flag is raised
        Check.eq(1L, c.count);
        Check.eq("1", flag(f, 0).split("\\|")[1]);
    }

    static void testFlagChangesAreChargedToTheBudget() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        CsUsdcTally.Mirror m = mirror14();
        CsUsdcTally.Flags f = new CsUsdcTally.Flags(CsUsdcTally.Digests.SOURCE);
        CsUsdcTally.Chan c = new CsUsdcTally.Chan("flags.tally");
        for (int p = 0; p < 3; p++) {
            markPeriod(d, H + p, H + p, 0);
            markPeriod(d, H + p, H + p, 1);
        }
        d.flagWork(f, c, BRIDGE, m, T0 + 3 * HOUR, new CsUsdcTally.Budget(0));      // nothing may change without budget
        Check.eq(0L, c.count);
        d.flagWork(f, c, BRIDGE, m, T0 + 3 * HOUR, new CsUsdcTally.Budget(1));
        Check.eq(1L, c.count);                                                      // one change per unit: it resumes
        d.flagWork(f, c, BRIDGE, m, T0 + 3 * HOUR, new CsUsdcTally.Budget(1));
        Check.eq(2L, c.count);
    }

    // ---- the slot, the bounds -------------------------------------------------------------------

    static void testFreedSlotForgetsItsDigestsAndMarks() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(14);
        markPeriod(d, H, H, 7);
        Check.eq(1, d.marks(7, H));
        d.submit(H + 1, h(3), 7, H + 1, active, 7);
        d.free(7);
        Check.eq(0, d.marks(7, H));
        Check.eq(0L, marked(d, H) & mask(7));
        Check.eq("pending 1", d.submit(H + 1, h(4), 7, H + 1, active, 7));          // the new life may send its own hash
        // no hash outlives its last submitter, except the accepted one
        for (int s = 0; s < 64; s++) {
            d.free(s);
        }
        Check.eq(1, hashes(d, H));                                                    // the accepted h(1) of markPeriod stays
        Check.eq(0, hashes(d, H + 1));
    }

    static void testJsonAndBounds() {
        CsUsdcTally.Digests d = new CsUsdcTally.Digests();
        long active = all(64);
        for (int s = 0; s < 64; s++) {                                              // 64 slots, 64 different hashes: the bound
            d.submit(H, h(s), s, H, active, 7);
            d.submit(H - 1, h(s), s, H, active, 7);
        }
        Check.eq(64, hashes(d, H));
        Check.eq(2, d.tallies.size());
        Check.isTrue(d.json(active).startsWith((H - 1) + "||" + "|0x"));
        Check.eq(CsUsdcTally.Digests.KEPT, d.tallies.size());
        CsUsdcTally.Digests e = new CsUsdcTally.Digests();
        e.submit(H, h(1), 0, H, active, 7);
        Check.eq(H + "|||" + CsUsdcTally.Enc.of(h(1)) + "/1/0", e.json(active));
        // a third period drops the oldest (time for one older than all kept)
        e.submit(H + 1, h(1), 0, H + 1, active, 7);
        e.submit(H + 2, h(1), 0, H + 2, active, 7);
        Check.eq(2, e.tallies.size());
        Check.eq(H + 1, e.tallies.firstKey().longValue());
    }

    /** The gate (§5.12): submitDigest needs Normal and is not closed by a block. */
    static void testGateRow() {
        Check.throwsPrefix("state", () -> CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_DIGEST, false, false));
        CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_DIGEST, true, false);
        CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_DIGEST, true, true);        // a block does not close it
    }
}
