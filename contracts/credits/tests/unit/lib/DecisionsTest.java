import java.util.ArrayList;
import java.util.List;
import java.util.TreeMap;

/** Pending decisions in a target (plan Task 7, spec §5.4 "Delays and caps in the target", N4, N6, L4). */
final class DecisionsTest {

    static final long DAY = 86_400_000L;
    static final long WEEK = 7 * DAY;
    static final int K_PARAM = 1;
    static final int K_ADMIT = 2;
    static final int K_BOND = 8;
    static final int K_BLOCK = 9;
    static final int K_CONFLICT = 11;
    static final int K_RESERVE = 12;
    static final long ALL = (1L << 3) - 1;     // 3 of a 3-member copy

    /** A target whose risk classes are a table by key (absent: -1, not held), recording what it applies. */
    static final class T implements CsUsdcLib.Decisions.Target {
        final TreeMap<String, Integer> risks = new TreeMap<>();
        final List<String> applied = new ArrayList<>();
        int lastN = -1;

        T risk(String key, int r) {
            risks.put(key, r);
            return this;
        }

        @Override
        public int risk(int kind, String key, String value) {
            Integer r = risks.get(key);
            return r == null ? -1 : r;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            lastN = n;
            return kind == K_BOND || kind == K_RESERVE ? CsUsdcLib.Cert.twoThirds(n) : CsUsdcLib.Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            applied.add(kind + ":" + key + "=" + value + "@" + executedAt + "/" + now);
        }
    }

    static String hx(byte[] b) {
        return CsUsdcLib.Enc.of(b);
    }

    /** A Decision certificate (proposalId, kind, seq, key, value, executedAt). */
    static CsUsdcLib.Cert dec(long proposalId, int kind, long seq, String key, String value, long executedAt) {
        String f = Long.toUnsignedString(proposalId) + "|" + kind + "|" + Long.toUnsignedString(seq) + "|"
                + hx(CsUsdcLib.Enc.text(key)) + "|" + hx(CsUsdcLib.Enc.text(value)) + "|" + Long.toUnsignedString(executedAt);
        return CsUsdcLib.Cert.parse("Decision", f, key + "|" + value, Keys.key(3, 1));
    }

    static String receive(CsUsdcLib.Decisions d, CsUsdcLib.Cert c, long now, boolean paused, T t) {
        return d.receive(c, c.payload, ALL, 3, now, paused, t);
    }

    static CsUsdcLib.Budget budget() {
        return new CsUsdcLib.Budget(50);
    }

    static void testRaisingWaits7Days() {
        T t = new T().risk("bridgeFee", CsUsdcLib.Decisions.RISK_RAISE);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        long t0 = 1_000_000L;
        Check.eq("pending " + (t0 + WEEK), receive(d, dec(1, K_PARAM, 1, "bridgeFee", "0.5", 900L), t0, false, t));
        Check.eq(0, t.applied.size());
        Check.eq(1, d.pending.size());
        Check.eq(0, d.runDue(t0 + WEEK - 1, false, t, budget()));
        Check.eq(0, t.applied.size());
        CsUsdcLib.Budget b = budget();
        Check.eq(1, d.runDue(t0 + WEEK, false, t, b));
        Check.eq(1, b.used());
        Check.eq("1:bridgeFee=0.5@900/" + (t0 + WEEK), t.applied.get(0));
        Check.eq(0, d.pending.size());
        Check.eq(0, d.runDue(t0 + 2 * WEEK, false, t, budget()));
        Check.eq(1, t.applied.size());
    }

