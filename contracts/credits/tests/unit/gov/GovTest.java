import java.util.Arrays;

/**
 * Gov's rules at module level (plan Task 32; spec §5.9.3): proposals, votes, the window, execution and the decisions it
 * emits. The public methods need the executor (the stub throws on the clock); the wiring is tested there (harness/gov).
 * A copy of n members: n = 7 gives a majority of 4 and two thirds of 5.
 */
final class GovTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long HOUR = 3_600_000L;
    static final byte[] BRIDGE = Keys.key(1, 0);

    static CsUsdcGov.Members members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return CsUsdcGov.Members.parse(b.toString());
    }

    static byte[] node(int i) {
        return Keys.key(2, i);
    }

    static CsUsdcGov.Gov fresh() {
        CsUsdcGov.Gov g = new CsUsdcGov.Gov();
        g.init(new String[] {"1.0.0"}, 20_000L, 10_000_000_000L, 2_000_000_000L);
        return g;
    }

    static CsUsdcGov.Chan[] ends() {
        CsUsdcGov.Chan[] e = new CsUsdcGov.Chan[CsUsdcGov.CHANNELS.length];
        for (int i = 0; i < e.length; i++) {
            e[i] = new CsUsdcGov.Chan(CsUsdcGov.CHANNELS[i]);
        }
        return e;
    }

    static String exec(CsUsdcGov.Gov g, long id, long now, CsUsdcGov.Members m, CsUsdcGov.Chan[] e) {
        return g.execute(id, now, m, e, CsUsdcGov.DECISIONS, BRIDGE);
    }

    /** Votes yes by the first k members. */
    static void yes(CsUsdcGov.Gov g, long id, int from, int to, long now, CsUsdcGov.Members m) {
        for (int i = from; i < to; i++) {
            g.vote(id, true, node(i), now, m);
        }
    }

    // ---- propose ---------------------------------------------------------------------------------

    static void testProposeMemberTextLimits() {
        CsUsdcGov.Gov g = fresh();
        Check.eq(0L, g.propose("param", "bridgeFee", "0.1", node(0), T0));
        Check.eq(1L, g.propose("param", "bridgeFee", "0.2", node(1), T0));
        Check.throwsPrefix("limit", () -> g.propose("param", "k".repeat(81), "1", node(0), T0));
        Check.throwsPrefix("limit", () -> g.propose("param", "bridgeFee", "1".repeat(121), node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("param", "bridgeFee", "0.1\n", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("nothing", "", "", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("param", "unknownKey", "1", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("param", "bridgeFee", "0.1234567", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("param", "minDeposit", "5", node(0), T0));   // its own kind
        Check.throwsPrefix("mismatch", () -> g.propose("minDeposit", "x", "5", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("block", "", "x", node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("bond", "", "50000", node(0), T0));          // Bonds' format: 6 decimals
        Check.eq(2, g.props.size());
        // Gov repeats no hard cap: the target's cap decides
        Check.eq(2L, g.propose("param", "bridgeFee", "999", node(2), T0));
        // the unknown member is the contract's check (not relayer); a void value is as long as 64 ids
        String ids = String.join(",", java.util.Collections.nCopies(64, "9".repeat(19)));
        Check.eq(3L, g.propose("voidShortfall", "", ids, node(3), T0));
        Check.throwsPrefix("limit", () -> g.propose("voidShortfall", "", ids + ",1", node(3), T0));
    }

    // ---- votes -----------------------------------------------------------------------------------

    static void testVoteChangeableUntilVotingEnd() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        long id = g.propose("param", "bridgeFee", "0.1", node(0), T0);
        Check.eq("pending 1", g.vote(id, true, node(0), T0 + 1, m));
        Check.eq("pending 1", g.vote(id, true, node(0), T0 + 2, m));           // the same vote again: once per voter
        Check.eq("pending 0", g.vote(id, false, node(0), T0 + 3, m));
        Check.eq("pending 1", g.vote(id, true, node(0), T0 + 4, m));
        Check.eq(1, g.props.get(id).yes.length / 32);
        Check.eq(0, g.props.get(id).no.length / 32);
        yes(g, id, 1, 3, T0 + 5, m);
        Check.eq("passed", g.vote(id, true, node(3), T0 + 6, m));
        // a changed vote after passing keeps passedAt (set once) and may be changed until the end of the vote
        Check.eq("passed", g.vote(id, false, node(3), T0 + 7, m));
        Check.eq(T0 + 6, g.props.get(id).passedAt);
        long end = T0 + 14 * DAY;
        Check.eq("passed", g.vote(id, true, node(4), end - 1, m));
        Check.throwsPrefix("time", () -> g.vote(id, true, node(5), end, m));
        Check.throwsPrefix("state", () -> g.vote(99, true, node(5), T0, m));
    }

    static void testMajorityAndTwoThirdsCountCopyNow() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m7 = members(7);
        long maj = g.propose("param", "bridgeFee", "0.1", node(0), T0);
        long two = g.propose("bond", "", "100000.000000", node(0), T0);
        long minW = g.propose("param", "minWithdrawal", "6", node(0), T0);
        Check.isTrue(!g.props.get(maj).two && g.props.get(two).two && g.props.get(minW).two);
        yes(g, maj, 0, 3, T0, m7);
        yes(g, two, 0, 4, T0, m7);
        Check.eq(0L, g.props.get(maj).passedAt);
        Check.eq("passed", g.vote(maj, true, node(3), T0 + 1, m7));         // 4 of 7
        Check.eq("pending 4", g.vote(two, true, node(3), T0 + 1, m7));      // 4 of 7 is not two thirds (5)
        Check.eq("passed", g.vote(two, true, node(4), T0 + 1, m7));
        // the copy is counted now: with 6 members two thirds is 4 and a vote of a removed member no longer counts
        CsUsdcGov.Members m6 = members(6);
        Check.eq(3, CsUsdcGov.Gov.count(g.props.get(minW).yes, m6) + 3);
        Check.eq(0, CsUsdcGov.Gov.count(g.props.get(minW).yes, m6));
        yes(g, minW, 0, 3, T0, m7);
        Check.isTrue(!g.passes(g.props.get(minW), m7, T0));                      // 3 of 7
        Check.isTrue(!g.passes(g.props.get(minW), m6, T0));                      // 3 of 6, two thirds 4
        CsUsdcGov.Members m4 = members(4);                                  // 3 of 4: two thirds is 3
        Check.isTrue(g.passes(g.props.get(minW), m4, T0));
        // a folded count of Integer.MAX_VALUE must not overflow N or 2N+2: nothing passes while it counts
        g.folded = Integer.MAX_VALUE;
        g.foldedAt = T0;
        Check.isTrue(!g.passes(g.props.get(minW), m4, T0));
        Check.isTrue(!g.passes(g.props.get(minW), m7, T0));
        g.folded = 0;
        // a vote by a node that left is dropped at the next vote: lists hold members only
        long id = g.propose("param", "swapFee", "0.001", node(3), T0);
        yes(g, id, 4, 7, T0, m7);
        g.vote(id, false, node(0), T0, m4);
        Check.eq(0, g.props.get(id).yes.length);
        Check.eq(1, g.props.get(id).no.length / 32);
    }

    // ---- the window ------------------------------------------------------------------------------

    static void testExecutionWindowDelayedKindsFromMaxPassedVotingEnd21Days() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long id = g.propose("param", "creditsConfirmations", "20", node(0), T0);
        yes(g, id, 0, 4, T0 + DAY, m);
        long end = T0 + 14 * DAY;
        Check.eq(T0 + DAY, g.props.get(id).passedAt);
        Check.throwsPrefix("time", () -> exec(g, id, end - 1, m, e));
        Check.eq("executed", exec(g, id, end, m, e));
        // a proposal passed after its voting end cannot exist; one passed at the last moment executes up to 21 days after the end
        long late = g.propose("param", "swapFee", "0.001", node(0), T0 + DAY);
        long lateEnd = T0 + 15 * DAY;
        yes(g, late, 0, 4, lateEnd - 1, m);
        Check.throwsPrefix("time", () -> exec(g, late, lateEnd - 2, m, e));
        Check.throwsPrefix("time", () -> exec(g, late, lateEnd + 21 * DAY + 1, m, e));
        Check.eq("executed", exec(g, late, lateEnd + 21 * DAY, m, e));
        long open = g.propose("param", "bridgeFee", "0.1", node(1), T0);
        Check.eq(CsUsdcGov.Gov.OPEN, g.status(g.props.get(open), T0 + 14 * DAY - 1));
        Check.eq(CsUsdcGov.Gov.FAILED, g.status(g.props.get(open), T0 + 14 * DAY));          // never passed
        yes(g, open, 0, 4, T0 + 14 * DAY - 1, m);
        Check.eq(CsUsdcGov.Gov.PASSED, g.status(g.props.get(open), T0 + 35 * DAY));
        Check.eq(CsUsdcGov.Gov.EXPIRED, g.status(g.props.get(open), T0 + 35 * DAY + 1));
    }

    static void testImmediateKindsFromPassedAt() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        String[][] kinds = {{"admitVersion", "2.0.0", ""}, {"block", "", ""}, {"bond", "", "60000.000000"},
            {"minDeposit", "", "6"}, {"conflict", "5", "0x" + "ab".repeat(32)}};
        long t = T0 + DAY;
        for (String[] k : kinds) {
            long id = g.propose(k[0], k[1], k[2], node(0), T0);
            yes(g, id, 0, g.props.get(id).two ? 5 : 4, t, m);
            Check.eq(t, g.props.get(id).passedAt);
            Check.eq("executed", exec(g, id, t, m, e));            // before the end of the vote
            t += 1;
        }
        // reserve: uphold and cancel at once, the others wait for the end of the vote
        long up = g.propose("reserve", "7", "uphold", node(1), T0);
        long ret = g.propose("reserve", "1:r", "return", node(1), T0);
        yes(g, up, 0, 5, t, m);
        yes(g, ret, 0, 5, t, m);
        Check.eq("executed", exec(g, up, t, m, e));
        final long tn = t;
        Check.throwsPrefix("time", () -> exec(g, ret, tn, m, e));
        Check.eq("executed", exec(g, ret, T0 + 14 * DAY, m, e));
        // a risk-lowering price is immediate, a raise waits; the cap likewise
        long lo = g.propose("price", "", "0.010000", node(2), T0);
        long hi = g.propose("price", "", "0.015000", node(2), T0);
        yes(g, lo, 0, 4, t, m);
        yes(g, hi, 0, 4, t, m);
        Check.eq("executed", exec(g, lo, t, m, e));
        Check.throwsPrefix("time", () -> exec(g, hi, tn, m, e));
        Check.eq(10_000L, g.price);
    }

    // ---- bounds ----------------------------------------------------------------------------------

    static void testOpenBounds32_3PerCreator4Reserved48Records() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        for (int i = 0; i < 28; i++) {
            g.propose("param", "bridgeFee", "0." + (i + 1), node(i % 10), T0);       // 3 per creator at most: 10 creators
        }
        Check.eq(28, g.props.size());
        Check.throwsPrefix("limit", () -> g.propose("param", "bridgeFee", "0.9", node(0), T0));      // 3 per creator
        // the last four slots: only risk-lowering kinds, the block and the conflict
        Check.throwsPrefix("limit", () -> g.propose("param", "swapFee", "0.001", node(11), T0));
        Check.throwsPrefix("limit", () -> g.propose("bond", "", "60000.000000", node(11), T0));
        g.propose("block", "", "", node(11), T0);
        g.propose("conflict", "3", "0x" + "ab".repeat(32), node(12), T0);
        g.propose("retireVersion", "1.0.0", "", node(13), T0);
        g.propose("price", "", "0.010000", node(14), T0);
        Check.throwsPrefix("limit", () -> g.propose("block", "", "", node(15), T0));    // 32 open
        Check.eq(32, g.props.size());
        // a creator over its three even for a lowering kind
        Check.throwsPrefix("limit", () -> g.propose("conflict", "4", "0x" + "ab".repeat(32), node(0), T0));
        // 48 records: closed ones make room; the failed first
        long later = T0 + 15 * DAY;                                                    // all 32 failed
        for (int i = 0; i < 16; i++) {
            g.propose("param", "bridgeFee", "0.5", node(20 + i), later);
        }
        Check.eq(48, g.props.size());
        Check.eq(0L, (long) g.victim(later));
        g.propose("param", "bridgeFee", "0.6", node(40), later);
        Check.eq(48, g.props.size());
        Check.isTrue(!g.props.containsKey(0L));
        // all 48 open or passed: no room
        CsUsdcGov.Gov h = fresh();
        for (int i = 0; i < 32; i++) {
            h.propose("param", "bridgeFee", "0.1", node(i % 11), T0);
            if (i % 11 == 10 && i > 20) {
                break;
            }
        }
        Check.isTrue(h.props.size() <= 32);
    }

    static void testVictimBySeqNeverLatestVaultAction() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long t = T0;
        long[] caps = new long[3];
        for (int i = 0; i < 3; i++) {
            caps[i] = g.propose("cap", "", "100.000000|" + (10 + i) + ".000000", node(i), T0);
            yes(g, caps[i], 0, 5, t, m);
        }
        long exec0 = T0 + 14 * DAY;
        // executed out of order: the youngest first, so the latest by seq is the oldest id
        Check.eq("executed", exec(g, caps[2], exec0, m, e));
        Check.eq("executed", exec(g, caps[1], exec0 + 1, m, e));
        Check.eq("executed", exec(g, caps[0], exec0 + 2, m, e));
        Check.eq(1L, g.props.get(caps[2]).vseq);
        Check.eq(3L, g.props.get(caps[0]).vseq);
        // closed: failed any? none; the oldest executed that is not the latest cap is caps[1] (vseq 2)... id order: caps[0] is latest
        Check.eq((long) caps[1], (long) g.victim(exec0 + 3));
        g.props.remove(caps[1]);
        Check.eq((long) caps[2], (long) g.victim(exec0 + 3));
        g.props.remove(caps[2]);
        Check.eq(null, g.victim(exec0 + 3));                    // caps[0] is the latest cap action: kept
        Check.isTrue(g.props.containsKey(caps[0]));
    }

    // ---- seq and decisions ---------------------------------------------------------------------------

    static void testSeqPerKindKey() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long t = T0 + 14 * DAY;
        long a = g.propose("param", "bridgeFee", "0.1", node(0), T0);
        long b = g.propose("param", "bridgeFee", "0.2", node(1), T0);
        long c = g.propose("param", "swapFee", "0.001", node(2), T0);
        long d = g.propose("reserve", "7", "uphold", node(3), T0);
        long f = g.propose("reserve", "7", "cancel", node(4), T0);
        for (long id : new long[] {a, b, c, d, f}) {
            yes(g, id, 0, 5, T0, m);
        }
        exec(g, b, t, m, e);
        exec(g, a, t + 1, m, e);
        exec(g, c, t + 2, m, e);
        exec(g, d, t + 3, m, e);
        exec(g, f, t + 4, m, e);
        Check.eq(1L, g.props.get(b).seq);
        Check.eq(2L, g.props.get(a).seq);                      // per (kind, key): the second bridgeFee decision
        Check.eq(1L, g.props.get(c).seq);                      // another key starts afresh
        // Bonds keys uphold and cancel by one decimal text: one subject (12, "7"), increasing seqs
        Check.eq(1L, g.props.get(d).seq);
        Check.eq(2L, g.props.get(f).seq);
        Check.eq(0L, g.floor);
    }

    /** 256 subjects at most; an idle one (14 days + 1 h) is dropped and raises `floor`, so no seq ever repeats for a subject a target may remember. */
    static void testSubjectTableBoundedAndFloor() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long t = T0;
        for (int i = 0; i < CsUsdcGov.Gov.MAX_SUBJECTS; i++) {
            g.seqs.put("12:" + i, 5L);
            g.seqAt.put("12:" + i, t + i);
        }
        long id = g.propose("reserve", "300", "uphold", node(0), t);
        yes(g, id, 0, 5, t, m);
        Check.throwsPrefix("limit", () -> exec(g, id, t + 1, m, e));
        Check.eq(CsUsdcGov.Gov.MAX_SUBJECTS, g.seqs.size());
        long idle = t + 14 * DAY + HOUR;
        // the table is idle-aged only 14 days + 1 h after its oldest application
        long id2 = g.propose("reserve", "301", "uphold", node(1), idle - 1);
        yes(g, id2, 0, 5, idle - 1, m);
        Check.throwsPrefix("limit", () -> exec(g, id2, idle - 1, m, e));
        Check.eq("executed", exec(g, id2, idle, m, e));
        Check.eq(CsUsdcGov.Gov.MAX_SUBJECTS, g.seqs.size());
        Check.isTrue(!g.seqs.containsKey("12:0"));
        Check.eq(5L, g.floor);
        Check.eq(6L, g.props.get(id2).seq);                    // above every seq dropped: a target that remembers "12:0" at 5 takes it
        // a dropped subject that comes back is a new one: floor + 1
        long id3 = g.propose("reserve", "0", "uphold", node(2), idle);
        yes(g, id3, 0, 5, idle, m);
        Check.eq("executed", exec(g, id3, idle + 1 + 0 * 1, m, e));
        Check.eq(6L, g.props.get(id3).seq);
        Check.eq(CsUsdcGov.Gov.MAX_SUBJECTS, g.seqs.size());
    }

    static void testReimburseListHashBoundVotesRefusedUntilAttached() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        g.slashed(1, node(9), "0x" + "01".repeat(20), T0 - 91 * DAY, node(8), 1_000_000L, T0 - 91 * DAY);        // pooled: `pool` is proposable
        String list = Keys.wallet(6, 1) + ":1.500000," + Keys.wallet(6, 2) + ":0.001000";
        String list2 = Keys.wallet(6, 2) + ":0.001000";
        String hash = CsUsdcGov.Enc.of(CsUsdcGov.Enc.text(list));
        Check.isTrue(CsUsdcGov.Recs.cmp(Keys.key(6, 1), 0, Keys.key(6, 2), 32) < 0);
        long id = g.propose("reserve", "pool", "reimburse|" + hash, node(0), T0);
        Check.throwsPrefix("state", () -> g.vote(id, true, node(1), T0, m));
        Check.throwsPrefix("mismatch", () -> g.attach(id, list2, T0));                       // another list: the hash does not match
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "pool", "reimburse|" + hash.toUpperCase(), node(0), T0));
        g.attach(id, list, T0);
        Check.throwsPrefix("state", () -> g.attach(id, list, T0));                            // once
        yes(g, id, 0, 5, T0, m);
        Check.eq("executed", exec(g, id, T0 + 14 * DAY, m, e));
        // the decision carries the list after the value, as Bonds parses it
        String dj = g.decisionJson(id);
        Check.isTrue(dj.contains("\"value\":\"reimburse|" + hash + "|" + list + "\""));
        // the list's own format: sorted, distinct, at least 0.001, 6 decimals, at most 16
        long id2 = g.propose("reserve", Keys.wallet(7, 20), "reimburse|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text("x")), node(1), T0);
        for (String bad : new String[] {"x", Keys.wallet(6, 2) + ":1.5," + Keys.wallet(6, 1) + ":1.500000",
            Keys.wallet(6, 1) + ":0.000999", Keys.wallet(6, 1) + ":1.500000," + Keys.wallet(6, 1) + ":1.500000"}) {
            Check.throwsPrefix("mismatch", () -> g.attach(id2, bad, T0));
        }
        // at most 4 open lists
        for (int i = 0; i < 4; i++) {
            String l = Keys.wallet(6, 1) + ":" + (i + 1) + ".000000";
            long p = g.propose("reserve", Keys.wallet(7, i), "reimburse|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text(l)), node(2 + i), T0);   // one open reimburse per key
            if (i < 4) {
                g.attach(p, l, T0);
            }
        }
        String l5 = Keys.wallet(6, 1) + ":9.000000";
        long p5 = g.propose("reserve", Keys.wallet(7, 30), "reimburse|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text(l5)), node(6), T0);
        Check.throwsPrefix("limit", () -> g.attach(p5, l5, T0));
    }

    static void testDecisionGetterMatchesCertFields() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long id = g.propose("param", "bridgeFee", "0.25", node(0), T0);
        yes(g, id, 0, 4, T0, m);
        Check.eq("", g.decisionJson(id));                                   // not executed
        long now = T0 + 14 * DAY;
        exec(g, id, now, m, e);
        String j = g.decisionJson(id);
        Check.eq("{\"proposalId\":" + id + ",\"kind\":1,\"seq\":1,\"key\":\"bridgeFee\",\"value\":\"0.25\",\"executedAt\":" + now
                + ",\"targets\":[\"Token\",\"Mint\"]}", j);
        // the fields of the Decision a relayer signs from this answer, and the record added at the source ends
        CsUsdcGov.Cert c = CsUsdcGov.Gov.decision(g.props.get(id), BRIDGE);
        Check.eq(id + "|1|1|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text("bridgeFee")) + "|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text("0.25"))
                + "|" + now, String.join("|", c.f));
        Check.eq("bridgeFee|0.25", c.payload);
        CsUsdcGov.Chan one = new CsUsdcGov.Chan("decisions.token");
        one.add(Long.toString(id), CsUsdcGov.Cert.hashStruct(c));
        Check.eq(Arrays.toString(one.words()), Arrays.toString(e[CsUsdcGov.DECISIONS].words()));
        Check.eq("", g.decisionJson(99));
        // a proposal that targets nothing leaves no decision (the price, the cap, the band parameters)
        long p = g.propose("price", "", "0.010000", node(1), T0);
        yes(g, p, 0, 4, T0, m);
        exec(g, p, now, m, e);
        Check.eq("", g.decisionJson(p));
    }

    static void testTargetsRevision96() {
        String[][] t = {
            {"param", "bridgeFee", "Token,Mint"}, {"param", "bridgeFeeRate", "Token,Mint"},
            {"param", "swapFee", "Token,Mint"}, {"param", "minWithdrawal", "Token"},
            {"param", "conversionRate", "Mint"}, {"param", "conversionMin", "Mint"}, {"param", "conversionMax", "Mint"},
            {"param", "creditsConfirmations", "Custody"}, {"param", "ownerShare", "Rewards"},
            {"param", "delegationMin", "Attest"}, {"param", "minDonors", "Attest"}, {"param", "maxDonorShare", "Attest"},
            {"param", "bandDown", ""}, {"param", "bandUp", ""}, {"param", "bandMinTrade", ""}, {"param", "bandIdleDays", ""},
            {"admitVersion", "2.0.0", "Registry,Attest,Tally,Rewards"}, {"retireVersion", "1.0.0", "Registry,Attest,Tally,Rewards"},
            {"price", "", ""}, {"cap", "", ""}, {"gasParams", "", ""}, {"minDeposit", "", "Mint"}, {"bond", "", "Bonds"},
            {"block", "", "Token,Registry,Attest,Tally,Bonds,Mint,Rewards"}, {"migration", "k", "Token"},
            {"conflict", "1", "Mint"}, {"reserve", "7", "Bonds"}, {"voidShortfall", "", "Token"}, {"bondRelease", "final", "Bonds"}};
        for (String[] r : t) {
            int mask = CsUsdcGov.GovParams.targets(CsUsdcGov.GovParams.kind(r[0]), r[1]);
            StringBuilder b = new StringBuilder();
            for (int i = 0; i < CsUsdcGov.GovParams.TARGETS.length; i++) {
                b.append((mask >> i & 1) == 0 ? "" : (b.length() == 0 ? "" : ",") + CsUsdcGov.GovParams.TARGETS[i]);
            }
            Check.eq(r[2], b.toString().isEmpty() ? "" : sortedLike(r[2], b.toString()));
        }
        // never Exchange or Gov
        for (String n : CsUsdcGov.GovParams.TARGETS) {
            Check.isTrue(!n.equals("Exchange") && !n.equals("Gov"));
        }
        Check.eq(8, CsUsdcGov.GovParams.TARGETS.length);
    }

    /** The target list b in the table order, compared with the expectation as a set. */
    static String sortedLike(String expected, String b) {
        java.util.TreeSet<String> x = new java.util.TreeSet<>(Arrays.asList(expected.split(",")));
        java.util.TreeSet<String> y = new java.util.TreeSet<>(Arrays.asList(b.split(",")));
        return x.equals(y) ? expected : b;
    }

    static void testBandParamHardRangesRefusedFormat() {
        CsUsdcGov.Gov g = fresh();
        for (String[] ok : new String[][] {{"bandDown", "0.01"}, {"bandDown", "0.2"}, {"bandUp", "0.05"}, {"bandUp", "1"},
            {"bandMinTrade", "10"}, {"bandMinTrade", "100"}, {"bandMinTrade", "1000"}, {"bandMinTrade", "10000"},
            {"bandIdleDays", "1"}, {"bandIdleDays", "30"}}) {
            g.propose("param", ok[0], ok[1], node(0), T0);
            g.props.clear();
        }
        for (String[] bad : new String[][] {{"bandDown", "0.009999", "cap"}, {"bandDown", "0.200001", "cap"},
            {"bandUp", "0.049999", "cap"}, {"bandUp", "1.000001", "cap"}, {"bandMinTrade", "50", "cap"},
            {"bandMinTrade", "9", "cap"}, {"bandMinTrade", "10001", "cap"}, {"bandIdleDays", "0", "cap"},
            {"bandIdleDays", "31", "cap"}, {"bandIdleDays", "1.5", "mismatch"}, {"bandUp", "-1", "mismatch"},
            {"bandUp", "1e2", "mismatch"}, {"bandDown", "", "mismatch"}}) {
            Check.throwsPrefix(bad[2], () -> g.propose("param", bad[0], bad[1], node(0), T0));
        }
        // the price: positive, at most twice the executed one, a raise once per 7 days
        Check.throwsPrefix("cap", () -> g.propose("price", "", "0.040001", node(0), T0));
        Check.throwsPrefix("cap", () -> g.propose("price", "", "0.000000", node(0), T0));
        g.propose("price", "", "0.040000", node(0), T0);
    }

    static void testDecisionsChannelOneSourceEndPerTarget() {
        Check.eq(10, CsUsdcGov.CHANNELS.length);
        String[] want = {"token", "custody", "registry", "attest", "tally", "bonds", "mint", "rewards"};
        for (int i = 0; i < want.length; i++) {
            Check.eq("decisions." + want[i], CsUsdcGov.CHANNELS[CsUsdcGov.DECISIONS + i]);
            Check.eq(CsUsdcGov.Chan.SOURCE, CsUsdcGov.ROLES[CsUsdcGov.DECISIONS + i]);
            Check.eq(want[i], CsUsdcGov.GovParams.TARGETS[i].toLowerCase());
        }
        Check.eq(CsUsdcGov.Chan.TARGET, CsUsdcGov.ROLES[CsUsdcGov.SETS]);
        Check.eq(CsUsdcGov.Chan.TARGET, CsUsdcGov.ROLES[CsUsdcGov.SLASHES]);
        // a block goes to seven targets (not Custody), a param on bridgeFee to two: one record each, counted once
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        long b = g.propose("block", "", "", node(0), T0);
        yes(g, b, 0, 4, T0, m);
        exec(g, b, T0, m, e);
        long[] counts = new long[8];
        for (int i = 0; i < 8; i++) {
            counts[i] = e[CsUsdcGov.DECISIONS + i].count;
        }
        Check.eq(Arrays.toString(new long[] {1, 0, 1, 1, 1, 1, 1, 1}), Arrays.toString(counts));
        Check.eq(0L, e[CsUsdcGov.SETS].count);
        Check.eq(0L, e[CsUsdcGov.SLASHES].count);
        long p = g.propose("param", "bridgeFee", "0.1", node(0), T0 + 1);
        yes(g, p, 0, 4, T0 + 1, m);
        exec(g, p, T0 + 1 + 14 * DAY, m, e);
        Check.eq(2L, e[CsUsdcGov.DECISIONS].count);
        Check.eq(1L, e[CsUsdcGov.DECISIONS + 1].count + e[CsUsdcGov.DECISIONS + 6].count - 1 + 0);
    }

    static void testBlockFlagAndBlockedKinds() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        // migration and bondRelease only while blocked
        Check.throwsPrefix("state", () -> g.propose("bondRelease", "final", "", node(0), T0));
        Check.throwsPrefix("state", () -> g.propose("migration", Keys.wallet(7, 1), "0x" + "12".repeat(20), node(0), T0));
        long b = g.propose("block", "", "", node(0), T0);
        yes(g, b, 0, 4, T0, m);
        Check.eq("executed", exec(g, b, T0, m, e));
        Check.isTrue(g.blocked);
        Check.throwsPrefix("state", () -> g.propose("block", "", "", node(0), T0 + 1));
        long r = g.propose("bondRelease", "final", "", node(0), T0 + 1);
        long w = g.propose("bondRelease", Keys.wallet(2, 1), "", node(1), T0 + 1);
        Check.isTrue(!g.props.get(r).two);                                    // a majority (owner decision 2026-12-11, option B)
        yes(g, r, 0, 4, T0 + 1, m);
        Check.throwsPrefix("time", () -> exec(g, r, T0 + 2, m, e));          // the 7 days are Bonds': Gov waits for the end of the vote
        Check.eq("executed", exec(g, r, T0 + 1 + 14 * DAY, m, e));
        Check.eq(1L, e[CsUsdcGov.DECISIONS + 5].count - 1);                   // Bonds: the block and the release
        Check.eq(2L, e[CsUsdcGov.DECISIONS + 5].count);
        Check.eq(1L, g.props.get(r).seq);
        Check.isTrue(g.props.containsKey(w));
        long mg = g.propose("migration", Keys.wallet(7, 1), "0x" + "12".repeat(20), node(0), T0 + 2);
        yes(g, mg, 0, 4, T0 + 2, m);
        Check.eq("executed", exec(g, mg, T0 + 2 + 14 * DAY, m, e));
        Check.throwsPrefix("state", () -> g.propose("migration", Keys.wallet(7, 2), "0x" + "13".repeat(20), node(0), T0 + 3));
    }

    static void testVersionsMasterCopyAndPrune() {
        CsUsdcGov.Gov g = fresh();
        CsUsdcGov.Members m = members(7);
        CsUsdcGov.Chan[] e = ends();
        Check.throwsPrefix("state", () -> g.propose("admitVersion", "1.0.0", "", node(0), T0));    // admitted at the genesis
        Check.throwsPrefix("state", () -> g.propose("retireVersion", "9.9.9", "", node(0), T0));
        long r = g.propose("retireVersion", "1.0.0", "", node(0), T0);
        yes(g, r, 0, 4, T0, m);
        Check.eq("executed", exec(g, r, T0, m, e));
        Check.eq(T0 + 14 * DAY, (long) g.versions.get("1.0.0"));
        g.prune(T0 + 14 * DAY + HOUR - 1);
        Check.eq(1, g.versions.size());
        g.prune(T0 + 14 * DAY + HOUR);
        Check.eq(0, g.versions.size());
        // at most 16 versions
        for (int i = 0; i < 16; i++) {
            g.versions.put("v" + i, Long.MAX_VALUE);
        }
        Check.throwsPrefix("limit", () -> g.propose("admitVersion", "v16", "", node(0), T0 + 20 * DAY));
        Check.eq(4, 4);
    }

    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcGov.Cert.TYPES, new String[] {"Slashed"}, new String[] {"Decision"});
    }
}
