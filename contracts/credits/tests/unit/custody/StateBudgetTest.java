/**
 * Custody's whole state at its bounds (plan Task 22, S16; spec §5.6.1, §5.11, target 250 KB): a copy of 64 members and
 * a full genesis, 511 withdrawal records of kind 1, the roots (1,023 bucket roots of an open fold, 256 fold roots, the
 * open bucket's 255 leaves), 16 pending decisions with 256 subjects, the decisions window and late ring, four channel
 * ends and two snapshots, the signer history (2,048 keys with 2,048 distinct node wallets) and the 256 false claims
 * (Task 23). Packed: a history entry is 24 B, a node wallet 32 B once, a false-claim record 82 B.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;

    static String members(int n) {
        return members(1, n, 0);
    }

    /** n members with signers first, first + 1, ...; node wallets Keys.wallet(2, nodeBase + i). */
    static String members(int first, int n, int nodeBase) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", first + i)).append(':')
                    .append(Keys.wallet(2, nodeBase + i)).append(':').append(String.format("0x%040x", first + i + 1000));
        }
        return b.toString();
    }

    static CsUsdcCustody worstCase() {
        CsUsdcCustody x = new CsUsdcCustody();
        x.core.now(T0);
        x.core.state = CsUsdcCustody.Core.ST_NORMAL;
        CsUsdcCustody.GenesisData g = new CsUsdcCustody.GenesisData();
        g.bridge = Keys.key(1, 0);
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 7);
        g.mint = Keys.key(1, 8);
        g.vault = String.format("0x%040x", 99);
        g.initialSetHash = Keys.key(1, 9);
        g.versions = new String[16];
        for (int i = 0; i < 16; i++) {
            g.versions[i] = String.format("%02d", i) + "v".repeat(78);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        x.core.copy = new CsUsdcCustody.Copy();
        x.core.copy.genesis(CsUsdcCustody.Members.parse(members(64)), T0);
        // 2 x BUCKET - 1 = 511 records in full, all of kind 1 (the longest), at the largest values
        CsUsdcCustody.Withdrawals w = x.withdrawals;
        for (int i = 0; i < CsUsdcCustody.Withdrawals.KEEP - 1; i++) {
            byte[] p = new byte[121];
            java.util.Arrays.fill(p, (byte) 0x7f);
            p[0] = 1;
            w.recent.add(p);
        }
        w.firstKept = Long.MAX_VALUE / 4;
        // the roots at their bounds: the open bucket's leaves, the bucket roots of an open fold, the fold roots
        CsUsdcCustody.Roots r = w.roots;
        r.next = Long.MAX_VALUE / 4;
        r.open = new byte[32 * (CsUsdcCustody.Withdrawals.BUCKET - 1)];
        r.roots = new byte[32 * (CsUsdcCustody.Withdrawals.ROOT_FOLD - 1)];
        r.folds = new byte[32 * CsUsdcCustody.Withdrawals.MAX_FOLDS];
        java.util.Arrays.fill(r.open, (byte) 0x7f);
        java.util.Arrays.fill(r.roots, (byte) 0x7f);
        java.util.Arrays.fill(r.folds, (byte) 0x7f);
        for (int i = 0; i < CsUsdcCustody.Decisions.MAX_PENDING; i++) {
            CsUsdcCustody.Decisions.Pending p = new CsUsdcCustody.Decisions.Pending();
            p.key = "k".repeat(CsUsdcCustody.Decisions.MAX_KEY);
            p.value = "v".repeat(CsUsdcCustody.Decisions.MAX_VALUE);
            p.kind = 1;
            p.proposalId = Long.MAX_VALUE - i;
            p.seq = Long.MAX_VALUE;
            p.executedAt = Long.MAX_VALUE;
            p.due = Long.MAX_VALUE;
            x.decisions.pending.add(p);
        }
        for (int i = 0; i < CsUsdcCustody.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.set("1:" + String.format("%080d", i), Long.MAX_VALUE);
        }
        x.decisionWin.below = Long.MAX_VALUE / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, Long.MAX_VALUE);
        // the history at its bound (every key with its own node wallet, every key marked) and the full false-claim ring
        for (int s = 0; s < 32; s++) {
            x.history.add(CsUsdcCustody.Members.parse(members(1 + 64 * s, 64, 64 * s)));
        }
        for (int i = 0; i < CsUsdcCustody.History.MAX; i++) {
            x.history.mark(i, i);
        }
        for (int i = 0; i < 2 * CsUsdcCustody.FalseClaims.KEPT; i++) {
            x.falseClaims.add(i, Long.MAX_VALUE - i, Keys.key(9, i), Keys.key(10, i), Long.MAX_VALUE);
        }
        x.creditsConfirmations = Long.MAX_VALUE;
        for (CsUsdcCustody.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        long[] v = new long[4];
        java.util.Arrays.fill(v, Long.MAX_VALUE);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testCustodyWorstCase() {
        CsUsdcCustody x = worstCase();
        // every structure has an explicit bound, asserted here
        Check.eq(511, x.withdrawals.recent.size());
        Check.eq(2 * CsUsdcCustody.Withdrawals.BUCKET - 1, x.withdrawals.recent.size());
        Check.eq(256, CsUsdcCustody.Withdrawals.BUCKET);                      // the deployed bucket
        Check.eq(1023, x.withdrawals.roots.roots.length / 32);
        Check.eq(256, x.withdrawals.roots.folds.length / 32);
        Check.eq(255, x.withdrawals.roots.open.length / 32);
        Check.eq(CsUsdcCustody.Decisions.MAX_PENDING, x.decisions.pending.size());
        Check.eq(CsUsdcCustody.Decisions.MAX_SUBJECTS, x.decisions.seqs.last.size());
        Check.eq(16, x.late.length);
        Check.eq(CsUsdcCustody.History.MAX, x.history.size());
        Check.eq(CsUsdcCustody.History.MAX, x.history.nodes.length / 32);     // 2,048 distinct node wallets, the most
        Check.eq(CsUsdcCustody.FalseClaims.KEPT * CsUsdcCustody.FalseClaims.REC, x.falseClaims.ring.length);
        Check.eq(512L, x.falseClaims.next);
        Check.eq(4, x.ends.length);
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("withdrawals (511 records) and roots (1,023 + 256 folds + 255 leaves)", x.withdrawals);
        BudgetSupport.part("signer history (2,048) and false claims (256)", new Object[] {x.history, x.falseClaims});
        BudgetSupport.part("decisions (16 pending, 256 subjects), window, late ring", new Object[] {x.decisions,
            x.decisionWin, x.late});
        BudgetSupport.part("channel ends (4) and snapshots", new Object[] {x.ends, x.snap});
        int size = BudgetSupport.serializedSize(x);
        // Task 23 ruling: the plan's 250 KB is a target, not a platform limit (the gate is 1,638,400 B). Packed, the worst
        // case is 313,652 B: the history 135,919 B (entries 49 KB, 2,048 distinct node wallets 64 KB, the rest overhead),
        // the records and roots 116 KB (synthetic: 1,023 bucket roots and 256 folds cannot coexist), the decisions 49 KB
        // (synthetic: Custody holds one key, so one decision can be pending). The asserted bound is 320,000 B.
        BudgetSupport.assertBudget("CsUsdcCustody", size, 320_000);
        Check.isTrue(size > 0);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcCustody.Cert.TYPES, new String[] {"Burn", "Decision"}, new String[] {"FalseClaim"});
    }
}
