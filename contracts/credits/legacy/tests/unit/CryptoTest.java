import java.math.BigDecimal;
import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;

final class CryptoTest {

    static byte[] ascii(String s) {
        byte[] b = new byte[s.length()];
        for (int i = 0; i < b.length; i++) {
            b[i] = (byte) s.charAt(i);
        }
        return b;
    }

    static byte[] h(String hex) {
        return CsUsdcBridge.Hex.bytes(hex, (hex.length() - 2) / 2, "test");
    }

    static String hx(byte[] b) {
        return CsUsdcBridge.Hex.of(b);
    }

    static byte[] k(byte[] a, byte[] b) {
        byte[] c = new byte[a.length + b.length];
        System.arraycopy(a, 0, c, 0, a.length);
        System.arraycopy(b, 0, c, a.length, b.length);
        return CsUsdcBridge.Keccak.hash(c);
    }

    static byte[] leaf(int i) {
        return CsUsdcBridge.Keccak.hash(new byte[]{(byte) i});
    }

    // ---- Keccak ---------------------------------------------------------------------------------

    static void testKeccakEmpty() {
        Check.eq("0xc5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470", hx(CsUsdcBridge.Keccak.hash(new byte[0])));
    }

    static void testKeccakAbc() {
        Check.eq("0x4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45", hx(CsUsdcBridge.Keccak.hash(ascii("abc"))));
    }

    static void testKeccakRateBoundaries() {
        // 135, 136 and 137 bytes straddle the padding block (rate 136)
        for (int n : new int[]{135, 136, 137, 272}) {
            byte[] a = new byte[n];
            Check.eq(32, CsUsdcBridge.Keccak.hash(a).length);
        }
        Check.isTrue(!Arrays.equals(CsUsdcBridge.Keccak.hash(new byte[135]), CsUsdcBridge.Keccak.hash(new byte[136])));
    }

    // ---- secp256k1 --------------------------------------------------------------------------------

    // eth-account: Account.unsafe_sign_hash(keccak(b"bridge"),
    //   0x4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318) (a public test key)
    static final String BRIDGE_SIG = "0x2d29494a3632fe32f0bb84b40f0ae2045655f96420218627526e930692457fb9"
            + "73bd4e5090e1038dfbb8234ea7cb5075cc973ea6113c1afa922c8255ad7818941c";
    // the same signature with s' = n - s and v flipped
    static final String BRIDGE_SIG_HIGH_S = "0x2d29494a3632fe32f0bb84b40f0ae2045655f96420218627526e930692457fb9"
            + "8c42b1af6f1efc720447dcb15834af88ee179e409e0c85412da5dc3722be28ad1b";

    static void testRecoverKnownVector() {
        byte[] digest = CsUsdcBridge.Keccak.hash(ascii("bridge"));
        Check.eq("0x0683d1c283a672fc58eb7940a0dba83ea98b96966a9ca1b030dec2c60cea4d1e", hx(digest));
        Check.eq("0x2c7536e3605d9c16a7a3d7b1898e529396a65c23", CsUsdcBridge.Secp.recoverAddress(digest, h(BRIDGE_SIG)));
        // v must be 27 or 28, like the vault (OpenZeppelin tryRecover, ecrecover): 0/1 recover nothing
        for (int v : new int[]{0, 1, 26, 29, 255}) {
            byte[] sig = h(BRIDGE_SIG);
            sig[64] = (byte) v;
            Check.eq("", CsUsdcBridge.Secp.recoverAddress(digest, sig));
        }
        // another digest recovers another address
        byte[] other = digest.clone();
        other[0] ^= 1;
        Check.isTrue(!"0x2c7536e3605d9c16a7a3d7b1898e529396a65c23".equals(CsUsdcBridge.Secp.recoverAddress(other, h(BRIDGE_SIG))));
    }

