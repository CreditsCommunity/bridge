/**
 * Bonds' deposits, the genesis lock by signature and the membership bookkeeping (plan Task 12; spec §5.6.3 items
 * 1, 3 and 6, §5.14 step 6, M7).
 */
final class BondsTest {

    static final long UNIT = 1_000_000L;
    static final long DAY = 86_400_000L;
    static final long T0 = 1_700_000_000_000L;
    static final long AMOUNT = CsUsdcBonds.BOND_INITIAL * UNIT;

    static String signer(int i) {
        return String.format("0x%040x", i + 1);
    }

    static String members(int... idx) {
        StringBuilder b = new StringBuilder();
        for (int i : idx) {
            b.append(b.length() == 0 ? "" : ",").append(signer(i)).append(':').append(Keys.wallet(2, i)).append(':')
                    .append(String.format("0x%040x", i + 1000));
        }
        return b.toString();
    }

    /** A bond for wallet (2, i) with key signer(i), bound at now. */
    static CsUsdcBonds.Bond bound(CsUsdcBonds.Bonds s, int i, long now) {
        s.pay(Keys.key(2, i), AMOUNT, now);
        return s.bind(Keys.key(2, i), String.format("0x%040x", i + 1000), signer(i), Keys.key(9, i), 0, now);
    }