    static void testReplacementRestarts() {
        T t = new T().risk("bridgeFee", CsUsdcLib.Decisions.RISK_RAISE).risk("swapFee", CsUsdcLib.Decisions.RISK_RAISE);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        long t0 = 5_000_000L;
        Check.eq("pending " + (t0 + WEEK), receive(d, dec(1, K_PARAM, 1, "bridgeFee", "0.5", 1L), t0, false, t));
        Check.eq("pending " + (t0 + DAY + WEEK), receive(d, dec(2, K_PARAM, 1, "swapFee", "0.002", 2L), t0 + DAY, false, t));
        // a newer decision of the same (kind, key) replaces the pending one; its 7 days restart
        Check.eq("pending " + (t0 + 3 * DAY + WEEK), receive(d, dec(3, K_PARAM, 2, "bridgeFee", "0.7", 3L), t0 + 3 * DAY, false, t));
        Check.eq(2, d.pending.size());
        Check.eq(0, d.runDue(t0 + WEEK, false, t, budget()));
        Check.eq(1, d.runDue(t0 + DAY + WEEK, false, t, budget()));
        Check.eq("1:swapFee=0.002@2/" + (t0 + DAY + WEEK), t.applied.get(0));
        Check.eq(1, d.runDue(t0 + 3 * DAY + WEEK, false, t, budget()));
        Check.eq("1:bridgeFee=0.7@3/" + (t0 + 3 * DAY + WEEK), t.applied.get(1));
        Check.eq(2, t.applied.size());
        // the replaced decision is done for good
        Check.throwsPrefix("done", () -> receive(d, dec(1, K_PARAM, 1, "bridgeFee", "0.5", 1L), t0 + 30 * DAY, false, t));
    }

    static void testLoweringAtOnce() {
        T t = new T().risk("swapFee", CsUsdcLib.Decisions.RISK_LOWER).risk("bridgeFee", CsUsdcLib.Decisions.RISK_RAISE);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.eq("applied", receive(d, dec(1, K_PARAM, 1, "swapFee", "0.0005", 11L), 100L, false, t));
        Check.eq("1:swapFee=0.0005@11/100", t.applied.get(0));
        Check.eq(0, d.pending.size());
        // a lowering of a key with a raise pending replaces it at once
        Check.eq("pending " + (200L + WEEK), receive(d, dec(2, K_PARAM, 1, "bridgeFee", "0.9", 12L), 200L, false, t));
        t.risk("bridgeFee", CsUsdcLib.Decisions.RISK_LOWER);
        Check.eq("applied", receive(d, dec(3, K_PARAM, 2, "bridgeFee", "0.01", 13L), 300L, false, t));
        Check.eq(0, d.pending.size());
        Check.eq(0, d.runDue(300L + 2 * WEEK, false, t, budget()));
        Check.eq(2, t.applied.size());
        Check.eq("1:bridgeFee=0.01@13/300", t.applied.get(1));
        // RISK_NOW applies at once too (admissions, bond, minDeposit...)
        t.risk("1.2.0", CsUsdcLib.Decisions.RISK_NOW);
        Check.eq("applied", receive(d, dec(4, K_ADMIT, 1, "1.2.0", "", 14L), 400L, false, t));
        Check.eq("2:1.2.0=@14/400", t.applied.get(2));
    }

    /** §5.4: while paused only risk-lowering decisions, the block (N6) and the conflict apply; the others wait. */
    static void testPausedOnlyLoweringConflictAndBlock() {
        T t = new T().risk("swapFee", CsUsdcLib.Decisions.RISK_LOWER).risk("bridgeFee", CsUsdcLib.Decisions.RISK_RAISE)
                .risk("7", CsUsdcLib.Decisions.RISK_NOW).risk("bondAmount", CsUsdcLib.Decisions.RISK_NOW)
                .risk("", CsUsdcLib.Decisions.RISK_RAISE);       // even a target that called the block raising
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        long t0 = 10_000L;
        Check.eq("applied", receive(d, dec(1, K_PARAM, 1, "swapFee", "0.0005", 1L), t0, true, t));
        Check.eq("applied", receive(d, dec(2, K_BLOCK, 1, "", "", 2L), t0, true, t));
        Check.eq("applied", receive(d, dec(3, K_CONFLICT, 1, "7", "0x" + "ab".repeat(32), 3L), t0, true, t));
        Check.eq(3, t.applied.size());
        Check.eq("9:=@2/" + t0, t.applied.get(1));
        // an immediate kind other than block and conflict waits for the unpause, a raise its 7 days as well
        Check.eq("pending " + t0, receive(d, dec(4, K_BOND, 1, "bondAmount", "120000", 4L), t0, true, t));
        Check.eq("pending " + (t0 + WEEK), receive(d, dec(5, K_PARAM, 1, "bridgeFee", "0.5", 5L), t0, true, t));
        Check.eq(0, d.runDue(t0 + 2 * WEEK, true, t, budget()));
        Check.eq(3, t.applied.size());
        Check.eq(2, d.runDue(t0 + 2 * WEEK, false, t, budget()));
        Check.eq("8:bondAmount=120000@4/" + (t0 + 2 * WEEK), t.applied.get(3));
        Check.eq("1:bridgeFee=0.5@5/" + (t0 + 2 * WEEK), t.applied.get(4));
        // the block is immediate also when not paused, whatever the target's table says
        Check.eq("applied", receive(d, dec(6, K_BLOCK, 2, "", "", 6L), t0, false, t));
    }

