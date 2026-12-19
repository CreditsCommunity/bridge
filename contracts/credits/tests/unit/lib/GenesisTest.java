import java.util.Arrays;

/** The Genesis check (plan Task 7, spec §5.14 step 6): set 0, versions, bridge, SET0_HASH, signatures. */
final class GenesisTest {

    static final long CHAIN = 80002L;
    static final String VAULT = "0x000000000000000000000000000000000005a017";
    static final String VERSIONS = "1.0.0,1.0.1";

    static String hx(byte[] b) {
        return CsUsdcLib.Enc.of(b);
    }

    static byte[] bridge() {
        return Keys.key(3, 1);
    }

    static String registryKey() {
        return Keys.wallet(3, 1);
    }

    static String set0Hash(String setPayload) {
        return hx(CsUsdcLib.Members.parse(setPayload).hashStruct(0, false));
    }

    /** The 16 relayed fields after bridge (nine addresses and rewards, revision 9.9), for set payload s and versions text v. */
    static String[] values(String s, String v) {
        return new String[]{hx(Keys.key(4, 1)), hx(Keys.key(4, 2)), hx(Keys.key(4, 3)), hx(Keys.key(4, 4)),
            hx(Keys.key(4, 5)), hx(Keys.key(4, 6)), hx(Keys.key(4, 7)), hx(Keys.key(4, 8)), hx(Keys.key(4, 9)), VAULT, set0Hash(s), "20000000000", "4000000000", "50000",
            "1765000800000", hx(CsUsdcLib.Enc.text(v))};
    }

    static CsUsdcLib.Cert cert(String[] values, String payload) {
        return CsUsdcLib.Cert.parse("Genesis", String.join("|", values), payload, bridge());
    }

    /** The Genesis of set 0 = test members 0..n-1, signed by the given members. */
    static Object[] signed(int n, String versions, int... signers) {
        String s = MembersTest.set(0, n);
        CsUsdcLib.Cert p = cert(values(s, versions), s + "|" + versions);
        return new Object[]{p, CertTest.signSorted(CsUsdcLib.Cert.digest(CHAIN, p), signers)};
    }

    /** The hash of the certificate's own set 0: what SET0_HASH or Registry's record holds when they agree. */
    static String own(Object[] ps) {
        CsUsdcLib.Cert p = (CsUsdcLib.Cert) ps[0];
        return set0Hash(p.payload.substring(0, p.payload.indexOf('|')));
    }

    static CsUsdcLib.GenesisData check(Object[] ps, String registryKey) {
        return check(ps, registryKey, own(ps));
    }

    static CsUsdcLib.GenesisData check(Object[] ps, String registryKey, String set0Hash) {
        CsUsdcLib.Cert p = (CsUsdcLib.Cert) ps[0];
        return CsUsdcLib.Genesis.check(CHAIN, p, p.payload, (String) ps[1], registryKey, set0Hash);
    }

