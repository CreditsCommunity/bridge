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
        g.slashed(id, wallet(node), String.format("0x%040x", node + 1), now - 5, wallet(90 + node), cs, now);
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
        g.propose("reserve", text(7), "return", GovTest.node(1), now);
        g.propose("reserve", text(7), "prover", GovTest.node(2), now);
        // a held slash: return is allowed early (an early return), until it is pooled
        slash(g, 1, 3, 10_000_000L, now - 31 * DAY);
        g.propose("reserve", text(3), "return", GovTest.node(3), now);
        long late = T0 + 90 * DAY;
        Check.throwsPrefix("state", () -> g.propose("reserve", text(3), "return", GovTest.node(4), late));
        Check.throwsPrefix("state", () -> g.propose("reserve", text(3), "prover", GovTest.node(4), late));
        // a slash of another node stays proposable; the pool reimburse needs a pooled slash
        slash(g, 2, 4, 10_000_000L, late);
        g.propose("reserve", text(4), "return", GovTest.node(5), late);
        String h = "reimburse|0x" + "ab".repeat(32);
        g.propose("reserve", "pool", h, GovTest.node(6), late);
        CsUsdcGov.Gov h0 = GovTest.fresh();
        slash(h0, 1, 3, 10_000_000L, T0);
        Check.throwsPrefix("state", () -> h0.propose("reserve", "pool", h, GovTest.node(0), T0 + 89 * DAY));
        h0.propose("reserve", "pool", h, GovTest.node(0), T0 + 90 * DAY);
        // a reimburse to a wallet is as before
        g.propose("reserve", text(9), h, GovTest.node(0), late);
    }

    static void testExecutedReturnAndProverMarkTheSlash() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        long now = T0 + 14 * DAY;
        long p = g.propose("reserve", text(3), "prover", GovTest.node(0), T0);
        long r = g.propose("reserve", text(3), "return", GovTest.node(1), T0 + 7 * DAY);
        GovTest.yes(g, p, 0, 5, T0, m);
        GovTest.yes(g, r, 0, 5, T0 + 7 * DAY, m);
        Check.eq("executed", GovTest.exec(g, p, now, m, e));
        Check.isTrue(g.slashes.get(1L).proverPaid && !g.slashes.get(1L).returned);
        Check.eq("executed", GovTest.exec(g, r, now + 21 * DAY + HOUR_MS, m, e));    // one subject: the second waits 21 d + 1 h
        Check.isTrue(g.slashes.get(1L).returned);
        Check.eq(2L, e[CsUsdcGov.DECISIONS + 5].count);          // Bonds
        // the return and the prover share took all of it: pooled from 30 days after arrival, no new return
        Check.throwsPrefix("state", () -> g.propose("reserve", text(3), "return", GovTest.node(2), now + 22 * DAY));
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
        Check.eq(text(3), p.key);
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
        k.propose("reserve", text(3), "prover", GovTest.node(0), T0 + 20 * DAY);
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
            Check.isTrue(g.poolNodes.size() <= CsUsdcGov.Gov.MAX_TOMBSTONES);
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
        Check.throwsPrefix("state", () -> g.propose("reserve", text(0), "return", GovTest.node(0), late));    // pooled, held
        slash(g, 100, 70, 1_000_000L, late);                      // evicts the oldest pooled record: node 0's
        Check.isTrue(!g.slashes.containsKey(0L));
        Check.throwsPrefix("state", () -> g.propose("reserve", text(0), "return", GovTest.node(0), late));
        Check.throwsPrefix("state", () -> g.propose("reserve", text(0), "prover", GovTest.node(1), late));
        g.propose("reserve", text(70), "return", GovTest.node(2), late);               // another node stays open
        // a new slash of the node makes it proposable again (an unpooled record is held)
        slash(g, 101, 0, 1_000_000L, late);
        g.propose("reserve", text(0), "return", GovTest.node(3), late);
    }

    // ---- fix round 1: Gov follows what Bonds does ----------------------------------------------------------------------

    /** I-1: an early return leaves the prover's 10 %: no pooling at 30 d, and the automatic prover is still made. */
    static void testEarlyReturnKeepsTheProverShareAndTheAutoProver() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        long r = g.propose("reserve", text(3), "return", GovTest.node(0), T0);
        GovTest.yes(g, r, 0, 5, T0, m);
        Check.eq("executed", GovTest.exec(g, r, T0 + 14 * DAY, m, e));
        Check.isTrue(g.slashes.get(1L).returned && !g.slashes.get(1L).proverPaid);
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 30 * DAY));              // not "all of it"
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));      // the automatic prover is made
        g.propose("reserve", text(3), "prover", GovTest.node(1), T0 + 30 * DAY);
    }

    /** I-2: return and prover act on the node's latest slash (Bonds' `latest`), as the rules do. */
    static void testReturnAndProverActOnTheLatestSlashOnly() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        slash(g, 2, 3, 10_000_000L, T0 + 20 * DAY);
        // the automatic prover is for the latest slash only (S1's arrival is 30 days old, S2's is not)
        Check.eq(0, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));
        Check.eq(1, g.lazy(T0 + 50 * DAY, new CsUsdcGov().core.budget()));
        long p = g.propose("reserve", text(3), "prover", GovTest.node(0), T0 + 50 * DAY);
        GovTest.yes(g, p, 0, 5, T0 + 50 * DAY, m);
        Check.eq("executed", GovTest.exec(g, p, T0 + 64 * DAY, m, e));
        Check.isTrue(g.slashes.get(2L).proverPaid && !g.slashes.get(1L).proverPaid);
        // S1 is pooled at 90 d, S2 (the latest) is not: the node is still proposable, as Bonds acts on S2
        long later = T0 + 95 * DAY;
        Check.isTrue(g.pooled(g.slashes.get(1L), later) && !g.pooled(g.slashes.get(2L), later));
        g.propose("reserve", text(3), "return", GovTest.node(2), later);
        // the latest pooled: refused even though an older one is... also pooled; and when only the OLDER is unpooled, still refused
        CsUsdcGov.Gov h = GovTest.fresh();
        slash(h, 1, 3, 10_000_000L, T0 + 60 * DAY);
        slash(h, 2, 3, 10_000_000L, T0);                                        // an older arrival with the greater id
        Check.isTrue(h.latest(wallet(3)) == h.slashes.get(2L));
        Check.throwsPrefix("state", () -> h.propose("reserve", text(3), "return", GovTest.node(0), T0 + 91 * DAY));
    }

    /** I-4: a second payout decision on one subject waits until the first is past Bonds' delay (21 d after it was executed). */
    static void testSecondPayoutDecisionOfASubjectWaitsForTheFirst() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        long r = g.propose("reserve", text(3), "return", GovTest.node(0), T0);
        long p = g.propose("reserve", text(3), "prover", GovTest.node(1), T0 + 7 * DAY);   // its window reaches past the hold
        long o = g.propose("reserve", text(4), "prover", GovTest.node(2), T0);              // another subject
        GovTest.yes(g, r, 0, 5, T0, m);
        GovTest.yes(g, p, 0, 5, T0 + 7 * DAY, m);
        GovTest.yes(g, o, 0, 5, T0, m);
        long t = T0 + 14 * DAY;
        Check.eq("executed", GovTest.exec(g, r, t, m, e));
        Check.throwsPrefix("time", () -> GovTest.exec(g, p, t + 1, m, e));
        Check.eq("executed", GovTest.exec(g, o, t + 1, m, e));
        Check.throwsPrefix("time", () -> GovTest.exec(g, p, t + 21 * DAY + HOUR_MS - 1, m, e));
        Check.eq("executed", GovTest.exec(g, p, t + 21 * DAY + HOUR_MS, m, e));
        // uphold and cancel (applied at once in Bonds) are not held
        long u1 = g.propose("reserve", "9", "uphold", GovTest.node(3), t + 22 * DAY);
        long u2 = g.propose("reserve", "9", "cancel", GovTest.node(4), t + 22 * DAY);
        GovTest.yes(g, u1, 0, 5, t + 22 * DAY, m);
        GovTest.yes(g, u2, 0, 5, t + 22 * DAY, m);
        Check.eq("executed", GovTest.exec(g, u1, t + 22 * DAY, m, e));
        Check.eq("executed", GovTest.exec(g, u2, t + 22 * DAY, m, e));
    }

    /** The value of `static final long NAME = a[L] * b[L];` or `= a[L];` in src (numbers may have underscores). */
    static long constant(String src, String name) {
        Matcher m = Pattern.compile(name + "\\s*=\\s*([0-9_]+)L?(?:\\s*\\*\\s*([0-9_]+)L?)?;").matcher(src);
        Check.isTrue(m.find());
        long v = Long.parseLong(m.group(1).replace("_", ""));
        return m.group(2) == null ? v : v * Long.parseLong(m.group(2).replace("_", ""));
    }

    /** I-4: the subject is remembered 21 d + 1 h (not 14 d): the hold cannot be lost to the idle eviction. */
    static void testSubjectsAreKeptUntilTheHoldIsOver() throws java.io.IOException {
        Check.eq(21 * DAY + CsUsdcGov.Gov.SKEW_MS, CsUsdcGov.Gov.SUBJECT_IDLE_MS);
        // derived from the constants of the lib Decisions Bonds runs: the 7-day delay, the 14-day age and the 1 h skew
        String src = new String(java.nio.file.Files.readAllBytes(java.nio.file.Path.of("../src/lib/Decisions.java")));
        long delay = constant(src, "DELAY_MS");
        long expire = constant(src, "EXPIRE_MS");
        long skew = constant(src, "SKEW_MS");
        Check.eq(delay + expire + skew, CsUsdcGov.Gov.HOLD_MS);
        Check.eq(CsUsdcGov.Gov.SUBJECT_IDLE_MS, CsUsdcGov.Gov.HOLD_MS);
    }

    /** I-3: pooling counts from the later of the arrival and the `uphold` Gov executed; the automatic prover is made again. */
    static void testUpholdMovesPoolingAndRearmsTheAutoProver() {
        CsUsdcGov.Gov g = GovTest.fresh();
        CsUsdcGov.Members m = GovTest.members(7);
        CsUsdcGov.Chan[] e = GovTest.ends();
        slash(g, 1, 3, 10_000_000L, T0);
        Check.eq(1, g.lazy(T0 + 30 * DAY, new CsUsdcGov().core.budget()));     // made, but relayers do not sign it under appeal
        long up = g.propose("reserve", "1", "uphold", GovTest.node(0), T0 + 79 * DAY);
        GovTest.yes(g, up, 0, 5, T0 + 79 * DAY, m);
        Check.eq("executed", GovTest.exec(g, up, T0 + 80 * DAY - 1, m, e));
        Check.eq(T0 + 80 * DAY - 1, g.slashes.get(1L).appealSeen);
        Check.isTrue(!g.pooled(g.slashes.get(1L), T0 + 90 * DAY));              // the 90 days count from the uphold
        Check.isTrue(g.pooled(g.slashes.get(1L), T0 + 170 * DAY - 1));
        Check.eq(0, g.lazy(T0 + 109 * DAY, new CsUsdcGov().core.budget()));
        Check.eq(1, g.lazy(T0 + 110 * DAY, new CsUsdcGov().core.budget()));    // 30 days after the uphold
    }

    /** M-1: no LinkedHashSet in state. */
    static void testTombstonesAreATreeMap() {
        CsUsdcGov.Gov g = GovTest.fresh();
        Check.isTrue((Object) g.poolNodes instanceof java.util.TreeMap);
    }

    // ---- getSlash and getApproved ---------------------------------------------------------------------------------

    static void testGetSlashJson() {
        CsUsdcGov.Gov g = GovTest.fresh();
        slash(g, 7, 3, 12_345_000L, T0);
        Check.eq("{\"slashId\":7,\"nodeWallet\":\"" + text(3) + "\",\"signer\":\"" + String.format("0x%040x", 4) + "\",\"slashedAt\":"
                + (T0 - 5) + ",\"prover\":\"" + CsUsdcGov.Enc.encode(wallet(93)) + "\",\"reserveCs\":\"12.345000\",\"arrivedAt\":" + T0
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
