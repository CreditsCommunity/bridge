/** Bonds' end of life (merged into Bonds, Task 13) (spec §5.6.5): the block once, the hold on the members at the block. */
final class LifeTest {

    static void testBlockOnceHoldsMembersAtBlock() {
        CsUsdcBonds.Bonds l = new CsUsdcBonds.Bonds();
        byte[] a = Keys.key(2, 0);
        byte[] c = Keys.key(2, 2);
        Check.isTrue(!l.holdsBond(a), "not blocked");
        l.block(77, CsUsdcBonds.Members.parse(BondsTest.members(0, 1)));
        Check.isTrue(l.blocked, "blocked");
        Check.eq(77L, l.blockedAt);
        Check.isTrue(l.holdsBond(a), "a member at the block is held");
        Check.isTrue(!l.holdsBond(c), "a non-member keeps the normal rules");
        l.block(99, CsUsdcBonds.Members.parse(BondsTest.members(2, 3)));          // once
        Check.eq(77L, l.blockedAt);
        Check.isTrue(!l.holdsBond(c), "the second block changes nothing");
        l.release(a);                                                               // an applied early release
        Check.isTrue(!l.holdsBond(a), "released");
        Check.isTrue(l.holdsBond(Keys.key(2, 1)), "the other member is still held");
        l.release(null);                                                            // the final release
        Check.isTrue(!l.holdsBond(Keys.key(2, 1)), "final");
    }

    /** The releases: at most 64 node wallets (a further one is ignored), and `final`. */
    static void testReleasesBound() {
        CsUsdcBonds.Bonds l = new CsUsdcBonds.Bonds();
        for (int i = 0; i < 65; i++) {
            l.release(Keys.key(3, i));
        }
        Check.eq(64 * 32, l.releases.length);
        l.release(Keys.key(3, 0));
        Check.eq(64 * 32, l.releases.length);
    }
}
