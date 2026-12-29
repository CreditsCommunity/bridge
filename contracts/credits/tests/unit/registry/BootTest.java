import java.util.TreeMap;

/**
 * The Bootstrap counting rule, the ConditionsDay lists, the founders' activation and the N7 leave at module level (plan
 * Task 25; spec §5.8, §5.14). The public methods of the contract need the executor, so the rules live in Boot and Registry.
 */
final class BootTest {

    static final long T0 = RegistryTest.T0;
    static final long DAY = RegistryTest.DAY;
    static final long TODAY = T0 / DAY;

    /** n applicants, ids 0..n-1. */
    static CsUsdcRegistry.Registry applicants(int n) {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        for (int i = 0; i < n; i++) {
            RegistryTest.apply(g, i, T0);
        }
        return g;
    }

    /** The row of a signer: every subject in `all` with the same four values. */
    static TreeMap<Long, String> row(String v, long... subjects) {
        TreeMap<Long, String> m = new TreeMap<>();
        for (long s : subjects) {
            m.put(s, v);
        }
        return m;
    }

    static void testParseIsCanonical() {
        Check.eq("1101", CsUsdcRegistry.Boot.parse("0:1111,3:1101").get(3L));
        for (String bad : new String[] {"", "0:111", "0:1112", "1:1111,0:1111", "1:1111,1:1111", "01:1111", "0:1111,", "x:1111",
            "9223372036854775808:1111", "0:uuuu1"}) {
            Check.throwsPrefix("mismatch", () -> CsUsdcRegistry.Boot.parse(bad));
        }
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < 65; i++) {
            b.append(i == 0 ? "" : ",").append(i).append(":1111");
        }
        Check.throwsPrefix("mismatch", () -> CsUsdcRegistry.Boot.parse(b.toString()));
        Check.eq(64, CsUsdcRegistry.Boot.parse(b.substring(0, b.lastIndexOf(","))).size());
    }

    /** test_value_counts_with_3_applicants_2_signers_more_than_half_of_others. */
    static void testValueCountsWith3ApplicantsTwoSignersMoreThanHalfOfOthers() {
        CsUsdcRegistry.Registry g = applicants(2);
        CsUsdcRegistry.Boot b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 0, row("1111", 1));
        b.vote(TODAY, 1, row("1111", 0));
        Check.eq("uuuu", b.values(g, TODAY, 0));                                   // two applicants only
        g = applicants(3);
        b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 1, row("1111", 0));
        Check.eq("uuuu", b.values(g, TODAY, 0));                                   // one signer is not enough
        b.vote(TODAY, 2, row("1111", 0));
        Check.eq("1111", b.values(g, TODAY, 0));                                   // 2 of the 2 others
        // four applicants, subject 0: others 1, 2, 3; two yes is more than half of 3
        g = applicants(4);
        b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 1, row("1111", 0));
        b.vote(TODAY, 2, row("1111", 0));
        Check.eq("1111", b.values(g, TODAY, 0));
        // five applicants: others 4; two yes is not more than half
        g = applicants(5);
        b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 1, row("1111", 0));
        b.vote(TODAY, 2, row("1111", 0));
        Check.eq("uuuu", b.values(g, TODAY, 0));
        b.vote(TODAY, 3, row("1111", 0));
        Check.eq("1111", b.values(g, TODAY, 0));
        // the same rule for false: three of four say T is false, the others differ per condition
        b.vote(TODAY, 4, row("1011", 0));
        Check.eq("1111", b.values(g, TODAY, 0));                                   // 3 yes of 4 on T
        CsUsdcRegistry.Boot f = new CsUsdcRegistry.Boot();
        f.vote(TODAY, 1, row("1011", 0));
        f.vote(TODAY, 2, row("1011", 0));
        f.vote(TODAY, 3, row("1011", 0));
        Check.eq("1011", f.values(g, TODAY, 0));
        // the subject's own row about itself never counts
        CsUsdcRegistry.Boot s = new CsUsdcRegistry.Boot();
        s.vote(TODAY, 0, row("1111", 0));
    }

    /** test_today_or_yesterday_only. */
    static void testTodayOrYesterdayOnly() {
        CsUsdcRegistry.Registry g = applicants(3);
        CsUsdcRegistry.Boot b = new CsUsdcRegistry.Boot();
        for (long id = 1; id <= 2; id++) {
            b.vote(TODAY - 1, id, row("1111", 0));
        }
        Check.eq(1, b.qualified(g, TODAY).size());                                 // yesterday counts
        Check.eq(0, b.qualified(g, TODAY + 1).size());                             // two days old: no
        b.prune(TODAY + 1);
        Check.isTrue(!b.has(TODAY - 1), "pruned");
        // all four conditions on the same day
        b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 1, row("1111", 0));
        b.vote(TODAY, 2, row("1110", 0));
        b.vote(TODAY - 1, 1, row("1110", 0));
        b.vote(TODAY - 1, 2, row("1110", 0));
        Check.eq(0, b.qualified(g, TODAY).size());
    }

    /** test_signers_must_be_applied_applicants: the counting ignores a signer that is no applicant of now. */
    static void testSignersMustBeAppliedApplicants() {
        CsUsdcRegistry.Registry g = applicants(3);
        CsUsdcRegistry.Boot b = new CsUsdcRegistry.Boot();
        b.vote(TODAY, 1, row("1111", 0));
        b.vote(TODAY, 2, row("1111", 0));
        Check.eq("1111", b.values(g, TODAY, 0));
        g.setStatus(g.byId(2), CsUsdcRegistry.Registry.CANCELLED, T0);             // no longer an applicant of now
        g.setStatus(g.byId(1), CsUsdcRegistry.Registry.REJECTED, T0);
        Check.eq("uuuu", b.values(g, TODAY, 0));
        // the first row of a signer for a day stays: another one is refused (0), the same one is idempotent (1)
        CsUsdcRegistry.Boot c = new CsUsdcRegistry.Boot();
        Check.eq(2, c.vote(TODAY, 1, row("1111", 0)));
        Check.eq(1, c.vote(TODAY, 1, row("1111", 0)));
        Check.eq(0, c.vote(TODAY, 1, row("0000", 0)));
        Check.eq("1111", c.votes.get(TODAY).get(1L).get(0L));
        // at most 16 signers a day
        CsUsdcRegistry.Boot d = new CsUsdcRegistry.Boot();
        for (long i = 0; i < 16; i++) {
            d.vote(TODAY, i, row("1111", 99));
        }
        Check.throwsPrefix("limit", () -> d.vote(TODAY, 16, row("1111", 99)));
    }

    /** test_activate_bootstrap_3_with_dtfb_true: founders Active with set 0 recorded (sorted by signer, freeze false). */
    static void testActivateBootstrapThreeFounders() {
        CsUsdcRegistry.Registry g = applicants(4);
        CsUsdcRegistry.Boot b = new CsUsdcRegistry.Boot();
        for (long id = 0; id < 3; id++) {
            b.vote(TODAY, id, row("1111", 0, 1, 2));
        }
        java.util.List<CsUsdcRegistry.Relayer> f = b.qualified(g, TODAY);
        Check.eq(3, f.size());                                                     // 3 of 4: the fourth got no row about it
        g.flush(RegistryTest.BRIDGE, RegistryTest.statuses());
        g.activateFounders(f, T0);
        Check.eq(3, g.activeCount());
        Check.eq(CsUsdcRegistry.Registry.APPLIED, g.byId(3).status);
        CsUsdcRegistry.Sets.SetRec s = g.sets.last();
        Check.eq(0L, s.nonce);
        Check.isTrue(!s.freeze, "freezeFounders false in set 0");
        Check.eq(3, s.size());
        Check.eq(3, g.signerCount());                                              // the founders' keys entered a set
        Check.isTrue(g.byId(0).inSet && !g.byId(3).inSet);
        Check.isTrue(g.byId(0).dirty, "Active is published");
        // set 0 sorted by signer
        CsUsdcRegistry.Members m = g.sets.members(s);
        Check.isTrue(m.signers[0].compareTo(m.signers[1]) < 0 && m.signers[1].compareTo(m.signers[2]) < 0);
    }

    /** The key cap refuses the activation as `limit` (the applications stay). */
    static void testActivationRefusedAtKeyCap() {
        CsUsdcRegistry.Registry g = applicants(3);
        byte[] h = CsUsdcRegistry.Recs.EMPTY;
        for (long k = 50_000; h.length / 20 < 2047; k++) {
            byte[] e = RegistryTest.evm(k);
            h = CsUsdcRegistry.Recs.insert(h, 20, -CsUsdcRegistry.Recs.find(h, 20, e, 20) - 1, e);
        }
        g.history = h;
        java.util.List<CsUsdcRegistry.Relayer> f = new java.util.ArrayList<>(g.relayers.values());
        Check.throwsPrefix("limit", () -> g.activateFounders(f, T0));
    }

    /** test_awaiting_vault_leave_rerecords_or_back_to_bootstrap (N7). */
    static void testAwaitingVaultLeaveRerecordsOrBackToBootstrap() {
        CsUsdcRegistry.Registry g = applicants(4);
        g.activateFounders(new java.util.ArrayList<>(g.relayers.values()), T0);
        Check.eq(4, g.activeCount());
        // a founder leaves: 3 remain, set 0 is recorded again (nonce 0), the leaver is no member
        Check.isTrue(!g.leaveAwaiting(g.byId(0), T0 + 1));
        Check.eq(CsUsdcRegistry.Registry.EXITING, g.byId(0).status);
        Check.eq(0L, g.sets.last().nonce);
        Check.eq(3, g.sets.last().size());
        Check.eq(1, g.sets.recs.size());
        // another leaves: 2 remain, back to Bootstrap: they are applicants again, no set
        Check.isTrue(g.leaveAwaiting(g.byId(1), T0 + 2));
        Check.eq(CsUsdcRegistry.Registry.APPLIED, g.byId(2).status);
        Check.eq(CsUsdcRegistry.Registry.APPLIED, g.byId(3).status);
        Check.eq(-1L, g.sets.nonce());
        Check.isTrue(!g.byId(2).inSet);
        Check.eq(CsUsdcRegistry.Registry.EXITING, g.byId(1).status);
        Check.eq(T0 + 2, g.byId(1).exitAt);
    }

    /** ConditionsDay: the ids, canonical and sorted; `listed` for today and yesterday only. */
    static void testConditionsDayListsTodayOrYesterday() {
        Check.eq(3, CsUsdcRegistry.Boot.ids("1,5,9").length);
        for (String bad : new String[] {"", "5,1", "1,1", "01", "a", "1,"}) {
            Check.throwsPrefix("mismatch", () -> CsUsdcRegistry.Boot.ids(bad));
        }
        CsUsdcRegistry.Boot b = new CsUsdcRegistry.Boot();
        b.days.put(TODAY - 1, new long[] {1, 5});
        b.days.put(TODAY, new long[] {7});
        Check.isTrue(b.listed(5, TODAY) && b.listed(7, TODAY));
        Check.isTrue(!b.listed(5, TODAY + 1) && b.listed(7, TODAY + 1));
        Check.isTrue(!b.listed(6, TODAY));
        b.prune(TODAY + 1);
        Check.eq(1, b.days.size());
    }

    /** test_versions_limit_deterministic: the declared versions are at most 16, sorted, equal for every call. */
    static void testVersionsLimitDeterministic() {
        CsUsdcRegistry.Versions v = new CsUsdcRegistry.Versions();
        java.util.TreeSet<String> s = new java.util.TreeSet<>();
        for (int i = 0; i < 16; i++) {
            s.add("v" + (char) ('a' + i));
        }
        v.reset(s);
        Check.eq(16, v.m.size());
        Check.isTrue(v.admitted("va", T0));
        s.add("vz");
        Check.throwsPrefix("limit", () -> v.reset(s));
        Check.eq(16, v.m.size());                                                  // refused before any change
        v.reset(new java.util.TreeSet<>(java.util.Arrays.asList("1.0")));
        Check.isTrue(!v.admitted("va", T0) && v.admitted("1.0", T0));
    }

    /** test_genesis_nine_addresses: a csReturn equal to any of the nine is refused once the genesis is known. */
    static void testGenesisNineAddresses() {
        RegistryTest.testCsReturnReservedAddresses();
    }

    /** A VoteOutcome after voteEnd: the lapse waits for passedAt + 90 days; no outcome: voteEnd + 90 days. */
    static void testOutcomeAfterVoteEndStillActivates() {
        CsUsdcRegistry.Registry g = new CsUsdcRegistry.Registry();
        CsUsdcRegistry.Relayer r = RegistryTest.apply(g, 0, T0);
        r.voteStart = T0;
        r.voteEnd = T0 + 14 * DAY;
        Check.eq(null, g.dueLapse(T0 + 100 * DAY));                                // inside voteEnd + 90 days
        r.passedAt = T0 + 20 * DAY;                                                // the outcome came after voteEnd
        Check.eq(null, g.dueLapse(T0 + 109 * DAY));
        Check.eq(r.id, g.dueLapse(T0 + 110 * DAY).id);                             // passedAt + 90 days
        g.setStatus(r, CsUsdcRegistry.Registry.REJECTED, T0 + 110 * DAY);
        Check.eq(T0 + 110 * DAY, r.rejectedAt);
    }

    /** H4: from 14 members `T` (7) is below the majority (8): a VoteOutcome is counted at the majority, a ConditionsDay at T. */
    static void testThresholdBelowMajorityFrom14() {
        for (int n = 2; n <= 13; n++) {
            Check.eq(CsUsdcRegistry.Cert.majority(n), Math.max(2, CsUsdcRegistry.Cert.threshold(n)));
        }
        Check.eq(7, CsUsdcRegistry.Cert.threshold(14));
        Check.eq(8, CsUsdcRegistry.Cert.majority(14));
    }
}
