import java.math.BigDecimal;

/**
 * Governance (Task 16; §8.7, §5.10, §8.8 D4, §11, D20, D21, D22; plan Decisions 16, 22, 26, 27):
 * CsUsdcBridge.Gov driven without an executor, on a Registry of Active relayers, a Life in Normal
 * with a vault view of cap 10,000 / daily cap 2,000 and a conservative price of 0.02.
 */
final class GovTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final String H1 = "0x" + "11".repeat(32);
    static final String H2 = "0x" + "22".repeat(32);
    static final String H3 = "0x" + "33".repeat(32);

    static final class Env {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        CsUsdcBridge.Params params = CsUsdcBridge.Params.initial();
        CsUsdcBridge.PauseState pause = new CsUsdcBridge.PauseState();
        CsUsdcBridge.Mints mints = new CsUsdcBridge.Mints();
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        CsUsdcBridge.Gov gov = new CsUsdcBridge.Gov();
        CsUsdcBridge.World w;
    }

    static Env env(int n) {
        Env e = new Env();
        for (int i = 0; i < n; i++) {
            RegistryTest.active(e.reg, i, T0);
        }
        e.life.state = CsUsdcBridge.ST_NORMAL;
        e.life.vaultView = CsUsdcBridge.Life.parseVault("0.000000|0|10000.000000|2000.000000|0|0|0");
        e.life.conservativePrice = new BigDecimal("0.020000");
        e.life.versions.put("v1", Long.MAX_VALUE);
        e.w = new CsUsdcBridge.World(e.params, e.life, e.reg, e.pause, e.mints, e.cs);
        return e;
    }

    static CsUsdcBridge.Relayer rel(Env e, int i) {
        return e.reg.relayers.get((long) i);
    }

    static long propose(Env e, String kind, String key, String value, long now) {
        return e.gov.propose(kind, key, value, rel(e, 0), now, e.w);
    }

    /** Relayers 0 .. yes-1 vote yes at now. */
    static void votes(Env e, long id, int yes, long now) {
        for (int i = 0; i < yes; i++) {
            e.gov.vote(id, rel(e, i).slot, true, now, e.w);
        }
    }

    static String status(Env e, long id, long now) {
        return e.gov.proposal(id).status(now);
    }

    static void testTimingWindow() {
        Env e = env(7);
        long id = propose(e, "param", "swapFee", "0.002", T0);
        CsUsdcBridge.Proposal p = e.gov.proposal(id);
        Check.eq(T0 + 14 * DAY, p.votingEnd);
        Check.eq("open", p.status(T0));
        votes(e, id, 4, T0 + DAY);                  // > 7/2: passed at the vote
        p = e.gov.proposal(id);
        Check.eq(T0 + DAY, p.passedAt);
        long[] win = e.gov.window(p);
        Check.eq(T0 + 21 * DAY, win[0]);            // max(passedAt, votingEnd) + 7 d
        Check.eq(T0 + 42 * DAY, win[1]);            // + 21 d
        Check.throwsPrefix("time", () -> e.gov.execute(id, T0 + 21 * DAY - 1, e.w));
        Check.throwsPrefix("time", () -> e.gov.execute(id, T0 + 42 * DAY + 1, e.w));
        Check.eq(new BigDecimal("0.001"), e.params.swapFee);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        Check.eq(0, new BigDecimal("0.002").compareTo(e.params.swapFee));
        Check.eq("executed", status(e, id, T0 + 21 * DAY));
        Check.throwsPrefix("state", () -> e.gov.execute(id, T0 + 22 * DAY, e.w));     // once
    }

    static void testMajorityRecheckedAtExecution() {
        Env e = env(7);
        long id = propose(e, "param", "swapFee", "0.002", T0);
        votes(e, id, 4, T0);
        Check.isTrue(e.gov.proposal(id).passedAt == T0, "passes at the vote");
        RegistryTest.active(e.reg, 7, T0);
        RegistryTest.active(e.reg, 8, T0);          // N 9: 4 yes is not a majority any more
        Check.throwsPrefix("vote", () -> e.gov.execute(id, T0 + 21 * DAY, e.w));
        rel(e, 8).status = CsUsdcBridge.RS_INACTIVE;    // N 8: 4 is still not more than half
        Check.throwsPrefix("vote", () -> e.gov.execute(id, T0 + 21 * DAY, e.w));
        rel(e, 7).status = CsUsdcBridge.RS_INACTIVE;    // N 7 again
        e.gov.execute(id, T0 + 21 * DAY, e.w);
    }

    static void testTwoThirdsKinds() {
        Env e = env(7);
        CsUsdcBridge.Relayer slashed = RegistryTest.active(e.reg, 7, T0);
        e.reg.slash(slashed, RegistryTest.node(500), T0);       // N stays 7: the slashed one is out
        String[][] kinds = {{"cap", "", "15000|3000"}, {"bond", "", "60000"}, {"reserve", "7", "prover"},
            {"minDeposit", "", "20"}, {"param", "minWithdrawal", "6"}};
        for (String[] k : kinds) {
            long id = propose(e, k[0], k[1], k[2], T0);
            Check.isTrue(e.gov.proposal(id).twoThirds, k[0] + " is a two-thirds kind");
            votes(e, id, 4, T0);
            Check.eq(0L, e.gov.proposal(id).passedAt);
            Check.throwsPrefix("vote", () -> e.gov.execute(id, T0 + 21 * DAY, e.w));
            e.gov.vote(id, rel(e, 4).slot, true, T0 + DAY, e.w);    // 5 = ceil(14/3)
            Check.eq(T0 + DAY, e.gov.proposal(id).passedAt);
        }
        long simple = propose(e, "param", "swapFee", "0.002", T0);
        Check.isTrue(!e.gov.proposal(simple).twoThirds, "a plain parameter needs a majority");
        votes(e, simple, 4, T0);
        Check.eq(T0, e.gov.proposal(simple).passedAt);
    }

    static void testMinDepositProposal() {
        Env e = env(7);
        Check.throwsPrefix("cap", () -> propose(e, "minDeposit", "", "1.99", T0));     // controller: ≥ 2
        Check.throwsPrefix("cap", () -> propose(e, "minDeposit", "", "1000.000001", T0));
        e.params.bridgeFee = new BigDecimal("3.000000");                                // only to reach the rule
        Check.throwsPrefix("cap", () -> propose(e, "minDeposit", "", "3", T0));
        e.params.bridgeFee = new BigDecimal("0.050000");
        Check.throwsPrefix("mismatch", () -> propose(e, "minDeposit", "", "2.0000001", T0));
        Check.throwsPrefix("mismatch", () -> propose(e, "param", "minDeposit", "20", T0));  // its own kind
        long id = propose(e, "minDeposit", "", "20", T0);
        votes(e, id, 5, T0);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        Check.eq(0, new BigDecimal("20").compareTo(e.params.minDeposit));
        String a = e.gov.approvedJson();
        Check.isTrue(a.contains("{\"proposalId\":" + id + ",\"kind\":\"minDeposit\","), a);
        Check.isTrue(a.contains("\"minDeposit\":\"20000000\""), a);
        Check.isTrue(a.contains("\"cap\":\"\""), "unused keys empty: " + a);
    }

    static void testGasParamsCaps() {
        Env e = env(7);
        String[] ok = {"10000000000000000", "50000000000000000000", "500000000000000000", "500000000000",
            "2500000000000000000"};
        String[] max = {"100000000000000000", "500000000000000000000", "5000000000000000000", "5000000000000",
            "25000000000000000000"};
        propose(e, "gasParams", "", String.join("|", ok), T0);
        propose(e, "gasParams", "", String.join("|", max), T0);           // at the caps
        for (int i = 0; i < 5; i++) {
            String[] v = max.clone();
            v[i] = new java.math.BigInteger(v[i]).add(java.math.BigInteger.ONE).toString();
            Check.throwsPrefix("cap", () -> propose(e, "gasParams", "", String.join("|", v), T0));
        }
        Check.throwsPrefix("mismatch", () -> propose(e, "gasParams", "", "1|2|3|4", T0));
        Check.throwsPrefix("mismatch", () -> propose(e, "gasParams", "", "1|2|3|4|05", T0));
        long id = propose(e, "gasParams", "", String.join("|", ok), T0);
        votes(e, id, 4, T0);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        String a = e.gov.approvedJson();
        Check.isTrue(a.contains("\"kind\":\"gasParams\",\"cap\":\"\",\"dailyCap\":\"\",\"target\":\"\","
                + "\"gasFee\":\"10000000000000000\",\"gasPoolTarget\":\"50000000000000000000\","
                + "\"maxRefundPerTx\":\"500000000000000000\",\"maxRefundGasPrice\":\"500000000000\","
                + "\"maxRefundPerHour\":\"2500000000000000000\",\"minDeposit\":\"\",\"executedAt\":"
                + (T0 + 21 * DAY) + "}"), a);
    }

    static void testMigrationOnlyWhileBlockedAndWithdrawOnly() {
        Env e = env(7);
        String newCredits = RegistryTest.node(900);
        String newVault = "0x" + "22".repeat(20);
        Check.throwsPrefix("state", () -> propose(e, "migration", newCredits, newVault, T0));
        e.life.blocked = true;
        Check.throwsPrefix("state", () -> propose(e, "migration", newCredits, newVault, T0));
        e.life.vaultView.withdrawOnly = true;
        Check.throwsPrefix("address", () -> propose(e, "migration", newCredits, CsUsdcBridge.USDC_TOKEN, T0));
        Check.throwsPrefix("address", () -> propose(e, "migration", CsUsdcBridge.Base58.encode(new byte[32]), newVault, T0));
        long id = propose(e, "migration", newCredits, newVault, T0);
        votes(e, id, 4, T0);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        Check.eq(newVault, e.life.migrationVault);
        Check.eq(T0 + 21 * DAY, e.life.migrationAt);
        Check.isTrue(e.gov.approvedJson().contains("\"kind\":\"migration\",\"cap\":\"\",\"dailyCap\":\"\",\"target\":\""
                + newVault + "\""), e.gov.approvedJson());
        Check.throwsPrefix("state", () -> propose(e, "migration", newCredits, newVault, T0 + 21 * DAY));   // once
    }

    static void testCapUnitsInApproved() {
        Env e = env(7);
        long id = propose(e, "cap", "", "15000|3000", T0);
        votes(e, id, 5, T0);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        String a = e.gov.approvedJson();
        Check.isTrue(a.contains("\"kind\":\"cap\",\"cap\":\"15000.000000\",\"dailyCap\":\"3000.000000\""), a);
        Check.isTrue(e.life.vaultView.cap.compareTo(new BigDecimal("10000")) == 0, "the vault view stays attested");
    }

    static void testRiskLoweringImmediate() {
        Env e = env(7);
        e.pause.pause(rel(e, 6), "watchdog", T0);
        Check.isTrue(e.pause.on, "paused");
        long lowCap = propose(e, "cap", "", "5000|1000", T0);
        Check.isTrue(e.gov.proposal(lowCap).riskLowering, "a lower cap lowers risk");
        votes(e, lowCap, 5, T0);
        e.gov.execute(lowCap, T0, e.w);                         // at passedAt, while paused
        long price = propose(e, "price", "", "0.01", T0);
        votes(e, price, 4, T0 + 1);
        e.gov.execute(price, T0 + 1, e.w);
        Check.eq(0, new BigDecimal("0.01").compareTo(e.life.conservativePrice));
        long retire = propose(e, "retireVersion", "v1", "", T0);
        votes(e, retire, 4, T0 + 2);
        e.gov.execute(retire, T0 + 2, e.w);
        Check.eq(T0 + 2 + 14 * DAY, (long) e.life.versions.get("v1"));
        long block = propose(e, "block", "", "", T0);
        votes(e, block, 4, T0 + 3);
        e.gov.execute(block, T0 + 3, e.w);
        Check.isTrue(e.life.blocked, "blocked at once");
        Check.eq(T0 + 3, e.life.blockedAt);
        // raising is not immediate, and nothing else executes while paused
        long up = propose(e, "price", "", "0.02", T0 + 4);
        Check.isTrue(!e.gov.proposal(up).riskLowering, "a raise");
        votes(e, up, 4, T0 + 4);
        Check.throwsPrefix("time", () -> e.gov.execute(up, T0 + 4, e.w));
        Check.throwsPrefix("paused", () -> e.gov.execute(up, T0 + 4 + 21 * DAY, e.w));
        long admit = propose(e, "admitVersion", "v2", "", T0 + 5);
        votes(e, admit, 4, T0 + 5);
        Check.throwsPrefix("paused", () -> e.gov.execute(admit, T0 + 5, e.w));
        e.pause.end(T0 + 6, e.reg, false);
        e.gov.execute(admit, T0 + 6, e.w);                      // Decision 16: as soon as passed
        Check.eq(Long.MAX_VALUE, (long) e.life.versions.get("v2"));
    }

    static void testHardCapsAtProposeAndExecute() {
        Env e = env(7);
        Check.throwsPrefix("cap", () -> propose(e, "param", "swapFee", "0.011", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "minWithdrawal", "1.04", T0));  // < bridgeFee + 1
        Check.throwsPrefix("cap", () -> propose(e, "param", "bridgeFee", "1.000001", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "bandDown", "0.009", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "bandUp", "1.01", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "bandIdleDays", "31", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "delegationMin", "499999", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "minDonors", "1", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "maxDonorShare", "0.91", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "creditsConfirmations", "9", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "ownerShare", "0.51", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "conversionRate", "0.11", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "conversionMax", "101", T0));
        Check.throwsPrefix("cap", () -> propose(e, "param", "bandMinTrade", "9.99", T0));
        Check.throwsPrefix("mismatch", () -> propose(e, "param", "nonsense", "1", T0));
        Check.throwsPrefix("mismatch", () -> propose(e, "param", "swapFee", "1E-3", T0));
        Check.throwsPrefix("cap", () -> propose(e, "bond", "", "49999", T0));
        Check.throwsPrefix("cap", () -> propose(e, "cap", "", "1000001|1000", T0));
        Check.throwsPrefix("cap", () -> propose(e, "cap", "", "10000|2001", T0));       // dailyCap > cap / 5
        Check.throwsPrefix("cap", () -> propose(e, "cap", "", "20001|2000", T0));       // increase > x2
        Check.throwsPrefix("cap", () -> propose(e, "price", "", "0.040001", T0));       // price > x2
        e.life.vaultView.cap = new BigDecimal("15000.000000");
        propose(e, "cap", "", "20001|2000", T0);                                         // no founders
        for (int i = 0; i < 4; i++) {
            rel(e, i).founder = true;
            rel(e, i).founderKey = rel(e, i).evmSigner;
        }
        Check.throwsPrefix("cap", () -> propose(e, "cap", "", "20001|2000", T0));       // founders reach T
        // at execution: the attested cap fell, so 15,000 is now more than twice it
        e.life.vaultView.cap = new BigDecimal("10000.000000");
        long id = propose(e, "cap", "", "15000|3000", T0);
        votes(e, id, 5, T0);
        e.life.vaultView.cap = new BigDecimal("5000.000000");
        Check.throwsPrefix("cap", () -> e.gov.execute(id, T0 + 21 * DAY, e.w));
        // params at execution: a bridge fee raise makes a pending minWithdrawal too low
        long mw = propose(e, "param", "minWithdrawal", "1.5", T0);
        votes(e, mw, 5, T0);
        e.params.bridgeFee = new BigDecimal("0.600000");
        Check.throwsPrefix("cap", () -> e.gov.execute(mw, T0 + 21 * DAY, e.w));
    }

    static void testVoteChangeableUntilEnd() {
        Env e = env(7);
        long id = propose(e, "param", "swapFee", "0.002", T0);
        e.gov.vote(id, rel(e, 1).slot, true, T0, e.w);
        Check.eq(1, Long.bitCount(e.gov.proposal(id).yesMask));
        e.gov.vote(id, rel(e, 1).slot, false, T0 + DAY, e.w);
        CsUsdcBridge.Proposal p = e.gov.proposal(id);
        Check.eq(0L, p.yesMask);
        Check.eq(1L << rel(e, 1).slot, p.noMask);
        e.gov.vote(id, rel(e, 1).slot, true, T0 + 14 * DAY - 1, e.w);
        Check.throwsPrefix("time", () -> e.gov.vote(id, rel(e, 2).slot, true, T0 + 14 * DAY, e.w));
        Check.throwsPrefix("state", () -> e.gov.vote(id + 100, rel(e, 2).slot, true, T0, e.w));
    }

    static void testClosedRemovedAfter21Days() {
        Env e = env(7);
        long failed = propose(e, "param", "swapFee", "0.002", T0);
        long done = propose(e, "param", "swapFee", "0.003", T0);
        votes(e, done, 4, T0);
        e.gov.lazy(T0 + 14 * DAY, e.w);
        Check.eq("failed", status(e, failed, T0 + 14 * DAY));
        e.gov.execute(done, T0 + 21 * DAY, e.w);
        e.gov.lazy(T0 + 35 * DAY - 1, e.w);
        Check.isTrue(e.gov.proposal(failed) != null, "kept 21 days after the voting end");
        e.gov.lazy(T0 + 35 * DAY, e.w);
        Check.isTrue(e.gov.proposal(failed) == null, "removed 21 days after it closed");
        Check.isTrue(e.gov.proposal(done) != null, "executed at 21 d: kept until 42 d");
        e.gov.lazy(T0 + 42 * DAY, e.w);
        Check.isTrue(e.gov.proposal(done) == null, "removed 21 days after the execution");
        // an unexecuted passed proposal expires at its window end
        long late = propose(e, "param", "swapFee", "0.004", T0 + 42 * DAY);
        votes(e, late, 4, T0 + 42 * DAY);
        Check.eq("passed", status(e, late, T0 + 84 * DAY));
        Check.eq("expired", status(e, late, T0 + 84 * DAY + 1));     // votingEnd 56 d + 7 d + 21 d
    }

    static void testOpenLimit() {
        Env e = env(7);
        for (int i = 0; i < CsUsdcBridge.Gov.MAX_OPEN; i++) {
            propose(e, "param", "swapFee", "0.002", T0);
        }
        Check.throwsPrefix("limit", () -> propose(e, "param", "swapFee", "0.002", T0));
        e.gov.lazy(T0 + 14 * DAY, e.w);                 // all failed: closed, no longer open
        for (int i = 0; i < CsUsdcBridge.Gov.MAX_OPEN; i++) {
            propose(e, "param", "swapFee", "0.002", T0 + 14 * DAY);
        }
        Check.isTrue(e.gov.props.size() <= CsUsdcBridge.Gov.MAX_PROPOSALS, "stored proposals bounded");
        Check.throwsPrefix("not relayer", () -> e.gov.propose("param", "swapFee", "0.002", null, T0, e.w));
        rel(e, 1).status = CsUsdcBridge.RS_INACTIVE;
        Check.throwsPrefix("not relayer", () -> e.gov.propose("param", "swapFee", "0.002", rel(e, 1), T0, e.w));
    }

    static void testConflictValueMustBeApprovedHash() {
        Env e = env(7);
        e.mints.conflicts.put(5L, new String[]{H1, H2});
        e.pause.mismatch(T0, 5L);
        Check.throwsPrefix("mismatch", () -> propose(e, "conflict", "5", H3, T0));
        Check.throwsPrefix("state", () -> propose(e, "conflict", "6", H1, T0));
        long id = propose(e, "conflict", "5", H2, T0);
        votes(e, id, 4, T0);
        Check.isTrue(e.pause.full(T0 + 21 * DAY), "mint-mismatch: full pause");
        e.gov.execute(id, T0 + 21 * DAY, e.w);         // executable during the mismatch pause
        Check.isTrue(!e.pause.on, "the mismatch pause ends (no relayer pauser)");
        Check.isTrue(e.mints.conflicts.containsKey(5L), "the conflict record is kept (Decision 22)");
    }

    static void testBondDecreaseExcessAfter30Days() {
        Env e = env(7);
        long id = propose(e, "bond", "", "60000", T0);
        votes(e, id, 5, T0);
        long ex = T0 + 21 * DAY;
        e.gov.execute(id, ex, e.w);
        Check.eq(0, new BigDecimal("60000").compareTo(e.params.bondAmount));
        Check.eq(ex + 30 * DAY, rel(e, 1).excessReleaseAt);
        rel(e, 2).pausesMs = DAY;
        Check.throwsPrefix("time", () -> e.gov.releaseExcess(rel(e, 1), ex + 30 * DAY - 1, e.w));
        Check.eq(0, new BigDecimal("40000").compareTo(e.gov.releaseExcess(rel(e, 1), ex + 30 * DAY, e.w)));
        Check.eq(0, new BigDecimal("60000").compareTo(rel(e, 1).bondCs));
        Check.eq(0, new BigDecimal("40000").compareTo(e.cs.claimableOf(rel(e, 1).csReturn)));
        Check.eq(0L, rel(e, 1).excessReleaseAt);
        Check.throwsPrefix("state", () -> e.gov.releaseExcess(rel(e, 1), ex + 31 * DAY, e.w));    // once
        Check.throwsPrefix("time", () -> e.gov.releaseExcess(rel(e, 2), ex + 30 * DAY, e.w));    // + its pauses
        e.gov.releaseExcess(rel(e, 2), ex + 31 * DAY, e.w);
        e.reg.slash(rel(e, 3), RegistryTest.node(500), ex + DAY);                                  // void if slashed
        Check.throwsPrefix("state", () -> e.gov.releaseExcess(rel(e, 3), ex + 31 * DAY, e.w));
        Check.eq(0L, rel(e, 3).excessReleaseAt);
        Check.isTrue(e.gov.releaseDue(rel(e, 4), ex + 31 * DAY), "due for the lazy release");
    }

    static void testAutoProverProposalByLazyUpdate() {
        Env e = env(7);
        CsUsdcBridge.Relayer a = RegistryTest.active(e.reg, 7, T0);
        e.reg.slash(a, RegistryTest.node(500), T0);
        e.gov.lazy(T0 + 30 * DAY - 1, e.w);
        Check.isTrue(!a.proverProposal, "not before 30 days");
        e.gov.lazy(T0 + 30 * DAY, e.w);
        Check.isTrue(a.proverProposal, "created by the lazy update");
        CsUsdcBridge.Proposal p = e.gov.proposal(0L);
        Check.isTrue(p.auto && "reserve".equals(p.kind) && "7".equals(p.key) && "prover".equals(p.value), p.kind);
        Check.isTrue(p.twoThirds, "two thirds (D4)");
        votes(e, 0L, 5, T0 + 31 * DAY);
        e.gov.execute(0L, T0 + 30 * DAY + 21 * DAY, e.w);
        Check.eq(0, new BigDecimal("10000").compareTo(e.cs.claimableOf(RegistryTest.node(500))));
        Check.eq(0, new BigDecimal("90000").compareTo(a.reserveCs));
        Check.eq(0, new BigDecimal("90000").compareTo(e.reg.slashReserveCs));
        // bounded: at most MAX_AUTO_OPEN open at once, the others wait for a later call
        Env f = env(7);
        for (int i = 0; i < CsUsdcBridge.Gov.MAX_AUTO_OPEN + 2; i++) {
            f.reg.slash(RegistryTest.active(f.reg, 7 + i, T0), RegistryTest.node(500), T0);
        }
        f.gov.lazy(T0 + 30 * DAY, f.w);
        int made = 0;
        for (CsUsdcBridge.Relayer r : f.reg.relayers.values()) {
            made += r.proverProposal ? 1 : 0;
        }
        Check.eq(CsUsdcBridge.Gov.MAX_AUTO_OPEN, made);
    }

    static void testReserveUses() {
        Env e = env(7);
        CsUsdcBridge.Relayer a = RegistryTest.active(e.reg, 7, T0);
        e.reg.slash(a, RegistryTest.node(500), T0);
        Check.throwsPrefix("state", () -> propose(e, "reserve", "7", "return", T0));     // no appeal
        Check.throwsPrefix("mismatch", () -> propose(e, "reserve", "7", "steal", T0));
        Check.throwsPrefix("state", () -> propose(e, "reserve", "1", "prover", T0));    // not slashed
        long re = propose(e, "reserve", "7", "reimburse", T0);
        byte[] list = CsUsdcBridge.Gov.parseReservePayees(RegistryTest.node(601) + ":50000.000000,"
                + RegistryTest.node(602) + ":40000.000000");
        Check.isTrue(list.length == 2 * CsUsdcBridge.Gov.RESERVE_PAYEE, "two payees");
        Check.throwsPrefix("cap", () -> e.gov.attachPayees(re, 7L, CsUsdcBridge.Gov.parseReservePayees(
                RegistryTest.node(601) + ":90000.000001"), e.w));                         // above reserve − prover share
        votes(e, re, 5, T0);
        Check.throwsPrefix("state", () -> e.gov.execute(re, T0 + 21 * DAY, e.w));        // no list attached
        e.gov.attachPayees(re, 7L, list, e.w);
        e.gov.execute(re, T0 + 21 * DAY, e.w);
        Check.eq(0, new BigDecimal("50000").compareTo(e.cs.claimableOf(RegistryTest.node(601))));
        Check.eq(0, new BigDecimal("10000").compareTo(a.reserveCs));
        a.appealHash = H1;
        long ret = propose(e, "reserve", "7", "return", T0 + 22 * DAY);
        votes(e, ret, 5, T0 + 22 * DAY);
        e.gov.execute(ret, T0 + 43 * DAY, e.w);
        Check.eq(0, new BigDecimal("10000").compareTo(e.cs.claimableOf(a.csReturn)));
        Check.eq(0, a.reserveCs.signum());
        Check.eq(0, e.reg.slashReserveCs.signum());
    }

    static void testParamsValidate() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        p.validate("bandDown", new BigDecimal("0.01"));
        p.validate("bandDown", new BigDecimal("0.20"));
        Check.throwsPrefix("cap", () -> p.validate("bandDown", new BigDecimal("0.99999")));
        p.bandDown = new BigDecimal("0.99999");        // a harness variant's initial value is never validated
        p.validate("swapFee", new BigDecimal("0.01"));
        p.validate("creditsConfirmations", new BigDecimal("10"));
        Check.throwsPrefix("cap", () -> p.validate("bandIdleDays", new BigDecimal("1.5")));
        String j = p.json(new BigDecimal("0.02"));
        Check.isTrue(j.startsWith("{\"bridgeFee\":\"0.050000\",\"swapFee\":\"0.001\",\"minDeposit\":\"5.000000\","), j);
        Check.isTrue(j.contains("\"bandIdleDays\":3,"), j);
        Check.isTrue(j.contains("\"creditsConfirmations\":10,\"bondAmount\":\"100000.000000\""), j);
    }
}
