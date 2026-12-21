import java.math.BigInteger;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** The signer-set copy (plan Task 7, spec §5.3): genesis, strict nonce, vault domain, lag, excluded keys. */
final class CopyTest {

    static String hx(byte[] b) {
        return CsUsdcLib.Enc.of(b);
    }

    /** The vault domain of eip712.json (Polygon Amoy, the vectors' vault). */
    static byte[] vaultDomain() {
        Map<String, Object> d = TestJson.obj(TestJson.vectors("eip712.json").get("domain"));
        return CsUsdcLib.Enc.domainVault(Long.parseLong((String) d.get("chainId")), (String) d.get("verifyingContract"));
    }

    /** The relayed SignerSet: fields nonce|freezeFounders, payload the members. */
    static CsUsdcLib.Cert set(long nonce, boolean freeze, String payload) {
        return CsUsdcLib.Cert.parse("SignerSet", nonce + "|" + (freeze ? "1" : "0"), payload, new byte[32]);
    }

    /** The vault's digest of a relayed SignerSet. */
    static byte[] digest(byte[] dom, CsUsdcLib.Cert c) {
        return CsUsdcLib.Enc.digest(dom, c.members.hashStruct(c.u64(0), c.bool(1)));
    }

    /** A copy holding test members from..from+n-1 (MembersTest.set) as set 0. */
    static CsUsdcLib.Copy copy(int from, int n, long now) {
        CsUsdcLib.Copy c = new CsUsdcLib.Copy();
        c.genesis(CsUsdcLib.Members.parse(MembersTest.set(from, n)), now);
        return c;
    }

    /** Test members of the given indexes (Sign.key), as a payload sorted by signer. */
    static String members(int... idx) {
        TreeMap<String, String> by = new TreeMap<>();
        for (int i : idx) {
            String a = Sign.address(Sign.key(i));
            by.put(a, a + ":" + Keys.wallet(7, i) + ":" + MembersTest.evm(i));
        }
        return String.join(",", by.values());
    }

    static String apply(CsUsdcLib.Copy c, byte[] dom, CsUsdcLib.Cert s, long now, int... signers) {
        return c.applySignerSet(80002L, dom, s, s.payload, CertTest.signSorted(digest(dom, s), signers), now);
    }

    // ---- the vault's own vectors --------------------------------------------------------------------

    static void testVaultSignerSetVectors() {
        Map<String, Object> f = TestJson.vectors("eip712.json");
        byte[] dom = vaultDomain();
        // set 0 of the copy: K1-K3 of eip712.json, sorted by signer
        List<Object> keys = TestJson.list(f.get("keys"));
        TreeMap<String, String> e = new TreeMap<>();
        TreeMap<String, BigInteger> priv = new TreeMap<>();
        int i = 0;
        for (Object o : keys) {
            Map<String, Object> k = TestJson.obj(o);
            String a = (String) k.get("address");
            e.put(a, a + ":" + Keys.wallet(9, i) + ":" + MembersTest.evm(i));
            priv.put(a, new BigInteger(((String) k.get("privateKey")).substring(2), 16));
            i++;
        }
        String set0 = String.join(",", e.values());
        CsUsdcLib.Copy c = new CsUsdcLib.Copy();
        c.genesis(CsUsdcLib.Members.parse(set0), 1_000L);
        Check.eq(0L, c.nonce);
        Check.eq(1_000L, c.appliedAt);
        Check.eq(3, c.n());
        Check.eq(2, c.t());
        Check.eq(2, c.majority());
        Check.eq(2, c.twoThirds());
        Check.eq(2, c.u());
        Check.eq("0|1000|" + set0, c.text());

        // nonce 1: the same K1-K3 (freezeFounders true, as every later set), signed by K1 and K3
        CsUsdcLib.Cert s1 = set(1, true, set0);
        byte[] d1 = digest(dom, s1);
        TreeMap<String, byte[]> sig = new TreeMap<>();
        for (Map.Entry<String, BigInteger> k : priv.entrySet()) {
            sig.put(k.getKey(), Sign.sign(k.getValue(), d1));
        }
        sig.remove(TestJson.obj(keys.get(1)).get("address"));       // K2 does not sign: T = 2 of 3
        Check.eq("applied", c.applySignerSet(80002L, dom, s1, set0, Sign.text(sig.values().toArray(new byte[0][])), 2_000L));
        Check.eq(1L, c.nonce);
        Check.eq(2_000L, c.appliedAt);

        // nonce 2: the vault's vector signerset-3 verbatim (its members, its signatures by K1, K3, K2)
        Map<String, Object> v = TestJson.vector(f, "signerset-3");
        Map<String, Object> m = TestJson.obj(v.get("message"));
        String p3 = MembersTest.payloadOf(m);
        CsUsdcLib.Cert s3 = set(Long.parseLong((String) m.get("nonce")), "true".equals(m.get("freezeFounders")), p3);
        Check.eq(v.get("digest"), hx(digest(dom, s3)));
        Check.eq("applied", c.applySignerSet(80002L, dom, s3, p3, CertTest.sigsOf(v), 3_000L));
        Check.eq(2L, c.nonce);
        Check.eq(3_000L, c.appliedAt);
        Check.eq(p3, c.members().text());

        // a vector with foundersToAdd is not a copy's message: its signatures recover to strangers
        CsUsdcLib.Copy c2 = new CsUsdcLib.Copy();
        c2.genesis(CsUsdcLib.Members.parse(set0), 1_000L);
        c2.nonce = 2;
        Map<String, Object> ff = TestJson.vector(f, "signerset-founders-freeze");
        Map<String, Object> fm = TestJson.obj(ff.get("message"));
        CsUsdcLib.Cert s4 = set(3, true, MembersTest.payloadOf(fm));
        Check.throwsPrefix("signature", () -> c2.applySignerSet(80002L, dom, s4, s4.payload, CertTest.sigsOf(ff), 4_000L));
        // the empty set of the vectors never parses as a relayed SignerSet
        Map<String, Object> em = TestJson.obj(TestJson.vector(f, "signerset-empty-arrays").get("message"));
        Check.throwsPrefix("mismatch", () -> set(3, false, MembersTest.payloadOf(em)));
        Check.eq(2L, c2.nonce);
    }

