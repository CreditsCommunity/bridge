/**
 * Registry's whole state at its bounds (plan Task 24, S16; spec §5.8, §5.11, target 600 KB): 64 records with 16 `Bind`s each
 * (190 B per key), the 2,048 keys of the bridge's life, the nonce floors with the last status of the compacted records,
 * 64 signer sets of 64 members with 256 older hashes and the member pool they share, the versions, the genesis, ten
 * channel ends with the four `flags` windows, and two snapshots. Tasks 25 and 26 extend it (conditions, outcomes, flags,
 * pending decisions).
 *
 * Keys: the 2,048 of the history are the keys that entered a signer set (applications consume none); the floors rows
 * are capped at 1,024 (the oldest dropped).
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final long MAX = Long.MAX_VALUE;

    static byte[] evm(long n) {
        return CsUsdcRegistry.Enc.evm20(String.format("0x%040x", n));
    }

    static byte[] fill(int n, int b) {
        byte[] x = new byte[n];
        java.util.Arrays.fill(x, (byte) b);
        return x;
    }

    /** 64 records, 16 keys each, the longest texts and the largest values. */
    static void records(CsUsdcRegistry.Registry g) {
        for (int i = 0; i < 64; i++) {
            CsUsdcRegistry.Relayer r = new CsUsdcRegistry.Relayer();
            r.id = MAX - i;
            r.node = Keys.key(2, i);
            r.wallet = evm(100_000 + i);
            r.cs = Keys.key(3, i);
            r.binds = fill(16 * CsUsdcRegistry.Relayer.BL, 0x7f);
            for (int k = 0; k < 16; k++) {
                System.arraycopy(evm(1 + 16L * i + k), 0, r.binds, k * CsUsdcRegistry.Relayer.BL, 20);
            }
            r.nonce = MAX;
            r.url = "https://" + "u".repeat(CsUsdcRegistry.Registry.MAX_URL - 8);
            r.api = "a".repeat(CsUsdcRegistry.Registry.MAX_API);
            r.version = "v".repeat(CsUsdcRegistry.Versions.MAX_LEN);
            r.status = CsUsdcRegistry.Registry.INACTIVE;
            r.seq = MAX;
            r.appliedAt = MAX;
            r.exitAt = MAX;
            r.rejectedAt = MAX;
            r.voteStart = MAX;
            r.voteEnd = MAX;
            r.inactiveSince = MAX;
            r.divergentSince = MAX;
            r.exitNonce = MAX;
            r.slashId = MAX;
            r.reasons = 31;
            java.util.Arrays.fill(r.fseq, MAX);
            r.inSet = true;
            r.listed = true;
            r.passedAt = MAX;
            r.outStart = MAX;
            r.retNonce = MAX;
            r.retSig = fill(65, 0x7f);
            g.relayers.put(r.id, r);
        }
    }

    /** n sorted keys of 20 bytes, from first on. */
    static byte[] keys(long first, int n) {
        byte[] h = new byte[20 * n];
        for (int i = 0; i < n; i++) {
            System.arraycopy(evm(first + i), 0, h, 20 * i, 20);
        }
        return h;
    }

    static byte[] rows(int n) {
        byte[] f = new byte[CsUsdcRegistry.Registry.FR * n];
        for (int i = 0; i < n; i++) {
            byte[] row = fill(CsUsdcRegistry.Registry.FR, 0x7f);
            System.arraycopy(Keys.key(4, i), 0, row, 0, 32);
            System.arraycopy(row, 0, f, i * CsUsdcRegistry.Registry.FR, row.length);
        }
        return f;
    }

    /** 320 sets (64 in full, 256 hashes) of 64 members, each set 16 members newer than the last: 1,072 pool slots in use. */
    static void sets(CsUsdcRegistry.Sets s) {
        for (int i = 0; i < 320; i++) {
            StringBuilder b = new StringBuilder();
            for (int j = 0; j < 64; j++) {
                int id = 16 * i + j;
                b.append(j == 0 ? "" : ",").append(String.format("0x%040x", 1_000_000 + id)).append(':')
                        .append(Keys.wallet(5, id)).append(':').append(String.format("0x%040x", 3_000_000 + id));
            }
            s.add(CsUsdcRegistry.Members.parse(b.toString()), i != 0, MAX - i);
        }
    }

    static CsUsdcRegistry worstCase(int rows) {
        CsUsdcRegistry x = new CsUsdcRegistry();
        x.core.now(T0);
        x.core.state = CsUsdcRegistry.Core.ST_NORMAL;
        CsUsdcRegistry.GenesisData g = new CsUsdcRegistry.GenesisData();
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
            x.versions.m.put(g.versions[i], MAX);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        records(x.registry);
        x.registry.nextId = MAX;
        x.registry.statusSeq = MAX;
        x.registry.history = keys(1, CsUsdcRegistry.Registry.MAX_HISTORY);
        x.registry.floors = rows(rows);
        sets(x.registry.sets);
        for (CsUsdcRegistry.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        for (CsUsdcRegistry.SeqWin w : x.flagWins) {
            w.below = MAX / 2;
            java.util.Arrays.fill(w.mask, -1L);
        }
        long[] v = new long[2];
        java.util.Arrays.fill(v, MAX);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        x.blocked = true;
        // Bootstrap votes: 2 days x 16 signers x 8 subjects; ConditionsDay: 2 days x 64 ids; the day window
        for (long d = 0; d < 2; d++) {
            java.util.TreeMap<Long, java.util.TreeMap<Long, String>> day = new java.util.TreeMap<>();
            for (long sg = 0; sg < CsUsdcRegistry.Boot.MAX_SIGNERS; sg++) {
                java.util.TreeMap<Long, String> row = new java.util.TreeMap<>();
                for (long sub = 0; sub < 8; sub++) {
                    row.put(MAX - sub, "1u01");
                }
                day.put(MAX - sg, row);
            }
            x.boot.votes.put(MAX - d, day);
            long[] ids = new long[CsUsdcRegistry.Boot.MAX_ENTRIES];
            for (int i = 0; i < ids.length; i++) {
                ids[i] = MAX - i;
            }
            x.boot.days.put(MAX - d, ids);
        }
        x.dayWin.below = MAX / 2;
        for (int d = 0; d < CsUsdcRegistry.MAX_SUBJECTS; d++) {
            x.decSeqs.put("3:" + "v".repeat(77) + String.format("%03d", d), new long[] {MAX - d, MAX - d});
        }
        x.decisionWin.below = MAX / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        x.slashWin.below = MAX / 2;
        java.util.Arrays.fill(x.slashWin.mask, -1L);
        for (int f = 0; f < x.flagWins.length; f++) {
            x.flagWins[f].below = MAX / 2;
            java.util.Arrays.fill(x.flagWins[f].mask, -1L);
        }
        java.util.Arrays.fill(x.dayWin.mask, -1L);
        return x;
    }

    static void testRegistryWorstCase() {
        CsUsdcRegistry x = worstCase(1024);
        // every structure has an explicit bound, asserted here
        Check.eq(64, CsUsdcRegistry.Registry.MAX);
        Check.eq(64, x.registry.relayers.size());
        Check.eq(16, CsUsdcRegistry.Registry.MAX_KEYS);
        for (CsUsdcRegistry.Relayer r : x.registry.relayers.values()) {
            Check.eq(CsUsdcRegistry.Registry.MAX_KEYS, r.keys());
        }
        Check.eq(2048, CsUsdcRegistry.Registry.MAX_HISTORY);
        Check.eq(2048, x.registry.signerCount());
        Check.eq(1024, CsUsdcRegistry.Registry.MAX_FLOORS);
        Check.eq(1024, x.registry.floors.length / CsUsdcRegistry.Registry.FR);
        Check.eq(64, CsUsdcRegistry.Sets.KEEP);
        Check.eq(64, x.registry.sets.recs.size());
        Check.eq(256, x.registry.sets.older.length / 32);
        Check.eq(1072, liveSlots(x.registry.sets));
        Check.eq(16, x.versions.m.size());
        Check.eq(11, x.ends.length);
        Check.eq(5, x.flagWins.length);
        Check.eq(256, x.decSeqs.size());
        Check.eq(5, x.registry.relayers.values().iterator().next().fseq.length);
        BudgetSupport.part("records (64 x 16 Binds)", x.registry.relayers);
        BudgetSupport.part("keys (2,048) and floors (1,024 rows)", new Object[] {x.registry.history, x.registry.floors});
        BudgetSupport.part("sets (64 + 256 hashes) and the member pool", x.registry.sets);
        BudgetSupport.part("core (genesis), versions", new Object[] {x.core, x.versions});
        BudgetSupport.part("channel ends (11), windows, decision subjects (256) and snapshots", new Object[] {x.ends, x.flagWins, x.dayWin, x.snap, x.decisionWin, x.slashWin, x.decSeqs});
        BudgetSupport.part("bootstrap votes and ConditionsDay lists", x.boot);
        Check.eq(2, x.boot.votes.size());
        Check.eq(2, x.boot.days.size());
        Check.eq(16, CsUsdcRegistry.Boot.MAX_SIGNERS);
        Check.eq(64, CsUsdcRegistry.Boot.MAX_ENTRIES);
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcRegistry", size, 600_000);
    }

    static int liveSlots(CsUsdcRegistry.Sets s) {
        int live = 0;
        for (int r : s.refs) {
            live += r > 0 ? 1 : 0;
        }
        return live;
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry); Task 26 added the rest of the received ones. */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcRegistry.Cert.TYPES, new String[] {"BootstrapConditions", "ConditionsDay", "VoteOutcome", "RelayerFlag", "Slashed", "Decision"}, new String[] {"RelayerStatus"});
    }
}
