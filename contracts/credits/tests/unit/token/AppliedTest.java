/**
 * Token's record hashes of the last 256 applied mint orders (spec §5.5.3): one slot per depositId mod 256, which id a
 * slot holds read from the applied window alone. relay and relayMany: harness/token/test_applied.py.
 */
final class AppliedTest {

    static byte[] h(int i) {
        return Keys.key(7, i);
    }

    static String x(int i) {
        return CsUsdcToken.Enc.of(h(i));
    }

    /** What a mint order does with its id and record hash. */
    static void apply(CsUsdcToken t, long id) {
        t.ledger.done.add(id);
        t.ledger.hashes = t.ledger.done.keep(t.ledger.hashes, id, h((int) id));
    }

    static void testEmptyContractKeepsNothing() {
        CsUsdcToken t = new CsUsdcToken();
        Check.eq(0, t.ledger.hashes.length);
        Check.eq("-\n-", t.getApplied(0, 2));
        Check.eq("", t.getApplied(0, 0));
        Check.eq("", t.getApplied(0, -1));
    }

    static void testGrownToTheHighestSlot() {
        CsUsdcToken t = new CsUsdcToken();
        apply(t, 3);
        Check.eq(4 * 32, t.ledger.hashes.length);
        apply(t, 1);
        Check.eq(4 * 32, t.ledger.hashes.length);
        Check.eq("-\n" + x(1) + "\n-\n" + x(3) + "\n-", t.getApplied(0, 5));
    }

    static void testWindowEdgesAndReuse() {
        CsUsdcToken t = new CsUsdcToken();
        apply(t, 255);
        apply(t, 0);
        Check.eq(256 * 32, t.ledger.hashes.length);
        Check.eq(x(0) + "\n-", t.getApplied(0, 2));
        Check.eq("-\n" + x(255) + "\n-", t.getApplied(254, 3));
        apply(t, 256);                              // the slot of id 0
        Check.eq("-", t.getApplied(0, 1));
        Check.eq(x(256), t.getApplied(256, 1));
        Check.eq("-", t.getApplied(512, 1));        // the slot holds 256, not 512
        Check.eq(256 * 32, t.ledger.hashes.length);
    }

    static void testAnyIdAndAnyCount() {
        CsUsdcToken t = new CsUsdcToken();
        apply(t, 0);
        Check.eq("-\n-\n" + x(0), t.getApplied(-2, 3));
        Check.eq(256, t.getApplied(0, 1000).split("\n").length);
        Check.eq(256, t.getApplied(0, Integer.MAX_VALUE).split("\n").length);
        Check.eq("", t.getApplied(Long.MAX_VALUE, 3));
    }
}
