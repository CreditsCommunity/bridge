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
        return s.bind(Keys.key(2, i), String.format("0x%040x", i + 1000), signer(i), Keys.key(9, i), 0, now, null);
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
        Check.throwsPrefix("limit", () -> s.pay(late, AMOUNT / 2, T0 + 7 * DAY - 1));    // a part payment (a whole bond displaces: M-4)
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

    /**
     * A full table of young part deposits does not keep out a wallet that pays the whole bond at once: it takes the place of the
     * smallest deposit (the lowest key among equals), which is returned for emission; a whole bond is never displaced, and a
     * part payment still waits for a deposit of 7 days (review F2 M-4).
     */
    static void testWholeBondDisplacesTheSmallestYoungDeposit() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        long min = CsUsdcBonds.BOND_MIN_PAYMENT * UNIT;
        int small = -1;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_DEPOSITS; i++) {
            s.pay(Keys.key(1, i), i % 2 == 0 ? 2 * min : min, T0 + i);
            if (i % 2 == 1 && (small < 0 || java.util.Arrays.compareUnsigned(Keys.key(1, i), Keys.key(1, small)) < 0)) {
                small = i;
            }
        }
        byte[] late = Keys.key(1, 100);
        Check.throwsPrefix("limit", () -> s.pay(late, AMOUNT - min, T0 + DAY));          // a part payment: no place
        byte[] ev = s.pay(late, AMOUNT, T0 + DAY);
        Check.isTrue(java.util.Arrays.equals(Keys.key(1, small), java.util.Arrays.copyOf(ev, 32)), "the smallest, lowest key");
        Check.eq(min, CsUsdcBonds.Recs.getLong(ev, 32));
        Check.eq(-1L, s.deposit(Keys.key(1, small)));
        Check.eq(AMOUNT, s.deposit(late));
        Check.eq(64, s.deps.length / CsUsdcBonds.Bonds.DEP);
        // a stale deposit goes first, whatever its size
        byte[] ev2 = s.pay(Keys.key(1, 101), AMOUNT, T0 + 7 * DAY);
        Check.isTrue(java.util.Arrays.equals(Keys.key(1, 0), java.util.Arrays.copyOf(ev2, 32)), "the stalest first");
        // a table of whole bonds: nobody is displaced
        CsUsdcBonds.Bonds t = new CsUsdcBonds.Bonds();
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_DEPOSITS; i++) {
            t.pay(Keys.key(1, i), AMOUNT, T0 + i);
        }
        Check.throwsPrefix("limit", () -> t.pay(late, AMOUNT, T0 + DAY));
        Check.eq(64, t.deps.length / CsUsdcBonds.Bonds.DEP);
    }

    /** Every lowering of bondAmount starts the 30 days of the excess anew: a second one releases nothing at once (review F2 M-3). */
    static void testEveryLoweringRestartsTheExcessWait() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond b = bound(s, 0, T0);
        CsUsdcBonds.Bond low = bound(s, 1, T0);
        low.cs = AMOUNT / 2;                                                // never above the amounts below: no excess
        s.amount(AMOUNT - 20_000 * UNIT, T0);
        Check.eq(T0 + 30 * DAY, b.excessAt);
        s.amount(AMOUNT - 40_000 * UNIT, T0 + 40 * DAY);                    // the first wait is over, the excess not taken
        Check.eq(T0 + 70 * DAY, b.excessAt);
        Check.eq(AMOUNT - 40_000 * UNIT, s.bondAmount);
        s.amount(AMOUNT, T0 + 41 * DAY);                                    // a raise: no excess is left, the time stays
        Check.eq(T0 + 70 * DAY, b.excessAt);
        s.amount(AMOUNT - 10_000 * UNIT, T0 + 100 * DAY);                   // lowered again: 30 days from now
        Check.eq(T0 + 130 * DAY, b.excessAt);
        s.amount(AMOUNT - 10_000 * UNIT, T0 + 101 * DAY);                   // the same amount: not a lowering
        Check.eq(0L, low.excessAt);
        Check.eq(T0 + 130 * DAY, b.excessAt);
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

    /**
     * C-2 (final review): atStake counts the ex-members whose bond Bonds still holds locked (not yet cleared by a
     * BondClear) and those slashed and not settled; never a current member, a never-member, an inert bond, a bond
     * withdrawn (its record is gone) or one cleared for its current exit.
     */
    static void testAtStakeCountsExMembersWithBondsStillHeld() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond[] b = new CsUsdcBonds.Bond[7];
        for (int i = 0; i < 7; i++) {
            b[i] = bound(s, i, T0);
            b[i].locked = true;
        }
        s.members(CsUsdcBonds.Members.parse(members(0, 1, 2, 3, 4)), 0, T0);
        Check.eq(0, s.atStake(T0 + 10));                                    // members, and 5 and 6 never were
        s.members(CsUsdcBonds.Members.parse(members(1, 2, 3, 4)), 1, T0 + 1);
        Check.eq(1, s.atStake(T0 + 10));                                    // 0 left, bond locked and held
        b[0].clearedExit = b[0].exitNonce;
        Check.eq(0, s.atStake(T0 + 10));                                    // its BondClear applied
        b[1].slashId = s.addSlash(b[1].node, new byte[20], T0, new byte[32], 1_000_000L, false, -1);  // slashed, still in the copy: not counted twice
        Check.eq(0, s.atStake(T0 + 10));
        s.members(CsUsdcBonds.Members.parse(members(2, 3, 4)), 2, T0 + 2);
        Check.eq(1, s.atStake(T0 + 10));                                    // 1 left slashed, unsettled
        b[1].cs = 0;                                                 // slashed bonds hold no CS: still at stake while contestable
        Check.eq(1, s.atStake(T0 + 10));
        Check.eq(0, s.atStake(T0 + CsUsdcBonds.Bonds.VAULT_MS));     // 30 days, no appeal: contestable no more, the bar drops by time
        s.appeal(b[1].slashId, b[1].node, new byte[32], T0 + 10);
        Check.eq(1, s.atStake(T0 + CsUsdcBonds.Bonds.VAULT_MS));     // appealed: counts until returnSlash or an uphold settles it
        s.bonds.remove(CsUsdcBonds.Enc.of(b[1].node));                         // settled: its record is compacted
        Check.eq(0, s.atStake(T0 + 10));
        b[2].locked = false;
        s.members(CsUsdcBonds.Members.parse(members(3, 4)), 3, T0 + 3);
        Check.eq(0, s.atStake(T0 + 10));                                    // 2 left but its bond was never locked
        s.members(CsUsdcBonds.Members.parse(members(4, 5)), 4, T0 + 4);
        Check.eq(1, s.atStake(T0 + 10));                                    // 3 left, locked (6 joined: a member, never an ex-member)
        s.members(CsUsdcBonds.Members.parse(members(3, 4, 5)), 5, T0 + 5);
        Check.eq(0, s.atStake(T0 + 10));                                    // 3 came back: a member again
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
        s.wallets[w * CsUsdcBonds.Bonds.WAL + 52] = 1;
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
        CsUsdcBonds.Bond b1 = s.bind(Keys.key(2, 0), String.format("0x%040x", 1000), signer(50), Keys.key(9, 0), 1, T0, null);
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

    /**
     * Table stuffing 1b (owner ruling 2026-12-13): on a full table bindBond evicts the idle bond bound earliest, never
     * a listed (member or past member) or slashed one; (i) inert for 7 days; (ii) locked, withdrawable as an
     * applicant's (7 days after Rejected or Cancelled, 180 days after the lock). An evicted inert bond frees its keys.
     */
    static void testIdleEviction() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        CsUsdcBonds.Bond[] b = new CsUsdcBonds.Bond[64];
        for (int i = 0; i < 64; i++) {
            b[i] = bound(s, i, T0 + i);
            b[i].listed = true;
        }
        Check.eq(null, s.idle(T0 + 1000 * DAY));
        b[10].listed = false;                                       // inert, bound at T0 + 10
        Check.eq(null, s.idle(T0 + 10 + 7 * DAY - 1));
        Check.isTrue(s.idle(T0 + 10 + 7 * DAY) == b[10], "inert for 7 days");
        b[20].listed = false;
        b[20].locked = true;                                        // locked, Rejected at T0 + 5 days
        b[20].lockedAt = T0;
        b[20].status = CsUsdcBonds.RS_REJECTED;
        b[20].statusAt = T0 + 5 * DAY;
        b[30].listed = false;
        b[30].locked = true;
        b[30].lockedAt = T0;
        b[30].status = 1;
        b[40].listed = false;
        b[40].slashId = 3;                                           // slashed: never
        b[40].locked = true;
        b[40].lockedAt = T0;
        b[40].status = CsUsdcBonds.RS_CANCELLED;
        Check.isTrue(s.idle(T0 + 12 * DAY - 1) == b[10], "the Rejected one waits 7 days");
        b[10].listed = true;
        Check.eq(null, s.idle(T0 + 12 * DAY - 1));
        Check.isTrue(s.idle(T0 + 12 * DAY) == b[20], "7 days after Rejected");
        b[20].listed = true;
        Check.eq(null, s.idle(T0 + 180 * DAY - 1));
        Check.isTrue(s.idle(T0 + 180 * DAY) == b[30], "180 days after the lock");
        b[30].listed = true;
        b[10].listed = false;
        CsUsdcBonds.Bond ev = s.idle(T0 + 180 * DAY);
        Check.isTrue(ev == b[10], "the earliest bound first");
        byte[] node = Keys.key(1, 99);
        s.pay(node, AMOUNT, T0);
        Check.throwsPrefix("limit", () -> s.bind(node, String.format("0x%040x", 9999), signer(999), Keys.key(9, 99), 0, T0,
                null));
        int keys = s.keys.length;
        s.bind(node, String.format("0x%040x", 9999), signer(999), Keys.key(9, 99), 0, T0 + 180 * DAY, ev);
        Check.eq(64, s.bonds.size());
        Check.isTrue(s.bond(Keys.key(2, 10)) == null, "evicted");
        Check.eq("", s.keyText(signer(10)));                         // its keys freed, the new one bound
        Check.eq(keys, s.keys.length);
        Check.eq(-1, s.wallet(Keys.key(2, 10), false));              // and its wallet record
    }
}