    static void testHighSRejected() {
        byte[] digest = CsUsdcBridge.Keccak.hash(ascii("bridge"));
        Check.eq("", CsUsdcBridge.Secp.recoverAddress(digest, h(BRIDGE_SIG_HIGH_S)));
        byte[] badV = h(BRIDGE_SIG);
        badV[64] = 29;
        Check.eq("", CsUsdcBridge.Secp.recoverAddress(digest, badV));
        byte[] zeroR = h(BRIDGE_SIG);
        Arrays.fill(zeroR, 0, 32, (byte) 0);
        Check.eq("", CsUsdcBridge.Secp.recoverAddress(digest, zeroR));
        Check.eq("", CsUsdcBridge.Secp.recoverAddress(digest, new byte[64]));
        Check.eq("", CsUsdcBridge.Secp.recoverAddress(new byte[31], h(BRIDGE_SIG)));
    }

    // ---- Merkle ------------------------------------------------------------------------------------

    static void testMerkleFourLeaves() {
        List<byte[]> l = new ArrayList<>();
        for (int i = 0; i < 4; i++) {
            l.add(leaf(i));
        }
        byte[] expected = k(k(leaf(0), leaf(1)), k(leaf(2), leaf(3)));
        Check.eq(hx(expected), hx(CsUsdcBridge.Merkle.root(l)));
        Check.eq("0xdd5115b5dcca3db0bffa31064a0d21f21362cd02e1263e47d69e38bbeec1d359", hx(CsUsdcBridge.Merkle.root(l)));
    }

    static void testMerkleOddPromoted() {
        List<byte[]> l = new ArrayList<>();
        for (int i = 0; i < 3; i++) {
            l.add(leaf(i));
        }
        Check.eq("0x16b3b61bbefc0f3ab09b396055fb28c3993e2deea748b4f4721866e1a2ed05eb", hx(CsUsdcBridge.Merkle.root(l)));
        Check.eq(hx(k(k(leaf(0), leaf(1)), leaf(2))), hx(CsUsdcBridge.Merkle.root(l)));
        List<byte[]> one = new ArrayList<>();
        one.add(leaf(9));
        Check.eq(hx(leaf(9)), hx(CsUsdcBridge.Merkle.root(one)));
    }

    static void testMerkleVerify1024() {
        List<byte[]> l = new ArrayList<>();
        for (int i = 0; i < 1024; i++) {
            l.add(CsUsdcBridge.Keccak.hash(new byte[]{(byte) (i >> 8), (byte) i}));
        }
        byte[] root = CsUsdcBridge.Merkle.root(l);
        int index = 777;
        // the path built here, independently of Merkle: level by level, sibling = index ^ 1
        byte[][] siblings = new byte[10][];
        List<byte[]> level = l;
        int idx = index;
        for (int d = 0; d < 10; d++) {
            siblings[d] = level.get(idx ^ 1);
            List<byte[]> up = new ArrayList<>();
            for (int i = 0; i < level.size(); i += 2) {
                up.add(k(level.get(i), level.get(i + 1)));
            }
            level = up;
            idx >>= 1;
        }
        Check.eq(hx(root), hx(level.get(0)));
        Check.isTrue(CsUsdcBridge.Merkle.verify(l.get(index), index, siblings, root), "path verifies");
        Check.isTrue(!CsUsdcBridge.Merkle.verify(l.get(index), 776, siblings, root), "wrong index fails");
        Check.isTrue(!CsUsdcBridge.Merkle.verify(l.get(776), index, siblings, root), "wrong leaf fails");
        siblings[4] = siblings[4].clone();
        siblings[4][31] ^= 1;
        Check.isTrue(!CsUsdcBridge.Merkle.verify(l.get(index), index, siblings, root), "flipped sibling fails");
    }

    // ---- EIP-712 against testvectors/eip712.json (owned by the vault plan) -------------------------

    static BigDecimal usdcOfUnits(String units) {
        return new BigDecimal(new BigInteger(units), 6);
    }

    static byte[][] bytes32s(Object o) {
        String[] s = TestJson.strings(o);
        byte[][] out = new byte[s.length][];
        for (int i = 0; i < s.length; i++) {
            out[i] = h(s[i]);
        }
        return out;
    }

