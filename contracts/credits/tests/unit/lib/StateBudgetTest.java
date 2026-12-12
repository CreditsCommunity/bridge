import java.util.Arrays;

/**
 * The lib's share of every contract's state at its bounds (plan Task 8, S16, N11; spec §5.11): the
 * core with a full genesis and a copy of 64 members, the decisions table at 256 subjects of 80
 * characters and 16 pending values of 1,200, 2 x 64 flags, 10 channel ends (Registry's count) with 6
 * dedup windows, and two snapshots of 10 values and 10 ends. Each contract's StateBudgetTest adds its
 * own structures to these (the static builders below) and calls BudgetSupport.assertBudget.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;

    static String chars(char c, int n) {
        char[] a = new char[n];
        Arrays.fill(a, c);
        return new String(a);
    }

    /** A core in Normal with a full GenesisData and a copy of 64 members. */
    static CsUsdcLib.Core core() {
        CsUsdcLib.Core c = new CsUsdcLib.Core();
        c.now(T0);
        c.state = CsUsdcLib.Core.ST_NORMAL;
        CsUsdcLib.GenesisData g = new CsUsdcLib.GenesisData();
        g.bridge = Keys.key(1, 0);
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 9);
        g.mint = Keys.key(1, 10);
        g.vault = MembersTest.evm(99);
        g.initialSetHash = Keys.key(1, 7);
        g.cap = Long.MAX_VALUE;
        g.dailyCap = Long.MAX_VALUE;
        g.conservativePrice = Long.MAX_VALUE;
        g.t0 = T0;
        g.versions = new String[CsUsdcLib.Genesis.MAX_VERSIONS];
        for (int i = 0; i < g.versions.length; i++) {
            g.versions[i] = String.format("%02d", i) + chars('v', CsUsdcLib.Genesis.MAX_VERSION_LENGTH - 2);
        }
        g.hash = Keys.key(1, 8);
        c.genesis = g;
        c.copy = new CsUsdcLib.Copy();
        c.copy.genesis(CsUsdcLib.Members.parse(MembersTest.set(0, 64)), T0);
        return c;
    }

    /** Decisions at their bounds: 256 subjects (keys of MAX_KEY), 16 pending (values of MAX_VALUE). */
    static CsUsdcLib.Decisions decisions() {
        CsUsdcLib.Decisions d = new CsUsdcLib.Decisions();
        for (int i = 0; i < CsUsdcLib.Decisions.MAX_SUBJECTS; i++) {
            String k = String.format("%2d:%03d", 1 + i % 14, i);
            d.seqs.set(k + chars('k', CsUsdcLib.Decisions.MAX_KEY + 3 - k.length()), Long.MAX_VALUE - i);
        }
        for (int i = 0; i < CsUsdcLib.Decisions.MAX_PENDING; i++) {
            CsUsdcLib.Decisions.Pending p = new CsUsdcLib.Decisions.Pending();
            p.kind = 1;
            p.risk = CsUsdcLib.Decisions.RISK_RAISE;
            p.key = String.format("%03d", i) + chars('k', CsUsdcLib.Decisions.MAX_KEY - 3);
            p.value = chars('v', CsUsdcLib.Decisions.MAX_VALUE);
            p.proposalId = Long.MAX_VALUE - i;
            p.seq = Long.MAX_VALUE - i;
            p.executedAt = T0;
            p.due = T0 + CsUsdcLib.Decisions.DELAY_MS;
            d.pending.add(p);
        }
        return d;
    }

    /** 2 x 64 flags, every one on. */
    static CsUsdcLib.Flags flags() {
        CsUsdcLib.Flags f = new CsUsdcLib.Flags(1);
        for (int i = 0; i < CsUsdcLib.Flags.MAX; i++) {
            f.set(Keys.key(4, i / 2), i % 2 == 0 ? 8 : 16, true, T0 + i);
        }
        return f;
    }

    /** n channel ends, each with records (count and acc as after any number of records). */
    static CsUsdcLib.Chan[] ends(int n) {
        CsUsdcLib.Chan[] e = new CsUsdcLib.Chan[n];
        for (int i = 0; i < n; i++) {
            e[i] = new CsUsdcLib.Chan("decisions.token");
            e[i].add("1", Keys.key(5, i));
            e[i].count = Long.MAX_VALUE;
        }
        return e;
    }

    /** n dedup windows, each full and far along. */
    static CsUsdcLib.SeqWin[] windows(int n) {
        CsUsdcLib.SeqWin[] w = new CsUsdcLib.SeqWin[n];
        for (int i = 0; i < n; i++) {
            w[i] = new CsUsdcLib.SeqWin();
            for (long s = Long.MAX_VALUE / 2; s < Long.MAX_VALUE / 2 + CsUsdcLib.SeqWin.WINDOW; s++) {
                w[i].first(s);
            }
        }
        return w;
    }

    /** Two kept snapshots of 10 values (Long.MIN_VALUE: the longest text) and the given ends. */
    static CsUsdcLib.Snap snap(CsUsdcLib.Chan[] ends) {
        CsUsdcLib.Snap s = new CsUsdcLib.Snap();
        long[] v = new long[10];
        Arrays.fill(v, Long.MIN_VALUE);
        s.take(T0, v, ends);
        s.take(T0 + 3_600_000L, v, ends);
        return s;
    }

    static void testLibWorstCase() {
        CsUsdcLib.Chan[] ends = ends(10);
        Object[] all = {core(), decisions(), flags(), ends, windows(6), snap(ends)};
        int sum = BudgetSupport.part("core (genesis, copy of 64)", all[0])
                + BudgetSupport.part("decisions (256 subjects, 16 pending)", all[1])
                + BudgetSupport.part("flags (2 x 64)", all[2])
                + BudgetSupport.part("channel ends (10)", all[3])
                + BudgetSupport.part("dedup windows (6)", all[4])
                + BudgetSupport.part("snapshots (2 x (10 values + 10 ends))", all[5]);
        int whole = BudgetSupport.serializedSize(all);
        Check.isTrue(whole <= sum, "one stream shares class descriptors");
        Check.eq(CsUsdcLib.Flags.MAX, ((CsUsdcLib.Flags) all[2]).entries.size());
        // at most half of Gov's target (200 KB, the smallest of §5.11): room for each contract's own state.
        // Measured at Task 8: 75,682 B, decisions 47 KB of it (256 keys of 80 and 16 values of 1,200)
        BudgetSupport.assertBudget("lib share", whole, 100 * 1024);
    }

    /**
     * Revision 9.6 (spec §5.7, §5.9.3): Exchange and Gov receive no Decision, so their lib share has no
     * decision table and no decisions dedup window: the core, 4 channel ends (Exchange: sets, credits,
     * debits, payouts) and two snapshots. Exchange's StateBudgetTest adds its own structures to these.
     */
    static void testShareWithoutDecisions() {
        CsUsdcLib.Chan[] ends = ends(4);
        Object[] noDecisions = {core(), ends, snap(ends)};
        int share = BudgetSupport.serializedSize(noDecisions);
        CsUsdcLib.Chan[] all = ends(10);
        int full = BudgetSupport.serializedSize(new Object[] {core(), decisions(), flags(), all, windows(6), snap(all)});
        int table = BudgetSupport.serializedSize(decisions());
        Check.isTrue(share + table <= full, "the share without decisions leaves the decision table out");
        // the 47 KB decision table is gone: what is left is the core (copy of 64, genesis) and the ends
        BudgetSupport.assertBudget("lib share without decisions (Exchange, Gov)", share, 32 * 1024);
    }

    static void testAssertBudgetFails() {
        BudgetSupport.assertBudget("at the gate", BudgetSupport.GATE, BudgetSupport.GATE);
        boolean failed = false;
        try {
            BudgetSupport.assertBudget("above the gate", BudgetSupport.GATE + 1, Integer.MAX_VALUE);
        } catch (AssertionError e) {
            failed = true;
        }
        Check.isTrue(failed, "above 1,638,400 B fails");
        failed = false;
        try {
            BudgetSupport.assertBudget("above its target", 400 * 1024 + 1, 400 * 1024);
        } catch (AssertionError e) {
            failed = true;
        }
        Check.isTrue(failed, "above the target fails");
        Check.isTrue(BudgetSupport.serializedSize(new long[1000]) > 8000, "serialized size");
    }
}