    /** L4: a key the target does not hold is refused (`state`) and nothing is recorded. */
    static void testUnknownKeyRefused() {
        T t = new T();
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.throwsPrefix("state", () -> receive(d, dec(1, K_PARAM, 1, "bondAmount", "1", 1L), 10L, false, t));
        Check.eq(0, t.applied.size());
        Check.eq(0, d.pending.size());
        t.risk("bondAmount", CsUsdcLib.Decisions.RISK_RAISE);
        Check.eq("pending " + (20L + WEEK), receive(d, dec(1, K_PARAM, 1, "bondAmount", "1", 1L), 20L, false, t));

        // the payload is bound to keyHash and valueHash; another type is not a decision
        CsUsdcLib.Cert c = dec(2, K_PARAM, 2, "bondAmount", "1", 1L);
        Check.throwsPrefix("mismatch", () -> d.receive(c, "bondAmount|2", ALL, 3, 30L, false, t));
        Check.throwsPrefix("mismatch", () -> d.receive(c, "bondAmount", ALL, 3, 30L, false, t));
        String f = "2|1|2|" + hx(CsUsdcLib.Enc.text("bondAmount")) + "|" + hx(CsUsdcLib.Enc.text("1")) + "|1";
        CsUsdcLib.Cert swapped = CsUsdcLib.Cert.parse("Decision", f, "1|bondAmount", Keys.key(3, 1));
        Check.throwsPrefix("mismatch", () -> d.receive(swapped, swapped.payload, ALL, 3, 30L, false, t));
        CsUsdcLib.Cert vo = CsUsdcLib.Cert.parse("VoteOutcome", "1|2|1|3", "", Keys.key(3, 1));
        Check.throwsPrefix("state", () -> d.receive(vo, "", ALL, 3, 30L, false, t));
        Check.eq(1, d.pending.size());
    }

    static void testOlderSeqDone() {
        T t = new T().risk("swapFee", CsUsdcLib.Decisions.RISK_LOWER);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.eq("applied", receive(d, dec(10, K_PARAM, 5, "swapFee", "0.001", 1L), 10L, false, t));
        Check.throwsPrefix("done", () -> receive(d, dec(10, K_PARAM, 5, "swapFee", "0.001", 1L), 11L, false, t));
        Check.throwsPrefix("done", () -> receive(d, dec(9, K_PARAM, 4, "swapFee", "0.002", 1L), 11L, false, t));
        Check.eq("applied", receive(d, dec(11, K_PARAM, 6, "swapFee", "0.003", 2L), 12L, false, t));
        // seq is per (kind, key): another key, or the same key text of another kind, starts afresh
        t.risk("bridgeFee", CsUsdcLib.Decisions.RISK_LOWER);
        Check.eq("applied", receive(d, dec(12, K_PARAM, 1, "bridgeFee", "0.01", 3L), 13L, false, t));
        Check.eq("applied", receive(d, dec(13, K_RESERVE, 1, "swapFee", "x", 4L), 13L, false, t));
        Check.eq(4, t.applied.size());
    }

