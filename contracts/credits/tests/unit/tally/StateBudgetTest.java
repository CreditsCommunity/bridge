/**
 * Tally's whole state at its bounds (plan Task 29, S16; spec §5.9.2, §5.11, target 400 KB): a copy of 64 members and a
 * full genesis with 16 versions, the mirror of 64 records with 256 tombstones, 1,024 voters, the voters attestation of
 * two days (every cell set, 16 chunks of submitters each), 64 open applications with every voter bit, 64 relayer votes
 * each, 64 outcomes in the history, the eight channel ends, the status window and two snapshots. Task 30 adds the digests (2 periods x 64 hashes, the marks of 64 slots) and the 128 flags; Task 31 extends it.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final long MAX = Long.MAX_VALUE;

    static CsUsdcTally worstCase() {
        CsUsdcTally x = new CsUsdcTally();
        x.core.now(T0);
        x.core.state = CsUsdcTally.Core.ST_NORMAL;
        CsUsdcTally.GenesisData g = new CsUsdcTally.GenesisData();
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
            x.verdicts.versions.put(g.versions[i], MAX);
        }
        g.hash = Keys.key(1, 10);
        for (int i = 0; i < 2 * CsUsdcTally.TallyGate.MAX_VERSIONS + 2; i++) {          // every decision subject: 16 x (admit, retire) and the block
            x.verdicts.seqs.put((i % 3 + 2) + ":" + "k".repeat(CsUsdcTally.TallyGate.MAX_KEY - 8) + i, MAX - i);
        }
        x.verdicts.blocked = true;
        x.decisionWin.below = MAX / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, MAX);
        for (int k = 0; k < 2; k++) {                                                    // the digests' participation: 2 open epochs, 4 closed
            x.digests.ep[k] = MAX - k;
            java.util.Arrays.fill(x.digests.done[k], MAX);
            java.util.Arrays.fill(x.digests.exp[k], MAX);
        }
        for (int e = 0; e < CsUsdcTally.Digests.P_KEPT; e++) {
            x.digests.closed.put((long) MAX - e, (MAX - e) + "|6|" + Keys.key(8, e) + "|" + ("n".repeat(44) + ":" + MAX + ":" + MAX + ",").repeat(64));
        }
        x.core.genesis = g;
        x.core.copy = new CsUsdcTally.Copy();
        x.core.copy.genesis(VotersTest.members(64), T0);
        for (int i = 0; i < CsUsdcTally.Mirror.MAX; i++) {
            CsUsdcTally.Mirror.Rec r = new CsUsdcTally.Mirror.Rec();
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
        for (int i = 0; i < CsUsdcTally.Mirror.TOMBS; i++) {
            x.mirror.tombs.put(CsUsdcTally.Enc.of(Keys.key(6, i)), MAX - i);
        }
        // 1,024 voters, every record full
        x.voters.recs = new byte[CsUsdcTally.Voters.MAX * CsUsdcTally.Voters.VR];
        for (int i = 0; i < CsUsdcTally.Voters.MAX; i++) {
            int o = i * CsUsdcTally.Voters.VR;
            System.arraycopy(Keys.key(0x77, i), 0, x.voters.recs, o, 32);
            CsUsdcTally.Recs.putLong(x.voters.recs, o + 32, MAX);
            x.voters.recs[o + 40] = CsUsdcTally.Voters.TRUE;
            CsUsdcTally.Recs.putInt(x.voters.recs, o + 41, Integer.MAX_VALUE);
            CsUsdcTally.Recs.putInt(x.voters.recs, o + 45, Integer.MAX_VALUE);
        }
        // the voters attestation: two days, every cell set by all 64 submitters, every chunk submitted by all
        for (int d = 0; d < 2; d++) {
            CsUsdcTally.ElemTally e = new CsUsdcTally.ElemTally(MAX - d, CsUsdcTally.Voters.MAX, 1);
            e.submitted = -1L;
            java.util.Arrays.fill(e.cells, -1L);
            java.util.Arrays.fill(e.decided, (byte) 2);
            x.voters.tallies.elems.put(CsUsdcTally.Tallies.elemKey("voters", MAX - d), e);
            long[] cm = new long[CsUsdcTally.Voters.CHUNKS];
            java.util.Arrays.fill(cm, -1L);
            x.voters.chunkMasks.put(MAX - d, cm);
        }
        // 64 open applications (the mirror holds 64 records): every voter bit, 64 relayer votes each
        for (int s = 0; s < CsUsdcTally.Mirror.MAX; s++) {
            CsUsdcTally.Votes.App a = new CsUsdcTally.Votes.App();
            a.id = MAX - s;
            a.voteStart = MAX - s;
            a.voted = new byte[CsUsdcTally.Voters.MAX / 8];
            java.util.Arrays.fill(a.voted, (byte) -1);
            a.rv = new byte[CsUsdcTally.Votes.MAX_RELAYER_VOTES * 33];
            java.util.Arrays.fill(a.rv, (byte) -1);
            a.yesVoters = Integer.MAX_VALUE;
            a.no = Integer.MAX_VALUE;
            a.passedAt = MAX;
            x.votes.apps[s] = a;
        }
        for (int i = 0; i < CsUsdcTally.Votes.KEPT; i++) {
            x.votes.hist.add((MAX - i) + "|" + (MAX - i) + "|1|" + (MAX - i));
        }
        // digests: two periods, 64 different hashes each (one per slot); every slot marked, a full history; 128 flags
        for (int d = 0; d < CsUsdcTally.Digests.KEPT; d++) {
            long[] e = new long[CsUsdcTally.Digests.D_HASHES + 64 * CsUsdcTally.Digests.D_LEN];
            e[CsUsdcTally.Digests.D_PERIOD] = MAX - d;
            e[CsUsdcTally.Digests.D_ACCEPTED] = 1;
            e[CsUsdcTally.Digests.D_MARKED] = -1L;
            for (int h = 0; h < 64; h++) {
                int o = CsUsdcTally.Digests.D_HASHES + CsUsdcTally.Digests.D_LEN * h;
                java.util.Arrays.fill(e, o, o + 4, MAX - h);
                e[o + 4] = 1L << h;
            }
            x.digests.tallies.put(MAX - d, e);
        }
        java.util.Arrays.fill(x.digests.top, MAX);
        java.util.Arrays.fill(x.digests.hist, -1);
        for (int i = 0; i < CsUsdcTally.Flags.MAX; i++) {
            Check.isTrue(x.flags.set(Keys.key(9, i), i % 2 == 0 ? 4 : 1, true, MAX - i));
        }
        for (CsUsdcTally.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        x.statusWin.below = MAX / 2;
        java.util.Arrays.fill(x.statusWin.mask, -1L);
        long[] v = {MAX};
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testTallyWorstCase() {
        CsUsdcTally x = worstCase();
        // every structure has an explicit bound, asserted here
        Check.eq(64, CsUsdcTally.Mirror.MAX);
        Check.eq(64, x.mirror.recs.length);
        Check.eq(256, x.mirror.tombs.size());
        Check.eq(1024, CsUsdcTally.Voters.MAX);
        Check.eq(1024, x.voters.slots());
        Check.eq(16, CsUsdcTally.Voters.CHUNKS);
        Check.eq(2, x.voters.tallies.elems.size());
        Check.eq(2, x.voters.chunkMasks.size());
        Check.eq(64, x.votes.apps.length);
        Check.eq(64, CsUsdcTally.Votes.KEPT);
        Check.eq(64, CsUsdcTally.Votes.MAX_RELAYER_VOTES);
        Check.eq(64, x.votes.hist.size());
        Check.eq(16, x.verdicts.versions.size());
        Check.eq(34, x.verdicts.seqs.size());
        Check.eq(CsUsdcTally.Digests.P_KEPT, x.digests.closed.size());
        Check.eq(6, x.ends.length);
        Check.eq(2, CsUsdcTally.Digests.KEPT);
        Check.eq(2, x.digests.tallies.size());
        Check.eq(64, x.digests.top.length);
        Check.eq(64, x.digests.hist.length);
        Check.eq(128, CsUsdcTally.Flags.MAX);
        Check.eq(128, x.flags.entries.size());
        BudgetSupport.part("mirror (64 records, 256 tombstones)", x.mirror);
        BudgetSupport.part("voters (1,024 records)", x.voters.recs);
        BudgetSupport.part("voters attestation (2 days x 1,024 cells, chunk masks)", new Object[] {x.voters.tallies, x.voters.chunkMasks});
        BudgetSupport.part("applications (64 x 1,024 voter bits, 64 relayer votes) and the outcome history", x.votes);
        BudgetSupport.part("core (genesis, copy of 64), versions", new Object[] {x.core, x.verdicts, x.decisionWin, x.late});
        BudgetSupport.part("digests (2 periods x 64 hashes, marks, participation counts and 4 closed epochs) and flags (128)", new Object[] {x.digests, x.flags});
        BudgetSupport.part("channel ends (6), status window and snapshots", new Object[] {x.ends, x.statusWin, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcTally", size, 400_000);
    }

    /** The contract's Cert.TYPES carries what it receives and emits: Tally receives RelayerStatus and Decision and emits VoteOutcome, RelayerFlag and Participation. */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcTally.Cert.TYPES, new String[] {"RelayerStatus", "Decision"}, new String[] {"VoteOutcome", "RelayerFlag", "Participation"});
    }
}
