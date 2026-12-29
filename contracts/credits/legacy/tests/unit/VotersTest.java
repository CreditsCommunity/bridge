import java.math.BigDecimal;

/**
 * Community voters and the admission vote after activation (§5.4 registerVoter, voteApplication,
 * activate; §5.1 voters; §5.8 voters; §8.5 step 5-6; D18, D19, D20; review findings 3, 5, 6, 9, 10):
 * CsUsdcBridge.Voters with a Registry and an Attest, without an executor.
 */
final class VotersTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long TODAY = T0 / DAY;
    static final String V = CsUsdcBridge.K_VOTERS;

    static String voter(int i) {
        return Keys.wallet(0x77, i);
    }

    static CsUsdcBridge.Relayer active(CsUsdcBridge.Registry reg, int i) {
        CsUsdcBridge.Relayer r = RegistryTest.add(reg, i, T0);
        r.status = CsUsdcBridge.RS_ACTIVE;
        return r;
    }

    /** An applicant in Normal at time at: Applied, vote open 14 days, conditions accepted true on its day. */
    static CsUsdcBridge.Relayer applicant(CsUsdcBridge.Registry reg, int i, long at) {
        CsUsdcBridge.Relayer r = RegistryTest.add(reg, i, at);
        r.voteStart = at;
        r.voteEnd = at + CsUsdcBridge.VOTE_MS;
        r.conditionsOkSince = (at / DAY) * DAY;
        r.condAcceptedDay = at / DAY;
        return r;
    }

    /** n voters registered at T0 and attested eligible on TODAY. */
    static CsUsdcBridge.Voters eligibleVoters(int n) {
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        for (int i = 0; i < n; i++) {
            int s = vs.register(voter(i), T0);
            vs.setEligibility(s, 1, TODAY);
        }
        return vs;
    }

    // ---- registration and eligibility (§5.1, finding 3) -----------------------------------------

    static void testRegisterUnknownUntilAttested() {
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        int s = vs.register(voter(1), T0);
        Check.eq(0, s);
        Check.eq(s, vs.find(voter(1)));
        Check.eq(-1, vs.find(voter(2)));
        Check.eq(-1, vs.eligible(s));                       // unknown until a voters attestation
        Check.isTrue(!vs.eligibleOn(s, TODAY));
        Check.eq(T0, vs.registeredAt(s));
        Check.throwsPrefix("state", () -> vs.register(voter(1), T0 + 1));      // once
        Check.throwsPrefix("address", () -> vs.register("not-an-address", T0));
        vs.setEligibility(s, 1, TODAY);
        Check.eq(1, vs.eligible(s));
        Check.isTrue(vs.eligibleOn(s, TODAY));
        Check.isTrue(vs.eligibleOn(s, TODAY + 89));
        Check.isTrue(!vs.eligibleOn(s, TODAY + 90));       // no positive for 90 days: not eligible
        vs.setEligibility(s, 0, TODAY + 1);
        Check.eq(0, vs.eligible(s));
        Check.isTrue(!vs.eligibleOn(s, TODAY + 1));
        vs.setEligibility(s, 1, TODAY);                     // a late acceptance of an older day changes nothing
        Check.eq(0, vs.eligible(s));
        Check.eq(1, vs.register(voter(2), T0));
        Check.eq(2, vs.count());
        Check.isTrue(vs.json(s).contains("\"eligible\":0"));
    }

    static void testEvictionWhenFull() {
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            Check.eq(i, vs.register(voter(i), T0 + i));
        }
        Check.throwsPrefix("limit", () -> vs.register(voter(5000), T0 + DAY));    // none ineligible
        vs.setEligibility(700, 0, TODAY);                   // accepted ineligible
        vs.setEligibility(300, 0, TODAY);
        int s = vs.register(voter(5000), T0 + DAY);
        Check.eq(300, s);                                   // the oldest ineligible one
        Check.eq(-1, vs.find(voter(300)));
        Check.eq(300, vs.find(voter(5000)));
        Check.eq(-1, vs.eligible(300));                     // a fresh record
        Check.eq(700, vs.register(voter(5001), T0 + DAY));
        Check.throwsPrefix("limit", () -> vs.register(voter(5002), T0 + DAY));
        Check.eq(CsUsdcBridge.MAX_VOTERS, vs.count());
    }

    static void testStaleEligibilityEvictable90Days() {
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            vs.register(voter(i), T0 + DAY + i);
        }
        vs.setEligibility(10, 1, TODAY + 1);               // positive on day +1: stale from day +91
        vs.setEligibility(20, 1, TODAY + 5);
        long day90 = T0 + 90 * DAY;                         // the never-attested ones registered on day +1
        Check.throwsPrefix("limit", () -> vs.register(voter(5000), day90));
        long day91 = T0 + 91 * DAY;
        Check.isTrue(vs.evictable(0, day91 / DAY));
        Check.isTrue(vs.evictable(10, day91 / DAY));
        Check.isTrue(!vs.evictable(20, day91 / DAY));
        Check.eq(0, vs.register(voter(5000), day91));      // oldest registration first (slot 0)
        Check.eq(1, vs.register(voter(5001), day91));
        CsUsdcBridge.Voters ws = new CsUsdcBridge.Voters();
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            ws.register(voter(i), T0 + DAY + (CsUsdcBridge.MAX_VOTERS - i));   // the last slot is the oldest
            ws.setEligibility(i, 1, TODAY + 1);
        }
        Check.eq(CsUsdcBridge.MAX_VOTERS - 1, ws.register(voter(5000), day91));
    }

    // ---- voting (§5.4 voteApplication, finding 10) ----------------------------------------------

    static void testBitmapOneVotePerSlot() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        active(reg, 1);
        active(reg, 2);
        CsUsdcBridge.Voters vs = eligibleVoters(CsUsdcBridge.MAX_VOTERS);
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 1);
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            CsUsdcBridge.Voters.vote(app, vs, reg, voter(i), i % 2 == 0, T0 + 2);
        }
        Check.eq(128, app.voted.length);                    // a 1,024-bit bitmap of voter slots
        for (byte b : app.voted) {
            Check.eq((byte) -1, b);
        }
        Check.eq(512, app.votesYesVoters);
        Check.eq(512, app.votesNo);
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i += 257) {
            final int k = i;
            Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(k), true, T0 + 3));
        }
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 3);       // an active relayer
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, false, T0 + 4));
        Check.eq(1, app.votesYesRelayers);
        Check.eq(1L, app.votedRelayerMask);
    }

    static void testVoteRules() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        int early = vs.register(voter(1), T0);
        vs.setEligibility(early, 1, TODAY);
        int unknown = vs.register(voter(2), T0);
        int no = vs.register(voter(3), T0);
        vs.setEligibility(no, 0, TODAY);
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 10);
        int late = vs.register(voter(4), T0 + 10);          // registered at appliedAt: not before it
        vs.setEligibility(late, 1, TODAY);
        int own = vs.register(app.nodeWallet, T0);         // the applicant's node wallet as a voter
        vs.setEligibility(own, 1, TODAY);
        String m = Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(4), true, T0 + 11));
        Check.isTrue(m.contains("after the application"), m);
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(2), true, T0 + 11));
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(3), true, T0 + 11));
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(9), true, T0 + 11));
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, app.nodeWallet, true, T0 + 11));
        Check.throwsPrefix("time", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, app.voteEnd));
        CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, app.voteEnd - 1);
        app.status = CsUsdcBridge.RS_ACTIVE;
        Check.throwsPrefix("state", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, T0 + 11));
        Check.eq(-1, vs.eligible(unknown));
    }

    /**
     * Task 10 ruling (applied in Task 14): during a pause a vote is checked against the extended end,
     * voteEnd + the time paused so far (when the vote was still running at the pause start), so a
     * vote is not refused just before onUnpause moves voteEnd.
     */
    static void testVoteDuringPauseUsesExtendedEnd() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0);
        CsUsdcBridge.Voters vs = eligibleVoters(3);
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 10);
        long end = app.voteEnd;
        long since = end - DAY;                             // paused one day before the end
        CsUsdcBridge.Voters.vote(app, vs, reg, voter(0), true, end + DAY / 2, since);
        Check.throwsPrefix("time", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, end + DAY / 2));
        // a pause that began after the end does not reopen it
        Check.throwsPrefix("time", () -> CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, end + 5, end));
        Check.eq(end, app.voteEnd);  // the stored end moves only at the unpause
    }

    /**
     * D19: yesRelayers ≥ ceil(N/3) and yesTotal ≥ ceil(E/3), E = eligible voters registered before
     * appliedAt ∪ active relayers, each wallet once. N = 3, 6 voters: E = 9, so 1 relayer yes and 3
     * yes in all; passes at the third yes, not the second.
     */
    static void testTallyThirds() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        CsUsdcBridge.Relayer r1 = active(reg, 1);
        active(reg, 2);
        CsUsdcBridge.Voters vs = eligibleVoters(6);
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 1);
        int[] t = CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 2);
        Check.eq("[0, 3, 0, 9]", java.util.Arrays.toString(t));
        CsUsdcBridge.Voters.vote(app, vs, reg, voter(0), true, T0 + 2);
        CsUsdcBridge.Voters.vote(app, vs, reg, voter(1), true, T0 + 2);
        t = CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 2);
        Check.eq("[0, 3, 2, 9]", java.util.Arrays.toString(t));
        Check.isTrue(!CsUsdcBridge.Voters.passes(t));
        Check.eq(0L, app.passedAt);
        CsUsdcBridge.Voters.vote(app, vs, reg, voter(2), true, T0 + 3);
        t = CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 3);
        Check.isTrue(!CsUsdcBridge.Voters.passes(t));      // 3 of 9, but no relayer: 0 < ceil(3/3)
        CsUsdcBridge.Voters.vote(app, vs, reg, r1.nodeWallet, false, T0 + 3);
        Check.isTrue(!CsUsdcBridge.Voters.passes(CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 3)));
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 4);
        t = CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 4);
        Check.eq("[1, 3, 4, 9]", java.util.Arrays.toString(t));
        Check.isTrue(CsUsdcBridge.Voters.passes(t));
        Check.eq(T0 + 4, app.passedAt);                     // recorded by the vote that passed it
        // a relayer's yes counts while it is Active; a voter's yes stays counted (D18)
        r0.status = CsUsdcBridge.RS_INACTIVE;
        vs.setEligibility(0, 0, TODAY + 1);
        t = CsUsdcBridge.Voters.tally(app, vs, reg, T0 + DAY);
        Check.eq("[0, 2, 3, 7]", java.util.Arrays.toString(t));
    }

    /** E counts a wallet that is both an eligible voter and an active relayer once; its vote is one vote. */
    static void testWalletCountedOnce() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        active(reg, 1);
        active(reg, 2);
        CsUsdcBridge.Voters vs = eligibleVoters(3);
        int s = vs.register(r0.nodeWallet, T0);
        vs.setEligibility(s, 1, TODAY);
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 1);
        Check.eq(6, CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 2)[3]);        // 3 voters + 3 relayers, r0 once
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 2);
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 3));
        Check.eq(1, CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 2)[2]);
        // an Inactive relayer that is a voter votes as a voter, once; when Active again it cannot vote again
        CsUsdcBridge.Relayer app2 = applicant(reg, 4, T0 + 1);
        r0.status = CsUsdcBridge.RS_INACTIVE;
        CsUsdcBridge.Voters.vote(app2, vs, reg, r0.nodeWallet, true, T0 + 2);
        Check.eq(1, app2.votesYesVoters);
        r0.status = CsUsdcBridge.RS_ACTIVE;
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app2, vs, reg, r0.nodeWallet, true, T0 + 3));
        Check.eq(1, CsUsdcBridge.Voters.tally(app2, vs, reg, T0 + 3)[2]);
    }

    /** N = 0 never admits: at least one relayer yes and one yes in all. */
    static void testNoActiveRelayerNoPass() {
        Check.isTrue(!CsUsdcBridge.Voters.passes(new int[] {0, 0, 5, 9}));
        Check.isTrue(!CsUsdcBridge.Voters.passes(new int[] {1, 1, 0, 0}));
        Check.isTrue(CsUsdcBridge.Voters.passes(new int[] {1, 1, 1, 1}));
        Check.isTrue(CsUsdcBridge.Voters.passes(new int[] {1, 3, 3, 9}));
        Check.isTrue(!CsUsdcBridge.Voters.passes(new int[] {1, 4, 3, 9}));     // ceil(4/3) = 2
        Check.isTrue(!CsUsdcBridge.Voters.passes(new int[] {2, 4, 3, 10}));    // ceil(10/3) = 4
    }

    // ---- activate (§5.4, §8.5 step 6, D20) -------------------------------------------------------

    static void testActivateRejectsAfterVoteEnd() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0);
        active(reg, 1);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0);
        int slot = app.slot;
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.activate(app, vs, reg, T0 + DAY));
        Check.eq(CsUsdcBridge.RS_APPLIED, app.status);
        Check.eq("Rejected", CsUsdcBridge.Voters.activate(app, vs, reg, app.voteEnd));
        Check.eq(CsUsdcBridge.RS_REJECTED, app.status);
        Check.eq(app.voteEnd, app.rejectedAt);
        Check.eq(-1, app.slot);                             // a terminal record holds no slot
        Check.eq(slot, reg.freeSlot());
        Check.throwsPrefix("state", () -> CsUsdcBridge.Voters.activate(app, vs, reg, app.voteEnd + 1));
    }

    static void testActivateWaitsForFreshConditions() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        active(reg, 1);
        active(reg, 2);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0);
        long t3 = T0 + 3 * DAY;
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, t3);       // E = N = 3: one yes passes
        Check.eq(t3, app.passedAt);
        Check.eq("passed", CsUsdcBridge.Voters.activate(app, vs, reg, t3));   // conditions 3 days old
        Check.eq(CsUsdcBridge.RS_APPLIED, app.status);
        app.condAcceptedDay = t3 / DAY - 1;                 // accepted true yesterday: fresh enough
        Check.eq("Active", CsUsdcBridge.Voters.activate(app, vs, reg, t3 + 1));
        Check.eq(CsUsdcBridge.RS_ACTIVE, app.status);
        Check.eq(t3 + 1, app.activatedAt);
        Check.isTrue(app.voted == null, "vote data dropped once Active");
        Check.eq(4, reg.activeCount());
    }

    static void testPassedRetriesFor90Days() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0);
        app.conditionsOkSince = 0;                          // the last decided day failed
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 1);
        Check.eq("passed", CsUsdcBridge.Voters.activate(app, vs, reg, app.voteEnd + 1));   // past voteEnd: passed holds
        Check.eq("passed", CsUsdcBridge.Voters.activate(app, vs, reg, T0 + 1 + CsUsdcBridge.PASSED_RETRY_MS - 1));
        Check.eq("Rejected", CsUsdcBridge.Voters.activate(app, vs, reg, T0 + 1 + CsUsdcBridge.PASSED_RETRY_MS));
    }

    /**
     * Requirement a and fix 2: an applicant left Applied by Bootstrap gets its vote from the start of
     * Normal (voteStart, voteEnd): voters registered before the start of Normal count, not only those
     * before its Bootstrap appliedAt.
     */
    static void testOpenVotesForCarriedApplicants() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        CsUsdcBridge.Relayer carried = RegistryTest.add(reg, 1, T0);
        CsUsdcBridge.Relayer later = applicant(reg, 2, T0 + 5);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        for (int i = 0; i < 3; i++) {                       // registered after the Bootstrap application
            vs.register(voter(i), T0 + 10 + i);
            vs.setEligibility(i, 1, TODAY + 1);
        }
        CsUsdcBridge.Voters.openVotes(reg, T0 + DAY);
        Check.eq(T0 + DAY, carried.voteStart);
        Check.eq(T0 + DAY + CsUsdcBridge.VOTE_MS, carried.voteEnd);
        Check.eq(T0 + 5, later.voteStart);
        Check.eq(T0 + 5 + CsUsdcBridge.VOTE_MS, later.voteEnd);
        long now = T0 + DAY + 1;
        Check.eq("[0, 1, 0, 4]", java.util.Arrays.toString(CsUsdcBridge.Voters.tally(carried, vs, reg, now)));
        CsUsdcBridge.Voters.vote(carried, vs, reg, r0.nodeWallet, true, now);
        Check.eq(0L, carried.passedAt);                     // the relayer alone: 1 of ceil(4/3) = 2
        CsUsdcBridge.Voters.vote(carried, vs, reg, voter(0), true, now);
        Check.eq(now, carried.passedAt);
    }

    /**
     * Fix 1: an eligible voter X votes yes as a voter, is accepted false; a registration on a full
     * table must not evict it while it has a vote on an open application (else X, admitted as a
     * relayer, could vote again: vs.find(X) = -1). Another evictable voter goes, or `limit`.
     */
    static void testVoterWithOpenVoteNotEvicted() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0);
        String x = RegistryTest.node(5);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        int xs = vs.register(x, T0);
        vs.setEligibility(xs, 1, TODAY);
        for (int i = 1; i < CsUsdcBridge.MAX_VOTERS; i++) {
            vs.register(voter(i), T0);
        }
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0 + 1);
        CsUsdcBridge.Voters.vote(app, vs, reg, x, true, T0 + 2);
        vs.setEligibility(xs, 0, TODAY + 1);                // accepted false: evictable but for its vote
        Check.throwsPrefix("limit", () -> vs.register(voter(5000), T0 + DAY + 1, reg));
        vs.setEligibility(7, 0, TODAY + 1);
        Check.eq(7, vs.register(voter(5000), T0 + DAY + 1, reg));
        Check.eq(xs, vs.find(x));
        CsUsdcBridge.Relayer rx = RegistryTest.add(reg, 5, T0 + 2 * DAY);   // X admitted as a relayer
        rx.status = CsUsdcBridge.RS_ACTIVE;
        Check.throwsPrefix("vote", () -> CsUsdcBridge.Voters.vote(app, vs, reg, x, true, T0 + 2 * DAY));
        Check.eq(1, CsUsdcBridge.Voters.tally(app, vs, reg, T0 + 2 * DAY)[2]);
        app.status = CsUsdcBridge.RS_ACTIVE;                // no open application holds X's vote any more
        Check.eq(xs, vs.register(voter(5001), T0 + DAY + 2, reg));
    }

    /** Finding 9: the vote clock stops while paused (Task 14 calls onUnpause). */
    static void testOnUnpauseMovesVoteEnd() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = applicant(reg, 1, T0);
        CsUsdcBridge.Relayer b = applicant(reg, 2, T0 - CsUsdcBridge.VOTE_MS);   // ended before the pause
        long endA = a.voteEnd;
        long endB = b.voteEnd;
        CsUsdcBridge.Voters.onUnpause(reg, T0 + DAY, T0 + 3 * DAY);
        Check.eq(endA + 2 * DAY, a.voteEnd);
        Check.eq(endB, b.voteEnd);
    }

    /** Decision 8: a relayer slot given to a new record leaves the open votes (the old holder is gone). */
    static void testRelayerSlotReuseClearsVotes() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r0 = active(reg, 0);
        active(reg, 1);
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        CsUsdcBridge.Relayer app = applicant(reg, 3, T0);
        CsUsdcBridge.Voters.vote(app, vs, reg, r0.nodeWallet, true, T0 + 1);
        Check.eq(1L << r0.slot, app.yesRelayerMask);
        CsUsdcBridge.Voters.clearRelayerSlot(reg, r0.slot);
        Check.eq(0L, app.yesRelayerMask);
        Check.eq(0L, app.votedRelayerMask);
    }

    // ---- the voters attestation tally (§5.8, Decision 9) ----------------------------------------

    static void testVotersChunksTallied() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long[] s0 = {0, 1};
        long[] s1 = {64};
        Check.isTrue(!a.submitChunk(V, TODAY, 0, 3, s0, new int[] {1, 0}));
        Check.isTrue(!a.submitChunk(V, TODAY, 1, 3, s1, new int[] {-1}));     // another chunk: a new submission
        Check.isTrue(a.submitChunk(V, TODAY, 0, 3, s0, new int[] {1, 0}));    // the same again: a repeat
        Check.isTrue(a.submitChunk(V, TODAY, 0, 3, new long[] {1}, new int[] {0}));
        Check.throwsPrefix("limit", () -> a.submitChunk(V, TODAY, 0, 3, s0, new int[] {1, 1}));   // another payload
        Check.throwsPrefix("limit", () -> a.submitChunk(V, TODAY, 1, 3, s1, new int[] {1}));
        // a wallet in two chunks with opposite values
        Check.throwsPrefix("mismatch", () -> a.submitChunk(V, TODAY, 2, 3, new long[] {0}, new int[] {0}));
        Check.eq(1L << 3, a.masks(V, TODAY, 0, 0)[0]);
        Check.eq(1L << 3, a.masks(V, TODAY, 1, 0)[1]);
        Check.eq(1L << 3, a.submitted(V, TODAY));
        a.submitChunk(V, TODAY, 0, 4, s0, new int[] {1, 1});
        a.decide(V, TODAY, 0, 0, CsUsdcBridge.Attest.YES);
        a.clearSubject(V, 0);                               // voter slot 0 given to another wallet
        Check.eq(0L, a.masks(V, TODAY, 0, 0)[0]);
        Check.eq(0, a.decided(V, TODAY, 0, 0));
        Check.eq((1L << 3) | (1L << 4), a.masks(V, TODAY, 1, 0)[0] | a.masks(V, TODAY, 1, 0)[1]);
        a.clearSlot(3);                                     // relayer slot 3 given to another relayer
        Check.isTrue(!a.submitChunk(V, TODAY, 0, 3, s0, new int[] {0, 0}));
        Check.throwsPrefix("limit", () -> a.submitChunk(V, TODAY, 16, 5, s0, new int[] {1, 1}));
        a.submitChunk(V, TODAY - 1, 0, 3, s0, new int[] {1, 1});
        Check.throwsPrefix("time", () -> a.submitChunk(V, TODAY - 2, 0, 3, s0, new int[] {1, 1}));
    }

    /** The relayer data that an applicant's vote adds stays small (state budget, D24). */
    static void testVoteDataSize() throws Exception {
        CsUsdcBridge.Relayer r = new CsUsdcBridge.Relayer();
        r.bondCs = BigDecimal.ONE;
        int before = StateBudgetTest.ser(r);
        r.voted = new byte[128];
        Check.isTrue(StateBudgetTest.ser(r) - before <= 160, "voted bitmap ≤ 160 bytes");
    }
}
