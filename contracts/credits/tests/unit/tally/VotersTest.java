import java.util.Arrays;

/**
 * Tally's voters and community vote at module level (plan Task 29; spec §5.9.2, D18, D19; legacy VotersTest moved): the
 * voter table (registration, eligibility, eviction), the voters attestation tally, the vote on the applications of the
 * mirror, the outcome records and the gate. The public methods of the contract need the executor (the stub throws on the
 * clock); the wiring is tested on the executor (harness/tally). A copy of 14 members: T = 7, a majority of 8.
 */
final class VotersTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long TODAY = T0 / DAY;
    static final long VOTE_MS = 14 * DAY;
    static final byte[] BRIDGE = Keys.key(1, 0);

    static byte[] voter(int i) {
        return Keys.key(0x77, i);
    }

    static byte[] node(int i) {
        return Keys.key(2, i);
    }

    static byte[] none() {
        return new byte[CsUsdcTally.Voters.MAX / 8];
    }

    static CsUsdcTally.Members members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return CsUsdcTally.Members.parse(b.toString());
    }

    static CsUsdcTally.Cert status(long seq, long id, byte[] node, int st, long voteStart, long voteEnd) {
        return CsUsdcTally.Cert.parse("RelayerStatus", seq + "|" + id + "|" + CsUsdcTally.Enc.of(node) + "|" + st + "|"
                + CsUsdcTally.Enc.of(Keys.key(3, (int) id)) + "|" + voteStart + "|" + voteEnd, "", BRIDGE);
    }

    /** n members as Active records (id 100 + i, slot i) and the applicants of the given ids as Applied with a vote window at at. */
    static CsUsdcTally.Mirror mirror(int n, long at, long... applicants) {
        CsUsdcTally.Mirror m = new CsUsdcTally.Mirror();
        for (int i = 0; i < n; i++) {
            Check.eq(1L, m.apply(status(i + 1, 100 + i, node(i), 1, 0, 0), T0)[0]);
        }
        for (long id : applicants) {
            Check.eq(1L, m.apply(status(500 + id, id, node(900 + (int) id), 0, at, at + VOTE_MS), T0)[0]);
        }
        return m;
    }

    /** n voters registered at T0 and attested eligible on TODAY. */
    static CsUsdcTally.Voters eligible(int n) {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < n; i++) {
            int s = vs.register(voter(i), T0, none());
            vs.setEligibility(s, 1, TODAY);
        }
        return vs;
    }

    static CsUsdcTally.Budget budget() {
        return new CsUsdcTally.Budget(50);
    }

    // ---- registration, eligibility, eviction (§5.1, finding 3) ------------------------------------

    static void testRegisterUnknownUntilAttested() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        int s = vs.register(voter(1), T0, none());
        Check.eq(0, s);
        Check.eq(s, vs.findKey(voter(1)));
        Check.eq(-1, vs.findKey(voter(2)));
        Check.eq(-1, vs.eligible(s));
        Check.isTrue(!vs.eligibleOn(s, TODAY));
        Check.eq(T0, vs.registeredAt(s));
        Check.throwsPrefix("state", () -> vs.register(voter(1), T0 + 1, none()));     // once: no reset of what it holds
        vs.setEligibility(s, 1, TODAY);
        Check.isTrue(vs.eligibleOn(s, TODAY + 89));
        Check.isTrue(!vs.eligibleOn(s, TODAY + 90));
        vs.setEligibility(s, 0, TODAY + 1);
        Check.eq(0, vs.eligible(s));
        vs.setEligibility(s, 1, TODAY);                    // a late acceptance of an older day changes nothing
        Check.eq(0, vs.eligible(s));
        Check.eq(1, vs.register(voter(2), T0, none()));
        Check.eq(2, vs.count());
        Check.isTrue(vs.json(s, true).contains("\"eligible\":0"));
        Check.isTrue(vs.json(s, true).contains("\"lastPositiveDay\":" + TODAY));
        Check.eq("", vs.json(5, true));
    }

    static void testEvictionWhenFull() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < CsUsdcTally.Voters.MAX; i++) {
            Check.eq(i, vs.register(voter(i), T0 + i, none()));
        }
        Check.throwsPrefix("limit", () -> vs.register(voter(5000), T0 + DAY, none()));
        vs.setEligibility(700, 0, TODAY);
        vs.setEligibility(300, 0, TODAY);
        Check.eq(300, vs.register(voter(5000), T0 + DAY, none()));         // the oldest evictable one
        Check.eq(-1, vs.findKey(voter(300)));
        Check.eq(-1, vs.eligible(300));                                     // a fresh record
        Check.eq(700, vs.register(voter(5001), T0 + DAY, none()));
        Check.throwsPrefix("limit", () -> vs.register(voter(5002), T0 + DAY, none()));
        Check.eq(CsUsdcTally.Voters.MAX, vs.count());
    }

    static void testStaleEvictable90Days() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < CsUsdcTally.Voters.MAX; i++) {
            vs.register(voter(i), T0 + DAY + i, none());
        }
        vs.setEligibility(10, 1, TODAY + 1);
        vs.setEligibility(20, 1, TODAY + 5);
        Check.throwsPrefix("limit", () -> vs.register(voter(5000), T0 + 90 * DAY, none()));
        long day91 = T0 + 91 * DAY;
        Check.isTrue(vs.evictable(10, day91 / DAY));
        Check.isTrue(!vs.evictable(20, day91 / DAY));
        Check.eq(0, vs.register(voter(5000), day91, none()));
        Check.eq(1, vs.register(voter(5001), day91, none()));
    }

    /** The lazy step frees stale voters lowest slot first, one budget unit each; the rest waits; the table shrinks. */
    static void testLazyEvictionChargesTheBudget() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < 5; i++) {
            vs.register(voter(i), T0, none());
        }
        vs.setEligibility(3, 1, TODAY + 80);               // fresh positive: never stale in this window
        long late = T0 + 91 * DAY;
        CsUsdcTally.Budget b = new CsUsdcTally.Budget(2);
        vs.evictStale(late, none(), b);
        Check.eq(2, b.used);
        Check.eq(-1, vs.findKey(voter(0)));
        Check.eq(-1, vs.findKey(voter(1)));
        Check.isTrue(vs.findKey(voter(2)) >= 0);
        vs.evictStale(late, none(), budget());
        Check.eq(-1, vs.findKey(voter(2)));
        Check.eq(-1, vs.findKey(voter(4)));
        Check.eq(1, vs.count());
        Check.eq(4, vs.slots());                            // slot 4 (free, at the end) dropped, slot 3 stays
        Check.isTrue(vs.findKey(voter(3)) == 3);
        vs.evictStale(late, none(), budget());
        Check.eq(4, vs.slots());
    }

    /** Eviction never drops a voter with an open vote, at a registration or in the lazy step (Fix 1 of the legacy). */
    static void testVoterWithOpenVoteNotEvicted() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        CsUsdcTally.Mirror mir = mirror(3, T0 + 1, 900);
        CsUsdcTally.Votes votes = new CsUsdcTally.Votes();
        byte[] x = voter(5000);
        int xs = vs.register(x, T0, none());
        vs.setEligibility(xs, 1, TODAY);
        for (int i = 1; i < CsUsdcTally.Voters.MAX; i++) {
            vs.register(voter(i), T0, none());
        }
        votes.vote(mir, mir.slotOfId(900), vs, members(3), x, true, T0 + 2);
        vs.setEligibility(xs, 0, TODAY + 1);               // accepted false: evictable but for its vote
        Check.throwsPrefix("limit", () -> vs.register(voter(7000), T0 + DAY + 1, votes.held()));
        vs.setEligibility(7, 0, TODAY + 1);
        Check.eq(7, vs.register(voter(7000), T0 + DAY + 1, votes.held()));
        Check.eq(xs, vs.findKey(x));
        vs.evictStale(T0 + 200 * DAY, votes.held(), budget());           // stale for 200 days: still kept by its vote
        Check.eq(xs, vs.findKey(x));
        Check.eq(-1, vs.findKey(voter(1)));                              // the others went (all stale)
        // once the application is decided its votes are dropped and the voter is evictable again
        votes.apps[mir.slotOfId(900)].voted = null;
        vs.evictStale(T0 + 200 * DAY, votes.held(), budget());
        Check.eq(-1, vs.findKey(x));
    }

    static String wallets(int from, int count, String values) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < count; i++) {
            b.append(i == 0 ? "" : ",").append(CsUsdcTally.Enc.encode(voter(from + i))).append(':').append(values.charAt(i % values.length()));
        }
        return b.toString();
    }

    static final long ATT = 0x3fffL;                        // the slots of 14 members

    /** Pending (undecided) evidence protects a voter from eviction; a decided element or a pruned period does not. */
    static void testPendingEvidenceProtectsUntilDecidedOrPruned() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < CsUsdcTally.Voters.MAX; i++) {
            vs.register(voter(i), T0, none());
        }
        long t = T0 + 91 * DAY;                              // every voter is stale now
        long today = t / DAY;
        Check.eq("pending 1", vs.submit(0, today, 0, "0|1|" + wallets(0, 2, "10"), today, ATT, 14));
        Check.isTrue(vs.evidence(0) && vs.evidence(1) && !vs.evidence(2));
        Check.eq(2, vs.register(voter(5000), t, none()));    // slots 0 and 1 are kept: the next oldest goes
        for (int me = 1; me < 6; me++) {
            vs.submit(me, today, 0, "0|1|" + wallets(0, 2, "10"), today, ATT, 14);
        }
        Check.eq("pending 7", vs.submit(6, today, 0, "0|1|" + wallets(0, 2, "10"), today, ATT, 14));   // voter 0 true at T = 7
        Check.eq(1, vs.eligible(0));
        Check.eq("accepted", vs.submit(7, today, 0, "0|1|" + wallets(0, 2, "10"), today, ATT, 14));    // voter 1 false at 8
        Check.eq(0, vs.eligible(1));
        Check.isTrue(!vs.evidence(0) && !vs.evidence(1));
        Check.eq(1, vs.register(voter(5001), t, none()));    // decided: no longer kept, false, the oldest evictable
    }

    static void testPendingPeriodsArePrunedByTime() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        vs.register(voter(0), T0, none());
        Check.eq("pending 1", vs.submit(0, TODAY, 0, "0|1|" + wallets(0, 1, "1"), TODAY, ATT, 14));
        Check.isTrue(vs.evidence(0));
        CsUsdcTally.Budget b = budget();
        vs.prune(TODAY + 1, b);                              // yesterday is still kept
        Check.eq(0, b.used);
        Check.isTrue(vs.evidence(0));
        vs.prune(TODAY + 2, b);
        Check.eq(1, b.used);
        Check.isTrue(!vs.evidence(0));
        Check.isTrue(vs.chunkMasks.isEmpty() && vs.tallies.elems.isEmpty());
    }

    // ---- the voters attestation (§5.9.2, Decision 9) -------------------------------------------------

    static void testSubmitRulesAndChunks() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        for (int i = 0; i < 70; i++) {
            vs.register(voter(i), T0, none());
        }
        String ok = "0|2|" + wallets(0, 64, "1");
        Check.throwsPrefix("time", () -> vs.submit(0, TODAY - 2, 0, ok, TODAY, ATT, 14));
        Check.throwsPrefix("time", () -> vs.submit(0, TODAY + 1, 0, ok, TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 1, ok, TODAY, ATT, 14));              // chunk argument != index
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|17|" + wallets(0, 64, "1"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|0|" + wallets(0, 64, "1"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|2|" + wallets(0, 63, "1"), TODAY, ATT, 14));   // 64 but the last
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|1|" + wallets(0, 65, "1"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|1|" + wallets(0, 2, "1x"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|1|" + wallets(0, 1, "2"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|1|" + CsUsdcTally.Enc.encode(voter(1)) + ":1,"
                + CsUsdcTally.Enc.encode(voter(0)) + ":1", TODAY, ATT, 14));                          // not sorted
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|1|bad:1", TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 0, "0|2|", TODAY, ATT, 14));           // an empty chunk of two
        Check.throwsPrefix("not relayer", () -> vs.submit(64, TODAY, 0, ok, TODAY, ATT, 14));
        Check.eq(0, vs.chunkMasks.size());                                                              // nothing was recorded
        Check.eq("pending 1", vs.submit(0, TODAY, 0, ok, TODAY, ATT, 14));
        Check.eq("pending 1", vs.submit(0, TODAY, 0, ok, TODAY, ATT, 14));                              // a repeat records nothing
        Check.throwsPrefix("limit", () -> vs.submit(0, TODAY, 0, "0|2|" + wallets(0, 64, "0"), TODAY, ATT, 14));
        // the second chunk (voters 64..69) is its own submission; an opposite value for a voter of another chunk is `mismatch`
        Check.eq("pending 1", vs.submit(0, TODAY, 1, "1|2|" + wallets(64, 6, "1"), TODAY, ATT, 14));
        Check.throwsPrefix("mismatch", () -> vs.submit(0, TODAY, 1, "1|2|" + wallets(63, 7, "1") + "x", TODAY, ATT, 14));
        Check.eq("pending 2", vs.submit(1, TODAY, 1, "1|2|" + wallets(64, 6, "0"), TODAY, ATT, 14));
        // unknown wallets are skipped: nothing definite, nothing decided
        Check.eq("pending 2", vs.submit(2, TODAY, 0, "0|1|" + CsUsdcTally.Enc.encode(voter(900)) + ":1", TODAY, ATT, 14));
        // a threshold drop re-evaluates a repeat: with 6 members T = 4 and member 0's first chunk was one of 4
        for (int me : new int[] {1, 3, 4}) {
            vs.submit(me, TODAY, 0, ok, TODAY, ATT, 14);
        }
        Check.eq(-1, vs.eligible(0));                                                                    // 4 of 14: T = 7
        Check.eq("accepted", vs.submit(0, TODAY, 0, ok, TODAY, 0x3fL, 6));                              // repeat at n = 6, T = 4
        Check.eq(1, vs.eligible(0));
        Check.eq(1, vs.eligible(63));
    }

    static void testDecidedNegativeAtMajorityAndLatestDayWins() {
        CsUsdcTally.Voters vs = new CsUsdcTally.Voters();
        vs.register(voter(0), T0, none());
        String p = "0|1|" + wallets(0, 1, "0");
        for (int me = 0; me < 7; me++) {
            Check.isTrue(vs.submit(me, TODAY, 0, p, TODAY, ATT, 14).startsWith("pending"));
        }
        Check.eq(-1, vs.eligible(0));                                                                   // 7 of 14 is no majority
        Check.eq("accepted", vs.submit(7, TODAY, 0, p, TODAY, ATT, 14));
        Check.eq(0, vs.eligible(0));
        // yesterday's value, decided later, changes nothing (the latest decided day wins)
        String q = "0|1|" + wallets(0, 1, "1");
        for (int me = 0; me < 7; me++) {
            vs.submit(me, TODAY - 1, 0, q, TODAY, ATT, 14);
        }
        Check.eq(0, vs.eligible(0));
        // a free slot's old tally is cleared at a registration of another wallet
        CsUsdcTally.Voters ws = new CsUsdcTally.Voters();
        ws.register(voter(0), T0, none());
        ws.submit(0, TODAY, 0, p, TODAY, ATT, 14);
        ws.recs = CsUsdcTally.Recs.EMPTY;
        ws.register(voter(1), T0, none());
        Check.isTrue(!ws.evidence(0));
    }

    // ---- the vote (§5.9.2, D19) ---------------------------------------------------------------------

    /** A copy of 14 (id 100 + i), the applicant 900 from T0 + 1 and 6 voters eligible and registered before. */
    static final class Vote {
        final CsUsdcTally.Mirror mir = mirror(14, T0 + 1, 900);
        final CsUsdcTally.Voters vs = eligible(6);
        final CsUsdcTally.Votes votes = new CsUsdcTally.Votes();
        final CsUsdcTally.Members m = members(14);
        final int slot = mir.slotOfId(900);

        void vote(byte[] who, boolean yes, long now) {
            votes.vote(mir, slot, vs, m, who, yes, now);
        }

        int[] tally(long now) {
            return votes.tally(mir.recs[slot], votes.apps[slot], vs, m, vs.memberMask(m), now);
        }
    }

    static void testPassesThirdOfMembersAndThirdOfEligibleMax1Guard() {
        Vote v = new Vote();
        Check.eq("[0, 14, 0, 20]", Arrays.toString(v.tally(T0 + 2)));            // N = 14, E = 14 members + 6 voters
        for (int i = 0; i < 4; i++) {
            v.vote(node(i), true, T0 + 2);                                       // ceil(14/3) = 5 relayers needed
        }
        Check.eq(0L, v.votes.apps[v.slot].passedAt);
        v.vote(voter(0), true, T0 + 3);
        v.vote(voter(1), true, T0 + 3);
        v.vote(voter(2), false, T0 + 3);                                         // a no is shown, never counted
        Check.eq("[4, 14, 6, 20]", Arrays.toString(v.tally(T0 + 3)));
        Check.eq(0L, v.votes.apps[v.slot].passedAt);                             // 6 of ceil(20/3) = 7, 4 of 5
        v.vote(node(4), true, T0 + 4);                                           // 5 relayers, 7 in all
        Check.eq(T0 + 4, v.votes.apps[v.slot].passedAt);                         // recorded by the vote that passed it
        Check.eq(1, v.votes.apps[v.slot].no);
        // the thresholds alone
        Check.isTrue(!CsUsdcTally.Votes.passes(new int[] {0, 0, 5, 9}));          // no relayer yes: never
        Check.isTrue(!CsUsdcTally.Votes.passes(new int[] {1, 1, 0, 0}));          // no yes in all: never (max 1)
        Check.isTrue(CsUsdcTally.Votes.passes(new int[] {1, 1, 1, 1}));
        Check.isTrue(CsUsdcTally.Votes.passes(new int[] {1, 3, 3, 9}));
        Check.isTrue(!CsUsdcTally.Votes.passes(new int[] {1, 4, 3, 9}));          // ceil(4/3) = 2
        Check.isTrue(!CsUsdcTally.Votes.passes(new int[] {2, 4, 3, 10}));         // ceil(10/3) = 4
    }

    static void testVoteRules() {
        Vote v = new Vote();
        byte[] late = voter(50);
        int s = v.vs.register(late, T0 + 1, none());                              // at voteStart: not strictly before
        v.vs.setEligibility(s, 1, TODAY);
        byte[] unknown = voter(51);
        v.vs.setEligibility(v.vs.register(unknown, T0, none()), 0, TODAY);        // registered before, but not eligible
        v.vs.register(voter(52), T0, none());                                     // eligibility unknown
        Check.throwsPrefix("vote", () -> v.vote(late, true, T0 + 2));
        Check.throwsPrefix("vote", () -> v.vote(unknown, true, T0 + 2));
        Check.throwsPrefix("vote", () -> v.vote(voter(52), true, T0 + 2));
        Check.throwsPrefix("vote", () -> v.vote(voter(999), true, T0 + 2));       // not a voter nor a member
        Check.throwsPrefix("vote", () -> v.vote(node(900), true, T0 + 2));        // the applicant
        Check.throwsPrefix("time", () -> v.vote(voter(0), true, T0 + 1 + VOTE_MS));
        v.vote(voter(0), true, T0 + VOTE_MS);
        Check.throwsPrefix("vote", () -> v.vote(voter(0), false, T0 + 2));        // one vote, final
        Check.throwsPrefix("state", () -> votes(v).vote(v.mir, v.mir.slotOfId(100), v.vs, v.m, voter(1), true, T0 + 2));   // an Active record
        Check.throwsPrefix("state", () -> votes(v).vote(v.mir, -1, v.vs, v.m, voter(1), true, T0 + 2));
        // a vote window not yet set (0) is no open application
        CsUsdcTally.Mirror z = new CsUsdcTally.Mirror();
        z.apply(status(1, 7, node(7), 0, 0, 0), T0);
        Check.throwsPrefix("state", () -> new CsUsdcTally.Votes().vote(z, 0, v.vs, v.m, voter(1), true, T0 + 2));
    }

    static CsUsdcTally.Votes votes(Vote v) {
        return v.votes;
    }

    /** A wallet votes once, whichever side it votes on; a voter that becomes a member, or a member that leaves, cannot vote again. */
    static void testOneVotePerWalletAcrossSides() {
        Vote v = new Vote();
        int s = v.vs.register(node(0), T0, none());                              // member 0 is a voter too
        v.vs.setEligibility(s, 1, TODAY);
        v.vote(node(0), true, T0 + 2);                                           // as a relayer
        Check.throwsPrefix("vote", () -> v.vote(node(0), true, T0 + 3));
        Check.eq(1, v.tally(T0 + 3)[0]);
        Check.eq(20, v.tally(T0 + 3)[3]);                                        // counted once in E
        // a voter votes as a voter, then the copy gains it as a member: still one vote
        CsUsdcTally.Members m15 = members(15);
        v.vote(voter(0), true, T0 + 3);
        Check.throwsPrefix("vote", () -> v.votes.vote(v.mir, v.slot, v.vs, members(15), voter(0), true, T0 + 4));
        // a member votes, leaves the copy (a set without it), then tries as an eligible voter
        CsUsdcTally.Voters vs2 = v.vs;
        int s5 = vs2.register(node(5), T0, none());
        vs2.setEligibility(s5, 1, TODAY);
        v.vote(node(5), false, T0 + 4);
        CsUsdcTally.Members without = membersWithout(14, 5);
        Check.throwsPrefix("vote", () -> v.votes.vote(v.mir, v.slot, vs2, without, node(5), true, T0 + 5));
        Check.eq(m15.nodes.length, 15);
    }

    static CsUsdcTally.Members membersWithout(int n, int skip) {
        StringBuilder b = new StringBuilder();
        for (int i = 0, k = 0; i < n; i++) {
            if (i != skip) {
                b.append(k++ == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                        .append(':').append(String.format("0x%040x", i + 1000));
            }
        }
        return CsUsdcTally.Members.parse(b.toString());
    }

    /** A relayer's yes counts while it is a member; a voter's yes stays when it loses eligibility (D18). */
    static void testRelayerYesCountsWhileMemberVoterYesStays() {
        Vote v = new Vote();
        for (int i = 0; i < 4; i++) {
            v.vote(node(i), true, T0 + 2);
        }
        v.vote(voter(0), true, T0 + 2);
        v.vs.setEligibility(0, 0, TODAY + 1);                                    // the voter loses eligibility
        CsUsdcTally.Members without = membersWithout(14, 0);                      // a member leaves the copy
        int[] t = v.votes.tally(v.mir.recs[v.slot], v.votes.apps[v.slot], v.vs, without, v.vs.memberMask(without), T0 + DAY);
        Check.eq("[3, 13, 4, 18]", Arrays.toString(t));
    }

    static void testBitmapHoldsEveryVoterAndRelayerVotesAreBounded() {
        CsUsdcTally.Mirror mir = mirror(3, T0 + 1, 900);
        CsUsdcTally.Voters vs = eligible(CsUsdcTally.Voters.MAX);
        CsUsdcTally.Votes votes = new CsUsdcTally.Votes();
        CsUsdcTally.Members m = members(3);
        int slot = mir.slotOfId(900);
        for (int i = 0; i < CsUsdcTally.Voters.MAX; i++) {
            votes.vote(mir, slot, vs, m, voter(i), i % 2 == 0, T0 + 2);
        }
        Check.eq(128, votes.apps[slot].voted.length);
        for (byte b : votes.apps[slot].voted) {
            Check.eq((byte) -1, b);
        }
        Check.eq(512, votes.apps[slot].yesVoters);
        Check.eq(512, votes.apps[slot].no);
        Check.isTrue(votes.held()[127] == -1);
        // the relayer votes are capped at 64 keys per application
        CsUsdcTally.Votes full = new CsUsdcTally.Votes();
        full.vote(mir, slot, vs, m, node(0), true, T0 + 2);
        full.apps[slot].rv = new byte[CsUsdcTally.Votes.MAX_RELAYER_VOTES * 33];
        Check.throwsPrefix("limit", () -> full.vote(mir, slot, vs, m, node(1), true, T0 + 3));
    }

    // ---- the outcome (§5.9.2, §7.11 voteOutcomes) ----------------------------------------------------

    static CsUsdcTally.Chan end() {
        return new CsUsdcTally.Chan("voteOutcomes");
    }

    static void testPassedIsDecidedOnceAsAVoteOutcomeRecord() {
        Vote v = new Vote();
        for (int i = 0; i < 5; i++) {
            v.vote(node(i), true, T0 + 2);
        }
        v.vote(voter(0), true, T0 + 3);
        v.vote(voter(1), true, T0 + 4);                                          // 7 in all: passed at T0 + 4
        CsUsdcTally.Chan end = end();
        CsUsdcTally.Budget b = budget();
        v.votes.settle(v.mir, v.vs, v.m, T0 + 5, b, end, BRIDGE);
        Check.eq(1, b.used);
        Check.eq(1L, end.count);
        CsUsdcTally.Chan want = end();
        String f = "900|" + (T0 + 1) + "|1|" + (T0 + 4);
        CsUsdcTally.Cert c = CsUsdcTally.Cert.parse("VoteOutcome", f, "", BRIDGE);
        want.add("900:" + (T0 + 1), CsUsdcTally.Cert.hashStruct(c));
        Check.eq(CsUsdcTally.Enc.of(want.acc), CsUsdcTally.Enc.of(end.acc));
        CsUsdcTally.Votes.App a = v.votes.apps[v.slot];
        Check.eq(1, a.out);
        Check.isTrue(a.voted == null && a.rv.length == 0, "votes dropped once decided");
        Check.eq("{\"relayerId\":900,\"voteStart\":" + (T0 + 1) + ",\"passed\":true,\"passedAt\":" + (T0 + 4) + "}",
                v.votes.outcome(v.mir, 900));
        // once: nothing again, and no more votes
        v.votes.settle(v.mir, v.vs, v.m, T0 + 6, budget(), end, BRIDGE);
        Check.eq(1L, end.count);
        Check.throwsPrefix("state", () -> v.vote(voter(2), true, T0 + 6));
        v.votes.settle(v.mir, v.vs, v.m, T0 + 2 * VOTE_MS, budget(), end, BRIDGE);       // after voteEnd: still passed, still one record
        Check.eq(1L, end.count);
        Check.eq(1, v.votes.apps[v.slot].out);
    }

    static void testRejectedAtVoteEnd() {
        Vote v = new Vote();
        v.vote(node(0), true, T0 + 2);
        CsUsdcTally.Chan end = end();
        v.votes.settle(v.mir, v.vs, v.m, T0 + VOTE_MS, budget(), end, BRIDGE);            // voteEnd - 1: open
        Check.eq(0L, end.count);
        CsUsdcTally.Budget b = budget();
        v.votes.settle(v.mir, v.vs, v.m, T0 + 1 + VOTE_MS, b, end, BRIDGE);               // voteEnd
        Check.eq(1, b.used);
        Check.eq(1L, end.count);
        Check.eq(2, v.votes.apps[v.slot].out);
        Check.eq("{\"relayerId\":900,\"voteStart\":" + (T0 + 1) + ",\"passed\":false,\"passedAt\":0}",
                v.votes.outcome(v.mir, 900));
        Check.throwsPrefix("state", () -> v.vote(voter(0), true, T0 + 2 + VOTE_MS));
        // an application nobody voted on is rejected too
        CsUsdcTally.Mirror mir = mirror(3, T0, 901);
        CsUsdcTally.Votes votes = new CsUsdcTally.Votes();
        votes.settle(mir, eligible(3), members(3), T0 + VOTE_MS, budget(), end, BRIDGE);
        Check.eq(2L, end.count);
    }

    /** The lazy step passes an application whose rule starts to hold before voteEnd without a vote (a voter's eligibility lapses). */
    static void testRuleHoldingBeforeVoteEndPassesAtTheNextCall() {
        Vote v = new Vote();
        for (int i = 0; i < 5; i++) {
            v.vote(node(i), true, T0 + 2);
        }
        for (int i = 0; i < 6; i++) {
            v.vote(voter(i), false, T0 + 2);                                     // 5 yes of ceil(20/3) = 7
        }
        Check.eq(0L, v.votes.apps[v.slot].passedAt);
        CsUsdcTally.Chan end = end();
        v.votes.settle(v.mir, v.vs, v.m, T0 + 3, budget(), end, BRIDGE);
        Check.eq(0L, end.count);
        for (int i = 0; i < 6; i++) {
            v.vs.setEligibility(i, 0, TODAY + 1);                                // E = 14: ceil(14/3) = 5
        }
        v.votes.settle(v.mir, v.vs, v.m, T0 + DAY, budget(), end, BRIDGE);
        Check.eq(1L, end.count);
        Check.eq(1, v.votes.apps[v.slot].out);
        Check.eq(T0 + DAY, v.votes.apps[v.slot].passedAt);
    }

    /** At most the call's budget is decided; the rest waits and nothing throws. */
    static void testSettleChargesTheBudgetAndWaits() {
        CsUsdcTally.Mirror mir = mirror(3, T0, 901, 902, 903);
        CsUsdcTally.Votes votes = new CsUsdcTally.Votes();
        CsUsdcTally.Chan end = end();
        CsUsdcTally.Voters vs = eligible(2);
        CsUsdcTally.Budget b = new CsUsdcTally.Budget(2);
        votes.settle(mir, vs, members(3), T0 + VOTE_MS, b, end, BRIDGE);
        Check.eq(2, b.used);
        Check.eq(2L, end.count);
        votes.settle(mir, vs, members(3), T0 + VOTE_MS, budget(), end, BRIDGE);
        Check.eq(3L, end.count);
        votes.settle(mir, vs, members(3), T0 + VOTE_MS, budget(), end, BRIDGE);
        Check.eq(3L, end.count);
    }

    /** An application whose record left Applied, or became another application, is retired; a decided one goes to the history. */
    static void testRetiredApplicationsKeepTheirOutcomeInTheHistory() {
        Vote v = new Vote();
        v.vote(voter(0), true, T0 + 2);
        v.votes.settle(v.mir, v.vs, v.m, T0 + 1 + VOTE_MS, budget(), end(), BRIDGE);       // rejected
        Check.isTrue(v.votes.held()[0] == 0, "no vote of a decided application holds a voter");
        // the record is Rejected in the mirror, then applies again with a new id and a new voteStart: a new application
        Check.eq(1L, v.mir.apply(status(2000, 900, node(1800), 5, T0 + 1, T0 + 1 + VOTE_MS), T0 + 2 * VOTE_MS)[0]);
        CsUsdcTally.Budget b = budget();
        v.votes.settle(v.mir, v.vs, v.m, T0 + 2 * VOTE_MS, b, end(), BRIDGE);
        Check.eq(1, b.used);
        Check.isTrue(v.votes.apps[v.slot] == null);
        Check.eq(1, v.votes.hist.size());
        Check.eq("{\"relayerId\":900,\"voteStart\":" + (T0 + 1) + ",\"passed\":false,\"passedAt\":0}",
                v.votes.outcome(v.mir, 900));
        Check.eq("", v.votes.outcome(v.mir, 555));
        long start = T0 + 3 * VOTE_MS;
        Check.eq(1L, v.mir.apply(status(2001, 901, node(1800), 0, start, start + VOTE_MS), start)[0]);        // a new life: id 901
        Check.eq(v.slot, v.mir.slotOfId(901));
        v.votes.vote(v.mir, v.slot, v.vs, v.m, voter(0), true, start + 1);                // the same voter votes on the new application
        Check.eq(1, v.votes.apps[v.slot].yesVoters);
        Check.eq(901L, v.votes.apps[v.slot].id);
        Check.eq("{\"relayerId\":900,\"voteStart\":" + (T0 + 1) + ",\"passed\":false,\"passedAt\":0}",
                v.votes.outcome(v.mir, 900));                                            // the old outcome stays in the history
        // the history keeps the last 64
        CsUsdcTally.Votes h = new CsUsdcTally.Votes();
        for (int i = 0; i < 70; i++) {
            CsUsdcTally.Votes.App a = new CsUsdcTally.Votes.App();
            a.id = i;
            a.out = 2;
            h.apps[0] = a;
            h.settle(new CsUsdcTally.Mirror(), new CsUsdcTally.Voters(), members(3), T0, new CsUsdcTally.Budget(50), end(), BRIDGE);
        }
        Check.eq(CsUsdcTally.Votes.KEPT, h.hist.size());
    }

    static void testApplicationJson() {
        Vote v = new Vote();
        v.vote(node(0), true, T0 + 2);
        v.vote(voter(0), false, T0 + 2);
        Check.eq("{\"id\":900,\"status\":0,\"voteStart\":" + (T0 + 1) + ",\"voteEnd\":" + (T0 + 1 + VOTE_MS)
                + ",\"passedAt\":0,\"decided\":0,\"votesYesVoters\":0,\"votesNo\":1,\"yesRelayers\":1,\"n\":14,"
                + "\"yesTotal\":1,\"e\":20,\"needRelayers\":5,\"needTotal\":7,\"passes\":false}",
                v.votes.json(v.mir, 900, v.vs, v.m, T0 + 3));
        Check.eq("", v.votes.json(v.mir, 12345, v.vs, v.m, T0 + 3));
        Check.isTrue(v.votes.json(v.mir, 100, v.vs, null, T0 + 3).contains("\"passes\":false"));
    }

    // ---- the gate (§5.12) -------------------------------------------------------------------------

    static void testGateRows() {
        int[] all = {CsUsdcTally.TallyGate.M_RELAY, CsUsdcTally.TallyGate.M_REGISTER, CsUsdcTally.TallyGate.M_SUBMIT_VOTERS,
            CsUsdcTally.TallyGate.M_VOTE};
        for (int m : all) {                                                       // Normal: open, a block closes only the vote
            CsUsdcTally.TallyGate.check(m, true, false);
            if (m == CsUsdcTally.TallyGate.M_VOTE) {
                Check.throwsPrefix("blocked", () -> CsUsdcTally.TallyGate.check(m, true, true));
            } else {
                CsUsdcTally.TallyGate.check(m, true, true);
            }
        }
        CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_RELAY, false, false);          // Unlinked: relay and registerVoter
        CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_REGISTER, false, false);
        Check.throwsPrefix("state", () -> CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_SUBMIT_VOTERS, false, false));
        Check.throwsPrefix("state", () -> CsUsdcTally.TallyGate.check(CsUsdcTally.TallyGate.M_VOTE, false, false));
    }
}
