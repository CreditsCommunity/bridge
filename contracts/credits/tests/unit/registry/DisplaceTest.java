/**
 * The displacement rule (I-4): on a full list of 8 applications a new one displaces the oldest application that is 3 days
 * into its vote window, never listed by a ConditionsDay and without a passed outcome. The contract's wiring (the Bind
 * checks, the state gate) is tested on the executor (harness/registry).
 */
final class DisplaceTest {

    static final long T0 = RegistryTest.T0;
    static final long DAY = RegistryTest.DAY;
    static final long AGE = 3 * DAY;

    /** What applyRelayer does in Normal (now > 0) or Bootstrap (voteStart stays 0): check, add, displace, publish. */
    static CsUsdcRegistry.Relayer apply(CsUsdcRegistry.Registry g, int i, long now, boolean normal,
            CsUsdcRegistry.Chan end) {
        CsUsdcRegistry.Relayer out = g.checkNew(RegistryTest.node(i), RegistryTest.evm(100 + i), RegistryTest.evm(1000 + i), now);
        CsUsdcRegistry.Relayer r = g.add(RegistryTest.node(i), RegistryTest.evm(100 + i), RegistryTest.evm(1000 + i),
                RegistryTest.cs(i), "https://r" + i, "api", "1.0", RegistryTest.sig(1), RegistryTest.sig(2), now);
        if (normal) {
            r.voteStart = now;
        }
        if (out != null) {
            g.setStatus(out, CsUsdcRegistry.Registry.CANCELLED, now);
        }
        g.flush(RegistryTest.BRIDGE, end);
        g.compactDone();
        return r;
    }

