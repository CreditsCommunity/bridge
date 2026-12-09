import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;
import java.math.BigDecimal;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * The whole contract state at the worst case of every structure built so far, serialized (§5.11:
 * state < 1 MB; budget 800 KB = 1 MB − 20 %). Unbounded per-holder maps are filled with the
 * assumptions printed by the test (HOLDERS etc.); the per-holder cost is printed so the bound can
 * be read for other holder counts.
 *
 * Not a *Test class, so unit.sh does not run it by default: run it with `unit.sh StateBudget`. It
 * fails today (Task 8 measured ≈ 2.27 MB against 800 KB); the bounds are the owner's decision
 * (Task 8 report, options), so it stays out of the default run until they are settled.
 */
final class StateBudget {

    static final long T0 = 1_700_000_000_000L;
    static final int BUDGET = 800 * 1024;

    // assumptions for the maps that have no bound in code (one entry per holder, §5.1)
    static final int HOLDERS = 2_000;               // csUSDC balances
    static final int ALLOWANCE_OWNERS = 100;        // owners with MAX_ALLOWANCES spenders each
    static final int CLAIMABLE = 2_000;             // wallets with CS claimable
    static final int RETURN_ADDRESSES = 500;        // wallets with a return address
    static final int ROOT_BUCKETS = 2_048;          // ≈ 2.1 M withdrawals: ~11 years at 500 a day

    static String wallet(int tag, int i) {
        byte[] k = new byte[32];
        for (int j = 0; j < 32; j++) {
            k[j] = (byte) (0x5a ^ (j * 31) ^ tag);
        }
        k[0] = (byte) tag;
        k[1] = (byte) (i >> 16);
        k[2] = (byte) (i >> 8);
        k[3] = (byte) i;
        return CsUsdcBridge.Base58.encode(k);
    }

    static String evm(int tag, int i) {
        byte[] a = new byte[20];
        for (int j = 0; j < 20; j++) {
            a[j] = (byte) (0x33 + j * 7);
        }
        a[0] = (byte) tag;
        a[17] = (byte) (i >> 16);
        a[18] = (byte) (i >> 8);
        a[19] = (byte) i;
        return CsUsdcBridge.Hex.of(a);
    }

    static int ser(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        return bytes.size();
    }

    static CsUsdcBridge.Ledger ledger() {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        for (int i = 0; i < HOLDERS; i++) {
            l.mint(wallet(1, i), new BigDecimal("123456.789012"));
        }
        for (int o = 0; o < ALLOWANCE_OWNERS; o++) {
            for (int s = 0; s < CsUsdcBridge.MAX_ALLOWANCES; s++) {
                l.approve(wallet(1, o), wallet(2, o * 100 + s), new BigDecimal("1000.000001"));
            }
        }
        return l;
    }

