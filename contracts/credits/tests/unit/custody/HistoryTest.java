/**
 * Custody's signer history and false-claim records (plan Task 23; spec §5.6.1): packed entries, node wallets kept once,
 * the claim's falseId per key, the bound of 2,048 keys (an applied set never fails: what does not fit is counted),
 * the last 256 false claims in full.
 */
final class HistoryTest {

    static CsUsdcCustody.Members set(int first, int n, int nodeBase) {
        return CsUsdcCustody.Members.parse(StateBudgetTest.members(first, n, nodeBase));
    }

    static void testAddDedupesAndKeepsFirstNode() {
        CsUsdcCustody.History h = new CsUsdcCustody.History();
        h.add(set(1, 3, 0));
        Check.eq(3, h.size());
        h.add(set(2, 3, 100));                  // keys 2 and 3 again with other nodes, key 4 new
        Check.eq(4, h.size());
        byte[] k2 = CsUsdcCustody.Enc.bytes(String.format("0x%040x", 2), 20, "x");
        Check.eq(CsUsdcCustody.Enc.encode(Keys.key(2, 1)), CsUsdcCustody.Enc.encode(h.node(h.find(k2))));
        Check.eq(-1, h.find(CsUsdcCustody.Enc.bytes(String.format("0x%040x", 99), 20, "x")));
        Check.eq(4, h.nodes.length / 32);
        Check.eq(0L, h.unrecorded);
    }

    static void testNodeWalletStoredOnceForRotatedKeys() {
        CsUsdcCustody.History h = new CsUsdcCustody.History();
        h.add(set(1, 3, 0));
        h.add(set(10, 3, 0));                   // new keys, the same three node wallets
        Check.eq(6, h.size());
        Check.eq(3, h.nodes.length / 32);
    }

    static void testMarkAndText() {
        CsUsdcCustody.History h = new CsUsdcCustody.History();
        h.add(set(1, 3, 0));
        Check.eq(-1L, h.claim(1));
        h.mark(1, 2047);
        Check.eq(2047L, h.claim(1));
        Check.eq(-1L, h.claim(0));
        String[] l = h.text(0, 10).split("\n");
        Check.eq(3, l.length);
        Check.eq(String.format("0x%040x", 2) + "|" + CsUsdcCustody.Enc.encode(Keys.key(2, 1)) + "|1", l[1]);
        Check.isTrue(l[0].endsWith("|0"));
        Check.eq(1, h.text(2, 10).split("\n").length);
        Check.eq("", h.text(3, 10));
        Check.eq(2, h.text(-5, 2).split("\n").length);
    }

    static void testBoundSetStillAppliesAndCounts() {
        CsUsdcCustody.History h = new CsUsdcCustody.History();
        for (int s = 0; s < 31; s++) {
            h.add(set(1 + 64 * s, 64, 0));
        }
        h.add(set(1 + 64 * 31, 64, 0));
        Check.eq(CsUsdcCustody.History.MAX, h.size());
        Check.eq(0L, h.unrecorded);
        h.add(set(5000, 3, 0));                 // full: nothing recorded, nothing thrown
        Check.eq(CsUsdcCustody.History.MAX, h.size());
        Check.eq(3L, h.unrecorded);
        h.add(set(1, 3, 0));                    // keys already held: not counted
        Check.eq(3L, h.unrecorded);
        Check.eq(-1, h.find(CsUsdcCustody.Enc.bytes(String.format("0x%040x", 5000), 20, "x")));
        Check.isTrue(h.find(CsUsdcCustody.Enc.bytes(String.format("0x%040x", 2048), 20, "x")) >= 0);
    }

    static void testFalseClaimsKeepTheLast256() {
        CsUsdcCustody.History h = new CsUsdcCustody.History();
        h.add(set(1, 3, 0));
        CsUsdcCustody.FalseClaims f = new CsUsdcCustody.FalseClaims();
        Check.eq("", f.text(0, h));
        byte[] hash = Keys.key(3, 3);
        byte[] prover = Keys.key(4, 4);
        for (int i = 0; i < 300; i++) {
            Check.eq((long) i, f.add(i % 3, 1000 + i, hash, prover, 5000 + i));
        }
        Check.eq(300L, f.next);
        Check.eq(CsUsdcCustody.FalseClaims.KEPT * CsUsdcCustody.FalseClaims.REC, f.ring.length);
        Check.eq("", f.text(43, h));            // evicted
        Check.isTrue(f.get(44) != null && f.get(299) != null);
        Check.eq("", f.text(300, h));
        Check.eq("", f.text(-1, h));
        String[] p = f.text(299, h).split("\\|");
        Check.eq("299", p[0]);
        Check.eq(String.format("0x%040x", 3), p[1]);                // 299 % 3 = 2: the third key
        Check.eq("1299", p[2]);
        Check.eq(CsUsdcCustody.Enc.of(hash), p[3]);
        Check.eq(CsUsdcCustody.Enc.of(prover), p[4]);
        Check.eq("5299", p[5]);
    }
}
