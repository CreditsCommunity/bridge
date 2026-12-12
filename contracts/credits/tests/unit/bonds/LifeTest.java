/** Bonds' end of life as Task 12 holds it (merged into Bonds, Task 13) (spec §5.6.5): the block once, and the hold on the members at the block. */
final class LifeTest {

    static void testBlockOnceHoldsMembersAtBlock() {
        CsUsdcBonds.Bonds l = new CsUsdcBonds.Bonds();
        String a = CsUsdcBonds.Enc.of(Keys.key(2, 0));
        String c = CsUsdcBonds.Enc.of(Keys.key(2, 2));
        Check.isTrue(!l.holdsBond(a), "not blocked");
        l.block(77, CsUsdcBonds.Members.parse(BondsTest.members(0, 1)));
        Check.isTrue(l.blocked, "blocked");
        Check.eq(77L, l.blockedAt);
        Check.isTrue(l.holdsBond(a), "a member at the block is held");
        Check.isTrue(!l.holdsBond(c), "a non-member keeps the normal rules");
        l.block(99, CsUsdcBonds.Members.parse(BondsTest.members(2, 3)));          // once
        Check.eq(77L, l.blockedAt);
        Check.isTrue(!l.holdsBond(c), "the second block changes nothing");
        l.releases.add(a);                                                          // an applied early release (Task 14)
        Check.isTrue(!l.holdsBond(a), "released");
        l.released = true;                                                          // the final release
        Check.isTrue(!l.holdsBond(CsUsdcBonds.Enc.of(Keys.key(2, 1))), "final");
    }
}
