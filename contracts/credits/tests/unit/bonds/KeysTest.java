/**
 * Bonds' signer keys and Bind nonces (plan Task 12; spec §5.6.3 item 2, M1, M5, P1): bindBond's checks, binding in
 * any order, 16 keys per bond record with a new count for a new life, the per-wallet nonce floor.
 */
final class KeysTest {

    static final long T0 = BondsTest.T0;
    static final long AMOUNT = BondsTest.AMOUNT;

    static String key(int i) {
        return String.format("0x%040x", 0x7000 + i);
    }

    static void testBindBondChecks() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        byte[] node = Keys.key(2, 0);
        String evm = String.format("0x%040x", 1000);
        Check.throwsPrefix("bond", () -> s.bind(node, evm, key(0), Keys.key(9, 0), 0, T0, null));     // no deposit
        s.pay(node, AMOUNT / 2, T0);
        Check.throwsPrefix("bond", () -> s.bind(node, evm, key(0), Keys.key(9, 0), 0, T0, null));     // not exact
        s.pay(node, AMOUNT / 2, T0);
        CsUsdcBonds.Bond b = s.bind(node, evm, key(0), Keys.key(9, 0), 3, T0, null);
        Check.eq(AMOUNT, b.cs);
        Check.eq(-1L, s.deposit(node));                                    // the deposit became bondCs
        Check.eq(Keys.wallet(2, 0) + "|" + T0 + "|0|0", s.keyText(key(0)));
        Check.eq(4L, s.nextNonce(node));
        Check.isTrue(s.text(node).startsWith(Keys.wallet(2, 0) + "|" + evm + "|" + Keys.wallet(9, 0) + "|3|100000.000000|-1|0|0|-1|"),
                s.text(node));
        Check.throwsPrefix("state", () -> s.bind(node, evm, key(1), Keys.key(9, 0), 9, T0, null));    // already bound
        // another wallet cannot take a bound key (M1), nor bind below its own nonce floor
        byte[] other = Keys.key(2, 1);
        s.pay(other, AMOUNT, T0);
        Check.throwsPrefix("state", () -> s.bind(other, evm, key(0), Keys.key(9, 1), 0, T0, null));
        s.seen(other, 7);
        Check.throwsPrefix("state", () -> s.bind(other, evm, key(5), Keys.key(9, 1), 7, T0, null));
        s.bind(other, evm, key(5), Keys.key(9, 1), 8, T0, null);
    }

    /** Binds in any order (H1, N5): an older Bind binds its key without making it current; csReturn by nonce only. */
    static void testBindAnyOrder() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);                   // key signer(0) at nonce 0
        s.update(b, key(3), Keys.key(9, 3), 3, T0 + 1, true);                   // the third Bind first
        Check.eq(key(3), b.signer);
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 3), b.ret), "csReturn of nonce 3");
        Check.isTrue(s.keyText(BondsTest.signer(0)).endsWith("|" + (T0 + 1) + "|0"), s.keyText(BondsTest.signer(0)));
        s.update(b, key(1), Keys.key(9, 1), 1, T0 + 2, true);                   // the second one later
        Check.eq(key(3), b.signer);                                       // stays current
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 3), b.ret), "csReturn not taken from an older nonce");
        Check.eq(Keys.wallet(2, 0) + "|" + (T0 + 2) + "|" + (T0 + 2) + "|0", s.keyText(key(1)));
        Check.eq(3, b.keys);
        Check.eq(3L, b.bindNonce);
        Check.throwsPrefix("done", () -> s.update(b, key(1), Keys.key(9, 1), 1, T0 + 3, true));   // nothing new
        s.update(b, key(3), Keys.key(9, 4), 4, T0 + 3, true);                   // a csReturn change on the current key
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 4), b.ret), "csReturn of nonce 4");
        // a key bound to another wallet: `state` (M1)
        CsUsdcBonds.Bond c = BondsTest.bound(s, 1, T0);
        Check.throwsPrefix("state", () -> s.update(c, key(3), Keys.key(9, 1), 9, T0, true));
    }

    /** P1: at most 16 keys per bond record; a new life starts a new count and its keys carry the new life index. */
    static void testKeysPerBondRecord16NewLifeResets() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        for (int i = 1; i < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; i++) {
            s.update(b, key(i), Keys.key(9, 0), i, T0, true);
        }
        Check.eq(16, b.keys);
        Check.throwsPrefix("limit", () -> s.update(b, key(99), Keys.key(9, 0), 99, T0, true));
        s.bonds.remove(CsUsdcBonds.Enc.of(b.node));                       // withdrawn: the record is compacted
        s.pay(b.node, AMOUNT, T0);
        CsUsdcBonds.Bond n = s.bind(b.node, b.evm, key(20), Keys.key(9, 0), 20, T0, null);
        Check.eq(1, n.life);
        Check.eq(1, n.keys);
        Check.isTrue(s.keyText(key(20)).endsWith("|1"), "life index 1");
        Check.throwsPrefix("state", () -> s.update(n, key(3), Keys.key(9, 0), 30, T0, true));       // a key of life 0
        Check.throwsPrefix("state", () -> s.update(n, key(50), Keys.key(9, 0), 19, T0, true));      // below the life's start
        s.update(n, key(50), Keys.key(9, 0), 21, T0, true);
    }

    /** The table of 2,048 keys: one more `limit`, before any change. */
    static void testKeyTableBound() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        byte[] fill = new byte[(CsUsdcBonds.Bonds.MAX_KEYS - 1) * CsUsdcBonds.Bonds.KEY];
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_KEYS - 1; i++) {
            CsUsdcBonds.Recs.putInt(fill, i * CsUsdcBonds.Bonds.KEY + 16, 0x10000 + i);   // sorted, above signer(0)
        }
        byte[] mine = java.util.Arrays.copyOf(s.keys, CsUsdcBonds.Bonds.KEY);
        s.keys = new byte[fill.length + mine.length];
        System.arraycopy(mine, 0, s.keys, 0, mine.length);
        System.arraycopy(fill, 0, s.keys, mine.length, fill.length);
        byte[] before = s.keys.clone();
        Check.throwsPrefix("limit", () -> s.update(b, key(1), Keys.key(9, 0), 1, T0, true));
        Check.eq(1, b.keys);
        Check.isTrue(java.util.Arrays.equals(before, s.keys), "a refusal changes nothing");
    }

    /** A table of n records of size rec, keys ascending from the first bytes (all below the test wallets' keys). */
    static byte[] filled(int n, int rec, int keyLen) {
        byte[] t = new byte[n * rec];
        for (int i = 0; i < n; i++) {
            CsUsdcBonds.Recs.putInt(t, i * rec + keyLen - 4 - (keyLen == 20 ? 0 : 28), 0x10000 + i);
        }
        return t;
    }

    /** A full wallet table of rows that eviction never takes: each had a bond (lives 1). */
    static byte[] bound2048() {
        byte[] t = filled(CsUsdcBonds.Bonds.MAX_WALLETS, CsUsdcBonds.Bonds.WAL, 32);
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_WALLETS; i++) {
            CsUsdcBonds.Recs.putInt(t, i * CsUsdcBonds.Bonds.WAL + 48, 1);
        }
        return t;
    }

    /** A full table of rows with a status alone, row i at statusSeq 1,000 + i (row 0 the lowest). */
    static CsUsdcBonds.Bonds statusOnly() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        s.wallets = filled(CsUsdcBonds.Bonds.MAX_WALLETS, CsUsdcBonds.Bonds.WAL, 32);
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_WALLETS; i++) {
            CsUsdcBonds.Recs.putLong(s.wallets, i * CsUsdcBonds.Bonds.WAL + 32, 1000 + i);
        }
        return s;
    }

    static byte[] row(CsUsdcBonds.Bonds s, int i) {
        return java.util.Arrays.copyOf(java.util.Arrays.copyOfRange(s.wallets, i * CsUsdcBonds.Bonds.WAL,
                (i + 1) * CsUsdcBonds.Bonds.WAL), 32);
    }

    /** I-1: a full table drops the status-only row with the lowest statusSeq, which becomes the floor. */
    static void testFullTableEvictsLowestStatusOnlyRow() {
        CsUsdcBonds.Bonds s = statusOnly();
        CsUsdcBonds.Recs.putLong(s.wallets, 7 * CsUsdcBonds.Bonds.WAL + 32, 5);          // the lowest is row 7
        byte[] old = row(s, 7);
        byte[] node = Keys.key(2, 0);
        s.walletRoom(node);
        Check.eq(0L, s.statusFloor);                                                     // a check changes nothing
        s.setStatusSeq(node, 9000);
        Check.eq(CsUsdcBonds.Bonds.MAX_WALLETS, s.wallets.length / CsUsdcBonds.Bonds.WAL);
        Check.eq(-1, s.wallet(old, false));
        Check.eq(5L, s.statusFloor);
        Check.eq(9000L, s.statusSeq(node));
        Check.eq(5L, s.statusSeq(old));                                                  // N7: its old status never applies
        Check.eq(5L, s.statusSeq(Keys.key(2, 99)));                                      // nor one of an unknown wallet
        s.setStatusSeq(Keys.key(2, 1), 9001);                                            // the next: row 0, seq 1000
        Check.eq(1000L, s.statusFloor);
        // the floor never goes down: a new row with a seq below it is evicted next and leaves it
        s.setStatusSeq(Keys.key(2, 2), 1001);                                            // evicts seq 1001 (row 1)
        Check.eq(1001L, s.statusFloor);
        s.setStatusSeq(Keys.key(2, 3), 9003);                                            // evicts wallet 2 (seq 1001)
        Check.eq(1001L, s.statusFloor);
        Check.eq(-1, s.wallet(Keys.key(2, 2), false));
    }

    /** A row with a nonce floor, a bond life or a slash mark is never evicted; with no other row, `limit` as before. */
    static void testProtectedRowsAreNeverEvicted() {
        CsUsdcBonds.Bonds s = statusOnly();
        int w = CsUsdcBonds.Bonds.WAL;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_WALLETS; i++) {
            if (i % 3 == 0) {
                CsUsdcBonds.Recs.putLong(s.wallets, i * w + 40, 1);
            } else if (i % 3 == 1) {
                CsUsdcBonds.Recs.putInt(s.wallets, i * w + 48, 1);
            } else {
                s.wallets[i * w + 52] = 1;
            }
        }
        byte[] before = s.wallets.clone();
        byte[] node = Keys.key(2, 0);
        Check.throwsPrefix("limit", () -> s.walletRoom(node));
        Check.throwsPrefix("limit", () -> s.setStatusSeq(node, 9000));
        Check.isTrue(java.util.Arrays.equals(before, s.wallets), "a refusal changes nothing");
        Check.eq(0L, s.statusFloor);
        s.wallets[2047 * w + 52] = 0;                                                    // one unprotected row
        CsUsdcBonds.Recs.putLong(s.wallets, 2047 * w + 40, 0);
        CsUsdcBonds.Recs.putInt(s.wallets, 2047 * w + 48, 0);
        byte[] victim = row(s, 2047);
        s.setStatusSeq(node, 9000);
        Check.eq(-1, s.wallet(victim, false));
        Check.eq(3047L, s.statusFloor);
    }

    /** bindBond on a full table evicts a status-only row; the new row starts at the floor, so no old status applies. */
    static void testBindOnFullTableStartsAtTheFloor() {
        CsUsdcBonds.Bonds s = statusOnly();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        Check.eq(CsUsdcBonds.Bonds.MAX_WALLETS, s.wallets.length / CsUsdcBonds.Bonds.WAL);
        Check.eq(1000L, s.statusFloor);
        Check.eq(1000L, s.statusSeq(b.node));
        Check.eq(1L, s.nextNonce(b.node));
        // an inert bond withdrawn: its row says nothing the floor does not, so it goes
        s.drop(b);
        Check.eq(-1, s.wallet(b.node, false));
        Check.eq(1000L, s.statusSeq(b.node));
    }

    /**
     * One refundable bond recycled through 2,048 wallets that each had a status, bound and withdrawn at once, never
     * locked: the rows left are status-only, so the full table still takes a new relayer's bond.
     */
    static void testRecycledBondCannotFillTheTable() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_WALLETS; i++) {
            byte[] n = Keys.key(2, 10_000 + i);
            s.setStatusSeq(n, 1 + i);
            CsUsdcBonds.Bond b = BondsTest.bound(s, 10_000 + i, T0);
            s.drop(b);
        }
        Check.eq(CsUsdcBonds.Bonds.MAX_WALLETS, s.wallets.length / CsUsdcBonds.Bonds.WAL);
        Check.eq(0, s.keys.length);
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        Check.eq(0, b.life);
        Check.eq(1L, s.statusFloor);
        Check.eq(CsUsdcBonds.Bonds.MAX_WALLETS, s.wallets.length / CsUsdcBonds.Bonds.WAL);
    }

    /** The status before or after the withdrawal: in both orders the wallet ends with a status-only row, lives from 0. */
    static void testInertWithdrawAndStatusInBothOrders() {
        for (boolean statusFirst : new boolean[] {true, false}) {
            CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
            CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
            byte[] n = b.node;
            if (statusFirst) {
                s.setStatusSeq(n, 7);
            }
            s.drop(b);
            if (!statusFirst) {
                Check.eq(0, s.wallets.length);                                       // nothing to keep: no row
                s.setStatusSeq(n, 7);
            }
            Check.eq(CsUsdcBonds.Bonds.WAL, s.wallets.length);
            Check.eq(7L, s.statusSeq(n));
            Check.eq(0L, s.nextNonce(n));
            Check.eq(0, s.keys.length);
            s.pay(n, AMOUNT, T0);                                                    // a later life starts again at 0
            Check.eq(0, s.bind(n, String.format("0x%040x", 1000), BondsTest.signer(1), Keys.key(9, 0), 0, T0, null).life);
        }
        // a locked life stays protected
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        s.setStatusSeq(b.node, 7);
        b.locked = true;
        s.drop(b);
        Check.eq(1L, s.nextNonce(b.node));
    }

    /** Review of Task 12, minor: bind checks both tables before it creates the wallet record or bumps the life. */
    static void testBindFullTablesChangeNothing() {
        // the wallet table full, the wallet absent
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        byte[] node = Keys.key(2, 0);
        s.pay(node, AMOUNT, T0);
        s.wallets = bound2048();
        byte[] w0 = s.wallets.clone();
        byte[] k0 = s.keys.clone();
        Check.throwsPrefix("limit", () -> s.bind(node, String.format("0x%040x", 1000), BondsTest.signer(0), Keys.key(9, 0), 0, T0, null));
        Check.isTrue(java.util.Arrays.equals(w0, s.wallets), "wallets unchanged");
        Check.isTrue(java.util.Arrays.equals(k0, s.keys), "keys unchanged");
        Check.eq(0, s.bonds.size());
        Check.eq(AMOUNT, s.deposit(node));
        // the key table full, the wallet absent: no wallet record is created
        CsUsdcBonds.Bonds t = new CsUsdcBonds.Bonds();
        t.pay(node, AMOUNT, T0);
        t.keys = filled(CsUsdcBonds.Bonds.MAX_KEYS, CsUsdcBonds.Bonds.KEY, 20);
        byte[] kk = t.keys.clone();
        Check.throwsPrefix("limit", () -> t.bind(node, String.format("0x%040x", 1000), BondsTest.signer(0), Keys.key(9, 0), 0, T0, null));
        Check.eq(0, t.wallets.length);
        Check.isTrue(java.util.Arrays.equals(kk, t.keys), "keys unchanged");
        Check.eq(0, t.bonds.size());
        Check.eq(AMOUNT, t.deposit(node));
        // the key table full, the wallet known (a past life): the life counter is not bumped
        CsUsdcBonds.Bonds u = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(u, 0, T0);
        u.bonds.remove(CsUsdcBonds.Enc.of(b.node));
        u.keys = filled(CsUsdcBonds.Bonds.MAX_KEYS, CsUsdcBonds.Bonds.KEY, 20);
        u.pay(b.node, AMOUNT, T0);
        byte[] w1 = u.wallets.clone();
        Check.throwsPrefix("limit", () -> u.bind(b.node, b.evm, BondsTest.signer(5), Keys.key(9, 0), 5, T0, null));
        Check.isTrue(java.util.Arrays.equals(w1, u.wallets), "life and nonce floor unchanged");
    }

    /** Review of Task 12, minor: status() checks the wallet table's room before it counts the seq in the window. */
    static void testStatusFullWalletTableChangesNothing() throws Exception {
        CsUsdcBonds x = new CsUsdcBonds();
        x.bonds.wallets = bound2048();
        byte[] w0 = x.bonds.wallets.clone();
        String fields = "5|1|" + CsUsdcBonds.Enc.of(Keys.key(2, 0)) + "|1|" + CsUsdcBonds.Enc.of(Keys.key(9, 0)) + "|0|0";
        CsUsdcBonds.Cert c = CsUsdcBonds.Cert.parse("RelayerStatus", fields, "", Keys.key(9, 9));
        java.lang.reflect.Method m = CsUsdcBonds.class.getDeclaredMethod("status", CsUsdcBonds.Cert.class, String.class, long.class);
        m.setAccessible(true);
        Check.throwsPrefix("limit", () -> {
            try {
                m.invoke(x, c, CsUsdcBonds.Cert.key(c), T0);
            } catch (java.lang.reflect.InvocationTargetException e) {
                throw (Exception) e.getCause();
            }
        });
        Check.eq(0L, x.statusWin.below);
        Check.eq(0L, x.statusWin.mask[0] | x.statusWin.mask[1] | x.statusWin.mask[2] | x.statusWin.mask[3]);
        Check.eq(0L, x.ends[CsUsdcBonds.STATUSES].count);
        Check.isTrue(java.util.Arrays.equals(w0, x.bonds.wallets), "wallets unchanged");
    }

    /**
     * The replay of an evicted wallet's old status on a full table: `received`, counted on `statuses` once, nothing else
     * changes and no row is made; getCertDone does not call it applied.
     */
    static void testEvictedWalletsOldStatusIsCountedNotApplied() throws Exception {
        CsUsdcBonds x = new CsUsdcBonds();
        x.bonds.wallets = statusOnly().wallets;
        byte[] old = row(x.bonds, 0);
        x.bonds.setStatusSeq(Keys.key(2, 0), 9000);                                      // evicts row 0 (seq 1000)
        byte[] before = x.bonds.wallets.clone();
        java.lang.reflect.Method m = CsUsdcBonds.class.getDeclaredMethod("status", CsUsdcBonds.Cert.class, String.class, long.class);
        m.setAccessible(true);
        for (long seq : new long[] {1000, 999}) {
            String fields = seq + "|1|" + CsUsdcBonds.Enc.of(old) + "|1|" + CsUsdcBonds.Enc.of(Keys.key(9, 0)) + "|0|0";
            CsUsdcBonds.Cert c = CsUsdcBonds.Cert.parse("RelayerStatus", fields, "", Keys.key(9, 9));
            Check.eq("received", m.invoke(x, c, CsUsdcBonds.Cert.key(c), T0));
        }
        Check.eq(2L, x.ends[CsUsdcBonds.STATUSES].count);
        Check.isTrue(java.util.Arrays.equals(before, x.bonds.wallets), "no row, no change");
        Check.eq("received", x.getCertDone("RelayerStatus", CsUsdcBonds.Enc.encode(old) + ":1000"));
    }

    /**
     * Security review of Task 12 and table stuffing 1a (Task 14): deposit, bind 16 keys, withdraw while inert, 200
     * times: neither the key table nor the wallet table grows (the record goes with the last key: every life inert and
     * never listed, no status). A bond that was ever locked keeps its keys after its withdrawal, and its wallet keeps
     * its record; a wallet with a status keeps its record, its statusSeq (N7) and its nonce floor (M5).
     */
    static void testInertWithdrawFreesKeys() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond kept = BondsTest.bound(s, 1, T0);
        kept.locked = true;
        kept.listed = true;
        s.drop(kept);                                               // a locked and listed bond withdrawn: nothing freed
        int keys0 = s.keys.length;
        int wallets0 = s.wallets.length;
        Check.eq(CsUsdcBonds.Bonds.WAL, wallets0);
        byte[] node = Keys.key(2, 0);
        long nonce = 0;
        for (int round = 0; round < 200; round++) {
            s.pay(node, AMOUNT, T0);
            CsUsdcBonds.Bond b = s.bind(node, String.format("0x%040x", 1000), key(1000 + round * 16), Keys.key(9, 0),
                    nonce++, T0, null);
            for (int k = 1; k < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; k++) {
                s.update(b, key(1000 + round * 16 + k), Keys.key(9, 0), nonce++, T0, true);
            }
            Check.eq(keys0 + 16 * CsUsdcBonds.Bonds.KEY, s.keys.length);
            Check.eq(wallets0 + CsUsdcBonds.Bonds.WAL, s.wallets.length);
            s.drop(b);
            Check.eq(keys0, s.keys.length);
            Check.eq(wallets0, s.wallets.length);                  // the record went with the last key
            Check.eq(0L, s.nextNonce(node));
        }
        Check.eq(Keys.wallet(2, 1) + "|" + T0 + "|0|0", s.keyText(BondsTest.signer(1)));
        s.pay(node, AMOUNT, T0);
        CsUsdcBonds.Bond b = s.bind(node, String.format("0x%040x", 1000), key(1), Keys.key(9, 0), nonce, T0, null);
        Check.eq(0, b.life);                                       // lives start again: no key of an old life is left
        s.setStatusSeq(node, 9);
        s.drop(b);
        Check.eq(keys0, s.keys.length);
        Check.eq(9L, s.statusSeq(node));                           // N7 survives the free; the row holds nothing else
        Check.eq(0L, s.nextNonce(node));
        Check.eq(wallets0 + CsUsdcBonds.Bonds.WAL, s.wallets.length);
        // a wallet whose earlier life is listed keeps its record when a later inert life is freed
        byte[] n2 = Keys.key(2, 5);
        s.pay(n2, AMOUNT, T0);
        CsUsdcBonds.Bond l0 = s.bind(n2, String.format("0x%040x", 1005), key(1500), Keys.key(9, 5), 0, T0, null);
        l0.listed = true;
        s.drop(l0);
        s.pay(n2, AMOUNT, T0);
        CsUsdcBonds.Bond l1 = s.bind(n2, String.format("0x%040x", 1005), key(1501), Keys.key(9, 5), 1, T0, null);
        Check.eq(1, l1.life);
        s.drop(l1);
        Check.eq(2L, s.nextNonce(n2));
        Check.isTrue(s.keyText(key(1500)).endsWith("|0"), "the listed life's key stays");
        Check.eq("", s.keyText(key(1501)));
    }

    /**
     * I-1 (final review): a bond that was locked (one free lockBond call) but never listed in an applied copy and never
     * slashed frees its keys when it is withdrawn, like an inert one: 200 rounds of 16 keys leave the key table where
     * it was. A listed or slashed life keeps its keys.
     */
    static void testLockedNeverListedWithdrawFreesKeys() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        int keys0 = s.keys.length;
        byte[] node = Keys.key(2, 0);
        long nonce = 0;
        for (int round = 0; round < 200; round++) {
            s.pay(node, AMOUNT, T0);
            CsUsdcBonds.Bond b = s.bind(node, String.format("0x%040x", 1000), key(1000 + round * 16), Keys.key(9, 0),
                    nonce++, T0, null);
            for (int k = 1; k < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; k++) {
                s.update(b, key(1000 + round * 16 + k), Keys.key(9, 0), nonce++, T0, true);
            }
            b.locked = true;
            Check.eq(keys0 + 16 * CsUsdcBonds.Bonds.KEY, s.keys.length);
            s.drop(b);
            Check.eq(keys0, s.keys.length);
        }
        Check.isTrue(s.keys.length / CsUsdcBonds.Bonds.KEY <= CsUsdcBonds.Bonds.MAX_KEYS, "bounded");
        // a listed life keeps its keys, and so does a slashed one
        for (int which = 0; which < 2; which++) {
            byte[] n2 = Keys.key(2, 5 + which);
            s.pay(n2, AMOUNT, T0);
            CsUsdcBonds.Bond l = s.bind(n2, String.format("0x%040x", 1005 + which), key(3000 + which), Keys.key(9, 5), 0, T0, null);
            l.locked = true;
            l.listed = which == 0;
            l.slashId = which == 1 ? 3 : -1;
            s.drop(l);
            Check.isTrue(s.keyText(key(3000 + which)).endsWith("|0"), "kept " + which);
        }
    }

    /** A bond is listed when its node wallet or any key of its life is in an applied copy (coordinator ruling). */
    static void testListedByNodeOrKey() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond a = BondsTest.bound(s, 0, T0);
        CsUsdcBonds.Bond b = BondsTest.bound(s, 1, T0);
        CsUsdcBonds.Bond c = BondsTest.bound(s, 2, T0);
        // node 3's slot lists b's key (signer(1)); node 0 is listed by itself
        String set = BondsTest.members(0) + "," + BondsTest.signer(1) + ":" + Keys.wallet(2, 3) + ":"
                + String.format("0x%040x", 1003);
        s.members(CsUsdcBonds.Members.parse(set), 1, T0);
        Check.isTrue(a.listed && b.listed && !c.listed, "listed by node or by key");
        Check.isTrue(!b.member, "a key listing is not membership");
    }

    /**
     * Task 14 finding (a Task 12 bug): a status for a wallet with no record creates the record and keeps its seq, for
     * a record inserted first, in the middle or last (the array was read before wallet() replaced it: the seq went
     * into the old array, or out of its bounds when appended last).
     */
    static void testStatusSeqOfNewWalletKept() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        int[] order = {5, 1, 9, 3, 12, 0};
        for (int k = 0; k < order.length; k++) {
            s.setStatusSeq(Keys.key(4, order[k]), 100 + k);
            for (int j = 0; j <= k; j++) {
                Check.eq(100L + j, s.statusSeq(Keys.key(4, order[j])));
            }
        }
        Check.eq(order.length * CsUsdcBonds.Bonds.WAL, s.wallets.length);
        s.markSlashed(Keys.key(4, 77));
        Check.isTrue(s.slashed(Keys.key(4, 77)), "a new record marked slashed");
    }
}
