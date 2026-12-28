/**
 * getPause (spec §5.10, revision 9.30): a free getter. The unit stubs' every API call throws, the block time included;
 * the kind is that at the contract's last recorded call (core.lastTime, which core.now sets as a call does), so it can
 * still say 2 after fullUntil when no call came since.
 */
final class GetPauseTest {

    static void testReadsNoBlockTime() {
        Check.eq("0|0|-1|-1|-1|-1", new CsUsdcToken().getPause());
    }

    static void testKindAfterFullUntilIsThatOfTheLastCall() {
        CsUsdcToken.Members m = PauseTest.m7();
        CsUsdcToken t = new CsUsdcToken();
        long t0 = PauseTest.T0;
        long until = t0 + CsUsdcToken.Pause.FULL_MS;
        t.pause.pause(PauseTest.w(m, 0), "x", t.core.now(t0));
        t.pause.pause(PauseTest.w(m, 1), "y", t.core.now(t0));
        String head = "|1|" + PauseTest.w(m, 0) + "|" + PauseTest.w(m, 1) + "|" + t0 + "|" + until;
        // fullUntil has passed for the reader, and no call came since
        Check.eq("2" + head, t.getPause());
        t.core.now(until);
        Check.eq("1" + head, t.getPause());
    }
}
