import java.math.BigInteger;
import java.util.Map;

/**
 * The channel accumulator (plan Decision 18, spec §7.11): acc = Σ keccak256(channelId ‖ keccak256(key
 * text) ‖ recordHash) mod 2^256 plus a count, against the Python reference certs.acc (the "channels"
 * vectors of testvectors/certs.json, made by tools/vectors/gen_certs.py), and getChannels' formats.
 */
final class ChanTest {

    static byte[] h(String hex) {
        return CryptoTest.h(hex);
    }

    static byte[] rec(int i) {
        return CsUsdcLib.Keccak.hash(new byte[] {(byte) i});
    }

    static CsUsdcLib.Chan end(String name, int... recs) {
        CsUsdcLib.Chan c = new CsUsdcLib.Chan(name);
        for (int i : recs) {
            c.add(Integer.toString(i), rec(i));
        }
        return c;
    }

    static String acc(CsUsdcLib.Chan c) {
        return c.words()[1];
    }

    static void testAccMatchesPython() {
        int n = 0;
        boolean wrapped = false;
        for (Object o : TestJson.list(TestJson.vectors("certs.json").get("channels"))) {
            Map<String, Object> v = TestJson.obj(o);
            CsUsdcLib.Chan c = new CsUsdcLib.Chan((String) v.get("channel"));
            BigInteger sum = BigInteger.ZERO;
            for (Object r : TestJson.list(v.get("records"))) {
                Map<String, Object> rr = TestJson.obj(r);
                c.add((String) rr.get("key"), h((String) rr.get("recordHash")));
            }
            Check.eq(v.get("count"), Long.toString(c.count));
            Check.eq(v.get("acc"), acc(c));
            Check.eq(v.get("count"), c.words()[0]);
            if (Boolean.TRUE.equals(v.get("wraps"))) {
                wrapped = true;
            }
            n++;
        }
        Check.isTrue(n >= 5, "the channel vectors are there");
        Check.isTrue(wrapped, "one vector sums past 2^256");
        // an empty end: count 0, acc 0
        Check.eq("0", new CsUsdcLib.Chan("sets").words()[0]);
        Check.eq("0x" + "00".repeat(32), acc(new CsUsdcLib.Chan("sets")));
        Check.eq(32, new CsUsdcLib.Chan("sets").acc.length);
    }

    static void testOrderIndependent() {
        CsUsdcLib.Chan a = end("burns", 3, 1, 2);
        CsUsdcLib.Chan b = end("burns", 1, 2, 3);
        Check.eq(3L, a.count);
        Check.eq(b.count, a.count);
        Check.eq(acc(b), acc(a));
    }

    static void testResendRepairsGap() {
        CsUsdcLib.Chan source = end("credits", 1, 2, 3, 4);
        CsUsdcLib.Chan target = end("credits", 1, 3, 4);         // record 2 withheld
        Check.eq(3L, target.count);
        Check.isTrue(!acc(source).equals(acc(target)), "a missing record shows");
        target.add("2", rec(2));                                  // its re-send, after the later ones
        Check.eq(source.count, target.count);
        Check.eq(acc(source), acc(target));
        // an altered record (same key, other hash) at equal counters shows too
        CsUsdcLib.Chan forged = end("credits", 1, 2, 3);
        forged.add("4", rec(5));
        Check.eq(source.count, forged.count);
        Check.isTrue(!acc(source).equals(acc(forged)), "an altered record shows");
    }

    static void testChannelIdSeparates() {
        Check.isTrue(!acc(end("flags.token", 7)).equals(acc(end("flags.custody", 7))), "the channel id separates");
        // the key text is hashed in: the same recordHash under another key differs
        CsUsdcLib.Chan a = new CsUsdcLib.Chan("burns");
        a.add("7", rec(7));
        CsUsdcLib.Chan b = new CsUsdcLib.Chan("burns");
        b.add("8", rec(7));
        Check.isTrue(!acc(a).equals(acc(b)), "the key separates");
    }

    static void testGetterFormats() {
        CsUsdcLib.Chan s = end("burns", 1, 2);
        CsUsdcLib.Chan t = new CsUsdcLib.Chan("sets");
        String[] names = {"burns", "sets"};
        int[] roles = {CsUsdcLib.Chan.SOURCE, CsUsdcLib.Chan.TARGET};
        CsUsdcLib.Chan[] ends = {s, t};
        String json = CsUsdcLib.Chan.json(names, roles, ends);
        Check.eq("[{\"channel\":\"burns\",\"role\":\"source\",\"counter\":2,\"acc\":\"" + acc(s) + "\"},"
                + "{\"channel\":\"sets\",\"role\":\"target\",\"counter\":0,\"acc\":\"0x" + "00".repeat(32) + "\"}]", json);
        Check.isTrue(acc(s).matches("0x[0-9a-f]{64}"), "acc is 0x + 64 lowercase hex");
        // the test JSON reader reads it back
        Map<String, Object> e = TestJson.obj(TestJson.list(TestJson.parse(json)).get(0));
        Check.eq("burns", e.get("channel"));
        Check.eq("2", e.get("counter"));
        String text = CsUsdcLib.Chan.text(names, roles, ends);
        Check.eq("burns|source|2|" + acc(s) + "\nsets|target|0|0x" + "00".repeat(32), text);
        Check.eq("[]", CsUsdcLib.Chan.json(new String[0], new int[0], new CsUsdcLib.Chan[0]));
        Check.eq("", CsUsdcLib.Chan.text(new String[0], new int[0], new CsUsdcLib.Chan[0]));
        // big-endian: a single term is the keccak itself
        CsUsdcLib.Chan one = new CsUsdcLib.Chan("burns");
        one.add("1", rec(1));
        byte[] id = CsUsdcLib.Keccak.hash("burns".getBytes(java.nio.charset.StandardCharsets.UTF_8));
        byte[] key = CsUsdcLib.Keccak.hash("1".getBytes(java.nio.charset.StandardCharsets.UTF_8));
        Check.eq(CsUsdcLib.Enc.of(CsUsdcLib.Keccak.hash(id, key, rec(1))), acc(one));
    }

    static void testRecordHashIs32Bytes() {
        CsUsdcLib.Chan c = new CsUsdcLib.Chan("burns");
        Check.throwsPrefix("state", () -> c.add("1", new byte[31]));
        Check.throwsPrefix("state", () -> c.add("1", new byte[33]));
        Check.eq(0L, c.count);
        Check.eq("0x" + "00".repeat(32), acc(c));
    }
}
