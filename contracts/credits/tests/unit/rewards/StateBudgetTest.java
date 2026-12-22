/**
 * Rewards' whole state at its bounds (plan Task 31a, S16; spec §5.9.2, §5.11, target 400 KB): a copy of 64 members and a full
 * genesis with 16 versions, the mirror of 64 records with 256 tombstones, the 128 flags, the accounting of one epoch (64
 * wallets' participation, 64 lists of 16 payees), the plan of 1,024 payout wallets (the most the 10^6 ppb floor lets exist, with ownerShare 0: 64 members x (15 payee parts of at least 10^6 ppb and a csReturn)); with ownerShare 0.2 it is 864 (64
 * csReturns plus 800 payee parts of 10^6 in a pot of 0.8 x 10^9), 4 closed epochs, the tenure of 64 members, a close in
 * progress, the decisions (16 pending over 256 subjects, the proposal-id window), the eight channel ends, the status window
 * and two snapshots.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final long MAX = Long.MAX_VALUE;

    static CsUsdcRewards worstCase() {
        CsUsdcRewards x = new CsUsdcRewards();
        x.core.now(T0);
        x.core.state = CsUsdcRewards.Core.ST_NORMAL;
        CsUsdcRewards.GenesisData g = new CsUsdcRewards.GenesisData();
        g.bridge = Keys.key(1, 0);
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 7);
        g.mint = Keys.key(1, 8);
        g.rewards = Keys.key(1, 11);
        g.vault = String.format("0x%040x", 99);
        g.initialSetHash = Keys.key(1, 9);
        g.versions = new String[16];
        for (int i = 0; i < 16; i++) {
            g.versions[i] = String.format("%02d", i) + "v".repeat(78);
            x.params.versions.put(g.versions[i], MAX);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        x.core.copy = new CsUsdcRewards.Copy();
        x.core.copy.genesis(AccountingTest.members(64), T0);
        for (int i = 0; i < CsUsdcRewards.Mirror.MAX; i++) {
            CsUsdcRewards.Mirror.Rec r = new CsUsdcRewards.Mirror.Rec();
            r.id = MAX - i;
            r.node = Keys.key(2, i);
            r.status = 0;
            r.seq = MAX - i;
            r.at = MAX;
            r.csReturn = Keys.key(3, i);
            r.voteStart = MAX - i;
            r.voteEnd = MAX;
            x.mirror.recs[i] = r;
        }
        x.mirror.floor = MAX;
        for (int i = 0; i < CsUsdcRewards.Mirror.TOMBS; i++) {
            x.mirror.tombs.put(CsUsdcRewards.Enc.of(Keys.key(6, i)), MAX - i);
        }
        for (int i = 0; i < CsUsdcRewards.Flags.MAX; i++) {
            Check.isTrue(x.flags.set(Keys.key(9, i), 1, true, MAX - i));
        }
        CsUsdcRewards.Accounting.Ep ep = x.acct.ep(MAX - 1);
        ep.sources = 7;
        for (int i = 0; i < 64; i++) {
            ep.part.put(CsUsdcRewards.Enc.encode(Keys.key(2, i)), new long[] {3 * CsUsdcRewards.Accounting.MAX_N, 3 * CsUsdcRewards.Accounting.MAX_N});
            byte[] pk = new byte[CsUsdcRewards.Accounting.MAX_PAYEES * CsUsdcRewards.Accounting.REC];
            java.util.Arrays.fill(pk, (byte) -1);
            ep.payees.put(CsUsdcRewards.Enc.encode(Keys.key(2, i)), pk);
            x.acct.joined.put(CsUsdcRewards.Enc.encode(Keys.key(2, i)), MAX);
            x.acct.prevD[i] = MAX;
            x.acct.prevE[i] = MAX;
            x.acct.curD[i] = MAX;
            x.acct.curE[i] = MAX;
        }
        for (int i = 0; i < CsUsdcRewards.Accounting.KEPT; i++) {
            x.acct.closed.add(MAX - i);
        }
        x.acct.plan = new byte[1024 * CsUsdcRewards.Accounting.REC];
        java.util.Arrays.fill(x.acct.plan, (byte) -1);
        x.acct.nodes = new byte[64][];
        for (int i = 0; i < 64; i++) {
            x.acct.nodes[i] = Keys.key(2, i);
        }
        x.acct.closing = MAX - 1;
        x.acct.planEpoch = MAX - 1;
        x.acct.prevEpoch = MAX - 1;
        x.acct.elig = -1L;
        x.acct.wantLow = -1L;
        x.acct.emitted = 14;
        for (int i = 0; i < CsUsdcRewards.Decisions.MAX_PENDING; i++) {
            CsUsdcRewards.Decisions.Pending p = new CsUsdcRewards.Decisions.Pending();
            p.kind = 1;
            p.risk = CsUsdcRewards.Decisions.RISK_RAISE;
            p.key = "ownerShare";
            p.value = "1".repeat(CsUsdcRewards.Decisions.MAX_KEY);
            p.proposalId = MAX - i;
            p.seq = MAX - i;
            p.executedAt = MAX;
            p.due = MAX;
            x.decisions.pending.add(p);
        }
        for (int i = 0; i < CsUsdcRewards.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.last.put((i % 4 + 1) + ":" + "k".repeat(CsUsdcRewards.Decisions.MAX_KEY - 8) + i, MAX - i);
        }
        x.decisionWin.below = MAX / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, MAX);
        for (CsUsdcRewards.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        x.statusWin.below = MAX / 2;
        java.util.Arrays.fill(x.statusWin.mask, -1L);
        long[] v = {MAX};
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testRewardsWorstCase() {
        CsUsdcRewards x = worstCase();
        // every structure has an explicit bound, asserted here
        Check.eq(64, CsUsdcRewards.Mirror.MAX);
        Check.eq(64, x.mirror.recs.length);
        Check.eq(256, x.mirror.tombs.size());
        Check.eq(16, x.params.versions.size());
        Check.eq(8, x.ends.length);
        Check.eq(128, CsUsdcRewards.Flags.MAX);
        Check.eq(128, x.flags.entries.size());
        Check.eq(1, x.acct.eps.size());                                  // the last ended epoch (a close in progress keeps its own)
        Check.eq(64, x.acct.ep(MAX - 1).part.size());
        Check.eq(64, x.acct.ep(MAX - 1).payees.size());
        Check.eq(4, CsUsdcRewards.Accounting.KEPT);
        Check.eq(4, x.acct.closed.size());
        Check.eq(64, x.acct.joined.size());
        Check.eq(1024, x.acct.planEntries());
        Check.eq(16, x.decisions.pending.size());
        Check.eq(256, x.decisions.seqs.last.size());
        BudgetSupport.part("mirror (64 records, 256 tombstones)", x.mirror);
        BudgetSupport.part("core (genesis, copy of 64), versions", new Object[] {x.core, x.params});
        BudgetSupport.part("flags (128)", x.flags);
        BudgetSupport.part("accounting (one epoch's participation and 64 x 16 payees, plan of 1,024, tenure)", x.acct);
        BudgetSupport.part("decisions (16 pending, 256 subjects) and their window", new Object[] {x.decisions, x.decisionWin, x.late});
        BudgetSupport.part("channel ends (8), status window and snapshots", new Object[] {x.ends, x.statusWin, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcRewards", size, 400_000);
    }

    /** The contract's Cert.TYPES carries what it receives and emits. */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcRewards.Cert.TYPES, new String[] {"RelayerStatus", "Participation", "Payees", "Decision"},
                new String[] {"RelayerFlag", "Payout"});
    }
}
