import java.math.BigDecimal;
import java.util.Arrays;
import java.util.Map;

/** Relayer registry (§5.1, §5.3, Decisions 8 and 14): CsUsdcBridge.Registry driven without an executor. */
final class RegistryTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final BigDecimal BOND = new BigDecimal("100000.000000");

    static String node(int i) {
        byte[] k = new byte[32];
        Arrays.fill(k, (byte) 0x11);
        k[0] = (byte) (i >> 8);
        k[1] = (byte) i;
        return CsUsdcBridge.Base58.encode(k);
    }

    /** A Polygon address: tag byte, then i in the last two bytes. */
    static String evm(int tag, int i) {
        byte[] a = new byte[20];
        a[0] = (byte) tag;
        a[18] = (byte) (i >> 8);
        a[19] = (byte) i;
        return CsUsdcBridge.Hex.of(a);
    }

    /** Signers in reverse order of i, so the signer order differs from the id order. */
    static String signer(int i) {
        return evm(0xf0 - i, i);
    }

    static CsUsdcBridge.Relayer add(CsUsdcBridge.Registry reg, int i, long now) {
        return reg.add(node(i), evm(0x0e, i), signer(i), node(1000 + i), "https://r" + i + ".test", "r" + i + ":9090",
                "v1", BOND, now);
    }

    static CsUsdcBridge.Relayer active(CsUsdcBridge.Registry reg, int i, long now) {
        CsUsdcBridge.Relayer r = add(reg, i, now);
        r.status = CsUsdcBridge.RS_ACTIVE;
        return r;
    }

    static void testThresholdTable() {
        int[][] t = {{1, 2}, {2, 2}, {3, 2}, {4, 3}, {5, 3}, {6, 4}, {7, 4}, {12, 7}, {13, 7}, {64, 7}};
        for (int[] row : t) {
            Check.eq(row[1], CsUsdcBridge.Registry.threshold(row[0]));
        }
    }

    static void testUnpauseThreshold() {
        int[][] t = {{3, 2}, {5, 4}, {6, 4}, {7, 5}};
        for (int[] row : t) {
            Check.eq(row[1], CsUsdcBridge.Registry.unpauseThreshold(row[0]));
        }
    }

    static void testTwoThirds() {
        int[][] t = {{2, 2}, {3, 2}, {4, 3}, {5, 4}, {6, 4}, {7, 5}};
        for (int[] row : t) {
            Check.eq(row[1], CsUsdcBridge.Registry.twoThirds(row[0]));
        }
    }

    static void testAddRecordsApplicant() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r = add(reg, 0, T0);
        Check.eq(0L, r.id);
        Check.eq(0, r.slot);
        Check.eq(CsUsdcBridge.RS_APPLIED, r.status);
        Check.eq(1L, r.bindNonce);
        Check.eq(T0, r.appliedAt);
        Check.eq(BOND, r.bondCs);
        Check.eq(-1L, r.exitNonce);
        Check.eq("v1", r.firstVersion);
        Check.isTrue(reg.byNodeWallet(node(0)) == r);
        Check.isTrue(reg.bySlot(0) == r);
        Check.eq(0L, reg.signerUse(signer(0)).relayerId);
        Check.eq(T0, reg.signerUse(signer(0)).from);
        Check.eq(Long.MAX_VALUE, reg.signerUse(signer(0)).until);
        Check.eq(BOND, reg.sumBonds());
        Check.throwsPrefix("state", () -> add(reg, 0, T0));                        // already a relayer
        Check.throwsPrefix("address", () -> reg.add(node(1), evm(0x0e, 0), signer(1), node(1001), "https://x.test",
                "x:1", "v1", BOND, T0));                                               // evmWallet bound to r
        Check.throwsPrefix("address", () -> reg.add(node(1), evm(0x0e, 1), signer(0), node(1001), "https://x.test",
                "x:1", "v1", BOND, T0));                                               // signer registered (M1)
        Check.throwsPrefix("address", () -> reg.add(node(1), evm(0x0e, 1), evm(0x0e, 1), node(1001), "https://x.test",
                "x:1", "v1", BOND, T0));                                               // signer = wallet
        Check.eq(1, reg.relayers.size());
    }

    static void testSlotsReused() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = add(reg, 0, T0);
        CsUsdcBridge.Relayer b = add(reg, 1, T0);
        CsUsdcBridge.Relayer c = add(reg, 2, T0);
        Check.eq(0, a.slot);
        Check.eq(1, b.slot);
        Check.eq(2, c.slot);
        Check.throwsPrefix("state", () -> reg.compact(a, T0));                  // not terminal
        a.status = CsUsdcBridge.RS_CANCELLED;
        Check.throwsPrefix("state", () -> reg.compact(a, T0));                  // bond still held
        a.bondCs = CsUsdcBridge.Amt.ZERO;                                       // as cancelApplication does
        reg.compact(a, T0 + 7 * DAY);
        Check.isTrue(reg.byNodeWallet(node(0)) == null, "the compacted node wallet is free");
        Check.isTrue(reg.bySlot(0) == null, "slot 0 is free");
        Check.eq(T0 + 7 * DAY, reg.signerUse(signer(0)).until);
        CsUsdcBridge.Relayer d = add(reg, 3, T0 + 7 * DAY);
        Check.eq(0, d.slot);
        Check.eq(3L, d.id);
        Check.isTrue(reg.bySlot(0) == d);
        // the same node wallet and Polygon wallet may come back, never the same signer (M1)
        Check.throwsPrefix("address", () -> add(reg, 0, T0 + 8 * DAY));
        CsUsdcBridge.Relayer e = reg.add(node(0), evm(0x0e, 0), evm(0x77, 0), node(1000), "https://r0.test", "r0:1",
                "v1", BOND, T0 + 8 * DAY);
        Check.eq(3, e.slot);
        Check.eq(4L, e.id);
    }

    static void testLimits() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < CsUsdcBridge.MAX_APPLIED; i++) {
            add(reg, i, T0);
        }
        Check.throwsPrefix("limit", () -> add(reg, 100, T0));                    // 9th Applied
        for (CsUsdcBridge.Relayer r : reg.relayers.values()) {
            r.status = CsUsdcBridge.RS_ACTIVE;
        }
        for (int i = CsUsdcBridge.MAX_APPLIED; i < 64; i++) {
            active(reg, i, T0);
        }
        Check.eq(64, reg.relayers.size());
        Check.throwsPrefix("limit", () -> add(reg, 100, T0));                    // 65th non-terminal
        Check.eq(64, reg.relayers.size());
        Check.eq(-1L, reg.activeMask());
        Check.eq(64, reg.activeCount());
    }

    static void testMasksFollowStatus() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        CsUsdcBridge.Relayer b = add(reg, 1, T0);
        CsUsdcBridge.Relayer c = active(reg, 2, T0);
        Check.eq(0b101L, reg.activeMask());
        Check.eq(0b010L, reg.mask(CsUsdcBridge.RS_APPLIED));
        Check.eq(2, reg.activeCount());
        c.status = CsUsdcBridge.RS_INACTIVE;
        Check.eq(0b001L, reg.activeMask());
        Check.eq(1, reg.activeCount());
        Check.isTrue(a.slot == 0 && b.slot == 1);
    }

    static String[] nodeWallets(CsUsdcBridge.SignerSetRecord s) {
        return s.nodeWallets;
    }

    static byte[] setHash(CsUsdcBridge.SignerSetRecord s) {
        byte[][] nw = new byte[s.nodeWallets.length][];
        for (int i = 0; i < nw.length; i++) {
            nw[i] = CsUsdcBridge.Addr.credits(s.nodeWallets[i]);
        }
        return CsUsdcBridge.Eip712.hashSignerSet(s.nonce, s.signers, nw, s.evmWallets, new String[0], s.freeze);
    }

    static void testSignerSetSortedBySigner() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0, T0);
        active(reg, 1, T0);
        add(reg, 2, T0);                                                        // Applied: not a member
        active(reg, 3, T0);
        CsUsdcBridge.SignerSetRecord s = reg.recordSignerSet(T0 + 5);
        Check.eq(0L, s.nonce);
        Check.eq(Arrays.asList(signer(3), signer(1), signer(0)), Arrays.asList(s.signers));
        Check.eq(Arrays.asList(node(3), node(1), node(0)), Arrays.asList(s.nodeWallets));
        Check.eq(Arrays.asList(evm(0x0e, 3), evm(0x0e, 1), evm(0x0e, 0)), Arrays.asList(s.evmWallets));
        Check.isTrue(!s.freeze, "set 0 does not freeze the founders (Decision 14)");
        Check.eq(T0 + 5, s.recordedAt);
        Check.isTrue(Arrays.equals(setHash(s), s.hash), "hash = hashSignerSet of the parallel arrays");
        Check.eq(s.json(), reg.current().json());
        reg.byNodeWallet(node(2)).status = CsUsdcBridge.RS_ACTIVE;
        CsUsdcBridge.SignerSetRecord s1 = reg.recordSignerSet(T0 + 6);
        Check.eq(1L, s1.nonce);
        Check.isTrue(s1.freeze, "every later set freezes the founders (Decision 14)");
        Check.eq(Arrays.asList(signer(3), signer(2), signer(1), signer(0)), Arrays.asList(s1.signers));
        Check.isTrue(Arrays.equals(setHash(s1), s1.hash));
        Check.eq(s1.json(), reg.current().json());
        Check.eq(s.json(), reg.set(0).json());
        Check.isTrue(reg.set(2) == null);
        Check.isTrue(reg.inCurrent(reg.byNodeWallet(node(2))));
        reg.checkVoluntaryLeave(reg.byNodeWallet(node(2)), T0 + 7);              // 4 → 3: allowed
    }

    static void testOldSetsKeptAsHashes() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0, T0);
        active(reg, 1, T0);
        byte[] first = reg.recordSignerSet(T0).hash;
        for (int i = 1; i < CsUsdcBridge.MAX_SIGNER_SETS + 3; i++) {
            reg.recordSignerSet(T0 + i);
        }
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, reg.sets.size());
        Check.eq(3, reg.olderSetHashCount());
        Check.eq(CsUsdcBridge.Hex.of(first), reg.olderSetHash(0));
        Check.isTrue(reg.set(0) == null, "set 0 kept as a hash only");
        Check.eq(3L, reg.sets.get(0).nonce);
        Check.eq((long) CsUsdcBridge.MAX_SIGNER_SETS + 2, reg.current().nonce);
    }

    /**
     * D24 packed sets: members are slots of a pool; slots of sets dropped from the kept window are
     * reused, so the pool stays near the distinct members of the kept sets; every kept view
     * rebuilds the same strings and hash.
     */
    static void testSetMemberPoolReusesSlots() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        CsUsdcBridge.Relayer b = active(reg, 1, T0);
        active(reg, 2, T0);
        reg.recordSignerSet(T0);
        int rotations = CsUsdcBridge.MAX_KEYS_PER_RELAYER - 1;
        for (int i = 1; i <= rotations; i++) {
            reg.rotate(a, evm(0x07, i), T0 + i);
            reg.recordSignerSet(T0 + i);
        }
        for (int i = 0; i < 2 * CsUsdcBridge.MAX_SIGNER_SETS; i++) {
            reg.recordSignerSet(T0 + 100 + i);       // same members: no new slot
        }
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, reg.setCount());
        Check.isTrue(reg.poolRefs.length <= 3 + rotations, "pool bounded by the distinct members ever kept");
        int used = 0;
        for (int r : reg.poolRefs) {
            used += r > 0 ? 1 : 0;
        }
        Check.eq(3, used);                           // only the current members are still referenced
        long first = reg.current().nonce - CsUsdcBridge.MAX_SIGNER_SETS + 1;
        for (long n = first; n <= reg.current().nonce; n++) {
            CsUsdcBridge.SignerSetRecord s = reg.set(n);
            Check.isTrue(Arrays.equals(setHash(s), s.hash), "view of set " + n + " re-hashes");
            Check.isTrue(Arrays.asList(s.signers).contains(a.evmSigner));
            Check.isTrue(Arrays.asList(s.nodeWallets).contains(node(1)));
        }
        Check.eq(rotations + 1 + 2 * CsUsdcBridge.MAX_SIGNER_SETS - CsUsdcBridge.MAX_SIGNER_SETS,
                reg.olderSetHashCount());
        // a new member after the old slots were freed takes the lowest free slot
        int before = reg.poolRefs.length;
        reg.rotate(b, evm(0x08, 0), T0 + 1000);
        reg.recordSignerSet(T0 + 1000);
        Check.eq(before, reg.poolRefs.length);
        reg.resetSets();
        Check.eq(0, reg.setCount());
        Check.eq(0, reg.poolRefs.length);
        Check.eq(0, reg.olderSetHashCount());
    }

    static void testNoSignerSetBelowTwo() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        CsUsdcBridge.Relayer b = active(reg, 1, T0);
        CsUsdcBridge.SignerSetRecord s0 = reg.recordSignerSet(T0);
        Check.eq(0L, s0.nonce);
        Check.throwsPrefix("state", () -> reg.checkVoluntaryLeave(a, T0));     // F5: would leave 1 member
        Check.throwsPrefix("state", () -> reg.checkVoluntaryLeave(b, T0));
        // an involuntary removal changes the status but records no set
        b.status = CsUsdcBridge.RS_INACTIVE;
        b.inactiveReasons = CsUsdcBridge.IR_PARTICIPATION;
        b.inactiveSince = T0 + DAY;
        Check.isTrue(reg.recordSignerSet(T0 + DAY) == null, "no set with 1 member");
        Check.isTrue(reg.current().nonce == s0.nonce && Arrays.equals(reg.current().hash, s0.hash),
                "the last valid set stays current");
        Check.eq(1, reg.sets.size());
        Check.eq(-1L, b.exitNonce);
        // back to 2 members: the next nonce, which is b's exitNonce
        CsUsdcBridge.Relayer c = active(reg, 2, T0 + 2 * DAY);
        Check.throwsPrefix("state", () -> reg.checkVoluntaryLeave(c, T0 + 2 * DAY));   // a and c: 2 members
        CsUsdcBridge.SignerSetRecord s1 = reg.recordSignerSet(T0 + 2 * DAY);
        Check.eq(1L, s1.nonce);
        Check.eq(1L, b.exitNonce);
        Check.eq(-1L, a.exitNonce);
        Check.eq(-1L, c.exitNonce);
        Check.eq(Arrays.asList(signer(2), signer(0)), Arrays.asList(s1.signers));
    }

    static void testDivergentStaysMemberSevenDays() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 0, T0);
        active(reg, 1, T0);
        CsUsdcBridge.Relayer c = active(reg, 2, T0);
        c.status = CsUsdcBridge.RS_INACTIVE;
        c.inactiveReasons = CsUsdcBridge.IR_DIVERGENCE;
        c.divergentSince = T0;
        Check.isTrue(reg.isMember(c, T0 + 7 * DAY - 1), "inactive for divergence < 7 days: still a member (§7.7)");
        Check.isTrue(!reg.isMember(c, T0 + 7 * DAY));
        c.inactiveReasons = CsUsdcBridge.IR_DIVERGENCE | CsUsdcBridge.IR_ORPHANS;
        Check.isTrue(!reg.isMember(c, T0 + DAY), "another reason too: out");
    }

    static void testRotateSigner() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        active(reg, 1, T0);
        CsUsdcBridge.Relayer c = add(reg, 2, T0);
        reg.recordSignerSet(T0);
        String fresh = evm(0x01, 0);
        Check.throwsPrefix("address", () -> reg.rotate(a, signer(1), T0 + 1));   // registered before (M1)
        Check.throwsPrefix("address", () -> reg.rotate(a, signer(0), T0 + 1));   // its own current key
        Check.throwsPrefix("address", () -> reg.rotate(a, a.evmWallet, T0 + 1)); // = evmWallet
        reg.rotate(a, fresh, T0 + 1);
        Check.eq(fresh, a.evmSigner);
        Check.eq(T0 + 1, reg.signerUse(signer(0)).until);
        Check.eq(0L, reg.signerUse(signer(0)).relayerId);
        Check.eq(T0 + 1, reg.signerUse(fresh).from);
        Check.isTrue(reg.inCurrent(a), "a is in set 0: a new set is due");
        Check.isTrue(!reg.inCurrent(c), "an applicant is in no set");
        CsUsdcBridge.SignerSetRecord s1 = reg.recordSignerSet(T0 + 1);
        Check.isTrue(Arrays.asList(s1.signers).contains(fresh));
        Check.isTrue(!Arrays.asList(s1.signers).contains(signer(0)));
        Check.throwsPrefix("state", () -> reg.rotate(c, evm(0x02, 0), T0 + 2));  // Applied: no rotation
        c.status = CsUsdcBridge.RS_EXITING;
        Check.throwsPrefix("state", () -> reg.rotate(c, evm(0x02, 0), T0 + 2));
        Check.eq(signer(2), c.evmSigner);
        Check.isTrue(!reg.hasSigner(evm(0x02, 0)), "a refused rotation registers nothing");
    }

    /** Fix 4: in the current set, a rotation that cannot record a new set (members < 2) is refused. */
    static void testRotateRefusedWithoutRecordableSet() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        CsUsdcBridge.Relayer b = active(reg, 1, T0);
        reg.recordSignerSet(T0);
        b.status = CsUsdcBridge.RS_INACTIVE;                                   // involuntary: members {a}
        b.inactiveReasons = CsUsdcBridge.IR_PARTICIPATION;
        String fresh = evm(0x05, 0);
        Check.throwsPrefix("state", () -> reg.rotate(a, fresh, T0 + 1));
        Check.eq(signer(0), a.evmSigner);
        Check.eq(Long.MAX_VALUE, reg.signerUse(signer(0)).until);
        Check.isTrue(!reg.hasSigner(fresh));
        Check.eq(1, a.keys);
        // b (in the current set, not a member) may not rotate either: the set cannot be recorded
        Check.throwsPrefix("state", () -> reg.rotate(b, evm(0x05, 1), T0 + 1));
        active(reg, 2, T0 + 2);                                                // members {a, c}: recordable
        reg.rotate(a, fresh, T0 + 3);
        Check.eq(fresh, a.evmSigner);
    }

    static void testKeysPerRelayerBounded() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        active(reg, 1, T0);
        for (int i = 1; i < CsUsdcBridge.MAX_KEYS_PER_RELAYER; i++) {
            reg.rotate(a, evm(0x03, i), T0 + i);
        }
        Check.throwsPrefix("limit", () -> reg.rotate(a, evm(0x03, 999), T0 + 99));
        Check.eq(CsUsdcBridge.MAX_KEYS_PER_RELAYER + 1, reg.signerCount());   // + the second relayer's
    }

    // ---- Bind signatures against testvectors/bind.json (chain 80002, K1 wallet, K2/K3 signers) -----

    static final long CHAIN = 80002L;

    static Map<String, Object> vector(String name) {
        for (Object o : TestJson.list(TestJson.vectors("bind.json").get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            if (name.equals(v.get("name"))) {
                return v;
            }
        }
        throw new AssertionError("no vector " + name);
    }

    static String msg(Map<String, Object> v, String field) {
        return (String) TestJson.obj(v.get("message")).get(field);
    }

    static String b58(String hex32) {
        return CsUsdcBridge.Base58.encode(CryptoTest.h(hex32));
    }

    static String sig(Map<String, Object> v, String key) {
        for (Object o : TestJson.list(v.get("signatures"))) {
            Map<String, Object> sg = TestJson.obj(o);
            if (key.equals(sg.get("key"))) {
                return (String) sg.get("sig");
            }
        }
        throw new AssertionError("no signature by " + key);
    }

    /** Fix 1: the signer's proof of possession is mandatory (applyRelayer, rotateSigner). */
    static void testSignerSigMandatory() {
        Map<String, Object> v = vector("bind-apply");
        String node = b58(msg(v, "nodeWallet"));
        String ret = b58(msg(v, "csReturn"));
        String contract = b58(msg(v, "creditsContract"));
        String wallet = msg(v, "evmWallet");
        String signer = msg(v, "evmSigner");
        String ws = sig(v, "K1");
        String ss = sig(v, "K2");
        CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 0L, ws, ss);
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 0L,
                ws, null));
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 0L,
                ws, ""));
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 0L,
                ws, ws));                                                       // the wallet's, not the signer's
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 0L,
                null, ss));
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, wallet, signer, ret, 1L,
                ws, ss));                                                       // another nonce
        CsUsdcBridge.Bind.verifyWallet(CHAIN, contract, node, wallet, signer, ret, 0L, ws);
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verifyWallet(CHAIN, contract, node, wallet, signer,
                ret, 0L, ss));
    }

    /**
     * Fix 2: a node wallet's nonce survives compaction. Apply (nonce 0), rotate (nonce 1), Leave
     * signed at 2; the record is compacted; the reapplication signs the floor 3, so the old Leave
     * at 2 and the old Binds never pass again.
     */
    static void testNonceFloorAcrossCompaction() {
        Map<String, Object> apply = vector("bind-apply");
        Map<String, Object> rotate = vector("bind-rotate");
        Map<String, Object> leave = vector("leave");
        String node = b58(msg(apply, "nodeWallet"));
        String ret = b58(msg(apply, "csReturn"));
        String contract = b58(msg(apply, "creditsContract"));
        String k1 = msg(apply, "evmWallet");
        String k2 = msg(apply, "evmSigner");
        String k3 = msg(rotate, "evmSigner");
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        active(reg, 1, T0);                                                     // a second member
        Check.eq(0L, reg.applyNonce(node));
        CsUsdcBridge.Bind.verify(CHAIN, contract, node, k1, k2, ret, reg.applyNonce(node), sig(apply, "K1"),
                sig(apply, "K2"));
        CsUsdcBridge.Relayer r = reg.add(node, k1, k2, ret, "https://v.test", "v:1", "v1", BOND, T0);
        Check.eq(1L, r.bindNonce);
        r.status = CsUsdcBridge.RS_ACTIVE;
        active(reg, 2, T0);
        CsUsdcBridge.Bind.verify(CHAIN, contract, node, k1, k3, ret, r.bindNonce, sig(rotate, "K1"), sig(rotate, "K3"));
        reg.rotate(r, k3, T0 + 1);
        r.bindNonce++;
        Check.eq(2L, r.bindNonce);
        CsUsdcBridge.Bind.verifyLeave(CHAIN, contract, node, k1, r.bindNonce, sig(leave, "K1"));   // the leave at 2
        r.bindNonce++;                                                          // as leave does (Task 9)
        r.status = CsUsdcBridge.RS_EXITED;
        r.bondCs = CsUsdcBridge.Amt.ZERO;
        reg.compact(r, T0 + 40 * DAY);
        Check.eq(3L, (long) reg.nonceFloor(node));
        Check.eq(3L, reg.applyNonce(node));
        // the old apply signature (nonce 0) is dead (and its signer is in the history anyway)
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verify(CHAIN, contract, node, k1, k2, ret,
                reg.applyNonce(node), sig(apply, "K1"), sig(apply, "K2")));
        CsUsdcBridge.Relayer again = reg.add(node, k1, evm(0x09, 0), ret, "https://v.test", "v:1", "v1", BOND,
                T0 + 41 * DAY);
        Check.eq(4L, again.bindNonce);                                          // signed 3, continues from it
        Check.isTrue(reg.nonceFloor(node) == null, "the record holds the nonce again");
        Check.throwsPrefix("signature", () -> CsUsdcBridge.Bind.verifyLeave(CHAIN, contract, node, k1,
                again.bindNonce, sig(leave, "K1")));                           // old Leave at 2 refused
        again.bindNonce = 2L;                                                   // (without the floor it would pass)
        CsUsdcBridge.Bind.verifyLeave(CHAIN, contract, node, k1, again.bindNonce, sig(leave, "K1"));
    }

    static void testRelayerJson() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r = add(reg, 0, T0);
        Check.eq("{\"id\":0,\"nodeWallet\":\"" + node(0) + "\",\"evmWallet\":\"" + evm(0x0e, 0) + "\",\"evmSigner\":\""
                + signer(0) + "\",\"csReturn\":\"" + node(1000) + "\",\"signatureUrl\":\"https://r0.test\","
                + "\"nodeApi\":\"r0:9090\",\"status\":\"Applied\",\"founder\":false,\"slot\":0,\"appliedAt\":" + T0
                + ",\"bondCs\":\"100000.000000\",\"bindNonce\":1,\"orphans\":0,\"divergences\":0,"
                + "\"inactiveReasons\":0,\"version\":\"v1\"}", r.json(T0));
    }
}
