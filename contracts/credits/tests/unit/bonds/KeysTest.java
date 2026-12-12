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
        Check.throwsPrefix("bond", () -> s.bind(node, evm, key(0), Keys.key(9, 0), 0, T0));     // no deposit
        s.pay(node, AMOUNT / 2, T0);
        Check.throwsPrefix("bond", () -> s.bind(node, evm, key(0), Keys.key(9, 0), 0, T0));     // not exact
        s.pay(node, AMOUNT / 2, T0);
        CsUsdcBonds.Bond b = s.bind(node, evm, key(0), Keys.key(9, 0), 3, T0);
        Check.eq(AMOUNT, b.cs);
        Check.eq(-1L, s.deposit(node));                                    // the deposit became bondCs
        Check.eq(Keys.wallet(2, 0) + "|" + T0 + "|0|0", s.keyText(key(0)));
        Check.eq(4L, s.nextNonce(node));
        Check.isTrue(s.text(node).startsWith(Keys.wallet(2, 0) + "|" + evm + "|" + Keys.wallet(9, 0) + "|3|100000.000000|-1|0|0|-1|"),
                s.text(node));
        Check.throwsPrefix("state", () -> s.bind(node, evm, key(1), Keys.key(9, 0), 9, T0));    // already bound
        // another wallet cannot take a bound key (M1), nor bind below its own nonce floor
        byte[] other = Keys.key(2, 1);
        s.pay(other, AMOUNT, T0);
        Check.throwsPrefix("state", () -> s.bind(other, evm, key(0), Keys.key(9, 1), 0, T0));
        s.seen(other, 7);
        Check.throwsPrefix("state", () -> s.bind(other, evm, key(5), Keys.key(9, 1), 7, T0));
        s.bind(other, evm, key(5), Keys.key(9, 1), 8, T0);
    }

    /** Binds in any order (H1, N5): an older Bind binds its key without making it current; csReturn by nonce only. */
    static void testBindAnyOrder() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);                   // key signer(0) at nonce 0
        s.update(b, key(3), Keys.key(9, 3), 3, T0 + 1);                   // the third Bind first
        Check.eq(key(3), b.signer);
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 3), b.ret), "csReturn of nonce 3");
        Check.isTrue(s.keyText(BondsTest.signer(0)).endsWith("|" + (T0 + 1) + "|0"), s.keyText(BondsTest.signer(0)));
        s.update(b, key(1), Keys.key(9, 1), 1, T0 + 2);                   // the second one later
        Check.eq(key(3), b.signer);                                       // stays current
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 3), b.ret), "csReturn not taken from an older nonce");
        Check.eq(Keys.wallet(2, 0) + "|" + (T0 + 2) + "|" + (T0 + 2) + "|0", s.keyText(key(1)));
        Check.eq(3, b.keys);
        Check.eq(3L, b.bindNonce);
        Check.throwsPrefix("done", () -> s.update(b, key(1), Keys.key(9, 1), 1, T0 + 3));   // nothing new
        s.update(b, key(3), Keys.key(9, 4), 4, T0 + 3);                   // a csReturn change on the current key
        Check.isTrue(java.util.Arrays.equals(Keys.key(9, 4), b.ret), "csReturn of nonce 4");
        // a key bound to another wallet: `state` (M1)
        CsUsdcBonds.Bond c = BondsTest.bound(s, 1, T0);
        Check.throwsPrefix("state", () -> s.update(c, key(3), Keys.key(9, 1), 9, T0));
    }

    /** P1: at most 16 keys per bond record; a new life starts a new count and its keys carry the new life index. */
    static void testKeysPerBondRecord16NewLifeResets() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = BondsTest.bound(s, 0, T0);
        for (int i = 1; i < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; i++) {
            s.update(b, key(i), Keys.key(9, 0), i, T0);
        }
        Check.eq(16, b.keys);
        Check.throwsPrefix("limit", () -> s.update(b, key(99), Keys.key(9, 0), 99, T0));
        s.bonds.remove(CsUsdcBonds.Enc.of(b.node));                       // withdrawn: the record is compacted
        s.pay(b.node, AMOUNT, T0);
        CsUsdcBonds.Bond n = s.bind(b.node, b.evm, key(20), Keys.key(9, 0), 20, T0);
        Check.eq(1, n.life);
        Check.eq(1, n.keys);
        Check.isTrue(s.keyText(key(20)).endsWith("|1"), "life index 1");
        Check.throwsPrefix("state", () -> s.update(n, key(3), Keys.key(9, 0), 30, T0));       // a key of life 0
        Check.throwsPrefix("state", () -> s.update(n, key(50), Keys.key(9, 0), 19, T0));      // below the life's start
        s.update(n, key(50), Keys.key(9, 0), 21, T0);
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
        Check.throwsPrefix("limit", () -> s.update(b, key(1), Keys.key(9, 0), 1, T0));
        Check.eq(1, b.keys);
    }
}
