import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.math.BigInteger;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** The certificate engine (plan Task 6, spec §5.4): types, canonical text, hashes, signatures, done-sets. */
final class CertTest {

    static final long CHAIN = 80002L;
    static final String[] NAMES = {"SignerSet", "Genesis", "VaultView", "Mint", "Burn", "ExchangeCredit",
        "ExchangeDebits", "Slashed", "RelayerFlag", "RelayerStatus", "ConditionsDay", "VoteOutcome",
        "BootstrapConditions", "Participation", "Payees", "Payout", "Decision", "FalseClaim", "BondClear", "BandDay",
        "MintOrder"};

    static String hx(byte[] b) {
        return CsUsdcLib.Enc.of(b);
    }

    static byte[] h(String s) {
        return CryptoTest.h(s);
    }

    static byte[] kec(String ascii) {
        return CsUsdcLib.Enc.hash(CryptoTest.ascii(ascii));
    }

    static Map<String, Object> certs() {
        return TestJson.vectors("certs.json");
    }

    static Map<String, Object> msg(Map<String, Object> v) {
        return TestJson.obj(v.get("message"));
    }

    static byte[] bridge() {
        return h((String) msg(TestJson.vector(certs(), "mint")).get("bridge"));
    }

    /** The K1-K3 keys of the vectors as a copy (node wallets Keys.wallet(9, i)), sorted by signer. */
    static CsUsdcLib.Members vectorMembers() {
        TreeMap<String, String> e = new TreeMap<>();
        int i = 0;
        for (Object o : TestJson.list(certs().get("keys"))) {
            String a = (String) TestJson.obj(o).get("address");
            e.put(a, a + ":" + Keys.wallet(9, i) + ":" + MembersTest.evm(i));
            i++;
        }
        return CsUsdcLib.Members.parse(String.join(",", e.values()));
    }

    static String sigsOf(Map<String, Object> v) {
        StringBuilder sb = new StringBuilder();
        for (Object o : TestJson.list(v.get("signatures"))) {
            sb.append((String) TestJson.obj(o).get("sig"));
        }
        return sb.toString();
    }

    static CsUsdcLib.Cert parse(Map<String, Object> v) {
        return CsUsdcLib.Cert.parse((String) v.get("primaryType"), (String) v.get("fields"), (String) v.get("payload"), bridge());
    }

    /** Members counted, or -1 when the signatures are refused (`signature`). */
    static int counted(byte[] digest, String sigs, CsUsdcLib.Members m) {
        try {
            return Long.bitCount(CsUsdcLib.Cert.signers(digest, sigs, m, 0L));
        } catch (IllegalStateException e) {
            Check.isTrue(e.getMessage().startsWith("signature:"), e.getMessage());
            return -1;
        }
    }

    /** Signatures of the given test keys over digest, sorted by signer. */
    static String signSorted(byte[] digest, int... keys) {
        TreeMap<String, byte[]> by = new TreeMap<>();
        for (int k : keys) {
            by.put(Sign.address(Sign.key(k)), Sign.sign(Sign.key(k), digest));
        }
        return Sign.text(by.values().toArray(new byte[0][]));
    }

    static int[] range(int from, int n) {
        int[] r = new int[n];
        for (int i = 0; i < n; i++) {
            r[i] = from + i;
        }
        return r;
    }

    // ---- type strings and vectors -------------------------------------------------------------------

