import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;
import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/** Withdrawal records, Merkle compaction and the burnForEvm rules (§5.1, §5.4, §5.11, Decisions 13, 28). */
final class WithdrawalsTest {

    static final long T0 = 1_700_000_000_000L;
    static final int BUCKET = (int) CsUsdcBridge.WITHDRAWAL_BUCKET;
    static final String BOB = "0x0000000000000000000000000000000000000b0b";
    static final String VAULT = "0x" + "11".repeat(20);

    /**
     * Root of bucket 0 when withdrawal i (0..1023) is Claim(i, 0, BOB, (i + 1) csUSDC, 0, 0). The
     * harness test test_crypto.py::test_withdrawal_root_reference computes the same value in Python
     * (eth-account's hashStruct, an independent Merkle implementation).
     */
    static final String ROOT_REF_1024 = "0x685d1a55615c17c7e2fc4db8ddd8eb2901750837ad7c885cc9cfc7d19ea242e0";
    /** The same with 256 withdrawals (0..255), WITHDRAWAL_BUCKET = 256 (D24); also pinned in test_crypto.py. */
    static final String ROOT_REF_256 = "0xf4176087e195986e4f479d1b3b37b95e052e6d2b646c2e42b3a6217abe0446f1";

    private static String wallet(int seed) {
        byte[] k = new byte[32];
        Arrays.fill(k, (byte) (seed + 1));
        return CsUsdcBridge.Base58.encode(k);
    }

    /** The claim hash of the record add(w, id) writes: Claim(id, 0, BOB, 1 csUSDC). */
    private static byte[] leaf(long id) {
        return CsUsdcBridge.Eip712.hashClaim(id, 0, BOB, new BigDecimal("1.000000"), null, null);
    }

    private static long add(CsUsdcBridge.Withdrawals w, long id) {
        return w.add(0, wallet(1), BOB, "", "", new BigDecimal("1.000000"), T0 + id);
    }

    private static CsUsdcBridge.Withdrawals filled(long n) {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        for (long i = 0; i < n; i++) {
            add(w, i);
        }
        return w;
    }

