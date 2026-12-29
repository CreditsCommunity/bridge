import java.nio.file.Files;
import java.nio.file.Path;
import java.util.TreeMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Gov's slash records and reserve rules at module level (plan Task 33; spec §5.9.3 "Per-slash reserve rules"), the vault
 * actions of getApproved, and the check that the kinds Gov emits are the kinds the targets accept.
 */
final class SlashTest {

    static final long T0 = GovTest.T0;
    static final long DAY = GovTest.DAY;
    static final long HOUR_MS = 3_600_000L;

    static byte[] wallet(int i) {
        return Keys.key(5, i);
    }

    static String text(int i) {
        return CsUsdcGov.Enc.encode(wallet(i));
    }

    static void slash(CsUsdcGov.Gov g, long id, int node, long cs, long now) {
        g.slashed(id, wallet(node), String.format("0x%040x", node + 1), now, wallet(90 + node), cs, now);
    }

    // ---- the records -------------------------------------------------------------------------------

    static void testSlashRecordsBoundedOldestPooledEvictedFirst() {
        CsUsdcGov.Gov g = GovTest.fresh();
        for (int i = 0; i < CsUsdcGov.Gov.MAX_SLASHES; i++) {
            slash(g, i + 1, i, 1_000_000L * (i + 1), T0 + i);
        }
        Check.eq(64, g.slashes.size());
        // none pooled yet: a new Slashed is refused and nothing changes
        Check.throwsPrefix("limit", () -> slash(g, 100, 70, 5, T0 + 64));
        Check.eq(64, g.slashes.size());
        // 90 days after the arrival of the first ones they are pooled: the oldest pooled goes
        long later = T0 + 90 * DAY + 2;
        Check.isTrue(g.pooled(g.slashes.get(1L), later) && g.pooled(g.slashes.get(3L), later) && !g.pooled(g.slashes.get(64L), later));
        slash(g, 100, 70, 5, later);
        Check.eq(64, g.slashes.size());
        Check.isTrue(!g.slashes.containsKey(1L) && g.slashes.containsKey(2L) && g.slashes.containsKey(3L) && g.slashes.containsKey(100L));
    }