    static void testVaultDomainVector() {
        Map<String, Object> f = TestJson.vectors("eip712.json");
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        Check.eq("80002", d.get("chainId"));
        Check.eq(d.get("separator"), hx(CsUsdcBridge.Eip712.domainVault(80002L, (String) d.get("verifyingContract"))));
    }

    static void checkSignerSet(Map<String, Object> f, String name) {
        Map<String, Object> v = TestJson.vector(f, name);
        Map<String, Object> m = TestJson.obj(v.get("message"));
        byte[] s = CsUsdcBridge.Eip712.hashSignerSet(Long.parseUnsignedLong((String) m.get("nonce")),
                TestJson.strings(m.get("signers")), bytes32s(m.get("nodeWallets")), TestJson.strings(m.get("evmWallets")),
                TestJson.strings(m.get("foundersToAdd")), "true".equals(m.get("freezeFounders")));
        Check.eq(v.get("structHash"), hx(s));
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        byte[] dom = CsUsdcBridge.Eip712.domainVault(80002L, (String) d.get("verifyingContract"));
        Check.eq(v.get("digest"), hx(CsUsdcBridge.Eip712.digest(dom, s)));
    }

    static void testSignerSetVector() {
        Map<String, Object> f = TestJson.vectors("eip712.json");
        checkSignerSet(f, "signerset-3");
        checkSignerSet(f, "signerset-founders-freeze");
        checkSignerSet(f, "signerset-empty-arrays");
    }

    static byte[] claim(Map<String, Object> m, long id) {
        int kind = Integer.parseInt((String) m.get("kind"));
        return CsUsdcBridge.Eip712.hashClaim(id, kind, (String) m.get("to"), usdcOfUnits((String) m.get("amount")),
                kind == 0 ? null : h((String) m.get("creditsTo")), kind == 0 ? "" : (String) m.get("fallback"));
    }

    static void testClaimMaxUnsigned() {
        Map<String, Object> v = TestJson.vector(TestJson.vectors("eip712.json"), "claim-max");
        Map<String, Object> m = TestJson.obj(v.get("message"));
        Check.eq("18446744073709551615", m.get("withdrawalId"));
        Check.eq(v.get("structHash"), hx(claim(m, -1L)));
    }

