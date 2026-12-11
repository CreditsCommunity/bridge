import java.math.BigDecimal;
import java.util.List;

/**
 * Lifecycle (§5.14, §5.4 activateBootstrap/leave, §5.8 link/vault, Decisions 14, 15, 23):
 * CsUsdcBridge.Life driven with a Registry and an Attest, without an executor.
 */
final class LifeTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final long HOUR = 3_600_000L;
    static final String C = CsUsdcBridge.K_CONDITIONS;
    static final String VAULT = "0x" + "a1".repeat(20);

    static final class World {
        final CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        final CsUsdcBridge.Attest att = new CsUsdcBridge.Attest();
        final CsUsdcBridge.Mints mints = new CsUsdcBridge.Mints();
        final CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);

        CsUsdcBridge.Relayer add(int i) {
            return RegistryTest.add(reg, i, T0);
        }

        /** submitter attests every listed subject's three conditions with value v (1 yes, 0 no) on day. */
        void attest(CsUsdcBridge.Relayer submitter, long day, int v, CsUsdcBridge.Relayer... subjects) {
            long[] s = new long[subjects.length];
            int[][] vals = new int[subjects.length][];
            for (int i = 0; i < subjects.length; i++) {
                s[i] = subjects[i].slot;
                vals[i] = new int[] {v, v, v};
            }
            att.submitElements(C, day, submitter.slot, s, vals);
        }

        /** Every relayer of rs attests every other one of rs true on day. */
        void allYes(long day, CsUsdcBridge.Relayer... rs) {
            for (CsUsdcBridge.Relayer me : rs) {
                CsUsdcBridge.Relayer[] others = new CsUsdcBridge.Relayer[rs.length - 1];
                int k = 0;
                for (CsUsdcBridge.Relayer o : rs) {
                    if (o != me) {
                        others[k++] = o;
                    }
                }
                attest(me, day, 1, others);
            }
        }

        List<CsUsdcBridge.Relayer> activate(CsUsdcBridge.Relayer caller, long now) {
            return life.activateBootstrap(reg, att, mints, caller, now);
        }
    }

    static String linkPayload(String vault, long chain, String setHash, String cap, String daily, String price) {
        return vault + "|" + chain + "|" + setHash + "|" + cap + "|" + daily + "|" + price;
    }

    static void testActivateBootstrapNeedsThree() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        w.allYes(today, a, b);
        Check.throwsPrefix("state", () -> w.activate(a, T0));           // 2 applicants: nothing accepted
        CsUsdcBridge.Relayer c = w.add(2);                              // a third who nobody attested
        Check.throwsPrefix("state", () -> w.activate(a, T0));
        Check.eq(CsUsdcBridge.ST_BOOTSTRAP, w.life.state);
        Check.eq(0, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        w.attest(c, today, 1, a, b);                                    // now each has both others
        // a and b attested each other only, so c has no vote of a or b yet
        Check.eq(2, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        Check.throwsPrefix("state", () -> w.activate(c, T0));
        CsUsdcBridge.Relayer d = w.add(3);   // 4 applicants: subject a needs 2 of b, c, d → still has them
        Check.eq(2, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        w.attest(d, today, 1, a, b, c);
        // a: b, c, d (3 of 3); b: a, c, d; c: d only (a and b attested before c existed) → 1 of 3
        Check.eq(2, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        Check.throwsPrefix("state", () -> w.activate(d, T0));
        // yesterday's tallies count too (Decision 23): c and d accepted by a, b on yesterday
        w.allYes(today - 1, a, b, c, d);
        Check.eq(4, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        List<CsUsdcBridge.Relayer> f = w.activate(d, T0 + 5);
        Check.eq(4, f.size());
        Check.eq(CsUsdcBridge.ST_AWAITING, w.life.state);
        for (CsUsdcBridge.Relayer r : new CsUsdcBridge.Relayer[] {a, b, c, d}) {
            Check.eq(CsUsdcBridge.RS_ACTIVE, r.status);
            Check.isTrue(r.founder && r.isFounder(), "founder");
            Check.eq(r.evmSigner, r.founderKey);
            Check.eq(T0 + 5, r.activatedAt);
            Check.isTrue(r.inSignerSet, "in set 0");
        }
        CsUsdcBridge.SignerSetRecord s0 = w.reg.set(0);
        Check.eq(0L, s0.nonce);
        Check.eq(4, s0.signers.length);
        Check.isTrue(!s0.freeze, "set 0 does not freeze founders");
        Check.eq(0, s0.foundersToAdd.length);
        for (int i = 1; i < 4; i++) {
            Check.isTrue(s0.signers[i - 1].compareTo(s0.signers[i]) < 0, "sorted by signer");
        }
        // Decision 15: the declared versions are admitted; others refused from now on
        Check.isTrue(w.life.admitted("v1", T0 + 6), "v1 admitted");
        Check.isTrue(!w.life.admitted("v2", T0 + 6), "v2 not admitted");
        // stale Bootstrap condition tallies are gone (requirement a): nothing decided, nothing submitted
        Check.eq(0, w.att.periods(C));
        Check.eq(4, w.reg.founderCount());
        Check.isTrue(w.reg.foundersReachT(T0 + 5), "4 founders reach T = 3");
    }

    static void testActivateUsesTalliesNotRuns() {
        // requirement a: activation evaluates the tallies against the applicants of now, never okSince
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        w.allYes(today, a, b, c);
        for (CsUsdcBridge.Relayer r : new CsUsdcBridge.Relayer[] {a, b, c}) {
            r.conditionsOkSince = today * DAY;          // the runs an earlier Bootstrap outcome left
            r.condAcceptedDay = today;
        }
        Check.eq(3, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        w.add(3);
        w.add(4);                                       // 5 applicants: 2 votes of 4 others are no majority
        Check.eq(0, CsUsdcBridge.Life.qualified(w.reg, w.att, today).size());
        Check.throwsPrefix("state", () -> w.activate(a, T0));
        // two days later the tallies of "today" are no longer today's or yesterday's
        Check.eq(0, CsUsdcBridge.Life.qualified(w.reg, w.att, today + 2).size());
    }

    static void testActivationResetsRunsOfFoundersAndApplicants() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        CsUsdcBridge.Relayer d = w.add(3);
        w.allYes(today, a, b, c);
        w.attest(d, today, 1, a, b, c);
        d.conditionsOkSince = 5 * DAY;                  // stale
        d.conditionsFailSince = 7 * DAY;
        a.conditionsFailSince = 3 * DAY;                // stale fail run of a founder
        w.activate(a, T0 + 1);
        Check.eq(CsUsdcBridge.RS_APPLIED, d.status);    // nobody attested d
        Check.isTrue(!d.founder, "d is no founder");
        Check.eq(0L, d.conditionsOkSince);
        Check.eq(0L, d.conditionsFailSince);
        Check.eq(-1L, d.condAcceptedDay);
        Check.eq(0L, a.conditionsFailSince);
        Check.eq(today * DAY, a.conditionsOkSince);
        Check.eq(today, a.condAcceptedDay);
        Check.eq(3, w.reg.set(0).signers.length);
    }

    static void testOnlyApplicantMayActivate() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        w.allYes(today, a, b, c);
        Check.throwsPrefix("not relayer", () -> w.activate(null, T0));
        c.status = CsUsdcBridge.RS_EXITING;
        Check.throwsPrefix("not relayer", () -> w.activate(c, T0));
        c.status = CsUsdcBridge.RS_APPLIED;
        w.activate(c, T0);
        Check.throwsPrefix("state", () -> w.activate(a, T0));           // not in Bootstrap any more
    }

    static void testFounderOnlyWhileHoldingSet0Key() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        w.allYes(today, a, b, c);
        w.activate(a, T0);
        Check.isTrue(a.json(T0).contains("\"founder\":true"), a.json(T0));
        w.reg.rotate(a, RegistryTest.signer(50), T0 + 1);       // Decision 14: a rotated founder is no founder
        Check.isTrue(!a.isFounder(), "rotated");
        Check.isTrue(a.json(T0).contains("\"founder\":false"), a.json(T0));
        Check.eq(2, w.reg.founderCount());
        Check.isTrue(w.reg.foundersReachT(T0 + 2), "2 founders reach T = 2 of N = 3");
        w.reg.rotate(b, RegistryTest.signer(51), T0 + 2);
        Check.isTrue(!w.reg.foundersReachT(T0 + 3), "1 founder does not reach T = 2");
    }

    static void testAwaitingBackToBootstrapBelowThree() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        CsUsdcBridge.Relayer d = w.add(3);
        w.allYes(today, a, b, c, d);
        w.activate(a, T0);
        Check.eq(4, w.reg.set(0).signers.length);
        byte[] h4 = w.reg.set(0).hash;
        Check.throwsPrefix("state", () -> w.life.leaveAwaiting(w.reg, w.att, w.reg.byId(99), T0));
        w.life.leaveAwaiting(w.reg, w.att, d, T0 + DAY);
        Check.eq(CsUsdcBridge.ST_AWAITING, w.life.state);               // 3 founders left
        Check.eq(CsUsdcBridge.RS_EXITING, d.status);
        Check.isTrue(d.leftInAwaiting, "left in AwaitingVault");
        Check.eq(T0 + DAY, d.exitAt);
        Check.isTrue(!d.inSignerSet, "out of set 0");
        // set 0 is the current founders: re-recorded with nonce 0, so the link attests the vault's set
        Check.eq(1, w.reg.sets.size());
        Check.eq(0L, w.reg.set(0).nonce);
        Check.eq(3, w.reg.set(0).signers.length);
        Check.isTrue(!java.util.Arrays.equals(h4, w.reg.set(0).hash), "new set 0");
        Check.throwsPrefix("state", () -> w.life.leaveAwaiting(w.reg, w.att, d, T0 + DAY));   // already Exiting
        w.life.leaveAwaiting(w.reg, w.att, c, T0 + 2 * DAY);
        Check.eq(CsUsdcBridge.ST_BOOTSTRAP, w.life.state);              // 2 founders: back to Bootstrap
        for (CsUsdcBridge.Relayer r : new CsUsdcBridge.Relayer[] {a, b}) {
            Check.eq(CsUsdcBridge.RS_APPLIED, r.status);
            Check.isTrue(!r.founder && !r.isFounder(), "no founder any more");
            Check.isTrue(!r.inSignerSet, "no set");
            Check.eq(T0, r.appliedAt);                                  // may cancel 7 days after applying
        }
        Check.eq(CsUsdcBridge.RS_EXITING, c.status);
        Check.isTrue(w.reg.sets.isEmpty(), "no signer set without a vault");
        Check.isTrue(w.reg.current() == null, "no current set");
        Check.isTrue(w.life.admitted("any-version", T0 + 3 * DAY), "Bootstrap: any version again");
        // a new activation records a fresh set 0 once 3 applicants qualify again
        CsUsdcBridge.Relayer e = w.add(4);
        long day2 = (T0 + 2 * DAY) / DAY;
        w.allYes(day2, a, b, e);
        w.activate(e, T0 + 2 * DAY + 1);
        Check.eq(0L, w.reg.set(0).nonce);
        Check.eq(3, w.reg.set(0).signers.length);
    }

    /** Activated contract with 3 founders, for the link and vault tests. */
    static World awaiting() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        w.allYes(today, a, b, c);
        w.activate(a, T0);
        return w;
    }

    static void testLinkRefusesWrongSetHashOrChain() {
        World w = awaiting();
        CsUsdcBridge.SignerSetRecord s0 = w.reg.set(0);
        String h = CsUsdcBridge.Hex.of(s0.hash);
        String ok = linkPayload(VAULT, 137, h, "10000.000000", "2000.000000", "0.020000");
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, "0x" + "00".repeat(32), "10000.000000", "2000.000000", "0.020000"), s0, true));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 80002, h, "10000.000000", "2000.000000", "0.020000"), s0, true));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseLink(ok + "|1", s0, true));
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, h, "10000", "2000.000000", "0.020000"), s0, true));       // 6 decimals
        Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, h, "10000.000000", "2000.000000", "0.000000"), s0, true));  // price > 0
        Check.throwsPrefix("address", () -> CsUsdcBridge.Life.parseLink(
                linkPayload("0x" + "00".repeat(20), 137, h, "10000.000000", "2000.000000", "0.020000"), s0, true));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(CsUsdcBridge.USDC_TOKEN, 137, h, "10000.000000", "2000.000000", "0.020000"), s0, true));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT.toUpperCase().replace("0X", "0x"), 137, h, "10000.000000", "2000.000000",
                        "0.020000"), s0, true));
        // the vault constructor's cap rules (BadCapValues): cap ≤ 20,000 while founders reach T, daily ≤ cap/5
        Check.throwsPrefix("cap", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, h, "20000.000001", "2000.000000", "0.020000"), s0, true));
        Check.throwsPrefix("cap", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, h, "10000.000000", "2000.000001", "0.020000"), s0, true));
        Check.throwsPrefix("cap", () -> CsUsdcBridge.Life.parseLink(
                linkPayload(VAULT, 137, h, "1000000.000001", "2000.000000", "0.020000"), s0, false));
        CsUsdcBridge.Life.parseLink(linkPayload(VAULT, 137, h, "30000.000000", "2000.000000", "0.020000"), s0, false);
        Check.throwsPrefix("state", () -> CsUsdcBridge.Life.parseLink(ok, null, true));     // no set 0
        CsUsdcBridge.Life.LinkPayload p = CsUsdcBridge.Life.parseLink(ok, s0, true);
        w.life.applyLink(p, T0 + HOUR);
        Check.eq(CsUsdcBridge.ST_NORMAL, w.life.state);
        Check.eq(T0 + HOUR, w.life.normalSince);
        Check.eq(VAULT, w.life.link.vault);
        Check.eq(137L, w.life.link.chainId);
        Check.eq(CsUsdcBridge.Hex.of(CsUsdcBridge.Eip712.domainVault(137, VAULT)), CsUsdcBridge.Hex.of(w.life.link.domain));
        Check.eq(h, CsUsdcBridge.Hex.of(w.life.link.initialSetHash));
        Check.eq(new BigDecimal("10000.000000"), w.life.vaultView.cap);
        Check.eq(new BigDecimal("2000.000000"), w.life.vaultView.dailyCap);
        Check.eq(0L, w.life.vaultView.nextDepositId);
        Check.eq(new BigDecimal("0.020000"), w.life.conservativePrice);
        Check.isTrue(w.life.link.json().startsWith("{\"vault\":\"" + VAULT + "\",\"chainId\":137,"), w.life.link.json());
    }

    static void testVaultViewKeepsCapWhenStale() {
        World w = awaiting();
        String h = CsUsdcBridge.Hex.of(w.reg.set(0).hash);
        w.life.applyLink(CsUsdcBridge.Life.parseLink(linkPayload(VAULT, 137, h, "10000.000000", "2000.000000",
                "0.020000"), w.reg.set(0), true), T0);
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.PauseState pause = new CsUsdcBridge.PauseState();
        // F13: no vault attestation for 10 days: cap and dailyCap keep the link's values
        long later = T0 + 10 * DAY;
        Check.eq(new BigDecimal("1999.950000"), CsUsdcBridge.Withdrawals.burnNet(new BigDecimal("2000"),
                "0x" + "22".repeat(20), p, pause, w.life, T0));
        Check.throwsPrefix("cap", () -> CsUsdcBridge.Withdrawals.burnNet(new BigDecimal("2000.050001"),
                "0x" + "22".repeat(20), p, pause, w.life, T0));
        // a view attested for hour H lowers the daily cap
        long hour = later / HOUR;
        CsUsdcBridge.VaultView v = CsUsdcBridge.Life.parseVault("600.000000|2|8000.000000|1600.000000|0|0|0");
        Check.isTrue(w.life.applyVault(v, hour, w.reg, later), "applied");
        Check.eq(new BigDecimal("1600.000000"), w.life.vaultView.dailyCap);
        Check.eq(2L, w.life.vaultView.nextDepositId);
        Check.eq(new BigDecimal("600.000000"), w.life.vaultView.userUsdc);
        Check.eq(hour, w.life.vaultView.period);
        Check.eq(later, w.life.vaultView.at);
        // an older period accepted later changes nothing
        CsUsdcBridge.VaultView old = CsUsdcBridge.Life.parseVault("500.000000|1|9000.000000|1800.000000|0|0|0");
        Check.isTrue(!w.life.applyVault(old, hour - 1, w.reg, later + 1), "older view ignored");
        Check.eq(new BigDecimal("1600.000000"), w.life.vaultView.dailyCap);
        // stale again: 30 days without a view keep 1600
        Check.throwsPrefix("cap", () -> CsUsdcBridge.Withdrawals.burnNet(new BigDecimal("1650"),
                "0x" + "22".repeat(20), p, pause, w.life, T0));
        // removedFromVaultAt: a relayer whose exitNonce the vault has applied (C2)
        CsUsdcBridge.Relayer x = w.reg.byId(2);
        x.status = CsUsdcBridge.RS_EXITING;                             // x leaves: set 1 without it
        Check.eq(1L, w.reg.syncSignerSet(later).nonce);
        Check.eq(1L, x.exitNonce);
        w.reg.rotate(w.reg.byId(0), RegistryTest.signer(40), later);   // set 2: a new key
        Check.eq(2L, w.reg.recordSignerSet(later).nonce);
        // requirement e of Task 9: no view of a set never recorded (above the last one): mismatch
        Check.throwsPrefix("mismatch", () -> w.life.applyVault(CsUsdcBridge.Life.parseVault(
                "600.000000|2|8000.000000|1600.000000|3|0|0"), hour + 1, w.reg, later + HOUR));
        w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|2|8000.000000|1600.000000|0|0|0"), hour + 1,
                w.reg, later + HOUR);
        Check.eq(0L, x.removedFromVaultAt);
        w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|2|8000.000000|1600.000000|1|0|0"), hour + 2,
                w.reg, later + 2 * HOUR);
        Check.eq(later + 2 * HOUR, x.removedFromVaultAt);
        w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|2|8000.000000|1600.000000|2|0|0"), hour + 3,
                w.reg, later + 3 * HOUR);
        Check.eq(later + 2 * HOUR, x.removedFromVaultAt);              // set once
        // a newer view with a lower signerNonce than the held one (2): mismatch; an older hour: ignored
        Check.throwsPrefix("mismatch", () -> w.life.applyVault(CsUsdcBridge.Life.parseVault(
                "600.000000|2|8000.000000|1600.000000|1|0|0"), hour + 4, w.reg, later + 4 * HOUR));
        Check.isTrue(!w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|2|8000.000000|1600.000000|1|0|0"),
                hour + 2, w.reg, later + 4 * HOUR), "an older hour with its own older nonce: ignored");
        Check.eq(-1L, w.life.blockDepositLimit);
        // Task 17 ruling b: a withdrawOnly view while Credits is not blocked records no block limit
        w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|9|8000.000000|1600.000000|2|1|5"), hour + 4,
                w.reg, later + 4 * HOUR);
        Check.eq(-1L, w.life.blockDepositLimit);
        w.life.block(later + 4 * HOUR, 3L);
        Check.eq(new BigDecimal("600.000000"), w.life.userUsdcAtBlock);  // the held view at the block
        w.life.applyVault(CsUsdcBridge.Life.parseVault("700.000000|9|8000.000000|1600.000000|2|1|7"), hour + 5,
                w.reg, later + 5 * HOUR);
        Check.eq(7L, w.life.blockDepositLimit);                         // withdrawOnly: the block limit (H6)
        Check.eq(new BigDecimal("700.000000"), w.life.userUsdcAtBlock);  // the vault's own block (§8.10 step 2)
        w.life.applyVault(CsUsdcBridge.Life.parseVault("600.000000|9|8000.000000|1600.000000|2|1|8"), hour + 6,
                w.reg, later + 6 * HOUR);
        Check.eq(7L, w.life.blockDepositLimit);                         // recorded once
        Check.eq(new BigDecimal("700.000000"), w.life.userUsdcAtBlock);
        Check.isTrue(w.life.vaultView.withdrawOnly, "withdrawOnly");
        Check.isTrue(w.life.vaultView.json().startsWith("{\"userUsdc\":\"600.000000\",\"nextDepositId\":9,"),
                w.life.vaultView.json());
    }

    static void testParseVaultFormats() {
        String[] bad = {"", "1|2|3|4|5|0|0", "600.000000|2|8000.000000|1600.000000|0|0",
            "600.000000|02|8000.000000|1600.000000|0|0|0", "600.00000|2|8000.000000|1600.000000|0|0|0",
            "600.000000|2|8000.000000|1600.000000|0|2|0", "600.000000|2|8000.000000|1600.000000|-1|0|0",
            "-1.000000|2|8000.000000|1600.000000|0|0|0", "01.000000|2|8000.000000|1600.000000|0|0|0",
            "600.000000|2|8000.000000|1600.000000|0|0|0|"};
        for (String s : bad) {
            Check.throwsPrefix("mismatch", () -> CsUsdcBridge.Life.parseVault(s));
        }
        CsUsdcBridge.VaultView v = CsUsdcBridge.Life.parseVault("0.000000|0|0.000000|0.000000|0|0|0");
        Check.eq(new BigDecimal("0.000000"), v.userUsdc);
    }

    static void testVersionsAdmittedAtActivation() {
        World w = new World();
        long today = T0 / DAY;
        CsUsdcBridge.Relayer a = w.add(0);
        CsUsdcBridge.Relayer b = w.add(1);
        CsUsdcBridge.Relayer c = w.add(2);
        b.version = "build-b2";                         // b attested with another build after applying
        w.allYes(today, a, b, c);
        Check.isTrue(w.life.admitted("whatever", T0), "Bootstrap: any version");
        Check.isTrue(!w.life.admitted("", T0), "1 to 80 characters");
        Check.isTrue(!w.life.admitted("x".repeat(81), T0), "1 to 80 characters");
        w.activate(a, T0);
        Check.isTrue(w.life.admitted("v1", T0), "v1");
        Check.isTrue(w.life.admitted("build-b2", T0), "build-b2");
        Check.eq(2, w.life.versions.size());
        Check.isTrue(!w.life.admitted("whatever", T0), "not admitted");
    }

    /**
     * §8.10 step 5, Decision 19 (Task 17): bonds stay locked until 365 days after the block when the
     * attested userUsdc is below 1 % of its value at the block (or zero), else until 730 days.
     */
    static void testEndOfLifeRule() {
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        life.vaultView = CsUsdcBridge.Life.parseVault("100000.000000|9|8000.000000|1600.000000|0|0|0");
        life.checkEndOfLife(T0);                                // not blocked: no end-of-life rule
        life.block(T0, 1L);
        Check.isTrue(life.blocked, "blocked");
        Check.eq(T0, life.blockedAt);
        Check.eq(new BigDecimal("100000.000000"), life.userUsdcAtBlock);
        long y1 = T0 + 365 * DAY, y2 = T0 + 730 * DAY;
        life.vaultView.userUsdc = new BigDecimal("999.999999");  // below 1 % of 100,000
        Check.throwsPrefix("time", () -> life.checkEndOfLife(y1 - 1));
        life.checkEndOfLife(y1);
        life.vaultView.userUsdc = new BigDecimal("1000.000000"); // exactly 1 %: not below
        Check.throwsPrefix("time", () -> life.checkEndOfLife(y1));
        Check.throwsPrefix("time", () -> life.checkEndOfLife(y2 - 1));
        life.checkEndOfLife(y2);
        life.vaultView.userUsdc = new BigDecimal("0.000000");
        life.checkEndOfLife(y1);
        // nothing at the block: only an empty vault opens at 365 days
        CsUsdcBridge.Life empty = new CsUsdcBridge.Life(T0);
        empty.vaultView = CsUsdcBridge.Life.parseVault("0.000000|0|8000.000000|1600.000000|0|0|0");
        empty.block(T0, 1L);
        empty.checkEndOfLife(y1);
        empty.vaultView.userUsdc = new BigDecimal("0.000001");
        Check.throwsPrefix("time", () -> empty.checkEndOfLife(y1));
        empty.checkEndOfLife(y2);
    }

    /**
     * Fix round 1, rulings 3 and 4: the 1 % base is the larger of the view held at the Credits block
     * and the first withdrawOnly view attested while blocked; the rule binds the relayers in the vault
     * set at the block only.
     */
    static void testEndOfLifeBaseAndBinding() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        life.vaultView = CsUsdcBridge.Life.parseVault("800.000000|9|8000.000000|1600.000000|0|0|0");
        life.vaultView.period = 1;
        life.block(T0, 1L);
        CsUsdcBridge.Registry sets = new CsUsdcBridge.Registry();     // a recorded set 0 for the view's nonce
        RegistryTest.active(sets, 0, T0);
        RegistryTest.active(sets, 1, T0);
        sets.recordSignerSet(T0);
        life.applyVault(CsUsdcBridge.Life.parseVault("700.000000|9|8000.000000|1600.000000|0|1|9"), 2, sets, T0 + HOUR);
        Check.eq(new BigDecimal("800.000000"), life.userUsdcAtBlock);  // the larger: the Credits block
        Check.eq(9L, life.blockDepositLimit);
        CsUsdcBridge.Relayer a = RegistryTest.active(reg, 0, T0);
        Check.isTrue(!life.boundAtBlock(a), "never a vault signer: not bound");
        a.inSignerSet = true;
        Check.isTrue(life.boundAtBlock(a), "in the set at the block");
        a.inSignerSet = false;
        a.exitNonce = 3L;
        a.removedFromVaultAt = T0 - 1;
        Check.isTrue(!life.boundAtBlock(a), "dropped by the vault before the block");
        a.removedFromVaultAt = T0 + 1;
        Check.isTrue(life.boundAtBlock(a), "dropped after the block");
        a.removedFromVaultAt = 0L;
        Check.isTrue(life.boundAtBlock(a), "left, not yet dropped");
        Check.isTrue(!life.endOfLife(T0 + 365 * DAY), "700 is not below 1 % of 800");
        Check.isTrue(life.endOfLife(T0 + 730 * DAY), "730 days");
    }

    /**
     * Fix round 2: a bound relayer the set could lose (exitNonce, out of the last set) needs the end
     * of life and the vault's removal (+ 30 days); a member that cannot be removed (the set would
     * fall below 2) needs the end of life and userUsdc 0, or 730 days.
     */
    static void testBoundRelease() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        life.vaultView = CsUsdcBridge.Life.parseVault("100000.000000|9|8000.000000|1600.000000|1|1|9");
        life.block(T0, 1L);
        long y1 = T0 + 365 * DAY, y2 = T0 + 730 * DAY;
        CsUsdcBridge.Relayer gone = RegistryTest.active(reg, 0, T0);    // left while the set kept 2: set 2
        gone.exitNonce = 2L;
        CsUsdcBridge.Relayer last = RegistryTest.active(reg, 1, T0);    // one of the last two members
        last.inSignerSet = true;
        Check.isTrue(life.boundAtBlock(gone) && life.boundAtBlock(last), "both bound");
        life.vaultView.userUsdc = new BigDecimal("999.999999");           // below 1 %: end of life at 365 d
        Check.isTrue(life.endOfLife(y1) && !life.finalRelease(y1), "end of life, but funds remain");
        Check.throwsPrefix("time", () -> life.checkBoundRelease(gone, y1 - 1));
        Check.throwsPrefix("state", () -> life.checkBoundRelease(gone, y1));   // the vault shows set 1 only
        life.vaultView.signerNonce = 2L;
        Check.throwsPrefix("time", () -> life.checkBoundRelease(gone, y1));    // no removal seen yet
        gone.removedFromVaultAt = y1 - 30 * DAY;
        life.checkBoundRelease(gone, y1);
        Check.throwsPrefix("time", () -> life.checkBoundRelease(last, y1));
        Check.isTrue(!life.boundReleaseOk(last, y1), "not without throwing either");
        life.vaultView.userUsdc = new BigDecimal("0.000000");             // (a) the vault is empty, but
        Check.throwsPrefix("time", () -> life.checkBoundRelease(last, y1));   // no view attested after the block
        life.blockDepositLimit = 9L;                                     // a withdrawOnly view while blocked
        life.checkBoundRelease(last, y1);
        Check.isTrue(life.finalRelease(y1), "final release");
        life.vaultView.userUsdc = new BigDecimal("5000.000000");          // (b) 730 days in any case
        Check.throwsPrefix("time", () -> life.checkBoundRelease(last, y2 - 1));
        life.checkBoundRelease(last, y2);
        Check.isTrue(life.boundReleaseOk(last, y2), "ok at 730 days");
    }

    /**
     * Fix round 3: finalRelease is the fallback of every bound relayer, also one the set could lose
     * whose set the vault never applies; the zero path needs a view attested after the block.
     */
    static void testFinalReleaseFallback() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        life.state = CsUsdcBridge.ST_NORMAL;
        life.vaultView = CsUsdcBridge.Life.parseVault("0.000000|9|8000.000000|1600.000000|0|0|0");   // pre-block zero
        life.block(T0, 1L);
        long y1 = T0 + 365 * DAY, y2 = T0 + 730 * DAY;
        Check.isTrue(life.endOfLife(y1), "zero: end of life at 365 days");
        Check.isTrue(!life.finalRelease(y1), "a zero without a view attested after the block does not count");
        Check.isTrue(life.finalRelease(y2), "730 days in any case");
        CsUsdcBridge.Relayer gone = RegistryTest.active(reg, 0, T0);    // left with a set of 2: set 2
        gone.exitNonce = 2L;                                             // the vault never applies it
        Check.throwsPrefix("state", () -> life.checkBoundRelease(gone, y1));
        Check.throwsPrefix("state", () -> life.checkBoundRelease(gone, y2 - 1));
        life.checkBoundRelease(gone, y2);                               // the final fallback
        CsUsdcBridge.Relayer last = RegistryTest.active(reg, 1, T0);
        last.inSignerSet = true;
        Check.throwsPrefix("time", () -> life.checkBoundRelease(last, y1));
        life.blockDepositLimit = 9L;                                     // a withdrawOnly view attested while blocked
        Check.isTrue(life.finalRelease(y1), "an attested empty vault after the block");
        life.checkBoundRelease(last, y1);
        life.checkBoundRelease(gone, y1);                               // the same fallback for both
    }
}
