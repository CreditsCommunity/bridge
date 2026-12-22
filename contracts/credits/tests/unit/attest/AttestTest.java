import java.util.Arrays;

/**
 * Attest's rules at module level (plan Task 27; spec §5.9.1): the mirror of Registry's records, the exact and element
 * tallies, the conditions and participation flows. The public methods of the contract need the executor (the stub throws
 * on the clock); the wiring is tested on the executor (harness/attest). Thresholds are those of a copy of n members:
 * n = 15 gives T = 7 and a majority of 8, so the two differ.
 */
final class AttestTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long TODAY = T0 / DAY;
    static final byte[] BRIDGE = Keys.key(1, 0);
    static final String K = CsUsdcAttest.Attest.K_CONDITIONS;

    static byte[] node(int i) {
        return Keys.key(2, i);
    }

    static CsUsdcAttest.Cert status(long seq, long id, byte[] node, int st) {
        return CsUsdcAttest.Cert.parse("RelayerStatus", seq + "|" + id + "|" + CsUsdcAttest.Enc.of(node) + "|" + st + "|"
                + CsUsdcAttest.Enc.of(Keys.key(3, (int) id)) + "|0|0", "", BRIDGE);
    }

    /** A mirror of n relayers: relayer i has id 100 + i, node(i), status Active, seq i + 1, slot i. */
    static CsUsdcAttest.Mirror mirror(int n) {
        CsUsdcAttest.Mirror m = new CsUsdcAttest.Mirror();
        for (int i = 0; i < n; i++) {
            Check.eq(1L, m.apply(status(i + 1, 100 + i, node(i), 1), T0)[0]);
        }
        return m;
    }

    static long mask(int n) {
        return n == 64 ? -1L : (1L << n) - 1;
    }

    // ---- the mirror ----------------------------------------------------------------------------

    static void testMirrorFollowsStatusSeq() {
        CsUsdcAttest.Mirror m = mirror(3);
        Check.eq(1, m.status(101));
        Check.eq(2L, m.seq(node(1)));
        Check.eq(0, m.slot(node(0)));
        Check.eq(2, m.slotOfId(102));
        Check.eq(-1, m.status(999));
        Check.eq(null, m.node(999));
        Check.isTrue(Arrays.equals(node(2), m.node(102)));
        // an older or equal seq changes nothing; a newer one changes the status only
        Check.eq(0L, m.apply(status(1, 101, node(1), 2), T0)[0]);
        long[] r = m.apply(status(9, 101, node(1), 2), T0);
        Check.eq(1L, r[0]);
        Check.eq(0L, r[1]);
        Check.eq(0L, r[2]);
        Check.eq(2, m.status(101));
        Check.eq(9L, m.seq(node(1)));
        Check.isTrue(m.subject(1));
        Check.isTrue(!m.subject(5));
        // a record that left is no subject; a new id for the same wallet is a new life in the same slot
        m.apply(status(10, 101, node(1), 4), T0);
        Check.isTrue(!m.subject(1));
        r = m.apply(status(11, 777, node(1), 0), T0);
        Check.eq(1L, r[0]);
        Check.eq(1L << 1, r[2]);
        Check.eq(1, m.slot(node(1)));
        Check.eq(-1, m.slotOfId(101));
        Check.eq(0, m.status(777));
        // a wallet's seq is kept per wallet: another wallet's lower seq still applies
        Check.eq(1L, m.apply(status(5, 200, node(7), 0), T0)[0]);
    }

    /** Task 29: the mirror keeps the csReturn, voteStart and voteEnd of the last status applied (Tally's vote and owner shares). */
    static void testMirrorKeepsCsReturnAndTheVoteWindow() {
        CsUsdcAttest.Mirror m = new CsUsdcAttest.Mirror();
        CsUsdcAttest.Cert c = CsUsdcAttest.Cert.parse("RelayerStatus", "5|100|" + CsUsdcAttest.Enc.of(node(0)) + "|0|"
                + CsUsdcAttest.Enc.of(Keys.key(3, 9)) + "|" + T0 + "|" + (T0 + 14 * DAY), "", BRIDGE);
        Check.eq(1L, m.apply(c, T0)[0]);
        Check.isTrue(Arrays.equals(Keys.key(3, 9), m.recs[0].csReturn));
        Check.eq(T0, m.recs[0].voteStart);
        Check.eq(T0 + 14 * DAY, m.recs[0].voteEnd);
        Check.eq(1L, m.apply(status(6, 100, node(0), 1), T0)[0]);             // a later status replaces all three
        Check.eq(0L, m.recs[0].voteStart);
        Check.eq(0L, m.recs[0].voteEnd);
        Check.eq(0L, m.apply(c, T0)[0]);                                       // an older seq changes nothing
        Check.eq(0L, m.recs[0].voteStart);
    }

    static void testIdTakenByANewerRecordMovesAndRestartsTheOlder() {
        CsUsdcAttest.Mirror m = mirror(2);
        long[] r = m.apply(status(50, 100, node(9), 0), T0);       // id 100 was node(0)'s
        Check.eq(1L, r[0]);
        Check.eq(2, m.slot(node(9)));
        Check.eq(1L << 2 | 1L, r[2]);
        Check.eq(2, m.slotOfId(100));
        Check.eq(-1L, m.recs[0].id);
        Check.eq(0, m.slot(node(0)));
    }

    static void testFullMirrorEvictsOnlyOldTerminalRecordsAndKeepsAFloor() {
        CsUsdcAttest.Mirror m = mirror(CsUsdcAttest.Mirror.MAX);
        // 64 live records: a new wallet is `limit` and nothing changes
        Check.throwsPrefix("limit", () -> m.apply(status(100, 500, node(70), 0), T0));
        Check.eq(-1, m.slot(node(70)));
        // slot 5 and slot 9 become Exited and Rejected; held for 7 days they are not evicted before
        m.apply(status(101, 105, node(5), 4), T0);
        m.apply(status(102, 109, node(9), 6), T0 + 1);
        Check.throwsPrefix("limit", () -> m.apply(status(103, 500, node(70), 0), T0 + 7 * DAY - 1));
        // after 7 days the lowest seq goes (slot 5, seq 101): its slot is freed and renewed, a tombstone keeps seq 101 for its wallet
        long[] r = m.apply(status(104, 500, node(70), 0), T0 + 7 * DAY);
        Check.eq(1L, r[0]);
        Check.eq(1L << 5, r[1]);
        Check.eq(1L << 5, r[2] & (1L << 5));
        Check.eq(5, m.slot(node(70)));
        Check.eq(-1, m.slot(node(5)));
        Check.eq(0L, m.floor);
        Check.eq(101L, m.tombs.get(CsUsdcAttest.Enc.of(node(5))));
        // an older status of the evicted wallet never brings it back; one above its tombstone is a new life
        Check.eq(0L, m.apply(status(50, 105, node(5), 1), T0 + 8 * DAY)[0]);
        Check.isTrue(!m.appliable(node(5), 101));
        Check.isTrue(m.appliable(node(5), 102));
        Check.isTrue(m.appliable(node(0), 2));
        Check.isTrue(!m.appliable(node(0), 1));
        // a wallet that is held is judged by its own seq, never the floor
        Check.eq(1L, m.apply(status(60, 100, node(0), 2), T0 + 8 * DAY)[0]);
    }

    /** Two wallets whose statuses arrive out of order across an eviction: only the evicted wallet's old ones are stale. */
    static void testDelayedStatusOfAnotherWalletStillAppliesAfterAnEviction() {
        CsUsdcAttest.Mirror m = mirror(CsUsdcAttest.Mirror.MAX);
        m.apply(status(500, 105, node(5), 4), T0);                       // node 5 Exited at seq 500
        m.apply(status(501, 106, node(6), 4), T0);
        // node 80 takes the slot of node 5 (the lowest seq): a tombstone of seq 500 stays for node 5
        Check.eq(1L << 5, m.apply(status(502, 900, node(80), 0), T0 + 8 * DAY)[1]);
        Check.eq(500L, m.tombs.get(CsUsdcAttest.Enc.of(node(5))));
        Check.eq(0L, m.floor);
        // wallet 81 (unknown) has a status of seq 40, relayed late: it still applies, below the evicted seq
        Check.eq(1L << 6, m.apply(status(40, 901, node(81), 1), T0 + 8 * DAY)[1]);
        Check.eq(6, m.slot(node(81)));
        // node 5's own older status is stale, a newer one (a new life) applies and drops its tombstone
        Check.eq(0L, m.apply(status(499, 105, node(5), 1), T0 + 9 * DAY)[0]);
        Check.eq(0L, m.apply(status(500, 105, node(5), 1), T0 + 9 * DAY)[0]);
        m.apply(status(503, 902, node(81), 4), T0 + 9 * DAY);
        Check.eq(1L, m.apply(status(504, 903, node(5), 0), T0 + 17 * DAY)[0]);
        Check.isTrue(m.tombs.get(CsUsdcAttest.Enc.of(node(5))) == null);
    }

    static void testTombstonesAreBoundedAndTheOldestRaisesTheFloor() {
        CsUsdcAttest.Mirror m = mirror(CsUsdcAttest.Mirror.MAX);
        long t = T0;
        // 257 evictions (each victim Exited for 7 days): the lowest tombstone is dropped and the floor rises to its seq
        for (int i = 0; i <= CsUsdcAttest.Mirror.TOMBS; i++) {
            int slot = i % CsUsdcAttest.Mirror.MAX;
            m.apply(status(1000 + 3 * i, 5000 + i, m.recs[slot].node, 4), t);
            t += 8 * DAY;
            m.apply(status(1001 + 3 * i, 7000 + i, node(200 + i), 0), t);
        }
        Check.isTrue(m.tombs.size() <= CsUsdcAttest.Mirror.TOMBS);
        Check.isTrue(m.floor >= 1000L);
    }

    static void testStatusAboveSevenIsNotCanonical() {
        CsUsdcAttest.Mirror m = new CsUsdcAttest.Mirror();
        Check.throwsPrefix("mismatch", () -> m.apply(status(1, 1, node(1), 8), T0));
    }

    // ---- conditions ----------------------------------------------------------------------------

    /** Relayer `me` submits `payload` for `day` against the first n relayers as attesters and a copy of n. */
    static String conditions(CsUsdcAttest.Attest a, CsUsdcAttest.Mirror m, int me, long day, String payload, int n) {
        return a.conditions(m, me, day, payload, TODAY, mask(n), n);
    }

    static void testConditionsPositiveAtTNegativeAtMajorityDecidedOnce() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        // subject 14 (id 114): every other relayer says 1111; T = 7
        for (int i = 0; i < 6; i++) {
            Check.eq("pending " + (i + 1), conditions(a, m, i, TODAY, "114:1111", 15));
        }
        Check.eq("uuuu", a.text(14, TODAY));
        Check.eq("accepted", conditions(a, m, 6, TODAY, "114:1111", 15));
        Check.eq("1111", a.text(14, TODAY));
        Check.eq(TODAY * DAY, a.okSince[14]);
        // subject 13 (id 113): negative needs a majority of 15, 8
        for (int i = 0; i < 7; i++) {
            conditions(a, m, i, TODAY - 1, "113:0uuu", 15);
        }
        Check.eq("uuuu", a.text(13, TODAY - 1));
        Check.eq("accepted", conditions(a, m, 7, TODAY - 1, "113:0uuu", 15));
        Check.eq("0uuu", a.text(13, TODAY - 1));
        // per element: a day with D false and the others undecided is a fail day, not ok
        Check.eq((TODAY - 1) * DAY, a.failSince[13]);
        Check.eq(1, a.failDays[13]);
        Check.eq(0L, a.okSince[13]);
        // a value decided once stays: later submissions of the opposite change nothing
        for (int i = 7; i < 14; i++) {
            conditions(a, m, i, TODAY, "114:0000", 15);
        }
        Check.eq("1111", a.text(14, TODAY));
        // positive and negative at the same time for another element: 7 yes and 7 no, nothing decided
        CsUsdcAttest.Attest b = new CsUsdcAttest.Attest();
        for (int i = 0; i < 7; i++) {
            conditions(b, m, i, TODAY, "113:1uuu", 15);
        }
        Check.eq("1uuu", b.text(13, TODAY));
        for (int i : new int[] {7, 8, 9, 10, 11, 12, 14}) {
            conditions(b, m, i, TODAY, "113:0uuu", 15);
        }
        Check.eq("1uuu", b.text(13, TODAY));
        // the "T" and "F" and "B" elements are independent of D
        for (int i = 0; i < 7; i++) {
            conditions(b, m, i == 13 ? 14 : i, TODAY - 1, "112:u1u1", 15);
        }
        Check.eq("u1u1", b.text(12, TODAY - 1));
    }

    static void testOwnEntryUuuuAndPayloadRules() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 3, TODAY, "103:1111", 15));
        Check.eq("pending 1", conditions(a, m, 3, TODAY, "103:uuuu,104:1111", 15));
        // sorted by id, once each, four values of 1, 0 or u, a subject of the mirror
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "104:1111,103:1111", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "104:1111,104:1111", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "104:111", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "104:11x1", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "104:11111", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "999:1111", 15));
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "0104:1111", 15));
        // a relayer that left is not a subject
        m.apply(status(99, 105, node(5), 4), T0);
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 4, TODAY, "105:1111", 15));
    }

    static void testPeriodValidatedBeforeTheSlotIsUsed() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        Check.throwsPrefix("time", () -> conditions(a, m, 1, TODAY - 2, "104:1111", 15));
        Check.throwsPrefix("time", () -> conditions(a, m, 1, TODAY + 1, "104:1111", 15));
        Check.eq(0L, a.tallies.submitted(K, TODAY - 2));
        Check.eq(0, a.tallies.elems.size());
        Check.eq("pending 1", conditions(a, m, 1, TODAY, "104:1111", 15));
        // a payload that fails its checks leaves the slot free to submit again
        Check.throwsPrefix("mismatch", () -> conditions(a, m, 2, TODAY, "104:11", 15));
        Check.eq("pending 2", conditions(a, m, 2, TODAY, "104:1111", 15));
        // one submission per relayer and period: the same list again records nothing, another is `limit`
        Check.eq("pending 2", conditions(a, m, 1, TODAY, "104:1111", 15));
        Check.throwsPrefix("limit", () -> conditions(a, m, 1, TODAY, "104:1110", 15));
        Check.throwsPrefix("limit", () -> conditions(a, m, 1, TODAY, "104:1111,105:1111", 15));
    }

    static void testConditionDivergenceTwoDaysIsRewardsOnly() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        // yesterday and today: 7 relayers say 1 for D of subject 14, relayer 13 says 0 on both days
        for (long day = TODAY - 1; day <= TODAY; day++) {
            for (int i = 0; i < 7; i++) {
                conditions(a, m, i, day, "114:1uuu", 15);
            }
        }
        Check.eq("1uuu", a.text(14, TODAY - 1));
        Check.eq("1uuu", a.text(14, TODAY));
        // relayer 13 submits 0 for yesterday (the day is decided: one divergence on that day alone is no pair), then for today
        conditions(a, m, 13, TODAY - 1, "114:0uuu", 15);
        Check.eq(0, a.diverge[13]);
        conditions(a, m, 13, TODAY, "114:0uuu", 15);
        Check.eq(1, a.diverge[13]);
        // nobody else diverged, and the decided values are untouched: rewards only
        for (int i = 0; i < 13; i++) {
            Check.eq(0, a.diverge[i]);
        }
        Check.eq("1uuu", a.text(14, TODAY));
    }

    static void testDivergenceCountedWhenTheValueIsDecidedAfterTheDissent() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        // relayer 13 dissents first on both days; the decision then forms against it: its pair is counted at the second decision
        for (long day = TODAY - 1; day <= TODAY; day++) {
            conditions(a, m, 13, day, "114:0uuu", 15);
            for (int i = 0; i < 7; i++) {
                conditions(a, m, i, day, "114:1uuu", 15);
            }
        }
        Check.eq(1, a.diverge[13]);
    }

    static void testRunsOkFailAndUndecided() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        for (int i = 0; i < 7; i++) {
            conditions(a, m, i, TODAY - 1, "114:1111", 15);
        }
        Check.eq((TODAY - 1) * DAY, a.okSince[14]);
        Check.eq(TODAY - 1, a.acceptedDay[14]);
        // an undecided day extends neither run
        conditions(a, m, 0, TODAY, "114:1uuu", 15);
        Check.eq(TODAY - 1, a.acceptedDay[14]);
        // a false element today starts the fail run and ends the ok run
        for (int i = 1; i < 9; i++) {
            conditions(a, m, i, TODAY, "114:uu0u", 15);
        }
        Check.eq("uu0u", a.text(14, TODAY));
        Check.eq(0L, a.okSince[14]);
        Check.eq(TODAY * DAY, a.failSince[14]);
        Check.eq(1, a.failDays[14]);
        Check.eq(TODAY, a.acceptedDay[14]);
    }

    static void testSlotFreeAndSubjectResetKeepWhatTheyShould() {
        CsUsdcAttest.Mirror m = mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        for (int i = 0; i < 7; i++) {
            conditions(a, m, i, TODAY, "114:1111", 15);
        }
        a.diverge[14] = 3;
        a.diverge[13] = 2;
        // a new life of slot 14: its subject state goes, what it submitted and its divergences stay
        a.reset(14);
        Check.eq("uuuu", a.text(14, TODAY));
        Check.eq(0L, a.okSince[14]);
        Check.eq(3, a.diverge[14]);
        Check.eq(127L, a.tallies.submitted(K, TODAY));
        // a freed slot loses its submissions and its divergences
        a.free(0);
        Check.eq(126L, a.tallies.submitted(K, TODAY));
        Check.eq(0, a.diverge[0]);
        Check.eq(2, a.diverge[13]);
        // every cell of the freed submitter is clear
        Check.eq(0L, a.tallies.masks(K, TODAY, 14, 0)[0] & 1L);
    }

    // ---- exact payloads --------------------------------------------------------------------------

    static byte[] h(int i) {
        return CsUsdcAttest.Enc.hash(new byte[] {(byte) i});
    }

    static void testFourHashesEvictionRejoinOnlyExisting() {
        CsUsdcAttest.Tallies t = new CsUsdcAttest.Tallies();
        String k = "participation";
        // slots 0..3 each submit their own hash; a fifth hash evicts the open hash with the fewest counted (ties: the newest)
        for (int s = 0; s < 4; s++) {
            t.submitExact(k, 5, 0, h(s), s, mask(15), 2, 30, false);
        }
        t.submitExact(k, 5, 0, h(0), 4, mask(15), 2, 30, false);                  // slot 4 backs hash 0
        Check.eq(4, t.tally(k, 5, 0).n());
        long m = t.submitExact(k, 5, 0, h(9), 5, mask(15), 2, 30, false);       // the fifth: hash 3 (newest of the ties) goes
        Check.eq(1L << 5, m);
        Check.eq(4, t.tally(k, 5, 0).n());
        Check.eq(-1, t.tally(k, 5, 0).find(CsUsdcAttest.ExactTally.words(h(3))));
        Check.eq(1L << 3, t.tally(k, 5, 0).evicted);
        // the evicted slot may only rejoin a present hash, never add a hash
        Check.eq(0L, t.submitExact(k, 5, 0, h(7), 3, mask(15), 2, 30, false));
        Check.eq(1L << 3, t.tally(k, 5, 0).evicted & ~t.tally(k, 5, 0).seen());
        Check.eq(1L | 1L << 3 | 1L << 4, t.submitExact(k, 5, 0, h(0), 3, mask(15), 2, 30, false));
        Check.eq(0L, t.tally(k, 5, 0).evicted & ~t.tally(k, 5, 0).seen());
        // the same hash again records nothing and answers the mask; another hash from a counted slot is `limit`
        Check.eq(1L | 1L << 3 | 1L << 4, t.submitExact(k, 5, 0, h(0), 0, mask(15), 2, 30, false));
        Check.throwsPrefix("limit", () -> t.submitExact(k, 5, 0, h(8), 0, mask(15), 2, 30, false));
        // a hash that is no longer open (done) is never the victim; with all four done a fifth is `limit`
        for (int i = 0; i < 4; i++) {
            t.tally(k, 5, 0).states[i] = CsUsdcAttest.ExactTally.DONE;
        }
        Check.throwsPrefix("limit", () -> t.submitExact(k, 5, 0, h(10), 6, mask(15), 2, 30, false));
        // chunk bound and period room
        Check.throwsPrefix("limit", () -> t.submitExact(k, 5, 2, h(1), 0, mask(15), 2, 30, false));
        Check.throwsPrefix("not relayer", () -> t.submitExact(k, 5, 0, h(1), 64, mask(15), 2, 30, false));
    }

    static void testPeriodsDropOldestOrRefuseWhenKeptWholeWindow() {
        CsUsdcAttest.Tallies t = new CsUsdcAttest.Tallies();
        for (long p = 10; p < 12; p++) {
            t.submitExact("x", p, 0, h(1), 0, 1L, 1, 2, true);
        }
        Check.throwsPrefix("time", () -> t.submitExact("x", 9, 0, h(1), 0, 1L, 1, 2, true));
        t.submitExact("x", 12, 0, h(1), 0, 1L, 1, 2, true);
        Check.eq(null, t.tally("x", 10, 0));
        Check.isTrue(t.tally("x", 11, 0) != null && t.tally("x", 12, 0) != null);
        CsUsdcAttest.Tallies w = new CsUsdcAttest.Tallies();
        w.submitExact("y", 1, 0, h(1), 0, 1L, 1, 1, false);
        Check.throwsPrefix("limit", () -> w.submitExact("y", 2, 0, h(1), 0, 1L, 1, 1, false));
        w.submitExact("y", 1, 0, h(2), 1, 1L, 1, 1, false);        // the same period again needs no room
    }

    // ---- participation -----------------------------------------------------------------------------

    static byte[] wallets(int from, int n) {
        byte[] k = new byte[32 * n];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(7, from + i), 0, k, 32 * i, 32);
        }
        return k;
    }

    static String list(byte[] keys) {
        StringBuilder b = new StringBuilder();
        for (int o = 0; o < keys.length; o += 32) {
            b.append(o == 0 ? "" : ",").append(CsUsdcAttest.Enc.encode(Arrays.copyOfRange(keys, o, o + 32)));
        }
        return b.toString();
    }

    /** day|chunk|count|listHash|wallets of keys (a whole list, or chunk of the list whose hash is listHash). */
    static String report(long day, int chunk, int count, byte[] listHash, byte[] keys) {
        return day + "|" + chunk + "|" + count + "|" + CsUsdcAttest.Enc.of(listHash) + "|" + list(keys);
    }

    static String report(long day, byte[] keys) {
        return report(day, 0, 1, CsUsdcAttest.Enc.hash(keys), keys);
    }

    static String participation(CsUsdcAttest.Attest a, CsUsdcAttest.Trust t, int me, long day, String payload, int n) {
        return a.participation(t, me, day, payload, TODAY, mask(n), n);
    }

    static void testParticipationDaysIndependentAndReportsOrEd() {
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        byte[] l1 = wallets(0, 3);
        byte[] l2 = wallets(10, 3);
        // day-3 report accepted at T = 7 of 15 before the day-5 one: any order
        for (int i = 0; i < 6; i++) {
            Check.eq("pending " + (i + 1), participation(a, t, i, TODAY - 3, report(TODAY - 3, l1), 15));
        }
        Check.eq(0, t.reportDayCount(TODAY));
        Check.eq("accepted", participation(a, t, 6, TODAY - 3, report(TODAY - 3, l1), 15));
        Check.eq(1, t.reportDayCount(TODAY));
        Check.eq(1, t.trusted(Keys.key(7, 1), TODAY));
        Check.eq(-1, t.trusted(Keys.key(7, 11), TODAY));
        // a second, different report of the same day from other relayers: the wallets are OR-ed, the day counts once
        for (int i = 7; i < 14; i++) {
            participation(a, t, i, TODAY - 3, report(TODAY - 3, l2), 15);
        }
        Check.eq(1, t.reportDayCount(TODAY));
        Check.eq(1, t.trusted(Keys.key(7, 11), TODAY));
        Check.eq(1, t.trusted(Keys.key(7, 1), TODAY));
        // another day, accepted later than a newer one: days are independent
        for (int i = 0; i < 7; i++) {
            participation(a, t, i, TODAY - 8, report(TODAY - 8, wallets(20, 1)), 15);
        }
        Check.eq(2, t.reportDayCount(TODAY));
        Check.eq((TODAY - 8) + "," + (TODAY - 3), t.days(TODAY));
    }

    static void testSameReportAgainReevaluatesAtTheTOfNow() {
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        String p = report(TODAY - 1, wallets(0, 2));
        for (int i = 0; i < 6; i++) {
            participation(a, t, i, TODAY - 1, p, 15);
        }
        // the same payload again from a counted slot: nothing new, and a threshold drop (n = 11: T = 6) accepts it
        Check.eq("accepted", participation(a, t, 0, TODAY - 1, p, 11));
        Check.eq(1, t.reportDayCount(TODAY));
        // another payload from the same slot for the same key is `limit`
        Check.throwsPrefix("limit", () -> participation(a, t, 1, TODAY - 1, report(TODAY - 1, wallets(5, 2)), 15));
    }

    static void testParticipationChunksFormOneSortedList() {
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        byte[] all = wallets(0, 70);
        byte[] lh = CsUsdcAttest.Enc.hash(all);
        String c0 = report(TODAY - 2, 0, 2, lh, Arrays.copyOfRange(all, 0, 64 * 32));
        String c1 = report(TODAY - 2, 1, 2, lh, Arrays.copyOfRange(all, 64 * 32, 70 * 32));
        for (int i = 0; i < 7; i++) {
            participation(a, t, i, TODAY - 2, c0, 15);
        }
        Check.eq(0, t.reportDayCount(TODAY));          // accepted chunk 0 waits for its other chunk
        Check.eq(1, a.waiting());
        for (int i = 0; i < 6; i++) {
            participation(a, t, i, TODAY - 2, c1, 15);
        }
        Check.eq("accepted", participation(a, t, 6, TODAY - 2, c1, 15));
        Check.eq(1, t.reportDayCount(TODAY));
        Check.eq(1, t.trusted(Keys.key(7, 69), TODAY));
        Check.eq(0, a.waiting());
        // chunks of two lists that do not make the listHash: `mismatch`
        byte[] other = wallets(100, 70);
        String bad1 = report(TODAY - 4, 1, 2, lh, Arrays.copyOfRange(other, 64 * 32, 70 * 32));
        String good0 = report(TODAY - 4, 0, 2, lh, Arrays.copyOfRange(all, 0, 64 * 32));
        for (int i = 0; i < 7; i++) {
            participation(a, t, i, TODAY - 4, good0, 15);
        }
        for (int i = 0; i < 6; i++) {
            participation(a, t, i, TODAY - 4, bad1, 15);
        }
        Check.throwsPrefix("mismatch", () -> participation(a, t, 6, TODAY - 4, bad1, 15));
    }

    static void testParticipationPayloadRules() {
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Trust t = new CsUsdcAttest.Trust();
        byte[] l = wallets(0, 2);
        Check.throwsPrefix("time", () -> participation(a, t, 0, TODAY, report(TODAY, l), 15));
        Check.throwsPrefix("time", () -> participation(a, t, 0, TODAY - 31, report(TODAY - 31, l), 15));
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 2, l), 15));
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 1, 0, 1, CsUsdcAttest.Enc.hash(l), wallets(0, 3)), 15));
        byte[] unsorted = new byte[64];
        System.arraycopy(Keys.key(7, 2), 0, unsorted, 0, 32);
        System.arraycopy(Keys.key(7, 1), 0, unsorted, 32, 32);
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 1, unsorted), 15));
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 1, 0, 3, CsUsdcAttest.Enc.hash(l), l), 15));
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 1, 1, 1, CsUsdcAttest.Enc.hash(l), l), 15));
        Check.throwsPrefix("mismatch", () -> participation(a, t, 0, TODAY - 1, report(TODAY - 1, 0, 2, CsUsdcAttest.Enc.hash(l), l), 15));
        // 30 days are kept whole: a new one with 30 pending is refused, an older than the window never gets there
        for (int d = 1; d <= 30; d++) {
            participation(a, t, 0, TODAY - d, report(TODAY - d, wallets(d, 1)), 15);
        }
        Check.eq(30, a.tallies.exact.size());
        // the next day's call drops the day that left the window
        a.participation(t, 0, TODAY, report(TODAY, wallets(40, 1)), TODAY + 1, mask(15), 15);
        Check.eq(30, a.tallies.exact.size());
        Check.eq(null, a.tallies.tally("participation", TODAY - 30, 0));
    }

    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcAttest.Cert.TYPES, new String[] {"RelayerStatus", "Decision"},
                new String[] {"ConditionsDay", "RelayerFlag", "Participation"});
    }
}