    static void testClaimAndPauseVectors() {
        Map<String, Object> f = TestJson.vectors("eip712.json");
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        byte[] dom = CsUsdcBridge.Eip712.domainVault(80002L, (String) d.get("verifyingContract"));
        int claims = 0;
        for (Object o : TestJson.list(f.get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            Map<String, Object> m = TestJson.obj(v.get("message"));
            byte[] s;
            if ("Claim".equals(v.get("primaryType"))) {
                s = claim(m, Long.parseUnsignedLong((String) m.get("withdrawalId")));
                claims++;
            } else if ("Pause".equals(v.get("primaryType"))) {
                s = CsUsdcBridge.Eip712.hashPause(Long.parseUnsignedLong((String) m.get("nonce")),
                        Long.parseUnsignedLong((String) m.get("deadline")));
            } else {
                continue;
            }
            Check.eq(v.get("structHash"), hx(s));
            byte[] digest = CsUsdcBridge.Eip712.digest(dom, s);
            Check.eq(v.get("digest"), hx(digest));
            for (Object so : TestJson.list(v.get("signatures"))) {
                Map<String, Object> sg = TestJson.obj(so);
                String got = CsUsdcBridge.Secp.recoverAddress(digest, h((String) sg.get("sig")));
                Check.eq(Boolean.TRUE.equals(sg.get("valid")) ? sg.get("signer") : "", got);
            }
        }
        Check.eq(3, claims);
    }

    static void testClaimKind0IgnoresCreditsToAndFallback() {
        Map<String, Object> v = TestJson.vector(TestJson.vectors("eip712.json"), "claim-kind0-16.1");
        String expected = (String) v.get("structHash");
        String bob = "0x0000000000000000000000000000000000000b0b";
        Check.eq(expected, hx(CsUsdcBridge.Eip712.hashClaim(0, 0, bob, new BigDecimal("199.95"), null, null)));
        Check.eq(expected, hx(CsUsdcBridge.Eip712.hashClaim(0, 0, bob, new BigDecimal("199.95"), new byte[32], "")));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Eip712.hashClaim(0, 0, "0x" + "00".repeat(20), BigDecimal.ONE, null, ""));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Eip712.hashClaim(0, 1, bob, BigDecimal.ONE, null, bob));
        Check.throwsPrefix("address", () -> CsUsdcBridge.Eip712.hashClaim(0, 1, bob, BigDecimal.ONE, new byte[32], ""));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Eip712.hashClaim(0, 2, bob, BigDecimal.ONE, null, ""));
        Check.throwsPrefix("amount", () -> CsUsdcBridge.Eip712.hashClaim(0, 0, bob, new BigDecimal("0.0000001"), null, ""));
    }

    // ---- Bind / Leave against testvectors/bind.json (owned by this plan) ---------------------------

    static void testBindVectors() {
        Map<String, Object> f = TestJson.vectors("bind.json");
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        Check.eq("CreditsUsdcBridgeBind", d.get("name"));
        Check.eq("80002", d.get("chainId"));
        Check.isTrue(!d.containsKey("verifyingContract"), "three-field domain");
        byte[] dom = CsUsdcBridge.Eip712.domainBind(80002L);
        Check.eq(d.get("separator"), hx(dom));
        int seen = 0;
        boolean max = false;
        for (Object o : TestJson.list(f.get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            Map<String, Object> m = TestJson.obj(v.get("message"));
            Check.eq("80002", m.get("chainId"));
            long nonce = Long.parseUnsignedLong((String) m.get("nonce"));
            byte[] contract = h((String) m.get("creditsContract"));
            byte[] s;
            if ("Bind".equals(v.get("primaryType"))) {
                s = CsUsdcBridge.Eip712.hashBind(h((String) m.get("nodeWallet")), (String) m.get("evmWallet"),
                        (String) m.get("evmSigner"), h((String) m.get("csReturn")), 80002L, contract, nonce);
            } else {
                Check.eq("Leave", v.get("primaryType"));
                s = CsUsdcBridge.Eip712.hashLeave(h((String) m.get("nodeWallet")), 80002L, contract, nonce);
            }
            if ("bind-max".equals(v.get("name"))) {
                Check.eq(-1L, nonce);
                max = true;
            }
            Check.eq(v.get("structHash"), hx(s));
            byte[] digest = CsUsdcBridge.Eip712.digest(dom, s);
            Check.eq(v.get("digest"), hx(digest));
            for (Object so : TestJson.list(v.get("signatures"))) {
                Map<String, Object> sg = TestJson.obj(so);
                Check.eq(sg.get("signer"), CsUsdcBridge.Secp.recoverAddress(digest, h((String) sg.get("sig"))));
            }
            seen++;
        }
        Check.eq(4, seen);
        Check.isTrue(max, "bind-max present");
    }

    // ---- Mint data hash (Decision 12) ---------------------------------------------------------------

    static void testMintDataHash() {
        byte[] to = new byte[32];
        Arrays.fill(to, (byte) 0x11);
        byte[] tx = new byte[32];
        Arrays.fill(tx, (byte) 0x22);
        Check.eq("0xd06d907c4c542f89ce7e0c32b56163f82b766f56a8efa50c51ac122483d6bea7",
                hx(CsUsdcBridge.Eip712.mintDataHash(5, to, new BigDecimal("199.95"), new BigDecimal("0.02"), tx)));
        Check.eq("0xda3f79a2967cf59c13a5f7cd046260ae2545fd79ea7980b353e753735e93012d",
                hx(CsUsdcBridge.Eip712.mintDataHash(-1, to, new BigDecimal("1E+15"), BigDecimal.ZERO, tx)));
    }
}
