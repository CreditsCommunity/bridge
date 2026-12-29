/**
 * Attest's outputs and decisions at module level (plan Task 28; spec §5.9.1, §5.9.3): the ConditionsDay of an ended day, the
 * level-triggered conditions flag (waits for room, never refuses a call), the participation of an epoch (expected, done, less
 * one per divergence) and the decision target (hard caps, risk classes, versions and their pruning). The wiring is tested on
 * the executor (harness/attest/test_outputs.py).
 */
final class OutputsTest {

    static final long T0 = AttestTest.T0;
    static final long DAY = AttestTest.DAY;
    static final long TODAY = AttestTest.TODAY;
    static final byte[] BRIDGE = AttestTest.BRIDGE;

    static CsUsdcAttest.Budget budget() {
        return new CsUsdcAttest.Budget(50);
    }

    // ---- ConditionsDay -----------------------------------------------------------------------------

    static void testConditionsDayListsOnlyTheFourTrueOfAnEndedDay() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("conditionsDays");
        for (int i = 4; i < 11; i++) {                      // 7 = T of 15: 100 all true, 101 three true, 103 one false
            AttestTest.conditions(a, m, i, TODAY - 1, "100:1111,101:111u,103:0111", 15);
        }
        // today is not ended: no record
        out.conditionsDay(a, m, TODAY - 1, c, BRIDGE, budget());
        Check.eq(0L, c.count);
        out.conditionsDay(a, m, TODAY, c, BRIDGE, budget());
        Check.eq(1L, c.count);
        String payload = "100";
        String f = (TODAY - 1) + "|" + CsUsdcAttest.Enc.of(CsUsdcAttest.Enc.text(payload));
        Check.eq(f + "|" + payload, out.days.get(TODAY - 1));
        // the record of the channel is hashStruct(ConditionsDay) with the payload
        CsUsdcAttest.Chan want = new CsUsdcAttest.Chan("conditionsDays");
        want.add(Long.toString(TODAY - 1), CsUsdcAttest.Cert.hashStruct(CsUsdcAttest.Cert.parse("ConditionsDay", f, payload, BRIDGE)));
        Check.eq(CsUsdcAttest.Enc.of(want.acc), CsUsdcAttest.Enc.of(c.acc));
        // once: a later call emits nothing again; the ended day with nobody all true has no record, but counts as done
        out.conditionsDay(a, m, TODAY + 1, c, BRIDGE, budget());
        Check.eq(1L, c.count);
        Check.eq(TODAY - 1, out.lastDay);
    }

    static void testConditionsDayIsChargedAndResumes() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(15);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("conditionsDays");
        for (int i = 1; i < 8; i++) {
            AttestTest.conditions(a, m, i, TODAY - 1, "100:1111", 15);
            AttestTest.conditions(a, m, i, TODAY, "100:1111", 15);
        }
        CsUsdcAttest.Budget none = new CsUsdcAttest.Budget(0);
        out.conditionsDay(a, m, TODAY + 1, c, BRIDGE, none);                // nothing may change without budget
        Check.eq(0L, c.count);
        Check.eq(0L, out.lastDay);
        out.conditionsDay(a, m, TODAY + 1, c, BRIDGE, new CsUsdcAttest.Budget(1));
        Check.eq(1L, c.count);                                               // the older day first, then it resumes
        out.conditionsDay(a, m, TODAY + 1, c, BRIDGE, budget());
        Check.eq(2L, c.count);
        Check.eq(2, out.days.size());
    }

    // ---- the conditions flag ------------------------------------------------------------------------

    static String flagJson(CsUsdcAttest.Flags f, int slot) {
        return f.text(AttestTest.node(slot), CsUsdcAttest.Outputs.REASON);
    }

    static void testFlagOnAtThirtyDecidedFalseDaysOffWhenTheOkRunStarts() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(5);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Flags f = new CsUsdcAttest.Flags(CsUsdcAttest.Outputs.SOURCE);
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("flags.attest");
        a.failDays[3] = 29;
        out.flagWork(f, c, BRIDGE, a, m, T0, budget());
        Check.eq(0L, c.count);
        a.failDays[3] = 30;
        out.flagWork(f, c, BRIDGE, a, m, T0, budget());
        Check.eq("1|1|" + T0, flagJson(f, 3));
        Check.eq(1L, c.count);
        out.flagWork(f, c, BRIDGE, a, m, T0 + 1, budget());                  // level: nothing more while it holds
        Check.eq(1L, c.count);
        a.failDays[3] = 0;                                                   // an all-true day: the fail run ends
        out.flagWork(f, c, BRIDGE, a, m, T0 + 2, budget());
        Check.eq("2|0|" + (T0 + 2), flagJson(f, 3));
        Check.eq(2L, c.count);
    }

    static void testFlagGoesOffWhenItsRecordLeavesTheMirror() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(5);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Flags f = new CsUsdcAttest.Flags(CsUsdcAttest.Outputs.SOURCE);
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("flags.attest");
        a.failDays[2] = 30;
        out.flagWork(f, c, BRIDGE, a, m, T0, budget());
        Check.eq(1L, c.count);
        m.recs[2] = null;                                                     // evicted: no `on` flag outlives its record
        a.free(2);
        out.flagWork(f, c, BRIDGE, a, m, T0 + 1, budget());
        Check.eq("2|0|" + (T0 + 1), flagJson(f, 2));
    }

    static void testFlagWaitsForRoomAndNeverRefuses() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(5);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Flags f = new CsUsdcAttest.Flags(CsUsdcAttest.Outputs.SOURCE);
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("flags.attest");
        for (int i = 0; i < CsUsdcAttest.Flags.MAX; i++) {                   // a full table of flags that are on
            f.set(Keys.key(9, i), 1, true, T0);
        }
        a.failDays[3] = 30;
        out.flagWork(f, c, BRIDGE, a, m, T0 + 40 * DAY, budget());           // no room: the change waits, nothing throws
        Check.eq(0L, c.count);
        Check.eq("0|0|0", flagJson(f, 3));
        f.set(Keys.key(9, 0), 1, false, T0 + 40 * DAY);                       // one goes off: kept 30 days, then evictable
        out.flagWork(f, c, BRIDGE, a, m, T0 + 41 * DAY, budget());
        Check.eq(0L, c.count);
        out.flagWork(f, c, BRIDGE, a, m, T0 + 71 * DAY + 1, budget());       // room now: the waiting flag is raised
        Check.eq(1L, c.count);
        Check.eq("1", flagJson(f, 3).split("\\|")[1]);
    }

    static void testFlagChangesAreChargedToTheBudget() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(5);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Flags f = new CsUsdcAttest.Flags(CsUsdcAttest.Outputs.SOURCE);
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("flags.attest");
        a.failDays[1] = 30;
        a.failDays[2] = 30;
        out.flagWork(f, c, BRIDGE, a, m, T0, new CsUsdcAttest.Budget(1));
        Check.eq(1L, c.count);
        out.flagWork(f, c, BRIDGE, a, m, T0, budget());
        Check.eq(2L, c.count);
    }

    // ---- participation ------------------------------------------------------------------------------

    static byte[][] nodes(int n) {
        byte[][] r = new byte[n][];
        for (int i = 0; i < n; i++) {
            r[i] = AttestTest.node(i);
        }
        return r;
    }

    static void testParticipationExpectedDoneAndOnePerDivergence() {
        CsUsdcAttest.Mirror m = AttestTest.mirror(3);
        CsUsdcAttest.Attest a = new CsUsdcAttest.Attest();
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("participation.attest");
        byte[][] nodes = nodes(3);
        out.expectDay(TODAY, T0, T0, nodes, budget());
        out.expectDay(TODAY, T0, T0, nodes, budget());                       // once per UTC day
        out.credit(a, m, 0, true, TODAY, T0, T0);
        out.credit(a, m, 0, true, TODAY, T0, T0);                            // the same day again counts nothing
        out.credit(a, m, 0, false, TODAY - 1, T0, T0);
        out.credit(a, m, 1, true, TODAY, T0, T0);
        a.penal[0] = 1;                                                       // one condition divergence of slot 0
        a.penal[2] = 5;                                                       // never below 0
        out.penalize(a, m, T0, T0);
        Check.eq(0, a.penal[0] + a.penal[2]);
        out.close(T0 + CsUsdcAttest.Outputs.EPOCH_MS, T0, nodes, c, BRIDGE, budget());   // before the grace: still open
        Check.eq(0L, c.count);
        out.close(T0 + CsUsdcAttest.Outputs.EPOCH_MS + CsUsdcAttest.Outputs.PART_MS, T0, nodes, c, BRIDGE, budget());
        Check.eq(1L, c.count);
        String payload = CsUsdcAttest.Enc.encode(nodes[0]) + ":1:2," + CsUsdcAttest.Enc.encode(nodes[1]) + ":1:2,"
                + CsUsdcAttest.Enc.encode(nodes[2]) + ":0:2";
        Check.eq("0|5|" + CsUsdcAttest.Enc.of(CsUsdcAttest.Enc.text(payload)) + "|" + payload, out.closed.get(0L));
        CsUsdcAttest.Chan want = new CsUsdcAttest.Chan("participation.attest");
        want.add("0:5", CsUsdcAttest.Cert.hashStruct(CsUsdcAttest.Cert.parse("Participation",
                "0|5|" + CsUsdcAttest.Enc.of(CsUsdcAttest.Enc.text(payload)), payload, BRIDGE)));
        Check.eq(CsUsdcAttest.Enc.of(want.acc), CsUsdcAttest.Enc.of(c.acc));
    }

    /**
     * The order of Attest's lazy step (Outer.begin): the ended epochs close before the day's expected is added. With two
     * ended epochs still open after an idle time, the other order finds no place for the epoch of now and loses that day's
     * expected (review F2, note).
     */
    static void testEndedEpochsCloseBeforeTheDaysExpected() {
        long week = CsUsdcAttest.Outputs.EPOCH_MS;
        byte[][] nodes = nodes(2);
        String k = CsUsdcAttest.Enc.encode(nodes[0]);
        for (int order = 0; order < 2; order++) {
            CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
            CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("participation.attest");
            out.expectDay(TODAY, T0, T0, nodes, budget());                      // epoch 0
            out.expectDay(TODAY + 7, T0 + week + 1, T0, nodes, budget());       // epoch 1, in its first 10 minutes: both open
            Check.eq(2, out.open.size());
            long now = T0 + 3 * week + 1;                                       // nobody called for two weeks
            if (order == 0) {
                out.close(now, T0, nodes, c, BRIDGE, budget());
                out.expectDay(TODAY + 21, now, T0, nodes, budget());
                Check.eq(2L, out.open.get(3L).get(k)[1]);
            } else {
                out.expectDay(TODAY + 21, now, T0, nodes, budget());
                out.close(now, T0, nodes, c, BRIDGE, budget());
                Check.isTrue(out.open.get(3L) == null, "the old order: the day's expected is lost");
            }
            Check.eq(2L, c.count);
        }
    }

    static void testParticipationEpochsWalletsAndClosedAreBounded() {
        CsUsdcAttest.Outputs out = new CsUsdcAttest.Outputs();
        CsUsdcAttest.Chan c = new CsUsdcAttest.Chan("participation.attest");
        byte[][] many = nodes(70);
        out.expectDay(TODAY, T0, T0, many, budget());
        Check.eq(64, out.open.get(0L).size());
        // five epochs closed in turn: 4 kept, the oldest dropped
        for (int e = 1; e <= 5; e++) {
            long now = T0 + e * CsUsdcAttest.Outputs.EPOCH_MS + 1;
            out.expectDay(TODAY + 7L * e, now, T0, nodes(2), budget());
            out.close(now + CsUsdcAttest.Outputs.PART_MS, T0, nodes(2), c, BRIDGE, budget());
        }
        Check.isTrue(out.closed.size() <= CsUsdcAttest.Outputs.KEPT);
        Check.isTrue(out.open.size() <= CsUsdcAttest.Outputs.MAX_OPEN);
        // an epoch without a day expected has no record
        Check.isTrue(out.closed.get(0L) == null);
    }

    // ---- the decision target -------------------------------------------------------------------------

    static final int K_PARAM = CsUsdcAttest.Policy.K_PARAM;
    static final int K_ADMIT = CsUsdcAttest.Policy.K_ADMIT;
    static final int K_RETIRE = CsUsdcAttest.Policy.K_RETIRE;
    static final int K_BLOCK = CsUsdcAttest.Policy.K_BLOCK;

    static void testParamHardCapsAndRiskClasses() {
        CsUsdcAttest.Policy p = new CsUsdcAttest.Policy();
        Check.throwsPrefix("cap", () -> p.risk(K_PARAM, "delegationMin", "499999.999999"));
        // one delegator is enough by default (spec 9.32)
        Check.eq(1L, p.minDonors);
        Check.eq(1_000_000L, p.maxShare);
        Check.throwsPrefix("cap", () -> p.risk(K_PARAM, "minDonors", "0"));
        Check.throwsPrefix("cap", () -> p.risk(K_PARAM, "minDonors", "65"));
        Check.throwsPrefix("cap", () -> p.risk(K_PARAM, "maxDonorShare", "1.000001"));
        Check.throwsPrefix("cap", () -> p.risk(K_PARAM, "maxDonorShare", "0"));
        Check.throwsPrefix("mismatch", () -> p.risk(K_PARAM, "minDonors", "2.5"));
        Check.throwsPrefix("mismatch", () -> p.risk(K_PARAM, "delegationMin", "1e6"));
        Check.eq(-1, p.risk(K_PARAM, "bridgeFee", "0.1"));
        Check.eq(-1, p.risk(12, "x", ""));
        // stricter applies at once; looser waits 7 days
        Check.eq(CsUsdcAttest.Decisions.RISK_LOWER, p.risk(K_PARAM, "delegationMin", "600000"));
        Check.eq(CsUsdcAttest.Decisions.RISK_LOWER, p.risk(K_PARAM, "minDonors", "3"));
        Check.eq(CsUsdcAttest.Decisions.RISK_LOWER, p.risk(K_PARAM, "maxDonorShare", "0.5"));
        Check.eq(CsUsdcAttest.Decisions.RISK_LOWER, p.risk(K_PARAM, "maxDonorShare", "0.9"));
        p.apply(K_PARAM, "delegationMin", "600000", 1L, 0L, T0);
        p.apply(K_PARAM, "minDonors", "3", 2L, 0L, T0);
        p.apply(K_PARAM, "maxDonorShare", "0.50", 3L, 0L, T0);
        Check.eq(600_000_000_000L, p.delegationMin);
        Check.eq(3L, p.minDonors);
        Check.eq(500_000L, p.maxShare);
        Check.eq(CsUsdcAttest.Decisions.RISK_RAISE, p.risk(K_PARAM, "delegationMin", "500000"));
        Check.eq(CsUsdcAttest.Decisions.RISK_RAISE, p.risk(K_PARAM, "minDonors", "2"));
        Check.eq(CsUsdcAttest.Decisions.RISK_RAISE, p.risk(K_PARAM, "minDonors", "1"));
        Check.eq(CsUsdcAttest.Decisions.RISK_RAISE, p.risk(K_PARAM, "maxDonorShare", "1.0"));
        // apply re-checks the caps: a value outside is skipped, never thrown
        p.apply(K_PARAM, "minDonors", "0", 4L, 0L, T0);
        Check.eq(3L, p.minDonors);
        Check.eq(2, p.threshold(K_PARAM, "minDonors", 3));
        Check.eq(8, p.threshold(K_BLOCK, "", 15));
    }

    static void testBlockTargetAnswersRiskClassAndSetsTheFlag() {
        CsUsdcAttest.Policy p = new CsUsdcAttest.Policy();
        Check.eq(CsUsdcAttest.Decisions.RISK_NOW, p.risk(K_BLOCK, "", ""));
        Check.isTrue(!p.blocked);
        p.apply(K_BLOCK, "", "", 1L, T0, T0);
        Check.isTrue(p.blocked);
    }

    static void testVersionsAdmitRetireFourteenDaysAndPrune() {
        CsUsdcAttest.Policy p = new CsUsdcAttest.Policy();
        Check.eq(CsUsdcAttest.Decisions.RISK_NOW, p.risk(K_ADMIT, "1.0.0", ""));
        Check.throwsPrefix("state", () -> p.risk(K_RETIRE, "1.0.0", ""));
        Check.throwsPrefix("mismatch", () -> p.risk(K_ADMIT, "1.0.0", "x"));
        Check.throwsPrefix("version", () -> p.risk(K_ADMIT, "1 0", ""));
        Check.throwsPrefix("version", () -> p.risk(K_ADMIT, "v".repeat(81), ""));
        p.apply(K_ADMIT, "1.0.0", "", 5L, T0, T0);
        Check.isTrue(p.admitted("1.0.0", T0 + 365 * DAY));
        Check.throwsPrefix("state", () -> p.risk(K_ADMIT, "1.0.0", ""));
        p.apply(K_RETIRE, "1.0.0", "", 9L, T0, T0);
        Check.isTrue(p.admitted("1.0.0", T0 + 14 * DAY - 1));
        Check.isTrue(!p.admitted("1.0.0", T0 + 14 * DAY));
        // a retired version is dropped 14 days plus the skew after it retired (its subjects age out in Decisions)
        p.prune(T0 + 14 * DAY + CsUsdcAttest.Policy.SKEW_MS - 1);
        Check.eq(1, p.versions.size());
        p.prune(T0 + 14 * DAY + CsUsdcAttest.Policy.SKEW_MS);
        Check.eq(0, p.versions.size());
        // at most 16 versions
        CsUsdcAttest.Policy q = new CsUsdcAttest.Policy();
        for (int i = 0; i < 16; i++) {
            q.apply(K_ADMIT, "v" + i, "", i, T0, T0);
        }
        Check.throwsPrefix("limit", () -> q.risk(K_ADMIT, "v16", ""));
        Check.eq(CsUsdcAttest.Decisions.RISK_NOW, q.risk(K_RETIRE, "v3", ""));
    }

    /** executedAt is a uint64: one at or above 2^63 never reaches the unsigned `time` and age checks of `decision`, since the canonical parse (a relay field is at most 2^63-1) refuses it first (review N1). */
    static void testDecisionExecutedAtAtOrAbove2p63IsNotCanonical() {
        String h = CsUsdcAttest.Enc.of(CsUsdcAttest.Enc.text(""));
        String head = "1|1|1|" + h + "|" + h + "|";
        Check.eq(Long.MAX_VALUE, CsUsdcAttest.Cert.parse("Decision", head + Long.MAX_VALUE, "|", BRIDGE).u64(5));
        Check.throwsPrefix("mismatch", () -> CsUsdcAttest.Cert.parse("Decision", head + "9223372036854775808", "|", BRIDGE));
        Check.throwsPrefix("mismatch", () -> CsUsdcAttest.Cert.parse("Decision", head + "18446744073709551615", "|", BRIDGE));
    }
}
