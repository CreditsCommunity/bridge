import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Random;

/** Attestation engine (§5.8, plan Decisions 9-10): CsUsdcBridge.Attest driven without an executor. */
final class AttestTest {

    static final String P = CsUsdcBridge.K_PARTICIPATION;
    static final String C = CsUsdcBridge.K_CONDITIONS;
    static final String V = CsUsdcBridge.K_VAULT;

    static byte[] h(int i) {
        byte[] b = new byte[32];
        b[0] = (byte) (i >> 8);
        b[31] = (byte) i;
        b[7] = 0x5a;
        return b;
    }

    static long slots(int from, int to) {
        long m = 0L;
        for (int i = from; i < to; i++) {
            m |= 1L << i;
        }
        return m;
    }

    static boolean positive(long votes, long attesters) {
        return CsUsdcBridge.Attest.accepted(votes, attesters, -1, false, true);
    }

    static boolean negative(long votes, long attesters) {
        return CsUsdcBridge.Attest.accepted(votes, attesters, -1, false, false);
    }

    static void testExactAcceptedAtThresholdOnly() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long active = slots(0, 7);                  // N = 7, T = 4
        long m = 0L;
        for (int s = 0; s < 3; s++) {
            m = a.submitExact(P, 100, 0, h(1), s, active);
            Check.isTrue(!positive(m, active), "accepted below T with " + (s + 1));
        }
        m = a.submitExact(P, 100, 0, h(1), 3, active);
        Check.eq(slots(0, 4), m);
        Check.isTrue(positive(m, active), "not accepted at T");
        // the brief's signature: every submitter counted
        CsUsdcBridge.Attest b = new CsUsdcBridge.Attest();
        Check.eq(1L, b.submitExact(P, 100, 0, h(1), 0));
        // Bootstrap: more than half of the applicants (4 applicants: 3 needed)
        long applied = slots(0, 4);
        Check.isTrue(!CsUsdcBridge.Attest.accepted(slots(0, 2), applied, -1, true, true));
        Check.isTrue(CsUsdcBridge.Attest.accepted(slots(0, 3), applied, -1, true, true));
        // ... other than the subject: subject slot 0, others 1-3, 2 of them are a majority
        Check.isTrue(CsUsdcBridge.Attest.accepted(slots(1, 3), applied, 0, true, true));
        Check.isTrue(!CsUsdcBridge.Attest.accepted(slots(1, 2), applied, 0, true, true));
        // 3 applicants: unanimity of the two others
        long three = slots(0, 3);
        Check.isTrue(!CsUsdcBridge.Attest.accepted(slots(1, 2), three, 0, true, true));
        Check.isTrue(CsUsdcBridge.Attest.accepted(slots(1, 3), three, 0, true, true));
        // N = 1: T = 2, nothing is accepted
        Check.isTrue(!positive(1L, 1L));
        // Bootstrap quorum (fix round 1): fewer than 3 applicants accept nothing, and 2 votes at least
        Check.isTrue(!CsUsdcBridge.Attest.accepted(1L, 1L, -1, true, true), "1 applicant alone");
        Check.isTrue(!CsUsdcBridge.Attest.accepted(3L, 3L, -1, true, true), "2 applicants, both");
        Check.isTrue(!CsUsdcBridge.Attest.accepted(2L, 3L, 0, true, true), "2 applicants, the other one");
        Check.isTrue(!CsUsdcBridge.Attest.accepted(2L, 3L, 0, true, false), "negative too");
        Check.isTrue(CsUsdcBridge.Attest.accepted(slots(0, 2), three, -1, true, true), "3 applicants, 2 votes");
        Check.isTrue(!CsUsdcBridge.Attest.accepted(1L, slots(0, 1) | 1L, -1, true, true));
    }

    static void testOneSubmissionPerSlot() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        a.submitExact(P, 100, 0, h(1), 5, all);
        // Task 9 fix 1: the same hash again records nothing and returns the mask (re-evaluated)
        Check.eq(1L << 5, a.submitExact(P, 100, 0, h(1), 5, all));
        Check.throwsPrefix("limit", () -> a.submitExact(P, 100, 0, h(2), 5, all));
        Check.eq(1L << 5, a.maskOf(P, 100, 0, h(1)));
        Check.eq(0L, a.maskOf(P, 100, 0, h(2)));
        // another chunk and another period are other keys
        Check.eq(1L << 5, a.submitExact(P, 100, 1, h(2), 5, all));
        Check.eq(1L << 5, a.submitExact(P, 101, 0, h(1), 5, all));
        // chunk and slot bounds
        Check.throwsPrefix("limit", () -> a.submitExact(P, 100, 2, h(1), 6, all));
        Check.throwsPrefix("limit", () -> a.submitExact(V, 7, 1, h(1), 6, all));
        Check.throwsPrefix("limit", () -> a.submitExact(P, 100, -1, h(1), 6, all));
        Check.throwsPrefix("not relayer", () -> a.submitExact(P, 100, 0, h(1), 64, all));
        // elements: once per (kind, period)
        a.submitElements(C, 50, 3, new long[] {1}, new int[][] {{1, 1, 1}});
        Check.throwsPrefix("limit", () -> a.submitElements(C, 50, 3, new long[] {2}, new int[][] {{0, 0, 0}}));
        a.submitElements(C, 51, 3, new long[] {2}, new int[][] {{0, 0, 0}});
    }

    static void testFifthPayloadEvictsWeakest() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = slots(0, 16);
        for (int s = 0; s < 3; s++) {
            a.submitExact(P, 100, 0, h(1), s, all);
        }
        a.submitExact(P, 100, 0, h(2), 3, all);
        a.submitExact(P, 100, 0, h(2), 4, all);
        a.submitExact(P, 100, 0, h(3), 5, all);
        a.submitExact(P, 100, 0, h(4), 6, all);
        Check.eq(4, a.hashes(P, 100, 0));
        // h3 and h4 have one submitter each: the newest (h4) goes
        Check.eq(1L << 7, a.submitExact(P, 100, 0, h(5), 7, all));
        Check.eq(4, a.hashes(P, 100, 0));
        Check.eq(0L, a.maskOf(P, 100, 0, h(4)));
        Check.eq(1L << 5, a.maskOf(P, 100, 0, h(3)));
        Check.eq(slots(0, 3), a.maskOf(P, 100, 0, h(1)));
        Check.eq(CsUsdcBridge.Attest.SLOT_EVICTED, a.slotState(P, 100, 0, 6));
        // the evicted submitter may not add a hash (nothing recorded, 0), only rejoin a present one
        Check.eq(0L, a.submitExact(P, 100, 0, h(4), 6, all));
        Check.eq(0L, a.maskOf(P, 100, 0, h(4)));
        Check.eq(slots(5, 7), a.submitExact(P, 100, 0, h(3), 6, all));
        Check.eq(CsUsdcBridge.Attest.SLOT_COUNTED, a.slotState(P, 100, 0, 6));
        Check.eq(CsUsdcBridge.Attest.SLOT_NONE, a.slotState(P, 100, 0, 9));
        // only counted submitters weigh: h2's slots are not counted, so h2 goes
        long counted = all & ~slots(3, 5);
        a.submitExact(P, 100, 0, h(6), 8, counted);
        Check.eq(0L, a.maskOf(P, 100, 0, h(2)));
        Check.eq(1L << 8, a.maskOf(P, 100, 0, h(6)));
        Check.eq(slots(3, 5) | (1L << 6), a.tally(P, 100, 0).evicted);
        // an accepted hash is never evicted; with none OPEN a new hash is refused
        CsUsdcBridge.Tally t = a.tally(P, 100, 0);
        Arrays.fill(t.states, CsUsdcBridge.Tally.DONE);
        Check.throwsPrefix("limit", () -> a.submitExact(P, 100, 0, h(7), 10, all));
        Check.eq(slots(0, 3) | (1L << 11), a.submitExact(P, 100, 0, h(1), 11, all));
    }

    static void testOnlyTwoPeriodsKept() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        // ordinary kinds: the oldest period is dropped, an older one is refused
        a.submitExact(V, 10, 0, h(1), 0, all);
        a.submitExact(V, 11, 0, h(1), 0, all);
        a.submitExact(V, 12, 0, h(1), 1, all);
        Check.eq(0L, a.maskOf(V, 10, 0, h(1)));
        Check.eq(1L, a.maskOf(V, 11, 0, h(1)));
        Check.eq(2L, a.maskOf(V, 12, 0, h(1)));
        Check.throwsPrefix("time", () -> a.submitExact(V, 9, 0, h(1), 2, all));
        Check.eq(2, a.periods(V));
        // participation (fix round 1): no day evicts another; at most the 30 days of the window
        for (int day = 0; day < CsUsdcBridge.TRUST_WINDOW; day++) {
            a.submitExact(P, 100 + day, 0, h(1), day % 3, all);
        }
        Check.eq(CsUsdcBridge.TRUST_WINDOW, a.periods(P));
        Check.throwsPrefix("limit", () -> a.submitExact(P, 50, 0, h(1), 5, all));
        Check.eq(1L, a.maskOf(P, 100, 0, h(1)));
        a.removeBefore(P, 101);
        Check.eq(CsUsdcBridge.TRUST_WINDOW - 1, a.periods(P));
        a.submitExact(P, 50, 0, h(1), 5, all);
        // elements: the same 2 periods, the oldest dropped
        a.submitElements(C, 50, 0, new long[] {1}, new int[][] {{1, 1, 1}});
        a.submitElements(C, 51, 0, new long[] {1}, new int[][] {{1, 1, 1}});
        a.submitElements(C, 52, 0, new long[] {1}, new int[][] {{1, 1, 1}});
        Check.eq(0L, a.masks(C, 50, 1, 0)[0]);
        Check.eq(1L, a.masks(C, 51, 1, 0)[0]);
        Check.throwsPrefix("time", () -> a.submitElements(C, 49, 1, new long[] {1}, new int[][] {{1, 1, 1}}));
    }

    static void testElementsPositiveAtT_NegativeAtMajority() {
        // N = 16: T = 7, a majority is 9 (> 8). Below 14 relayers T equals the majority.
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long active = slots(0, 16);
        Check.eq(7, CsUsdcBridge.Registry.threshold(16));
        for (int s = 0; s < 7; s++) {
            a.submitElements(C, 50, s, new long[] {20}, new int[][] {{1, 0, -1}});
        }
        long[] d = a.masks(C, 50, 20, 0);
        Check.eq(slots(0, 7), d[0]);
        Check.eq(0L, d[1]);
        Check.isTrue(positive(d[0], active), "7 yes: true");
        long[] t = a.masks(C, 50, 20, 1);
        Check.eq(slots(0, 7), t[1]);
        Check.isTrue(!negative(t[1], active), "7 no: not false");
        a.submitElements(C, 50, 7, new long[] {20}, new int[][] {{-1, 0, -1}});
        Check.isTrue(!negative(a.masks(C, 50, 20, 1)[1], active), "8 no: not false");
        a.submitElements(C, 50, 8, new long[] {20}, new int[][] {{-1, 0, -1}});
        Check.isTrue(negative(a.masks(C, 50, 20, 1)[1], active), "9 no: false");
        // N = 13: T = 7 is also the majority
        long thirteen = slots(0, 13);
        Check.isTrue(!negative(slots(0, 6), thirteen));
        Check.isTrue(negative(slots(0, 7), thirteen));
        Check.isTrue(positive(slots(0, 7), thirteen));
        Check.isTrue(!positive(slots(0, 6), thirteen));
        // bad element values
        Check.throwsPrefix("mismatch", () -> a.submitElements(C, 50, 9, new long[] {20}, new int[][] {{2, 0, 0}}));
        Check.throwsPrefix("mismatch", () -> a.submitElements(C, 50, 9, new long[] {20}, new int[][] {{1, 0}}));
        Check.throwsPrefix("mismatch", () -> a.submitElements(C, 50, 9, new long[] {64}, new int[][] {{1, 0, 0}}));
    }

    static void testUnknownSetsNothing() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        a.submitElements(C, 50, 4, new long[] {1, 2}, new int[][] {{-1, -1, -1}, {-1, 1, -1}});
        for (int i = 0; i < 3; i++) {
            Check.eq(0L, a.masks(C, 50, 1, i)[0]);
            Check.eq(0L, a.masks(C, 50, 1, i)[1]);
        }
        Check.eq(1L << 4, a.masks(C, 50, 2, 1)[0]);
        Check.eq(0L, a.masks(C, 50, 2, 0)[0] | a.masks(C, 50, 2, 0)[1]);
        Check.eq(0L, a.masks(C, 77, 2, 1)[0]);         // no tally for that period
        Check.eq(1L << 4, a.submitted(C, 50));
        Check.throwsPrefix("limit", () -> a.submitElements(C, 50, 4, new long[] {1}, new int[][] {{1, 1, 1}}));
    }

    static void testInactiveSubmittersNotCounted() {
        long active = slots(0, 4);                  // N = 4, T = 3
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        for (int s = 4; s < 10; s++) {
            a.submitElements(C, 50, s, new long[] {30}, new int[][] {{1, 0, 1}});
        }
        Check.isTrue(!positive(a.masks(C, 50, 30, 0)[0], active));
        Check.isTrue(!negative(a.masks(C, 50, 30, 1)[1], active));
        a.submitElements(C, 50, 0, new long[] {30}, new int[][] {{1, 0, 1}});
        a.submitElements(C, 50, 1, new long[] {30}, new int[][] {{1, 0, 1}});
        Check.isTrue(!positive(a.masks(C, 50, 30, 0)[0], active));
        a.submitElements(C, 50, 2, new long[] {30}, new int[][] {{1, 0, 1}});
        Check.isTrue(positive(a.masks(C, 50, 30, 0)[0], active));
        Check.isTrue(negative(a.masks(C, 50, 30, 1)[1], active));
        // exact payloads: 6 inactive submitters are not T
        for (int s = 4; s < 10; s++) {
            Check.isTrue(!positive(a.submitExact(P, 100, 0, h(1), s, active), active));
        }
        a.submitExact(P, 100, 0, h(1), 0, active);
        a.submitExact(P, 100, 0, h(1), 1, active);
        Check.isTrue(positive(a.submitExact(P, 100, 0, h(1), 2, active), active));
    }

    static void testDecideOnceAndClearSlot() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        a.submitElements(C, 50, 0, new long[] {3}, new int[][] {{1, 1, 1}});
        Check.eq(0, a.decided(C, 50, 3, 0));
        a.decide(C, 50, 3, 0, CsUsdcBridge.Attest.YES);
        Check.eq(CsUsdcBridge.Attest.YES, a.decided(C, 50, 3, 0));
        a.submitExact(P, 100, 0, h(1), 3, -1L);
        a.submitExact(P, 100, 0, h(1), 0, -1L);
        // slot 3 reused: its submissions and the tallies about it as a subject are cleared
        a.clearSlot(3);
        Check.eq(0, a.decided(C, 50, 3, 0));
        Check.eq(0L, a.masks(C, 50, 3, 0)[0]);
        Check.eq(1L, a.maskOf(P, 100, 0, h(1)));
        a.clearSlot(0);
        Check.eq(0L, a.submitted(C, 50));
        Check.eq(1L, a.submitExact(P, 100, 0, h(1), 0, -1L));
    }

    /** Every attestation structure built so far at its bounds, serialized (the 1 MB state budget). */
    static void testWorstCaseSize() throws Exception {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        // participation: 30 days x 2 chunks x 4 hashes with full masks and evicted masks; 8 chunks
        // waiting with their 64 keys, every other hash done (listHash and count kept)
        int waiting = 0;
        for (long day = 0; day < CsUsdcBridge.TRUST_WINDOW; day++) {
            for (int chunk = 0; chunk < 2; chunk++) {
                for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                    for (int s = 16 * k; s < 16 * k + 16; s++) {
                        a.submitExact(P, 1000 + day, chunk, h(1000 * (int) day + 10 * chunk + k), s, all);
                    }
                }
                CsUsdcBridge.Tally t = a.tally(P, 1000 + day, chunk);
                t.evicted = -1L;
                for (int k = 0; k < t.n(); k++) {
                    boolean body = waiting < CsUsdcBridge.MAX_REPORT_BODIES;
                    t.states[k] = body ? CsUsdcBridge.Tally.ACCEPTED : CsUsdcBridge.Tally.DONE;
                    t.info[k] = new byte[body ? 33 + 64 * 32 : 33];
                    waiting += body ? 1 : 0;
                }
            }
        }
        // conditions: 2 periods, every slot submits about every slot, all cells decided
        long[] subjects = new long[64];
        int[][] values = new int[64][];
        for (int i = 0; i < 64; i++) {
            subjects[i] = i;
            values[i] = new int[] {i % 2, 1, 0};
        }
        for (long day = 50; day < 52; day++) {
            for (int s = 0; s < 64; s++) {
                a.submitElements(C, day, s, subjects, values);
            }
            for (int i = 0; i < 64; i++) {
                for (int k = 0; k < 3; k++) {
                    a.decide(C, day, i, k, CsUsdcBridge.Attest.NO);
                }
            }
        }
        int attestSize = ser(a);
        // what the later kinds add at their bounds (vault, link, reservePayees one chunk; payees 64 chunks)
        CsUsdcBridge.Attest b = new CsUsdcBridge.Attest();
        String[] kinds = {CsUsdcBridge.K_VAULT, CsUsdcBridge.K_LINK, CsUsdcBridge.K_RESERVE_PAYEES,
            CsUsdcBridge.K_PAYEES};
        for (String kind : kinds) {
            for (long period = 0; period < 2; period++) {
                for (int chunk = 0; chunk < CsUsdcBridge.Attest.maxChunks(kind); chunk++) {
                    for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                        b.submitExact(kind, period, chunk, h(k + 1), k, all);
                    }
                }
            }
        }
        int laterSize = ser(b);
        // trust: 1,024 wallets, every one in every day
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        java.util.List<String> day = new java.util.ArrayList<>();
        long today = 30_000;
        for (int d = 0; d < 30; d++) {
            day.clear();
            for (int w = 0; w < 1024; w++) {
                day.add(TrustTest.wallet(w));
            }
            tr.acceptReport(today - 1 - d, day, today);
        }
        Check.eq(1024, tr.recentCount());
        int trustSize = ser(tr);
        System.out.println("    Attest worst case serialized: " + attestSize + " bytes (participation 30 days x 2"
                + " chunks x 4 hashes, 8 waiting chunks; conditions 2 days x 64 relayers); later exact kinds at their"
                + " bounds: " + laterSize + " bytes; Trust (1,024 wallets): " + trustSize + " bytes");
        Check.isTrue(attestSize <= 64 * 1024, "Attest worst case " + attestSize);
        Check.isTrue(laterSize <= 48 * 1024, "later kinds " + laterSize);
        Check.isTrue(trustSize <= 72 * 1024, "Trust worst case " + trustSize);
    }

    // ---- liveness under eviction (fix round 1): the Mints rule ported to exact payloads ---------

    /**
     * The reviewer's schedule (N = 10, T = 5): 4 attackers park three hashes, the honest hash H is
     * added, a 4th attacker hash evicts H (tie, newest). Before the fix the honest re-add evicted
     * that hash and freed its attacker to repeat for ever. Now the evicted honest slots can only
     * rejoin H, the attackers cannot add again, and H reaches T with the re-send rule.
     */
    static void testReviewerChurnSchedule() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long active = slots(0, 9);                  // N = 9, T = 5; attackers 5-8, honest 0-4
        Check.eq(5, CsUsdcBridge.Registry.threshold(9));
        a.submitExact(V, 7, 0, h(901), 5, active);
        a.submitExact(V, 7, 0, h(902), 6, active);
        a.submitExact(V, 7, 0, h(903), 7, active);
        a.submitExact(V, 7, 0, h(1), 0, active);                 // H
        a.submitExact(V, 7, 0, h(904), 8, active);               // evicts H (tie, newest)
        Check.eq(0L, a.maskOf(V, 7, 0, h(1)));
        Check.eq(CsUsdcBridge.Attest.SLOT_EVICTED, a.slotState(V, 7, 0, 0));
        Check.eq(1L << 1, a.submitExact(V, 7, 0, h(1), 1, active));   // fresh honest re-adds H, evicts G4
        Check.eq(0L, a.submitExact(V, 7, 0, h(905), 8, active));     // the freed attacker cannot add again
        Check.throwsPrefix("limit", () -> a.submitExact(V, 7, 0, h(906), 5, active));   // slot 5 is counted
        Check.eq(slots(0, 2), a.submitExact(V, 7, 0, h(1), 0, active));    // evicted honest rejoins H
        for (int s = 2; s < 5; s++) {
            a.submitExact(V, 7, 0, h(1), s, active);
        }
        Check.isTrue(positive(a.maskOf(V, 7, 0, h(1)), active), "H reaches T");
    }

    /** A greedy adversary after every honest action; honest slots re-send while not counted. */
    static void testExactLivenessGreedy() {
        int[][] cases = {{7, 4, 4, 5, 6}, {9, 5, 5, 6, 7, 8}, {13, 7, 7, 8, 9, 10, 11, 12}, {13, 7, 0, 1, 2, 3, 4, 5},
            {64, 7, 58, 59, 60, 61, 62, 63}, {64, 7, 0, 1, 2, 3, 4, 5}};
        String[] kinds = {V, P};
        for (String kind : kinds) {
            for (int[] c : cases) {
                int[] att = Arrays.copyOfRange(c, 2, c.length);
                Check.eq(c[1], CsUsdcBridge.Registry.threshold(c[0]));
                Sim sim = new Sim(kind, c[0], att, true, null);
                int rounds = sim.run(att.length + 2);
                System.out.println("    attest greedy " + kind + " N=" + c[0] + " T=" + c[1] + " attackers="
                        + Arrays.toString(att) + ": accepted in round " + rounds);
                Check.isTrue(rounds > 0, kind + " N=" + c[0] + ": the honest payload is accepted");
            }
        }
    }

    /** Random adversaries (< T attackers, random moves after every honest action), honest re-sends. */
    static void testExactLivenessRandom() {
        for (int seed = 0; seed < 400; seed++) {
            Random rnd = new Random(seed);
            int n = 4 + rnd.nextInt(61);
            int t = CsUsdcBridge.Registry.threshold(n);
            int na = 1 + rnd.nextInt(Math.min(t - 1, n - t));
            List<Integer> all = new ArrayList<>();
            for (int i = 0; i < n; i++) {
                all.add(i);
            }
            java.util.Collections.shuffle(all, rnd);
            int[] att = new int[na];
            for (int i = 0; i < na; i++) {
                att[i] = all.get(i);
            }
            Sim sim = new Sim(seed % 2 == 0 ? V : P, n, att, true, rnd);
            Check.isTrue(sim.run(na + 2) > 0, "seed " + seed + " N=" + n + " a=" + na + ": not accepted");
        }
    }

    /**
     * Rounds of honest submissions of one payload H on key (kind, 100, 0), slots in order, the
     * attackers left out. retry: a slot sends while it is not counted (the README rule); otherwise
     * once. After every honest send the adversary acts: greedy (fill the table, add a hash whenever
     * the victim would be H, rejoin the weakest bogus hash when evicted) or random moves.
     */
    static final class Sim {
        final CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        final String kind;
        final int n;
        final int t;
        final int[] att;
        final boolean retry;
        final Random rnd;
        final long active;
        final byte[] honest = h(1);
        final List<byte[]> bogus = new ArrayList<>();
        int next = 2000;

        Sim(String kind, int n, int[] att, boolean retry, Random rnd) {
            this.kind = kind;
            this.n = n;
            this.t = CsUsdcBridge.Registry.threshold(n);
            this.att = att;
            this.retry = retry;
            this.rnd = rnd;
            this.active = n == 64 ? -1L : (1L << n) - 1;
        }

        boolean accepted() {
            return positive(a.maskOf(kind, 100, 0, honest), active);
        }

        boolean isAttacker(int s) {
            for (int x : att) {
                if (x == s) {
                    return true;
                }
            }
            return false;
        }

        int run(int maxRounds) {
            adversary();
            for (int round = 1; round <= maxRounds; round++) {
                for (int s = 0; s < n; s++) {
                    if (accepted()) {
                        return round;
                    }
                    if (isAttacker(s)) {
                        continue;
                    }
                    int st = a.slotState(kind, 100, 0, s);
                    if (retry ? st != CsUsdcBridge.Attest.SLOT_COUNTED : round == 1 && st == CsUsdcBridge.Attest.SLOT_NONE) {
                        a.submitExact(kind, 100, 0, honest, s, active);
                        adversary();
                    }
                }
                if (accepted()) {
                    return round;
                }
            }
            return -1;
        }

        private void adversary() {
            for (int pass = 0; pass < 3; pass++) {
                for (int x : att) {
                    for (byte[] b : bogus) {
                        Check.isTrue(!positive(a.maskOf(kind, 100, 0, b), active), "a minority never reaches T");
                    }
                    if (accepted()) {
                        return;
                    }
                    if (rnd == null) {
                        greedy(x);
                    } else {
                        switch (rnd.nextInt(4)) {
                            case 0:
                                add(x);
                                break;
                            case 1:
                                joinWeakest(x);
                                break;
                            case 2:
                                greedy(x);
                                break;
                            default:
                                break;
                        }
                    }
                }
            }
        }

        private void greedy(int x) {
            int st = a.slotState(kind, 100, 0, x);
            if (st == CsUsdcBridge.Attest.SLOT_EVICTED) {
                joinWeakest(x);
            } else if (st == CsUsdcBridge.Attest.SLOT_NONE) {
                CsUsdcBridge.Tally tl = a.tally(kind, 100, 0);
                boolean full = tl != null && tl.n() >= CsUsdcBridge.MAX_ATTEST_HASHES;
                if (!full && bogusIn(tl) < CsUsdcBridge.MAX_ATTEST_HASHES - 1 || full && victimIsHonest(tl)) {
                    add(x);
                }
            }
        }

        private int bogusIn(CsUsdcBridge.Tally tl) {
            int c = 0;
            for (int j = 0; tl != null && j < tl.n(); j++) {
                c += tl.hashHex(j).equals(CsUsdcBridge.Hex.of(honest)) ? 0 : 1;
            }
            return c;
        }

        private boolean victimIsHonest(CsUsdcBridge.Tally tl) {
            int victim = -1;
            int fewest = Integer.MAX_VALUE;
            for (int j = 0; j < tl.n(); j++) {
                int c = Long.bitCount(tl.masks[j] & active);
                if (c <= fewest) {
                    victim = j;
                    fewest = c;
                }
            }
            return tl.hashHex(victim).equals(CsUsdcBridge.Hex.of(honest));
        }

        private void add(int x) {
            if (a.slotState(kind, 100, 0, x) == CsUsdcBridge.Attest.SLOT_COUNTED) {
                return;
            }
            byte[] b = h(next++);
            bogus.add(b);
            a.submitExact(kind, 100, 0, b, x, active);
        }

        private void joinWeakest(int x) {
            if (a.slotState(kind, 100, 0, x) == CsUsdcBridge.Attest.SLOT_COUNTED) {
                return;
            }
            byte[] best = null;
            int fewest = Integer.MAX_VALUE;
            for (byte[] b : bogus) {
                long m = a.maskOf(kind, 100, 0, b);
                int c = Long.bitCount(m & active);
                if (m != 0 && c < fewest) {
                    best = b;
                    fewest = c;
                }
            }
            if (best != null) {
                a.submitExact(kind, 100, 0, best, x, active);
            }
        }
    }

    // ---- participation reports (fix round 1) --------------------------------------------------

    static byte[] keysOf(int... ws) {
        byte[][] ks = new byte[ws.length][];
        for (int i = 0; i < ws.length; i++) {
            ks[i] = CsUsdcBridge.Addr.credits(TrustTest.wallet(ws[i]));
        }
        Arrays.sort(ks, (x, y) -> CsUsdcBridge.Attest.compareKeys(x, 0, y, 0));
        byte[] out = new byte[32 * ws.length];
        for (int i = 0; i < ws.length; i++) {
            System.arraycopy(ks[i], 0, out, 32 * i, 32);
        }
        return out;
    }

    /** Submissions of one chunk by slots [from, to); the last answer. */
    static String send(CsUsdcBridge.Attest a, CsUsdcBridge.Trust tr, long day, int chunk, int count, byte[] listHash,
                       byte[] keys, byte[] payloadHash, int from, int to, long active) {
        String r = null;
        for (int s = from; s < to; s++) {
            r = a.report(tr, day, chunk, count, listHash, keys, payloadHash, s, active, false, 100);
        }
        return r;
    }

    /** §5.8: a wallet is trusted on day D if ANY report accepted at T contains it; days are not evicted. */
    static void testAnyAcceptedReportCounts() {
        long active = slots(0, 16);                 // N = 16, T = 7: two disjoint groups can each reach T
        byte[] x = keysOf(1, 2, 3);
        byte[] y = keysOf(1, 2);                    // omits wallet 3
        for (int order = 0; order < 2; order++) {
            CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
            CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
            byte[][] first = order == 0 ? new byte[][] {x, h(1)} : new byte[][] {y, h(2)};
            byte[][] second = order == 0 ? new byte[][] {y, h(2)} : new byte[][] {x, h(1)};
            Check.eq("pending 6", send(a, tr, 95, 0, 1, CsUsdcBridge.Keccak.hash(first[0]), first[0], first[1], 0, 6,
                    active));
            Check.eq("accepted", send(a, tr, 95, 0, 1, CsUsdcBridge.Keccak.hash(first[0]), first[0], first[1], 6, 7,
                    active));
            Check.eq("accepted", send(a, tr, 95, 0, 1, CsUsdcBridge.Keccak.hash(second[0]), second[0], second[1], 7,
                    14, active));
            Check.eq(1, tr.trustedDays(TrustTest.wallet(3), 100));
            Check.eq(1, tr.reportDayCount(100));
            // the day stays pending: late submitters join and are told "accepted"
            Check.eq("accepted", send(a, tr, 95, 0, 1, CsUsdcBridge.Keccak.hash(x), x, h(1), 14, 15, active));
            Check.eq(1, a.periods(P));
        }
    }

    static void testReportChunksPairAndMismatch() {
        long active = slots(0, 16);
        int[] ws = new int[70];
        for (int i = 0; i < 70; i++) {
            ws[i] = 100 + i;
        }
        byte[] all = keysOf(ws);
        byte[] lh = CsUsdcBridge.Keccak.hash(all);
        byte[] c0 = Arrays.copyOfRange(all, 0, 64 * 32);
        byte[] c1 = Arrays.copyOfRange(all, 64 * 32, all.length);
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        Check.eq("accepted", send(a, tr, 90, 1, 2, lh, c1, h(11), 0, 7, active));     // waits for chunk 0
        Check.eq(0, tr.reportDayCount(100));
        Check.eq((int) CsUsdcBridge.Tally.ACCEPTED, (int) a.tally(P, 90, 1).states[0]);
        // a chunk 0 with the same listHash but other keys cannot complete the list
        byte[] bad = keysOf(Arrays.copyOfRange(ws, 1, 65));
        send(a, tr, 90, 0, 2, lh, bad, h(12), 8, 14, active);
        Check.throwsPrefix("mismatch", () -> a.report(tr, 90, 0, 2, lh, bad, h(12), 14, active, false, 100));
        Check.eq("accepted", send(a, tr, 90, 0, 2, lh, c0, h(10), 0, 7, active));
        Check.eq(1, tr.reportDayCount(100));
        Check.eq(1, tr.trustedDays(TrustTest.wallet(100), 100));
        Check.eq(1, tr.trustedDays(TrustTest.wallet(169), 100));
        Check.eq((int) CsUsdcBridge.Tally.DONE, (int) a.tally(P, 90, 1).states[0]);
        Check.eq(33, a.tally(P, 90, 1).info[0].length);              // the keys are dropped
        // at most MAX_REPORT_BODIES chunks wait
        CsUsdcBridge.Attest b = new CsUsdcBridge.Attest();
        for (int d = 0; d < CsUsdcBridge.MAX_REPORT_BODIES; d++) {
            Check.eq("accepted", send(b, tr, 70 + d, 1, 2, lh, c1, h(11), 0, 7, active));
        }
        send(b, tr, 79, 1, 2, lh, c1, h(11), 0, 6, active);
        Check.throwsPrefix("limit", () -> b.report(tr, 79, 1, 2, lh, c1, h(11), 6, active, false, 100));
        // Bootstrap: 2 applicants accept nothing
        CsUsdcBridge.Attest c = new CsUsdcBridge.Attest();
        byte[] one = keysOf(1);
        Check.eq("pending 1", c.report(tr, 80, 0, 1, CsUsdcBridge.Keccak.hash(one), one, h(1), 0, 3L, true, 100));
        Check.eq("pending 2", c.report(tr, 80, 0, 1, CsUsdcBridge.Keccak.hash(one), one, h(1), 1, 3L, true, 100));
    }

    /**
     * Task 9 fix 1: N = 4, T = 3; slots 0 and 1 send report X, slot 2 sends Y, slot 3 nothing. Slot
     * 3 becomes Inactive (N = 3, T = 2): X has 2 counted submitters but every active slot has sent.
     * A repeat of X by a slot that backs it is re-evaluated against the T of now and accepts the
     * day; a repeat with another hash is still `limit`.
     */
    static void testSameHashRepeatAfterThresholdDrop() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        byte[] x = keysOf(2);
        byte[] y = keysOf(3);
        byte[] lx = CsUsdcBridge.Keccak.hash(x);
        byte[] ly = CsUsdcBridge.Keccak.hash(y);
        long four = slots(0, 4);
        Check.eq("pending 1", a.report(tr, 99, 0, 1, lx, x, h(1), 0, four, false, 100));
        Check.eq("pending 2", a.report(tr, 99, 0, 1, lx, x, h(1), 1, four, false, 100));
        Check.eq("pending 1", a.report(tr, 99, 0, 1, ly, y, h(2), 2, four, false, 100));
        Check.eq("pending 2", a.report(tr, 99, 0, 1, lx, x, h(1), 0, four, false, 100));   // repeat: no limit
        Check.isTrue(tr.reportDayCount(100) == 0, "not accepted at T = 3");
        long three = slots(0, 3);                                               // slot 3 Inactive
        Check.throwsPrefix("limit", () -> a.report(tr, 99, 0, 1, lx, x, h(1), 2, three, false, 100));
        Check.eq("accepted", a.report(tr, 99, 0, 1, lx, x, h(1), 1, three, false, 100));
        Check.eq(1, tr.reportDayCount(100));
        Check.eq("accepted", a.report(tr, 99, 0, 1, lx, x, h(1), 0, three, false, 100));   // idempotent
        Check.eq(1, tr.reportDayCount(100));
        Check.eq(slots(0, 2), a.maskOf(P, 99, 0, h(1)));
    }

    /** One slot sending junk for every other day of the window cannot push the honest day out. */
    static void testParticipationDaysNotEvicted() {
        long active = slots(0, 7);                  // T = 4
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        byte[] k = keysOf(1);
        byte[] lh = CsUsdcBridge.Keccak.hash(k);
        Check.eq("pending 1", send(a, tr, 70, 0, 1, lh, k, h(1), 0, 1, active));
        for (long d = 71; d < 100; d++) {
            byte[] junk = keysOf((int) d);
            a.report(tr, d, 0, 1, CsUsdcBridge.Keccak.hash(junk), junk, h((int) d), 6, active, false, 100);
        }
        Check.eq(CsUsdcBridge.TRUST_WINDOW, a.periods(P));
        Check.eq("accepted", send(a, tr, 70, 0, 1, lh, k, h(1), 1, 4, active));
        Check.eq(1, tr.trustedDays(TrustTest.wallet(1), 100));
    }

    /** §5.8 finding 8: a value counts as divergent only on two consecutive days, per (subject, index). */
    static void testConditionDivergencePairs() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        a.submitElements(C, 50, 3, new long[] {1}, new int[][] {{0, 1, -1}});
        a.submitElements(C, 51, 3, new long[] {1}, new int[][] {{0, 0, 1}});
        for (int k = 0; k < 3; k++) {
            a.decide(C, 50, 1, k, CsUsdcBridge.Attest.YES);
            a.decide(C, 51, 1, k, CsUsdcBridge.Attest.YES);
        }
        Check.isTrue(a.differs(C, 50, 3, 1, 0));
        Check.isTrue(!a.differs(C, 50, 3, 1, 1));
        Check.isTrue(!a.differs(C, 50, 3, 1, 2));            // u never differs
        Check.eq(1, a.divergencePairs(C, 51, 3, 1, 0));      // index 0 on days 50 and 51
        Check.eq(1, a.divergencePairs(C, 50, 3, 1, 0));      // seen from day 50 (day 51 kept)
        Check.eq(0, a.divergencePairs(C, 51, 3, 1, 1));      // index 1 only on day 51
        Check.eq(0, a.divergencePairs(C, 51, 4, 1, 0));      // another slot
    }

    static int ser(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        return bytes.size();
    }
}
