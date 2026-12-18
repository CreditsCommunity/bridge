/**
 * Attest's whole state at its bounds (plan Task 27, S16; spec §5.9.1, §5.11, target 300 KB): a copy of 64 members and a
 * full genesis with 16 versions, the mirror of 64 records, the participation tallies of 30 days of 2 chunks with 4 hashes
 * each (8 chunk bodies of 64 wallets waiting), the conditions tallies of 2 days with every cell set, the runs and
 * divergences of 64 slots, the report window of 1,024 wallets, six channel ends, the status window and two snapshots.
 * Task 28: 128 flag entries, 16 pending decisions over 256 decision subjects, the proposal-id window, 4 ConditionsDay texts
 * of 64 ids, 2 open epochs and 4 closed ones of 64 wallets, the 256 tombstones of the mirror.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final long MAX = Long.MAX_VALUE;

    static String members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return b.toString();
    }

    static byte[] hash(int i) {
        return CsUsdcAttest.Enc.hash(new byte[] {(byte) i, (byte) (i >> 8), 1});
    }

    static CsUsdcAttest worstCase() {
        CsUsdcAttest x = new CsUsdcAttest();
        x.core.now(T0);
        x.core.state = CsUsdcAttest.Core.ST_NORMAL;
        CsUsdcAttest.GenesisData g = new CsUsdcAttest.GenesisData();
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
            x.params.versions.put(g.versions[i], MAX);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        x.core.copy = new CsUsdcAttest.Copy();
        x.core.copy.genesis(CsUsdcAttest.Members.parse(members(64)), T0);
        for (int i = 0; i < CsUsdcAttest.Mirror.MAX; i++) {
            CsUsdcAttest.Mirror.Rec r = new CsUsdcAttest.Mirror.Rec();
            r.id = MAX - i;
            r.node = Keys.key(2, i);
            r.status = 2;
            r.seq = MAX - i;
            r.at = MAX;
            x.mirror.recs[i] = r;
        }
        x.mirror.floor = MAX;
        for (int i = 0; i < CsUsdcAttest.Mirror.TOMBS; i++) {
            x.mirror.tombs.put(CsUsdcAttest.Enc.of(Keys.key(6, i)), MAX - i);
        }
        // participation: 30 days x 2 chunks x 4 hashes, every slot in a hash, 8 bodies of 64 wallets waiting
        CsUsdcAttest.Tallies t = x.attest.tallies;
        int bodies = 0;
        for (int d = 0; d < 30; d++) {
            for (int c = 0; c < 2; c++) {
                CsUsdcAttest.ExactTally e = new CsUsdcAttest.ExactTally(MAX - d);
                for (int h = 0; h < CsUsdcAttest.Tallies.MAX_HASHES; h++) {
                    e.append(CsUsdcAttest.ExactTally.words(hash(d * 8 + c * 4 + h)));
                    e.masks[h] = -1L;
                    boolean body = bodies < CsUsdcAttest.Attest.MAX_BODIES && h == 0;
                    e.states[h] = body ? CsUsdcAttest.ExactTally.ACCEPTED : CsUsdcAttest.ExactTally.DONE;
                    e.info[h] = new byte[33 + (body ? 64 * 32 : 0)];
                    bodies += body ? 1 : 0;
                }
                e.evicted = -1L;
                t.exact.put(CsUsdcAttest.Tallies.key("participation", MAX - d, c), e);
            }
        }
        // conditions: 2 days with every cell of 64 subjects x 4 elements set
        for (int d = 0; d < CsUsdcAttest.Attest.PERIODS; d++) {
            CsUsdcAttest.ElemTally e = new CsUsdcAttest.ElemTally(MAX - d, CsUsdcAttest.Mirror.MAX, CsUsdcAttest.Attest.ELEMS);
            e.submitted = -1L;
            java.util.Arrays.fill(e.cells, -1L);
            java.util.Arrays.fill(e.decided, (byte) 2);
            t.elems.put(CsUsdcAttest.Tallies.elemKey("conditions", MAX - d), e);
        }
        for (int i = 0; i < CsUsdcAttest.Mirror.MAX; i++) {
            x.attest.okSince[i] = MAX;
            x.attest.failSince[i] = MAX;
            x.attest.acceptedDay[i] = MAX;
            x.attest.failDays[i] = Integer.MAX_VALUE;
            x.attest.diverge[i] = Integer.MAX_VALUE;
        }
        byte[] keys = new byte[CsUsdcAttest.Trust.MAX * 32];
        for (int i = 0; i < CsUsdcAttest.Trust.MAX; i++) {
            System.arraycopy(Keys.key(5, i), 0, keys, 32 * i, 32);
        }
        for (int d = 0; d < 16; d++) {
            x.trust.acceptReport(MAX / CsUsdcAttest.Attest.DAY_MS - 1 - d, java.util.Arrays.copyOfRange(keys, 64 * 32 * d, 64 * 32 * (d + 1)),
                    MAX / CsUsdcAttest.Attest.DAY_MS);
        }
        for (CsUsdcAttest.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        for (int i = 0; i < CsUsdcAttest.Flags.MAX; i++) {
            x.flags.entries.put(CsUsdcAttest.Enc.of(Keys.key(7, i)) + ":2", new long[] {MAX - i, 1L, MAX});
        }
        x.flags.seq = MAX;
        for (int i = 0; i < CsUsdcAttest.Decisions.MAX_PENDING; i++) {
            CsUsdcAttest.Decisions.Pending p = new CsUsdcAttest.Decisions.Pending();
            p.kind = 1;
            p.risk = CsUsdcAttest.Decisions.RISK_RAISE;
            p.key = "minDonors".repeat(8) + i;
            p.value = "1".repeat(CsUsdcAttest.Decisions.MAX_KEY);
            p.proposalId = MAX - i;
            p.seq = MAX - i;
            p.executedAt = MAX;
            p.due = MAX;
            x.decisions.pending.add(p);
        }
        for (int i = 0; i < CsUsdcAttest.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.last.put((i % 4 + 1) + ":" + "k".repeat(CsUsdcAttest.Decisions.MAX_KEY - 8) + i, MAX - i);
        }
        for (int i = 0; i < 32; i++) {
            x.params.pids.put((i % 2 + 2) + ":" + "v".repeat(77) + i, MAX - i);
        }
        x.params.verFloor = MAX;
        x.decisionWin.below = MAX / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, MAX);
        StringBuilder ids = new StringBuilder();
        for (int i = 0; i < CsUsdcAttest.Mirror.MAX; i++) {
            ids.append(i == 0 ? "" : ",").append(Long.MAX_VALUE - i);
        }
        for (int d = 0; d < CsUsdcAttest.Outputs.KEPT; d++) {
            x.out.days.put((long) d, (MAX - d) + "|0x" + "ab".repeat(32) + "|" + ids);
            StringBuilder pay = new StringBuilder();
            for (int i = 0; i < CsUsdcAttest.Mirror.MAX; i++) {
                pay.append(i == 0 ? "" : ",").append(CsUsdcAttest.Enc.encode(Keys.key(8, i))).append(":9999999:9999999");
            }
            x.out.closed.put((long) d, d + "|5|0x" + "cd".repeat(32) + "|" + pay);
        }
        for (int e = 0; e < CsUsdcAttest.Outputs.MAX_OPEN; e++) {
            java.util.TreeMap<String, long[]> part = new java.util.TreeMap<>();
            for (int i = 0; i < CsUsdcAttest.Outputs.MAX_WALLETS; i++) {
                part.put(CsUsdcAttest.Enc.encode(Keys.key(8, i + 100 * e)), new long[] {MAX, MAX, MAX});
            }
            x.out.open.put((long) e, part);
        }
        x.out.lastDay = MAX;
        x.out.lastExpect = MAX;
        x.statusWin.below = MAX / 2;
        java.util.Arrays.fill(x.statusWin.mask, -1L);
        long[] v = {MAX};
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testAttestWorstCase() {
        CsUsdcAttest x = worstCase();
        // every structure has an explicit bound, asserted here
        Check.eq(64, CsUsdcAttest.Mirror.MAX);
        Check.eq(64, x.mirror.recs.length);
        Check.eq(4, CsUsdcAttest.Tallies.MAX_HASHES);
        Check.eq(2, CsUsdcAttest.Attest.PERIODS);
        Check.eq(30, CsUsdcAttest.Trust.WINDOW);
        Check.eq(1024, CsUsdcAttest.Trust.MAX);
        Check.eq(8, CsUsdcAttest.Attest.MAX_BODIES);
        Check.eq(8, x.attest.waiting());
        Check.eq(128, x.flags.entries.size());
        Check.eq(16, x.decisions.pending.size());
        Check.eq(256, x.decisions.seqs.last.size());
        Check.eq(4, x.out.days.size());
        Check.eq(4, x.out.closed.size());
        Check.eq(2, x.out.open.size());
        Check.eq(64, x.out.open.get(0L).size());
        Check.eq(256, x.mirror.tombs.size());
        Check.eq(60, x.attest.tallies.exact.size());
        Check.eq(2, x.attest.tallies.elems.size());
        Check.eq(1024, x.trust.recentTrusted.length / CsUsdcAttest.Trust.TR);
        Check.eq(16, x.params.versions.size());
        Check.eq(6, x.ends.length);
        BudgetSupport.part("mirror (64 records)", x.mirror);
        BudgetSupport.part("participation tallies (30 days x 2 chunks x 4 hashes, 8 bodies)", x.attest.tallies.exact);
        BudgetSupport.part("conditions tallies (2 days x 64 subjects x 4 elements) and runs", new Object[] {x.attest.tallies.elems, x.attest});
        BudgetSupport.part("report window (1,024 wallets)", x.trust);
        BudgetSupport.part("flags (128), decisions (16 pending, 256 subjects)", new Object[] {x.flags, x.decisions, x.params, x.decisionWin});
        BudgetSupport.part("outputs (4 days, 2 open and 4 closed epochs)", x.out);
        BudgetSupport.part("core (genesis, copy of 64), versions", new Object[] {x.core, x.params.versions});
        BudgetSupport.part("channel ends (6), status window and snapshots", new Object[] {x.ends, x.statusWin, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcAttest", size, 300_000);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry); Task 28 added Decision (received) and ConditionsDay, RelayerFlag, Participation (emitted). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcAttest.Cert.TYPES, new String[] {"RelayerStatus", "Decision"},
                new String[] {"ConditionsDay", "RelayerFlag", "Participation"});
    }
}