    static void testStrictNonce() {
        byte[] dom = vaultDomain();
        CsUsdcLib.Copy none = new CsUsdcLib.Copy();
        CsUsdcLib.Cert s1 = set(1, true, members(0, 1, 2));
        Check.throwsPrefix("state", () -> apply(none, dom, s1, 5L, 0, 1));    // no genesis yet
        Check.throwsPrefix("state", () -> none.n());

        CsUsdcLib.Copy c = copy(0, 3, 100L);
        Check.throwsPrefix("done", () -> c.genesis(CsUsdcLib.Members.parse(MembersTest.set(0, 3)), 200L));
        Check.throwsPrefix("state", () -> apply(c, dom, set(2, true, members(0, 1, 2)), 5L, 0, 1));
        Check.throwsPrefix("done", () -> apply(c, dom, set(0, true, members(0, 1, 2)), 5L, 0, 1));
        // the payload argument must be the certificate's
        Check.throwsPrefix("mismatch", () -> c.applySignerSet(80002L, dom, s1, members(0, 1, 3),
                CertTest.signSorted(digest(dom, s1), 0, 1), 5L));
        // another type is not a signer set
        CsUsdcLib.Cert other = CsUsdcLib.Cert.parse("VoteOutcome", "1|2|1|3", "", new byte[32]);
        Check.throwsPrefix("state", () -> c.applySignerSet(80002L, dom, other, "", "", 5L));
        Check.throwsPrefix("signature", () -> apply(c, dom, s1, 5L, 0));
        Check.eq(0L, c.nonce);
        Check.eq(100L, c.appliedAt);

        Check.eq("applied", apply(c, dom, s1, 300L, 0, 1));
        Check.eq(1L, c.nonce);
        Check.eq(300L, c.appliedAt);
        Check.throwsPrefix("done", () -> apply(c, dom, s1, 400L, 0, 1, 2));
        Check.throwsPrefix("done", () -> apply(c, dom, set(0, false, members(0, 1, 2)), 400L, 0, 1, 2));
        Check.throwsPrefix("state", () -> apply(c, dom, set(3, true, members(0, 1, 2)), 400L, 0, 1, 2));
        Check.eq("applied", apply(c, dom, set(2, true, members(0, 1, 2, 3)), 400L, 0, 2));
        Check.eq(2L, c.nonce);
        Check.eq(4, c.n());
        Check.eq(3, c.t());

        // a set signed in another vault domain is not this vault's
        byte[] other2 = CsUsdcLib.Enc.domainVault(80002L, "0x00000000000000000000000000000000000000ff");
        CsUsdcLib.Cert s3 = set(3, true, members(0, 1, 2));
        Check.throwsPrefix("signature", () -> c.applySignerSet(80002L, dom, s3, s3.payload,
                CertTest.signSorted(digest(other2, s3), 0, 1, 2, 3), 500L));
    }