    static void testPoolingAfter30DaysOnceReturnedElse90() {
        CsUsdcGov.Gov g = GovTest.fresh();
        slash(g, 1, 1, 10_000_000L, T0);
        slash(g, 2, 2, 10_000_000L, T0);
        g.slashes.get(1L).returned = true;                   // the executed decisions took all of it: the return and the prover share
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 30 * DAY));       // a return alone leaves the prover's share
        g.slashes.get(1L).proverPaid = true;
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 30 * DAY - 1));
        Check.isTrue(g.pooled(g.slashes.get(1L), T0 + 30 * DAY));
        Check.isTrue(!g.pooled(g.slashes.get(2L), T0 + 90 * DAY - 1));
        Check.isTrue(g.pooled(g.slashes.get(2L), T0 + 90 * DAY));
        g.slashes.get(2L).proverPaid = true;                 // the prover's 10 % alone is not all of it
        Check.isTrue(!g.pooled(g.slashes.get(2L), T0 + 30 * DAY));
    }

    // ---- the reserve rules at propose ------------------------------------------------------------------

    static void testReserveRules() {
        CsUsdcGov.Gov g = GovTest.fresh();
        long now = T0 + 31 * DAY;
        // uphold and cancel by slashId need no record (Gov may not hold the Slashed); return and prover for a node
        // Gov holds no record of are allowed (an early return; a withheld Slashed)
        g.propose("reserve", "777", "uphold", GovTest.node(0), now);
        g.propose("reserve", "777:r", "return", GovTest.node(1), now);
        g.propose("reserve", "777:p", "prover", GovTest.node(2), now);
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "777:p", "return", GovTest.node(2), now));      // the key says which
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", text(7), "return", GovTest.node(2), now));      // a node wallet is no key
        // a held slash: return is allowed early (an early return), until it is pooled
        slash(g, 1, 3, 10_000_000L, now - 31 * DAY);
        g.propose("reserve", "1:r", "return", GovTest.node(3), now);
        long late = T0 + 90 * DAY;
        Check.throwsPrefix("state", () -> g.propose("reserve", "1:r", "return", GovTest.node(4), late));
        Check.throwsPrefix("state", () -> g.propose("reserve", "1:p", "prover", GovTest.node(4), late));
        // a slash of another node stays proposable; the pool reimburse needs a pooled slash
        slash(g, 2, 4, 10_000_000L, late);
        g.propose("reserve", "2:r", "return", GovTest.node(5), late);
        String h = "reimburse|0x" + "ab".repeat(32);
        g.propose("reserve", "pool", h, GovTest.node(6), late);
        CsUsdcGov.Gov h0 = GovTest.fresh();
        slash(h0, 1, 3, 10_000_000L, T0);
        Check.throwsPrefix("state", () -> h0.propose("reserve", "pool", h, GovTest.node(0), T0 + 89 * DAY));
        h0.propose("reserve", "pool", h, GovTest.node(0), T0 + 90 * DAY);
        // a reimburse to a wallet is as before (its own subject, never a slash's)
        g.propose("reserve", text(9), h, GovTest.node(0), late);
    }

    static void testExecutedReturnAndProverMarkTheSlash() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        long now = T0 + 14 * DAY;
        long p = g.propose("reserve", "1:p", "prover", GovTest.node(0), T0);
        long r = g.propose("reserve", "1:r", "return", GovTest.node(1), T0);
        GovTest.yes(g, p, 0, 5, T0, m);
        GovTest.yes(g, r, 0, 5, T0, m);
        Check.eq("executed", GovTest.exec(g, p, now, m, e));
        Check.isTrue(g.slashes.get(1L).proverPaid && !g.slashes.get(1L).returned);
        Check.eq("executed", GovTest.exec(g, r, now, m, e));    // two subjects: both at once
        Check.isTrue(g.slashes.get(1L).returned);
        Check.eq(2L, e[CsUsdcGov.DECISIONS + 5].count);          // Bonds
        // the return and the prover share took all of it: pooled from 30 days after arrival, no new return
        Check.throwsPrefix("state", () -> g.propose("reserve", "1:r", "return", GovTest.node(2), T0 + 30 * DAY));
    }

    // ---- the automatic prover proposal ---------------------------------------------------------------------

    static void testAutoProverProposal30DaysAfterArrival() {
        CsUsdcGov.Gov g = GovTest.fresh();
        slash(g, 1, 3, 10_000_000L, T0);
        slash(g, 2, 4, 10_000_000L, T0 + 1);
        g.slashed(3, wallet(5), "0x" + "05".repeat(20), T0, wallet(5), 10_000_000L, T0);     // a self-proof: no share, no proposal
        CsUsdcGov.Budget b = new CsUsdcGov().core.budget();
        Check.eq(0, g.lazy(T0 + 30 * DAY - 1, b));
        Check.eq(1, g.lazy(T0 + 30 * DAY, b));
        Check.eq(1, g.props.size());
        CsUsdcGov.Gov.Prop p = g.props.get(0L);
        Check.eq("prover", p.value);
        Check.eq("1:p", p.key);
        Check.eq(CsUsdcGov.GovParams.K_RESERVE, p.kind);
        Check.isTrue(p.two);
        Check.eq(0, g.lazy(T0 + 30 * DAY, b));                    // once
        Check.eq(1, g.lazy(T0 + 30 * DAY + 1, b));
        Check.eq(2, g.props.size());
        // not for a slash already returned, nor when a prover proposal for the node is open
        CsUsdcGov.Gov h = GovTest.fresh();
        slash(h, 1, 3, 10_000_000L, T0);
        h.slashes.get(1L).proverPaid = true;
        Check.eq(0, h.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        CsUsdcGov.Gov k = GovTest.fresh();
        slash(k, 1, 3, 10_000_000L, T0);
        k.propose("reserve", "1:p", "prover", GovTest.node(0), T0 + 20 * DAY);
        Check.eq(0, k.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        Check.isTrue(!k.slashes.get(1L).autoMade);                  // skipped this run only
        // the other proposal fails (never passed): the automatic one is still made
        Check.eq(1, k.lazy(T0 + 34 * DAY, new CsUsdcGov().core.budget()));
        Check.isTrue(k.slashes.get(1L).autoMade);
        // a prover proposal that executed (proverPaid) makes the automatic one needless
        CsUsdcGov.Gov z = GovTest.fresh();
        slash(z, 1, 3, 10_000_000L, T0);
        z.slashes.get(1L).proverPaid = true;
        Check.eq(0, z.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
    }

    static void testAutoProposalsAreBoundedAndSpendTheBudget() {
        CsUsdcGov.Gov g = GovTest.fresh();
        for (int i = 0; i < 20; i++) {
            slash(g, i + 1, i, 10_000_000L, T0);
        }
        CsUsdcGov.Budget b = new CsUsdcGov().core.budget();
        Check.eq(CsUsdcGov.Gov.MAX_AUTO, g.lazy(T0 + 30 * DAY, b));
        Check.eq(CsUsdcGov.Gov.MAX_AUTO, g.props.size());
        Check.eq(0, g.lazy(T0 + 30 * DAY, b));
        // an exhausted budget makes none
        CsUsdcGov.Gov h = GovTest.fresh();
        slash(h, 1, 3, 10_000_000L, T0);
        CsUsdcGov.Budget spent = new CsUsdcGov().core.budget();
        while (spent.take()) {
            // drain
        }
        Check.eq(0, h.lazy(T0 + 30 * DAY, spent));
        Check.eq(1, h.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        // the creator is nobody: the per-creator limit is not used
        Check.isTrue(java.util.Arrays.equals(new byte[32], h.props.get(0L).creator));
    }

    // ---- the slashId dedup and the evicted records --------------------------------------------------------------

    static void testOldNeverAppliedIdIsAcceptedAndItsReplayRefused() {
        CsUsdcGov.Gov g = GovTest.fresh();
        Check.isTrue(!g.slashApplied(5));
        slash(g, 400, 1, 1_000_000L, T0);                       // far above 5: a sliding window would now refuse 5
        Check.isTrue(!g.slashApplied(5));
        slash(g, 5, 2, 1_000_000L, T0 + 1);                     // never applied: accepted
        Check.isTrue(g.slashApplied(5) && g.slashApplied(400) && !g.slashApplied(6));
        Check.throwsPrefix("done", () -> slash(g, 5, 2, 1_000_000L, T0 + 2));
        Check.throwsPrefix("done", () -> slash(g, 400, 1, 1_000_000L, T0 + 2));
    }

    static void testEvictedIdsStayAppliedAndTheTombstonesAreBounded() {
        CsUsdcGov.Gov g = GovTest.fresh();
        long t = T0;
        for (long id = 1; id <= 64 + 300; id++) {               // id 0 is never applied: a gap that keeps the floor at 0
            slash(g, id, (int) (id % 50), 1_000_000L, t);
            t += 91 * DAY;                                         // every older record is pooled when the next arrives
            Check.isTrue(g.slashes.size() <= 64 && g.slashEvicted.size() <= CsUsdcGov.Gov.MAX_TOMBSTONES);
        }
        // an evicted id is applied for good (replay refused) as long as it is tombstoned or below the floor
        Check.throwsPrefix("done", () -> slash(g, 1, 1, 1_000_000L, T0 + 10_000 * DAY));
        Check.throwsPrefix("done", () -> slash(g, 300, 1, 1_000_000L, T0 + 10_000 * DAY));
        // 300 evictions above the gap: the gap id 0 was forced below the floor (declared late)
        Check.isTrue(g.slashApplied(0));
        Check.isTrue(g.slashFloor > 0);
    }

    static void testReserveRuleHoldsAfterThePooledRecordIsEvicted() {
        CsUsdcGov.Gov g = GovTest.fresh();
        for (int i = 0; i < CsUsdcGov.Gov.MAX_SLASHES; i++) {
            slash(g, i, i, 1_000_000L, T0 + i);
        }
        long late = T0 + 91 * DAY;
        Check.throwsPrefix("state", () -> g.propose("reserve", "0:r", "return", GovTest.node(0), late));    // pooled, held
        slash(g, 100, 70, 1_000_000L, late);                      // evicts the oldest pooled record: slash 0
        Check.isTrue(!g.slashes.containsKey(0L));
        Check.throwsPrefix("state", () -> g.propose("reserve", "0:r", "return", GovTest.node(0), late));    // its tombstone keeps it refused
        Check.throwsPrefix("state", () -> g.propose("reserve", "0:p", "prover", GovTest.node(1), late));
        g.propose("reserve", "100:r", "return", GovTest.node(2), late);                // an unpooled slash stays open
        // a new slash of the same node is another id: proposable
        slash(g, 101, 0, 1_000_000L, late);
        g.propose("reserve", "101:r", "return", GovTest.node(3), late);
    }

    // ---- fix round 2: Bonds' per-slash decisions, Gov proposes per slash ------------------------------------------------

    /** I-1: an early return leaves the prover's 10 %: no pooling at 30 d, and the automatic prover is still made. */
    static void testEarlyReturnKeepsTheProverShareAndTheAutoProver() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        long r = g.propose("reserve", "1:r", "return", GovTest.node(0), T0);
        GovTest.yes(g, r, 0, 5, T0, m);
        Check.eq("executed", GovTest.exec(g, r, T0 + 14 * DAY, m, e));
        Check.isTrue(g.slashes.get(1L).returned && !g.slashes.get(1L).proverPaid);
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 30 * DAY));              // not "all of it"
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));      // the automatic prover is made
        g.propose("reserve", "1:p", "prover", GovTest.node(1), T0 + 30 * DAY);
    }

    /** Bonds keys return and prover by slash: each slash of a node gets its own automatic prover, and a decision marks only its slash. */
    static void testReturnAndProverAreKeyedBySlash() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        slash(g, 2, 3, 10_000_000L, T0 + 20 * DAY);                              // the same node, a newer slash
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));      // S1's own prover, not S2's yet
        Check.eq("1:p", g.props.get(0L).key);
        GovTest.yes(g, 0L, 0, 5, T0 + 30 * DAY, m);                              // passed: still open at day 50
        Check.eq(1, g.lazy(T0 + 50 * DAY, new CsUsdcGov().core.budget()));
        Check.eq("2:p", g.props.get(1L).key);
        GovTest.yes(g, 1L, 0, 5, T0 + 50 * DAY, m);
        Check.eq("executed", GovTest.exec(g, 1L, T0 + 64 * DAY, m, e));
        Check.isTrue(g.slashes.get(2L).proverPaid && !g.slashes.get(1L).proverPaid);
        // each slash is pooled on its own date: S1 at 90 d, S2 later; the older one is refused, the newer is not
        long later = T0 + 95 * DAY;
        Check.isTrue(g.pooled(g.slashes.get(1L), later) && !g.pooled(g.slashes.get(2L), later));
        Check.throwsPrefix("state", () -> g.propose("reserve", "1:r", "return", GovTest.node(2), later));
        g.propose("reserve", "2:r", "return", GovTest.node(2), later);
    }

    /** Return and prover of one slash are two subjects: both execute the same day, nothing is held (the Gov hold is gone). */
    static void testReturnAndProverOfOneSlashBothExecuteAtOnce() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        long r = g.propose("reserve", "3:r", "return", GovTest.node(0), T0);
        long p = g.propose("reserve", "3:p", "prover", GovTest.node(1), T0);
        GovTest.yes(g, r, 0, 5, T0, m);
        GovTest.yes(g, p, 0, 5, T0, m);
        long t = T0 + 14 * DAY;
        Check.eq("executed", GovTest.exec(g, r, t, m, e));
        Check.eq("executed", GovTest.exec(g, p, t, m, e));
        Check.eq(g.seqs.get("12:3:r"), g.seqs.get("12:3:p"));                     // each its own subject, the first seq of each
        Check.isTrue(g.seqs.containsKey("12:3:r") && g.seqs.containsKey("12:3:p"));
    }

    /** N-2: an automatic prover that expired (or failed) while the slash is unpaid and unpooled is made again; a paid one is not. */
    static void testAutoProverIsMadeAgainWhenItExpires() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        slash(g, 1, 3, 10_000_000L, T0);
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        long a = g.props.get(0L).id;
        GovTest.yes(g, a, 0, 5, T0 + 30 * DAY, m);                                   // passed, never executed
        long end = T0 + 30 * DAY + CsUsdcGov.Gov.VOTING_MS + CsUsdcGov.Gov.EXEC_MS;
        Check.eq(0, g.lazy(end, new CsUsdcGov().core.budget()));                    // the window is still open
        Check.eq(1, g.lazy(end + 1, new CsUsdcGov().core.budget()));                // expired: made again
        Check.eq(2, g.props.size());
        Check.eq("1:p", g.props.get(1L).key);
        Check.eq(0, g.lazy(end + 2, new CsUsdcGov().core.budget()));                // once per expiry
        // an expired one of a slash that is pooled by then, or paid, is not made again
        CsUsdcGov.Gov h = GovTest.fresh();
        slash(h, 1, 3, 10_000_000L, T0);
        Check.eq(1, h.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        Check.eq(0, h.lazy(T0 + 90 * DAY, new CsUsdcGov().core.budget()));
    }

    /** The pooling date is max(slashedAt, uphold's executedAt) + 90 d: Bonds' guard date (a Slashed that arrived late is pooled by its own slashedAt). */
    static void testPoolingDateCountsFromSlashedAtAndTheUphold() {
        CsUsdcGov.Gov g = GovTest.fresh();
        g.slashed(1, wallet(3), "0x" + "01".repeat(20), T0, wallet(93), 10_000_000L, T0 + 60 * DAY);     // arrived 60 d late
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 90 * DAY - 1));
        Check.isTrue(g.pooled(g.slashes.get(1L), T0 + 90 * DAY));
        g.slashes.get(1L).appealSeen = T0 + 80 * DAY;
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 170 * DAY - 1));
        Check.isTrue(g.pooled(g.slashes.get(1L), T0 + 170 * DAY));
    }

    /** I-3: pooling counts from the `uphold` Gov executed (Bonds records its executedAt); the automatic prover is made again. */
    static void testUpholdMovesPoolingAndRearmsTheAutoProver() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));     // made, but Bonds refuses a prover under appeal
        g.slashes.get(1L).proverPaid = true;                                    // Gov marked it executed
        long up = g.propose("reserve", "1", "uphold", GovTest.node(0), T0 + 79 * DAY);
        GovTest.yes(g, up, 0, 5, T0 + 79 * DAY, m);
        Check.eq("executed", GovTest.exec(g, up, T0 + 80 * DAY - 1, m, e));
        Check.eq(T0 + 80 * DAY - 1, g.slashes.get(1L).appealSeen);
        Check.isTrue(!g.slashes.get(1L).proverPaid && !g.slashes.get(1L).returned);
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 90 * DAY));              // the 90 days count from the uphold
        Check.isTrue(g.pooled(g.slashes.get(1L), T0 + 170 * DAY - 1));
        Check.eq(0, g.lazy(T0 + 109 * DAY, new CsUsdcGov().core.budget()));
        Check.eq(1, g.lazy(T0 + 110 * DAY, new CsUsdcGov().core.budget()));    // 30 days after the uphold
    }

    /** Subjects are kept 14 d + 1 h (Bonds' own table does the same): no per-subject hold remains. */
    static void testSubjectsAreKeptAsLongAsBondsKeepsThem() throws java.io.IOException {
        String src = new String(java.nio.file.Files.readAllBytes(java.nio.file.Path.of("../src/lib/Decisions.java")));
        Check.eq(constant(src, "EXPIRE_MS") + constant(src, "SKEW_MS"), CsUsdcGov.Gov.SUBJECT_IDLE_MS);
    }

    /** The reserve decisions of a slash: `uphold` and `cancel` by slashId, return and prover by `<slashId>:r|p`, reimburse of `pool`. */
    static void testReserveKeyFormats() {
        CsUsdcGov.Gov g = GovTest.fresh();
        String h = "reimburse|0x" + "ab".repeat(32);
        g.propose("reserve", "5", "uphold", GovTest.node(0), T0);
        g.propose("reserve", "5:r", "return", GovTest.node(0), T0);
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "5", "return", GovTest.node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "5:r", "prover", GovTest.node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "5:r", "uphold", GovTest.node(0), T0));
        Check.throwsPrefix("mismatch", () -> g.propose("reserve", "5:x", "return", GovTest.node(0), T0));
        Check.throwsPrefix("address", () -> g.propose("reserve", "5", h, GovTest.node(0), T0));      // a slashId is no reimburse key
    }

    // ---- fix round 4: N of a two-thirds vote = the members plus the nodes that left in the last 90 days -------------------------

    static CsUsdcGov.Gov.Prop twoThirdsWithYes(CsUsdcGov.Gov g, CsUsdcGov.Members m, int yes) {
        long id = g.propose("bond", "", "100000.000000", GovTest.node(0), T0);
        GovTest.yes(g, id, 0, yes, T0, m);
        return g.props.get(id);
    }

    /** A set of the nodes with these indices (node i: GovTest.node(i)). */
    static CsUsdcGov.Members set(int... idx) {
        return CsUsdcGov.Members.parse(setText(idx));
    }

    static String setText(int... idx) {
        StringBuilder b = new StringBuilder();
        for (int j = 0; j < idx.length; j++) {
            int i = idx[j];
            b.append(j == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return b.toString();
    }

    static void testTwoThirdsNCountsTheNodesThatLeftInTheLast90Days() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m6 = GovTest.members(6);
        g.copyChanged(GovTest.members(7), m6, T0);                        // 7 -> 6: node 6 slashed (or left) at T0
        CsUsdcGov.Gov.Prop p4 = twoThirdsWithYes(g, m6, 4);
        Check.isTrue(!g.passes(p4, m6, T0 + 1));                          // N = 7: two thirds is 5
        Check.isTrue(!g.passes(p4, m6, T0 + 90 * DAY - 1));
        Check.isTrue(g.passes(p4, m6, T0 + 90 * DAY));                    // N = 6: 4
        long maj = g.propose("param", "bridgeFee", "0.1", GovTest.node(1), T0);
        GovTest.yes(g, maj, 0, 4, T0, m6);
        Check.isTrue(g.passes(g.props.get(maj), m6, T0 + 1));             // a majority kind is unchanged
        CsUsdcGov.Gov h = GovTest.fresh();
        h.copyChanged(GovTest.members(7), m6, T0);
        Check.isTrue(h.passes(twoThirdsWithYes(h, m6, 5), m6, T0 + 1));
    }

    static void testOneOutOneInInTheSameUpdateStillCountsTheLeaver() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members old = GovTest.members(7);                       // nodes 0..6
        CsUsdcGov.Members neu = set(0, 1, 2, 3, 4, 5, 7);                 // node 6 out, node 7 in: still 7 members
        g.copyChanged(old, neu, T0);
        CsUsdcGov.Gov.Prop p = twoThirdsWithYes(g, neu, 4);
        Check.isTrue(!g.passes(p, neu, T0 + 1));                          // N = 8: two thirds is 6
        GovTest.yes(g, p.id, 4, 6, T0, neu);
        Check.isTrue(g.passes(p, neu, T0 + 1));
        Check.isTrue(g.passes(p, neu, T0 + 90 * DAY));                    // 6 of 7 after the window
    }

    static void testSeveralDeparturesAndReadmission() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m5 = GovTest.members(5);
        g.copyChanged(GovTest.members(7), m5, T0);                        // nodes 5 and 6 together
        CsUsdcGov.Gov.Prop p = twoThirdsWithYes(g, m5, 4);
        Check.isTrue(!g.passes(p, m5, T0 + 1));                           // N = 7: 5
        GovTest.yes(g, p.id, 4, 5, T0, m5);
        Check.isTrue(g.passes(p, m5, T0 + 1));
        // node 6 is a member again: counted once, as a member
        CsUsdcGov.Members back = set(0, 1, 2, 3, 4, 6);
        g.copyChanged(m5, back, T0 + DAY);
        CsUsdcGov.Gov.Prop q = twoThirdsWithYes(g, back, 4);
        Check.isTrue(!g.passes(q, back, T0 + 2 * DAY));                   // 6 members + node 5 = 7: 5
        GovTest.yes(g, q.id, 4, 5, T0, back);
        Check.isTrue(g.passes(q, back, T0 + 2 * DAY));
    }

    static void testBackdatedSlashedChangesNothing() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m6 = GovTest.members(6);
        g.copyChanged(GovTest.members(7), m6, T0);
        CsUsdcGov.Gov.Prop p = twoThirdsWithYes(g, m6, 4);
        g.slashed(1, GovTest.node(6), "0x" + "07".repeat(20), T0 - 200 * DAY, wallet(90), 10_000_000L, T0 + 1);
        Check.isTrue(!g.passes(p, m6, T0 + 2));                           // still N = 7
        CsUsdcGov.Gov h = GovTest.fresh();
        h.slashed(1, GovTest.node(6), "0x" + "07".repeat(20), T0, wallet(90), 10_000_000L, T0);
        Check.isTrue(h.passes(twoThirdsWithYes(h, m6, 4), m6, T0 + 1));   // no departure recorded: nothing counts
    }

    static void testDepartedStoreIsBoundedAndNeverUndercounts() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members none = set(0, 1, 2);
        for (int i = 0; i < 3 * CsUsdcGov.Gov.MAX_DEPARTED; i++) {
            String leaver = ',' + String.format("0x%040x", 5000 + i) + ':' + Keys.wallet(6, i) + ':' + String.format("0x%040x", 6000 + i);
            CsUsdcGov.Members old = CsUsdcGov.Members.parse(setText(0, 1, 2) + leaver);
            g.copyChanged(old, none, T0 + i);                              // one more node leaves each time
            Check.isTrue(g.departed.size() <= CsUsdcGov.Gov.MAX_DEPARTED);
        }
        CsUsdcGov.Members m = GovTest.members(6);
        CsUsdcGov.Gov.Prop p = twoThirdsWithYes(g, m, 6);
        long last = T0 + 3 * CsUsdcGov.Gov.MAX_DEPARTED;
        Check.isTrue(!g.passes(p, m, T0 + 100));                          // 6 + 192 leavers: two thirds is 132
        Check.isTrue(g.passes(p, m, last + 90 * DAY));
    }

    // ---- fix round 3: one reimburse per key (Bonds keeps the newest pending decision of a subject) ----------------------

    static String reim(String list) {
        return "reimburse|" + CsUsdcGov.Enc.of(CsUsdcGov.Enc.text(list));
    }

    static void testReimburseKeyLockedOnlyByAPassedProposalOrTheWindow() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        g.slashed(1, wallet(3), "0x" + "01".repeat(20), T0 - 91 * DAY, wallet(93), 10_000_000L, T0 - 91 * DAY);   // pooled
        String l1 = text(60) + ":1.000000";
        String l2 = text(60) + ":2.000000";
        String l3 = text(60) + ":3.000000";
        long idle = g.propose("reserve", "pool", reim(l3), GovTest.node(5), T0);                                  // nobody votes: blocks nothing
        long p1 = g.propose("reserve", "pool", reim(l1), GovTest.node(0), T0 + 1);
        long p2 = g.propose("reserve", "pool", reim(l2), GovTest.node(1), T0 + 2);                                // allowed beside p1
        g.attach(p1, l1, T0 + 1);
        g.attach(p2, l2, T0 + 2);
        long other = g.propose("reserve", text(9), reim(l2), GovTest.node(2), T0 + 2);                            // another key: free
        GovTest.yes(g, p1, 0, 5, T0 + 1, m);
        GovTest.yes(g, p2, 0, 5, T0 + 2, m);
        long t = T0 + 15 * DAY;
        Check.throwsPrefix("state", () -> GovTest.exec(g, p2, t, m, e));          // p1 has passed and waits
        Check.eq("executed", GovTest.exec(g, p1, t, m, e));
        Check.throwsPrefix("state", () -> GovTest.exec(g, p2, t + 1, m, e));      // the window of p1
        Check.throwsPrefix("state", () -> g.propose("reserve", "pool", reim(l2), GovTest.node(3), t + 21 * DAY + HOUR_MS - 1));
        // after the window a new proposal executes (p2 itself expired: its 21 days ran out)
        long n = g.propose("reserve", "pool", reim(l2), GovTest.node(3), t + 21 * DAY + HOUR_MS);
        g.attach(n, l2, t + 21 * DAY + HOUR_MS);
        GovTest.yes(g, n, 0, 5, t + 21 * DAY + HOUR_MS, m);
        Check.eq("executed", GovTest.exec(g, n, t + 35 * DAY + HOUR_MS, m, e));
        Check.isTrue(idle >= 0 && other >= 0);
    }

    static void testReimburseKeysAreBounded() {
        CsUsdcGov.Gov g = GovTest.fresh();
        g.slashed(1, wallet(3), "0x" + "01".repeat(20), T0 - 91 * DAY, wallet(93), 10_000_000L, T0 - 91 * DAY);
        for (int i = 0; i < CsUsdcGov.Gov.MAX_REIMB; i++) {
            g.reimbAt.put("k" + i, T0);
        }
        Check.throwsPrefix("limit", () -> g.propose("reserve", "pool", reim("x"), GovTest.node(0), T0 + 1));
        g.propose("reserve", "pool", reim("x"), GovTest.node(0), T0 + CsUsdcGov.Gov.REIMB_MS);        // the old ones are dropped first
        Check.eq(0, g.reimbAt.size());
    }

    /** The value of `static final long NAME = a[L] * b[L];` or `= a[L];` in src (numbers may have underscores). */
    static long constant(String src, String name) {
        Matcher m = Pattern.compile(name + "\\s*=\\s*([0-9_]+)L?(?:\\s*\\*\\s*([0-9_]+)L?)?;").matcher(src);
        Check.isTrue(m.find());
        long v = Long.parseLong(m.group(1).replace("_", ""));
        return m.group(2) == null ? v : v * Long.parseLong(m.group(2).replace("_", ""));
    }

    // ---- getSlash and getApproved ---------------------------------------------------------------------------------

    static void testGetSlashJson() {
        CsUsdcGov.Gov g = GovTest.fresh();
        slash(g, 7, 3, 12_345_000L, T0);
        Check.eq("{\"slashId\":7,\"nodeWallet\":\"" + text(3) + "\",\"signer\":\"" + String.format("0x%040x", 4) + "\",\"slashedAt\":"
                + T0 + ",\"prover\":\"" + CsUsdcGov.Enc.encode(wallet(93)) + "\",\"reserveCs\":\"12.345000\",\"arrivedAt\":" + T0
                + ",\"pooled\":false}", g.slashJson(7, T0));
        Check.isTrue(g.slashJson(7, T0 + 90 * DAY).endsWith("\"pooled\":true}"));
        Check.eq("", g.slashJson(8, T0));
    }

    static void testGetApprovedCapGasMinDepositBlockMigrationSeq() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        Check.eq("[]", g.approvedJson());
        String gas = "1000|2000|3000|4000|5000";
        long cap1 = g.propose("cap", "", "100.000000|10.000000", GovTest.node(0), T0);
        long gas1 = g.propose("gasParams", "", gas, GovTest.node(1), T0);
        long md = g.propose("minDeposit", "", "6", GovTest.node(2), T0);
        long cap2 = g.propose("cap", "", "90.000000|9.000000", GovTest.node(3), T0);
        for (long id : new long[] {cap1, gas1, md, cap2}) {
            GovTest.yes(g, id, 0, 5, T0, m);
        }
        long t = T0 + 14 * DAY;
        GovTest.exec(g, gas1, t, m, e);
        GovTest.exec(g, cap2, t + 1, m, e);
        GovTest.exec(g, md, t + 2, m, e);
        GovTest.exec(g, cap1, t + 3, m, e);
        String want = "[{\"proposalId\":" + gas1 + ",\"kind\":\"gasParams\",\"seq\":1,\"cap\":\"\",\"dailyCap\":\"\",\"target\":\"\","
                + "\"gasFee\":\"1000\",\"gasPoolTarget\":\"2000\",\"maxRefundPerTx\":\"3000\",\"maxRefundGasPrice\":\"4000\","
                + "\"maxRefundPerHour\":\"5000\",\"minDeposit\":\"\",\"executedAt\":" + t + "},"
                + "{\"proposalId\":" + cap2 + ",\"kind\":\"cap\",\"seq\":1,\"cap\":\"90.000000\",\"dailyCap\":\"9.000000\",\"target\":\"\","
                + "\"gasFee\":\"\",\"gasPoolTarget\":\"\",\"maxRefundPerTx\":\"\",\"maxRefundGasPrice\":\"\",\"maxRefundPerHour\":\"\","
                + "\"minDeposit\":\"\",\"executedAt\":" + (t + 1) + "},"
                + "{\"proposalId\":" + md + ",\"kind\":\"minDeposit\",\"seq\":1,\"cap\":\"\",\"dailyCap\":\"\",\"target\":\"\","
                + "\"gasFee\":\"\",\"gasPoolTarget\":\"\",\"maxRefundPerTx\":\"\",\"maxRefundGasPrice\":\"\",\"maxRefundPerHour\":\"\","
                + "\"minDeposit\":\"6000000\",\"executedAt\":" + (t + 2) + "},"
                + "{\"proposalId\":" + cap1 + ",\"kind\":\"cap\",\"seq\":2,\"cap\":\"100.000000\",\"dailyCap\":\"10.000000\",\"target\":\"\","
                + "\"gasFee\":\"\",\"gasPoolTarget\":\"\",\"maxRefundPerTx\":\"\",\"maxRefundGasPrice\":\"\",\"maxRefundPerHour\":\"\","
                + "\"minDeposit\":\"\",\"executedAt\":" + (t + 3) + "}]";
        Check.eq(want, g.approvedJson());
        // block and migration: from the lifecycle state, with their own seq; the migration's target is the new vault
        long b = g.propose("block", "", "", GovTest.node(0), t + 4);
        GovTest.yes(g, b, 0, 4, t + 4, m);
        GovTest.exec(g, b, t + 4, m, e);
        long mg = g.propose("migration", Keys.wallet(7, 1), "0x" + "12".repeat(20), GovTest.node(0), t + 5);
        GovTest.yes(g, mg, 0, 4, t + 5, m);
        GovTest.exec(g, mg, t + 5 + 14 * DAY, m, e);
        String j = g.approvedJson();
        Check.isTrue(j.contains("\"proposalId\":" + b + ",\"kind\":\"block\",\"seq\":1,"));
        Check.isTrue(j.contains("\"proposalId\":" + mg + ",\"kind\":\"migration\",\"seq\":1,") && j.contains("\"target\":\"0x" + "12".repeat(20) + "\""));
        Check.isTrue(j.indexOf("\"proposalId\":" + b + ",") > j.indexOf("\"proposalId\":" + cap1 + ","));
    }

    // ---- the kinds Gov emits are the kinds the targets accept ----------------------------------------------------------

    static final String[][] TARGET_SOURCES = {{"Token", "token"}, {"Custody", "custody"}, {"Registry", "registry"},
        {"Attest", "attest"}, {"Tally", "tally"}, {"Bonds", "bonds"}, {"Mint", "mint"}, {"Rewards", "rewards"}};

    /** The `K_<NAME> = n` constants a target's source declares (name -> code). */
    static TreeMap<String, Integer> declared(String dir) throws java.io.IOException {
        TreeMap<String, Integer> out = new TreeMap<>();
        Pattern p = Pattern.compile("(?:static final int|,)\\s*(K_[A-Z_]+)\\s*=\\s*(\\d+)");
        try (java.util.stream.Stream<Path> files = Files.list(Path.of("../src/" + dir))) {
            for (Path f : (Iterable<Path>) files.filter(x -> x.toString().endsWith(".java")).sorted()::iterator) {
                Matcher m = p.matcher(Files.readString(f));
                while (m.find()) {
                    out.put(m.group(1), Integer.parseInt(m.group(2)));
                }
            }
        }
        return out;
    }

    static String constName(String kind) {
        StringBuilder b = new StringBuilder("K_");
        for (char c : kind.replace("Version", "").toCharArray()) {
            b.append(Character.isUpperCase(c) ? "_" + c : String.valueOf(Character.toUpperCase(c)));
        }
        return b.toString();
    }

    static void testEmittedKindsAreTheKindsTargetsAccept() throws java.io.IOException {
        String[][] samples = {{"param", "bridgeFee"}, {"param", "swapFee"}, {"param", "minWithdrawal"}, {"param", "conversionRate"},
            {"param", "conversionMin"}, {"param", "conversionMax"}, {"param", "creditsConfirmations"}, {"param", "ownerShare"},
            {"param", "delegationMin"}, {"param", "minDonors"}, {"param", "maxDonorShare"}, {"admitVersion", "2.0.0"},
            {"retireVersion", "2.0.0"}, {"minDeposit", ""}, {"bond", ""}, {"block", ""}, {"migration", "k"}, {"conflict", "1"},
            {"reserve", "7"}, {"voidShortfall", ""}, {"bondRelease", "final"}, {"price", ""}, {"cap", ""}, {"gasParams", ""}};
        int checked = 0;
        for (int t = 0; t < TARGET_SOURCES.length; t++) {
            Check.eq(TARGET_SOURCES[t][0], CsUsdcGov.GovParams.TARGETS[t]);
            TreeMap<String, Integer> acc = declared(TARGET_SOURCES[t][1]);
            Check.isTrue(!acc.isEmpty());
            // every kind constant a target declares has the value Gov uses for that name
            for (java.util.Map.Entry<String, Integer> k : acc.entrySet()) {
                int gov = -1;
                for (int i = 1; i < CsUsdcGov.GovParams.KINDS.length; i++) {
                    if (constName(CsUsdcGov.GovParams.KINDS[i]).equals(k.getKey())) {
                        gov = i;
                    }
                }
                Check.isTrue(gov > 0);
                Check.eq(gov, (int) k.getValue());
            }
            // every kind Gov emits to a target is declared by it, under the same name and value
            for (String[] s : samples) {
                int kind = CsUsdcGov.GovParams.kind(s[0]);
                if ((CsUsdcGov.GovParams.targets(kind, s[1]) >> t & 1) != 0) {
                    Check.eq(kind, (int) acc.get(constName(s[0])));
                    checked++;
                }
            }
        }
        Check.isTrue(checked > 30);
        // the kinds with no target are the vault actions and the Gov-only parameters (getApproved, getBandParams)
        Check.eq(0, CsUsdcGov.GovParams.targets(CsUsdcGov.GovParams.K_PRICE, ""));
        Check.eq(0, CsUsdcGov.GovParams.targets(CsUsdcGov.GovParams.K_CAP, ""));
        Check.eq(0, CsUsdcGov.GovParams.targets(CsUsdcGov.GovParams.K_GAS, ""));
    }
}