    static void testSequentialIds() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        Check.eq(0L, w.next());
        for (long i = 0; i < 5; i++) {
            Check.eq(i, add(w, i));
        }
        Check.eq(5L, w.next());
        Check.eq(0L, w.firstKept());
        Check.eq(0, w.buckets());
        CsUsdcBridge.WRecord r = w.get(3);
        Check.eq(3L, r.id);
        Check.eq(0, r.kind);
        Check.eq(wallet(1), r.from);
        Check.eq(BOB, r.to);
        Check.eq("", r.creditsTo);
        Check.eq("", r.fallback);
        Check.eq("1.000000", r.amount.toPlainString());
        Check.eq(T0 + 3, r.time);
        Check.eq(CsUsdcBridge.Hex.of(leaf(3)), CsUsdcBridge.Hex.of(r.hash));
        Check.isTrue(w.get(5) == null, "an id not yet used");
        Check.isTrue(w.get(-1) == null, "a negative id");
        Check.isTrue(w.root(0) == null, "no bucket yet");
        Check.isTrue(w.root(-1) == null, "a negative bucket");
        Check.eq("{\"id\":3,\"kind\":0,\"from\":\"" + wallet(1) + "\",\"to\":\"" + BOB
                + "\",\"creditsTo\":\"\",\"fallback\":\"\",\"amount\":\"1.000000\",\"time\":" + (T0 + 3)
                + ",\"hash\":\"" + CsUsdcBridge.Hex.of(leaf(3)) + "\"}", r.json());
    }

    static void testKind1RoundTripAndChecks() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        BigDecimal big = new BigDecimal("9223372036854.775807");          // 2^63 - 1 units
        byte[] h = CsUsdcBridge.Eip712.hashClaim(0, 1, VAULT, big, CsUsdcBridge.Addr.credits(wallet(2)), BOB);
        // Task 17 ruling a: add computes the claim hash itself (no caller hash) and refuses net <= 0
        Check.throwsPrefix("amount", () -> w.add(1, wallet(1), VAULT, wallet(2), BOB, BigDecimal.ZERO, T0));
        Check.throwsPrefix("amount", () -> w.add(0, wallet(1), BOB, "", "", new BigDecimal("0.000000"), T0));
        Check.throwsPrefix("amount", () -> w.add(0, wallet(1), BOB, "", "", new BigDecimal("-1"), T0));
        Check.throwsPrefix("address", () -> w.add(1, wallet(1), VAULT, CsUsdcBridge.Base58.encode(new byte[32]), BOB,
                big, T0));                                                     // all-zero creditsTo (Decision 28)
        Check.eq(0L, w.next());
        Check.throwsPrefix("amount", () -> w.add(1, wallet(1), VAULT, wallet(2), BOB,
                new BigDecimal("9223372036854.775808"), T0));
        long id = w.add(1, wallet(1), VAULT, wallet(2), BOB, big, T0);
        CsUsdcBridge.WRecord r = w.get(id);
        Check.eq(1, r.kind);
        Check.eq(wallet(2), r.creditsTo);
        Check.eq(BOB, r.fallback);
        Check.eq("9223372036854.775807", r.amount.toPlainString());
        Check.eq(CsUsdcBridge.Hex.of(h), CsUsdcBridge.Hex.of(r.hash));
        Check.throwsPrefix("address", () -> w.add(0, wallet(1), BOB, wallet(2), "", BigDecimal.ONE, T0));
        Check.throwsPrefix("address", () -> w.add(0, wallet(1), BOB, "", BOB, BigDecimal.ONE, T0));
        Check.throwsPrefix("address", () -> w.add(0, "1" + wallet(1), BOB, "", "", BigDecimal.ONE, T0));
        Check.throwsPrefix("address", () -> w.add(1, wallet(1), BOB, wallet(2), "", BigDecimal.ONE, T0));
        Check.throwsPrefix("amount", () -> w.add(0, wallet(1), BOB, "", "", new BigDecimal("0.0000001"), T0));
        Check.eq(1L, w.next());
    }

    static void testDerivedSizes() {
        Check.eq(BUCKET, CsUsdcBridge.Withdrawals.BUCKET);
        Check.eq(2 * BUCKET, CsUsdcBridge.Withdrawals.KEEP);
        Check.eq(Long.numberOfTrailingZeros(BUCKET), CsUsdcBridge.Withdrawals.DEPTH);
        Check.eq(BUCKET, 1 << CsUsdcBridge.Withdrawals.DEPTH);
    }

    static void testCompactionAtTwoBuckets() {
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET - 1);
        Check.eq(0L, w.firstKept());
        Check.eq(0, w.buckets());
        Check.isTrue(w.get(5) != null, "kept until the KEEP-th record");
        add(w, 2 * BUCKET - 1);
        Check.eq((long) BUCKET, w.firstKept());
        Check.eq(1, w.buckets());
        Check.isTrue(w.get(5) == null, "compacted");
        Check.isTrue(w.get(BUCKET - 1) == null, "compacted");
        List<byte[]> leaves = new ArrayList<>();
        for (long i = 0; i < BUCKET; i++) {
            leaves.add(leaf(i));
        }
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Merkle.root(leaves)), CsUsdcBridge.Hex.of(w.root(0)));
        Check.isTrue(w.root(1) == null, "one bucket only");
        // a proof of the Decision 13 depth verifies against the stored root
        int idx = BUCKET * 3 / 4 + 9;
        byte[][] sib = path(leaves, idx);
        Check.eq(CsUsdcBridge.Withdrawals.DEPTH, sib.length);
        Check.isTrue(CsUsdcBridge.Merkle.verify(leaf(idx), idx, sib, w.root(0)), "proof of id " + idx);
    }

    static void testRecentWindowKeepsBucketToTwoBuckets() {
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET);
        Check.eq((long) BUCKET, (long) w.kept());
        for (long i = BUCKET; i < 2 * BUCKET; i++) {
            Check.eq(i, w.get(i).id);
        }
        // the window grows to KEEP - 1 records, then the next bucket is compacted
        for (long i = 2 * BUCKET; i < 3 * BUCKET - 1; i++) {
            add(w, i);
        }
        Check.eq((long) (2 * BUCKET - 1), (long) w.kept());
        Check.eq((long) BUCKET, w.firstKept());
        add(w, 3 * BUCKET - 1);
        Check.eq((long) (2 * BUCKET), w.firstKept());
        Check.eq((long) BUCKET, (long) w.kept());
        Check.eq(2, w.buckets());
        List<byte[]> leaves = new ArrayList<>();
        for (long i = BUCKET; i < 2 * BUCKET; i++) {
            leaves.add(leaf(i));
        }
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Merkle.root(leaves)), CsUsdcBridge.Hex.of(w.root(1)));
        Check.isTrue(w.get(2 * BUCKET - 1) == null && w.get(2 * BUCKET) != null, "window edge");
        Check.eq((long) (3 * BUCKET), w.next());
    }

    /**
     * D24: the ROOT_FOLD-th bucket root folds the open bucket roots into one fold root; a folded
     * bucket is proven leaf → bucket root → fold root. (The first ROOT_FOLD - 1 roots are set
     * directly: 262,144 real withdrawals would be slow here.)
     */
    static void testBucketRootsFold() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        int fold = CsUsdcBridge.ROOT_FOLD;
        List<byte[]> roots = new ArrayList<>();
        byte[] pre = new byte[32 * (fold - 1)];
        for (int b = 0; b < fold - 1; b++) {
            roots.add(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(5000 + b)));
            System.arraycopy(roots.get(b), 0, pre, 32 * b, 32);
        }
        w.roots = pre;
        Check.eq(fold - 1, w.buckets());
        Check.isTrue(w.root(fold - 2) != null && w.foldRoot(0) == null, "open fold");
        for (long i = 0; i < 2 * BUCKET; i++) {
            add(w, i);                               // compacts ids 0..BUCKET-1 as bucket ROOT_FOLD - 1
        }
        Check.eq(fold, w.buckets());
        Check.eq(1, w.folds());
        Check.eq(0, w.roots.length);
        Check.isTrue(w.root(0) == null && w.root(fold - 1) == null, "folded buckets have no bucket root");
        List<byte[]> leaves = new ArrayList<>();
        for (long i = 0; i < BUCKET; i++) {
            leaves.add(leaf(i));
        }
        byte[] bucketRoot = CsUsdcBridge.Merkle.root(leaves);
        roots.add(bucketRoot);
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Merkle.root(roots)), CsUsdcBridge.Hex.of(w.foldRoot(0)));
        // proof of the leaf at index 9 of that bucket: to its bucket root, then to the fold root
        byte[][] up = path(leaves, 9);
        Check.isTrue(CsUsdcBridge.Merkle.verify(leaf(9), 9, up, bucketRoot), "leaf -> bucket root");
        byte[][] top = path(roots, fold - 1);
        Check.eq(CsUsdcBridge.Withdrawals.FOLD_DEPTH, top.length);
        Check.isTrue(CsUsdcBridge.Merkle.verify(bucketRoot, fold - 1, top, w.foldRoot(0)), "bucket root -> fold root");
        Check.isTrue(w.foldRoot(1) == null && w.foldRoot(-1) == null, "one fold");
        Check.eq((long) CsUsdcBridge.MAX_ROOT_FOLDS * fold * BUCKET, CsUsdcBridge.Withdrawals.MAX_WITHDRAWALS);
    }

    static void testGetFromCapsAt100() {
        int extra = BUCKET / 2 + 44;                  // one compaction only: kept = BUCKET + extra
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET + extra);
        List<CsUsdcBridge.WRecord> l = w.from(BUCKET + 10, 500);
        Check.eq(100, l.size());
        Check.eq((long) (BUCKET + 10), l.get(0).id);
        Check.eq((long) (BUCKET + 109), l.get(99).id);
        // compacted ids are skipped: the list starts at the first kept id
        l = w.from(0, 3);
        Check.eq(3, l.size());
        Check.eq((long) BUCKET, l.get(0).id);
        // the end of the records
        l = w.from(2 * BUCKET + extra - 2, 100);
        Check.eq(2, l.size());
        Check.eq(0, w.from(2 * BUCKET + extra, 100).size());
        Check.eq(0, w.from(5, 0).size());
        Check.eq(0, w.from(5, -1).size());
        Check.eq(2, w.from(-7, 2).size());
        Check.eq(0, w.from(Long.MAX_VALUE, 100).size());
    }

    /** Real claim hashes: the root pinned here is the one the Python reference computes. */
    static void testRootOfClaimHashesMatchesReference() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        List<byte[]> leaves = new ArrayList<>();
        for (long i = 0; i < 2 * BUCKET; i++) {
            BigDecimal net = new BigDecimal(i + 1).setScale(6);
            byte[] h = CsUsdcBridge.Eip712.hashClaim(i, 0, BOB, net, null, null);
            if (i < BUCKET) {
                leaves.add(h);
            }
            w.add(0, wallet(1), BOB, "", "", net, T0);
        }
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Merkle.root(leaves)), CsUsdcBridge.Hex.of(w.root(0)));
        if (BUCKET == 1024) {
            Check.eq(ROOT_REF_1024, CsUsdcBridge.Hex.of(w.root(0)));
        }
        if (BUCKET == 256) {
            Check.eq(ROOT_REF_256, CsUsdcBridge.Hex.of(w.root(0)));
        }
    }

    /**
     * §5.11 (every call < 1 s): the add that compacts hashes BUCKET claims; worst case measured
     * here: recompute BUCKET hashClaim leaves and build the tree, plus the real compacting add.
     */
    static void testCompactionCostPerCall() {
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET - 1);
        long best = Long.MAX_VALUE;
        long worstRebuild = 0;
        for (int round = 0; round < 7; round++) {
            long t0 = System.nanoTime();
            List<byte[]> leaves = new ArrayList<>();
            for (long i = 0; i < BUCKET; i++) {
                leaves.add(CsUsdcBridge.Eip712.hashClaim(i, 0, BOB, new BigDecimal("1.000000"), null, null));
            }
            CsUsdcBridge.Merkle.root(leaves);
            long dt = System.nanoTime() - t0;
            best = Math.min(best, dt);
            worstRebuild = Math.max(worstRebuild, dt);
        }
        long t0 = System.nanoTime();
        add(w, 2 * BUCKET - 1);
        long compact = System.nanoTime() - t0;
        Check.eq(1, w.buckets());
        System.out.println("  compaction: add() that compacts " + BUCKET + " leaves " + compact / 1000 + " us;"
                + " " + BUCKET + " hashClaim + tree best " + best / 1000 + " us, worst (cold) " + worstRebuild / 1000 + " us");
        Check.isTrue(compact < 250_000_000L, "compacting add under 250 ms");
        Check.isTrue(best < 250_000_000L, "hashClaim + tree under 250 ms");
    }

    /** The largest record window (KEEP - 1 records) serialised, with real-size addresses. */
    static void testSerialisedSizeAtMaximum() throws Exception {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        for (long i = 0; i < 3 * BUCKET - 1; i++) {
            BigDecimal net = new BigDecimal("123456.789012");
            String to = "0x" + String.format("%040x", i + 1);
            w.add(0, wallet((int) (i % 200)), to, "", "", net, T0 + i);
        }
        ByteArrayOutputStream bo = new ByteArrayOutputStream();
        try (ObjectOutputStream o = new ObjectOutputStream(bo)) {
            o.writeObject(w);
        }
        System.out.println("  withdrawals serialised at " + w.kept() + " records + " + w.buckets() + " roots: "
                + bo.size() + " bytes");
        Check.isTrue(bo.size() < 400_000, "withdrawal records below 400 KB at the maximum window");
    }

    // ---- burnForEvm rules (§5.4, §5.12, Decision 28) ------------------------------------------------

    private static CsUsdcBridge.Life linked() {
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        life.link = new CsUsdcBridge.Link();
        life.link.vault = VAULT;
        life.vaultView = new CsUsdcBridge.VaultView();
        life.vaultView.dailyCap = new BigDecimal("2000.000000");
        return life;
    }

    private static BigDecimal net(String amount, String evm, CsUsdcBridge.PauseState p, CsUsdcBridge.Life life) {
        return CsUsdcBridge.Withdrawals.burnNet(new BigDecimal(amount), evm, CsUsdcBridge.Params.initial(), p, life, T0);
    }

    static void testBurnRules() {
        CsUsdcBridge.Life life = linked();
        CsUsdcBridge.PauseState none = new CsUsdcBridge.PauseState();
        Check.eq("199.950000", net("200", BOB, none, life).toPlainString());
        Check.eq("4.950000", net("5", BOB, none, life).toPlainString());
        Check.throwsPrefix("amount", () -> net("4.999999", BOB, none, life));
        Check.throwsPrefix("amount", () -> net("0", BOB, none, life));
        Check.throwsPrefix("amount", () -> net("-5", BOB, none, life));
        Check.throwsPrefix("amount", () -> net("5.0000001", BOB, none, life));
        // net ≤ dailyCap: 2,000.05 burns 2,000 net, one unit more is refused
        Check.eq("2000.000000", net("2000.05", BOB, none, life).toPlainString());
        Check.throwsPrefix("cap", () -> net("2000.050001", BOB, none, life));
        // addresses (Decision 28)
        Check.throwsPrefix("address", () -> net("10", VAULT, none, life));
        Check.throwsPrefix("address", () -> net("10", CsUsdcBridge.USDC_TOKEN, none, life));
        Check.throwsPrefix("address", () -> net("10", "0x" + "00".repeat(20), none, life));
        Check.throwsPrefix("address", () -> net("10", "0x" + "0B".repeat(20), none, life));
        Check.throwsPrefix("address", () -> net("10", "0x" + "0b".repeat(19), none, life));
        Check.throwsPrefix("address", () -> net("10", "0x" + "0b".repeat(20) + "0", none, life));
        Check.throwsPrefix("address", () -> net("10", null, none, life));
        Check.throwsPrefix("address", () -> net("10", "", none, life));
        // not linked yet: closed
        CsUsdcBridge.Life unlinked = new CsUsdcBridge.Life(T0);
        Check.throwsPrefix("state", () -> net("10", BOB, none, unlinked));
    }

    static void testBurnWhilePaused() {
        CsUsdcBridge.Life life = linked();
        life.vaultView.dailyCap = new BigDecimal("5000");
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.on = true;
        // net < delayThreshold (1,000) only
        Check.eq("999.999999", net("1000.049999", BOB, p, life).toPlainString());
        Check.throwsPrefix("paused", () -> net("1000.05", BOB, p, life));
        Check.throwsPrefix("paused", () -> net("3000", BOB, p, life));
        // a full pause refuses everything
        p.fullUntil = T0 + 1;
        Check.throwsPrefix("paused", () -> net("10", BOB, p, life));
    }

    static void testGateRow() {
        CsUsdcBridge.Life life = linked();
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, life, p, T0);
        p.on = true;
        CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, life, p, T0);     // the amount rule decides
        p.mismatch = true;
        Check.throwsPrefix("paused", () -> CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, life, p, T0));
        CsUsdcBridge.PauseState none = new CsUsdcBridge.PauseState();
        CsUsdcBridge.Life boot = new CsUsdcBridge.Life(T0);
        Check.throwsPrefix("state", () -> CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, boot, none, T0));
        boot.state = CsUsdcBridge.ST_AWAITING;
        Check.throwsPrefix("state", () -> CsUsdcBridge.Gate.check(CsUsdcBridge.M_BURN_FOR_EVM, boot, none, T0));
    }

    /** Merkle path of index (bottom first), built level by level independently of Merkle. */
    static byte[][] path(List<byte[]> leaves, int index) {
        List<byte[][]> out = new ArrayList<>();
        List<byte[]> level = leaves;
        int idx = index;
        while (level.size() > 1) {
            out.add(new byte[][]{level.get(idx ^ 1)});
            List<byte[]> up = new ArrayList<>();
            for (int i = 0; i < level.size(); i += 2) {
                up.add(CsUsdcBridge.Keccak.hash(level.get(i), level.get(i + 1)));
            }
            level = up;
            idx >>= 1;
        }
        byte[][] s = new byte[out.size()][];
        for (int i = 0; i < s.length; i++) {
            s[i] = out.get(i)[0];
        }
        return s;
    }
}