    /** 8 applications (ids 0..7 of nodes 0..7), application i with voteStart T0 + i. */
    static CsUsdcRegistry.Registry full(CsUsdcRegistry.Chan end) {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < 8; i++) {
            apply(g, i, T0 + i, true, end);
        }
        return g;
    }

    static void refused(CsUsdcRegistry.Registry g, long now, String prefix) {
        long seq = g.statusSeq;
        Check.throwsPrefix(prefix, () -> g.checkNew(RegistryTest.node(20), RegistryTest.evm(120), RegistryTest.evm(1020), now));
        Check.eq(seq, g.statusSeq);
        Check.eq(8, g.count(CsUsdcRegistry.Registry.APPLIED));
    }

    static void testAllYoungerThanThreeDaysIsLimit() {
        CsUsdcRegistry.Registry g = full(RegistryTest.statuses());
        refused(g, T0 + AGE - 1, "limit");
    }

    static void testExactlyThreeDaysDisplacesOneMsBeforeDoesNot() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        refused(g, T0 + AGE - 1, "limit");
        apply(g, 20, T0 + AGE, true, end);
        Check.isTrue(g.byId(0) == null, "the oldest left");
        Check.isTrue(g.byId(1) != null && g.byId(8) != null, "one displaced, the new one in");
        Check.eq(8, g.count(CsUsdcRegistry.Registry.APPLIED));
    }

    static void testOldestFirstTiesById() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        g.byId(5).voteStart = T0 - 1;
        apply(g, 20, T0 + AGE, true, end);
        Check.isTrue(g.byId(5) == null && g.byId(0) != null, "oldest voteStart first, not the smallest id");
        g.byId(3).voteStart = T0;                                  // ties with id 0
        apply(g, 21, T0 + AGE, true, end);
        Check.isTrue(g.byId(0) == null && g.byId(3) != null, "a tie goes to the smallest id");
    }

    static void testListedOnceNeverDisplaced() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        g.markListed(new long[] {0, 1, 99});
        apply(g, 20, T0 + 400 * DAY, true, end);
        Check.isTrue(g.byId(0) != null && g.byId(1) != null && g.byId(2) == null, "listed records are protected");
        Check.isTrue(g.json(g.byId(0)).contains("\"listed\":1"), g.json(g.byId(0)));
        Check.isTrue(g.json(g.byId(3)).contains("\"listed\":0"), g.json(g.byId(3)));
    }

    static void testPassedOutcomeNeverDisplaced() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        g.byId(0).passedAt = T0 + DAY;
        apply(g, 20, T0 + 4 * DAY, true, end);
        Check.isTrue(g.byId(0) != null && g.byId(1) == null, "a passed outcome is protected");
    }

    static void testEightProtectedIsLimit() {
        CsUsdcRegistry.Registry g = full(RegistryTest.statuses());
        g.markListed(new long[] {0, 1, 2, 3});
        for (long id = 4; id < 8; id++) {
            g.byId(id).passedAt = T0 + DAY;
        }
        refused(g, T0 + 400 * DAY, "limit");
    }

    /** A check that fails on a full list displaces nobody (the Bind signatures are checked by the contract after checkNew). */
    static void testRefusedApplicationDisplacesNobody() {
        CsUsdcRegistry.Registry g = full(RegistryTest.statuses());
        long now = T0 + 4 * DAY;
        Check.throwsPrefix("address", () -> g.checkNew(RegistryTest.node(20), RegistryTest.evm(100), RegistryTest.evm(1020), now));
        CsUsdcRegistry.Relayer out = g.checkNew(RegistryTest.node(20), RegistryTest.evm(120), RegistryTest.evm(1020), now);
        Check.eq(0L, out.id);
        Check.eq(8, g.count(CsUsdcRegistry.Registry.APPLIED));
    }

    static void testDisplacedStatusPublishedAndChannelAligned() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        Check.eq(8L, g.statusSeq);
        CsUsdcRegistry.Relayer r = apply(g, 20, T0 + AGE, true, end);
        Check.eq(10L, g.statusSeq);                                 // the displaced (lower id) first, then the new one
        Check.eq(10L, end.count);
        Check.eq(10L, r.seq);
        String s = g.statusJson(RegistryTest.node(0));
        Check.isTrue(s.startsWith("{\"seq\":9,\"relayerId\":0,") && s.contains("\"status\":7,"), s);
    }

    static void testDisplacedReappliesWithKeptNonce() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = full(end);
        apply(g, 20, T0 + AGE, true, end);
        Check.eq(1L, g.applyNonce(RegistryTest.node(0)));           // a Bind signed at nonce 0 no longer passes
        CsUsdcRegistry.Relayer back = apply(g, 0, T0 + AGE + 1, true, end);      // same key and wallet: not consumed
        Check.eq(2L, back.nonce);
        Check.isTrue(g.byId(1) == null, "the next oldest left");
    }

    /** Applications of Bootstrap and AwaitingVault have no voteStart: never displaced. */
    static void testNoVoteStartNeverDisplaced() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        for (int i = 0; i < 8; i++) {
            apply(g, i, T0, false, end);
        }
        refused(g, T0 + 400 * DAY, "limit");
    }

    /** A table of 64 records with 8 applications: the displaced record's place goes to the new one. */
    static void testFullTableDisplaces() {
        CsUsdcRegistry.Chan end = RegistryTest.statuses();
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < 56; i++) {
            g.setStatus(apply(g, 100 + i, T0, true, end), CsUsdcRegistry.Registry.ACTIVE, T0);
        }
        for (int i = 0; i < 8; i++) {
            apply(g, i, T0 + i, true, end);
        }
        Check.eq(64, g.relayers.size());
        refused(g, T0 + AGE - 1, "limit");
        apply(g, 20, T0 + AGE, true, end);
        Check.eq(64, g.relayers.size());
        Check.isTrue(g.byId(56) == null, "the oldest application left");
        g.markListed(new long[] {57, 58, 59, 60, 61, 62, 63, 64});
        Check.throwsPrefix("limit", () -> g.checkNew(RegistryTest.node(21), RegistryTest.evm(121), RegistryTest.evm(1021),
                T0 + 400 * DAY));
    }
}