    static void testSixteenPendingThenLimit() {
        T t = new T();
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        for (int i = 0; i < 17; i++) {
            t.risk("k" + i, CsUsdcLib.Decisions.RISK_RAISE);
        }
        for (int i = 0; i < 16; i++) {
            Check.eq("pending " + (100L + i + WEEK), receive(d, dec(i, K_PARAM, 1, "k" + i, "1", i), 100L + i, false, t));
        }
        Check.eq(16, d.pending.size());
        Check.throwsPrefix("limit", () -> receive(d, dec(16, K_PARAM, 1, "k16", "1", 16L), 200L, false, t));
        Check.eq(16, d.pending.size());
        // a replacement takes no new slot; a lowering needs none
        Check.eq("pending " + (300L + WEEK), receive(d, dec(17, K_PARAM, 2, "k3", "2", 17L), 300L, false, t));
        t.risk("k16", CsUsdcLib.Decisions.RISK_LOWER);
        Check.eq("applied", receive(d, dec(18, K_PARAM, 1, "k16", "1", 18L), 300L, false, t));
        Check.eq(16, d.pending.size());
        // the lazy budget bounds the work: charged before each change, never exceeded
        CsUsdcLib.Budget b = new CsUsdcLib.Budget(5);
        Check.eq(5, d.runDue(400L + 2 * WEEK, false, t, b));
        Check.eq(5, b.used());
        Check.eq(11, d.pending.size());
        Check.eq(0, d.runDue(400L + 2 * WEEK, false, t, b));
        Check.eq(11, d.runDue(400L + 2 * WEEK, false, t, budget()));
        Check.eq(0, d.pending.size());
        Check.eq(17, t.applied.size());
    }

    /** N4: the threshold comes from the target for (kind, key) and the member count it is given. */
    static void testThresholdFromMemberCount() {
        T t = new T().risk("bondAmount", CsUsdcLib.Decisions.RISK_NOW).risk("bridgeFee", CsUsdcLib.Decisions.RISK_LOWER);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        // N = 6: two thirds = 4, majority = 4
        Check.throwsPrefix("signature", () -> d.receive(dec(1, K_BOND, 1, "bondAmount", "1", 1L), "bondAmount|1",
                0b000111L, 6, 10L, false, t));
        Check.eq(6, t.lastN);
        Check.eq("applied", d.receive(dec(1, K_BOND, 1, "bondAmount", "1", 1L), "bondAmount|1", 0b001111L, 6, 10L, false, t));
        // N = 64: two thirds = 43, majority = 33
        long m42 = (1L << 42) - 1;
        Check.throwsPrefix("signature", () -> d.receive(dec(2, K_BOND, 2, "bondAmount", "2", 2L), "bondAmount|2",
                m42, 64, 10L, false, t));
        Check.eq(64, t.lastN);
        Check.eq("applied", d.receive(dec(2, K_BOND, 2, "bondAmount", "2", 2L), "bondAmount|2", m42 | 1L << 42, 64, 10L, false, t));
        Check.throwsPrefix("signature", () -> d.receive(dec(3, K_PARAM, 1, "bridgeFee", "0.1", 3L), "bridgeFee|0.1",
                (1L << 32) - 1, 64, 10L, false, t));
        Check.eq("applied", d.receive(dec(3, K_PARAM, 1, "bridgeFee", "0.1", 3L), "bridgeFee|0.1", (1L << 33) - 1, 64, 10L, false, t));
        Check.eq(3, t.applied.size());
    }

