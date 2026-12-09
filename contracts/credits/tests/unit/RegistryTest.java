import java.math.BigDecimal;
import java.util.Arrays;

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
        Check.eq(0L, reg.signerHistory.get(signer(0)).relayerId);
        Check.eq(T0, reg.signerHistory.get(signer(0)).from);
        Check.eq(Long.MAX_VALUE, reg.signerHistory.get(signer(0)).until);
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
        Check.eq(T0 + 7 * DAY, reg.signerHistory.get(signer(0)).until);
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
        Check.isTrue(reg.current() == s);
        reg.byNodeWallet(node(2)).status = CsUsdcBridge.RS_ACTIVE;
        CsUsdcBridge.SignerSetRecord s1 = reg.recordSignerSet(T0 + 6);
        Check.eq(1L, s1.nonce);
        Check.isTrue(s1.freeze, "every later set freezes the founders (Decision 14)");
        Check.eq(Arrays.asList(signer(3), signer(2), signer(1), signer(0)), Arrays.asList(s1.signers));
        Check.isTrue(Arrays.equals(setHash(s1), s1.hash));
        Check.isTrue(reg.current() == s1);
        Check.isTrue(reg.set(0) == s);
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
        Check.eq(3, reg.olderSetHashes.size());
        Check.eq(CsUsdcBridge.Hex.of(first), reg.olderSetHashes.get(0));
        Check.isTrue(reg.set(0) == null, "set 0 kept as a hash only");
        Check.eq(3L, reg.sets.get(0).nonce);
        Check.eq((long) CsUsdcBridge.MAX_SIGNER_SETS + 2, reg.current().nonce);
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
        Check.isTrue(reg.current() == s0, "the last valid set stays current");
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
        Check.eq(T0 + 1, reg.signerHistory.get(signer(0)).until);
        Check.eq(0L, reg.signerHistory.get(signer(0)).relayerId);
        Check.eq(T0 + 1, reg.signerHistory.get(fresh).from);
        Check.isTrue(reg.inCurrent(a), "a is in set 0: a new set is due");
        Check.isTrue(!reg.inCurrent(c), "an applicant is in no set");
        CsUsdcBridge.SignerSetRecord s1 = reg.recordSignerSet(T0 + 1);
        Check.isTrue(Arrays.asList(s1.signers).contains(fresh));
        Check.isTrue(!Arrays.asList(s1.signers).contains(signer(0)));
        c.status = CsUsdcBridge.RS_EXITING;
        Check.throwsPrefix("state", () -> reg.rotate(c, evm(0x02, 0), T0 + 2));
    }

    static void testKeysPerRelayerBounded() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer a = active(reg, 0, T0);
        for (int i = 1; i < CsUsdcBridge.MAX_KEYS_PER_RELAYER; i++) {
            reg.rotate(a, evm(0x03, i), T0 + i);
        }
        Check.throwsPrefix("limit", () -> reg.rotate(a, evm(0x03, 999), T0 + 99));
        Check.eq(CsUsdcBridge.MAX_KEYS_PER_RELAYER, reg.signerHistory.size());
    }

    static void testRelayerJson() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Relayer r = add(reg, 0, T0);
        Check.eq("{\"id\":0,\"nodeWallet\":\"" + node(0) + "\",\"evmWallet\":\"" + evm(0x0e, 0) + "\",\"evmSigner\":\""
                + signer(0) + "\",\"csReturn\":\"" + node(1000) + "\",\"signatureUrl\":\"https://r0.test\","
                + "\"nodeApi\":\"r0:9090\",\"status\":\"Applied\",\"founder\":false,\"slot\":0,\"appliedAt\":" + T0
                + ",\"bondCs\":\"100000.000000\",\"bindNonce\":1,\"orphans\":0,\"divergences\":0,"
                + "\"inactiveReasons\":0,\"version\":\"v1\"}", r.json());
    }
}