    /** §5.3 Lag: a copy counts its own members only, until it applies the newer set. */
    static void testLagCountsOwnMembers() {
        byte[] dom = vaultDomain();
        CsUsdcLib.Copy c = copy(0, 3, 1L);                          // set 0: {0, 1, 2}
        CsUsdcLib.Cert s1 = set(1, true, members(1, 2, 3));        // the vault's set 1: 0 out, 3 in
        // the new member 3 does not count yet: only 1 of {1, 3} is a member of the copy
        Check.throwsPrefix("signature", () -> apply(c, dom, s1, 2L, 1, 3));
        // the removed member 0 still counts in the copy at nonce 0
        Check.eq("applied", apply(c, dom, s1, 2L, 0, 1));
        // after set 1: 0 no longer counts, 3 does
        CsUsdcLib.Cert s2 = set(2, true, members(1, 2, 3, 4));
        Check.throwsPrefix("signature", () -> apply(c, dom, s2, 3L, 0, 1));
        Check.eq("applied", apply(c, dom, s2, 3L, 1, 3));

        // thresholds follow the copy's own N, not the newer set's
        CsUsdcLib.Copy big = copy(0, 14, 1L);
        Check.eq(14, big.n());
        Check.eq(7, big.t());
        Check.eq(8, big.majority());
        Check.eq(10, big.twoThirds());
        Check.eq(10, big.u());
        CsUsdcLib.Cert small = set(1, true, members(0, 1));
        // C-3: a signer set needs a majority of the copy's set (8 of 14), not T (7)
        Check.throwsPrefix("signature", () -> apply(big, dom, small, 2L, 0, 1, 2, 3, 4, 5));
        Check.throwsPrefix("signature", () -> apply(big, dom, small, 2L, 0, 1, 2, 3, 4, 5, 6));
        Check.eq("applied", apply(big, dom, small, 2L, 0, 1, 2, 3, 4, 5, 6, 7));
        Check.eq(2, big.n());
        Check.eq(2, big.t());
    }

    /**
     * M7 (controller ruling, Task 7): Custody applies every SignerSet exactly as the vault does, so a slashed key
     * counts for a SignerSet; it is excluded only when Custody counts the other certificate types.
     */
    static void testSlashedKeyCountsForSignerSet() {
        byte[] dom = vaultDomain();
        CsUsdcLib.Copy c = copy(0, 3, 1L);                          // T = 2
        long slashed = 1L << c.members().indexOfSigner(Sign.address(Sign.key(0)));
        CsUsdcLib.Cert s1 = set(1, true, members(0, 1, 2));        // still lists the slashed key, as the vault may
        // for another certificate the slashed key does not count: exactly T signers is not enough
        byte[] other = CsUsdcLib.Enc.hash(new byte[]{1});
        String sigs = CertTest.signSorted(other, 0, 1);
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.need(CsUsdcLib.Cert.signers(other, sigs, c.members(), slashed), c.t()));
        // for the SignerSet the vault accepted with exactly T signers, one of them slashed, the copy applies it
        Check.eq("applied", apply(c, dom, s1, 2L, 0, 1));
        Check.eq(1L, c.nonce);
        Check.isTrue(c.members().indexOfSigner(Sign.address(Sign.key(0))) >= 0, "the slashed key stays in the set");
    }

    /** C-3: T signers cannot install a set made of themselves in a copy once T is below the majority (N >= 14). */
    static void testTSignersCannotInstallTheirOwnSet() {
        byte[] dom = vaultDomain();
        for (int n : new int[]{14, 20, 64}) {
            CsUsdcLib.Copy c = copy(0, n, 1L);
            int t = c.t();
            Check.eq(7, t);
            Check.eq(n / 2 + 1, c.majority());
            int[] idx = new int[t];
            for (int i = 0; i < t; i++) {
                idx[i] = i;
            }
            CsUsdcLib.Cert own = set(1, true, members(idx));       // a set of the colluders only
            Check.throwsPrefix("signature", () -> apply(c, dom, own, 2L, idx));
            Check.eq(0L, c.nonce);
            Check.eq(n, c.n());
            int[] maj = new int[c.majority()];
            for (int i = 0; i < maj.length; i++) {
                maj[i] = i;
            }
            Check.eq("applied", apply(c, dom, own, 3L, maj));
            Check.eq(t, c.n());
        }
        // N below 14: majority = T, nothing changes
        for (int n : new int[]{3, 7, 12, 13}) {
            Check.eq(copy(0, n, 1L).t(), copy(0, n, 1L).majority());
        }
    }
}
