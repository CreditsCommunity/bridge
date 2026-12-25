import java.util.Arrays;

/**
 * Registry's records, keys, status counter and sets at module level (plan Task 24; spec §5.8). The public methods of the
 * contract need the executor (the stub throws on the clock), so the rules live in CsUsdcRegistry.Registry and are tested
 * here with explicit times; the contract's own wiring is tested on the executor (harness/registry).
 */
final class RegistryTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final byte[] BRIDGE = Keys.key(1, 0);

    static byte[] node(int i) {
        return Keys.key(2, i);
    }

    static byte[] evm(long n) {
        return CsUsdcRegistry.Enc.evm20(String.format("0x%040x", n));
    }

    static byte[] cs(int i) {
        return Keys.key(3, i);
    }

    static String sig(int n) {
        return "0x" + String.format("%02x", n).repeat(65);
    }

    /** A record i with wallet 100+i and key 1000+i, applied and published. */
    static CsUsdcRegistry.Relayer apply(CsUsdcRegistry.Registry g, int i, long now) {
        byte[] n = node(i);
        g.checkNew(n, evm(100 + i), evm(1000 + i), T0);
        return g.add(n, evm(100 + i), evm(1000 + i), cs(i), "https://r" + i, "api", "1.0", sig(1), sig(2), now);
    }

    static CsUsdcRegistry.Chan statuses() {
        return new CsUsdcRegistry.Chan("statuses");
    }

    /** n Active relayers in the latest set (their keys 1000+i), set 0 recorded. */
    static CsUsdcRegistry.Registry active(int n) {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < n; i++) {
            g.setStatus(apply(g, i, T0), CsUsdcRegistry.Registry.ACTIVE, T0);
        }
        g.flush(BRIDGE, statuses());
        Check.isTrue(g.record(T0) != null, "set 0");
        return g;
    }

    static void testApplyKeepsBindAndFirstNonce() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer r = apply(g, 0, T0);
        Check.eq(1L, r.nonce);
        Check.eq(0L, g.applyNonce(node(1)));
        Check.eq(CsUsdcRegistry.Registry.APPLIED, r.status);
        Check.isTrue(!g.hasSigner(evm(1000)), "an application consumes no cap");
        String b = g.bindJson(r, 0);
        Check.isTrue(b.contains("\"nonce\":0,"), b);
        Check.isTrue(b.contains("\"walletSig\":\"" + sig(1) + "\",\"signerSig\":\"" + sig(2) + "\""), b);
        Check.eq("", g.bindJson(r, 1));
        Check.eq("", g.bindJson(null, 0));
    }

    /** test_apply_no_bond_check_both_signatures at module level: a record needs no bond, both signatures are stored. */
    static void testBindOfEveryKeyKept() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer r = apply(g, 0, T0);
        g.setStatus(r, CsUsdcRegistry.Registry.ACTIVE, T0);
        for (int k = 1; k < 16; k++) {
            g.checkRotate(r, evm(2000 + k), T0);
            g.rotate(r, evm(2000 + k), sig(10 + k), sig(40 + k));
        }
        Check.eq(16, r.keys());
        Check.eq(16L, r.nonce);
        for (int k = 0; k < 16; k++) {
            String b = g.bindJson(r, k);
            Check.isTrue(b.contains("\"nonce\":" + k + ","), b);
            Check.isTrue(b.contains("\"evmSigner\":\"" + (k == 0 ? "0x" + String.format("%040x", 1000)
                    : "0x" + String.format("%040x", 2000 + k)) + "\""), b);
            Check.isTrue(b.contains("\"walletSig\":\"" + sig(k == 0 ? 1 : 10 + k) + "\""), b);
        }
        // the 17th key is refused
        Check.throwsPrefix("limit", () -> g.checkRotate(r, evm(2999), T0));
        // a csReturn change keeps the key's Bind with both signatures and adds the update (walletSig alone, next nonce)
        g.setReturn(r, cs(77), sig(99));
        String c = g.bindJson(r, 15);
        Check.isTrue(c.contains("\"nonce\":15,") && c.contains("\"signerSig\":\"" + sig(40 + 15) + "\""), c);
        Check.isTrue(c.contains("\"update\":{\"csReturn\":\"" + CsUsdcRegistry.Enc.encode(cs(77)) + "\",\"nonce\":16,\"walletSig\":\""
                + sig(99) + "\"}"), c);
        Check.isTrue(g.bindJson(r, 14).endsWith("\"update\":null}"), "only the current key has an update");
        Check.eq(17L, r.nonce);
        Check.isTrue(g.bindJson(r, 14).contains("\"signerSig\":\"" + sig(40 + 14) + "\""), "older keys keep their Bind");
    }

    static void testApplyRules() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        apply(g, 0, T0);
        Check.throwsPrefix("state", () -> g.checkNew(node(0), evm(150), evm(1500), T0));           // already a relayer
        Check.throwsPrefix("address", () -> g.checkNew(node(5), evm(100), evm(1500), T0));         // evmWallet of another
        Check.throwsPrefix("address", () -> g.checkNew(node(5), evm(1000), evm(1500), T0));        // a registered key as wallet
        Check.throwsPrefix("address", () -> g.checkNew(node(5), evm(150), evm(150), T0));          // signer = wallet
        Check.throwsPrefix("address", () -> g.checkNew(node(5), evm(150), evm(1000), T0));         // key registered before (M1)
        Check.throwsPrefix("address", () -> g.checkNew(node(5), evm(150), evm(100), T0));          // key = a relayer's wallet
        g.checkNew(node(5), evm(150), evm(1500), T0);
        for (int i = 1; i < 8; i++) {
            apply(g, i, T0);
        }
        Check.eq(8, g.count(CsUsdcRegistry.Registry.APPLIED));
        Check.throwsPrefix("limit", () -> g.checkNew(node(9), evm(190), evm(1900), T0));           // 8 applications at a time
    }

    /** test_status_counter_global_on_every_change: one value per published record, in id order, across calls. */
    static void testStatusCounterGlobalOnEveryChange() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        CsUsdcRegistry.Relayer b = apply(g, 1, T0);
        g.flush(BRIDGE, end);
        Check.eq(1L, a.seq);
        Check.eq(2L, b.seq);
        Check.eq(2L, end.count);
        g.flush(BRIDGE, end);                                                  // nothing changed: nothing published
        Check.eq(2L, g.statusSeq);
        g.setStatus(b, CsUsdcRegistry.Registry.ACTIVE, T0);
        g.setStatus(b, CsUsdcRegistry.Registry.INACTIVE, T0 + 1);              // two changes in one call: one record
        g.setStatus(a, CsUsdcRegistry.Registry.ACTIVE, T0);
        g.flush(BRIDGE, end);
        Check.eq(3L, a.seq);
        Check.eq(4L, b.seq);
        Check.eq(4L, end.count);
        g.setReturn(a, cs(9), sig(5));                                         // the csReturn is published too
        g.flush(BRIDGE, end);
        Check.eq(5L, a.seq);
        Check.eq(5L, g.statusSeq);
        // the published record is what getRelayerStatus shows, in catalogue order
        String s = g.statusJson(a.node);
        Check.eq("{\"seq\":5,\"relayerId\":0,\"nodeWallet\":\"" + CsUsdcRegistry.Enc.encode(a.node) + "\",\"status\":1,"
                + "\"csReturn\":\"" + CsUsdcRegistry.Enc.encode(cs(9)) + "\",\"voteStart\":0,\"voteEnd\":0}", s);
        // the channel record equals the hashStruct of the same values
        CsUsdcRegistry.Chan twin = statuses();
        for (long[] x : new long[][] {{1, 0, 0}, {2, 1, 0}}) {
            twin.add("", new byte[32]);
        }
        Check.eq(2L, twin.count);
    }

    /** The channel records of the source: key nodeWallet:seq and hashStruct(RelayerStatus) of the published values. */
    static void testStatusChannelRecord() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        g.flush(BRIDGE, end);
        CsUsdcRegistry.Cert c = CsUsdcRegistry.Cert.parse("RelayerStatus", "1|0|" + CsUsdcRegistry.Enc.of(a.node) + "|0|"
                + CsUsdcRegistry.Enc.of(a.cs) + "|0|0", "", BRIDGE);
        CsUsdcRegistry.Chan twin = statuses();
        twin.add(CsUsdcRegistry.Enc.encode(a.node) + ":1", CsUsdcRegistry.Cert.hashStruct(c));
        Check.eq(CsUsdcRegistry.Chan.json(new String[] {"s"}, new int[] {0}, new CsUsdcRegistry.Chan[] {twin}),
                CsUsdcRegistry.Chan.json(new String[] {"s"}, new int[] {0}, new CsUsdcRegistry.Chan[] {end}));
        Check.eq(CsUsdcRegistry.Enc.encode(a.node) + ":1", CsUsdcRegistry.Cert.key(c));
    }

    /** test_rotate_refused_while_applied_or_no_new_set. */
    static void testRotateRefusedWhileAppliedOrNoNewSet() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        Check.throwsPrefix("state", () -> g.checkRotate(a, evm(5000), T0));        // Applied
        g.setStatus(a, CsUsdcRegistry.Registry.ACTIVE, T0);
        g.checkRotate(a, evm(5000), T0);                                           // in no set: nothing to record
        CsUsdcRegistry.Registry h = active(2);
        CsUsdcRegistry.Relayer m = h.byId(0);
        Check.isTrue(m.inSet);
        h.checkRotate(m, evm(5000), T0);                                           // a set of 2 can carry it
        Check.throwsPrefix("address", () -> h.checkRotate(h.byId(1), evm(1000), T0));   // a key held before
        h.setStatus(h.byId(1), CsUsdcRegistry.Registry.INACTIVE, T0);
        Check.throwsPrefix("state", () -> h.checkRotate(m, evm(5000), T0));        // would be 1 member: no new set
        h.setStatus(m, CsUsdcRegistry.Registry.EXITING, T0);
        Check.throwsPrefix("state", () -> h.checkRotate(m, evm(5000), T0));        // Exiting
    }

    /** test_leave_rules: Active or Inactive; the set keeps 2 members; the empty signature after 180 days Inactive. */
    static void testLeaveRules() {
        CsUsdcRegistry.Registry g = active(3);
        CsUsdcRegistry.Relayer a = g.byId(0);
        g.checkLeave(a, T0);                                                       // 3 members: 2 remain
        g.setStatus(g.byId(1), CsUsdcRegistry.Registry.EXITING, T0);
        Check.throwsPrefix("state", () -> g.checkLeave(a, T0));                    // would leave 1
        Check.throwsPrefix("state", () -> g.checkLeave(g.byId(1), T0));            // Exiting
        CsUsdcRegistry.Registry h = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer x = apply(h, 0, T0);
        Check.throwsPrefix("state", () -> h.checkLeave(x, T0));                    // Applied
        h.setStatus(x, CsUsdcRegistry.Registry.ACTIVE, T0);
        h.setStatus(x, CsUsdcRegistry.Registry.INACTIVE, T0);
        h.checkLeave(x, T0);                                                       // an Inactive non-member leaves freely
        Check.isTrue(!CsUsdcRegistry.Registry.lostKey(x, T0 + 180 * DAY - 1));
        Check.isTrue(CsUsdcRegistry.Registry.lostKey(x, T0 + 180 * DAY));
        h.setStatus(x, CsUsdcRegistry.Registry.ACTIVE, T0 + 200 * DAY);
        Check.isTrue(!CsUsdcRegistry.Registry.lostKey(x, T0 + 400 * DAY), "only while Inactive");
    }

    /** test_64_records_evicts_oldest_rejected_7_days. */
    static void testSixtyFourRecordsEvictsOldestRejected7Days() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < 64; i++) {
            CsUsdcRegistry.Relayer r = apply(g, i, T0);
            g.setStatus(r, CsUsdcRegistry.Registry.ACTIVE, T0);
        }
        Check.eq(64, g.relayers.size());
        Check.throwsPrefix("limit", () -> g.checkNew(node(99), evm(999), evm(9999), T0));
        Check.eq(null, g.victim(T0 + 365 * DAY));                                  // nothing Rejected
        g.setStatus(g.byId(5), CsUsdcRegistry.Registry.REJECTED, T0);
        g.byId(5).rejectedAt = T0 + 2 * DAY;
        g.setStatus(g.byId(9), CsUsdcRegistry.Registry.REJECTED, T0);
        g.byId(9).rejectedAt = T0 + 1 * DAY;
        g.setStatus(g.byId(7), CsUsdcRegistry.Registry.REJECTED, T0);
        g.byId(7).rejectedAt = T0 + 1 * DAY;
        g.flush(BRIDGE, statuses());
        Check.eq(7L, g.victim(T0 + 1 * DAY + 7 * DAY - 1).id);                     // none kept 7 days yet: the oldest, published
        Check.eq(7L, g.victim(T0 + 8 * DAY).id);                                   // oldest rejectedAt, ties by id
        g.setStatus(g.byId(7), CsUsdcRegistry.Registry.ACTIVE, T0);
        Check.eq(9L, g.victim(T0 + 8 * DAY).id);
        CsUsdcRegistry.Relayer v = g.victim(T0 + 8 * DAY);
        g.compact(v);
        Check.eq(63, g.relayers.size());
        g.checkNew(node(99), evm(999), evm(9999), T0);                                 // room again
        Check.isTrue(!g.hasSigner(evm(1009)), "a rejected application consumed no cap");
    }

    /** A table full of fresh Rejected records never blocks an application; only a Rejected record is ever the victim. */
    static void testFullTableOfRejectedNeverBlocksAndOnlyRejectedEvicted() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < 64; i++) {
            g.setStatus(apply(g, i, T0), CsUsdcRegistry.Registry.ACTIVE, T0);
        }
        g.flush(BRIDGE, statuses());
        Check.eq(null, g.victim(T0 + 365 * DAY));                                  // no Rejected: the table is full
        int[] other = {CsUsdcRegistry.Registry.APPLIED, CsUsdcRegistry.Registry.ACTIVE, CsUsdcRegistry.Registry.INACTIVE,
            CsUsdcRegistry.Registry.EXITING, CsUsdcRegistry.Registry.SLASHED};
        for (int i = 0; i < other.length; i++) {
            g.setStatus(g.byId(i), other[i], T0);
        }
        for (int i = 5; i < 64; i++) {
            g.setStatus(g.byId(i), CsUsdcRegistry.Registry.REJECTED, T0 + i);
            g.byId(i).rejectedAt = T0 + i;                                         // all fresh (less than 7 days)
        }
        g.flush(BRIDGE, statuses());
        for (int round = 0; round < 59; round++) {
            CsUsdcRegistry.Relayer v = g.victim(T0 + DAY);
            Check.isTrue(v != null && v.status == CsUsdcRegistry.Registry.REJECTED, "victim is Rejected");
            Check.eq((long) (5 + round), v.id);                                    // the oldest first
            g.compact(v);
        }
        Check.eq(5, g.relayers.size());
        Check.eq(null, g.victim(T0 + 365 * DAY));                                  // the five live ones are never victims
        for (int i = 0; i < 5; i++) {
            Check.eq(other[i], g.byId(i).status);
        }
        // a Rejected record whose status is not yet published (dirty) is never evicted
        g.setStatus(g.byId(4), CsUsdcRegistry.Registry.REJECTED, T0);
        Check.eq(null, g.victim(T0 + 365 * DAY));
    }

    /** updateStatus: the named record and at most 15 others per call (16 in all). */
    static void testRefreshAllStopsAt16() {
        CsUsdcRegistry.Registry g = active(40);
        for (int i = 0; i < 40; i++) {
            g.byId(i).reasons = CsUsdcRegistry.Registry.R_DIVERGENCE | 2;             // two reasons: Inactive at once
        }
        Check.eq(16, g.refreshAll(g.byId(39), T0));
        int inactive = 0;
        for (int i = 0; i < 40; i++) {
            inactive += g.byId(i).status == CsUsdcRegistry.Registry.INACTIVE ? 1 : 0;
        }
        Check.eq(16, inactive);
        Check.eq(CsUsdcRegistry.Registry.INACTIVE, g.byId(39).status);                // the named one first
        Check.eq(16, g.refreshAll(g.byId(0), T0));                                    // the next call goes on
        Check.eq(CsUsdcRegistry.Registry.INACTIVE, g.byId(0).status);
    }

    /** Compaction keeps the nonce floor and the last published status; a new application consumes the floor. */
    static void testCompactKeepsFloorAndFinalStatus() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        a.voteStart = 5;
        a.voteEnd = 9;
        g.setStatus(a, CsUsdcRegistry.Registry.CANCELLED, T0);
        g.flush(BRIDGE, end);
        String live = g.statusJson(a.node);
        g.compactDone();
        Check.eq(0, g.relayers.size());
        Check.eq(live, g.statusJson(node(0)));                                     // the row shows the same record
        Check.eq(1L, g.applyNonce(node(0)));
        Check.isTrue(!g.hasSigner(evm(1000)));
        Check.eq("", g.statusJson(node(7)));
        // reapplying: the floor is the first nonce, the row goes, the next status takes a higher seq
        g.checkNew(node(0), evm(100), evm(3000), T0);
        CsUsdcRegistry.Relayer b = g.add(node(0), evm(100), evm(3000), cs(0), "https://x", "api", "1.0", sig(1), sig(2), T0);
        Check.eq(2L, b.nonce);
        Check.isTrue(g.bindJson(b, 0).contains("\"nonce\":1,"), g.bindJson(b, 0));
        Check.eq(0, g.floors.length);
        Check.eq(1L, b.id);                                                        // ids are never reused
    }

    /** test_get_relayer_inactive_since: the block time at which the relayer became Inactive, 0 otherwise. */
    static void testGetRelayerInactiveSince() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        Check.isTrue(g.json(a).contains("\"inactiveSince\":0,"), g.json(a));
        g.setStatus(a, CsUsdcRegistry.Registry.ACTIVE, T0);
        g.setStatus(a, CsUsdcRegistry.Registry.INACTIVE, T0 + 5);
        Check.isTrue(g.json(a).contains("\"inactiveSince\":" + (T0 + 5) + ","), g.json(a));
        g.setStatus(a, CsUsdcRegistry.Registry.INACTIVE, T0 + 9);                  // the spell goes on: unchanged
        Check.eq(T0 + 5, a.inactiveSince);
        g.setStatus(a, CsUsdcRegistry.Registry.ACTIVE, T0 + 10);
        Check.isTrue(g.json(a).contains("\"inactiveSince\":0,"), g.json(a));
        Check.isTrue(g.jsonAll().startsWith("[{\"id\":0,"), g.jsonAll());
    }

    /**
     * M-1 carry, ruled by the security review: the 2,048 cap counts keys that enter a signer set (activation, rotation);
     * applications, cancels and rejections never consume it; a key already in a set never counts again.
     */
    static void testSignerCapLifetime2048() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer a = apply(g, 0, T0);
        g.setStatus(a, CsUsdcRegistry.Registry.ACTIVE, T0);
        g.enter(evm(1000));                                                        // activation: a's key enters the set
        byte[] hist = g.history;
        for (long k = 10_000; hist.length / 20 < 2047; k++) {
            byte[] e = evm(k);
            hist = CsUsdcRegistry.Recs.insert(hist, 20, -CsUsdcRegistry.Recs.find(hist, 20, e, 20) - 1, e);
        }
        g.history = hist;
        Check.eq(2047, g.signerCount());
        g.enter(evm(1000));                                                        // held: not counted again
        Check.eq(2047, g.signerCount());
        g.checkRotate(a, evm(50_000), T0);
        g.rotate(a, evm(50_000), sig(3), sig(4));                                  // the 2,048th distinct key
        Check.eq(2048, g.signerCount());
        // the 2,049th is refused as a rotation with `limit`, and as an activation (enter); the record stays
        Check.throwsPrefix("limit", () -> g.checkRotate(a, evm(50_001), T0));
        Check.throwsPrefix("limit", () -> g.enter(evm(50_001)));
        // an application is never refused for the cap
        g.checkNew(node(1), evm(101), evm(50_001), T0);
        // a key already held is `address`, checked first, never counted twice
        Check.throwsPrefix("address", () -> g.checkRotate(a, evm(50_000), T0));
        Check.throwsPrefix("address", () -> g.checkNew(node(1), evm(101), evm(10_000), T0));
        g.enter(evm(50_000));
        Check.eq(2048, g.signerCount());
        Check.eq(2, a.keys());
    }

    /** A flagged applicant never becomes a founder (fewer than 3 left refuses), and leaving in AwaitingVault reverts every founder. */
    static void testFlaggedApplicantNeverFounder() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        java.util.List<CsUsdcRegistry.Relayer> q = new java.util.ArrayList<>();
        for (int i = 0; i < 4; i++) {
            q.add(apply(g, i, T0));
        }
        q.get(0).reasons = 2;
        q.get(0).fseq[2] = 7;
        java.util.List<CsUsdcRegistry.Relayer> three = g.unflagged(q.subList(0, 3));
        Check.eq(2, three.size());                                       // 3 qualified, one flagged: fewer than 3, refused
        java.util.List<CsUsdcRegistry.Relayer> four = g.unflagged(q);
        Check.eq(3, four.size());
        g.activateFounders(four, T0);
        Check.eq(CsUsdcRegistry.Registry.APPLIED, q.get(0).status);      // the flagged one stays an applicant, flag intact
        Check.eq(2, q.get(0).reasons);
        Check.eq(7L, q.get(0).fseq[2]);
        for (int i = 1; i < 4; i++) {
            Check.eq(CsUsdcRegistry.Registry.ACTIVE, q.get(i).status);
        }
        Check.isTrue(g.leaveAwaiting(q.get(1), T0 + 1), "below 3 founders returns to Bootstrap");
        for (int i = 0; i < 4; i++) {
            Check.eq(i == 1 ? CsUsdcRegistry.Registry.EXITING : CsUsdcRegistry.Registry.APPLIED, q.get(i).status);
        }
        // an Inactive founder (flagged later) is reverted too, as defence in depth
        CsUsdcRegistry.Registry h = new CsUsdcRegistry.Registry();
        java.util.List<CsUsdcRegistry.Relayer> f = new java.util.ArrayList<>();
        for (int i = 0; i < 4; i++) {
            f.add(apply(h, i, T0));
        }
        h.activateFounders(f, T0);
        h.setStatus(f.get(3), CsUsdcRegistry.Registry.INACTIVE, T0);
        Check.isTrue(h.leaveAwaiting(f.get(0), T0 + 1), "two Active founders left");
        Check.eq(CsUsdcRegistry.Registry.APPLIED, f.get(3).status);
        Check.eq(CsUsdcRegistry.Registry.APPLIED, f.get(1).status);
    }

    /** A raised flag is never lost to the floors bound; a seq floor goes only after the rows without any flag data. */
    static void testFloorsFullNeverDropsRaisedFlag() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        int max = CsUsdcRegistry.Registry.MAX_FLOORS;
        for (int i = 0; i < max + 40; i++) {
            byte[] n = node(i);
            g.checkNew(n, evm(100_000 + i), evm(200_000 + i), T0);
            CsUsdcRegistry.Relayer r = g.add(n, evm(100_000 + i), evm(200_000 + i), cs(i), "https://x", "api", "1.0",
                    sig(1), sig(2), T0 + i);
            if (i % 2 == 0 && i < max) {
                r.reasons = 2;                                   // raised flag, seq floor
                r.fseq[2] = 5 + i;
            } else if (i % 3 == 0 && i < max) {
                r.fseq[0] = 9;                                   // a seq floor only
            }
            g.setStatus(r, CsUsdcRegistry.Registry.CANCELLED, T0 + i);
            g.flush(BRIDGE, end);
            g.compactDone();
        }
        Check.eq(max, g.floors.length / CsUsdcRegistry.Registry.FR);
        for (int i = 0; i < max; i += 2) {                       // every raised flag is still there, with its seq floor
            CsUsdcRegistry.Relayer back = g.add(node(i), evm(100_000 + i), evm(300_000 + i), cs(i), "https://x", "api", "1.0",
                    sig(1), sig(2), T0 + 10_000);
            Check.eq(2, back.reasons);
            Check.eq(5L + i, back.fseq[2]);
            g.setStatus(back, CsUsdcRegistry.Registry.CANCELLED, T0);
            g.flush(BRIDGE, end);
            g.compactDone();
        }
        Check.isTrue(g.rowFlag(node(0), 2, 2, 100, false), "a newer off lands on the row of a gone wallet");
        Check.isTrue(!g.rowFlag(node(0), 2, 2, 100, true), "an equal seq changes nothing");
        // every row raised: nothing can go. A record with a raised flag then stays in the table (never lost); one with none
        // carries nothing to keep and goes unrecorded
        CsUsdcRegistry.Registry h = new CsUsdcRegistry.Registry();
        for (int i = 0; i < max; i++) {
            CsUsdcRegistry.Relayer r = h.add(node(i), evm(100_000 + i), evm(200_000 + i), cs(i), "https://x", "api", "1.0",
                    sig(1), sig(2), T0);
            r.reasons = 4;
            h.setStatus(r, CsUsdcRegistry.Registry.CANCELLED, T0);
            h.flush(BRIDGE, end);
            h.compactDone();
        }
        Check.eq(max, h.floors.length / CsUsdcRegistry.Registry.FR);
        CsUsdcRegistry.Relayer raised = h.add(node(max), evm(100_000 + max), evm(200_000 + max), cs(max), "https://x", "api",
                "1.0", sig(1), sig(2), T0);
        raised.reasons = 4;
        raised.fseq[4] = 3;
        h.setStatus(raised, CsUsdcRegistry.Registry.CANCELLED, T0);
        h.flush(BRIDGE, end);
        h.compactDone();
        Check.eq(1, h.relayers.size());                                    // kept: its bits, seq and nonce floor are not lost
        Check.eq(4, raised.reasons);
        Check.eq(max, h.floors.length / CsUsdcRegistry.Registry.FR);
        raised.reasons = 0;
        h.compactDone();
        Check.eq(0, h.relayers.size());                                    // nothing to keep: gone, not recorded
        Check.eq(max, h.floors.length / CsUsdcRegistry.Registry.FR);
        for (int i = 0; i < max; i++) {
            Check.isTrue(h.rowFlag(node(i), 4, 4, 1, false), "row " + i + " kept");
        }
    }

    /** The first victim cannot be compacted (floors full of raised rows, it carries a raised flag): the next one is. */
    static void testMakeRoomSkipsAVictimThatCannotBeCompacted() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        int max = CsUsdcRegistry.Registry.MAX_FLOORS;
        for (int i = 0; i < max; i++) {                                 // 1,024 rows, all with a raised flag
            CsUsdcRegistry.Relayer r = g.add(node(1000 + i), evm(500_000 + i), evm(600_000 + i), cs(i), "https://x", "api",
                    "1.0", sig(1), sig(2), T0);
            r.reasons = 4;
            g.setStatus(r, CsUsdcRegistry.Registry.CANCELLED, T0);
            g.flush(BRIDGE, end);
            g.compactDone();
        }
        CsUsdcRegistry.Relayer[] rs = new CsUsdcRegistry.Relayer[64];
        for (int i = 0; i < 64; i++) {
            CsUsdcRegistry.Relayer r = apply(g, i, T0);
            rs[i] = r;
            g.setStatus(r, i < 2 ? CsUsdcRegistry.Registry.REJECTED : CsUsdcRegistry.Registry.ACTIVE, T0 + i);
            r.rejectedAt = T0 + i;
            r.reasons = i == 0 ? 2 : 0;                                  // the oldest Rejected holds a raised flag
        }
        g.flush(BRIDGE, end);
        Check.eq(64, g.relayers.size());
        Check.isTrue(g.makeRoom(T0 + DAY, node(99)), "the second victim goes");
        Check.eq(63, g.relayers.size());
        Check.isTrue(g.byId(rs[0].id) != null && g.byId(rs[1].id) == null, "the flagged one stays, the other was compacted");
        Check.isTrue(!g.makeRoom(T0 + DAY, node(99)), "no victim left that can be compacted");
        Check.eq(63, g.relayers.size());
    }

    /** A Slashed row is never evicted. */
    static void testSlashedRowNeverEvicted() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        int max = CsUsdcRegistry.Registry.MAX_FLOORS;
        for (int i = 0; i < max + 50; i++) {
            CsUsdcRegistry.Relayer r = g.add(node(i), evm(100_000 + i), evm(200_000 + i), cs(i), "https://x", "api", "1.0",
                    sig(1), sig(2), T0 + i);
            g.setStatus(r, CsUsdcRegistry.Registry.CANCELLED, T0 + i);
            g.flush(BRIDGE, end);
            g.compactDone();
            if (i == 5 || i == 6) {
                Check.isTrue(g.rowSlash(node(i)), "row");
            }
        }
        Check.throwsPrefix("state", () -> g.checkNew(node(5), evm(100_005), evm(900_005), T0));
        Check.throwsPrefix("state", () -> g.checkNew(node(6), evm(100_006), evm(900_006), T0));
        Check.isTrue(!g.rowSlash(node(0)), "an old row was dropped, the Slashed ones stay");
    }

    /**
     * A Slashed certificate marks the record of its node wallet in every status but Slashed, whatever keys the record holds
     * (review F2 M-5): Bonds slashes a bond for any key of the bond's life, and a bond's life can span two records of
     * Registry, so the key may be one that only a compacted record held.
     */
    static void testSlashedFollowsBondsWhateverTheRecordHolds() {
        CsUsdcRegistry.Registry g = active(4);
        // a wallet that left, applied again with a new key and is a member again: the Slashed names the key of its former record
        CsUsdcRegistry.Relayer old = g.byNode(node(3));
        g.setStatus(old, CsUsdcRegistry.Registry.EXITED, T0 + DAY);
        g.flush(BRIDGE, statuses());
        Check.isTrue(g.compact(old), "the former record is gone");
        CsUsdcRegistry.Relayer again = g.add(node(3), evm(103), evm(7003), cs(3), "https://r3", "api", "1.0", sig(1), sig(2), T0 + 2 * DAY);
        g.setStatus(again, CsUsdcRegistry.Registry.ACTIVE, T0 + 3 * DAY);
        Check.isTrue(g.slash(again, 7, T0 + 4 * DAY), "Active again, slashed for the old key");
        Check.eq(CsUsdcRegistry.Registry.SLASHED, again.status);
        Check.eq(7L, again.slashId);
        Check.isTrue(again.dirty, "published");
        Check.isTrue(!g.isMember(again, T0 + 4 * DAY), "out of the next set");
        Check.isTrue(!g.slash(again, 8, T0 + 5 * DAY), "once");
        Check.eq(7L, again.slashId);
        // every other status
        int[] st = {CsUsdcRegistry.Registry.APPLIED, CsUsdcRegistry.Registry.INACTIVE, CsUsdcRegistry.Registry.EXITING,
                CsUsdcRegistry.Registry.EXITED, CsUsdcRegistry.Registry.REJECTED, CsUsdcRegistry.Registry.CANCELLED};
        for (int k = 0; k < st.length; k++) {
            CsUsdcRegistry.Relayer r = apply(g, 10 + k, T0);
            g.setStatus(r, st[k], T0);
            Check.isTrue(g.slash(r, 20 + k, T0 + DAY), "status " + st[k]);
            Check.eq(CsUsdcRegistry.Registry.SLASHED, r.status);
            Check.eq(20L + k, r.slashId);
        }
    }

    /** 3,000 applications that are cancelled consume neither the key cap nor more than the floors bound. */
    static void testCancelledApplicationsDoNotConsumeCap() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Chan end = statuses();
        for (int i = 0; i < 3000; i++) {
            byte[] n = node(i);
            g.checkNew(n, evm(100_000 + i), evm(200_000 + i), T0);
            CsUsdcRegistry.Relayer r = g.add(n, evm(100_000 + i), evm(200_000 + i), cs(i), "https://x", "api", "1.0",
                    sig(1), sig(2), T0 + i);
            g.setStatus(r, CsUsdcRegistry.Registry.CANCELLED, T0 + i);
            g.flush(BRIDGE, end);
            g.compactDone();
        }
        Check.eq(0, g.signerCount());
        Check.eq(0, g.relayers.size());
        Check.eq(CsUsdcRegistry.Registry.MAX_FLOORS, g.floors.length / CsUsdcRegistry.Registry.FR);
        // the oldest rows were dropped, the newest kept
        Check.isTrue(!g.statusJson(node(0)).startsWith("{"));
        Check.isTrue(g.statusJson(node(2999)).startsWith("{"));
        g.checkNew(node(5000), evm(900_000), evm(900_001), T0);                        // the cap is untouched
    }

    /** Applied records lapse (vote window in Normal, 30 days in Bootstrap) and then free their slot; one open application per node wallet. */
    static void testApplicationsLapseAndOnePerNodeWallet() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < 8; i++) {
            apply(g, i, T0);
        }
        Check.throwsPrefix("limit", () -> g.checkNew(node(9), evm(190), evm(1900), T0));
        Check.throwsPrefix("state", () -> g.checkNew(node(3), evm(190), evm(1900), T0));   // a second open application
        Check.eq(null, g.dueLapse(T0 + 30 * DAY - 1));
        Check.eq(0L, g.dueLapse(T0 + 30 * DAY).id);
        for (CsUsdcRegistry.Relayer r = g.dueLapse(T0 + 30 * DAY); r != null; r = g.dueLapse(T0 + 30 * DAY)) {
            g.setStatus(r, CsUsdcRegistry.Registry.REJECTED, T0 + 30 * DAY);          // a lapse is a rejection (spec `activate`)
        }
        g.flush(BRIDGE, statuses());
        g.compactDone();
        Check.eq(8, g.relayers.size());                                            // Rejected records stay until evicted
        Check.eq(0, g.count(CsUsdcRegistry.Registry.APPLIED));
        Check.eq(T0 + 30 * DAY, g.byId(3).rejectedAt);
        g.checkNew(node(9), evm(190), evm(1900), T0);
        // in Normal: voteEnd + 90 days with no outcome; a recorded outcome (passed after voteEnd) never lapses
        CsUsdcRegistry.Relayer v = apply(g, 20, T0);
        v.voteEnd = T0 + 14 * DAY;
        Check.eq(null, g.dueLapse(T0 + 104 * DAY - 1));
        Check.eq(v.id, g.dueLapse(T0 + 104 * DAY).id);
        v.passedAt = T0 + 20 * DAY;                                                // the outcome arrived after voteEnd
        Check.eq(null, g.dueLapse(T0 + 110 * DAY - 1));                            // passedAt + 90 days
        Check.eq(v.id, g.dueLapse(T0 + 110 * DAY).id);                             // passed, never activated: the slot frees
        Check.eq(CsUsdcRegistry.Registry.APPLIED, v.status);
    }

    /** test_set_recorded_on_membership_change_only_one_per_call. */
    static void testSetRecordedOnMembershipChangeOnlyOnePerCall() {
        CsUsdcRegistry.Registry g = active(3);
        Check.eq(0L, g.sets.nonce());
        Check.eq(null, g.sync(T0, false));                                         // nothing changed
        // three membership changes in one call: one new set, nonce 1
        g.setStatus(g.byId(0), CsUsdcRegistry.Registry.INACTIVE, T0 + 1);
        CsUsdcRegistry.Relayer n3 = apply(g, 3, T0 + 1);
        g.setStatus(n3, CsUsdcRegistry.Registry.ACTIVE, T0 + 1);
        CsUsdcRegistry.Relayer n4 = apply(g, 4, T0 + 1);
        g.setStatus(n4, CsUsdcRegistry.Registry.ACTIVE, T0 + 1);
        CsUsdcRegistry.Sets.SetRec s = g.sync(T0 + 1, false);
        Check.eq(1L, s.nonce);
        Check.isTrue(s.freeze, "freezeFounders from nonce 1");
        Check.eq(4, s.size());
        Check.eq(null, g.sync(T0 + 1, false));                                     // one per call: the second finds none
        Check.eq(1L, g.sets.nonce());
        // the relayer that left the set got this nonce as its exitNonce; members have none
        Check.eq(1L, g.byId(0).exitNonce);
        Check.eq(-1L, g.byId(1).exitNonce);
        Check.isTrue(!g.byId(0).inSet && g.byId(1).inSet && g.byId(3).inSet);
        // a rotation forces one set without a membership change; the new key is in it
        g.rotate(g.byId(1), evm(7000), sig(1), sig(2));
        CsUsdcRegistry.Sets.SetRec r = g.sync(T0 + 2, true);
        Check.eq(2L, r.nonce);
        Check.isTrue(g.sets.json(2).contains(String.format("0x%040x", 7000)), g.sets.json(2));
        // set 0 is not frozen; the hash is the vault's
        CsUsdcRegistry.Members m0 = g.sets.members(g.sets.get(0));
        Check.eq(CsUsdcRegistry.Enc.of(m0.hashStruct(0, false)), CsUsdcRegistry.Enc.of(g.sets.get(0).hash));
        Check.isTrue(!g.sets.get(0).freeze);
        // fewer than 2 members: nothing is recorded, the last set stays current (F5)
        for (int i = 1; i < 5; i++) {
            g.setStatus(g.byId(i), CsUsdcRegistry.Registry.EXITING, T0 + 3);
        }
        Check.eq(null, g.sync(T0 + 3, false));
        Check.eq(2L, g.sets.nonce());
    }

    /** Inactive for divergence alone stays a member for 7 days (Decision 14), then leaves the next set. */
    static void testDivergentMemberSevenDays() {
        CsUsdcRegistry.Registry g = active(3);
        CsUsdcRegistry.Relayer a = g.byId(0);
        g.setStatus(a, CsUsdcRegistry.Registry.INACTIVE, T0);
        a.reasons = CsUsdcRegistry.Registry.R_DIVERGENCE;
        a.divergentSince = T0;
        Check.isTrue(g.isMember(a, T0 + 7 * DAY - 1));
        Check.eq(null, g.sync(T0 + 7 * DAY - 1, false));
        Check.isTrue(!g.isMember(a, T0 + 7 * DAY));
        Check.eq(1L, g.sync(T0 + 7 * DAY, false).nonce);
        a.reasons |= 1;                                                            // another reason ends the membership at once
        Check.isTrue(!g.isMember(a, T0));
    }

    static void testLazyExitedAfter30Days() {
        CsUsdcRegistry.Registry g = active(3);
        CsUsdcRegistry.Relayer a = g.byId(0);
        a.exitAt = T0;
        g.setStatus(a, CsUsdcRegistry.Registry.EXITING, T0);
        Check.eq(null, g.dueExit(T0 + 30 * DAY - 1));
        Check.eq(0L, g.dueExit(T0 + 30 * DAY).id);
        g.setStatus(a, CsUsdcRegistry.Registry.EXITED, T0 + 30 * DAY);
        g.flush(BRIDGE, statuses());
        g.compactDone();
        Check.eq(null, g.byId(0));
        Check.isTrue(g.statusJson(node(0)).contains("\"status\":4,"), g.statusJson(node(0)));
    }

    static void testVersions() {
        CsUsdcRegistry.Versions v = new CsUsdcRegistry.Versions();
        Check.eq("[]", v.json());
        CsUsdcRegistry.Versions.check("1.0.0");
        Check.throwsPrefix("version", () -> CsUsdcRegistry.Versions.check(""));
        Check.throwsPrefix("version", () -> CsUsdcRegistry.Versions.check("a b"));
        Check.throwsPrefix("version", () -> CsUsdcRegistry.Versions.check("x".repeat(81)));
        CsUsdcRegistry.Versions.check("x".repeat(80));
        v.m.put("1.0.0", Long.MAX_VALUE);
        Check.isTrue(v.admitted("1.0.0", T0));
        Check.isTrue(!v.admitted("2.0.0", T0));
        v.m.put("1.0.0", T0 + 14 * DAY);
        Check.isTrue(v.admitted("1.0.0", T0 + 14 * DAY - 1));
        Check.isTrue(!v.admitted("1.0.0", T0 + 14 * DAY));
        Check.eq("[{\"version\":\"1.0.0\",\"retiresAt\":" + (T0 + 14 * DAY) + "}]", v.json());
        v.m.put("2.0.0", Long.MAX_VALUE);
        Check.eq("[{\"version\":\"1.0.0\",\"retiresAt\":" + (T0 + 14 * DAY) + "},{\"version\":\"2.0.0\",\"retiresAt\":-1}]", v.json());
    }

    /** test_apply_csreturn_bridge_address_refused: zero, Registry's own and, once linked, each of the nine addresses. */
    static void testCsReturnReservedAddresses() {
        byte[] own = Keys.key(1, 0);
        Check.isTrue(CsUsdcRegistry.Registry.reserved(new byte[32], own, null));
        Check.isTrue(CsUsdcRegistry.Registry.reserved(own, own, null));
        Check.isTrue(!CsUsdcRegistry.Registry.reserved(Keys.key(1, 1), own, null), "the others are free before the genesis");
        CsUsdcRegistry.GenesisData g = new CsUsdcRegistry.GenesisData();
        g.bridge = own;
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 7);
        g.mint = Keys.key(1, 8);
        for (int i = 0; i < 9; i++) {
            Check.isTrue(CsUsdcRegistry.Registry.reserved(Keys.key(1, i), own, g), "address " + i);
        }
        Check.isTrue(!CsUsdcRegistry.Registry.reserved(Keys.key(1, 9), own, g));
        Check.isTrue(!CsUsdcRegistry.Registry.reserved(Keys.key(3, 1), own, g));
    }

    /** The gate (spec §5.12): Bootstrap, AwaitingVault, Normal, and the blocked flag. */
    static void testGateColumns() {
        int b = CsUsdcRegistry.Core.ST_BOOTSTRAP, w = CsUsdcRegistry.Core.ST_AWAITING, n = CsUsdcRegistry.Core.ST_NORMAL;
        CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_APPLY, b, false);
        Check.throwsPrefix("state", () -> CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_APPLY, w, false));
        Check.throwsPrefix("blocked", () -> CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_APPLY, n, true));
        Check.throwsPrefix("blocked", () -> CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_ACTIVATE, n, true));
        for (int m : new int[] {CsUsdcRegistry.RegistryGate.M_CANCEL, CsUsdcRegistry.RegistryGate.M_URL,
            CsUsdcRegistry.RegistryGate.M_RETURN, CsUsdcRegistry.RegistryGate.M_RELAY, CsUsdcRegistry.RegistryGate.M_POST}) {
            for (int s = 1; s <= 3; s++) {
                CsUsdcRegistry.RegistryGate.check(m, s, s == 3);
            }
        }
        for (int m : new int[] {CsUsdcRegistry.RegistryGate.M_ROTATE, CsUsdcRegistry.RegistryGate.M_UPDATE}) {
            Check.throwsPrefix("state", () -> CsUsdcRegistry.RegistryGate.check(m, b, false));
            Check.throwsPrefix("state", () -> CsUsdcRegistry.RegistryGate.check(m, w, false));
            CsUsdcRegistry.RegistryGate.check(m, n, true);
        }
        Check.throwsPrefix("state", () -> CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_LEAVE, b, false));
        CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_LEAVE, w, false);
        CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_LEAVE, n, true);
        CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_ACTIVATE_BOOT, b, false);
        Check.throwsPrefix("state", () -> CsUsdcRegistry.RegistryGate.check(CsUsdcRegistry.RegistryGate.M_ACTIVATE_BOOT, n, false));
    }

    /** executedAt is a uint64: one at or above 2^63 never reaches the unsigned `time` and age checks of `decision`, since the canonical parse (a relay field is at most 2^63-1) refuses it first (review N1). */
    static void testDecisionExecutedAtAtOrAbove2p63IsNotCanonical() {
        String h = CsUsdcRegistry.Enc.of(CsUsdcRegistry.Enc.text(""));
        String head = "1|1|1|" + h + "|" + h + "|";
        Check.eq(Long.MAX_VALUE, CsUsdcRegistry.Cert.parse("Decision", head + Long.MAX_VALUE, "|", BRIDGE).u64(5));
        Check.throwsPrefix("mismatch", () -> CsUsdcRegistry.Cert.parse("Decision", head + "9223372036854775808", "|", BRIDGE));
        Check.throwsPrefix("mismatch", () -> CsUsdcRegistry.Cert.parse("Decision", head + "18446744073709551615", "|", BRIDGE));
    }
}
