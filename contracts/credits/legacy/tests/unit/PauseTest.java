/**
 * Pause, full pause and unpause (§8.9, §5.4 pause/approveUnpause; D2, D9, D16, H2, C1):
 * CsUsdcBridge.PauseState with a Registry, without an executor.
 */
final class PauseTest {

    static final long T0 = 1_700_000_000_000L;
    static final long HOUR = 3_600_000L;
    static final long DAY = 86_400_000L;

    static CsUsdcBridge.Registry seven() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < 7; i++) {
            RegistryTest.active(reg, i, T0);
        }
        return reg;
    }

    static CsUsdcBridge.Relayer r(CsUsdcBridge.Registry reg, long id) {
        return reg.relayers.get(id);
    }

    static void testOnePausePer7Days() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        Check.eq("paused", p.pause(r(reg, 0), "watchdog", T0));
        Check.isTrue(p.on);
        Check.eq(1L, p.nonce);
        Check.eq(0L, p.by);
        Check.eq(-1L, p.second);
        Check.eq(T0, p.since);
        Check.isTrue(!p.full(T0), "a single pauser: small withdrawals continue (D2)");
        Check.eq(T0, r(reg, 0).lastPauseAt);
        Check.eq(T0 + 7 * DAY, r(reg, 0).noPauseUntil);
        p.end(T0 + HOUR, reg, false);
        Check.isTrue(!p.on);
        Check.eq(HOUR, r(reg, 0).pausesMs);
        // the same relayer: not again for 7 days from its last pause
        Check.throwsPrefix("time", () -> p.pause(r(reg, 0), "again", T0 + 7 * DAY - 1));
        Check.isTrue(!p.on, "a refused pause changes nothing");
        Check.eq("paused", p.pause(r(reg, 0), "again", T0 + 7 * DAY));
        Check.eq(2L, p.nonce);
        // reason bounds
        CsUsdcBridge.PauseState q = new CsUsdcBridge.PauseState();
        Check.throwsPrefix("limit", () -> q.pause(r(reg, 1), "x".repeat(CsUsdcBridge.PauseState.MAX_REASON + 1), T0));
        Check.throwsPrefix("mismatch", () -> q.pause(r(reg, 1), "a\nb", T0));
        Check.isTrue(!q.on);
    }

    static void testSecondDistinctPauserMakesFull72h() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        Check.eq("full", p.pause(r(reg, 2), "second", T0 + HOUR));
        Check.eq(0L, p.by);
        Check.eq(2L, p.second);
        Check.eq(T0 + HOUR + 72 * HOUR, p.fullUntil);
        Check.eq(1L, p.nonce);  // one pause episode
        Check.isTrue(p.full(T0 + HOUR));
        Check.isTrue(p.full(T0 + HOUR + 72 * HOUR - 1));
        Check.eq(T0 + HOUR + 7 * DAY, r(reg, 2).noPauseUntil);  // the second pauser bears the limits too (D9)
        p.end(T0 + 10 * HOUR, reg, false);
        Check.eq(10 * HOUR, r(reg, 0).pausesMs);
        Check.eq(10 * HOUR, r(reg, 2).pausesMs);  // every pauser's lock is extended by the pause (C1)
        Check.isTrue(!p.full(T0 + 10 * HOUR));
        Check.eq(0L, p.fullUntil);
        Check.eq(-1L, p.by);
        Check.eq(-1L, p.second);
        Check.eq(0, p.pausers.size());
    }

    static void testSamePauserCannotEscalate() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        Check.throwsPrefix("state", () -> p.pause(r(reg, 0), "again", T0 + 1));
        Check.isTrue(!p.full(T0 + 1));
        Check.eq(-1L, p.second);
        // after 7 days in the same episode: still once per episode (the vault's pausedInEpisode)
        Check.throwsPrefix("state", () -> p.pause(r(reg, 0), "again", T0 + 8 * DAY));
        Check.isTrue(!p.full(T0 + 8 * DAY));
    }

    static void testFullFallsBackAfter72h() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        p.pause(r(reg, 1), "second", T0);
        long until = T0 + 72 * HOUR;
        Check.isTrue(p.full(until - 1));
        Check.isTrue(!p.full(until), "D16: the full level lasts at most 72 hours");
        Check.isTrue(p.on, "and falls back to the single-level pause");
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        Check.throwsPrefix("paused", () -> CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, life, p, until - 1));
        CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, life, p, until);
        Check.throwsPrefix("paused", () -> CsUsdcBridge.Gate.check(CsUsdcBridge.M_APPROVE_MINT, life, p, until));
    }

    static void testThirdDistinctRenews() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        p.pause(r(reg, 1), "second", T0);
        long later = T0 + 80 * HOUR;
        Check.isTrue(!p.full(later));
        Check.eq("full", p.pause(r(reg, 2), "third", later));
        Check.eq(later + 72 * HOUR, p.fullUntil);
        Check.eq(1L, p.second);  // the second pauser stays recorded
        Check.eq(3, p.pausers.size());
        Check.eq(later + 7 * DAY, r(reg, 2).noPauseUntil);  // counts as its one pause per 7 days
        // a fourth distinct relayer renews again
        Check.eq("full", p.pause(r(reg, 3), "fourth", later + 100 * HOUR));
        Check.eq(later + 172 * HOUR, p.fullUntil);
    }

    static void testPauserCannotRenewOwn() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        p.pause(r(reg, 1), "second", T0);
        long later = T0 + 8 * DAY;                         // past both cooldowns
        Check.throwsPrefix("state", () -> p.pause(r(reg, 0), "renew", later));
        Check.throwsPrefix("state", () -> p.pause(r(reg, 1), "renew", later));
        Check.isTrue(!p.full(later));
    }

    static void testUnpauseAtU() {
        CsUsdcBridge.Registry reg = seven();
        long active = reg.activeMask();
        int u = CsUsdcBridge.Registry.unpauseThreshold(7);
        Check.eq(5, u);
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        for (int s = 0; s < 4; s++) {
            Check.isTrue(!p.approve(s, false, u, active), "approval " + (s + 1));
        }
        Check.eq(4, p.approvals(active));
        Check.isTrue(!p.approve(3, false, u, active), "a repeat counts once");
        Check.isTrue(p.approve(4, false, u, active), "the fifth ends it");
        // approvals of relayers no longer Active do not count; a repeat re-counts after N drops
        CsUsdcBridge.PauseState q = new CsUsdcBridge.PauseState();
        q.pause(r(reg, 1), "first", T0);
        for (int s = 0; s < 4; s++) {
            q.approve(s, false, u, active);
        }
        long fewer = active & ~(1L << 5) & ~(1L << 6);    // N = 5 → U = 4
        Check.isTrue(q.approve(0, false, CsUsdcBridge.Registry.unpauseThreshold(5), fewer));
        q.clearSlot(0);
        Check.eq(0L, q.approveMask & 1L);
    }

    static void testUnfoundedMarksBothPausers() {
        CsUsdcBridge.Registry reg = seven();
        long active = reg.activeMask();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "first", T0);
        p.pause(r(reg, 1), "second", T0 + HOUR);
        long now = T0 + 2 * HOUR;
        for (int s = 2; s < 6; s++) {
            p.approve(s, true, 5, active);
        }
        Check.isTrue(!p.unfounded(5, active));
        Check.isTrue(p.approve(6, true, 5, active));
        Check.isTrue(p.unfounded(5, active));
        long touched = p.end(now, reg, true);
        Check.eq(3L, touched);  // the pausers' slots
        for (long id = 0; id < 2; id++) {
            CsUsdcBridge.Relayer x = r(reg, id);
            Check.eq(now + 30 * DAY, x.unfoundedUntil);
            Check.eq(now + 30 * DAY, x.noPauseUntil);  // no pause for 30 days (H2)
            Check.isTrue(CsUsdcBridge.Status.update(x, now, null, 4, active), "status changed");
            Check.eq(CsUsdcBridge.RS_INACTIVE, x.status);
            Check.eq(CsUsdcBridge.IR_UNFOUNDED, x.inactiveReasons);
            Check.throwsPrefix("time", () -> p.pause(x, "again", now + 30 * DAY - 1));
            CsUsdcBridge.Status.update(x, now + 30 * DAY, null, 4, active);
            Check.eq(CsUsdcBridge.RS_ACTIVE, x.status);
        }
        Check.eq(0L, r(reg, 2).unfoundedUntil);
        // founded (one approval not unfounded): nobody is marked
        CsUsdcBridge.Registry reg2 = seven();
        CsUsdcBridge.PauseState q = new CsUsdcBridge.PauseState();
        q.pause(r(reg2, 0), "first", T0);
        for (int s = 1; s < 6; s++) {
            q.approve(s, s != 3, 5, active);
        }
        Check.isTrue(!q.unfounded(5, active));
        q.end(now, reg2, false);
        Check.eq(0L, r(reg2, 0).unfoundedUntil);
        Check.eq(T0 + 7 * DAY, r(reg2, 0).noPauseUntil);
    }

    static void testMismatchPauseNotLiftedByApprovals() {
        CsUsdcBridge.Registry reg = seven();
        long active = reg.activeMask();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.mismatch(T0, 42L);
        Check.isTrue(p.on && p.mismatch);
        Check.eq(1L, p.nonce);
        Check.eq(-1L, p.by);
        Check.isTrue(p.full(T0 + 365 * DAY), "the mint-mismatch full pause does not expire");
        Check.throwsPrefix("mismatch", () -> p.approve(0, false, 5, active));
        // a relayer pausing during it is the first pauser, the level stays full by the mismatch
        Check.eq("paused", p.pause(r(reg, 0), "also", T0 + HOUR));
        Check.eq(0L, p.by);
        Check.eq(0L, p.fullUntil);
        // the conflict proposal (Task 16) clears the mismatch: the relayer pause remains, single level
        Check.isTrue(!p.clearMismatch(T0 + 2 * HOUR, reg));
        Check.isTrue(p.on && !p.mismatch && !p.full(T0 + 2 * HOUR));
        for (int s = 0; s < 5; s++) {
            p.approve(s, false, 5, active);
        }
        // a mismatch pause alone ends when cleared, with the end effects
        CsUsdcBridge.PauseState q = new CsUsdcBridge.PauseState();
        q.mismatch(T0, 7L);
        q.mismatch(T0 + 1, 8L);                            // a second conflict: same episode
        Check.eq(1L, q.nonce);
        Check.isTrue(q.clearMismatch(T0 + DAY, reg));
        Check.isTrue(!q.on);
    }

    static void testVoteClockAndPassedAtExtended() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.Relayer app = RegistryTest.add(reg, 9, T0);
        app.voteStart = T0;
        app.voteEnd = T0 + CsUsdcBridge.VOTE_MS;
        CsUsdcBridge.Relayer passed = RegistryTest.add(reg, 10, T0);
        passed.voteStart = T0;
        passed.voteEnd = T0 + CsUsdcBridge.VOTE_MS;
        passed.passedAt = T0 + DAY;
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.pause(r(reg, 0), "x", T0 + 2 * DAY);
        p.end(T0 + 5 * DAY, reg, false);
        Check.eq(T0 + CsUsdcBridge.VOTE_MS + 3 * DAY, app.voteEnd);
        Check.eq(T0 + 4 * DAY, passed.passedAt);  // passedAt + 90 days moves with the pause (Task 10 ruling)
    }

    static void testJsonAndBound() {
        CsUsdcBridge.Registry reg = seven();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        Check.eq("{\"on\":false,\"full\":false,\"mismatch\":false,\"nonce\":0,\"by\":-1,\"second\":-1,\"since\":0,"
                + "\"fullUntil\":0}", p.stateJson(T0));
        p.pause(r(reg, 0), "a", T0);
        p.pause(r(reg, 1), "b", T0);
        Check.eq("{\"on\":true,\"full\":true,\"mismatch\":false,\"nonce\":1,\"by\":0,\"second\":1,\"since\":" + T0
                + ",\"fullUntil\":" + (T0 + 72 * HOUR) + "}", p.stateJson(T0));
        String j = p.json(T0, 7, reg.activeMask());
        Check.isTrue(j.contains("\"reason\":\"b\"") && j.contains("\"pausers\":[0,1]") && j.contains("\"u\":5"), j);
    }
}