    static void testTypeStringsVerbatim() {
        Check.eq(21, CsUsdcLib.Cert.TYPES.length);
        for (int i = 0; i < NAMES.length; i++) {
            Check.isTrue(CsUsdcLib.Cert.TYPES[i].startsWith(NAMES[i] + "("), NAMES[i] + " at " + i);
        }
        Check.eq(0, CsUsdcLib.Cert.C_SIGNER_SET);
        Check.eq(1, CsUsdcLib.Cert.C_GENESIS);
        Check.eq(3, CsUsdcLib.Cert.C_MINT);
        Check.eq(8, CsUsdcLib.Cert.C_RELAYER_FLAG);
        Check.eq(12, CsUsdcLib.Cert.C_BOOTSTRAP_CONDITIONS);
        Check.eq(16, CsUsdcLib.Cert.C_DECISION);
        // revision 9.6: the four new types appended, the first 17 indexes unchanged
        Check.eq(17, CsUsdcLib.Cert.C_FALSE_CLAIM);
        Check.eq(18, CsUsdcLib.Cert.C_BOND_CLEAR);
        Check.eq(19, CsUsdcLib.Cert.C_BAND_DAY);
        Check.eq(20, CsUsdcLib.Cert.C_MINT_ORDER);
        Check.eq("BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)",
                CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_BOND_CLEAR]);
        Check.eq("BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)",
                CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_BAND_DAY]);
        Check.eq("Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,"
                + "bytes32 gov,bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,"
                + "uint256 conservativePrice,uint64 t0,bytes32 versionsHash)", CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_GENESIS]);

        // SignerSet: the vault's type string (eip712.json, vault plan)
        Map<String, Object> ss = TestJson.vector(TestJson.vectors("eip712.json"), "signerset-3");
        Check.eq(ss.get("typeString"), CsUsdcLib.Cert.TYPES[0]);
        Check.eq(ss.get("typeHash"), hx(kec(CsUsdcLib.Cert.TYPES[0])));

        // the 20 cert-domain types: one vector each in certs.json, same string, same typeHash
        boolean[] seen = new boolean[21];
        for (Object o : TestJson.list(certs().get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            int t = Arrays.asList(NAMES).indexOf((String) v.get("primaryType"));
            Check.isTrue(t >= 1, "cert-domain type " + v.get("primaryType"));
            Check.isTrue(!seen[t], "one vector per type");
            seen[t] = true;
            Check.eq(v.get("typeString"), CsUsdcLib.Cert.TYPES[t]);
            Check.eq(v.get("typeHash"), hx(kec(CsUsdcLib.Cert.TYPES[t])));
            Check.isTrue(CsUsdcLib.Cert.TYPES[t].startsWith(NAMES[t] + "(bytes32 bridge,"), "bridge first");
        }
        for (int t = 1; t < 21; t++) {
            Check.isTrue(seen[t], "vector of " + NAMES[t]);
        }
    }

    /** A contract's type subset (L3: the assembler nulls the types it does not accept): those throw `state`. */
    static void testTypeSubset() {
        Map<String, Object> v = TestJson.vector(certs(), "mint");
        String saved = CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT];
        try {
            CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT] = null;
            Check.throwsPrefix("state", () -> parse(v));
            Check.eq(CsUsdcLib.Cert.C_BURN, parse(TestJson.vector(certs(), "burn")).type);
        } finally {
            CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT] = saved;
        }
        Check.eq(CsUsdcLib.Cert.C_MINT, parse(v).type);
    }

    /** Task 6b review: a nulled type entry throws `state` in decls and hashStruct, never a NullPointerException. */
    static void testNulledTypeIsStateEverywhere() {
        Map<String, Object> v = TestJson.vector(certs(), "mint");
        CsUsdcLib.Cert p = parse(v);
        String saved = CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT];
        try {
            CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT] = null;
            Check.throwsPrefix("state", () -> CsUsdcLib.Cert.decls(CsUsdcLib.Cert.C_MINT));
            Check.throwsPrefix("state", () -> CsUsdcLib.Cert.hashStruct(p));
            Check.throwsPrefix("state", () -> CsUsdcLib.Cert.digest(CHAIN, p));
        } finally {
            CsUsdcLib.Cert.TYPES[CsUsdcLib.Cert.C_MINT] = saved;
        }
        Check.eq(v.get("structHash"), hx(CsUsdcLib.Cert.hashStruct(p)));
    }

    /** The contract-task helper TypesCheck.covers: exactly the received and emitted types, plus SignerSet and Genesis. */
    static void testTypesCheckHelper() {
        String[] all = CsUsdcLib.Cert.TYPES.clone();
        String[] rest = Arrays.copyOfRange(NAMES, 2, NAMES.length);
        TypesCheck.covers(all, rest, new String[0]);
        TypesCheck.covers(all, Arrays.copyOfRange(rest, 0, 5), Arrays.copyOfRange(rest, 5, rest.length));
        // a listed type that is nulled, or a carried type nobody listed, fails
        String[] sub = new String[all.length];
        sub[0] = all[0];
        sub[1] = all[1];
        sub[CsUsdcLib.Cert.C_MINT] = all[CsUsdcLib.Cert.C_MINT];
        sub[CsUsdcLib.Cert.C_BURN] = all[CsUsdcLib.Cert.C_BURN];
        TypesCheck.covers(sub, new String[]{"Mint"}, new String[]{"Burn"});
        expectFail(() -> TypesCheck.covers(sub, new String[]{"Mint"}, new String[0]));
        expectFail(() -> TypesCheck.covers(sub, new String[]{"Mint", "Payout"}, new String[]{"Burn"}));
        expectFail(() -> TypesCheck.covers(sub, new String[]{"Mint"}, new String[]{"Burn", "Nope"}));
        String[] noGenesis = sub.clone();
        noGenesis[1] = null;
        expectFail(() -> TypesCheck.covers(noGenesis, new String[]{"Mint"}, new String[]{"Burn"}));
        String[] wrong = sub.clone();
        wrong[CsUsdcLib.Cert.C_MINT] = all[CsUsdcLib.Cert.C_BURN];
        expectFail(() -> TypesCheck.covers(wrong, new String[]{"Mint"}, new String[]{"Burn"}));
    }

    static void expectFail(Runnable r) {
        try {
            r.run();
        } catch (AssertionError e) {
            return;
        }
        throw new AssertionError("TypesCheck.covers should have failed");
    }

    static void testVectors() {
        Map<String, Object> f = certs();
        Map<String, Object> d = TestJson.obj(f.get("domain"));
        Check.eq("CreditsUsdcBridgeCert", d.get("name"));
        Check.eq("80002", d.get("chainId"));
        Check.isTrue(!d.containsKey("verifyingContract"), "three-field domain");
        Check.eq(d.get("separator"), hx(CsUsdcLib.Cert.domain(CHAIN)));
        CsUsdcLib.Members m = vectorMembers();
        int n = 0;
        for (Object o : TestJson.list(f.get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            CsUsdcLib.Cert p = parse(v);
            Check.eq(Arrays.asList(NAMES).indexOf((String) v.get("primaryType")), p.type);
            byte[] s = CsUsdcLib.Cert.hashStruct(p);
            Check.eq(v.get("structHash"), hx(s));
            byte[] digest = CsUsdcLib.Cert.digest(CHAIN, p);
            Check.eq(hx(CsUsdcLib.Enc.digest(CsUsdcLib.Cert.domain(CHAIN), s)), hx(digest));
            Check.eq(v.get("digest"), hx(digest));
            Check.eq(v.get("key"), CsUsdcLib.Cert.key(p));
            long mask = CsUsdcLib.Cert.signers(digest, sigsOf(v), m, 0L);
            Check.eq(7L, mask);
            CsUsdcLib.Cert.need(mask, 3);
            // every accessor reads the message value
            String ts = (String) v.get("typeString");
            String[] decl = ts.substring(ts.indexOf('(') + 1, ts.length() - 1).split(",");
            Check.eq(decl.length - 1, p.f.length);
            for (int i = 0; i < p.f.length; i++) {
                String type = decl[i + 1].split(" ")[0];
                String want = (String) msg(v).get(decl[i + 1].split(" ")[1]);
                if (type.equals("bytes32")) {
                    Check.eq(want, hx(p.b32(i)));
                } else if (type.equals("address")) {
                    Check.eq(want, p.addr(i));
                } else if (type.equals("bool")) {
                    Check.eq(want, p.bool(i) ? "true" : "false");
                } else if (type.equals("uint256")) {
                    Check.eq(want, Long.toString(p.units(i)));
                } else if (type.equals("uint8")) {
                    Check.eq(want, Integer.toString(p.u8(i)));
                } else {
                    Check.eq(want, Long.toString(p.u64(i)));
                }
            }
            n++;
        }
        Check.eq(20, n);
    }

    // ---- thresholds and signatures ------------------------------------------------------------------

    static void testThresholdsN2to64() {
        for (int n = 2; n <= 64; n++) {
            int t = Math.max(2, Math.min(n / 2 + 1, 7));
            int two = (int) Math.ceil(2.0 * n / 3);
            Check.eq(t, CsUsdcLib.Cert.threshold(n));
            Check.eq(n / 2 + 1, CsUsdcLib.Cert.majority(n));
            Check.eq(two, CsUsdcLib.Cert.twoThirds(n));
            Check.eq(Math.max(t, two), CsUsdcLib.Cert.unpause(n));
        }
        Check.eq(7, CsUsdcLib.Cert.threshold(14));
        Check.eq(8, CsUsdcLib.Cert.majority(14));
        Check.eq(10, CsUsdcLib.Cert.twoThirds(14));
        Check.eq(7, CsUsdcLib.Cert.threshold(64));
        Check.eq(33, CsUsdcLib.Cert.majority(64));
        Check.eq(43, CsUsdcLib.Cert.twoThirds(64));
        Check.eq(2, CsUsdcLib.Cert.threshold(2));
        Check.eq(2, CsUsdcLib.Cert.threshold(3));
        // need counts bits of the mask
        CsUsdcLib.Cert.need(0b1011L, 3);
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.need(0b1011L, 4));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.need(0L, 1));
        CsUsdcLib.Cert.need(-1L, 64);
    }

    static void testNonMembersIgnoredDuplicatesRefused() {
        CsUsdcLib.Members m = CsUsdcLib.Members.parse(MembersTest.set(0, 3));
        byte[] digest = kec("a certificate");
        TreeMap<String, byte[]> by = new TreeMap<>();
        for (int k = 0; k < 4; k++) {           // key 3 is not a member
            by.put(Sign.address(Sign.key(k)), Sign.sign(Sign.key(k), digest));
        }
        List<String> addrs = new ArrayList<>(by.keySet());
        List<byte[]> sigs = new ArrayList<>(by.values());
        String all = Sign.text(sigs.toArray(new byte[0][]));
        Check.eq(7L, CsUsdcLib.Cert.signers(digest, all, m, 0L));

        String nonMember = Sign.address(Sign.key(3));
        int at = addrs.indexOf(nonMember);
        Check.isTrue(at >= 0);
        // each member's signature sets its member index
        for (int i = 0; i < 4; i++) {
            long mask = CsUsdcLib.Cert.signers(digest, Sign.text(sigs.get(i)), m, 0L);
            int idx = m.indexOfSigner(addrs.get(i));
            Check.eq(idx < 0 ? 0L : 1L << idx, mask);
        }
        // high-s, v 0 and v 1 recover nothing: ignored, wherever they stand
        for (int i = 0; i < 4; i++) {
            byte[][] variants = new byte[3][];
            variants[0] = Sign.highS(sigs.get(i));
            variants[1] = sigs.get(i).clone();
            variants[1][64] = (byte) (variants[1][64] - 27);
            variants[2] = sigs.get(i).clone();
            variants[2][64] = (byte) (1 - (variants[2][64] - 27));
            for (byte[] bad : variants) {
                List<byte[]> l = new ArrayList<>(sigs);
                l.set(i, bad);
                long want = 7L & ~(m.indexOfSigner(addrs.get(i)) < 0 ? 0L : 1L << m.indexOfSigner(addrs.get(i)));
                Check.eq(want, CsUsdcLib.Cert.signers(digest, Sign.text(l.toArray(new byte[0][])), m, 0L));
                l.add(0, bad);              // also before the first
                Check.eq(want, CsUsdcLib.Cert.signers(digest, Sign.text(l.toArray(new byte[0][])), m, 0L));
            }
        }
        // duplicates and disorder are refused, also of non-members
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, Sign.text(sigs.get(0), sigs.get(0)), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, Sign.text(sigs.get(1), sigs.get(0)), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest,
                Sign.text(sigs.get(0), sigs.get(1), sigs.get(3), sigs.get(2)), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest,
                Sign.text(sigs.get(at), sigs.get(at)), m, 0L));
        // an excluded member index never counts, a recovered excluded member still takes part in the order
        String excluded = addrs.get(at == 0 ? 1 : 0);
        long ex = 1L << m.indexOfSigner(excluded);
        Check.eq(7L & ~ex, CsUsdcLib.Cert.signers(digest, all, m, ex));
        Check.eq(0L, CsUsdcLib.Cert.signers(digest, all, m, -1L));
        // malformed text
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, all + "00", m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, all.substring(2), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, "0X" + all.substring(2), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest, all.toUpperCase().replace("0X", "0x"), m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.signers(digest,
                all.substring(0, 132) + all.substring(134, 264) + "0x", m, 0L));
        Check.eq(0L, CsUsdcLib.Cert.signers(digest, "", m, 0L));
        Check.throwsPrefix("signature", () -> CsUsdcLib.Cert.need(CsUsdcLib.Cert.signers(digest, "", m, 0L), 2));
    }

    static void testReplayOtherBridgeChainType() {
        CsUsdcLib.Members m = vectorMembers();
        Map<String, Object> v = TestJson.vector(certs(), "conditionsday");
        String sigs = sigsOf(v);
        CsUsdcLib.Cert p = parse(v);
        Check.eq(3, counted(CsUsdcLib.Cert.digest(CHAIN, p), sigs, m));
        // another bridge
        byte[] other = bridge().clone();
        other[31] ^= 1;
        CsUsdcLib.Cert pb = CsUsdcLib.Cert.parse("ConditionsDay", (String) v.get("fields"), (String) v.get("payload"), other);
        Check.isTrue(counted(CsUsdcLib.Cert.digest(CHAIN, pb), sigs, m) <= 0, "other bridge");
        // another chain id
        Check.isTrue(counted(CsUsdcLib.Cert.digest(137L, p), sigs, m) <= 0, "other chain");
        // another type with the same fields (BootstrapConditions has the same layout)
        CsUsdcLib.Cert pt = CsUsdcLib.Cert.parse("BootstrapConditions", (String) v.get("fields"), (String) v.get("payload"), bridge());
        Check.isTrue(counted(CsUsdcLib.Cert.digest(CHAIN, pt), sigs, m) <= 0, "other type");
        // the vault's domain is not the certificate's
        byte[] vault = CsUsdcLib.Enc.domainVault(CHAIN, "0x000000000000000000000000000000000005a017");
        Check.isTrue(counted(CsUsdcLib.Enc.digest(vault, CsUsdcLib.Cert.hashStruct(p)), sigs, m) <= 0, "vault domain");
        Check.isTrue(!Arrays.equals(CsUsdcLib.Cert.domain(CHAIN), CsUsdcLib.Enc.domainBind(CHAIN)), "not the Bind domain");
        // SignerSet is the vault's message: no certificate-domain digest
        CsUsdcLib.Cert set = CsUsdcLib.Cert.parse("SignerSet", "1|1", MembersTest.set(0, 3), bridge());
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.digest(CHAIN, set));
        // unknown types
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.parse("Claim", "1", "", bridge()));
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.parse("conditionsDay", (String) v.get("fields"), (String) v.get("payload"), bridge()));
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.parse("ConditionsDay(", (String) v.get("fields"), (String) v.get("payload"), bridge()));
        Check.throwsPrefix("state", () -> CsUsdcLib.Cert.parse(null, "", "", bridge()));
    }

    // ---- canonical text -----------------------------------------------------------------------------

    static void testFieldsCanonicalOnly() {
        Map<String, Object> v = TestJson.vector(certs(), "mint");
        String fields = (String) v.get("fields");         // depositId|to|amount|maxCsPrice|evmTxHash
        String[] f = fields.split("\\|", -1);
        Check.eq(5, f.length);
        CsUsdcLib.Cert.parse("Mint", fields, "", bridge());
        String rest = "|" + f[1] + "|" + f[2] + "|" + f[3] + "|" + f[4];
        String[] bad = {
            "007" + rest, "+1" + rest, "-1" + rest, " 7" + rest, "7 " + rest, "" + rest, "0x7" + rest, "7.0" + rest,
            "18446744073709551616" + rest, "9223372036854775808" + rest, "99999999999999999999999" + rest,
            f[0] + "|" + "0X" + f[1].substring(2) + "|" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1].toUpperCase().replace("0X", "0x") + "|" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1].substring(0, 65) + "|" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1] + "0|" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1] + "|" + f[2] + "|" + f[3] + "|" + f[4] + "|",
            f[0] + "|" + f[1] + "|" + f[2] + "|" + f[3] + "|" + f[4] + "|0",
            f[0] + "|" + f[1] + "|" + f[2] + "|" + f[3],
            f[0] + "||" + f[1] + "|" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1] + "|0" + f[2] + "|" + f[3] + "|" + f[4],
            f[0] + "|" + f[1] + "|" + f[2] + "| " + f[3] + "|" + f[4],
            f[0] + "|" + f[1] + "|" + f[2] + "|" + f[3] + "|" + f[4] + " ",
            "",
        };
        for (String b : bad) {
            Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("Mint", b, "", bridge()));
        }
        // 2^63 - 1 is the largest uint64; 2^63 units is above every amount
        CsUsdcLib.Cert.parse("Mint", "9223372036854775807" + rest, "", bridge());
        Check.throwsPrefix("amount", () -> CsUsdcLib.Cert.parse("Mint",
                f[0] + "|" + f[1] + "|9223372036854775808|" + f[3] + "|" + f[4], "", bridge()));
        Check.throwsPrefix("amount", () -> CsUsdcLib.Cert.parse("Mint",
                f[0] + "|" + f[1] + "|18446744073709551616000|" + f[3] + "|" + f[4], "", bridge()));
        CsUsdcLib.Cert max = CsUsdcLib.Cert.parse("Mint", f[0] + "|" + f[1] + "|9223372036854775807|" + f[3] + "|" + f[4], "", bridge());
        Check.eq(Long.MAX_VALUE, max.units(2));
        CsUsdcLib.Cert.parse("Mint", "0|" + f[1] + "|0|0|" + f[4], "", bridge());
        // a type without a payload takes none
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("Mint", fields, "x", bridge()));

        // uint8, uint32, bool and address in RelayerFlag and Payout
        String node = hx(Keys.key(7, 1));
        CsUsdcLib.Cert.parse("RelayerFlag", "1|3|" + node + "|255|1|0", "", bridge());
        for (String b : new String[]{"1|3|" + node + "|256|1|0", "1|3|" + node + "|8|2|0", "1|3|" + node + "|8|true|0",
            "1|3|" + node + "|08|1|0", "1|3|" + node + "|8||0"}) {
            Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("RelayerFlag", b, "", bridge()));
        }
        String ph = hx(kec(""));
        CsUsdcLib.Cert.parse("Payout", "1|4294967295|" + ph, "", bridge());
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("Payout", "1|4294967296|" + ph, "", bridge()));
        String burn = "4|1|" + node + "|0x" + "ab".repeat(20) + "|5000000|" + hx(new byte[32]) + "|0x" + "00".repeat(20);
        CsUsdcLib.Cert.parse("Burn", burn, "", bridge());
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("Burn", burn.replace("0x" + "ab".repeat(20), "0x" + "AB".repeat(20)), "", bridge()));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("Burn", burn.replace("0x" + "ab".repeat(20), "0x" + "ab".repeat(19)), "", bridge()));

        // payload hash
        Map<String, Object> c = TestJson.vector(certs(), "conditionsday");
        String cf = (String) c.get("fields");
        String cp = (String) c.get("payload");
        CsUsdcLib.Cert.parse("ConditionsDay", cf, cp, bridge());
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("ConditionsDay", cf, cp + ",9", bridge()));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("ConditionsDay", cf, "", bridge()));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("ConditionsDay", cf, null, bridge()));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("ConditionsDay", null, cp, bridge()));
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("ConditionsDay", cf, cp.replace(',', 'é'), bridge()));
        // SignerSet: nonce|freezeFounders
        String set = MembersTest.set(0, 3);
        CsUsdcLib.Cert s = CsUsdcLib.Cert.parse("SignerSet", "1|1", set, bridge());
        Check.eq(3, s.members.signers.length);
        Check.eq(hx(s.members.hashStruct(1, true)), hx(CsUsdcLib.Cert.hashStruct(s)));
        for (String b : new String[]{"01|1", "1|", "1", "1|1|", "1|2", "9223372036854775808|1"}) {
            Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("SignerSet", b, set, bridge()));
        }
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("SignerSet", "1|1", MembersTest.set(0, 1), bridge()));
    }

    /**
     * Task 9 (revision 9.6): the matrix's noncanonical rewrites (harness matrix/checks.py noncanonical: a trailing
     * '|', a leading space, 0X, a leading 0 or '+' on each integer, upper-case hex, a missing last field) of the
     * four appended types' vectors are each refused `mismatch`; the vector itself parses.
     */
    /** A FalseClaim's withdrawalId is a full uint64 (the vault takes any); no other uint64 field goes above 2^63-1. */
    static void testFalseClaimWithdrawalIdIsUnsigned64() {
        Map<String, Object> v = TestJson.vector(certs(), "falseclaim");
        String[] f = ((String) v.get("fields")).split("\\|", -1);     // falseId|signer|withdrawalId|claimHash|prover|provedAt
        String[] ids = {"0", "9223372036854775807", "9223372036854775808", "18446744073709551615"};
        long[] bits = {0L, Long.MAX_VALUE, Long.MIN_VALUE, -1L};
        for (int k = 0; k < ids.length; k++) {
            String[] g = f.clone();
            g[2] = ids[k];
            CsUsdcLib.Cert c = CsUsdcLib.Cert.parse("FalseClaim", String.join("|", g), "", bridge());
            Check.eq(bits[k], c.u64(2));
            Check.eq(Long.toUnsignedString(bits[k]), ids[k]);
            CsUsdcLib.Cert.hashStruct(c);
        }
        for (String bad : new String[]{"18446744073709551616", "99999999999999999999", "184467440737095516150", "-1", "+1",
            "00", "01", "", "1e3", "0x1", " 1"}) {
            String[] g = f.clone();
            g[2] = bad;
            Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("FalseClaim", String.join("|", g), "", bridge()));
        }
        String[] g0 = f.clone();                                   // the other uint64 fields stay at 2^63-1
        g0[0] = "9223372036854775808";
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("FalseClaim", String.join("|", g0), "", bridge()));
        String[] h = f.clone();
        h[5] = "18446744073709551615";
        Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse("FalseClaim", String.join("|", h), "", bridge()));
    }

    static void testNoncanonicalNewTypes() {
        for (String name : new String[]{"falseclaim", "bondclear", "bandday", "mintorder"}) {
            Map<String, Object> v = TestJson.vector(certs(), name);
            String type = (String) v.get("primaryType");
            String fields = (String) v.get("fields");
            CsUsdcLib.Cert.parse(type, fields, "", bridge());
            String[] fs = fields.split("\\|", -1);
            List<String> variants = new ArrayList<>(Arrays.asList(fields + "|", " " + fields,
                    fields.replaceFirst("0x", "0X"), String.join("|", Arrays.copyOf(fs, fs.length - 1))));
            for (int i = 0; i < fs.length; i++) {
                String[] g = fs.clone();
                if (fs[i].matches("[0-9]+")) {
                    g[i] = "0" + fs[i];
                    variants.add(String.join("|", g));
                    g[i] = "+" + fs[i];
                    variants.add(String.join("|", g));
                } else if (fs[i].startsWith("0x") && fs[i].substring(2).matches(".*[a-f].*")) {
                    g[i] = "0x" + fs[i].substring(2).toUpperCase();
                    variants.add(String.join("|", g));
                }
            }
            for (String b : variants) {
                if (!b.equals(fields)) {
                    Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse(type, b, "", bridge()));
                }
            }
            // none of the four carries a payload
            Check.throwsPrefix("mismatch", () -> CsUsdcLib.Cert.parse(type, fields, "x", bridge()));
        }
    }

    static void testPayloadAndSignatureCaps() {
        String p4096 = "1".repeat(4096);
        CsUsdcLib.Cert.parse("ConditionsDay", "5|" + hx(kec(p4096)), p4096, bridge());
        String p4097 = p4096 + "1";
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.parse("ConditionsDay", "5|" + hx(kec(p4097)), p4097, bridge()));
        // the limit comes before the field checks
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.parse("ConditionsDay", "05|x", p4097, bridge()));
        // SignerSet carries up to 64 members (at most 64 × 131 − 1 B)
        String set64 = MembersTest.set(0, 64);
        Check.isTrue(set64.length() > 4096 && set64.length() <= CsUsdcLib.Cert.MAX_SET_PAYLOAD, "64 members " + set64.length());
        Check.eq(64 * 131 - 1, CsUsdcLib.Cert.MAX_SET_PAYLOAD);
        CsUsdcLib.Cert.parse("SignerSet", "2|1", set64, bridge());
        String tooLong = "x".repeat(CsUsdcLib.Cert.MAX_SET_PAYLOAD + 1);
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.parse("SignerSet", "2|1", tooLong, bridge()));

        // 64 signatures of 64 members: all recovered and counted; 65 throw limit before any recovery
        CsUsdcLib.Members m = CsUsdcLib.Members.parse(set64);
        byte[] digest = kec("sixty-four");
        String sigs64 = signSorted(digest, range(0, 64));
        long mask = CsUsdcLib.Cert.signers(digest, sigs64, m, 0L);
        Check.eq(-1L, mask);
        CsUsdcLib.Cert.need(mask, CsUsdcLib.Cert.twoThirds(64));
        String sigs65 = signSorted(digest, range(0, 65));
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.signers(digest, sigs65, m, 0L));
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.signers(digest, sigs64 + "0x" + "00".repeat(65), m, 0L));
        Check.throwsPrefix("limit", () -> CsUsdcLib.Cert.signers(digest, sigs64 + "0", m, 0L));
    }

    // ---- done-sets and keys ------------------------------------------------------------------------

    static void testDoneWindow() throws Exception {
        CsUsdcLib.Done d = new CsUsdcLib.Done();
        Check.eq(0L, d.below);
        Check.isTrue(!d.has(0));
        d.add(0);
        Check.isTrue(d.has(0));
        Check.eq(1L, d.below);
        d.add(2);
        Check.isTrue(d.has(2) && !d.has(1) && !d.has(3));
        Check.eq(1L, d.below);
        d.add(1);
        Check.eq(3L, d.below);
        d.add(1);                                       // below the watermark: nothing changes
        Check.eq(3L, d.below);
        d.add(3 + 255);
        Check.isTrue(d.has(258) && !d.has(257));
        Check.throwsPrefix("limit", () -> d.add(3 + 256));
        Check.throwsPrefix("limit", () -> d.add(Long.MAX_VALUE));
        for (long i = 3; i < 258; i++) {
            d.add(i);
        }
        Check.eq(259L, d.below);
        for (long i = 0; i < 259; i++) {
            Check.isTrue(d.has(i));
        }
        Check.isTrue(!d.has(259));
        // the window slides across words
        for (long i = 259 + 255; i >= 259 + 60; i--) {
            d.add(i);
        }
        Check.eq(259L, d.below);
        Check.isTrue(d.has(259 + 60) && d.has(259 + 255) && !d.has(259 + 59));
        for (long i = 259; i < 259 + 60; i++) {
            d.add(i);
        }
        Check.eq(259L + 256, d.below);
        d.add(259 + 256 + 255);
        Check.isTrue(d.has(259 + 256 + 255));
        // state: serializable, the same after a round trip
        ByteArrayOutputStream bo = new ByteArrayOutputStream();
        try (ObjectOutputStream oo = new ObjectOutputStream(bo)) {
            oo.writeObject(d);
        }
        CsUsdcLib.Done back;
        try (ObjectInputStream oi = new ObjectInputStream(new ByteArrayInputStream(bo.toByteArray()))) {
            back = (CsUsdcLib.Done) oi.readObject();
        }
        Check.eq(d.below, back.below);
        Check.isTrue(back.has(259 + 256 + 255) && !back.has(259 + 256 + 254));
    }

    static void testSeqsSupersede() throws Exception {
        CsUsdcLib.Seqs s = new CsUsdcLib.Seqs(2);
        Check.isTrue(s.newer("a", 0));
        s.set("a", 1);
        Check.isTrue(!s.newer("a", 1));
        Check.isTrue(!s.newer("a", 0));
        Check.isTrue(s.newer("a", 2));
        Check.isTrue(s.newer("b", 1));
        s.set("b", 5);
        s.set("a", 3);                                  // an existing subject never needs room
        Check.isTrue(!s.newer("a", 3) && s.newer("a", 4));
        Check.throwsPrefix("limit", () -> s.set("c", 1));
        Check.isTrue(s.newer("c", 1));
        ByteArrayOutputStream bo = new ByteArrayOutputStream();
        try (ObjectOutputStream oo = new ObjectOutputStream(bo)) {
            oo.writeObject(s);
        }
        try (ObjectInputStream oi = new ObjectInputStream(new ByteArrayInputStream(bo.toByteArray()))) {
            CsUsdcLib.Seqs back = (CsUsdcLib.Seqs) oi.readObject();
            Check.isTrue(!back.newer("b", 5) && back.newer("b", 6));
            Check.throwsPrefix("limit", () -> back.set("c", 1));
        }
    }

    static void testKeys() {
        byte[] b = bridge();
        String node = hx(Keys.key(7, 1));
        String w = Keys.wallet(7, 1);
        String ph = hx(kec(""));
        String z = hx(new byte[32]);
        String a = "0x" + "ab".repeat(20);
        Check.eq("5", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("SignerSet", "5|1", MembersTest.set(0, 2), b)));
        Check.eq("0", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Genesis",
                z + "|" + z + "|" + z + "|" + z + "|" + z + "|" + z + "|" + z + "|" + z + "|" + z + "|" + a + "|" + z + "|1|1|1|1|" + z, "", b)));
        Check.eq("1700", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("VaultView", "1700|1|2|3|4|5|0|9223372036854775807", "", b)));
        Check.eq("7", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Mint", "7|" + node + "|1|1|" + z, "", b)));
        Check.eq("4", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Burn", "4|0|" + node + "|" + a + "|1|" + z + "|" + a, "", b)));
        Check.eq("6", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("ExchangeCredit", "6|2|" + node + "|1|0", "", b)));
        Check.eq("10", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("ExchangeDebits", "10|12|" + ph, "", b)));
        Check.eq("2", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Slashed", "2|" + node + "|" + a + "|9|" + node + "|0", "", b)));
        Check.eq("1:" + w + ":8:3", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("RelayerFlag", "1|3|" + node + "|8|1|1700", "", b)));
        Check.eq(w + ":9", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("RelayerStatus", "9|4|" + node + "|1|" + z + "|0|0", "", b)));
        Check.eq("20000", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("ConditionsDay", "20000|" + ph, "", b)));
        Check.eq("3:1700", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("VoteOutcome", "3|1700|1|1701", "", b)));
        Check.eq("20001", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("BootstrapConditions", "20001|" + ph, "", b)));
        Check.eq("12:1", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Participation", "12|1|" + ph, "", b)));
        Check.eq("12:" + w, CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Payees", "12|" + node + "|" + ph, "", b)));
        Check.eq("12:0", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Payout", "12|0|" + ph, "", b)));
        Check.eq("77", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("Decision", "77|9|1|" + z + "|" + z + "|1700", "k|v", b)));
        // revision 9.6 (Decision 7): falseId; nodeWallet:exitNonce; day; depositId
        Check.eq("5", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("FalseClaim", "5|" + a + "|4|" + z + "|" + node + "|1700", "", b)));
        Check.eq(w + ":3", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("BondClear", node + "|3|1700", "", b)));
        Check.eq("20454", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("BandDay", "20454|50000|40000|100000", "", b)));
        Check.eq("8", CsUsdcLib.Cert.key(CsUsdcLib.Cert.parse("MintOrder", "8|" + node + "|1|2|3|0", "", b)));
        // the vectors' keys (checked in testVectors too)
        for (Object o : TestJson.list(certs().get("vectors"))) {
            Map<String, Object> v = TestJson.obj(o);
            Check.eq(v.get("key"), CsUsdcLib.Cert.key(parse(v)));
        }
        Check.isTrue(new BigInteger(1, b).signum() != 0);
    }
}
