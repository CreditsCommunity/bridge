/**
 * Bonds' whole state at its bounds (plan Task 12, S16; spec §5.11, target 400 KB): a full genesis and a copy of 64
 * members, 64 bond records with every field set, 2,048 signer keys, 2,048 wallet records (statusSeq, nonce floor,
 * lives, slashed), 64 deposits, the decision table (256 subjects of 80 characters, 16 pending of 1,200), five
 * channel ends with the statuses and decisions SeqWins, two snapshots; Task 13: 256 packed slash records and the
 * 2,048-bit falseIds done-set (256 B). Task 14: the second done-set (falseSlashed), the late ring, 4 payout lists of 16
 * entries, 64 releases + final, the 64 members at the block, the held vault view, boundAt; the wallet record is 53 B
 * (slashed in one byte).
 */
final class StateBudgetTest {

    static final long T0 = BondsTest.T0;

    static CsUsdcBonds worstCase() {
        CsUsdcBonds x = new CsUsdcBonds();
        x.core.now(T0);
        x.core.state = CsUsdcBonds.Core.ST_NORMAL;
        CsUsdcBonds.GenesisData g = new CsUsdcBonds.GenesisData();
        g.bridge = Keys.key(1, 0);
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 7);
        g.mint = Keys.key(1, 8);
        g.vault = String.format("0x%040x", 99);
        g.initialSetHash = Keys.key(1, 9);
        g.versions = new String[16];
        for (int i = 0; i < 16; i++) {
            g.versions[i] = String.format("%02d", i) + "v".repeat(78);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        x.core.copy = new CsUsdcBonds.Copy();
        int[] all = new int[64];
        for (int i = 0; i < 64; i++) {
            all[i] = i;
        }
        x.core.copy.genesis(CsUsdcBonds.Members.parse(BondsTest.members(all)), T0);
        CsUsdcBonds.Bonds s = x.bonds;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_BONDS; i++) {
            CsUsdcBonds.Bond b = BondsTest.bound(s, i, T0);
            b.status = 7;
            b.statusAt = b.lockedAt = b.leftAt = b.exitAt = b.removedAt = b.excessAt = b.setKeyAt = Long.MAX_VALUE;
            b.exitNonce = b.clearedExit = b.slashId = b.bindNonce = b.keyNonce = b.retNonce = Long.MAX_VALUE;
            b.locked = b.member = b.everMember = b.listed = true;
            b.boundAt = Long.MAX_VALUE;
            b.setKey = String.format("0x%040x", 5000 + i);
            b.keys = 16;
        }
        byte[] keys = new byte[CsUsdcBonds.Bonds.MAX_KEYS * CsUsdcBonds.Bonds.KEY];
        java.util.Arrays.fill(keys, (byte) 0x7f);
        s.keys = keys;
        byte[] w = new byte[CsUsdcBonds.Bonds.MAX_WALLETS * CsUsdcBonds.Bonds.WAL];
        java.util.Arrays.fill(w, (byte) 0x7f);
        s.wallets = w;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_DEPOSITS; i++) {
            s.pay(Keys.key(5, i), BondsTest.AMOUNT, T0);
        }
        for (int i = 0; i < CsUsdcBonds.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.set(String.format("%03d", i) + "k".repeat(CsUsdcBonds.Decisions.MAX_KEY - 1), Long.MAX_VALUE);
        }
        for (int i = 0; i < CsUsdcBonds.Decisions.MAX_PENDING; i++) {
            CsUsdcBonds.Decisions.Pending p = new CsUsdcBonds.Decisions.Pending();
            p.key = String.format("%02d", i) + "k".repeat(CsUsdcBonds.Decisions.MAX_KEY - 2);
            p.value = "v".repeat(CsUsdcBonds.Decisions.MAX_VALUE);
            x.decisions.pending.add(p);
        }
        for (CsUsdcBonds.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        byte[] sl = new byte[CsUsdcBonds.Bonds.MAX_SLASHES * CsUsdcBonds.Bonds.SL];
        java.util.Arrays.fill(sl, (byte) 0x7f);
        s.slashes = sl;
        s.total = s.nextId = Long.MAX_VALUE;
        java.util.Arrays.fill(x.falseIds, -1L);
        java.util.Arrays.fill(x.falseSlashed, -1L);
        java.util.Arrays.fill(x.late, Long.MAX_VALUE);
        x.lateAt = Integer.MAX_VALUE;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_LISTS; i++) {
            byte[] l = new byte[CsUsdcBonds.Bonds.HEAD + CsUsdcBonds.Bonds.MAX_ENTRIES * CsUsdcBonds.Bonds.PAY];
            java.util.Arrays.fill(l, (byte) 0x7f);
            s.payouts.put(Long.MAX_VALUE - i, l);
        }
        s.blocked = s.released = true;
        s.blockedAt = Long.MAX_VALUE;
        for (int i = 0; i < CsUsdcBonds.Bonds.MAX_RELEASES; i++) {
            s.release(Keys.key(6, i));
            s.atBlock = CsUsdcBonds.Bonds.add(s.atBlock, Keys.key(7, i));
        }
        x.view.hour = x.view.userUsdc = x.view.nextDepositId = x.view.cap = x.view.dailyCap = Long.MAX_VALUE;
        x.view.signerNonce = x.view.blockedDepositId = x.view.at = Long.MAX_VALUE;
        x.statusWin.first(Long.MAX_VALUE - 1);
        x.decisionWin.first(Long.MAX_VALUE - 1);
        long[] v = new long[5];
        java.util.Arrays.fill(v, Long.MAX_VALUE);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testBondsWorstCase() {
        CsUsdcBonds x = worstCase();
        Check.eq(64, x.bonds.bonds.size());
        Check.eq(64, x.bonds.deps.length / CsUsdcBonds.Bonds.DEP);
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("bonds (64 records)", x.bonds.bonds);
        BudgetSupport.part("signer keys (2,048)", x.bonds.keys);
        BudgetSupport.part("wallets: statusSeq, nonce floor (2,048)", x.bonds.wallets);
        BudgetSupport.part("deposits (64)", x.bonds.deps);
        BudgetSupport.part("slash records (256, packed)", x.bonds.slashes);
        BudgetSupport.part("falseIds done-sets (2 x 2,048 bits), late ring", new Object[] {x.falseIds, x.falseSlashed,
            x.late});
        BudgetSupport.part("payout lists (4 x 16)", x.bonds.payouts);
        BudgetSupport.part("releases (64 + final), members at the block (64)", new Object[] {x.bonds.releases,
            x.bonds.atBlock});
        BudgetSupport.part("vault view", x.view);
        Check.isTrue(BudgetSupport.serializedSize(x.decisions) <= 50 * 1024, "decision table within 50 KB");
        BudgetSupport.part("decisions (256 subjects, 16 pending)", x.decisions);
        BudgetSupport.part("channel ends (5), SeqWins (2), snapshots", new Object[] {x.ends, x.statusWin, x.decisionWin,
            x.snap});
        BudgetSupport.assertBudget("CsUsdcBonds", BudgetSupport.serializedSize(x), 400 * 1024);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcBonds.Cert.TYPES, new String[] {"VaultView", "RelayerStatus", "Decision", "FalseClaim",
            "BondClear"}, new String[] {"Slashed"});
    }

    /** Task 7 carry: every block target answers a risk class for the block, never -1; a param is refused `state`. */
    static void testBlockTargetAnswersRiskClass() {
        CsUsdcBonds x = new CsUsdcBonds();
        CsUsdcBonds.Target t = x.new Target(0);
        Check.eq(CsUsdcBonds.Decisions.RISK_NOW, t.risk(9, "", ""));
        Check.throwsPrefix("state", () -> t.risk(1, "bondAmount", "1"));
        Check.eq(-1, t.risk(4, "", ""));
        Check.eq(5, t.threshold(8, "", 7));
        Check.eq(4, t.threshold(9, "", 7));
        Check.eq(5, t.threshold(12, "pool", 7));
        Check.eq(4, t.threshold(14, "final", 7));
    }
}