    static CsUsdcBridge.CsBook csBook() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_BOND_DEPOSITS; i++) {
            b.bondDeposits.put(wallet(3, i), new BigDecimal("90000.000000"));
            b.bondDepositAt.put(wallet(3, i), T0 + i);
        }
        for (int i = 0; i < CLAIMABLE; i++) {
            b.credit(wallet(4, i), new BigDecimal("12345.678901"));
        }
        for (int i = 0; i < RETURN_ADDRESSES; i++) {
            b.setReturn(wallet(4, i), wallet(5, i));
        }
        return b;
    }

    /** As MintsTest.testWorstCaseSerializedSize: full pending window and full records, 3 hashes each. */
    static CsUsdcBridge.Mints mints() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all = -1L;
        long next = Long.MAX_VALUE / 2;
        int w = (int) CsUsdcBridge.MINT_WINDOW;
        for (long id = 0; id < w; id++) {
            CsUsdcBridge.MintData a = MintsTest.data(id, "100");
            m.approve(a, 0, all, 2, T0, next, -1L);
            m.approve(a, 1, all, 2, T0, next, -1L);
            for (int k = 1; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(MintsTest.data(id, String.valueOf(100 + k)), 1 + k, all, 2, T0, next, -1L);
            }
            if (id < CsUsdcBridge.MAX_CONFLICTS + 2) {
                m.approve(MintsTest.data(id, "101"), 40, all, 2, T0, next, -1L);
            }
        }
        for (long id = w; id < 2L * w; id++) {
            for (int k = 0; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(MintsTest.data(id, String.valueOf(1 + k)), 50 + k, all, 7, T0 + id, next, -1L);
            }
        }
        return m;
    }

    /** The largest record window (2,047 records, half of them kind 1) plus ROOT_BUCKETS roots. */
    static CsUsdcBridge.Withdrawals withdrawals() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        int bucket = (int) CsUsdcBridge.WITHDRAWAL_BUCKET;
        for (long i = 0; i < 3L * bucket - 1; i++) {
            byte[] leaf = CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(i));
            if (i % 2 == 0) {
                w.add(0, wallet(6, (int) i), evm(0x40, (int) i), "", "", new BigDecimal("123456.789012"), T0 + i, leaf);
            } else {
                w.add(1, wallet(6, (int) i), evm(0x41, (int) i), wallet(7, (int) i), evm(0x42, (int) i),
                        new BigDecimal("123456.789012"), T0 + i, leaf);
            }
        }
        while (w.roots.size() < ROOT_BUCKETS) {
            w.roots.add(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(w.roots.size())));
        }
        return w;
    }

    /**
     * 64 live relayers with the longest URL and node API and 4 orphan marks; MAX_SIGNER_HISTORY
     * keys (compacted records fill the history and the nonce floors; every live relayer rotates to
     * its MAX_KEYS_PER_RELAYER keys, each rotation recording a set of 64); 64 sets in full, the
     * older-set hashes at their bound.
     */
    static CsUsdcBridge.Registry registry() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        BigDecimal bond = new BigDecimal("100000.000000");
        String url = "https://" + "u".repeat(CsUsdcBridge.MAX_URL - 8);
        String api = "a".repeat(CsUsdcBridge.MAX_NODE_API);
        String version = "f".repeat(64);
        int rotations = CsUsdcBridge.MAX_RELAYERS * (CsUsdcBridge.MAX_KEYS_PER_RELAYER - 1);
        int churn = CsUsdcBridge.MAX_SIGNER_HISTORY - CsUsdcBridge.MAX_RELAYERS - rotations;
        int key = 0;
        for (int i = 0; i < churn; i++) {
            CsUsdcBridge.Relayer r = reg.add(wallet(8, i), evm(0x50, i), evm(0x60, key++), wallet(9, i), url, api,
                    version, bond, T0);
            r.status = CsUsdcBridge.RS_CANCELLED;
            r.bondCs = CsUsdcBridge.Amt.ZERO;
            r.bindNonce = 1_000_000L + i;
            reg.compact(r, T0);
        }
        CsUsdcBridge.Relayer[] live = new CsUsdcBridge.Relayer[CsUsdcBridge.MAX_RELAYERS];
        for (int i = 0; i < live.length; i++) {
            live[i] = reg.add(wallet(10, i), evm(0x70, i), evm(0x60, key++), wallet(11, i), url, api, version,
                    bond, T0);
            live[i].status = CsUsdcBridge.RS_ACTIVE;
            live[i].founder = true;
            live[i].founderKey = live[i].evmSigner;
            live[i].orphanTimes = new long[] {T0, T0 + 1, T0 + 2, T0 + 3};
            live[i].appealHash = "0x" + "e".repeat(64);
        }
        reg.recordSignerSet(T0);
        for (int k = 0; k < rotations; k++) {
            CsUsdcBridge.Relayer r = live[k % live.length];
            reg.rotate(r, evm(0x60, key++), T0 + k);
            reg.recordSignerSet(T0 + k);
        }
        while (reg.olderSetHashes.size() < CsUsdcBridge.MAX_OLD_SET_HASHES) {
            reg.olderSetHashes.add(CsUsdcBridge.Hex.of(CsUsdcBridge.Keccak.hash(
                    CsUsdcBridge.Eip712.u64(reg.olderSetHashes.size()))));
        }
        Check.eq(CsUsdcBridge.MAX_SIGNER_HISTORY, reg.signerHistory.size());
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, reg.sets.size());
        Check.eq(CsUsdcBridge.MAX_RELAYERS, reg.sets.get(reg.sets.size() - 1).signers.length);
        return reg;
    }

    /** AttestTest.testWorstCaseSize's structures in one Attest, plus voters at their bound (2 days). */
    static CsUsdcBridge.Attest attest() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        int waiting = 0;
        for (long day = 0; day < CsUsdcBridge.TRUST_WINDOW; day++) {
            for (int chunk = 0; chunk < 2; chunk++) {
                for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                    for (int s = 16 * k; s < 16 * k + 16; s++) {
                        a.submitExact(CsUsdcBridge.K_PARTICIPATION, 1000 + day, chunk,
                                AttestTest.h(1000 * (int) day + 10 * chunk + k), s, all);
                    }
                }
                CsUsdcBridge.Tally t = a.tally(CsUsdcBridge.K_PARTICIPATION, 1000 + day, chunk);
                t.evicted = -1L;
                for (int k = 0; k < t.n(); k++) {
                    boolean body = waiting < CsUsdcBridge.MAX_REPORT_BODIES;
                    t.states[k] = body ? CsUsdcBridge.Tally.ACCEPTED : CsUsdcBridge.Tally.DONE;
                    t.info[k] = new byte[body ? 33 + 64 * 32 : 33];
                    waiting += body ? 1 : 0;
                }
            }
        }
        long[] subjects = new long[64];
        int[][] values = new int[64][];
        for (int i = 0; i < 64; i++) {
            subjects[i] = i;
            values[i] = new int[] {i % 2, 1, 0};
        }
        long[] voters = new long[CsUsdcBridge.MAX_VOTERS];
        int[][] votes = new int[voters.length][];
        for (int i = 0; i < voters.length; i++) {
            voters[i] = i;
            votes[i] = new int[] {i % 2};
        }
        for (long day = 50; day < 52; day++) {
            for (int s = 0; s < 64; s++) {
                a.submitElements(CsUsdcBridge.K_CONDITIONS, day, s, subjects, values);
                a.submitElements(CsUsdcBridge.K_VOTERS, day, s, voters, votes);
            }
        }
        String[] kinds = {CsUsdcBridge.K_VAULT, CsUsdcBridge.K_LINK, CsUsdcBridge.K_RESERVE_PAYEES,
            CsUsdcBridge.K_PAYEES};
        for (String kind : kinds) {
            for (long period = 0; period < 2; period++) {
                for (int chunk = 0; chunk < CsUsdcBridge.Attest.maxChunks(kind); chunk++) {
                    for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                        a.submitExact(kind, period, chunk, AttestTest.h(k + 1), k, all);
                    }
                }
            }
        }
        return a;
    }

    static CsUsdcBridge.Trust trust() {
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        long today = 30_000;
        for (int d = 0; d < CsUsdcBridge.TRUST_WINDOW; d++) {
            java.util.List<String> day = new java.util.ArrayList<>();
            for (int w = 0; w < CsUsdcBridge.MAX_RECENT_TRUSTED; w++) {
                day.add(wallet(12, w));
            }
            tr.acceptReport(today - 1 - d, day, today);
        }
        return tr;
    }

    static CsUsdcBridge.Life life() {
        CsUsdcBridge.Life l = new CsUsdcBridge.Life(T0);
        for (int i = 0; i < CsUsdcBridge.MAX_VERSIONS; i++) {
            l.versions.put(String.format("%064x", i), Long.MAX_VALUE);
        }
        CsUsdcBridge.Link link = new CsUsdcBridge.Link();
        link.vault = evm(0x11, 1);
        link.chainId = 137;
        link.domain = new byte[32];
        link.initialSetHash = new byte[32];
        l.link = link;
        l.vaultView = CsUsdcBridge.Life.parseVault("999999.999999|123456|1000000.000000|200000.000000|961|1|123456");
        l.conservativePrice = new BigDecimal("0.020000");
        l.state = CsUsdcBridge.ST_NORMAL;
        return l;
    }

    /** Requirement g: the whole state at the worst case of every structure, ≤ 800 KB. */
    static void testWholeStateBudget() throws Exception {
        Map<String, Object> parts = new LinkedHashMap<>();
        parts.put("Life (link, vaultView, 16 versions)", life());
        parts.put("Params", CsUsdcBridge.Params.initial());
        parts.put("Ledger (" + HOLDERS + " holders, " + ALLOWANCE_OWNERS + "x" + CsUsdcBridge.MAX_ALLOWANCES
                + " allowances)", ledger());
        parts.put("PauseState", new CsUsdcBridge.PauseState());
        parts.put("CsBook (64 bond deposits, " + CLAIMABLE + " claimable, " + RETURN_ADDRESSES + " return addresses)",
                csBook());
        parts.put("Mints (1,024 pending x 3 hashes, 1,024 records x 3)", mints());
        parts.put("Rewards", new CsUsdcBridge.Rewards());
        parts.put("Withdrawals (2,047 records, " + ROOT_BUCKETS + " roots)", withdrawals());
        parts.put("Registry (64 relayers, 4,096 keys, 64 sets of 64, 1,024 old set hashes)", registry());
        parts.put("Attest (participation, conditions, voters, exact kinds at bounds)", attest());
        parts.put("Trust (1,024 wallets x 30 days)", trust());
        CsUsdcBridge.Registry reg = (CsUsdcBridge.Registry) parts.get(
                "Registry (64 relayers, 4,096 keys, 64 sets of 64, 1,024 old set hashes)");
        CsUsdcBridge.Withdrawals wd = (CsUsdcBridge.Withdrawals) parts.get(
                "Withdrawals (2,047 records, " + ROOT_BUCKETS + " roots)");
        CsUsdcBridge.Mints mi = (CsUsdcBridge.Mints) parts.get("Mints (1,024 pending x 3 hashes, 1,024 records x 3)");
        System.out.println("    Registry: relayers " + ser(reg.relayers) + ", byNode " + ser(reg.byNode) + ", byEvmWallet "
                + ser(reg.byEvmWallet) + ", signerHistory " + ser(reg.signerHistory) + ", nonceFloor "
                + ser(reg.nonceFloor) + ", sets " + ser(reg.sets) + ", olderSetHashes " + ser(reg.olderSetHashes));
        System.out.println("    Withdrawals: recent " + ser(wd.recent) + ", roots " + ser(wd.roots)
                + "; Mints: pending " + ser(mi.pending) + ", records " + ser(mi.records) + ", recentMintAt "
                + ser(mi.recentMintAt));
        int sum = 0;
        StringBuilder sb = new StringBuilder("    whole-state budget (each structure serialized alone):\n");
        for (Map.Entry<String, Object> e : parts.entrySet()) {
            int n = ser(e.getValue());
            sum += n;
            sb.append(String.format("      %8d  %s%n", n, e.getKey()));
        }
        int together = ser(parts.values().toArray());
        CsUsdcBridge.Ledger balancesOnly = new CsUsdcBridge.Ledger();
        for (int i = 0; i < HOLDERS; i++) {
            balancesOnly.mint(wallet(1, i), new BigDecimal("123456.789012"));
        }
        int perHolder = (ser(balancesOnly) - ser(new CsUsdcBridge.Ledger())) / HOLDERS;
        sb.append(String.format("      %8d  sum of the parts; %d serialized together (shared strings)%n", sum, together));
        sb.append("      budget " + BUDGET + " bytes; a balance holder costs about " + perHolder + " bytes");
        System.out.println(sb);
        Check.isTrue(sum <= BUDGET, "whole state " + sum + " bytes > " + BUDGET);
    }
}