    /**
     * The (kind, key) seq table is bounded without eviction (Task 7 security review): a full table refuses a
     * new subject with `limit` (nothing recorded, relayable again), never `done`; known subjects keep
     * working whatever their executedAt, and a replay is still `done`.
     */
    static void testSeqTableFullRefusesNewSubjectsNeverCensors() {
        T t = new T();
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        int max = CsUsdcLib.Decisions.MAX_SUBJECTS;
        for (int i = 0; i < max; i++) {
            t.risk("k" + i, CsUsdcLib.Decisions.RISK_LOWER);
            Check.eq("applied", receive(d, dec(i, K_PARAM, 1, "k" + i, "1", 1_000_000L + i), 10L, false, t));
        }
        Check.eq(max, d.seqs.last.size());
        t.risk("new", CsUsdcLib.Decisions.RISK_LOWER);
        Check.throwsPrefix("limit", () -> receive(d, dec(900, K_PARAM, 1, "new", "1", 5L), 20L, false, t));
        Check.throwsPrefix("limit", () -> receive(d, dec(901, K_PARAM, 1, "new", "1", 3_000_000L), 20L, false, t));
        Check.eq(max, d.seqs.last.size());
        Check.eq(max, t.applied.size());
        // a known subject: a newer seq applies even with an executedAt older than every other subject's
        Check.eq("applied", receive(d, dec(902, K_PARAM, 2, "k0", "2", 1L), 20L, false, t));
        // replays stay done
        Check.throwsPrefix("done", () -> receive(d, dec(902, K_PARAM, 2, "k0", "2", 1L), 30L, false, t));
        Check.throwsPrefix("done", () -> receive(d, dec(0, K_PARAM, 1, "k0", "1", 1_000_000L), 30L, false, t));
        Check.throwsPrefix("done", () -> receive(d, dec(5, K_PARAM, 1, "k5", "1", 1_000_005L), 30L, false, t));
        // a pending decision keeps its subject: its replacement still works when the table is full
        t.risk("k7", CsUsdcLib.Decisions.RISK_RAISE);
        Check.eq("pending " + (40L + WEEK), receive(d, dec(903, K_PARAM, 2, "k7", "x", 2L), 40L, false, t));
        Check.eq("pending " + (50L + WEEK), receive(d, dec(904, K_PARAM, 3, "k7", "y", 3L), 50L, false, t));
        Check.eq(1, d.runDue(50L + WEEK, false, t, budget()));
        Check.eq("1:k7=y@3/" + (50L + WEEK), t.applied.get(max + 1));
    }

    /** Below the bound, a new subject is accepted whatever its executedAt (no executedAt rule at all). */
    static void testOldExecutedAtNeverRefused() {
        T t = new T().risk("a", CsUsdcLib.Decisions.RISK_LOWER).risk("b", CsUsdcLib.Decisions.RISK_LOWER);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.eq("applied", receive(d, dec(2, K_PARAM, 1, "a", "1", 9_000L), 10L, false, t));
        Check.eq("applied", receive(d, dec(1, K_PARAM, 1, "b", "1", 1L), 10L, false, t));
        Check.eq("applied", receive(d, dec(0, K_PARAM, 1, "b0", "1", 0L), 10L, false, t.risk("b0", 0)));
    }

    /** Fix round 1: key ≤ 80 and value ≤ MAX_VALUE characters, refused `mismatch` before any change. */
    static void testKeyAndValueBounded() {
        T t = new T();
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        String k80 = "k".repeat(80);
        String v = "v".repeat(CsUsdcLib.Decisions.MAX_VALUE);
        Check.eq(1280, CsUsdcLib.Decisions.MAX_VALUE);   // Task 18: 64 voidShortfall ids of 19 digits, 1,279 characters
        t.risk(k80, CsUsdcLib.Decisions.RISK_LOWER).risk("k".repeat(81), CsUsdcLib.Decisions.RISK_LOWER)
                .risk("r", CsUsdcLib.Decisions.RISK_RAISE);
        Check.eq("applied", receive(d, dec(1, K_PARAM, 1, k80, "1", 1L), 10L, false, t));
        Check.throwsPrefix("mismatch", () -> receive(d, dec(2, K_PARAM, 1, "k".repeat(81), "1", 1L), 10L, false, t));
        Check.eq("pending " + (10L + WEEK), receive(d, dec(3, K_PARAM, 1, "r", v, 1L), 10L, false, t));
        Check.throwsPrefix("mismatch", () -> receive(d, dec(4, K_PARAM, 2, "r", v + "v", 1L), 10L, false, t));
        // the block too: its key is bounded before anything is recorded
        t.risk("k".repeat(81), CsUsdcLib.Decisions.RISK_NOW);
        Check.throwsPrefix("mismatch", () -> receive(d, dec(5, K_BLOCK, 1, "k".repeat(81), "", 1L), 10L, false, t));
        Check.eq(2, d.seqs.last.size());
        Check.eq(1, d.pending.size());
        Check.eq(1, t.applied.size());
    }

