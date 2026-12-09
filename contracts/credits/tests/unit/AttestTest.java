import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;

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
    }

    static void testOneSubmissionPerSlot() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        a.submitExact(P, 100, 0, h(1), 5, all);
        Check.throwsPrefix("limit", () -> a.submitExact(P, 100, 0, h(1), 5, all));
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
        // the evicted submitter may submit again
        Check.eq(slots(5, 7), a.submitExact(P, 100, 0, h(3), 6, all));
        // only counted submitters weigh: h2's slots are not counted, so h2 (newest of the weakest? no: weakest) goes
        long counted = all & ~slots(3, 5);
        a.submitExact(P, 100, 0, h(6), 8, counted);
        Check.eq(0L, a.maskOf(P, 100, 0, h(2)));
        Check.eq(1L << 8, a.maskOf(P, 100, 0, h(6)));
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
        // participation (any order): the weakest period goes (ties: the lower period)
        for (int s = 0; s < 3; s++) {
            a.submitExact(P, 100, 0, h(1), s, all);
        }
        a.submitExact(P, 101, 0, h(1), 0, all);
        a.submitExact(P, 90, 1, h(1), 5, all);
        Check.eq(2, a.periods(P));
        Check.eq(slots(0, 3), a.maskOf(P, 100, 0, h(1)));
        Check.eq(0L, a.maskOf(P, 101, 0, h(1)));
        Check.eq(1L << 5, a.maskOf(P, 90, 1, h(1)));
        // tie at one submitter each between 90 and a new 95 after 100 is dropped by removePeriod
        a.removePeriod(P, 100);
        a.submitExact(P, 95, 0, h(1), 6, all);
        a.submitExact(P, 96, 0, h(1), 7, all);
        Check.eq(0L, a.maskOf(P, 90, 1, h(1)));
        Check.eq(1L << 6, a.maskOf(P, 95, 0, h(1)));
        Check.eq(1L << 7, a.maskOf(P, 96, 0, h(1)));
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
        // participation: 2 periods x 2 chunks; one chunk accepted with its 64 keys, the others 4 hashes full masks
        for (long day = 0; day < 2; day++) {
            for (int chunk = 0; chunk < 2; chunk++) {
                for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                    for (int s = 16 * k; s < 16 * k + 16; s++) {
                        a.submitExact(P, 1000 + day, chunk, h(k + 1), s, all);
                    }
                }
            }
        }
        CsUsdcBridge.Tally t = a.exact.get(CsUsdcBridge.Attest.exactKey(P, 1000, 0));
        t.accept(0, new byte[64 * 32], h(9), 2);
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
        Check.eq(1024, tr.recentTrusted.size());
        int trustSize = ser(tr);
        System.out.println("    Attest worst case serialized: " + attestSize + " bytes (participation 2x2 chunks,"
                + " conditions 2 days x 64 relayers); later exact kinds at their bounds: " + laterSize
                + " bytes; Trust (1,024 wallets): " + trustSize + " bytes");
        Check.isTrue(attestSize <= 24 * 1024, "Attest worst case " + attestSize);
        Check.isTrue(laterSize <= 48 * 1024, "later kinds " + laterSize);
        Check.isTrue(trustSize <= 72 * 1024, "Trust worst case " + trustSize);
    }

    static int ser(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        return bytes.size();
    }
}
