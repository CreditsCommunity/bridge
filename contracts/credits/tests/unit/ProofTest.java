import java.lang.reflect.Field;
import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * Slashing by proof (§8.8, Decisions 11, 13, 14; D4, D24): the three rules of Proof.isFalse, the
 * signer recovery, the slashable relayer, the slash into the reserve and the appeal.
 */
final class ProofTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final int BUCKET = (int) CsUsdcBridge.WITHDRAWAL_BUCKET;
    static final String BOB = "0x0000000000000000000000000000000000000b0b";
    /**
     * proofDepth = max(100, 10 x creditsConfirmations) = 100 blocks at creditsConfirmations 10, as
     * time 100 x 2,000 ms = 200 s (Decision 11's formula; the "2,000 s" in its text is 10x the formula).
     */
    static final long DEPTH_MS = 200_000L;

    static String wallet(int seed) {
        byte[] k = new byte[32];
        Arrays.fill(k, (byte) (seed + 1));
        return CsUsdcBridge.Base58.encode(k);
    }

    /** The claim hash of withdrawal id as add(w, id) records it: Claim(id, 0, BOB, 1 csUSDC). */
    static byte[] leaf(long id) {
        return CsUsdcBridge.Eip712.hashClaim(id, 0, BOB, new BigDecimal("1.000000"), null, null);
    }

    /** The same id signed with another amount: a different hash. */
    static byte[] wrong(long id) {
        return CsUsdcBridge.Eip712.hashClaim(id, 0, BOB, new BigDecimal("2.000000"), null, null);
    }

    static void add(CsUsdcBridge.Withdrawals w, long id) {
        w.add(0, wallet(1), BOB, "", "", new BigDecimal("1.000000"), T0 + id, leaf(id));
    }

    static CsUsdcBridge.Withdrawals filled(long n) {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        for (long i = 0; i < n; i++) {
            add(w, i);
        }
        return w;
    }

    static String hex(byte[]... parts) {
        StringBuilder sb = new StringBuilder("0x");
        for (byte[] p : parts) {
            sb.append(CsUsdcBridge.Hex.of(p).substring(2));
        }
        return sb.toString();
    }

    static List<byte[]> leaves(long first, int n) {
        List<byte[]> l = new ArrayList<>();
        for (long i = first; i < first + n; i++) {
            l.add(leaf(i));
        }
        return l;
    }

    // ---- rule 1: beyond the margin (M2) ---------------------------------------------------------

    static void testIdBeyondMarginIsFalse() {
        CsUsdcBridge.Withdrawals w = filled(5);
        Check.isTrue(CsUsdcBridge.Proof.isFalse(69, wrong(69), w, T0, DEPTH_MS, ""), "id 69 = next + 64");
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(68, wrong(68), w, T0, DEPTH_MS, ""), "id 68: inside the margin");
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(5, wrong(5), w, T0 + 100 * DAY, DEPTH_MS, ""), "next: not provable");
        Check.isTrue(CsUsdcBridge.Proof.isFalse(-1L, wrong(-1L), w, T0, DEPTH_MS, ""), "uint64 2^64 - 1");
        Check.isTrue(CsUsdcBridge.Proof.isFalse(1L << 40, wrong(1L << 40), w, T0, DEPTH_MS, ""), "far beyond");
    }

    // ---- rule 2: a recent record, after proofDepth (Decision 11) --------------------------------

    static void testRecentDifferentHashAfterDepth() {
        CsUsdcBridge.Withdrawals w = filled(5);
        long t = T0 + 3;                                    // the time of record 3
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(3, wrong(3), w, t + DEPTH_MS - 1, DEPTH_MS, ""), "before proofDepth");
        Check.isTrue(CsUsdcBridge.Proof.isFalse(3, wrong(3), w, t + DEPTH_MS, DEPTH_MS, ""), "at proofDepth");
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(3, leaf(3), w, t + 100 * DAY, DEPTH_MS, ""), "the same hash");
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(3, wrong(3), w, t + DEPTH_MS, DEPTH_MS,
                hex(leaf(3))));                             // merklePath only for a compacted id
        Check.eq(DEPTH_MS, CsUsdcBridge.Proof.depthMs(10));
        Check.eq(100L * 2000, CsUsdcBridge.Proof.depthMs(1));
        Check.eq(300L * 2000, CsUsdcBridge.Proof.depthMs(30));
    }

    // ---- rule 3: a compacted bucket (Decision 13, D24) ------------------------------------------

    static void testCompactedBucketWithTrueLeaf() {
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET);   // bucket 0 compacted, its fold open
        Check.isTrue(w.get(10) == null && w.root(0) != null && w.foldRoot(0) == null, "bucket 0 compacted, not folded");
        List<byte[]> l = leaves(0, BUCKET);
        byte[][] sib = WithdrawalsTest.path(l, 10);
        Check.eq(CsUsdcBridge.Withdrawals.DEPTH, sib.length);
        byte[][] parts = new byte[1 + sib.length][];
        parts[0] = leaf(10);
        System.arraycopy(sib, 0, parts, 1, sib.length);
        String path = hex(parts);
        long late = T0 + 100 * DAY;
        Check.isTrue(CsUsdcBridge.Proof.isFalse(10, wrong(10), w, late, DEPTH_MS, path), "true leaf differs");
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(10, leaf(10), w, late, DEPTH_MS, path), "the honest signature");
        // no time rule for a compacted record: provable at once
        Check.isTrue(CsUsdcBridge.Proof.isFalse(10, wrong(10), w, T0, DEPTH_MS, path), "no proofDepth wait");
        // a path that does not verify, of the wrong length, of another index, or none
        byte[][] bad = parts.clone();
        bad[3] = bad[3].clone();
        bad[3][0] ^= 1;
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, late, DEPTH_MS, hex(bad)));
        byte[][] fake = parts.clone();
        fake[0] = wrong(10);                                // a forged "true leaf"
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, leaf(10), w, late, DEPTH_MS, hex(fake)));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(11, wrong(11), w, late, DEPTH_MS, path));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, late, DEPTH_MS,
                hex(Arrays.copyOf(parts, parts.length - 1))));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, late, DEPTH_MS, ""));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, late, DEPTH_MS,
                path.toUpperCase()));
    }

    /**
     * D24: a folded bucket is proven leaf → bucket root (DEPTH siblings) → fold root (FOLD_DEPTH
     * siblings). Buckets 1..ROOT_FOLD-2 get synthetic roots and the counters are moved by reflection
     * (262,144 real withdrawals would be slow); bucket 0 is the real one of ids 0..BUCKET-1.
     */
    static void testCompactedFoldedBucket() throws Exception {
        int fold = CsUsdcBridge.ROOT_FOLD;
        CsUsdcBridge.Withdrawals w = filled(2 * BUCKET);
        List<byte[]> bucket0 = leaves(0, BUCKET);
        List<byte[]> roots = new ArrayList<>();
        roots.add(CsUsdcBridge.Merkle.root(bucket0));
        Check.eq(CsUsdcBridge.Hex.of(roots.get(0)), CsUsdcBridge.Hex.of(w.root(0)));
        byte[] pre = new byte[32 * (fold - 1)];
        System.arraycopy(roots.get(0), 0, pre, 0, 32);
        for (int b = 1; b < fold - 1; b++) {
            roots.add(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(7000 + b)));
            System.arraycopy(roots.get(b), 0, pre, 32 * b, 32);
        }
        w.roots = pre;
        w.recent.clear();
        long first = (long) (fold - 1) * BUCKET;
        set(w, "firstKept", first);
        set(w, "next", first);
        for (long i = first; i < first + 2 * BUCKET; i++) {
            add(w, i);                                       // compacts bucket ROOT_FOLD - 1: the fold closes
        }
        Check.eq(1, w.folds());
        roots.add(CsUsdcBridge.Merkle.root(leaves(first, BUCKET)));
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Merkle.root(roots)), CsUsdcBridge.Hex.of(w.foldRoot(0)));
        Check.isTrue(w.root(0) == null, "a folded bucket has no bucket root");
        byte[][] up = WithdrawalsTest.path(bucket0, 10);
        byte[][] top = WithdrawalsTest.path(roots, 0);
        byte[][] parts = new byte[1 + up.length + top.length][];
        parts[0] = leaf(10);
        System.arraycopy(up, 0, parts, 1, up.length);
        System.arraycopy(top, 0, parts, 1 + up.length, top.length);
        String path = hex(parts);
        Check.isTrue(CsUsdcBridge.Proof.isFalse(10, wrong(10), w, T0, DEPTH_MS, path), "folded: true leaf differs");
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(10, leaf(10), w, T0, DEPTH_MS, path), "folded: honest");
        // the unfolded format (leaf → bucket root only) no longer proves a folded bucket
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, T0, DEPTH_MS,
                hex(Arrays.copyOf(parts, 1 + up.length))));
        // the fold path of another bucket position does not verify
        byte[][] other = parts.clone();
        System.arraycopy(WithdrawalsTest.path(roots, 1), 0, other, 1 + up.length, top.length);
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.isFalse(10, wrong(10), w, T0, DEPTH_MS, hex(other)));
        // the newest folded bucket (ROOT_FOLD - 1) too
        long id = first + 5;
        byte[][] up2 = WithdrawalsTest.path(leaves(first, BUCKET), 5);
        byte[][] top2 = WithdrawalsTest.path(roots, fold - 1);
        byte[][] p2 = new byte[1 + up2.length + top2.length][];
        p2[0] = leaf(id);
        System.arraycopy(up2, 0, p2, 1, up2.length);
        System.arraycopy(top2, 0, p2, 1 + up2.length, top2.length);
        Check.isTrue(CsUsdcBridge.Proof.isFalse(id, wrong(id), w, T0, DEPTH_MS, hex(p2)), "last folded bucket");
    }

    static void set(Object o, String field, long v) throws Exception {
        Field f = o.getClass().getDeclaredField(field);
        f.setAccessible(true);
        f.setLong(o, v);
    }

    // ---- signer recovery --------------------------------------------------------------------------

    static void testHighSAndTampered() {
        byte[] digest = CsUsdcBridge.Keccak.hash(CryptoTest.ascii("bridge"));
        Check.eq("0x2c7536e3605d9c16a7a3d7b1898e529396a65c23", CsUsdcBridge.Proof.signer(digest, CryptoTest.BRIDGE_SIG));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.signer(digest, CryptoTest.BRIDGE_SIG_HIGH_S));
        String badV = CryptoTest.BRIDGE_SIG.substring(0, 130) + "1d";
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.signer(digest, badV));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.signer(digest, "0x" + "00".repeat(65)));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.signer(digest, CryptoTest.BRIDGE_SIG.substring(2)));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.signer(digest, ""));
        // a tampered signature recovers another key (or none): never the signer's
        String t = CryptoTest.BRIDGE_SIG.substring(0, 10) + "0" + CryptoTest.BRIDGE_SIG.substring(11);
        try {
            Check.isTrue(!"0x2c7536e3605d9c16a7a3d7b1898e529396a65c23".equals(CsUsdcBridge.Proof.signer(digest, t)));
        } catch (IllegalStateException e) {
            Check.isTrue(e.getMessage().startsWith("proof:"), e.getMessage());
        }
    }

    static void testClaimHashOfSignedData() {
        BigDecimal a = new BigDecimal("900");
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Eip712.hashClaim(7, 0, BOB, a, null, null)),
                CsUsdcBridge.Hex.of(CsUsdcBridge.Proof.claimHash(7, 0, BOB, a, "", "")));
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Eip712.hashClaim(7, 1, BOB, a, CsUsdcBridge.Addr.credits(wallet(3)),
                BOB)), CsUsdcBridge.Hex.of(CsUsdcBridge.Proof.claimHash(7, 1, BOB, a, wallet(3), BOB)));
        // the vault's uint256 amount: a claim above the csUSDC bound is still provable
        BigDecimal huge = new BigDecimal("1e30");
        Check.eq(32, CsUsdcBridge.Proof.claimHash(7, 0, BOB, huge, "", "").length);
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, new BigDecimal("1e80"), "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, new BigDecimal("0.0000001"), "", ""));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, BigDecimal.ZERO, "", ""));
        // kinds and fields the vault refuses (_validateClaim) cannot be expressed
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.claimHash(7, 2, BOB, a, "", ""));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, a, wallet(3), ""));
    }

    // ---- the relayer, the slash, the reserve, the appeal -----------------------------------------

    static void testSlashableRelayer() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        Check.eq(a, CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(0)));
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(9)));   // unknown key
        // M1: a rotated old key stays provable while the relayer holds a bond
        reg.rotate(a, RegistryTest.evm(0x77, 1), T0 + DAY);
        Check.eq(a, CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(0)));
        Check.eq(a, CsUsdcBridge.Proof.slashable(reg, RegistryTest.evm(0x77, 1)));
        // an applicant, an Exiting relayer and a Rejected one with its bond are slashable
        CsUsdcBridge.Relayer b = RegistryTest.add(reg, 1, T0);
        Check.eq(b, CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(1)));
        b.status = CsUsdcBridge.RS_EXITING;
        Check.eq(b, CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(1)));
        b.status = CsUsdcBridge.RS_REJECTED;
        Check.eq(b, CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(1)));
        // no bond: refused; a compacted record: refused
        b.bondCs = CsUsdcBridge.Amt.ZERO;
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(1)));
        reg.compact(b, T0 + 2 * DAY);
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(1)));
        reg.slash(a, wallet(5), T0 + DAY);
        Check.throwsPrefix("proof", () -> CsUsdcBridge.Proof.slashable(reg, RegistryTest.signer(0)));  // once
    }

    static void testSlashMovesBondToReserve() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        RegistryTest.active(reg, 1, T0);
        RegistryTest.active(reg, 2, T0);
        reg.recordSignerSet(T0);
        a.bondCs = new BigDecimal("100000.000005");
        reg.slash(a, wallet(5), T0 + DAY);
        Check.eq(CsUsdcBridge.RS_SLASHED, a.status);
        Check.eq("0.000000", a.bondCs.toPlainString());
        Check.eq("100000.000005", reg.slashReserveCs.toPlainString());
        CsUsdcBridge.Reserve r = reg.reserve(a.id);
        Check.eq("100000.000005", r.amount.toPlainString());
        Check.eq("10000.000000", r.proverShare.toPlainString());   // 10 %, rounded down
        Check.eq(wallet(5), r.prover);
        Check.eq(T0 + DAY, r.slashedAt);
        Check.isTrue(r.appealHash == null && !r.proverProposal, "no appeal, no proposal");
        Check.isTrue(reg.reserve(1) == null, "not slashed");
        Check.eq("200000.000000", reg.sumBonds().toPlainString());
        // out of the signer set (Decision 14): a new set of the two others
        CsUsdcBridge.SignerSetRecord s = reg.syncSignerSet(T0 + DAY);
        Check.eq(1L, s.nonce);
        Check.eq(Arrays.asList(RegistryTest.signer(2), RegistryTest.signer(1)), Arrays.asList(s.signers));
        Check.eq(1L, a.exitNonce);
        Check.eq(0L, reg.activeMask() & (1L << a.slot));
        Check.isTrue(a.slot >= 0, "the slot stays until the record is compacted (no clearSlot)");
        Check.eq("{\"relayerId\":0,\"amount\":\"100000.000005\",\"proverShare\":\"10000.000000\",\"prover\":\""
                + wallet(5) + "\",\"slashedAt\":" + (T0 + DAY) + ",\"appealHash\":\"\",\"proverProposal\":false}",
                r.json());
    }

    static void testSlashBelowTwoRecordsNoSet() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        RegistryTest.active(reg, 1, T0);
        CsUsdcBridge.SignerSetRecord s0 = reg.recordSignerSet(T0);
        reg.slash(a, wallet(5), T0 + DAY);
        Check.isTrue(reg.syncSignerSet(T0 + DAY) == null, "no set of one member");
        Check.eq(1, reg.sets.size());
        Check.isTrue(Arrays.equals(s0.hash, reg.current().hash), "the last valid set stays current");
        Check.eq(-1L, a.exitNonce);
        RegistryTest.active(reg, 2, T0 + 2 * DAY);
        CsUsdcBridge.SignerSetRecord s1 = reg.syncSignerSet(T0 + 2 * DAY);
        Check.eq(1L, s1.nonce);
        Check.eq(1L, a.exitNonce);
    }

    static void testSlashApplicantDropsVotes() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.add(reg, 0, T0);
        a.voted = new byte[CsUsdcBridge.MAX_VOTERS / 8];
        a.votedRelayerMask = 3L;
        reg.slash(a, wallet(5), T0);
        Check.isTrue(a.voted == null && a.votedRelayerMask == 0L, "vote data dropped");
        Check.eq(CsUsdcBridge.RS_SLASHED, a.status);
    }

    static void testAppealWithin30Days() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        CsUsdcBridge.Relayer b = RegistryTest.active(reg, 1, T0);
        String h = "0x" + "ab".repeat(32);
        Check.throwsPrefix("state", () -> reg.appeal(a, h, T0));            // not slashed
        reg.slash(a, wallet(5), T0);
        reg.slash(b, wallet(5), T0);
        Check.throwsPrefix("mismatch", () -> reg.appeal(a, "0x12", T0 + DAY));
        Check.throwsPrefix("mismatch", () -> reg.appeal(a, "0x" + "00".repeat(32), T0 + DAY));
        Check.throwsPrefix("time", () -> reg.appeal(b, h, T0 + 30 * DAY));
        reg.appeal(a, h, T0 + 30 * DAY - 1);
        Check.eq(h, reg.reserve(a.id).appealHash);
        Check.throwsPrefix("state", () -> reg.appeal(a, "0x" + "cd".repeat(32), T0 + 30 * DAY - 1));  // once
        // the automatic pay-prover proposal (N10): 30 days after the slash, without an appeal, once
        Check.isTrue(!reg.dueProverProposal(b, T0 + 30 * DAY - 1), "before 30 days");
        Check.isTrue(reg.dueProverProposal(b, T0 + 30 * DAY), "at 30 days");
        b.proverProposal = true;
        Check.isTrue(!reg.dueProverProposal(b, T0 + 31 * DAY), "once");
        Check.isTrue(!reg.dueProverProposal(a, T0 + 31 * DAY), "appealed");
    }

    static void testGateRows() {
        int all = CsUsdcBridge.Gate.ALL & ~(CsUsdcBridge.Gate.C_BOOTSTRAP | CsUsdcBridge.Gate.C_AWAITING);
        Check.eq(all, CsUsdcBridge.Gate.row(CsUsdcBridge.M_PROVE_FALSE));      // C1: paused, blocked, migration
        Check.eq(all, CsUsdcBridge.Gate.row(CsUsdcBridge.M_APPEAL));
    }

    // ---- fix round 1: magnitudes bounded before any rescaling ------------------------------------

    static final String[] HOSTILE = {"1e5000000", "1e-5000000", "1E+2147483647", "-1E+2147483647",
        "1E-2147483647", "7E+5000000", "123456789E+100000"};

    /** body must throw IllegalStateException (prefix) within 50 ms. */
    static void fast(String prefix, Check.Body body) {
        long t = System.nanoTime();
        Check.throwsPrefix(prefix, body);
        long ms = (System.nanoTime() - t) / 1_000_000;
        Check.isTrue(ms < 50, "refused in " + ms + " ms");
    }

    static void testHugeAmountsRefusedFast() {
        for (String h : HOSTILE) {
            BigDecimal v = new BigDecimal(h);
            fast("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, v, "", ""));
            fast("amount", () -> CsUsdcBridge.Proof.claimHash(7, 1, BOB, v, wallet(3), BOB));
            fast("amount", () -> CsUsdcBridge.Amt.usdc(v));
            fast("amount", () -> CsUsdcBridge.Amt.usdcOrZero(v));
            fast("amount", () -> CsUsdcBridge.Amt.cs(v));
            fast("amount", () -> CsUsdcBridge.Amt.price(v));
            fast("amount", () -> CsUsdcBridge.Amt.units(v));
            fast("amount", () -> CsUsdcBridge.Eip712.hashClaim(7, 0, BOB, v, null, null));
            fast("amount", () -> CsUsdcBridge.MintData.of(0, wallet(3), v, BigDecimal.ZERO, "0x" + "ab".repeat(32)));
            fast("amount", () -> CsUsdcBridge.MintData.of(0, wallet(3), BigDecimal.ONE, v, "0x" + "ab".repeat(32)));
            CsUsdcBridge.Ledger l = StateBudgetTest.balances(2);
            fast("amount", () -> l.transfer(Keys.wallet(1, 0), Keys.wallet(1, 1), v));
            fast("amount", () -> l.approve(Keys.wallet(1, 0), Keys.wallet(1, 1), v));
        }
        // zero with an extreme exponent: no rescaling work either
        for (String z : new String[] {"0E+2147483647", "0E-2147483647"}) {
            BigDecimal v = new BigDecimal(z);
            long t = System.nanoTime();
            Check.eq("0.000000", CsUsdcBridge.Amt.usdcOrZero(v).toPlainString());
            Check.eq("0.000000", CsUsdcBridge.Amt.price(v).toPlainString());
            Check.isTrue((System.nanoTime() - t) / 1_000_000 < 50, "zero fast");
            fast("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, v, "", ""));
            fast("amount", () -> CsUsdcBridge.Amt.usdc(v));
        }
        // the largest uint256 of units is still provable; one unit more is not
        BigDecimal max = new BigDecimal(java.math.BigInteger.ONE.shiftLeft(256).subtract(java.math.BigInteger.ONE), 6);
        Check.eq(32, CsUsdcBridge.Proof.claimHash(7, 0, BOB, max, "", "").length);
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Proof.claimHash(7, 0, BOB, max.add(CsUsdcBridge.Amt.UNIT), "", ""));
        // trailing zeros still accepted
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Proof.claimHash(7, 0, BOB, new BigDecimal("900"), "", "")),
                CsUsdcBridge.Hex.of(CsUsdcBridge.Proof.claimHash(7, 0, BOB, new BigDecimal("900.000000000000"), "", "")));
        Check.eq("5.000000", CsUsdcBridge.Amt.usdc(new BigDecimal("5.000000000")).toPlainString());
        Check.eq("1000.000000", CsUsdcBridge.Amt.usdc(new BigDecimal("1E+3")).toPlainString());
    }

    /** Kind 1 (migration): an honest signature over a kind-1 record is never false; other data is. */
    static void testKind1RecordHonestAndFalse() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        String vault2 = "0x" + "22".repeat(20);
        BigDecimal a = new BigDecimal("900.000000");
        for (long i = 0; i < 2 * BUCKET; i++) {
            w.add(1, wallet(1), vault2, wallet(3), BOB, a, T0 + i, CsUsdcBridge.Eip712.hashClaim(i, 1, vault2, a,
                    CsUsdcBridge.Addr.credits(wallet(3)), BOB));
        }
        long late = T0 + 100 * DAY;
        long recent = BUCKET + 3;
        byte[] honest = CsUsdcBridge.Proof.claimHash(recent, 1, vault2, new BigDecimal("900"), wallet(3), BOB);
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(recent, honest, w, late, DEPTH_MS, ""), "honest kind 1, kept");
        byte[] other = CsUsdcBridge.Proof.claimHash(recent, 1, vault2, a, wallet(4), BOB);    // another creditsTo
        Check.isTrue(CsUsdcBridge.Proof.isFalse(recent, other, w, late, DEPTH_MS, ""), "kind 1, other data");
        byte[] kind0 = CsUsdcBridge.Proof.claimHash(recent, 0, vault2, a, "", "");
        Check.isTrue(CsUsdcBridge.Proof.isFalse(recent, kind0, w, late, DEPTH_MS, ""), "kind 0 over a kind-1 record");
        // compacted
        List<byte[]> l = new ArrayList<>();
        for (long i = 0; i < BUCKET; i++) {
            l.add(CsUsdcBridge.Eip712.hashClaim(i, 1, vault2, a, CsUsdcBridge.Addr.credits(wallet(3)), BOB));
        }
        byte[][] sib = WithdrawalsTest.path(l, 10);
        byte[][] parts = new byte[1 + sib.length][];
        parts[0] = l.get(10);
        System.arraycopy(sib, 0, parts, 1, sib.length);
        byte[] honest10 = CsUsdcBridge.Proof.claimHash(10, 1, vault2, a, wallet(3), BOB);
        Check.isTrue(!CsUsdcBridge.Proof.isFalse(10, honest10, w, late, DEPTH_MS, hex(parts)), "honest kind 1, compacted");
        byte[] fb = CsUsdcBridge.Proof.claimHash(10, 1, vault2, a, wallet(3), "0x" + "33".repeat(20));
        Check.isTrue(CsUsdcBridge.Proof.isFalse(10, fb, w, late, DEPTH_MS, hex(parts)), "kind 1, other fallback");
    }
}
