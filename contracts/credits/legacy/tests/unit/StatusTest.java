/**
 * Relayer lifecycle in Normal (§7.6, §7.7, §8.6, §5.4 leave/withdrawBond/submitDigest/updateStatus,
 * plan Decision 14): CsUsdcBridge.Status, the orphan and divergence windows of Relayer, the
 * condition fail-day count, Registry.syncSignerSet and Digests, without an executor.
 */
final class StatusTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long HOUR = 3_600_000L;
    static final CsUsdcBridge.Params P = CsUsdcBridge.Params.initial();

    /** n Active relayers in one registry, with a recorded signer set. */
    static CsUsdcBridge.Registry world(int n) {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < n; i++) {
            RegistryTest.active(reg, i, T0);
        }
        Check.isTrue(reg.recordSignerSet(T0) != null, "set recorded");
        return reg;
    }

    static boolean update(CsUsdcBridge.Registry reg, CsUsdcBridge.Relayer r, long now) {
        long mask = reg.activeMask();
        return CsUsdcBridge.Status.update(r, now, P, CsUsdcBridge.Registry.threshold(Long.bitCount(mask)), mask);
    }

    static int reasons(CsUsdcBridge.Registry reg, CsUsdcBridge.Relayer r, long now) {
        long mask = reg.activeMask();
        return CsUsdcBridge.Status.evaluate(r, now, P, CsUsdcBridge.Registry.threshold(Long.bitCount(mask)), mask);
    }

    static boolean inSet(CsUsdcBridge.Registry reg, CsUsdcBridge.Relayer r) {
        return java.util.Arrays.asList(reg.current().signers).contains(r.evmSigner);
    }

    // ---- orphans (§7.7: more than 3 orphan approvals in 7 days) -----------------------------------

    static void testOrphansMoreThan3In7Days() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        for (int i = 0; i < 3; i++) {
            r.addOrphan(T0 + i * DAY);
        }
        Check.eq(3, r.orphans(T0 + 2 * DAY));
        Check.isTrue(!update(reg, r, T0 + 2 * DAY), "3 orphans: still Active");
        Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
        r.addOrphan(T0 + 3 * DAY);                                  // the 4th within 7 days
        Check.eq(CsUsdcBridge.IR_ORPHANS, reasons(reg, r, T0 + 3 * DAY));
        Check.isTrue(update(reg, r, T0 + 3 * DAY), "changed");
        Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
        Check.eq(CsUsdcBridge.IR_ORPHANS, r.inactiveReasons);
        Check.eq(T0 + 3 * DAY, r.inactiveSince);
        Check.isTrue(!reg.isMember(r, T0 + 3 * DAY), "orphans: out of the signer set at once");
        Check.isTrue(reg.syncSignerSet(T0 + 3 * DAY) != null, "a set without it");
        Check.isTrue(!inSet(reg, r), "not in the new set");
        Check.eq(reg.currentNonce(), r.exitNonce);
        // 8 days after the 4th mark (= 11 days after the first) every mark is older than 7 days
        Check.eq(0, r.orphans(T0 + 11 * DAY));
        Check.isTrue(update(reg, r, T0 + 11 * DAY), "cleared");
        Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
        Check.eq(0, r.inactiveReasons);
        Check.eq(0L, r.inactiveSince);
        Check.isTrue(reg.syncSignerSet(T0 + 11 * DAY) != null, "back in a set");
        Check.isTrue(inSet(reg, r), "in the new set");
        Check.eq(-1L, r.exitNonce);
        Check.eq(0L, r.removedFromVaultAt);
    }

    static void testOrphanMarksBounded() {
        CsUsdcBridge.Relayer r = new CsUsdcBridge.Relayer();
        for (int i = 0; i < 100; i++) {
            r.addOrphan(T0 + i);
        }
        Check.eq(CsUsdcBridge.Status.MAX_ORPHANS + 1, r.orphanTimes.length);
        Check.eq(4, r.orphans(T0 + 100));
        Check.eq(4, r.orphans(T0 + 7 * DAY + 95));                  // the marks at T0+96..99 are < 7 days old
        Check.eq(3, r.orphans(T0 + 7 * DAY + 96));
    }

    // ---- divergence (§7.7: digests in 3 of the last 24 periods) -----------------------------------

    static void testDivergence3Of24() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        long p0 = T0 / HOUR;
        r.addDivergence(p0);
        r.addDivergence(p0 + 10);
        Check.eq(2, r.divergences(p0 + 10));
        Check.isTrue(!update(reg, r, (p0 + 10) * HOUR), "2 of 24: Active");
        r.addDivergence(p0 + 30);                                   // p0 is out of the 24 periods by now
        Check.eq(2, r.divergences(p0 + 30));
        Check.isTrue(!update(reg, r, (p0 + 30) * HOUR), "still 2 in the window");
        r.addDivergence(p0 + 31);
        Check.eq(3, r.divergences(p0 + 31));
        Check.eq(3, r.divergences(p0 + 33));                        // p0+10 is still within the 24 (p0+10 > p0+33-24)
        Check.eq(2, r.divergences(p0 + 34));
        long t = (p0 + 31) * HOUR;
        Check.isTrue(update(reg, r, t), "3 of 24: Inactive");
        Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
        Check.eq(CsUsdcBridge.IR_DIVERGENCE, r.inactiveReasons);
        Check.eq(t, r.divergentSince);
        // Decision 14: still a member of the signer set for 7 days, out of N and T at once
        Check.isTrue(reg.isMember(r, t), "member");
        Check.eq(3, reg.activeCount());
        Check.isTrue(reg.syncSignerSet(t) == null, "membership unchanged: no new set");
        // it keeps diverging (every 8 hours) and so stays Inactive; 7 days later it leaves the set
        long p = p0 + 31;
        for (long q = p + 8; q * HOUR < t + 7 * CsUsdcBridge.DAY_MS + 8 * HOUR; q += 8) {
            r.addDivergence(q);
            r.addDivergence(q + 1);
            r.addDivergence(q + 2);
            long now = (q + 2) * HOUR;
            update(reg, r, now);
            Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
            Check.eq(t, r.divergentSince);
            boolean member = now < t + 7 * DAY;
            Check.eq(member, reg.isMember(r, now));
            CsUsdcBridge.SignerSetRecord s = reg.syncSignerSet(now);
            Check.eq(member, s == null);
            if (!member) {
                Check.isTrue(!inSet(reg, r), "out after 7 days");
                break;
            }
            Check.isTrue(inSet(reg, r), "still in the set");
        }
        Check.isTrue(!r.inSignerSet, "left the set");
    }

    static void testDivergenceWithOtherReasonLeavesTheSetAtOnce() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        long p0 = T0 / HOUR;
        r.addDivergence(p0);
        r.addDivergence(p0 + 1);
        r.addDivergence(p0 + 2);
        long t = (p0 + 2) * HOUR;
        update(reg, r, t);
        Check.isTrue(reg.isMember(r, t), "divergence alone: member");
        for (int i = 0; i < 4; i++) {
            r.addOrphan(t + i);
        }
        update(reg, r, t + 4);
        Check.eq(CsUsdcBridge.IR_DIVERGENCE | CsUsdcBridge.IR_ORPHANS, r.inactiveReasons);
        Check.isTrue(!reg.isMember(r, t + 4), "another reason: out at once");
        Check.eq(0L, r.divergentSince);
        // the orphans age out but the divergence stays: it does not come back into the set
        long later = t + 7 * DAY + 5;
        r.addDivergence(later / HOUR);
        r.addDivergence(later / HOUR - 1);
        r.addDivergence(later / HOUR - 2);
        update(reg, r, later);
        Check.eq(CsUsdcBridge.IR_DIVERGENCE, r.inactiveReasons);
        Check.isTrue(!reg.isMember(r, later), "no new 7-day membership from Inactive");
    }

    // ---- conditions (§8.6: false for 30 consecutive days, counted in fail days) -------------------

    static void testConditionsFalse30Days() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        long d0 = T0 / DAY;
        for (long d = d0; d < d0 + 29; d++) {
            CsUsdcBridge.Status.conditionsRun(r, d, false, true);
            CsUsdcBridge.Status.conditionsRun(r, d, false, true);  // the same day decided again: counted once
        }
        Check.eq(29, r.condFailDays);
        Check.isTrue(!update(reg, r, (d0 + 29) * DAY), "29 fail days: Active");
        Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
        CsUsdcBridge.Status.conditionsRun(r, d0 + 29, false, true);
        Check.eq(30, r.condFailDays);
        Check.isTrue(update(reg, r, (d0 + 30) * DAY), "30 fail days: Inactive");
        Check.eq(CsUsdcBridge.IR_CONDITIONS, r.inactiveReasons);
        Check.isTrue(!reg.isMember(r, (d0 + 30) * DAY), "out of the set");
        // all true again: Active without a vote, the count starts over
        CsUsdcBridge.Status.conditionsRun(r, d0 + 31, true, false);
        Check.eq(0, r.condFailDays);
        Check.eq(0L, r.conditionsFailSince);
        Check.eq((d0 + 31) * DAY, r.conditionsOkSince);
        Check.isTrue(update(reg, r, (d0 + 31) * DAY + 1), "Active again");
        Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
    }

    static void testConditionsUnknownDaysExtendNeither() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        long d0 = T0 / DAY;
        for (long d = d0; d < d0 + 10; d++) {
            CsUsdcBridge.Status.conditionsRun(r, d, false, true);
        }
        // d0+10 .. d0+19 unknown (nothing decided); a day decided neither true nor false changes nothing
        CsUsdcBridge.Status.conditionsRun(r, d0 + 12, false, false);
        for (long d = d0 + 20; d < d0 + 39; d++) {
            CsUsdcBridge.Status.conditionsRun(r, d, false, true);
        }
        Check.eq(29, r.condFailDays);
        Check.eq(d0 * DAY, r.conditionsFailSince);                  // 39 days since the run began
        Check.isTrue(!update(reg, r, (d0 + 39) * DAY), "29 fail days in 39: Active (no now - failSince)");
        CsUsdcBridge.Status.conditionsRun(r, d0 + 39, false, true);
        Check.isTrue(update(reg, r, (d0 + 40) * DAY), "30 fail days: Inactive");
        Check.eq(CsUsdcBridge.IR_CONDITIONS, r.inactiveReasons);
        // an older day decided late changes nothing (the runs move forward only)
        CsUsdcBridge.Status.conditionsRun(r, d0 + 15, true, false);
        Check.eq(30, r.condFailDays);
    }

    // ---- unfounded pause (§8.9: Inactive for 30 days) ---------------------------------------------

    static void testUnfoundedPenalty30Days() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(2);
        r.unfoundedUntil = T0 + CsUsdcBridge.Status.UNFOUNDED_MS;   // set by approveUnpause (Task 14)
        Check.eq(30 * DAY, CsUsdcBridge.Status.UNFOUNDED_MS);
        Check.isTrue(update(reg, r, T0), "Inactive");
        Check.eq(CsUsdcBridge.IR_UNFOUNDED, r.inactiveReasons);
        Check.isTrue(!update(reg, r, T0 + 30 * DAY - 1), "still Inactive a moment before 30 days");
        Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
        Check.isTrue(update(reg, r, T0 + 30 * DAY), "Active after 30 days");
        Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
    }

    static void testParticipationReasonKept() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(1);
        r.status = CsUsdcBridge.RS_INACTIVE;                        // the epoch roll set it (Task 15)
        r.inactiveReasons = CsUsdcBridge.IR_PARTICIPATION;
        r.inactiveSince = T0;
        Check.isTrue(!update(reg, r, T0 + DAY), "participation: cleared only by its own rule");
        Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
    }

    static void testOnlyActiveOrInactiveChange() {
        CsUsdcBridge.Registry reg = world(4);
        int[] st = {CsUsdcBridge.RS_APPLIED, CsUsdcBridge.RS_EXITING, CsUsdcBridge.RS_EXITED,
            CsUsdcBridge.RS_SLASHED, CsUsdcBridge.RS_REJECTED, CsUsdcBridge.RS_CANCELLED};
        CsUsdcBridge.Relayer r = reg.byId(0);
        for (int i = 0; i < 4; i++) {
            r.addOrphan(T0 + i);
        }
        for (int s : st) {
            r.status = s;
            Check.isTrue(!update(reg, r, T0 + 5), "status " + s + " unchanged");
            Check.eq(s, r.status);
        }
    }

    // ---- leave and withdrawBond rules -------------------------------------------------------------

    static void testLostKeyLeaveAfter180DaysInactive() {
        CsUsdcBridge.Registry reg = world(4);
        CsUsdcBridge.Relayer r = reg.byId(3);
        Check.isTrue(!CsUsdcBridge.Status.leaveWithoutSignature(r, T0 + 365 * DAY), "Active: never");
        r.condFailDays = 30;
        update(reg, r, T0 + DAY);
        Check.eq(CsUsdcBridge.RS_INACTIVE, r.status);
        Check.isTrue(!CsUsdcBridge.Status.leaveWithoutSignature(r, T0 + DAY + 180 * DAY - 1), "179.99 days");
        Check.isTrue(CsUsdcBridge.Status.leaveWithoutSignature(r, T0 + DAY + 180 * DAY), "180 days Inactive");
        // a change of reason while Inactive keeps inactiveSince
        for (int i = 0; i < 4; i++) {
            r.addOrphan(T0 + 2 * DAY + i);
        }
        update(reg, r, T0 + 2 * DAY + 5);
        Check.eq(T0 + DAY, r.inactiveSince);
        r.status = CsUsdcBridge.RS_EXITING;
        Check.isTrue(!CsUsdcBridge.Status.leaveWithoutSignature(r, T0 + 400 * DAY), "Exiting: no leave");
    }

    static void testVoluntaryLeaveKeepsTwoMembers() {
        CsUsdcBridge.Registry reg = world(3);
        CsUsdcBridge.Relayer a = reg.byId(0);
        CsUsdcBridge.Relayer b = reg.byId(1);
        CsUsdcBridge.Relayer c = reg.byId(2);
        reg.checkVoluntaryLeave(c, T0);
        c.status = CsUsdcBridge.RS_EXITING;
        CsUsdcBridge.SignerSetRecord s = reg.syncSignerSet(T0 + 1);
        Check.eq(1L, s.nonce);
        Check.eq(1L, c.exitNonce);
        Check.throwsPrefix("state", () -> reg.checkVoluntaryLeave(b, T0 + 2));
        // involuntary: b becomes Inactive; no set of 1 is recorded, the last one stays
        for (int i = 0; i < 4; i++) {
            b.addOrphan(T0 + i);
        }
        update(reg, b, T0 + 5);
        Check.eq(CsUsdcBridge.RS_INACTIVE, b.status);
        Check.isTrue(reg.syncSignerSet(T0 + 5) == null, "no set of 1 member");
        Check.eq(1L, reg.currentNonce());
        Check.eq(-1L, b.exitNonce);                                 // the first later set will be its exitNonce
        Check.isTrue(b.inSignerSet, "still in the last recorded set");
        // a is the only member now: its leave would leave no member → refused
        Check.throwsPrefix("state", () -> reg.checkVoluntaryLeave(a, T0 + 6));
        // b, not a member now, may leave
        reg.checkVoluntaryLeave(b, T0 + 6);
    }

    static void testFounderStatusAware() {
        CsUsdcBridge.Registry reg = world(3);
        for (CsUsdcBridge.Relayer r : reg.relayers.values()) {
            r.founder = true;
            r.founderKey = r.evmSigner;
        }
        CsUsdcBridge.Relayer c = reg.byId(2);
        Check.isTrue(c.isFounder(), "Active founder");
        c.status = CsUsdcBridge.RS_INACTIVE;
        Check.isTrue(c.isFounder(), "an Inactive founder still holds its key");
        c.status = CsUsdcBridge.RS_EXITING;
        Check.isTrue(!c.isFounder(), "Exiting: no founder");
        Check.isTrue(c.json(T0).contains("\"founder\":false"), c.json(T0));
        c.status = CsUsdcBridge.RS_EXITED;
        Check.isTrue(!c.isFounder(), "Exited: no founder");
        // foundersReachT counts the signer-set members (Decision 14) holding their set-0 key
        c.status = CsUsdcBridge.RS_ACTIVE;
        Check.isTrue(reg.foundersReachT(T0), "3 of 3");
        for (CsUsdcBridge.Relayer r : reg.relayers.values()) {
            if (r != c) {
                r.founder = false;
            }
        }
        Check.isTrue(!reg.foundersReachT(T0), "1 founder < T = 2");
        // a founder Inactive for divergence alone stays a member for 7 days and still counts
        CsUsdcBridge.Relayer a = reg.byId(0);
        a.founder = true;
        a.status = CsUsdcBridge.RS_INACTIVE;
        a.inactiveReasons = CsUsdcBridge.IR_DIVERGENCE;
        a.divergentSince = T0;
        Check.isTrue(reg.foundersReachT(T0 + 7 * DAY - 1), "2 founder members of 3: T = 2");
        Check.isTrue(!reg.foundersReachT(T0 + 7 * DAY), "out of the set after 7 days");
    }

    // ---- digests (§7.6) ---------------------------------------------------------------------------

    static byte[] h(int i) {
        return CsUsdcBridge.Keccak.hash(new byte[] {(byte) i, (byte) (i >> 8)});
    }

    static void testDigestSnapshotsKeepTwo() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        Check.isTrue(d.snapshot(-5) == null, "none");
        d.snapshot(100, new java.math.BigDecimal("1.500000"), 7, 2, 9);
        d.snapshot(100, new java.math.BigDecimal("9.000000"), 8, 3, 10);     // same period: the first call's
        d.snapshot(101, new java.math.BigDecimal("2.000000"), 8, 3, 10);
        d.snapshot(102, new java.math.BigDecimal("3.000000"), 9, 3, 11);
        Check.isTrue(d.snapshot(100) == null, "only 2 kept");
        Check.eq("{\"period\":101,\"totalSupply\":\"2.000000\",\"nextWithdrawalId\":8,\"signerNonce\":3,"
                + "\"mintedBelow\":10}", d.snapshot(101).json());
        Check.eq(102L, d.latest().period);
    }

    static void testDigestOnePerRelayerPerPeriod() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        Check.eq(1L, d.submit(10, h(1), 0));
        Check.eq(3L, d.submit(10, h(1), 1));
        Check.eq(3L, d.submit(10, h(1), 0));                       // the same hash again: the mask (fix 1)
        Check.isTrue(d.backs(10, h(1), 0) && !d.backs(10, h(2), 0), "backs");
        Check.throwsPrefix("limit", () -> d.submit(10, h(2), 1));
        Check.eq(1L, d.submit(11, h(2), 0));                       // another period
        d.submit(12, h(3), 0);                                      // a third period drops period 10
        Check.eq(2, d.periods());
        Check.throwsPrefix("time", () -> d.submit(10, h(1), 5));    // older than both kept
    }

    static void testDigestDivergenceMarks() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        d.submit(10, h(9), 3);                                      // the odd one out, early
        d.submit(10, h(1), 0);
        d.submit(10, h(1), 1);
        long mask = d.submit(10, h(1), 2);
        Check.eq(7L, mask);
        Check.eq(1L << 3, d.accept(10, h(1)));                      // earlier differing submitters
        Check.isTrue(d.isAccepted(10, h(1)), "accepted");
        Check.isTrue(!d.isAccepted(10, h(9)), "the other");
        Check.eq(0L, d.accept(10, h(1)));                           // once
        Check.eq(1L << 4, d.lateDiffering(10, 4));                  // a later differing submitter
        Check.throwsPrefix("limit", () -> d.submit(10, h(1), 4));   // it submitted once
        Check.eq(0x1fL, d.seen(10));
        Check.eq(0x18L, d.marked(10));
    }

    /** Task 9 fix 1: after a threshold drop the same hash again reaches the T of now. */
    static void testDigestRepeatAfterThresholdDrop() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        d.submit(10, h(1), 0);
        d.submit(10, h(1), 1);
        d.submit(10, h(2), 2);
        long three = 0x7L;                                          // slot 3 became Inactive: T(3) = 2
        long mask = d.submit(10, h(1), 0);
        Check.isTrue(Long.bitCount(mask & three) >= CsUsdcBridge.Registry.threshold(3), "reaches T now");
        Check.eq(1L << 2, d.accept(10, h(1)));
        Check.throwsPrefix("limit", () -> d.submit(10, h(1), 2));   // another hash than its own
    }

    // ---- bond release (C2; Task 9 fix 2) ----------------------------------------------------------

    static CsUsdcBridge.VaultView view(long signerNonce) {
        return CsUsdcBridge.Life.parseVault("0.000000|0|10000.000000|2000.000000|" + signerNonce + "|0|0");
    }

    static void testExitReleaseNeedsVaultAndTime() {
        CsUsdcBridge.Relayer r = new CsUsdcBridge.Relayer();
        r.status = CsUsdcBridge.RS_EXITING;
        r.exitAt = T0;
        r.exitNonce = 3;
        r.inSignerSet = false;
        long t30 = CsUsdcBridge.Status.EXIT_LOCK_MS;
        Check.throwsPrefix("state", () -> CsUsdcBridge.Status.checkExitRelease(r, view(2), T0 + 90 * DAY));
        Check.throwsPrefix("state", () -> CsUsdcBridge.Status.checkExitRelease(r, null, T0 + 90 * DAY));
        r.removedFromVaultAt = T0 + 10 * DAY;
        Check.throwsPrefix("time", () -> CsUsdcBridge.Status.checkExitRelease(r, view(3), T0 + 10 * DAY + t30 - 1));
        CsUsdcBridge.Status.checkExitRelease(r, view(3), T0 + 10 * DAY + t30);
        r.pausesMs = 25 * DAY;                                      // the pauses it started extend the lock
        Check.throwsPrefix("time", () -> CsUsdcBridge.Status.checkExitRelease(r, view(3), T0 + 55 * DAY - 1));
        CsUsdcBridge.Status.checkExitRelease(r, view(3), T0 + 55 * DAY);
    }

    /**
     * Task 9 fix 2: a relayer that became Active while no set of 2 could be recorded and left again
     * was never a vault signer (exitNonce -1, in no recorded set): only the time rule applies.
     */
    static void testNeverSignerBondReleasedByTime() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        CsUsdcBridge.Relayer b = RegistryTest.active(reg, 1, T0);
        Check.isTrue(reg.recordSignerSet(T0) != null, "set 0 of a, b");
        a.status = CsUsdcBridge.RS_INACTIVE;                        // involuntary: no member left, no set
        b.status = CsUsdcBridge.RS_INACTIVE;
        Check.isTrue(reg.syncSignerSet(T0 + 1) == null, "no set below 2");
        CsUsdcBridge.Relayer c = RegistryTest.active(reg, 2, T0 + 2);   // Active as the only member
        Check.isTrue(reg.syncSignerSet(T0 + 2) == null, "a set of 1 is never recorded");
        c.status = CsUsdcBridge.RS_EXITING;                         // leaves before any set held it
        c.exitAt = T0 + 3;
        Check.isTrue(reg.syncSignerSet(T0 + 3) == null, "nothing recorded");
        Check.isTrue(!c.inSignerSet && c.exitNonce < 0, "never a vault signer");
        Check.throwsPrefix("time", () -> CsUsdcBridge.Status.checkExitRelease(c, view(0),
                T0 + 3 + CsUsdcBridge.Status.EXIT_LOCK_MS - 1));
        CsUsdcBridge.Status.checkExitRelease(c, view(0), T0 + 3 + CsUsdcBridge.Status.EXIT_LOCK_MS);
        CsUsdcBridge.Status.checkExitRelease(c, null, T0 + 3 + CsUsdcBridge.Status.EXIT_LOCK_MS);
        // b was in set 0 and is still in it (no set recorded since): the vault rule stays
        b.status = CsUsdcBridge.RS_EXITING;
        b.exitAt = T0 + 3;
        Check.isTrue(b.inSignerSet && b.exitNonce < 0, "in the last recorded set");
        Check.throwsPrefix("state", () -> CsUsdcBridge.Status.checkExitRelease(b, view(0), T0 + 365 * DAY));
        Check.isTrue(a.inSignerSet, "a too");
    }

    static void testDigestBoundedNoEviction() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        for (int s = 0; s < 64; s++) {
            Check.eq(1L << s, d.submit(10, h(100 + s), s));          // every slot its own hash: all kept
        }
        Check.eq(64, d.hashes(10));
        Check.throwsPrefix("limit", () -> d.submit(10, h(1), 7));
    }

    static void testDigestClearSlot() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        d.submit(10, h(1), 0);
        d.submit(10, h(2), 5);
        d.clearSlot(5);                                             // slot 5 reused by a new relayer
        Check.eq(1, d.hashes(10));
        Check.eq(1L << 5, d.submit(10, h(3), 5));
    }
}