    static void testPaymentRules() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        byte[] w = Keys.key(1, 1);
        Check.throwsPrefix("bond", () -> s.pay(w, CsUsdcBonds.BOND_MIN_PAYMENT * UNIT - 1, T0));
        Check.eq(null, s.pay(w, CsUsdcBonds.BOND_MIN_PAYMENT * UNIT, T0));
        Check.throwsPrefix("bond", () -> s.pay(w, AMOUNT, T0));          // the total above bondAmount
        s.pay(w, AMOUNT - CsUsdcBonds.BOND_MIN_PAYMENT * UNIT, T0 + 5);
        Check.eq(AMOUNT, s.deposit(w));
        Check.eq("100000.000000|" + (T0 + 5), s.depositText(w));
        Check.eq(AMOUNT, s.take(w));                                     // at any time (spec 9.7: no lock)
        Check.eq(-1L, s.deposit(w));
        Check.throwsPrefix("bond", () -> s.take(w));
        bound(s, 3, T0);
        Check.throwsPrefix("state", () -> s.pay(Keys.key(2, 3), AMOUNT, T0));   // a bound wallet pays none
    }

    /** 64 deposits; the 65th evicts the stalest of at least 7 days (returned for emission), else `limit`. */
    static void testDepositTable64StaleEviction() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_DEPOSITS; i++) {
            s.pay(Keys.key(1, i), AMOUNT / 2, T0 + i);
        }
        byte[] late = Keys.key(1, 100);
        Check.throwsPrefix("limit", () -> s.pay(late, AMOUNT, T0 + 7 * DAY - 1));
        Check.eq(64, s.deps.length / CsUsdcBonds.Bonds.DEP);
        s.pay(Keys.key(1, 1), UNIT * CsUsdcBonds.BOND_MIN_PAYMENT, T0 + 7 * DAY);   // not new: no eviction
        // the stalest is wallet 0 (T0): exactly 7 days old is evictable
        byte[] ev = s.pay(late, AMOUNT / 2, T0 + 7 * DAY);
        Check.isTrue(java.util.Arrays.equals(Keys.key(1, 0), java.util.Arrays.copyOf(ev, 32)), "wallet 0 evicted");
        Check.eq(AMOUNT / 2, CsUsdcBonds.Recs.getLong(ev, 32));
        Check.eq(-1L, s.deposit(Keys.key(1, 0)));
        Check.eq(AMOUNT / 2, s.deposit(late));
        Check.eq(64, s.deps.length / CsUsdcBonds.Bonds.DEP);
    }

    /** Spec 9.8 N-1: every set-0 bond must be bound with its set-0 key; only the signers' bonds are locked. */
    static void testLockSet0OnlySigners() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond[] b = {bound(s, 0, T0), bound(s, 1, T0), bound(s, 2, T0)};
        CsUsdcBonds.Members set0 = CsUsdcBonds.Members.parse(members(0, 1, 2));
        s.lockSet0(set0, 0b101L, T0 + 9);
        Check.isTrue(b[0].locked && !b[1].locked && b[2].locked, "only the signers");
        Check.eq(T0 + 9, b[0].lockedAt);
        // a member without a bond, or bound with another key: `bond`, nothing locked
        CsUsdcBonds.Bonds t = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond x = bound(t, 0, T0);
        bound(t, 1, T0);
        Check.throwsPrefix("bond", () -> t.lockSet0(set0, 0b111L, T0));
        Check.isTrue(!x.locked, "nothing locked on a refusal");
        CsUsdcBonds.Members wrongKey = CsUsdcBonds.Members.parse(members(0, 1).replace(signer(1), signer(5)));
        Check.throwsPrefix("bond", () -> t.lockSet0(wrongKey, 0b11L, T0));
    }

    /** Membership: in, out at nonce and time, back in resets the exit; the key the copy lists, and since when. */
    static void testTrackMembership() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = bound(s, 0, T0);
        bound(s, 1, T0);
        s.members(CsUsdcBonds.Members.parse(members(0, 1)), 0, T0);
        Check.isTrue(b.member && b.everMember, "member");
        Check.eq(signer(0), b.setKey);
        Check.eq(T0, b.setKeyAt);
        s.members(CsUsdcBonds.Members.parse(members(1, 2)), 4, T0 + 10);
        Check.isTrue(!b.member && b.everMember, "left");
        Check.eq(4L, b.exitNonce);
        Check.eq(T0 + 10, b.exitAt);
        s.members(CsUsdcBonds.Members.parse(members(0, 2)), 5, T0 + 20);
        Check.eq(-1L, b.exitNonce);
        Check.eq(T0 + 20, b.setKeyAt);
    }

    /** M7: a member Bonds slashed never counts but for SignerSet; the mask follows the copy it is computed on. */
    static void testExcludedFollowsTheCopy() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        bound(s, 0, T0);
        bound(s, 1, T0);
        bound(s, 2, T0);
        CsUsdcBonds.Members m = CsUsdcBonds.Members.parse(members(0, 1, 2));
        Check.eq(0L, s.excluded(m));
        int w = s.wallet(Keys.key(2, 1), false);
        CsUsdcBonds.Recs.putInt(s.wallets, w * CsUsdcBonds.Bonds.WAL + 52, 1);
        Check.isTrue(s.slashed(Keys.key(2, 1)), "slashed");
        Check.eq(0b010L, s.excluded(m));
        Check.eq(0b001L, s.excluded(CsUsdcBonds.Members.parse(members(1, 3))));   // rebuilt on the new copy
    }

    /** getState's lists: members without a locked held bond; members whose key is not bound to them. */
    static void testUnbondedLists() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b0 = bound(s, 0, T0);
        bound(s, 1, T0);
        CsUsdcBonds.Members m = CsUsdcBonds.Members.parse(members(0, 1, 2));
        Check.eq(Keys.wallet(2, 0) + "," + Keys.wallet(2, 1) + "," + Keys.wallet(2, 2), s.unbonded(m, false));
        Check.eq(Keys.wallet(2, 2), s.unbonded(m, true));
        b0.locked = true;
        Check.eq(Keys.wallet(2, 1) + "," + Keys.wallet(2, 2), s.unbonded(m, false));
    }

    /**
     * Task 13 carry: a key reaches only the bond of its own life. After the node wallet's life 0 ends (its locked
     * keys stay, M1) and life 1 is bound, current() answers null for the life-0 key and life 1's bond for the new
     * key; a copy listing the life-0 key lists the member in unboundKeys; lockSet0 refuses it.
     */
    static void testOldLifeKeyReachesNoLaterBond() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b0 = bound(s, 0, T0);
        b0.locked = true;
        Check.isTrue(s.current(signer(0)) == b0, "life 0");
        s.bonds.remove(CsUsdcBonds.Enc.of(Keys.key(2, 0)));               // released, keys kept (ever locked)
        Check.isTrue(s.current(signer(0)) == null, "no bond");
        s.pay(Keys.key(2, 0), AMOUNT, T0);
        CsUsdcBonds.Bond b1 = s.bind(Keys.key(2, 0), String.format("0x%040x", 1000), signer(50), Keys.key(9, 0), 1, T0);
        Check.eq(1, b1.life);
        Check.isTrue(s.current(signer(0)) == null, "a life-0 key never reaches life 1");
        Check.isTrue(s.current(signer(50)) == b1, "life 1");
        bound(s, 1, T0);
        CsUsdcBonds.Members old = CsUsdcBonds.Members.parse(members(0, 1));
        Check.eq(Keys.wallet(2, 0), s.unbonded(old, true));
        Check.throwsPrefix("bond", () -> s.lockSet0(old, 3L, T0));
        CsUsdcBonds.Members cur = CsUsdcBonds.Members.parse(members(1) + "," + members(0).replace(signer(0), signer(50)));
        Check.eq("", s.unbonded(cur, true));
    }
}
