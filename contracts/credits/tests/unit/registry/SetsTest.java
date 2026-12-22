/** Registry's recorded signer sets (plan Task 24; spec §5.3, §5.8, §5.11): 64 in full, 256 older as hashes, a shared pool. */
final class SetsTest {

    static final long T0 = 1_700_000_000_000L;

    /** n members with signers first.., node wallets Keys.wallet(2, nodeBase + i) and Polygon wallets 5000 + i. */
    static CsUsdcRegistry.Members members(int first, int n, int nodeBase) {
        return CsUsdcRegistry.Members.parse(payload(first, n, nodeBase));
    }

    static String payload(int first, int n, int nodeBase) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", first + i)).append(':')
                    .append(Keys.wallet(2, nodeBase + i)).append(':').append(String.format("0x%040x", 5000 + nodeBase + i));
        }
        return b.toString();
    }

    static void testNoncesHashAndFreeze() {
        CsUsdcRegistry.Sets s = new CsUsdcRegistry.Sets();
        Check.eq(0L, s.next());
        Check.eq(-1L, s.nonce());
        CsUsdcRegistry.Members m = members(1, 3, 0);
        CsUsdcRegistry.Sets.SetRec r0 = s.add(m, false, T0);
        Check.eq(0L, r0.nonce);
        Check.eq(CsUsdcRegistry.Enc.of(m.hashStruct(0, false)), CsUsdcRegistry.Enc.of(r0.hash));
        CsUsdcRegistry.Sets.SetRec r1 = s.add(m, true, T0 + 1);
        Check.eq(1L, r1.nonce);
        Check.eq(CsUsdcRegistry.Enc.of(m.hashStruct(1, true)), CsUsdcRegistry.Enc.of(r1.hash));
        Check.eq(1L, s.nonce());
        Check.eq(r0, s.get(0));
        Check.eq(null, s.get(2));
        Check.eq(null, s.get(-1));
        // the same members share their pool slots
        Check.eq(3, s.refs.length);
        Check.eq(2, s.refs[0]);
        // the stored members read back as recorded
        Check.eq(CsUsdcRegistry.Enc.of(m.hashStruct(1, true)), CsUsdcRegistry.Enc.of(s.members(r1).hashStruct(1, true)));
        Check.isTrue(s.inLast(m.nodes[1]));
        Check.isTrue(!s.inLast(Keys.key(9, 9)));
        // SignerSet cert hashStruct is the vault's
        String payload = payload(1, 3, 0);
        CsUsdcRegistry.Cert c = CsUsdcRegistry.Cert.parse("SignerSet", "1|1", payload, Keys.key(1, 0));
        Check.eq(CsUsdcRegistry.Enc.of(r1.hash), CsUsdcRegistry.Enc.of(CsUsdcRegistry.Cert.hashStruct(c)));
        Check.eq("1", CsUsdcRegistry.Cert.key(c));
    }

    /** The 65th set moves the oldest to the hashes, the 321st drops the oldest hash; refs follow the kept sets. */
    static void testSixtyFourInFullThen256Hashes() {
        CsUsdcRegistry.Sets s = new CsUsdcRegistry.Sets();
        byte[][] hashes = new byte[400][];
        for (int i = 0; i < 400; i++) {
            // set i: members whose first signer is i + 1 (two members, so the pool keeps changing)
            hashes[i] = s.add(members(1 + i, 2, i), i != 0, T0 + i).hash;
        }
        Check.eq(399L, s.nonce());
        Check.eq(CsUsdcRegistry.Sets.KEEP, s.recs.size());
        Check.eq(CsUsdcRegistry.Sets.OLD, s.older.length / 32);
        Check.eq(400L - 64 - 256, s.olderFirst);
        Check.eq(null, s.get(335));
        Check.isTrue(s.get(336) != null);
        Check.eq(CsUsdcRegistry.Enc.of(hashes[399]), CsUsdcRegistry.Enc.of(s.get(399).hash));
        // an older nonce answers its hash only; one dropped answers nothing
        Check.eq("{\"nonce\":100,\"hash\":\"" + CsUsdcRegistry.Enc.of(hashes[100]) + "\"}", s.json(100));
        Check.eq("{\"nonce\":80,\"hash\":\"" + CsUsdcRegistry.Enc.of(hashes[80]) + "\"}", s.json(80));
        Check.eq("", s.json(79));
        Check.eq("", s.json(400));
        Check.isTrue(s.json(-1).startsWith("{\"nonce\":399,\"signers\":[\"0x"), s.json(-1));
        // pool slots in use are those of the 64 kept sets only: signers 336..400, 2 members each, shared by neighbours
        int live = 0;
        for (int r : s.refs) {
            live += r > 0 ? 1 : 0;
        }
        Check.eq(65, live);
        Check.isTrue(s.refs.length <= 66, "freed slots are reused: " + s.refs.length);
    }

    static void testJsonFields() {
        CsUsdcRegistry.Sets s = new CsUsdcRegistry.Sets();
        CsUsdcRegistry.Members m = members(1, 2, 0);
        s.add(m, false, T0);
        String j = s.json(0);
        Check.isTrue(j.startsWith("{\"nonce\":0,\"signers\":[\"0x" + String.format("%040x", 1) + "\",\"0x"
                + String.format("%040x", 2) + "\"],\"nodeWallets\":[\"" + Keys.wallet(2, 0) + "\",\""), j);
        Check.isTrue(j.contains("\"foundersToAdd\":[],\"freezeFounders\":false,\"hash\":\"0x"), j);
        Check.isTrue(j.endsWith("\"recordedAt\":" + T0 + "}"), j);
        Check.eq(j, s.json(-1));
    }
}