    /** Fix round 1: the block goes through Target.risk; -1 (a target that holds no block) is refused, only the class is forced. */
    static void testBlockHonoursNotHeld() {
        T t = new T();
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.throwsPrefix("state", () -> receive(d, dec(1, K_BLOCK, 1, "", "", 1L), 10L, false, t));
        Check.throwsPrefix("state", () -> receive(d, dec(1, K_BLOCK, 1, "junk", "", 1L), 10L, true, t));
        Check.eq(0, d.seqs.last.size());
        Check.eq(0, t.applied.size());
        t.risk("", CsUsdcLib.Decisions.RISK_RAISE);
        Check.eq("applied", receive(d, dec(1, K_BLOCK, 1, "", "", 1L), 10L, true, t));
    }

    /** Fix round 1: an allowed entry (a conflict the target classed as raising) that becomes due during a pause applies then. */
    static void testRunDueWhilePausedAppliesAllowed() {
        T t = new T().risk("7", CsUsdcLib.Decisions.RISK_RAISE).risk("bridgeFee", CsUsdcLib.Decisions.RISK_RAISE);
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        Check.eq("pending " + (100L + WEEK), receive(d, dec(1, K_CONFLICT, 1, "7", "0x" + "ab".repeat(32), 1L), 100L, false, t));
        Check.eq("pending " + (100L + WEEK), receive(d, dec(2, K_PARAM, 1, "bridgeFee", "0.5", 2L), 100L, false, t));
        Check.eq(0, d.runDue(100L + WEEK - 1, true, t, budget()));
        CsUsdcLib.Budget b = budget();
        Check.eq(1, d.runDue(100L + WEEK, true, t, b));
        Check.eq(1, b.used());
        Check.eq("11:7=0x" + "ab".repeat(32) + "@1/" + (100L + WEEK), t.applied.get(0));
        Check.eq(1, d.pending.size());
        Check.eq(1, d.runDue(100L + WEEK, false, t, budget()));
    }
    static final long HOUR = 3_600_000L;
    static final long IDLE = 14 * DAY + HOUR;
    static final long T0 = 100 * DAY;

    /** Fills the table with 256 applied subjects (k0..k255, applied at T0 + i) and returns the target. */
    static T fill(CsUsdcLib.Decisions d) {
        T t = new T();
        for (int i = 0; i < CsUsdcLib.Decisions.MAX_SUBJECTS; i++) {
            t.risk("k" + i, CsUsdcLib.Decisions.RISK_LOWER);
            Check.eq("applied", receive(d, dec(i, K_PARAM, 1, "k" + i, "1", T0 + i - 1000), T0 + i, false, t));
        }
        Check.eq(CsUsdcLib.Decisions.MAX_SUBJECTS, d.seqs.last.size());
        return t;
    }

    /** Task 32 ruling: an applied subject idle 14 d + 1 h makes room; before that a new subject is `limit`. */
    static void testAgedAppliedSubjectIsEvictedForANewOne() {
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        T t = fill(d);
        t.risk("new", CsUsdcLib.Decisions.RISK_LOWER).risk("new2", CsUsdcLib.Decisions.RISK_LOWER);
        long edge = T0 + IDLE;                       // k0 was applied at T0
        Check.throwsPrefix("limit", () -> receive(d, dec(900, K_PARAM, 1, "new", "1", edge - 5), edge - 1, false, t));
        Check.eq(CsUsdcLib.Decisions.MAX_SUBJECTS, d.seqs.last.size());
        Check.eq("applied", receive(d, dec(900, K_PARAM, 1, "new", "1", edge - 5), edge, false, t));
        Check.eq(CsUsdcLib.Decisions.MAX_SUBJECTS, d.seqs.last.size());
        Check.isTrue(!d.seqs.last.containsKey("1:k0"));              // the oldest went
        Check.isTrue(d.seqs.last.containsKey("1:k1") && d.seqs.last.containsKey("1:new"));
        // k1 became idle 1 ms later: the next new subject takes its place, never a younger one
        Check.eq("applied", receive(d, dec(901, K_PARAM, 1, "new2", "1", edge - 4), edge + 1, false, t));
        Check.isTrue(!d.seqs.last.containsKey("1:k1") && d.seqs.last.containsKey("1:k2"));
        Check.throwsPrefix("limit", () -> receive(d, dec(902, K_PARAM, 1, "new3", "1", edge), edge + 1, false, t.risk("new3", 0)));
        Check.eq(CsUsdcLib.Decisions.MAX_SUBJECTS, d.seqs.at.size());
    }

