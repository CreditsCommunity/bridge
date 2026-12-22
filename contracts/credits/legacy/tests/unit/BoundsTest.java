import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.math.BigDecimal;
import java.util.Map;

/**
 * Bounded state, compaction and the lazy work budget (Task 18; §5.1, §5.11, Decision 30): every
 * collection of the state refuses (`limit`) or evicts beyond its bound AS IMPLEMENTED (holders
 * 14,000, 1,000 orders per side and 2,100 book records, 16 payees, 1,024 claims, MINT_WINDOW 256,
 * WITHDRAWAL_BUCKET 256 folded every 1,024 roots, 256 owed and 8 departed shares, 3 open proposals
 * per creator plus 4 reserved, ...); Lazy.run takes at most 50 units per call and resumes; Slashed
 * and Rejected records are compacted through Registry.compact; getBounds reports every collection.
 */
final class BoundsTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;
    static final BigDecimal ONE = BigDecimal.ONE;

    private static BigDecimal d(String s) {
        return new BigDecimal(s);
    }

    // ---- the areas of one contract, fresh -------------------------------------------------------

    static final class Areas {
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        CsUsdcBridge.Params params = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Ledger ledger = new CsUsdcBridge.Ledger();
        CsUsdcBridge.PauseState pause = new CsUsdcBridge.PauseState();
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        CsUsdcBridge.Mints mints = new CsUsdcBridge.Mints();
        CsUsdcBridge.Rewards rewards = new CsUsdcBridge.Rewards();
        CsUsdcBridge.Withdrawals withdrawals = new CsUsdcBridge.Withdrawals();
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        CsUsdcBridge.Attest attest = new CsUsdcBridge.Attest();
        CsUsdcBridge.Trust trust = new CsUsdcBridge.Trust();
        CsUsdcBridge.Digests digests = new CsUsdcBridge.Digests();
        CsUsdcBridge.Voters voters = new CsUsdcBridge.Voters();
        CsUsdcBridge.Book book = new CsUsdcBridge.Book();
        CsUsdcBridge.Band band = new CsUsdcBridge.Band();
        CsUsdcBridge.Gov gov = new CsUsdcBridge.Gov();
        String caller;

        CsUsdcBridge.Lazy lazy() {
            return new CsUsdcBridge.Lazy(life, params, ledger, pause, cs, mints, rewards, withdrawals, reg, attest,
                    trust, digests, voters, book, band, gov, GovTest.SELF, caller);
        }

        /** Normal, linked, with n Active relayers (slots 0..n-1). */
        Areas normal(int n) {
            for (int i = 0; i < n; i++) {
                RegistryTest.active(reg, i, T0 - DAY);
            }
            life.state = CsUsdcBridge.ST_NORMAL;
            life.vaultView = CsUsdcBridge.Life.parseVault("0.000000|0|10000.000000|2000.000000|0|0|0");
            life.conservativePrice = d("0.020000");
            life.versions.put("v1", Long.MAX_VALUE);
            return this;
        }

        CsUsdcBridge.World world() {
            return new CsUsdcBridge.World(params, life, reg, pause, mints, cs, GovTest.SELF);
        }
    }

    // ---- every collection refuses or evicts beyond its bound --------------------------------------

    /** One assertion (at least) per collection of the state, at the bound as implemented. */
    static void testEveryCollectionRefusesBeyondBound() throws Exception {
        // Ledger: holders 14,000 (HOLDER_CAP; the mint is exempt, known risk 1), allowances 20 per owner, 512 in all
        Check.eq(14000, CsUsdcBridge.MAX_HOLDERS);
        CsUsdcBridge.Ledger led = StateBudgetTest.ledger();
        Check.eq(CsUsdcBridge.MAX_HOLDERS, led.holders());
        Check.throwsPrefix("limit", () -> led.transfer(Keys.wallet(1, 0), Keys.wallet(99, 1), d("5")));
        Check.throwsPrefix("limit", () -> led.approve(Keys.wallet(1, 999), Keys.wallet(98, 1), ONE));
        CsUsdcBridge.Ledger own = StateBudgetTest.balances(1);
        for (int i = 0; i < CsUsdcBridge.MAX_ALLOWANCES; i++) {
            own.approve(Keys.wallet(1, 0), Keys.wallet(97, i), ONE);
        }
        Check.throwsPrefix("limit", () -> own.approve(Keys.wallet(1, 0), Keys.wallet(97, 99), ONE));

        // CsBook: claims 1,024, return addresses 512, bond deposits 64 (eviction of a stale one, else limit)
        CsUsdcBridge.CsBook cs = StateBudgetTest.csBook();
        Check.eq(1024L, CsUsdcBridge.MAX_CLAIMABLE);
        Check.throwsPrefix("limit", () -> cs.credit(Keys.wallet(96, 0), ONE));
        cs.credit(Keys.wallet(96, 0), BigDecimal.ZERO);                 // nothing to add: no entry
        Check.eq(CsUsdcBridge.MAX_RETURN_ADDRESSES, cs.ret.length / CsUsdcBridge.CsBook.RET);
        Check.throwsPrefix("limit", () -> cs.setReturn(StateBudgetTest.wallet(4, CsUsdcBridge.MAX_RETURN_ADDRESSES),
                Keys.wallet(95, 0)));
        Check.throwsPrefix("limit", () -> cs.addBondDeposit(Keys.wallet(94, 0), d("10000"), d("100000"), T0 + 63));

        // Mints: pending and mintedAbove inside MINT_WINDOW (256); records and recent mint times 256; conflicts 16
        Check.eq(256L, CsUsdcBridge.MINT_WINDOW);
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long next = Long.MAX_VALUE / 2;
        Check.throwsPrefix("limit", () -> m.approve(MintsTest.data(CsUsdcBridge.MINT_WINDOW, "1"), 0, 1L, 1, T0, next,
                -1L));
        for (long id = 0; id < CsUsdcBridge.MAX_MINT_RECORDS + 40; id++) {
            m.approve(MintsTest.data(id, "1"), 0, 1L, 1, T0, next, -1L);      // T = 1: minted at once
        }
        Check.eq(CsUsdcBridge.MAX_MINT_RECORDS, m.records.size());
        Check.eq(CsUsdcBridge.MAX_MINT_RECORDS, m.recentMintCount());
        CsUsdcBridge.Mints full = StateBudgetTest.mints();
        Check.eq(CsUsdcBridge.MAX_CONFLICTS, full.conflicts.size());   // MAX_CONFLICTS + 2 raised, oldest evicted
        Check.eq((int) CsUsdcBridge.MINT_WINDOW, full.pending.size());

        // Withdrawals: 2 x 256 - 1 records kept, the rest folded into roots (< 1,024) and 256 fold roots; then limit
        CsUsdcBridge.Withdrawals w = StateBudgetTest.withdrawals();
        Check.eq((int) (2 * CsUsdcBridge.WITHDRAWAL_BUCKET - 1), w.kept());
        Check.isTrue(w.roots.length / 32 < CsUsdcBridge.ROOT_FOLD, "bucket roots below ROOT_FOLD");
        java.lang.reflect.Field nf = CsUsdcBridge.Withdrawals.class.getDeclaredField("next");
        nf.setAccessible(true);
        nf.setLong(w, CsUsdcBridge.Withdrawals.MAX_WITHDRAWALS);
        Check.throwsPrefix("limit", () -> w.add(0, Keys.wallet(1, 0), RegistryTest.evm(0x40, 1), "", "", ONE, T0));

        // Registry: 64 records (Rejected ones included), 8 applications, 2,048 signer keys, 16 keys per
        // relayer, 64 signer sets in full and 256 older hashes (oldest dropped)
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < CsUsdcBridge.MAX_APPLIED; i++) {
            RegistryTest.add(reg, i, T0);
        }
        Check.throwsPrefix("limit", () -> RegistryTest.add(reg, 100, T0));
        for (CsUsdcBridge.Relayer r : reg.relayers.values()) {
            r.status = r.id == 0L ? CsUsdcBridge.RS_APPLIED : CsUsdcBridge.RS_ACTIVE;
        }
        for (int i = CsUsdcBridge.MAX_APPLIED; i < CsUsdcBridge.MAX_RELAYERS; i++) {
            RegistryTest.active(reg, i, T0);
        }
        CsUsdcBridge.Voters.reject(reg.relayers.get(0L), T0);         // Rejected with its bond: still counted
        Check.throwsPrefix("limit", () -> RegistryTest.add(reg, 100, T0));
        Check.eq(CsUsdcBridge.MAX_RELAYERS, reg.relayers.size());
        CsUsdcBridge.Registry big = StateBudgetTest.registry();
        Check.eq(CsUsdcBridge.MAX_SIGNER_HISTORY, big.signerCount());
        Check.throwsPrefix("limit", () -> big.checkNew(Keys.wallet(93, 0), RegistryTest.evm(0x31, 1),
                RegistryTest.evm(0x32, 1)));
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, big.setCount());
        Check.eq(CsUsdcBridge.MAX_OLD_SET_HASHES, big.olderSetHashCount());
        CsUsdcBridge.Relayer r0 = reg.relayers.get((long) CsUsdcBridge.MAX_APPLIED);
        r0.keys = CsUsdcBridge.MAX_KEYS_PER_RELAYER;
        Check.throwsPrefix("limit", () -> reg.rotate(r0, RegistryTest.evm(0x33, 1), T0));
        reg.recordSignerSet(T0);
        long first = reg.olderFirst;
        for (int k = 0; k < CsUsdcBridge.MAX_SIGNER_SETS + 3; k++) {
            reg.relayers.get((long) CsUsdcBridge.MAX_APPLIED + 1 + (k % 2)).status =
                    k % 2 == 0 ? CsUsdcBridge.RS_INACTIVE : CsUsdcBridge.RS_ACTIVE;
            reg.recordSignerSet(T0 + k);
        }
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, reg.setCount());
        Check.eq(4, reg.olderSetHashCount());
        Check.eq(first, reg.olderFirst);

        // Attest: 4 hashes per key, 2 periods per kind (30 report days), 64 payee lists per epoch,
        // 8 report chunks waiting; Trust: 1,024 wallets
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
            a.submitExact(CsUsdcBridge.K_VAULT, 7, 0, AttestTest.h(k + 1), k, all);
        }
        java.util.Arrays.fill(a.tally(CsUsdcBridge.K_VAULT, 7, 0).states, CsUsdcBridge.Tally.DONE);
        Check.throwsPrefix("limit", () -> a.submitExact(CsUsdcBridge.K_VAULT, 7, 0, AttestTest.h(9), 9, all));
        a.submitExact(CsUsdcBridge.K_VAULT, 8, 0, AttestTest.h(1), 0, all);
        a.submitExact(CsUsdcBridge.K_VAULT, 9, 0, AttestTest.h(1), 0, all);       // drops period 7
        Check.eq(2, a.periods(CsUsdcBridge.K_VAULT));
        Check.throwsPrefix("time", () -> a.submitExact(CsUsdcBridge.K_VAULT, 6, 0, AttestTest.h(1), 0, all));
        for (int day = 0; day < CsUsdcBridge.TRUST_WINDOW; day++) {
            a.submitExact(CsUsdcBridge.K_PARTICIPATION, 1000 + day, 0, AttestTest.h(1), 0, all);
        }
        Check.throwsPrefix("limit", () -> a.submitExact(CsUsdcBridge.K_PARTICIPATION, 2000, 0, AttestTest.h(1), 0, all));
        for (int id = 0; id < CsUsdcBridge.MAX_RELAYERS; id++) {
            a.submitExact(CsUsdcBridge.K_PAYEES, 3, 1000 + id, AttestTest.h(1), 0, all);
        }
        Check.throwsPrefix("limit", () -> a.submitExact(CsUsdcBridge.K_PAYEES, 3, 5000, AttestTest.h(1), 0, all));
        Check.isTrue(StateBudgetTest.attest().exact.size() <= CsUsdcBridge.Attest.MAX_TALLIES, "exact keys bounded");
        long active = AttestTest.slots(0, 16);
        byte[] keys = AttestTest.keysOf(java.util.stream.IntStream.range(100, 170).toArray());
        byte[] lh = CsUsdcBridge.Keccak.hash(keys);
        byte[] c1 = java.util.Arrays.copyOfRange(keys, 64 * 32, keys.length);
        CsUsdcBridge.Attest b = new CsUsdcBridge.Attest();
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        for (int dd = 0; dd < CsUsdcBridge.MAX_REPORT_BODIES; dd++) {
            AttestTest.send(b, tr, 70 + dd, 1, 2, lh, c1, AttestTest.h(11), 0, 7, active);
        }
        Check.eq(CsUsdcBridge.MAX_REPORT_BODIES, b.waitingBodies());
        AttestTest.send(b, tr, 79, 1, 2, lh, c1, AttestTest.h(11), 0, 6, active);
        Check.throwsPrefix("limit", () -> b.report(tr, 79, 1, 2, lh, c1, AttestTest.h(11), 6, active, false, 100));
        CsUsdcBridge.Trust t = StateBudgetTest.trust();
        Check.eq(CsUsdcBridge.MAX_RECENT_TRUSTED, t.recentCount());
        Check.throwsPrefix("limit", () -> t.acceptReport(30_000 - 2, java.util.Collections.singletonList(
                Keys.wallet(92, 0)), 30_000));

        // Digests: 2 periods, one hash per slot (≤ 64 each)
        CsUsdcBridge.Digests dg = StateBudgetTest.digests();
        dg.snapshot(1002, ONE, 0L, 0L, 0L);
        dg.submit(1002, AttestTest.h(5), 0);
        Check.eq(CsUsdcBridge.Digests.KEPT, dg.periods());
        Check.throwsPrefix("limit", () -> dg.submit(1002, AttestTest.h(6), 0));

        // Voters: 1,024 slots, none evictable: limit
        CsUsdcBridge.Voters vs = new CsUsdcBridge.Voters();
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            vs.setEligibility(vs.register(Keys.wallet(91, i), T0), 1, T0 / DAY);
        }
        Check.throwsPrefix("limit", () -> vs.register(Keys.wallet(91, 5000), T0 + DAY));

        // Gov: 3 open per creator, 32 open with the last 4 reserved, 48 records, 4 reserve lists of 16 payees
        GovTest.Env e = GovTest.env(16);
        for (int i = 0; i < CsUsdcBridge.Gov.MAX_OPEN_PER_CREATOR; i++) {
            GovTest.propose(e, "param", "swapFee", "0.00" + (i + 2), T0);
        }
        Check.throwsPrefix("limit", () -> GovTest.propose(e, "param", "swapFee", "0.009", T0));
        int made = CsUsdcBridge.Gov.MAX_OPEN_PER_CREATOR;
        for (int c = 1; made < CsUsdcBridge.Gov.MAX_OPEN - CsUsdcBridge.Gov.RESERVED_OPEN; c++) {
            for (int i = 0; i < CsUsdcBridge.Gov.MAX_OPEN_PER_CREATOR
                    && made < CsUsdcBridge.Gov.MAX_OPEN - CsUsdcBridge.Gov.RESERVED_OPEN; i++, made++) {
                e.gov.propose("param", "swapFee", "0.00" + (i + 2), GovTest.rel(e, c), T0, e.w);
            }
        }
        Check.throwsPrefix("limit", () -> e.gov.propose("param", "swapFee", "0.002", GovTest.rel(e, 15), T0, e.w));
        e.gov.propose("block", "", "", GovTest.rel(e, 15), T0, e.w);            // a reserved slot
        Check.eq(CsUsdcBridge.Gov.MAX_OPEN - CsUsdcBridge.Gov.RESERVED_OPEN + 1, e.gov.openCount(T0, false));
        Check.throwsPrefix("limit", () -> CsUsdcBridge.Rewards.parsePayees(payees(CsUsdcBridge.Rewards.MAX_PAYEES + 1)));
        CsUsdcBridge.Gov g = StateBudgetTest.gov();
        for (byte[] x : g.props.values()) {                 // all open automatic ones: none can be evicted
            CsUsdcBridge.Recs.putLong(x, CsUsdcBridge.Gov.CREATED, T0);
            CsUsdcBridge.Recs.putLong(x, CsUsdcBridge.Gov.PASSED, 0L);
            CsUsdcBridge.Recs.putLong(x, CsUsdcBridge.Gov.EXECUTED, 0L);
            x[CsUsdcBridge.Gov.FLAGS] = (byte) CsUsdcBridge.Gov.F_AUTO;
        }
        Check.eq(CsUsdcBridge.Gov.MAX_PROPOSALS, g.props.size());
        GovTest.Env f = GovTest.env(3);
        f.gov.props.putAll(g.props);
        Check.throwsPrefix("limit", () -> f.gov.propose("block", "", "", GovTest.rel(f, 0), T0, f.w));
        Check.eq(CsUsdcBridge.Gov.MAX_RESERVE_LISTS, g.listsOpen(T0));
        Check.eq(16, CsUsdcBridge.Gov.MAX_RESERVE_PAYEES);

        // Life: 16 versions (a 17th admitVersion is refused)
        GovTest.Env v = GovTest.env(3);
        for (int i = 1; i < CsUsdcBridge.MAX_VERSIONS; i++) {
            v.life.versions.put("v" + (i + 1), Long.MAX_VALUE);
        }
        Check.throwsPrefix("limit", () -> GovTest.propose(v, "admitVersion", "v99", "", T0));

        // Book: 1,000 open orders per side, 2,100 records, 20 per wallet
        Check.eq(1000, CsUsdcBridge.MAX_SIDE_ORDERS);
        Check.eq(2100, CsUsdcBridge.MAX_BOOK_RECORDS);
        CsUsdcBridge.Book bk = StateBudgetTest.book();
        // records: the oldest closed bid is evicted (its CS to the maker's claim) while a claim slot takes it
        Check.throwsPrefix("limit", () -> bk.ask(Keys.wallet(90, 0), d("10"), d("0.01"), T0,
                StateBudgetTest.csBook()));
        bk.ask(Keys.wallet(90, 0), d("10"), d("0.01"), T0, new CsUsdcBridge.CsBook());
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, bk.records());
        CsUsdcBridge.Book side = new CsUsdcBridge.Book();
        for (int i = 0; i < CsUsdcBridge.MAX_SIDE_ORDERS; i++) {
            side.placeAsk(Keys.wallet(89, i / CsUsdcBridge.MAX_ORDERS_PER_WALLET), d("10"), d("0.01"), T0);
        }
        Check.throwsPrefix("limit", () -> side.placeAsk(Keys.wallet(88, 0), d("10"), d("0.01"), T0));  // not better
        Check.throwsPrefix("limit", () -> side.placeBid(Keys.wallet(89, 0), d("0.1"), d("0.01"), T0));  // 20 per wallet

        // Band: the current day and 7 complete days
        Check.eq(CsUsdcBridge.Band.MAX_DAYS, StateBudgetTest.band().days.size());

        // Rewards: payee lists 16 (above), 8 departed shares, 256 owed wallets (an entry that would need a
        // 257th is kept, nothing changes), one pending share per slot
        RewardsTest.testDepartedWriteFailsClosed();
        CsUsdcBridge.Registry rw = RewardsTest.world(1);
        CsUsdcBridge.Rewards rr = RewardsTest.started(rw);
        RewardsTest.fullParticipation(rr, rw.activeMask());
        RewardsTest.seedOwed(rr, 84, CsUsdcBridge.Rewards.MAX_OWED);
        rr.csBought = d("5.000000");
        rr.roll(T0 + CsUsdcBridge.Rewards.EPOCH_MS, rw);
        CsUsdcBridge.CsBook fullCs = new CsUsdcBridge.CsBook();
        for (int i = 0; fullCs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            fullCs.credit(Keys.wallet(60, i), ONE);
        }
        Check.eq(0, rr.close(CsUsdcBridge.Rewards.MAX_ALLOCATIONS, fullCs));
        Check.eq(CsUsdcBridge.Rewards.MAX_OWED, rr.owedCount());
        Check.eq(1, rr.pending.size());

        // Pause: 64 pausers per episode, a reason of 80 characters
        CsUsdcBridge.PauseState ps = StateBudgetTest.pause();
        CsUsdcBridge.Relayer pr = RegistryTest.add(new CsUsdcBridge.Registry(), 7, T0);
        Check.throwsPrefix("limit", () -> ps.pause(pr, "paused", T0));
        Check.throwsPrefix("limit", () -> new CsUsdcBridge.PauseState().pause(pr,
                "x".repeat(CsUsdcBridge.PauseState.MAX_REASON + 1), T0));
    }

    /** A payee list of n entries (whole CS, descending). */
    static String payees(int n) {
        StringBuilder sb = new StringBuilder();
        for (int j = 0; j < n; j++) {
            sb.append(sb.length() == 0 ? "" : ",").append(Keys.wallet(42, j)).append(':').append(1000 - j);
        }
        return sb.toString();
    }

    /** Carry b: a CS return address is a canonical base58 Credits address of 32 bytes, at most 512 of them. */
    static void testReturnAddressBounded() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        String w = Keys.wallet(80, 0);
        b.credit(w, ONE);
        Check.throwsPrefix("address", () -> b.setReturn(w, "not-base58-0OIl"));
        Check.throwsPrefix("address", () -> b.setReturn(w, "1" + Keys.wallet(80, 1)));      // 33 bytes
        Check.throwsPrefix("address", () -> b.setReturn(w, "x".repeat(10_000)));
        b.setReturn(w, Keys.wallet(80, 1));
        Check.eq(Keys.wallet(80, 1), b.returnOf(w));
    }

    /** Carry c: CsBook keeps no transient field; the eviction is reported by the payment's result. */
    static void testCsBookHasNoTransientFields() {
        for (java.lang.reflect.Field f : CsUsdcBridge.CsBook.class.getDeclaredFields()) {
            Check.isTrue(!java.lang.reflect.Modifier.isTransient(f.getModifiers()), "transient " + f.getName());
        }
        CsUsdcBridge.BondPaid p = new CsUsdcBridge.CsBook().payBond(Keys.wallet(81, 0), d("10000"), d("100000"), T0,
                null);
        Check.eq("10000.000000", p.total.toPlainString());
        Check.isTrue(p.evictedWallet == null && p.evictedAmount == null, "nothing evicted");
    }

    // ---- the lazy budget ----------------------------------------------------------------------------

    /** n pending mint entries (one approval each, T = 7) first approved at T0. */
    static void pendingMints(CsUsdcBridge.Mints m, int n) {
        for (long id = 0; id < n; id++) {
            m.approve(MintsTest.data(id, "1"), 0, 1L, 7, T0, Long.MAX_VALUE / 2, -1L);
        }
        Check.eq(n, m.pending.size());
    }

    /** Decision 30, §5.11: 200 expired pending mints take 4 calls of 50; each call stays within 50. */
    static void testLazyBudget50() {
        Areas x = new Areas();
        pendingMints(x.mints, 200);
        long now = T0 + CsUsdcBridge.MINT_EXPIRY_MS + 1;
        int[] left = {150, 100, 50, 0};
        for (int call = 0; call < 4; call++) {
            int used = x.lazy().run(now, CsUsdcBridge.MAX_LAZY);
            Check.eq(50, used);
            Check.eq(left[call], x.mints.pending.size());
        }
        Check.eq(0, x.lazy().run(now, CsUsdcBridge.MAX_LAZY));
    }

    /**
     * In Normal the steps share the budget in the fixed order and resume: the fixed steps (band
     * roll, snapshot, slot) first, then the mint expiry, then the proposal removals.
     */
    static void testLazySharedBudgetResumes() {
        Areas x = new Areas().normal(3);
        pendingMints(x.mints, 60);
        CsUsdcBridge.World w = x.world();
        for (int i = 0; i < 9; i++) {           // 9 proposals that fail at their voting end, removed 21 days later
            x.gov.propose("param", "swapFee", "0.00" + (2 + i / 3), x.reg.relayers.get((long) (i % 3)),
                    T0 - 6 * DAY + i, w);
        }
        int props = x.gov.props.size();
        Check.eq(9, props);
        long now = T0 + CsUsdcBridge.MINT_EXPIRY_MS + 1;      // > 14 + 21 days: decided and removable
        CsUsdcBridge.Lazy l = x.lazy();
        Check.eq(50, l.run(now, CsUsdcBridge.MAX_LAZY));
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_BAND]);
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_SNAPSHOT]);
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_SLOT]);
        Check.eq(47, l.spent[CsUsdcBridge.Lazy.S_MINTS]);
        Check.eq(0, l.spent[CsUsdcBridge.Lazy.S_PROPOSALS]);
        Check.eq(13, x.mints.pending.size());
        Check.eq(props, x.gov.props.size());
        // the next call in the same hour: the 13 mints, then the proposals (decided, then removed)
        l = x.lazy();
        int used = l.run(now, CsUsdcBridge.MAX_LAZY);
        Check.eq(0, l.spent[CsUsdcBridge.Lazy.S_SLOT]);
        Check.eq(13, l.spent[CsUsdcBridge.Lazy.S_MINTS]);
        Check.eq(2 * props, l.spent[CsUsdcBridge.Lazy.S_PROPOSALS]);
        Check.eq(13 + 2 * props, used);
        Check.eq(0, x.gov.props.size());
        Check.eq(0, x.lazy().run(now, CsUsdcBridge.MAX_LAZY));
    }

    /**
     * §5.1 voters: a stale voter (no accepted positive value for 90 days, also one accepted false) is
     * evicted lazily; a voter accepted false more recently stays visible until a registration needs
     * its slot (Task 10 behaviour, pinned by test_admission.py).
     */
    static void testVotersEvictedLazily() {
        Areas x = new Areas().normal(3);
        long day = T0 / DAY;
        int a = x.voters.register(Keys.wallet(70, 0), T0);
        int b = x.voters.register(Keys.wallet(70, 1), T0);
        int c = x.voters.register(Keys.wallet(70, 2), T0 + 10 * DAY);
        x.voters.setEligibility(a, 1, day);
        x.voters.setEligibility(b, 0, day);
        CsUsdcBridge.Lazy l = x.lazy();
        l.run(T0 + DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(0, l.spent[CsUsdcBridge.Lazy.S_VOTERS]);
        Check.eq(0, x.voters.eligible(b));                          // accepted false: still registered
        l = x.lazy();
        l.run(T0 + 90 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(2, l.spent[CsUsdcBridge.Lazy.S_VOTERS]);         // a and b: no positive value for 90 days
        Check.isTrue(x.voters.get(a) == null && x.voters.get(b) == null, "stale: evicted");
        Check.eq(1, x.voters.count());
        l = x.lazy();
        l.run(T0 + 100 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_VOTERS]);         // c, never attested, 90 days after registering
        Check.eq(0, x.voters.count());
        Check.eq(0, x.voters.slots());                              // the table shrinks
        // a voter whose vote is marked on an open application is never evicted
        Areas y = new Areas().normal(3);
        int s = y.voters.register(Keys.wallet(71, 0), T0);
        y.voters.setEligibility(s, 0, day);
        CsUsdcBridge.Relayer app = RegistryTest.add(y.reg, 9, T0);
        app.voted = new byte[CsUsdcBridge.MAX_VOTERS / 8];
        app.voted[0] = 1;
        y.lazy().run(T0 + 90 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(y.voters.get(s) != null, "held by an open application");
    }

    // ---- compaction -----------------------------------------------------------------------------------

    /** Every record not Slashed or Rejected back to Active (the lazy epoch rolls of a test may flag participation). */
    static void revive(Areas x) {
        for (CsUsdcBridge.Relayer r : x.reg.relayers.values()) {
            if (r.status == CsUsdcBridge.RS_INACTIVE) {
                r.status = CsUsdcBridge.RS_ACTIVE;
                r.inactiveReasons = 0;
            }
        }
    }

    /** Relayers 0 .. n-1 vote yes on proposal id at now. */
    static void yes(Areas x, long id, int n, long now) {
        for (int i = 0; i < n; i++) {
            x.gov.vote(id, x.reg.byId(i).slot, true, now, x.world());
        }
    }

    /**
     * N10 and fix round 1: a Slashed record stays 30 days after the slash, until its automatic
     * pay-prover proposal exists (created after the compaction step, Decision 30), while a reserve
     * proposal concerning it is open, and while its reserve is not empty up to max(slashedAt,
     * appealAt) + 90 days; then Registry.compact: slot and wallets free, the nonce floor kept, the
     * leftover reserve in the pool (slashReserveCs unchanged, nothing stranded).
     */
    static void testSlashedCompactedAfter30DaysWithoutOpenReserveProposal() {
        Areas x = new Areas().normal(7);
        CsUsdcBridge.Relayer s = RegistryTest.active(x.reg, 7, T0 - DAY);
        s.bindNonce = 41L;
        x.reg.slash(s, RegistryTest.node(500), T0);
        int slot = s.slot;
        BigDecimal reserve = x.reg.slashReserveCs;
        x.lazy().run(T0 + 30 * DAY - 1, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(7L) != null && !s.proverProposal, "kept before 30 days");
        CsUsdcBridge.Lazy l = x.lazy();
        l.run(T0 + 30 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(0, l.spent[CsUsdcBridge.Lazy.S_COMPACT]);         // its pay-prover proposal is not created yet
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_AUTO]);
        Check.isTrue(s.proverProposal, "the automatic proposal");
        x.lazy().run(T0 + 31 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(7L) != null, "kept while the reserve proposal is open");
        x.lazy().run(T0 + 60 * DAY, CsUsdcBridge.MAX_LAZY);         // the proposal failed at day 44
        Check.isTrue(x.reg.byId(7L) != null, "a reserve is left: kept up to slashedAt + 90 days");
        x.lazy().run(T0 + 90 * DAY - 1, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(7L) != null, "kept");
        l = x.lazy();
        l.run(T0 + 90 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(1, l.spent[CsUsdcBridge.Lazy.S_COMPACT]);
        Check.isTrue(x.reg.byId(7L) == null, "compacted");
        Check.eq(41L, (long) x.reg.nonceFloor(s.nodeWallet));
        Check.eq(0, reserve.compareTo(x.reg.slashReserveCs));
        Check.eq(0, reserve.compareTo(x.reg.pooledReserveCs));     // nothing stranded: the pool holds it
        Check.isTrue(x.reg.byNodeWallet(s.nodeWallet) == null, "node wallet free");
        Check.isTrue(x.reg.bySlot(slot) == null, "slot free");
        Check.isTrue(x.reg.hasSigner(s.evmSigner), "the key stays (M1)");
        Check.throwsPrefix("state", () -> x.reg.compact(x.reg.byId(0L), T0));    // a live record never
    }

    /**
     * Fix round 1: an appeal on day 29 can still propose `return` until appealAt + 90 days (60 days
     * after the 30); executed, the reserve is empty and the record goes at the next call. A record is
     * kept while a reserve proposal concerning it is open, even past the cap.
     */
    static void testAppealOnDay29KeepsTheReturnPossible() {
        Areas x = new Areas().normal(7);
        CsUsdcBridge.Relayer p = RegistryTest.active(x.reg, 7, T0 - DAY);
        CsUsdcBridge.Relayer q = RegistryTest.active(x.reg, 8, T0 - DAY);
        x.reg.slash(p, RegistryTest.node(500), T0);
        x.reg.slash(q, RegistryTest.node(500), T0);
        x.reg.appeal(p, "0x" + "ab".repeat(32), T0 + 29 * DAY);
        x.reg.appeal(q, "0x" + "cd".repeat(32), T0 + 29 * DAY);
        x.lazy().run(T0 + 88 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(7L) != null && x.reg.byId(8L) != null, "both kept: reserve left, before the cap");
        revive(x);
        long id = x.gov.propose("reserve", "7", "return", x.reg.byId(0L), T0 + 88 * DAY, x.world());
        yes(x, id, 5, T0 + 88 * DAY);
        long q2 = x.gov.propose("reserve", "8", "return", x.reg.byId(1L), T0 + 110 * DAY, x.world());
        x.gov.execute(id, T0 + 109 * DAY, x.world());
        Check.eq(0, RegistryTest.BOND.compareTo(x.cs.claimableOf(p.csReturn)));
        Check.eq(0, p.reserveCs.signum());
        x.lazy().run(T0 + 110 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(7L) == null, "reserve empty: compacted");
        x.lazy().run(T0 + 119 * DAY + 1, CsUsdcBridge.MAX_LAZY);   // past q's cap, its return proposal open
        Check.isTrue(x.reg.byId(8L) != null, "kept while a reserve proposal is open");
        Check.eq(0, x.reg.pooledReserveCs.signum());
        x.lazy().run(T0 + 124 * DAY, CsUsdcBridge.MAX_LAZY);        // failed at its voting end
        Check.isTrue(x.reg.byId(8L) == null, "compacted");
        Check.eq(0, RegistryTest.BOND.compareTo(x.reg.pooledReserveCs));
        Check.eq(0, RegistryTest.BOND.compareTo(x.reg.slashReserveCs));
        Check.isTrue(q2 > id, "two proposals");
    }

    /** Fix round 1: the pooled reserve is spent by a two-thirds `reserve`/`pool` reimbursement of an attested list. */
    static void testPooledReserveSpentByProposal() {
        GovTest.Env e = GovTest.env(7);
        BigDecimal pool = d("100000.000000");
        e.reg.pooledReserveCs = pool;
        e.reg.slashReserveCs = pool;
        Check.throwsPrefix("mismatch", () -> GovTest.propose(e, "reserve", "pool", "return", T0));
        String payee = Keys.wallet(85, 0);
        String payload = "pool|reimburse|" + payee + ":60000.000000";
        byte[] h = CsUsdcBridge.Keccak.hash(payload.getBytes(java.nio.charset.StandardCharsets.US_ASCII));
        long id = GovTest.propose(e, "reserve", "pool", "reimburse|" + CsUsdcBridge.Hex.of(h), T0);
        byte[] list = CsUsdcBridge.Gov.parseReservePayees(payee + ":60000.000000");
        e.gov.attachPayees(id, CsUsdcBridge.Registry.POOL, list, h, e.w);
        GovTest.votes(e, id, 5, T0 + DAY);
        e.gov.execute(id, T0 + 21 * DAY, e.w);
        Check.eq(0, d("60000").compareTo(e.cs.claimableOf(payee)));
        Check.eq(0, d("40000").compareTo(e.reg.pooledReserveCs));
        Check.eq(0, d("40000").compareTo(e.reg.slashReserveCs));      // I4: claims + reserve unchanged in all
        Check.isTrue(e.reg.reserve(CsUsdcBridge.Registry.POOL).json().contains("\"amount\":\"40000.000000\""),
                "getReserve(-1) shows the pool");
    }

    /**
     * Finding 10 and fix round 1: a Rejected record is compacted once its bond is withdrawn and keeps
     * the nonce floor; a bond never withdrawn goes to csReturn 30 days after the rejection (lazy, when
     * a claim slot takes it, never while paused, never by the record's own call).
     */
    static void testRejectedCompactedAfterBondWithdrawn() {
        Areas x = new Areas().normal(3);
        CsUsdcBridge.Relayer r = RegistryTest.add(x.reg, 5, T0);
        r.bindNonce = 9L;
        CsUsdcBridge.Voters.reject(r, T0 + 14 * DAY);
        Check.throwsPrefix("state", () -> x.reg.compact(r, T0 + 21 * DAY));      // the bond is still held
        r.bondCs = CsUsdcBridge.Amt.ZERO;                                         // withdrawBond credited it
        x.reg.compact(r, T0 + 21 * DAY);
        Check.isTrue(x.reg.byId(r.id) == null, "compacted");
        Check.eq(9L, (long) x.reg.nonceFloor(r.nodeWallet));
        // never withdrawn: the lazy step credits csReturn and compacts, 30 days after the rejection
        CsUsdcBridge.Relayer q = RegistryTest.add(x.reg, 6, T0);
        CsUsdcBridge.Voters.reject(q, T0 + 14 * DAY);
        x.lazy().run(T0 + 44 * DAY - 1, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(q.id) != null, "kept for 30 days");
        // M2: never in the record's own call (its withdrawBond on day 30 or later must find it)
        x.caller = q.nodeWallet;
        x.lazy().run(T0 + 44 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(q.id) != null && q.bondCs.signum() > 0, "the caller's own record");
        x.caller = null;
        // I2: not while paused
        x.pause.on = true;
        x.lazy().run(T0 + 44 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(q.id) != null && q.bondCs.signum() > 0, "paused: kept");
        x.pause.on = false;
        // a full claim table without room: the bond stays, the record waits
        for (int i = 0; x.cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            x.cs.credit(Keys.wallet(61, i), ONE);
        }
        CsUsdcBridge.Lazy l = x.lazy();
        l.run(T0 + 44 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.eq(0, l.spent[CsUsdcBridge.Lazy.S_COMPACT]);
        Check.isTrue(x.reg.byId(q.id) != null && q.bondCs.signum() > 0, "waits for a claim slot");
        x.cs.takeForDelivery(Keys.wallet(61, 0));
        x.lazy().run(T0 + 45 * DAY, CsUsdcBridge.MAX_LAZY);
        Check.isTrue(x.reg.byId(q.id) == null, "compacted");
        Check.eq(0, RegistryTest.BOND.compareTo(x.cs.claimableOf(q.csReturn)));
        Check.eq(1L, (long) x.reg.nonceFloor(q.nodeWallet));
    }

    /**
     * Fix round 1 (security): a new application on a full table evicts the oldest Rejected record
     * whose bond may leave (7 days after the rejection, not paused, a claim slot for csReturn): the
     * bond to csReturn, the record compacted with its nonce floor; none such: `limit`.
     */
    static void testFullTableEvictsOldestRejected() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
            RegistryTest.active(reg, i, T0);
        }
        CsUsdcBridge.Relayer a = reg.byId(3L);
        CsUsdcBridge.Relayer b = reg.byId(9L);
        a.status = CsUsdcBridge.RS_APPLIED;
        b.status = CsUsdcBridge.RS_APPLIED;
        a.bindNonce = 5L;
        CsUsdcBridge.Voters.reject(b, T0 + DAY);
        CsUsdcBridge.Voters.reject(a, T0 + 2 * DAY);
        CsUsdcBridge.CsBook cs = new CsUsdcBridge.CsBook();
        long t = T0 + 2 * DAY + CsUsdcBridge.REJECTED_EXIT_MS;
        Check.isTrue(reg.rejectedVictim(T0 + DAY + CsUsdcBridge.REJECTED_EXIT_MS - 1, false, cs) == null,
                "not before 7 days (proofs keep their target)");
        Check.isTrue(reg.rejectedVictim(t, true, cs) == null, "never while paused");
        Check.eq(9L, reg.rejectedVictim(t, false, cs).id);          // the oldest rejection first
        for (int i = 0; cs.claimableCount() < CsUsdcBridge.MAX_CLAIMABLE; i++) {
            cs.credit(Keys.wallet(62, i), ONE);
        }
        Check.isTrue(reg.rejectedVictim(t, false, cs) == null, "no claim slot: none (applyRelayer refuses limit)");
        Check.throwsPrefix("limit", () -> RegistryTest.add(reg, 100, t));
        cs.takeForDelivery(Keys.wallet(62, 0));
        CsUsdcBridge.Relayer v = reg.rejectedVictim(t, false, cs);
        reg.evictRejected(v, cs, t);
        Check.eq(CsUsdcBridge.MAX_RELAYERS - 1, reg.relayers.size());
        Check.eq(0, RegistryTest.BOND.compareTo(cs.claimableOf(b.csReturn)));
        Check.eq(1L, (long) reg.nonceFloor(b.nodeWallet));
        RegistryTest.add(reg, 100, t);                              // the application fits now
        Check.eq(CsUsdcBridge.MAX_RELAYERS, reg.relayers.size());
    }

    /** M1: the proposal step never exceeds its budget (each change charged before it is made). */
    static void testProposalStepNeverExceedsBudget() {
        for (int budget : new int[] {49, 50}) {
            GovTest.Env e = GovTest.env(16);
            for (int i = 0; i < 25; i++) {          // 25 proposals, each decided then removed: 2 units
                e.gov.propose("param", "swapFee", "0.002", GovTest.rel(e, i / 3), T0 + i, e.w);
            }
            int used = e.gov.proposals(T0 + 60 * DAY, e.w, budget);
            Check.eq(budget, used);
            Check.eq(25 - budget / 2, e.gov.props.size());
        }
    }

    // ---- getBounds -----------------------------------------------------------------------------------

    static void testGetBoundsReportsEveryCollection() {
        Areas x = new Areas().normal(3);
        x.cs.credit(Keys.wallet(82, 0), ONE);
        String j = x.lazy().bounds(T0);
        Map<String, Object> o = TestJson.obj(TestJson.parse(j));
        String[] names = {"holders", "allowances", "claims", "returnAddresses", "bondDeposits", "pendingMints",
            "mintedAbove", "mintRecords", "recentMints", "mintConflicts", "withdrawalRecords", "withdrawalRoots",
            "withdrawalFolds", "relayers", "applications", "signerKeys", "nonceFloors", "signerSets",
            "olderSetHashes", "setMembers", "attestTallies", "attestLists", "reportBodies", "recentTrusted",
            "digestPeriods", "voters", "proposals", "openProposals", "autoProposals", "reserveLists",
            "reservePayees", "versions", "asks", "bids", "bookRecords", "bandDays", "payeeLists", "payees",
            "pendingShares", "departedShares", "owed", "pausers"};
        Check.eq(names.length, o.size());
        for (String n : names) {
            Map<String, Object> e = TestJson.obj(o.get(n));
            Check.isTrue(e != null && e.containsKey("size") && e.containsKey("bound"), n);
        }
        Check.eq("14000", TestJson.obj(o.get("holders")).get("bound"));
        Check.eq("1", TestJson.obj(o.get("claims")).get("size"));
        Check.eq("3", TestJson.obj(o.get("relayers")).get("size"));
        Check.eq("64", TestJson.obj(o.get("relayers")).get("bound"));
        Check.eq("2100", TestJson.obj(o.get("bookRecords")).get("bound"));
        Check.eq("16", TestJson.obj(o.get("payees")).get("bound"));
        Check.eq("256", TestJson.obj(o.get("owed")).get("bound"));
    }

    // ---- timing at the bounds ------------------------------------------------------------------------

    static byte[] freeze(Object o) throws Exception {
        ByteArrayOutputStream b = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(b)) {
            out.writeObject(o);
        }
        return b.toByteArray();
    }

    static Object thaw(byte[] b) throws Exception {
        try (ObjectInputStream in = new ObjectInputStream(new ByteArrayInputStream(b))) {
            return in.readObject();
        }
    }

    /**
     * The state at the bounds for the timing, frozen: every structure of StateBudgetTest, Normal and
     * not blocked, an epoch roll due (k = 1) whose participation rule flags more than 15 relayers, a
     * band roll of one day, the hour's snapshot and a buyback slot of 25 fills in a book of
     * 1,000 asks inside the band. profile chooses which step then takes the rest of the budget:
     * 0 the mint expiry (every pending entry expired), 1 the proposals (48 removable), 2 the relayer
     * compaction (32 Slashed records due), 3 the voter eviction (1,024 voters stale for 90 days).
     */
    static byte[] worstState(int profile, long now) throws Exception {
        Areas x = new Areas();
        x.life = StateBudgetTest.life();
        x.life.blocked = false;
        x.life.migrationAt = 0L;
        x.life.blockDepositLimit = -1L;
        x.ledger = StateBudgetTest.ledger();
        x.cs = StateBudgetTest.csBook();
        x.mints = StateBudgetTest.mints();
        x.withdrawals = StateBudgetTest.withdrawals();
        x.reg = StateBudgetTest.registry();
        x.attest = StateBudgetTest.attest();
        x.trust = StateBudgetTest.trust();
        x.digests = StateBudgetTest.digests();
        x.voters = StateBudgetTest.voters();
        x.gov = StateBudgetTest.gov();
        x.rewards = StateBudgetTest.rewards();
        x.rewards.epochStart = now - CsUsdcBridge.Rewards.EPOCH_MS - CsUsdcBridge.HOUR_MS;
        x.rewards.lastSlot = now / CsUsdcBridge.HOUR_MS - 1;
        x.rewards.lastDay = now / DAY - 1;
        CsUsdcBridge.Relayer[] bySlot = x.reg.slotTable();
        for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
            CsUsdcBridge.Recs.putLong(x.rewards.pending.get((long) i), 56, bySlot[i].id);
            x.rewards.done[2 * i] = 1;                          // low: the participation rule flags many
            x.rewards.expected[2 * i] = 10;
            x.rewards.done[2 * i + 1] = 0;
            x.rewards.expected[2 * i + 1] = 10;
            bySlot[i].proverProposal = true;
            bySlot[i].slashedAt = now - 120 * DAY;
            if (bySlot[i].status == CsUsdcBridge.RS_APPLIED) {
                bySlot[i].status = CsUsdcBridge.RS_ACTIVE;
            }
        }
        for (long[] e : x.mints.pending.values()) {
            e[CsUsdcBridge.Mints.E_TIME] = profile == 0 ? now - 31 * DAY : now - DAY;
        }
        for (int i = 0; i < x.mints.recentMintCount(); i++) {
            CsUsdcBridge.Recs.putLong(x.mints.recentMintAt, i * CsUsdcBridge.Mints.RM + 8, profile == 0 ? T0 : now);
        }
        for (byte[] e : x.gov.props.values()) {
            CsUsdcBridge.Recs.putLong(e, CsUsdcBridge.Gov.CREATED, profile == 1 ? now - 80 * DAY : now - DAY);
            CsUsdcBridge.Recs.putLong(e, CsUsdcBridge.Gov.PASSED, 0L);
            CsUsdcBridge.Recs.putLong(e, CsUsdcBridge.Gov.EXECUTED, profile == 1 ? now - 60 * DAY : 0L);
            e[CsUsdcBridge.Gov.FLAGS] = 0;
        }
        if (profile == 2) {
            for (int i = 0; i < 32; i++) {
                bySlot[i].status = CsUsdcBridge.RS_SLASHED;
                bySlot[i].bondCs = CsUsdcBridge.Amt.ZERO;
            }
        }
        for (int s = 0; s < CsUsdcBridge.MAX_VOTERS; s++) {
            x.voters.setEligibility(s, 1, profile == 3 ? now / DAY - 100 : now / DAY);
        }
        x.book = new CsUsdcBridge.Book();
        for (int i = 0; i < CsUsdcBridge.MAX_SIDE_ORDERS; i++) {
            x.book.placeAsk(StateBudgetTest.wallet(15, i / CsUsdcBridge.MAX_ORDERS_PER_WALLET), d("10"),
                    d("0.020000"), T0 + i);
        }
        x.band = new CsUsdcBridge.Band();
        x.band.roll(now / DAY - 1, x.params, d("0.020000"));
        x.rewards.buybackFund = d("1000000.000000");
        x.rewards.sliceBudget = d("1000.000000");
        return freeze(new Object[] {x.life, x.ledger, x.cs, x.mints, x.withdrawals, x.reg, x.attest, x.trust,
            x.digests, x.voters, x.gov, x.rewards, x.book, x.band, x.pause, x.params});
    }

    static Areas thawAreas(byte[] frozen) throws Exception {
        Object[] c = (Object[]) thaw(frozen);
        Areas y = new Areas();
        y.life = (CsUsdcBridge.Life) c[0];
        y.ledger = (CsUsdcBridge.Ledger) c[1];
        y.cs = (CsUsdcBridge.CsBook) c[2];
        y.mints = (CsUsdcBridge.Mints) c[3];
        y.withdrawals = (CsUsdcBridge.Withdrawals) c[4];
        y.reg = (CsUsdcBridge.Registry) c[5];
        y.attest = (CsUsdcBridge.Attest) c[6];
        y.trust = (CsUsdcBridge.Trust) c[7];
        y.digests = (CsUsdcBridge.Digests) c[8];
        y.voters = (CsUsdcBridge.Voters) c[9];
        y.gov = (CsUsdcBridge.Gov) c[10];
        y.rewards = (CsUsdcBridge.Rewards) c[11];
        y.book = (CsUsdcBridge.Book) c[12];
        y.band = (CsUsdcBridge.Band) c[13];
        y.pause = (CsUsdcBridge.PauseState) c[14];
        y.params = (CsUsdcBridge.Params) c[15];
        return y;
    }

    /**
     * The worst lazy call at the bounds (§5.11: well under 1 s), JIT on, a fresh copy of the state per
     * call, for each step that can take the rest of the budget (worstState). Prints best and worst
     * warm times per profile.
     */
    static void testLazyWorstCallTiming() throws Exception {
        long now = T0 + 400 * DAY + 30 * 60_000L;
        long worstAll = 0L;
        String[] names = {"mint expiry", "proposals", "compaction", "voter eviction"};
        int[] step = {CsUsdcBridge.Lazy.S_MINTS, CsUsdcBridge.Lazy.S_PROPOSALS, CsUsdcBridge.Lazy.S_COMPACT,
            CsUsdcBridge.Lazy.S_VOTERS};
        for (int profile = 0; profile < 4; profile++) {
            byte[] frozen = worstState(profile, now);
            long best = Long.MAX_VALUE;
            long worst = 0L;
            int[] spent = null;
            Areas last = null;
            for (int k = 0; k < 6; k++) {
                Areas y = thawAreas(frozen);
                last = y;
                CsUsdcBridge.Lazy l = y.lazy();
                long t = System.nanoTime();
                int used = l.run(now, CsUsdcBridge.MAX_LAZY);
                long ns = System.nanoTime() - t;
                Check.eq(CsUsdcBridge.MAX_LAZY, used);
                best = Math.min(best, ns);
                worst = k == 0 ? worst : Math.max(worst, ns);
                spent = l.spent;
            }
            System.out.println("    lazy run at the bounds, " + names[profile] + ": best " + best / 1000
                    + " us, worst warm " + worst / 1000 + " us; units " + java.util.Arrays.toString(spent));
            Check.eq(CsUsdcBridge.MAX_STATUS_UPDATES - 1, spent[CsUsdcBridge.Lazy.S_ROLL]);
            Check.eq(1, spent[CsUsdcBridge.Lazy.S_SLOT]);
            Check.eq(CsUsdcBridge.MAX_SIDE_ORDERS - CsUsdcBridge.Rewards.MAX_SLOT_FILLS,
                    last.book.asks.length / CsUsdcBridge.Book.ASK);        // the slot bought 25 asks
            Check.isTrue(spent[step[profile]] > 0, names[profile] + " took the rest");
            worstAll = Math.max(worstAll, worst);
        }
        Check.isTrue(worstAll < 250_000_000L, "a lazy call at the bounds well under 1 s: " + worstAll / 1000 + " us");
    }
}
