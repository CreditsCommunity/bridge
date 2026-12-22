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
        s.statusFloor = Long.MAX_VALUE;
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

    /**
     * Final review I-1: the key table is bounded by the live bonds. 63 locked bonds hold 16 keys each (1,008 keys) and a
     * 64th slot is churned 300 times by a locked, never-listed, never-slashed life of 16 keys that leaves and withdraws: the
     * table never passes 1,024 keys (it used to grow by 16 a round for good), the wallet table by the 63 + 1 wallets.
     */
    static void testLockedChurnKeepsTheKeyTableBounded() {
        CsUsdcBonds.Bonds s = new CsUsdcBonds.Bonds();
        long nonce = 0;
        for (int i = 0; i < 63; i++) {
            CsUsdcBonds.Bond b = BondsTest.bound(s, i, T0);
            for (int k = 1; k < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; k++) {
                s.update(b, String.format("0x%040x", 100_000 + i * 16 + k), Keys.key(9, i), 1 + k, T0, true);
            }
            b.locked = true;
        }
        int live = s.keys.length / CsUsdcBonds.Bonds.KEY;
        Check.eq(63 * 16, live);
        byte[] node = Keys.key(2, 99);
        for (int round = 0; round < 300; round++) {
            s.pay(node, BondsTest.AMOUNT, T0);
            CsUsdcBonds.Bond b = s.bind(node, String.format("0x%040x", 1099), String.format("0x%040x", 200_000 + round * 16),
                    Keys.key(9, 99), nonce++, T0, null);
            for (int k = 1; k < CsUsdcBonds.Bonds.MAX_KEYS_PER_BOND; k++) {
                s.update(b, String.format("0x%040x", 200_000 + round * 16 + k), Keys.key(9, 99), nonce++, T0, true);
            }
            b.locked = true;
            Check.isTrue(s.keys.length / CsUsdcBonds.Bonds.KEY <= live + 16, "bounded while the life is held");
            s.drop(b);
            Check.eq(live, s.keys.length / CsUsdcBonds.Bonds.KEY);
        }
        Check.isTrue(s.keys.length / CsUsdcBonds.Bonds.KEY <= CsUsdcBonds.Bonds.MAX_KEYS, "within MAX_KEYS");
        Check.isTrue(s.wallets.length / CsUsdcBonds.Bonds.WAL <= 64, "wallets: the live ones and one churned record");
    }

    /**
     * C-2 through the Target Decisions calls: bond and reserve ask two thirds of N + the ex-members at stake, every other
     * kind a majority of N; the slashed ex-member counts, the cleared one does not.
     */
    static void testThresholdCountsTheBondsAtStake() {
        CsUsdcBonds x = new CsUsdcBonds();
        CsUsdcBonds.Target t = x.new Target(0);
        for (int i = 0; i < 7; i++) {
            x.bonds.bonds.put(CsUsdcBonds.Enc.of(Keys.key(2, i)), BondsTest.bound(x.bonds, i, T0));
            x.bonds.bonds.get(CsUsdcBonds.Enc.of(Keys.key(2, i))).locked = true;
        }
        x.bonds.members(CsUsdcBonds.Members.parse(BondsTest.members(0, 1, 2, 3, 4, 5, 6)), 0, T0);
        Check.eq(5, t.threshold(12, "0", 7));
        x.bonds.members(CsUsdcBonds.Members.parse(BondsTest.members(0, 1, 2, 3, 4, 5)), 1, T0 + 1);
        CsUsdcBonds.Bond v = x.bonds.bond(Keys.key(2, 6));
        v.slashId = x.bonds.addSlash(v.node, new byte[20], 0, new byte[32], 1_000_000L, false, -1);  // the victim: slashed, dropped, unsettled
        Check.eq(5, t.threshold(12, "0", 6));                         // two thirds of 6 + 1, not of 6 (4)
        Check.eq(5, t.threshold(8, "", 6));
        Check.eq(4, t.threshold(14, "x", 6));                         // other kinds: a majority of the copy's 6
        Check.eq(4, t.threshold(2, "x", 6));
        x.bonds.bonds.remove(CsUsdcBonds.Enc.of(v.node));             // settled
        Check.eq(4, t.threshold(12, "0", 6));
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