    /** The replay of an evicted subject's certificate is `done` by its age; a certificate of a later seq is not. */
    static void testReplayOfAnEvictedSubjectIsDone() {
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        T t = fill(d);
        t.risk("new", CsUsdcLib.Decisions.RISK_LOWER);
        long now = T0 + IDLE;
        Check.eq("applied", receive(d, dec(900, K_PARAM, 1, "new", "1", now - 5), now, false, t));
        Check.isTrue(!d.seqs.last.containsKey("1:k0"));
        int applied = t.applied.size();
        Check.throwsPrefix("done", () -> receive(d, dec(0, K_PARAM, 1, "k0", "1", T0 - 1000), now + 10, false, t));
        // the age rule is 14 days to the millisecond, unsigned
        Check.throwsPrefix("done", () -> receive(d, dec(0, K_PARAM, 1, "k0", "1", now + 10 - 14 * DAY), now + 10, false, t));
        Check.eq(applied, t.applied.size());
        Check.eq("applied", receive(d, dec(1000, K_PARAM, 2, "k0", "2", now + 10 - 14 * DAY + 1), now + 10, false, t));
        // and an executedAt more than an hour ahead is `time`, even for a known subject
        Check.throwsPrefix("time", () -> receive(d, dec(1001, K_PARAM, 3, "k0", "3", now + 10 + HOUR + 1), now + 10, false, t));
        Check.eq("applied", receive(d, dec(1001, K_PARAM, 3, "k0", "3", now + 10 + HOUR), now + 10, false, t));
    }

    /** A pending subject is never evicted, whatever its age; the oldest applied one goes instead. */
    static void testPendingSubjectIsNeverEvicted() {
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        T t = new T().risk("p", CsUsdcLib.Decisions.RISK_RAISE);
        Check.eq("pending " + (T0 + WEEK), receive(d, dec(1, K_PARAM, 1, "p", "1", T0 - 5), T0, false, t));
        Check.eq(Long.MAX_VALUE, (long) d.seqs.at.get("1:p"));            // pending: never idle
        for (int i = 1; i < CsUsdcLib.Decisions.MAX_SUBJECTS; i++) {
            t.risk("k" + i, CsUsdcLib.Decisions.RISK_LOWER);
            Check.eq("applied", receive(d, dec(10 + i, K_PARAM, 1, "k" + i, "1", T0 + i - 1000), T0 + i, false, t));
        }
        Check.eq(CsUsdcLib.Decisions.MAX_SUBJECTS, d.seqs.last.size());
        t.risk("new", CsUsdcLib.Decisions.RISK_LOWER);
        long now = T0 + 20 * DAY;                    // nobody ran runDue: p is still pending though 20 days old
        Check.eq("applied", receive(d, dec(900, K_PARAM, 1, "new", "1", now - 5), now, false, t));
        Check.isTrue(d.seqs.last.containsKey("1:p"));
        Check.isTrue(!d.seqs.last.containsKey("1:k1"));
        Check.eq(1, d.pending.size());
        // once applied (7 days after the arrival of the raise) it ages from its application
        Check.eq(1, d.runDue(now, false, t, budget()));
        Check.eq(now, (long) d.seqs.at.get("1:p"));
    }

    /** Seqs compare unsigned (Cert.parse keeps a Decision's uint64 below 2^63, but the table must not rely on it). */
    static void testSeqIsUnsigned() {
        CsUsdcLib.Seqs q = new CsUsdcLib.Seqs(4);
        q.set("a", 5);
        Check.isTrue(q.newer("a", Long.MIN_VALUE));                 // 2^63 is above 5
        q.set("a", Long.MIN_VALUE);
        Check.isTrue(!q.newer("a", 7));
        Check.isTrue(q.newer("a", -1L));                            // 2^64 - 1
        Check.isTrue(!q.newer("a", Long.MIN_VALUE + 5 - 5));
    }
}
