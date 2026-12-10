import java.io.ByteArrayOutputStream;
import java.io.ObjectOutputStream;
import java.math.BigDecimal;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * The whole contract state at the worst case of every structure built so far, serialized (D24:
 * state ≤ 2 MB; budget 1,600 KB = 2 MB − 20 %; about 20 ms per MB per call on both executors).
 * The balances are at MAX_HOLDERS and every bounded structure at its bound; the maps that have no
 * bound in code are filled with the assumptions below (printed by the test). The per-structure
 * breakdown is printed so the bounds can be weighed against each other.
 *
 * A regular *Test: unit.sh runs it by default, so CI enforces the budget from now on.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final int BUDGET = 1600 * 1024;

    static final int HOLDERS = CsUsdcBridge.MAX_HOLDERS;    // csUSDC balances: the cap (D24)
    // assumptions for the maps that have no bound in code
    static final int ALLOWANCES = CsUsdcBridge.MAX_ALLOWANCE_ENTRIES;      // bound in code (D24)
    static final int CLAIMABLE = (int) CsUsdcBridge.MAX_CLAIMABLE;               // bound in code (D24)
    static final int RETURN_ADDRESSES = CsUsdcBridge.MAX_RETURN_ADDRESSES;  // bound in code (D24)
    // withdrawal roots: at most ROOT_FOLD - 1 open bucket roots and MAX_ROOT_FOLDS fold roots (in code)

    static String wallet(int tag, int i) {
        byte[] k = new byte[32];
        for (int j = 0; j < 32; j++) {
            k[j] = (byte) (0x5a ^ (j * 31) ^ tag);
        }
        k[0] = (byte) tag;
        k[1] = (byte) (i >> 16);
        k[2] = (byte) (i >> 8);
        k[3] = (byte) i;
        return CsUsdcBridge.Base58.encode(k);
    }

    static String evm(int tag, int i) {
        byte[] a = new byte[20];
        for (int j = 0; j < 20; j++) {
            a[j] = (byte) (0x33 + j * 7);
        }
        a[0] = (byte) tag;
        a[17] = (byte) (i >> 16);
        a[18] = (byte) (i >> 8);
        a[19] = (byte) i;
        return CsUsdcBridge.Hex.of(a);
    }

    static int ser(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        return bytes.size();
    }

    /** n balances of 123,456.789012 csUSDC, built directly (keys ascending) instead of n inserts. */
    static CsUsdcBridge.Ledger balances(int n) {
        CsUsdcBridge.Ledger l = new CsUsdcBridge.Ledger();
        int len = CsUsdcBridge.Ledger.BAL;
        byte[] bal = new byte[n * len];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(1, i), 0, bal, i * len, 32);
            CsUsdcBridge.Recs.putLong(bal, i * len + 32, 123_456_789_012L);
        }
        l.bal = bal;
        l.totalSupply = new BigDecimal("123456.789012").multiply(BigDecimal.valueOf(n));
        return l;
    }

    static CsUsdcBridge.Ledger ledger() {
        CsUsdcBridge.Ledger l = balances(HOLDERS);
        for (int a = 0; a < ALLOWANCES; a++) {
            int o = a / CsUsdcBridge.MAX_ALLOWANCES;
            l.approve(Keys.wallet(1, o), wallet(2, o * 100 + a % CsUsdcBridge.MAX_ALLOWANCES),
                    new BigDecimal("1000.000001"));
        }
        Check.throwsPrefix("limit", () -> l.approve(Keys.wallet(1, 999), wallet(2, 99_999), BigDecimal.ONE));
        Check.eq(HOLDERS, l.holders());
        Check.eq(ALLOWANCES, l.allowanceCount());
        return l;
    }

    static CsUsdcBridge.CsBook csBook() {
        CsUsdcBridge.CsBook b = new CsUsdcBridge.CsBook();
        for (int i = 0; i < CsUsdcBridge.MAX_BOND_DEPOSITS; i++) {
            b.putBondDeposit(wallet(3, i), new BigDecimal("90000.000000"), T0 + i);
        }
        for (int i = 0; i < CLAIMABLE; i++) {
            b.credit(wallet(4, i), new BigDecimal("12345.678901"));
        }
        for (int i = 0; i < RETURN_ADDRESSES; i++) {
            b.setReturn(wallet(4, i), wallet(5, i));
        }
        return b;
    }

    /**
     * The order book at its bound (Task 12, fix round 1): MAX_BOOK_RECORDS bid records (a bid record
     * is the longest: it also holds the CS filled into it, ruling b): MAX_SIDE_ORDERS open bids and
     * the rest closed bids awaiting collection (an ask record is shorter, so open asks in their place
     * weigh less), 20 per wallet, large amounts, distinct prices. The holder
     * slots the book reserves need no state of their own: holders() + reserved ≤ MAX_HOLDERS, so the
     * ledger at MAX_HOLDERS entries is already the worst case of the balances they turn into.
     */
    static CsUsdcBridge.Book book() {
        CsUsdcBridge.Book b = new CsUsdcBridge.Book();
        int len = CsUsdcBridge.Book.BID;
        for (int i = 0; i < CsUsdcBridge.MAX_BOOK_RECORDS; i++) {
            if (b.openBids() >= CsUsdcBridge.MAX_SIDE_ORDERS) {    // the bid side is full: close its first open bid
                for (int c = 0; ; c++) {
                    if (CsUsdcBridge.Recs.getLong(b.bids, c * len + CsUsdcBridge.Book.REM) > 0) {
                        CsUsdcBridge.Recs.putLong(b.bids, c * len + CsUsdcBridge.Book.REM, 0L);
                        break;
                    }
                }
            }
            b.placeBid(wallet(15, i / CsUsdcBridge.MAX_ORDERS_PER_WALLET), new BigDecimal("123456.789012"),
                    new BigDecimal("0.012345").add(BigDecimal.valueOf(i, 6)), T0 + i);
        }
        for (int i = 0; i < CsUsdcBridge.MAX_BOOK_RECORDS; i++) {
            CsUsdcBridge.Recs.putLong(b.bids, i * len + CsUsdcBridge.Book.FILLED, 999_999_999_999_999L);
        }
        b.bidFilledCs = new BigDecimal("2099999999999.997900");
        Check.eq(CsUsdcBridge.MAX_SIDE_ORDERS, b.orderCount());
        Check.eq(CsUsdcBridge.MAX_BOOK_RECORDS, b.records());
        return b;
    }

    /**
     * The daily band at its bound (Task 13): the current day and 7 complete days of volumes, every
     * BigDecimal large (qualifying fills of 10^8 CS at 999,999.999999), the last price and the
     * reference large too.
     */
    static CsUsdcBridge.Band band() {
        CsUsdcBridge.Params p = CsUsdcBridge.Params.initial();
        CsUsdcBridge.Band b = new CsUsdcBridge.Band();
        b.roll(T0 / CsUsdcBridge.DAY_MS - 40, p, new BigDecimal("999999.999999"));
        for (int k = 0; k <= 40; k++) {                         // day 40: the current day
            long day = T0 / CsUsdcBridge.DAY_MS - 40 + k;
            for (int f = 0; f < 3; f++) {
                CsUsdcBridge.Fill x = new CsUsdcBridge.Fill();
                x.maker = wallet(16, f);
                x.taker = wallet(17, f);
                x.price = new BigDecimal("999999.999999");
                x.cs = new BigDecimal("99999999.999999");
                x.usdc = x.price.multiply(x.cs).setScale(6, java.math.RoundingMode.CEILING);
                b.record(x, x.taker, day, p.bandMinTrade);
            }
            if (k < 40) {
                b.roll(day + 1, p, null);
            }
        }
        Check.eq(CsUsdcBridge.Band.MAX_DAYS, b.days.size());
        return b;
    }

    /** As MintsTest.testWorstCaseSerializedSize: full pending window and full records, 3 hashes each. */
    static CsUsdcBridge.Mints mints() {
        CsUsdcBridge.Mints m = new CsUsdcBridge.Mints();
        long all = -1L;
        long next = Long.MAX_VALUE / 2;
        int w = (int) CsUsdcBridge.MINT_WINDOW;
        for (long id = 0; id < w; id++) {
            CsUsdcBridge.MintData a = MintsTest.data(id, "100");
            m.approve(a, 0, all, 2, T0, next, -1L);
            m.approve(a, 1, all, 2, T0, next, -1L);
            for (int k = 1; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(MintsTest.data(id, String.valueOf(100 + k)), 1 + k, all, 2, T0, next, -1L);
            }
            if (id < CsUsdcBridge.MAX_CONFLICTS + 2) {
                m.approve(MintsTest.data(id, "101"), 40, all, 2, T0, next, -1L);
            }
        }
        for (long id = w; id < 2L * w; id++) {
            for (int k = 0; k < CsUsdcBridge.MAX_MINT_HASHES; k++) {
                m.approve(MintsTest.data(id, String.valueOf(1 + k)), 50 + k, all, 7, T0 + id, next, -1L);
            }
        }
        return m;
    }

    /** The largest record window (KEEP - 1 records, half of them kind 1), ROOT_FOLD - 1 bucket roots, every fold root. */
    static CsUsdcBridge.Withdrawals withdrawals() {
        CsUsdcBridge.Withdrawals w = new CsUsdcBridge.Withdrawals();
        int bucket = (int) CsUsdcBridge.WITHDRAWAL_BUCKET;
        BigDecimal net = new BigDecimal("123456.789012");
        for (long i = 0; i < 3L * bucket - 1; i++) {
            if (i % 2 == 0) {
                w.add(0, wallet(6, (int) i), evm(0x40, (int) i), "", "", net, T0 + i);
            } else {
                w.add(1, wallet(6, (int) i), evm(0x41, (int) i), wallet(7, (int) i), evm(0x42, (int) i), net, T0 + i);
            }
        }
        byte[] roots = java.util.Arrays.copyOf(w.roots, 32 * (CsUsdcBridge.ROOT_FOLD - 1));
        for (int b = w.roots.length / 32; b < CsUsdcBridge.ROOT_FOLD - 1; b++) {
            System.arraycopy(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(b)), 0, roots, 32 * b, 32);
        }
        w.roots = roots;
        byte[] folds = new byte[32 * CsUsdcBridge.MAX_ROOT_FOLDS];
        for (int f = 0; f < CsUsdcBridge.MAX_ROOT_FOLDS; f++) {
            System.arraycopy(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(1_000_000 + f)), 0, folds, 32 * f, 32);
        }
        w.folds = folds;
        return w;
    }

    /**
     * 64 live relayers with the longest URL and node API and 4 orphan marks; MAX_SIGNER_HISTORY
     * keys: 63 rotations (each recording a set of 64, so 64 sets are kept in full) and compacted
     * records of one key each for the rest, which puts the nonce floors at their largest (a floor
     * costs as much as a key, so churn beats rotations); the older-set hashes at their bound.
     */
    static CsUsdcBridge.Registry registry() {
        CsUsdcBridge.Registry reg = new CsUsdcBridge.Registry();
        BigDecimal bond = new BigDecimal("100000.000000");
        String url = "https://" + "u".repeat(CsUsdcBridge.MAX_URL - 8);
        String api = "a".repeat(CsUsdcBridge.MAX_NODE_API);
        String version = "f".repeat(64);
        int rotations = CsUsdcBridge.MAX_SIGNER_SETS - 1;
        int churn = CsUsdcBridge.MAX_SIGNER_HISTORY - CsUsdcBridge.MAX_RELAYERS - rotations;
        int key = 0;
        for (int i = 0; i < churn; i++) {
            CsUsdcBridge.Relayer r = reg.add(wallet(8, i), evm(0x50, i), evm(0x60, key++), wallet(9, i), url, api,
                    version, bond, T0);
            r.status = CsUsdcBridge.RS_CANCELLED;
            r.bondCs = CsUsdcBridge.Amt.ZERO;
            r.bindNonce = 1_000_000L + i;
            reg.compact(r, T0);
        }
        CsUsdcBridge.Relayer[] live = new CsUsdcBridge.Relayer[CsUsdcBridge.MAX_RELAYERS];
        for (int i = 0; i < live.length; i++) {
            live[i] = reg.add(wallet(10, i), evm(0x70, i), evm(0x60, key++), wallet(11, i), url, api, version,
                    bond, T0);
            live[i].status = CsUsdcBridge.RS_ACTIVE;
            live[i].founder = true;
            live[i].founderKey = live[i].evmSigner;
            live[i].orphanTimes = new long[] {T0, T0 + 1, T0 + 2, T0 + 3};
            live[i].appealHash = "0x" + "e".repeat(64);
            live[i].appealAt = T0 + i;                          // Task 18 fix round 1
            // Task 11: the reserve part of a slashed record, on every live record (an over-estimate: a
            // slashed record holds no vote data and no bond, the reserve lives as long as the record)
            live[i].reserveCs = new BigDecimal("99999999.999999");
            live[i].proverShare = new BigDecimal("9999999.999999");
            live[i].prover = wallet(14, i);
            live[i].slashedAt = T0 + i;
            live[i].proverProposal = true;
        }
        reg.recordSignerSet(T0);
        for (int k = 0; k < rotations; k++) {
            CsUsdcBridge.Relayer r = live[k % live.length];
            reg.rotate(r, evm(0x60, key++), T0 + k);
            reg.recordSignerSet(T0 + k);
        }
        byte[] older = java.util.Arrays.copyOf(reg.olderSetHashes, 32 * CsUsdcBridge.MAX_OLD_SET_HASHES);
        for (int i = reg.olderSetHashCount(); i < CsUsdcBridge.MAX_OLD_SET_HASHES; i++) {
            System.arraycopy(CsUsdcBridge.Keccak.hash(CsUsdcBridge.Eip712.u64(i)), 0, older, 32 * i, 32);
        }
        reg.olderSetHashes = older;
        reg.slashReserveCs = new BigDecimal("6399999999.999936");
        reg.pooledReserveCs = new BigDecimal("6399999999.999936");     // the pooled reserve (Task 18 fix round 1)
        for (int i = 0; i < CsUsdcBridge.MAX_APPLIED; i++) {   // the open applications with full vote data (Task 10)
            CsUsdcBridge.Relayer r = live[live.length - 1 - i];
            r.status = CsUsdcBridge.RS_APPLIED;
            r.voteEnd = T0 + CsUsdcBridge.VOTE_MS;
            r.passedAt = T0 + 1;
            r.voted = new byte[CsUsdcBridge.MAX_VOTERS / 8];
            java.util.Arrays.fill(r.voted, (byte) -1);
            r.votedRelayerMask = -1L;
            r.yesRelayerMask = -1L;
            r.votesYesVoters = 600;
            r.votesYesRelayers = 64;
            r.votesNo = 424;
        }
        Check.eq(CsUsdcBridge.MAX_SIGNER_HISTORY, reg.signerCount());
        Check.eq(churn, reg.nonceFloorCount());
        Check.eq(CsUsdcBridge.MAX_SIGNER_SETS, reg.setCount());
        Check.eq(CsUsdcBridge.MAX_RELAYERS, reg.current().signers.length);
        return reg;
    }

    /** AttestTest.testWorstCaseSize's structures in one Attest, plus voters at their bound (2 days). */
    static CsUsdcBridge.Attest attest() {
        CsUsdcBridge.Attest a = new CsUsdcBridge.Attest();
        long all = -1L;
        int waiting = 0;
        for (long day = 0; day < CsUsdcBridge.TRUST_WINDOW; day++) {
            for (int chunk = 0; chunk < 2; chunk++) {
                for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                    for (int s = 16 * k; s < 16 * k + 16; s++) {
                        a.submitExact(CsUsdcBridge.K_PARTICIPATION, 1000 + day, chunk,
                                AttestTest.h(1000 * (int) day + 10 * chunk + k), s, all);
                    }
                }
                CsUsdcBridge.Tally t = a.tally(CsUsdcBridge.K_PARTICIPATION, 1000 + day, chunk);
                t.evicted = -1L;
                for (int k = 0; k < t.n(); k++) {
                    boolean body = waiting < CsUsdcBridge.MAX_REPORT_BODIES;
                    t.states[k] = body ? CsUsdcBridge.Tally.ACCEPTED : CsUsdcBridge.Tally.DONE;
                    t.info[k] = new byte[body ? 33 + 64 * 32 : 33];
                    waiting += body ? 1 : 0;
                }
            }
        }
        long[] subjects = new long[64];
        int[][] values = new int[64][];
        for (int i = 0; i < 64; i++) {
            subjects[i] = i;
            values[i] = new int[] {i % 2, 1, 0};
        }
        int per = CsUsdcBridge.REPORT_CHUNK;
        int chunks = CsUsdcBridge.Attest.listChunks(CsUsdcBridge.K_VOTERS);
        for (long day = 50; day < 52; day++) {
            for (int s = 0; s < 64; s++) {
                a.submitElements(CsUsdcBridge.K_CONDITIONS, day, s, subjects, values);
                for (int c = 0; c < chunks; c++) {          // every voter in its chunk (Task 10)
                    long[] voters = new long[per];
                    int[] votes = new int[per];
                    for (int i = 0; i < per; i++) {
                        voters[i] = c * per + i;
                        votes[i] = (c * per + i) % 2;
                    }
                    a.submitChunk(CsUsdcBridge.K_VOTERS, day, c, s, voters, votes);
                }
            }
        }
        String[] kinds = {CsUsdcBridge.K_VAULT, CsUsdcBridge.K_LINK, CsUsdcBridge.K_RESERVE_PAYEES,
            CsUsdcBridge.K_PAYEES};
        for (String kind : kinds) {
            // payees: chunk = relayer id (Task 15), large ids for the longest keys
            int base = CsUsdcBridge.K_PAYEES.equals(kind) ? 1_000_000_000 : 0;
            for (long period = 0; period < 2; period++) {
                for (int chunk = 0; chunk < CsUsdcBridge.Attest.maxChunks(kind); chunk++) {
                    for (int k = 0; k < CsUsdcBridge.MAX_ATTEST_HASHES; k++) {
                        a.submitExact(kind, period, base + chunk, AttestTest.h(k + 1), k, all);
                    }
                }
            }
        }
        return a;
    }

    /**
     * Rewards at their bound (Task 15): every slot's counters, 64 payee lists of MAX_PAYEES entries,
     * MAX_OWED owed wallets, an open close of 64 eligible relayers, large amounts.
     */
    static CsUsdcBridge.Rewards rewards() {
        CsUsdcBridge.Rewards r = new CsUsdcBridge.Rewards();
        BigDecimal big = new BigDecimal("123456789012.345678");
        r.buybackFund = big;
        r.epochFund = big;
        r.sliceBudget = new BigDecimal("734861839.359200");
        r.csBought = big;
        r.carry = big;
        r.slotCs = big;
        r.slotSpent = big;
        r.epochStart = T0;
        r.epochIndex = 1L << 40;
        r.lastSlot = T0 / 3_600_000L;
        r.lastDay = T0 / 86_400_000L;
        r.fundClosed = true;                    // Task 17: a blocked fund distribution under way
        r.fundMask = -1L;
        r.fundShare = Long.MAX_VALUE / 7;
        r.fundIds = new long[CsUsdcBridge.MAX_RELAYERS];        // fix round 1: the relayer ids of the freeze
        for (int i = 0; i < r.fundIds.length; i++) {
            r.fundIds[i] = Long.MAX_VALUE - i;
        }
        for (int i = 0; i < r.done.length; i++) {
            r.done[i] = Long.MAX_VALUE / 3 - i;
            r.expected[i] = Long.MAX_VALUE / 2 - i;
        }
        for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
            r.condDay[i] = r.lastDay;
            r.repDay[i] = r.lastDay - 1;
        }
        int n = CsUsdcBridge.MAX_RELAYERS;
        int m = CsUsdcBridge.Rewards.MAX_PAYEES;
        for (int i = 0; i < n; i++) {
            byte[] list = new byte[m * CsUsdcBridge.Rewards.PAYEE];
            for (int j = 0; j < m; j++) {
                System.arraycopy(Keys.key(14, i * 1000 + j), 0, list, j * CsUsdcBridge.Rewards.PAYEE, 32);
                CsUsdcBridge.Recs.putLong(list, j * CsUsdcBridge.Rewards.PAYEE + 32,
                        CsUsdcBridge.Rewards.MAX_PAYEE_CS - j);
            }
            r.acceptPayees(1_000_000_000L + i, r.epochIndex, list);
        }
        int owed = CsUsdcBridge.Rewards.MAX_OWED;
        int len = CsUsdcBridge.Rewards.OWED;
        r.owed = new byte[owed * len];
        for (int i = 0; i < owed; i++) {
            System.arraycopy(Keys.key(15, i), 0, r.owed, i * len, 32);
            CsUsdcBridge.Recs.putLong(r.owed, i * len + 32, Long.MAX_VALUE / 7);
        }
        // 64 pending shares (one per slot) and MAX_DEPARTED departed ones, each with its own copy of
        // a full payee list (fix rounds 2-3)
        int total = CsUsdcBridge.MAX_RELAYERS + CsUsdcBridge.Rewards.MAX_DEPARTED;
        for (int i = 0; i < total; i++) {
            byte[] e = new byte[CsUsdcBridge.Rewards.PE + m * CsUsdcBridge.Rewards.PAYEE];
            System.arraycopy(Keys.key(16, i), 0, e, 0, 32);
            CsUsdcBridge.Recs.putLong(e, 32, Long.MAX_VALUE / 9);
            CsUsdcBridge.Recs.putLong(e, 40, 200_000L);
            CsUsdcBridge.Recs.putLong(e, 48, r.epochIndex - 1);
            CsUsdcBridge.Recs.putLong(e, 56, 1_000_000_000L + i);
            for (int j = 0; j < m; j++) {
                int off = CsUsdcBridge.Rewards.PE + j * CsUsdcBridge.Rewards.PAYEE;
                System.arraycopy(Keys.key(17, i * 1000 + j), 0, e, off, 32);
                CsUsdcBridge.Recs.putLong(e, off + 32, CsUsdcBridge.Rewards.MAX_PAYEE_CS - j);
            }
            if (i < CsUsdcBridge.MAX_RELAYERS) {
                r.pending.put((long) i, e);
            } else {
                r.departed.put(1_000_000_000L + i, e);
            }
        }
        return r;
    }

    /** MAX_VOTERS voters, each with a registration time and an accepted eligibility (Task 10). */
    static CsUsdcBridge.Voters voters() {
        CsUsdcBridge.Voters v = new CsUsdcBridge.Voters();
        for (int i = 0; i < CsUsdcBridge.MAX_VOTERS; i++) {
            int s = v.register(wallet(13, i), T0 + i);
            v.setEligibility(s, i % 2, 20_000 + i);
        }
        Check.eq(CsUsdcBridge.MAX_VOTERS, v.count());
        return v;
    }

    static CsUsdcBridge.Trust trust() {
        CsUsdcBridge.Trust tr = new CsUsdcBridge.Trust();
        long today = 30_000;
        for (int d = 0; d < CsUsdcBridge.TRUST_WINDOW; d++) {
            java.util.List<String> day = new java.util.ArrayList<>();
            for (int w = 0; w < CsUsdcBridge.MAX_RECENT_TRUSTED; w++) {
                day.add(wallet(12, w));
            }
            tr.acceptReport(today - 1 - d, day, today);
        }
        return tr;
    }

    /** Digests at their bound: 2 snapshots, 2 periods x 64 distinct hashes, one accepted, all marked. */
    static CsUsdcBridge.Digests digests() {
        CsUsdcBridge.Digests d = new CsUsdcBridge.Digests();
        BigDecimal supply = new BigDecimal("999999999.999999");
        for (long period = 1000; period < 1002; period++) {
            d.snapshot(period, supply, Long.MAX_VALUE / 2, 1L << 40, Long.MAX_VALUE / 3);
            for (int s = 0; s < CsUsdcBridge.MAX_RELAYERS; s++) {
                d.submit(period, AttestTest.h(100 * (int) period + s), s);
            }
            d.accept(period, AttestTest.h(100 * (int) period));
        }
        Check.eq(2, d.periods());
        Check.eq(CsUsdcBridge.MAX_RELAYERS, d.hashes(1001));
        return d;
    }

    static CsUsdcBridge.Life life() {
        CsUsdcBridge.Life l = new CsUsdcBridge.Life(T0);
        for (int i = 0; i < CsUsdcBridge.MAX_VERSIONS; i++) {
            l.versions.put(String.format("%064x", i), Long.MAX_VALUE);
        }
        CsUsdcBridge.Link link = new CsUsdcBridge.Link();
        link.vault = evm(0x11, 1);
        link.chainId = 137;
        link.domain = new byte[32];
        link.initialSetHash = new byte[32];
        l.link = link;
        l.vaultView = CsUsdcBridge.Life.parseVault("999999.999999|123456|1000000.000000|200000.000000|961|1|123456");
        l.conservativePrice = new BigDecimal("0.020000");
        l.state = CsUsdcBridge.ST_NORMAL;
        l.blocked = true;
        l.blockedAt = T0;
        l.userUsdcAtBlock = new BigDecimal("999999999999999.999999");       // Task 17
        l.migrationCredits = wallet(0x44, 1);
        l.migrationVault = evm(0x45, 1);
        l.migrationAt = T0;
        l.blockProposalId = Long.MAX_VALUE / 11;
        l.migrationProposalId = Long.MAX_VALUE / 13;
        return l;
    }

    /** PauseState at its bound: an episode with 64 distinct pausers, every slot approving, a long reason. */
    static CsUsdcBridge.PauseState pause() {
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        p.on = true;
        p.nonce = Long.MAX_VALUE / 3;
        p.since = T0;
        p.by = 1_000_000_000L;
        p.second = 1_000_000_001L;
        p.fullUntil = T0 + CsUsdcBridge.PauseState.FULL_PAUSE_MAX_MS;
        p.mismatch = true;
        p.mismatchId = Long.MAX_VALUE / 5;
        p.reason = "x".repeat(CsUsdcBridge.PauseState.MAX_REASON);
        for (int i = 0; i < CsUsdcBridge.MAX_RELAYERS; i++) {
            p.pausers.add(1_000_000_000L + i);
        }
        p.approveMask = -1L;
        p.unfoundedMask = -1L;
        return p;
    }

    /**
     * Gov at its bound (Task 16): MAX_PROPOSALS records, each with the longest text a kind accepts
     * (Gov.parse: admitVersion has a key of ≤ 80 and no value, gasParams no key and a value of ≤ 120,
     * migration 44 + 42, the others shorter; so key + value ≤ MAX_VALUE), MAX_RESERVE_LISTS of them
     * with MAX_RESERVE_PAYEES reserve payees.
     */
    static CsUsdcBridge.Gov gov() {
        CsUsdcBridge.Gov g = new CsUsdcBridge.Gov();
        int text = Math.max(CsUsdcBridge.Gov.MAX_KEY, CsUsdcBridge.Gov.MAX_VALUE);
        for (int i = 0; i < CsUsdcBridge.Gov.MAX_PROPOSALS; i++) {
            int pay = i < CsUsdcBridge.Gov.MAX_RESERVE_LISTS
                    ? CsUsdcBridge.Gov.MAX_RESERVE_PAYEES * CsUsdcBridge.Gov.RESERVE_PAYEE : 0;
            byte[] e = new byte[CsUsdcBridge.Gov.H + text + pay];
            java.util.Arrays.fill(e, (byte) 0x5a);
            long id = 1_000_000_000L + i;
            CsUsdcBridge.Recs.putLong(e, CsUsdcBridge.Gov.ID, id);
            e[CsUsdcBridge.Gov.KIND] = (byte) CsUsdcBridge.Gov.K_RESERVE;
            e[CsUsdcBridge.Gov.KLEN] = 0;
            e[CsUsdcBridge.Gov.VLEN] = (byte) text;
            g.props.put(id, e);
        }
        g.nextId = Long.MAX_VALUE / 3;
        g.capRaisedAt = T0;
        g.priceRaisedAt = T0;
        g.lastCap = new BigDecimal("1000000.000000");
        g.lastDailyCap = new BigDecimal("200000.000000");
        java.util.Arrays.fill(g.seq, Long.MAX_VALUE / 7);
        return g;
    }

    /** D24: the whole state at the worst case of every structure, ≤ 1,600 KB. */
    static void testWholeStateBudget() throws Exception {
        String ledgerName = "Ledger (" + HOLDERS + " holders = MAX_HOLDERS, " + ALLOWANCES + " allowances)";
        String regName = "Registry (64 relayers, " + CsUsdcBridge.MAX_SIGNER_HISTORY + " keys, "
                + (CsUsdcBridge.MAX_SIGNER_HISTORY - CsUsdcBridge.MAX_RELAYERS - CsUsdcBridge.MAX_SIGNER_SETS + 1)
                + " nonce floors, 64 sets of 64, " + CsUsdcBridge.MAX_OLD_SET_HASHES + " old set hashes, "
                + CsUsdcBridge.MAX_APPLIED + " applications with vote data, 64 slash reserves)";
        String wdName = "Withdrawals (" + (2 * CsUsdcBridge.WITHDRAWAL_BUCKET - 1) + " records, "
                + (CsUsdcBridge.ROOT_FOLD - 1) + " bucket roots, " + CsUsdcBridge.MAX_ROOT_FOLDS + " fold roots)";
        String mintName = "Mints (" + CsUsdcBridge.MINT_WINDOW + " pending x 3 hashes, " + CsUsdcBridge.MAX_MINT_RECORDS
                + " records x 3)";
        String rewardsName = "Rewards (64 x " + CsUsdcBridge.Rewards.MAX_PAYEES + " payees, "
                + CsUsdcBridge.Rewards.MAX_OWED + " owed wallets, 64 pending + " + CsUsdcBridge.Rewards.MAX_DEPARTED
                + " departed shares with their lists, Task 15)";
        Map<String, Object> parts = new LinkedHashMap<>();
        parts.put("Life (link, vaultView, 16 versions)", life());
        parts.put("Params", CsUsdcBridge.Params.initial());
        parts.put(ledgerName, ledger());
        parts.put("PauseState (64 pausers, a reason of " + CsUsdcBridge.PauseState.MAX_REASON + " characters)", pause());
        parts.put("CsBook (64 bond deposits, " + CLAIMABLE + " claimable, " + RETURN_ADDRESSES + " return addresses)",
                csBook());
        parts.put(mintName, mints());
        parts.put(rewardsName, rewards());
        parts.put("Band (8 days of volumes, Task 13)", band());
        parts.put("Book (" + CsUsdcBridge.MAX_SIDE_ORDERS + " open + " + (CsUsdcBridge.MAX_BOOK_RECORDS
                - CsUsdcBridge.MAX_SIDE_ORDERS) + " closed bids, all with filled CS)", book());
        parts.put(wdName, withdrawals());
        parts.put(regName, registry());
        parts.put("Attest (participation, conditions, voters, exact kinds at bounds)", attest());
        parts.put("Trust (1,024 wallets x 30 days)", trust());
        parts.put("Digests (2 snapshots, 2 periods x 64 hashes)", digests());
        parts.put("Voters (1,024 voters)", voters());
        parts.put("Gov (" + CsUsdcBridge.Gov.MAX_PROPOSALS + " proposals of the longest text, "
                + CsUsdcBridge.Gov.MAX_RESERVE_LISTS + " with " + CsUsdcBridge.Gov.MAX_RESERVE_PAYEES
                + " reserve payees, Task 16)", gov());
        CsUsdcBridge.Ledger led = (CsUsdcBridge.Ledger) parts.get(ledgerName);
        CsUsdcBridge.Registry reg = (CsUsdcBridge.Registry) parts.get(regName);
        CsUsdcBridge.Withdrawals wd = (CsUsdcBridge.Withdrawals) parts.get(wdName);
        CsUsdcBridge.Mints mi = (CsUsdcBridge.Mints) parts.get(mintName);
        System.out.println("    Ledger: balances " + ser(led.bal) + ", allowances " + ser(led.allow));
        System.out.println("    Registry: relayers " + ser(reg.relayers) + ", byNode " + ser(reg.byNode) + ", byEvmWallet "
                + ser(reg.byEvmWallet) + ", signerHistory " + ser(reg.signerHistory) + ", nonceFloor "
                + ser(reg.nonceFloor) + ", sets " + ser(reg.sets) + ", member pool " + ser(reg.pool) + " + "
                + ser(reg.poolRefs) + ", olderSetHashes " + ser(reg.olderSetHashes));
        CsUsdcBridge.Rewards rw = (CsUsdcBridge.Rewards) parts.get(rewardsName);
        System.out.println("    Rewards: payee lists " + ser(rw.lists) + ", owed " + ser(rw.owed) + ", pending "
                + ser(rw.pending) + ", departed " + ser(rw.departed) + ", counters " + (ser(rw.done) + ser(rw.expected) + ser(rw.condDay) + ser(rw.repDay)));
        System.out.println("    Withdrawals: recent " + ser(wd.recent) + ", roots " + ser(wd.roots)
                + ", folds " + ser(wd.folds) + "; Mints: pending " + ser(mi.pending) + ", records " + ser(mi.records) + ", recentMintAt "
                + ser(mi.recentMintAt));
        int sum = 0;
        StringBuilder sb = new StringBuilder("    whole-state budget (each structure serialized alone):\n");
        for (Map.Entry<String, Object> e : parts.entrySet()) {
            int n = ser(e.getValue());
            sum += n;
            sb.append(String.format("      %8d  %s%n", n, e.getKey()));
        }
        int together = ser(parts.values().toArray());
        int perHolder = (ser(balances(1000)) - ser(new CsUsdcBridge.Ledger())) / 1000;
        sb.append(String.format("      %8d  sum of the parts; %d serialized together (shared strings)%n", sum, together));
        sb.append("      budget " + BUDGET + " bytes (" + (BUDGET - sum) + " left); a balance holder costs "
                + perHolder + " bytes");
        System.out.println(sb);
        Check.isTrue(sum <= BUDGET, "whole state " + sum + " bytes > " + BUDGET);
    }
}
