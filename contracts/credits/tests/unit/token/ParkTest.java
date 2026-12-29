import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Random;

/**
 * Parking of small balances (spec §5.5.2 "Parking", revision 9.19): what is parked, the root, the lists, `unpark`, and
 * the ledger sum. The methods of the Outer (the caller rules of `unpark`, where parking runs) are in the harness.
 */
final class ParkTest {

    static final byte[] EX = CsUsdcToken.Ledger.EXCHANGE;
    static final long ONE = 1_000_000L;
    static final long CENT = 10_000L;
    static final int PARK = CsUsdcToken.Ledger.PARK;
    static final int BAL = CsUsdcToken.Ledger.BAL;

    // ---- helpers ---------------------------------------------------------------------------------

    static byte[] hex(String s) {
        byte[] b = new byte[(s.length() - 2) / 2];
        for (int i = 0; i < b.length; i++) {
            b[i] = (byte) Integer.parseInt(s.substring(2 + 2 * i, 4 + 2 * i), 16);
        }
        return b;
    }

    static String hx(byte[] b) {
        return CsUsdcToken.Enc.of(b);
    }

    /** A ledger whose rows are n wallets of `units` each (tag 7), sorted, with the supply to match. */
    static CsUsdcToken.Ledger rows(int n, long units) {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        byte[] bal = new byte[n * BAL];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Keys.key(7, i), 0, bal, i * BAL, 32);
            CsUsdcToken.Recs.putLong(bal, i * BAL + 32, units);
        }
        l.bal = bal;
        l.supply = n * units;
        return l;
    }

    static int buckets(CsUsdcToken.Ledger l) {
        return l.parkRoots.length / 32;
    }

    static byte[] root(CsUsdcToken.Ledger l, int b) {
        return Arrays.copyOfRange(l.parkRoots, b * 32, b * 32 + 32);
    }

    /** The full tree of 256 leaves, level by level (written apart from Merkle). */
    static byte[][][] tree(byte[][] leaves) {
        byte[][][] t = new byte[9][][];
        t[0] = leaves.clone();
        for (int d = 1; d <= 8; d++) {
            t[d] = new byte[t[d - 1].length / 2][];
            for (int i = 0; i < t[d].length; i++) {
                t[d][i] = CsUsdcToken.Enc.hash(t[d - 1][2 * i], t[d - 1][2 * i + 1]);
            }
        }
        return t;
    }

    static byte[] path(byte[][] leaves, int index) {
        byte[][][] t = tree(leaves);
        byte[] p = new byte[256];
        for (int d = 0; d < 8; d++) {
            System.arraycopy(t[d][(index >> d) ^ 1], 0, p, d * 32, 32);
        }
        return p;
    }

    static byte[] leaf(byte[] k, long units) {
        byte[] r = Arrays.copyOf(k, BAL);
        CsUsdcToken.Recs.putLong(r, 32, units);
        return CsUsdcToken.Enc.hash(r);
    }

    /** The leaves of kept bucket b, from the rows Token shows; a taken row is a zero leaf. */
    static byte[][] leaves(CsUsdcToken.Ledger l, int b) {
        String[] t = l.parkedText(b).split("\n");
        Check.eq(PARK + 1, t.length);
        byte[][] x = new byte[PARK][];
        for (int i = 0; i < PARK; i++) {
            if (t[i + 1].equals("-")) {
                x[i] = new byte[32];
            } else {
                String[] f = t[i + 1].split("\\|");
                x[i] = leaf(CsUsdcToken.Enc.key(f[0]), Long.parseLong(f[1].replace(".", "")));
            }
        }
        return x;
    }

    static long sum(CsUsdcToken.Ledger l) {
        long s = l.dust + l.fund + l.parked;
        for (int i = 0; i < l.bal.length / BAL; i++) {
            s += CsUsdcToken.Recs.getLong(l.bal, i * BAL + 32);
        }
        return s;
    }

    /** Everything a refused unpark must leave alone. */
    static String image(CsUsdcToken.Ledger l) {
        return Arrays.hashCode(l.bal) + "|" + Arrays.hashCode(l.parkRoots) + "|" + Arrays.hashCode(l.parkRows) + "|"
                + l.parked + "|" + l.supply + "|" + l.dust;
    }

    // ---- the vector (testvectors/parking.json) ---------------------------------------------------

    static void testVector() {
        Map<String, Object> v = TestJson.vectors("parking.json");
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        List<Object> ledger = TestJson.list(v.get("ledger"));
        l.bal = new byte[ledger.size() * BAL];
        for (int i = 0; i < ledger.size(); i++) {
            Map<String, Object> r = TestJson.obj(ledger.get(i));
            System.arraycopy(hex((String) r.get("key")), 0, l.bal, i * BAL, 32);
            long u = Long.parseLong((String) r.get("units"));
            CsUsdcToken.Recs.putLong(l.bal, i * BAL + 32, u);
            l.supply += u;
        }
        for (Object o : TestJson.list(v.get("allowanceOwners"))) {
            l.approve(hex((String) o), Keys.key(9, 0), java.math.BigInteger.ONE);
        }
        long supply = l.supply;
        l.parkNow();
        List<Object> rows = TestJson.list(v.get("rows"));
        String[] shown = l.parkedText(0).split("\n");
        Check.eq((String) v.get("root"), shown[0]);
        Check.eq(PARK + 1, shown.length);
        for (int i = 0; i < PARK; i++) {
            Map<String, Object> r = TestJson.obj(rows.get(i));
            Check.eq(r.get("wallet") + "|" + r.get("amount"), shown[i + 1]);
        }
        Check.eq(Long.parseLong((String) v.get("parked")), l.parked);
        Check.eq(supply, l.supply);
        Check.eq(supply, sum(l));
        Check.eq(ledger.size() - PARK, l.bal.length / BAL);
        List<Object> proofs = TestJson.list(v.get("proofs"));
        for (int i = 0; i < proofs.size(); i++) {
            Map<String, Object> p = TestJson.obj(proofs.get(i));
            byte[] k = hex((String) p.get("key"));
            long u = Long.parseLong((String) p.get("units"));
            int index = Integer.parseInt((String) p.get("index"));
            Check.eq(p.get("leaf"), hx(leaf(k, u)));
            Check.eq(p.get("rootBefore"), hx(root(l, 0)));
            l.unpark(k, k, 0, index, u, hex((String) p.get("path")));
            Check.eq(p.get("rootAfter"), hx(root(l, 0)));
            Check.eq(u, l.of(k));
            Check.eq(supply, l.supply);
            Check.eq(supply, sum(l));
            if (i == 0) {
                Map<String, Object> q = TestJson.obj(proofs.get(1));
                Check.throwsPrefix("proof", () -> l.unpark(hex((String) q.get("key")), hex((String) q.get("key")), 0,
                        Integer.parseInt((String) q.get("index")), Long.parseLong((String) q.get("units")),
                        hex((String) v.get("stalePath"))));
            }
        }
    }

    // ---- unpark ----------------------------------------------------------------------------------

    static void testALeafPaysOnceAndOnlyItsOwn() {
        CsUsdcToken.Ledger l = rows(PARK, CENT);
        l.parkNow();
        byte[][] x = leaves(l, 0);
        byte[] k = Keys.key(7, 3);
        byte[] path = path(x, 3);
        byte[] other = Keys.key(7, 4);
        String before = image(l);
        Check.throwsPrefix("proof", () -> l.unpark(other, other, 0, 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 0, 3, CENT + 1, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 0, 4, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 1, 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, -1, 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, Long.MIN_VALUE, 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 1L << 40, 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 0, 256 + 3, CENT, path));
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 0, -253, CENT, path));
        Check.throwsPrefix("address", () -> l.unpark(k, EX, 0, 3, CENT, path));
        Check.eq(before, image(l));
        l.unpark(k, k, 0, 3, CENT, path);
        Check.eq(CENT, l.of(k));
        Check.eq(255 * CENT, l.parked);
        Check.eq("-", l.parkedText(0).split("\n")[4]);
        String after = image(l);
        Check.throwsPrefix("proof", () -> l.unpark(k, k, 0, 3, CENT, path));
        Check.eq(after, image(l));
        // the shown list, with the taken row, still gives the proofs of the others
        Check.eq(hx(root(l, 0)), hx(tree(leaves(l, 0))[8][0]));
        l.unpark(other, other, 0, 4, CENT, path(leaves(l, 0), 4));
        Check.eq(254 * CENT, l.parked);
        Check.eq(l.supply, sum(l));
    }

    /** Neither the holder cap nor the 1 csUSDC of a new holder applies to a take-back. */
    static void testUnparkIntoAFullTable() {
        CsUsdcToken.Ledger l = rows(PARK, CENT);
        l.parkNow();
        byte[] path = path(leaves(l, 0), 0);
        CsUsdcToken.Ledger full = rows(CsUsdcToken.Ledger.MAX_HOLDERS + 10, ONE);
        l.bal = full.bal;
        l.supply += full.supply;
        byte[] k = Keys.key(7, 0);
        byte[] to = Keys.key(8, 0);
        l.unpark(k, to, 0, 0, CENT, path);
        Check.eq(CENT, l.of(to));
        Check.eq(l.supply, sum(l));
    }

    // ---- what is parked --------------------------------------------------------------------------

    static void testNeverParked() {
        CsUsdcToken.Ledger l = rows(PARK - 1, CENT);
        byte[] exact = Keys.key(8, 1);
        byte[] allowed = Keys.key(8, 2);
        l.credit(exact, ONE);
        l.credit(allowed, CENT);
        l.approve(allowed, Keys.key(9, 0), java.math.BigInteger.ONE);
        l.credit(EX, CENT);
        String before = image(l);
        l.parkNow();                                    // 255 candidates
        Check.eq(before, image(l));
        l.approve(allowed, Keys.key(9, 0), java.math.BigInteger.ZERO);
        l.parkNow();                                    // 256 with the allowance closed
        Check.eq(1, buckets(l));
        Check.eq(ONE, l.of(exact));
        Check.eq(CENT, l.of(EX));
        Check.eq(-1L, l.of(allowed));
        Check.eq(l.supply, sum(l));
        // one unit below 1 csUSDC is parked
        CsUsdcToken.Ledger m = rows(PARK, ONE - 1);
        m.parkNow();
        Check.eq(1, buckets(m));
        CsUsdcToken.Ledger n = rows(PARK, ONE);
        n.parkNow();
        Check.eq(0, buckets(n));
    }

    static void testParksFromTheCapLess256() {
        int at = CsUsdcToken.Ledger.MAX_HOLDERS - PARK;
        CsUsdcToken.Ledger l = rows(at - 1, CENT);
        l.credit(EX, ONE);                              // EXCHANGE is not a row of a holder
        l.park();
        Check.eq(0, buckets(l));
        l.credit(Keys.key(8, 1), ONE);
        l.park();
        Check.eq(1, buckets(l));
        Check.eq(at - PARK, l.holders());
    }

    static void testBucketBound() {
        CsUsdcToken.Ledger l = rows(PARK, CENT);
        l.parkRoots = new byte[CsUsdcToken.Ledger.MAX_BUCKETS * 32 - 32];
        l.parkNow();
        Check.eq(CsUsdcToken.Ledger.MAX_BUCKETS, buckets(l));
        Check.eq(8192, CsUsdcToken.Ledger.MAX_BUCKETS);
        CsUsdcToken.Ledger m = rows(PARK, CENT);
        m.parkRoots = new byte[CsUsdcToken.Ledger.MAX_BUCKETS * 32];
        String before = image(m);
        m.parkNow();
        Check.eq(before, image(m));
    }

    static void testListsOfTheLastFour() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq("0|8192|0|0.000000", l.parkedInfo());
        Check.eq("", l.parkedText(0));
        for (int b = 0; b < 6; b++) {
            for (int i = 0; i < PARK; i++) {
                l.credit(Keys.key(10 + b, i), CENT);
            }
            l.parkNow();
        }
        Check.eq("6|8192|2|15.360000", l.parkedInfo());
        Check.eq(4 * PARK * BAL, l.parkRows.length);
        Check.eq(hx(root(l, 1)), l.parkedText(1));
        for (int b = 2; b < 6; b++) {
            String[] t = l.parkedText(b).split("\n");
            Check.eq(hx(root(l, b)), t[0]);
            Check.eq(Keys.wallet(10 + b, 0) + "|0.010000", t[1]);
            Check.eq(hx(root(l, b)), hx(tree(leaves(l, b))[8][0]));
        }
        Check.eq("", l.parkedText(6));
        Check.eq("", l.parkedText(-1));
        Check.eq("", l.parkedText(1L << 32));
        // a take-back from a bucket whose rows are gone: the list comes from outside, and the kept rows are untouched
        byte[][] x = new byte[PARK][];
        for (int i = 0; i < PARK; i++) {
            x[i] = leaf(Keys.key(10, i), CENT);
        }
        byte[] rows = l.parkRows.clone();
        l.unpark(Keys.key(10, 9), Keys.key(10, 9), 0, 9, CENT, path(x, 9));
        Check.isTrue(Arrays.equals(rows, l.parkRows), "the kept rows are untouched");
        Check.eq(CENT, l.of(Keys.key(10, 9)));
        // and one from the second kept bucket marks its own row only
        l.unpark(Keys.key(13, 5), Keys.key(13, 5), 3, 5, CENT, path(leaves(l, 3), 5));
        Check.eq("-", l.parkedText(3).split("\n")[6]);
        Check.eq(Keys.wallet(12, 5) + "|0.010000", l.parkedText(2).split("\n")[6]);
        Check.eq(Keys.wallet(14, 5) + "|0.010000", l.parkedText(4).split("\n")[6]);
    }

    // ---- a maker paid in small amounts (brief test 7) --------------------------------------------

    /** Paid 20 times 0.95 and parked after each payment: all 19 can be taken back, from the lists served. */
    static void testMakerKeepsNineteen() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        byte[] maker = Keys.key(1, 1);
        List<byte[][]> lists = new ArrayList<>();       // as a relayer stores them, one a parking
        for (int n = 0; n < 20; n++) {
            l.credit(maker, 950_000L);
            for (int i = 0; i < PARK - 1; i++) {
                l.credit(Keys.key(100 + n, i), ONE - 1);   // larger than the maker's row, so it goes with them
            }
            l.parkNow();
            Check.eq(n + 1, buckets(l));
            Check.eq(-1L, l.of(maker));
            lists.add(leaves(l, n));
        }
        Check.eq(19_000_000L, l.parked - 20L * (PARK - 1) * (ONE - 1));
        for (int b = 0; b < 20; b++) {
            byte[][] x = lists.get(b);
            int i = 0;
            while (!Arrays.equals(x[i], leaf(maker, 950_000L))) {
                i++;
            }
            l.unpark(maker, maker, b, i, 950_000L, path(x, i));
        }
        Check.eq(19_000_000L, l.of(maker));
        Check.eq(l.supply, sum(l));
    }

    // ---- the attack (brief test 9) ---------------------------------------------------------------

    static void testRowsStayBoundedUnderAttack() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        int most = 0;
        for (int i = 0; i < 100_000; ) {
            l.park();
            for (int j = 0; j < 50; j++, i++) {
                l.credit(Keys.key(30, i), CENT);
            }
            most = Math.max(most, l.holders());
        }
        System.out.println("    attack: most rows " + most + ", " + buckets(l) + " parkings");
        Check.isTrue(most <= CsUsdcToken.Ledger.MAX_HOLDERS - PARK + 64, "rows " + most);
        Check.eq(100_000 * CENT, l.supply);
        Check.eq(l.supply, sum(l));
    }

    // ---- random run (brief test 5) ---------------------------------------------------------------

    static final class Leaf {
        final byte[] k;
        final long u;
        boolean taken;

        Leaf(byte[] k, long u) {
            this.k = k;
            this.u = u;
        }
    }

    static Map<String, Long> read(CsUsdcToken.Ledger l) {
        Map<String, Long> m = new HashMap<>();
        for (int i = 0; i < l.bal.length / BAL; i++) {
            m.put(hx(Arrays.copyOfRange(l.bal, i * BAL, i * BAL + 32)), CsUsdcToken.Recs.getLong(l.bal, i * BAL + 32));
        }
        return m;
    }

    static void testRandomRun() {
        Random r = new Random(919);
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        int n = 900;
        byte[][] w = new byte[n][];
        for (int i = 0; i < n; i++) {
            w[i] = Keys.key(40, i);
        }
        List<Leaf[]> model = new ArrayList<>();
        Map<String, Long> parkedOf = new HashMap<>();
        l.credit(EX, 100_000 * ONE);
        Map<String, Long> before = read(l);
        int parkings = 0;
        int takes = 0;
        for (int step = 0; step < 20_000; step++) {
            int a = r.nextInt(n);
            int b = r.nextInt(n);
            byte[] actor = null;                        // whose balance this call may lower: the caller's
            int op = r.nextInt(100);
            long amount = r.nextInt(60) == 0 ? ONE + r.nextInt(2_000_000) : CENT + r.nextInt(30_000);
            try {
                if (op < 30) {
                    l.credit(w[a], amount);             // a mint order
                } else if (op < 45) {
                    l.pay(w[a], amount);                // a debit
                    l.pay(EX, -amount);
                } else if (op < 62) {
                    actor = w[a];
                    long have = Math.max(0, l.of(w[a]));
                    l.transfer(w[a], w[b], r.nextBoolean() || have == 0 ? amount : 1 + r.nextInt((int) have));
                } else if (op < 66) {
                    actor = w[a];                       // the owner who gave the allowance
                    l.transferFrom(w[b], w[a], w[r.nextInt(n)], 1 + r.nextInt(100_000));
                } else if (op < 71) {
                    actor = w[a];
                    l.approve(w[a], w[b], java.math.BigInteger.valueOf(r.nextBoolean() ? 50_000 : 0));
                } else if (op < 76) {
                    actor = w[a];
                    long have = Math.max(0, l.of(w[a]));
                    l.burn(w[a], have == 0 ? CENT : 1 + r.nextInt((int) Math.min(have, 1_000_000)), 0);
                } else if (op < 80) {
                    l.parkNow();
                } else if (!model.isEmpty()) {
                    int bk = r.nextInt(model.size());
                    Leaf[] x = model.get(bk);
                    int i = r.nextInt(PARK);
                    byte[][] hashes = new byte[PARK][];
                    for (int j = 0; j < PARK; j++) {
                        hashes[j] = x[j].taken ? new byte[32] : leaf(x[j].k, x[j].u);
                    }
                    l.unpark(x[i].k, x[i].k, bk, i, x[i].u, path(hashes, i));
                    Check.isTrue(!x[i].taken, "a leaf paid twice at step " + step);
                    x[i].taken = true;
                    takes++;
                    parkedOf.merge(hx(x[i].k), -x[i].u, Long::sum);
                }
            } catch (IllegalStateException e) {
                String m = e.getMessage();
                Check.isTrue(m.matches("(amount|limit|state|proof|address): .*"), "step " + step + ": " + m);
            }
            Map<String, Long> after = read(l);
            if (buckets(l) > model.size()) {
                // what left the ledger in this call, in the order of the raw keys, is the bucket
                Check.eq(model.size() + 1, buckets(l));
                java.util.TreeMap<String, Long> gone = new java.util.TreeMap<>(before);
                gone.keySet().removeAll(after.keySet());
                Check.eq(PARK, gone.size());
                Leaf[] x = new Leaf[PARK];
                byte[][] hashes = new byte[PARK][];
                int i = 0;
                for (Map.Entry<String, Long> g : gone.entrySet()) {
                    x[i] = new Leaf(hex(g.getKey()), g.getValue());
                    Check.isTrue(g.getValue() < ONE && !g.getKey().equals(hx(EX)) && l.spenders(x[i].k) == 0, "parked " + g);
                    hashes[i] = leaf(x[i].k, x[i].u);
                    parkedOf.merge(g.getKey(), x[i].u, Long::sum);
                    i++;
                }
                Check.eq(hx(tree(hashes)[8][0]), hx(root(l, model.size())));
                model.add(x);
                parkings++;
            }
            Check.eq(l.supply, sum(l));
            long parked = 0;
            for (long u : parkedOf.values()) {
                parked += u;
            }
            Check.eq(parked, l.parked);
            for (byte[] k : w) {
                if (actor != null && Arrays.equals(k, actor)) {
                    continue;
                }
                String s = hx(k);
                long was = before.getOrDefault(s, 0L);
                long is = after.getOrDefault(s, 0L);
                if (is >= was) {
                    continue;
                }
                // it fell in the ledger: a parking, so the sum with what is parked did not
                Check.isTrue(op >= 76 && op < 80, "step " + step + " op " + op + " took from another wallet");
                Check.isTrue(is == 0 && !after.containsKey(s), "a parking takes a whole row");
            }
            before = after;
        }
        System.out.println("    random run: " + parkings + " parkings, " + takes + " take-backs");
        Check.isTrue(parkings > 20 && takes > 500, parkings + " parkings, " + takes + " takes");
    }
}
