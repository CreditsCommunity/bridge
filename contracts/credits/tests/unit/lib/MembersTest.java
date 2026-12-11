import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** Members (plan Task 6, B1): the SignerSet payload of a copy and its vault struct hash. */
final class MembersTest {

    static String hx(byte[] b) {
        return CsUsdcLib.Hex.of(b);
    }

    /** evm wallet of test member i: 0x + 40 hex of i + 1 (non-zero). */
    static String evm(int i) {
        return String.format("0x%040x", i + 1);
    }

    /**
     * The payload "signer:nodeWallet:evmWallet,..." of test members from..from+n-1 (Sign.key), sorted by
     * signer; returns {payload, signer addresses in member order joined by ","}.
     */
    static String set(int from, int n) {
        TreeMap<String, String> bySigner = new TreeMap<>();
        for (int i = from; i < from + n; i++) {
            String a = Sign.address(Sign.key(i));
            bySigner.put(a, a + ":" + Keys.wallet(7, i) + ":" + evm(i));
        }
        return String.join(",", bySigner.values());
    }

    static String entry(String signer, int node, int evm) {
        return signer + ":" + Keys.wallet(7, node) + ":" + evm(evm);
    }

    static String addr(int last) {
        return String.format("0x%040x", last);
    }

    // ---- the signerset-* vectors of eip712.json (vault plan) ------------------------------------

    static String payloadOf(Map<String, Object> m) {
        String[] s = TestJson.strings(m.get("signers"));
        String[] w = TestJson.strings(m.get("nodeWallets"));
        String[] e = TestJson.strings(m.get("evmWallets"));
        List<String> out = new ArrayList<>();
        for (int i = 0; i < s.length; i++) {
            out.add(s[i] + ":" + CsUsdcLib.Base58.encode(CryptoTest.h(w[i])) + ":" + e[i]);
        }
        return String.join(",", out);
    }

    static void testSignerSetVectorsOfEip712() {
        Map<String, Object> f = TestJson.vectors("eip712.json");
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        byte[] dom = CsUsdcLib.Eip712.domainVault(80002L, (String) d.get("verifyingContract"));

        Map<String, Object> v = TestJson.vector(f, "signerset-3");
        Map<String, Object> m = TestJson.obj(v.get("message"));
        CsUsdcLib.Members set = CsUsdcLib.Members.parse(payloadOf(m));
        Check.eq(3, set.signers.length);
        byte[] s = set.hashStruct(Long.parseLong((String) m.get("nonce")), "true".equals(m.get("freezeFounders")));
        Check.eq(v.get("structHash"), hx(s));
        Check.eq(v.get("digest"), hx(CsUsdcLib.Eip712.digest(dom, s)));
        Check.eq(payloadOf(m), set.text());

        // relayed SignerSet messages never carry foundersToAdd (Decision 6): that vector is not a copy's
        Map<String, Object> ff = TestJson.obj(TestJson.vector(f, "signerset-founders-freeze").get("message"));
        CsUsdcLib.Members same = CsUsdcLib.Members.parse(payloadOf(ff));
        Check.isTrue(!TestJson.vector(f, "signerset-founders-freeze").get("structHash").equals(hx(same.hashStruct(3, true))),
                "foundersToAdd is always empty in a copy");
        // the empty set of the vault's vectors is not a set a copy can hold
        Map<String, Object> empty = TestJson.obj(TestJson.vector(f, "signerset-empty-arrays").get("message"));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(payloadOf(empty)));
    }

    static void testTwoTo64Sorted() {
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(set(0, 1)));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(""));
        Check.eq(2, CsUsdcLib.Members.parse(set(0, 2)).signers.length);
        String p64 = set(0, 64);
        CsUsdcLib.Members m64 = CsUsdcLib.Members.parse(p64);
        Check.eq(64, m64.signers.length);
        Check.eq(p64, m64.text());
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(set(0, 65)));

        String a = entry(addr(0xa1), 1, 1);
        String b = entry(addr(0xa2), 2, 2);
        String c = entry(addr(0xa3), 3, 3);
        Check.eq(3, CsUsdcLib.Members.parse(a + "," + b + "," + c).signers.length);
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(b + "," + a + "," + c));           // unsorted
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + a + "," + c));           // duplicate signer
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + entry(addr(0xa2), 1, 2))); // duplicate node
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + b + ","));               // trailing comma
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + ",," + b));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + b.toUpperCase().replace("0X", "0x")));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(addr(0) + ":" + Keys.wallet(7, 1) + ":" + evm(1) + "," + b));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + addr(0xa2) + ":" + Keys.wallet(7, 2) + ":" + addr(0)));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + addr(0xa2) + ":" + Keys.base58(new byte[32]) + ":" + evm(2)));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + addr(0xa2) + ":1" + Keys.wallet(7, 2) + ":" + evm(2)));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + addr(0xa2) + ":" + Keys.wallet(7, 2)));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + "," + b + ":x"));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Members.parse(a + ", " + b));

        CsUsdcLib.Members m = CsUsdcLib.Members.parse(a + "," + b + "," + c);
        Check.eq(1, m.indexOfSigner(addr(0xa2)));
        Check.eq(-1, m.indexOfSigner(addr(0xa4)));
        Check.eq(2, m.indexOfNode(Keys.key(7, 3)));
        Check.eq(-1, m.indexOfNode(Keys.key(7, 4)));
        Check.isTrue(Arrays.equals(Keys.key(7, 1), m.nodes[0]));
        Check.eq(evm(2), m.evms[1]);
    }

    static void testHashStructFollowsNonceAndFreeze() {
        CsUsdcLib.Members m = CsUsdcLib.Members.parse(set(0, 3));
        Check.isTrue(!Arrays.equals(m.hashStruct(1, true), m.hashStruct(2, true)));
        Check.isTrue(!Arrays.equals(m.hashStruct(1, true), m.hashStruct(1, false)));
        Check.eq(hx(CsUsdcLib.Eip712.hashSignerSet(1, m.signers, m.nodes, m.evms, new String[0], true)), hx(m.hashStruct(1, true)));
        Check.isTrue(new BigInteger(1, m.hashStruct(0, false)).signum() != 0);
    }
}