    static void testSet0HashRequired() {
        String s = MembersTest.set(0, 3);
        Object[] ok = signed(3, VERSIONS, 0, 1);
        // the second wave: SET0_HASH must be the recorded set 0
        CsUsdcLib.GenesisData g = check(ok, registryKey(), set0Hash(s));
        Check.eq(set0Hash(s), hx(g.initialSetHash));
        Check.throwsPrefix("mismatch", () -> check(ok, registryKey(), set0Hash(MembersTest.set(1, 3))));
        Check.throwsPrefix("mismatch", () -> check(ok, registryKey(), "0x" + "ab".repeat(32)));
        // Genesis.check never accepts a set 0 attested only by its own payload (H6): an empty set-0
        // hash is a broken build or an unrecorded set 0; Bonds alone goes through checkBonded
        Check.throwsPrefix("state", () -> check(ok, registryKey(), ""));
        // REGISTRY_KEY is required: an empty constant is a broken build
        Check.throwsPrefix("state", () -> check(ok, "", set0Hash(s)));
        Check.throwsPrefix("state", () -> check(ok, "", ""));

        // the payload set must be the one the struct names
        String other = MembersTest.set(1, 3);
        String[] v = values(s, VERSIONS);
        CsUsdcLib.Cert p = cert(v, other + "|" + VERSIONS);
        String sigs = CertTest.signSorted(CsUsdcLib.Cert.digest(CHAIN, p), 1, 2, 3);
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.check(CHAIN, p, p.payload, sigs, registryKey(), p.f[10]));
        // the payload argument must be the certificate's
        CsUsdcLib.Cert q = (CsUsdcLib.Cert) ok[0];
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.check(CHAIN, q, other + "|" + VERSIONS, (String) ok[1],
                registryKey(), q.f[9]));
        // a set that is not a valid signer set (one member)
        String one = MembersTest.set(0, 1);
        String[] v1 = values(s, VERSIONS);
        CsUsdcLib.Cert p1 = cert(v1, one + "|" + VERSIONS);
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.check(CHAIN, p1, p1.payload, "", registryKey(), p1.f[9]));
        // another certificate type
        CsUsdcLib.Cert vo = CsUsdcLib.Cert.parse("VoteOutcome", "1|2|1|3", "", bridge());
        Check.throwsPrefix("state", () -> CsUsdcLib.Genesis.check(CHAIN, vo, "", "", registryKey(), set0Hash(s)));
    }

    /** More than half of set 0: 2 of 4 is not enough; non-members never count. */
    static void testMoreThanHalfOfSet0() {
        Check.throwsPrefix("signature", () -> check(signed(4, VERSIONS, 0, 1), registryKey()));
        Check.throwsPrefix("signature", () -> check(signed(4, VERSIONS, 0, 1, 7, 8, 9), registryKey()));
        Check.throwsPrefix("signature", () -> check(signed(4, VERSIONS), registryKey()));
        check(signed(4, VERSIONS, 0, 1, 3), registryKey());
        Check.throwsPrefix("signature", () -> check(signed(3, VERSIONS, 2), registryKey()));
        check(signed(3, VERSIONS, 0, 2), registryKey());
        // from N = 14, T = 7 is below the majority (8): the genesis needs the majority
        Check.throwsPrefix("signature", () -> check(signed(14, VERSIONS, CertTest.range(0, 7)), registryKey()));
        check(signed(14, VERSIONS, CertTest.range(0, 8)), registryKey());
        // a signature in another chain id does not count
        Object[] ps = signed(3, VERSIONS, 0, 1, 2);
        CsUsdcLib.Cert p = (CsUsdcLib.Cert) ps[0];
        Check.throwsPrefix("signature", () -> CsUsdcLib.Genesis.check(137L, p, p.payload, (String) ps[1], registryKey(), p.f[10]));
    }

    static void testVersionsHash() {
        String s = MembersTest.set(0, 3);
        CsUsdcLib.GenesisData g = check(signed(3, VERSIONS, 0, 1), registryKey());
        Check.eq(Arrays.asList("1.0.0", "1.0.1"), Arrays.asList(g.versions));
        // the versions part must hash to versionsHash
        String[] v = values(s, VERSIONS);
        CsUsdcLib.Cert p = cert(v, s + "|1.0.0,1.0.2");
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.check(CHAIN, p, p.payload,
                CertTest.signSorted(CsUsdcLib.Cert.digest(CHAIN, p), 0, 1), registryKey(), p.f[10]));
        // sorted, distinct, 1-16 versions of 1-80 characters, and a '|' between set and versions
        for (String bad : new String[]{"1.0.1,1.0.0", "1.0.0,1.0.0", "", "1.0.0,", ",1.0.0", "x".repeat(81),
            String.join(",", new java.util.TreeSet<>(Arrays.asList("a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k",
                "l", "m", "n", "o", "p", "q")))}) {
            Check.throwsPrefix("mismatch", () -> check(signed(3, bad, 0, 1), registryKey()));
        }
        String sixteen = "a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p";
        Check.eq(16, check(signed(3, sixteen, 0, 1), registryKey()).versions.length);
        Check.eq(80, check(signed(3, "y".repeat(80), 0, 1), registryKey()).versions[0].length());
        String[] vn = values(s, VERSIONS);
        CsUsdcLib.Cert noBar = cert(vn, s);
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.check(CHAIN, noBar, noBar.payload,
                CertTest.signSorted(CsUsdcLib.Cert.digest(CHAIN, noBar), 0, 1), registryKey(), noBar.f[9]));
    }

    /** N4: Registry passes its own key and its recorded set-0 hash; every contract keeps the same data. */
    static void testRegistryPassesOwnKeyAndRecordedHash() {
        String s = MembersTest.set(0, 3);
        Object[] ps = signed(3, VERSIONS, 0, 1, 2);
        CsUsdcLib.Cert p = (CsUsdcLib.Cert) ps[0];
        CsUsdcLib.GenesisData g = check(ps, registryKey(), set0Hash(s));
        Check.throwsPrefix("mismatch", () -> check(ps, Keys.wallet(3, 2), set0Hash(s)));
        Check.throwsPrefix("address", () -> check(ps, "not-base58-0OIl", set0Hash(s)));

        Check.isTrue(Arrays.equals(bridge(), g.bridge), "bridge");
        Check.isTrue(Arrays.equals(Keys.key(4, 1), g.token), "token");
        Check.isTrue(Arrays.equals(Keys.key(4, 2), g.custody), "custody");
        Check.isTrue(Arrays.equals(Keys.key(4, 3), g.exchange), "exchange");
        Check.isTrue(Arrays.equals(Keys.key(4, 4), g.attest), "attest");
        Check.isTrue(Arrays.equals(Keys.key(4, 5), g.tally), "tally");
        Check.isTrue(Arrays.equals(Keys.key(4, 6), g.gov), "gov");
        Check.eq(VAULT, g.vault);
        Check.eq(20_000_000_000L, g.cap);
        Check.eq(4_000_000_000L, g.dailyCap);
        Check.eq(50_000L, g.conservativePrice);
        Check.eq(1_765_000_800_000L, g.t0);
        Check.eq(hx(CsUsdcLib.Cert.hashStruct(p)), hx(g.hash));
        // set 0 is left on the certificate for the copy (Copy.genesis)
        Check.eq(s, p.members.text());
        CsUsdcLib.Copy c = new CsUsdcLib.Copy();
        c.genesis(p.members, 9L);
        Check.eq(3, c.n());
    }

    /** Revision 9.6: the Genesis names nine addresses (revision 9.9 adds rewards: ten); bonds and mint follow gov, the vault follows them. */
    static void testNineAddresses() {
        Check.eq(16, CsUsdcLib.Cert.decls(CsUsdcLib.Cert.C_GENESIS).length);
        CsUsdcLib.GenesisData g = check(signed(3, VERSIONS, 0, 1), registryKey());
        byte[][] keys = {g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds, g.mint, g.rewards};
        for (int i = 0; i < keys.length; i++) {
            Check.isTrue(Arrays.equals(Keys.key(4, i + 1), keys[i]), "address " + i);
        }
        Check.isTrue(!Arrays.equals(g.bonds, g.mint), "bonds and mint are distinct fields");
        Check.eq(VAULT, g.vault);
        Check.eq(20_000_000_000L, g.cap);
        Check.eq(1_765_000_800_000L, g.t0);
        // the nine-address form of revision 9.8 is not canonical any more
        String s = MembersTest.set(0, 3);
        String[] v = values(s, VERSIONS);
        String[] nine = new String[v.length - 1];
        System.arraycopy(v, 0, nine, 0, 8);
        System.arraycopy(v, 9, nine, 8, v.length - 9);
        Check.throwsPrefix("mismatch", () -> cert(nine, s + "|" + VERSIONS));
    }

    /**
     * Bonds (wave 1, no SET0_HASH, §5.14 step 6, H6): its genesis is anchored on the set-0 bonds through the hook,
     * which also gets the member-index mask of the recovered signers (spec 9.8, review N-1; plan Task 12).
     */
    static void testBondsGenesisAnchoredOnBonds() {
        String s = MembersTest.set(0, 3);
        Object[] ok = signed(3, VERSIONS, 0, 1);
        CsUsdcLib.Cert p = (CsUsdcLib.Cert) ok[0];
        java.util.List<String> locked = new java.util.ArrayList<>();
        long[] seen = {-1};
        CsUsdcLib.Genesis.Bonds lockAll = (set0, signed) -> {
            locked.add(set0.text());
            seen[0] = signed;
        };
        CsUsdcLib.GenesisData g = CsUsdcLib.Genesis.checkBonded(CHAIN, p, p.payload, (String) ok[1], registryKey(), lockAll);
        Check.eq(set0Hash(s), hx(g.initialSetHash));
        Check.eq(java.util.Arrays.asList(s), locked);           // the hook saw exactly set 0, once
        // the mask is the engine's own count of the recovered members of set 0: two of the three signed
        Check.eq(CsUsdcLib.Cert.signers(CsUsdcLib.Cert.digest(CHAIN, p), (String) ok[1], p.members, 0L), seen[0]);
        Check.eq(2, Long.bitCount(seen[0]));
        // a member without a bond: the hook refuses and the genesis fails
        CsUsdcLib.Genesis.Bonds missing = (set0, signed) -> {
            throw CsUsdcLib.Err.err("bond", "a set-0 member has no bond");
        };
        Check.throwsPrefix("bond", () -> CsUsdcLib.Genesis.checkBonded(CHAIN, p, p.payload, (String) ok[1], registryKey(), missing));
        // the hook cannot be skipped
        Check.throwsPrefix("state", () -> CsUsdcLib.Genesis.checkBonded(CHAIN, p, p.payload, (String) ok[1], registryKey(), null));
        // every other check runs before the hook: nothing is locked for a genesis that fails them
        locked.clear();
        Object[] few = signed(4, VERSIONS, 0, 1);
        CsUsdcLib.Cert pf = (CsUsdcLib.Cert) few[0];
        Check.throwsPrefix("signature", () -> CsUsdcLib.Genesis.checkBonded(CHAIN, pf, pf.payload, (String) few[1], registryKey(), lockAll));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Genesis.checkBonded(CHAIN, p, p.payload, (String) ok[1], Keys.wallet(3, 2), lockAll));
        Check.throwsPrefix("state", () -> CsUsdcLib.Genesis.checkBonded(CHAIN, p, p.payload, (String) ok[1], "", lockAll));
        Check.eq(0, locked.size());
    }
}
