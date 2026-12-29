/**
 * getCertsDone of Token (spec §5.2, revision 9.19): what getCertDone answers for each key, one a line, 1 to 100 keys.
 * relayMany itself needs the block time: harness/token/test_many.py.
 */
final class ManyTest {

    static void testCertsDoneIsCertDoneLineByLine() {
        CsUsdcToken x = new CsUsdcToken();
        x.ledger.done.add(0);
        x.ledger.done.add(2);
        Check.eq("applied\nnone\napplied\nnone\nnone", x.getCertsDone("MintOrder", "0,1,2,x,"));
        Check.eq("applied", x.getCertsDone("MintOrder", "0"));
        Check.eq("none\nnone", x.getCertsDone("ExchangeDebits", "0,1"));
        Check.throwsPrefix("state", () -> x.getCertsDone("Mint", "1"));
    }

    static void testCertsDoneBounds() {
        CsUsdcToken x = new CsUsdcToken();
        String hundred = "0,".repeat(99) + "0";
        Check.eq(100, x.getCertsDone("MintOrder", hundred).split("\n").length);
        Check.throwsPrefix("limit", () -> x.getCertsDone("MintOrder", hundred + ",0"));
        Check.throwsPrefix("limit", () -> x.getCertsDone("MintOrder", hundred + ","));
        Check.throwsPrefix("limit", () -> x.getCertsDone("MintOrder", ",".repeat(5000)));
        Check.throwsPrefix("limit", () -> x.getCertsDone("MintOrder", ""));
    }
}
