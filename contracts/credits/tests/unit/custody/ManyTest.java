import java.util.Collections;

/** Custody.getCertsDone (spec §5.2, revision 9.19). relayMany needs the node's API: tests/harness/custody/test_many.py. */
final class ManyTest {

    static String keys(int n) {
        return String.join(",", Collections.nCopies(n, "0"));
    }

    static void testCertsDoneInOrder() {
        CsUsdcCustody c = new CsUsdcCustody();
        for (long w = 0; w < 3; w++) {
            c.withdrawals.add(w, 0, Keys.key(1, 1), WithdrawalsTest.addr(7), 1_000_000L, new byte[32], new byte[20], 1L);
        }
        Check.eq("applied\nnone\napplied\nnone", c.getCertsDone("Burn", "2,3,0,x"));
        Check.eq("none", c.getCertsDone("Genesis", "0"));
    }

    static void testCertsDoneBounds() {
        CsUsdcCustody c = new CsUsdcCustody();
        Check.eq(100, c.getCertsDone("Burn", keys(100)).split("\n").length);
        Check.throwsPrefix("limit", () -> c.getCertsDone("Burn", keys(101)));
        Check.throwsPrefix("limit", () -> c.getCertsDone("Burn", ""));
        Check.throwsPrefix("state", () -> c.getCertsDone("Mint", "0"));
    }
}
