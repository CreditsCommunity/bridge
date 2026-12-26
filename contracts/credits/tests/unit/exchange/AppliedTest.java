/**
 * Exchange's record hashes of the last 256 applied credits (spec §5.7.2): one slot per creditId mod 256, which id a
 * slot holds read from the applied window alone. relay and relayMany: harness/exchange/test_applied.py.
 */
final class AppliedTest {

    static byte[] h(int i) {
        return Keys.key(7, i);
    }

    static String x(int i) {
        return CsUsdcExchange.Enc.of(h(i));
    }

    /** What a credit does with its id and record hash. */
    static void apply(CsUsdcExchange t, long id) {
        t.credits.add(id);
        t.hashes = t.credits.keep(t.hashes, id, h((int) id));
    }

    static void testEmptyContractKeepsNothing() {
        CsUsdcExchange t = new CsUsdcExchange();
        Check.eq(0, t.hashes.length);
        Check.eq("-\n-", t.getApplied(0, 2));
        Check.eq("", t.getApplied(0, 0));
        Check.eq("", t.getApplied(0, -1));
    }

    static void testGrownToTheHighestSlot() {
        CsUsdcExchange t = new CsUsdcExchange();
        apply(t, 3);
        Check.eq(4 * 32, t.hashes.length);
        apply(t, 1);
        Check.eq(4 * 32, t.hashes.length);
        Check.eq("-\n" + x(1) + "\n-\n" + x(3) + "\n-", t.getApplied(0, 5));
    }

    static void testWindowEdgesAndReuse() {
        CsUsdcExchange t = new CsUsdcExchange();
        apply(t, 255);
        apply(t, 0);
        Check.eq(256 * 32, t.hashes.length);
        Check.eq(x(0) + "\n-", t.getApplied(0, 2));
        Check.eq("-\n" + x(255) + "\n-", t.getApplied(254, 3));
        apply(t, 256);                              // the slot of id 0
        Check.eq("-", t.getApplied(0, 1));
        Check.eq(x(256), t.getApplied(256, 1));
        Check.eq("-", t.getApplied(512, 1));        // the slot holds 256, not 512
        Check.eq(256 * 32, t.hashes.length);
    }

    static void testAnyIdAndAnyCount() {
        CsUsdcExchange t = new CsUsdcExchange();
        apply(t, 0);
        Check.eq("-\n-\n" + x(0), t.getApplied(-2, 3));
        Check.eq(256, t.getApplied(0, 1000).split("\n").length);
        Check.eq(256, t.getApplied(0, Integer.MAX_VALUE).split("\n").length);
        Check.eq("", t.getApplied(Long.MAX_VALUE, 3));
    }
}
