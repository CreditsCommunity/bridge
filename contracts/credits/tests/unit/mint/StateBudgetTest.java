/**
 * Mint's whole state at its bounds (plan Task 20, S16; spec §5.5b, §5.11, target 250 KB): a copy of 64 members and a
 * full genesis, the mint window with 256 records (each with a second hash, its mask and its orphan marks), the last
 * 1,024 orders, the vault view, the parameters, six channel ends and two snapshots; Task 21: 128 orphan entries of 4
 * marks, 2 open epochs of 64 wallets, 4 closed participation payloads, 128 flags, 16 pending decisions with 256
 * subjects, the decisions window and late ring, the open conflict.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;

    static String members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return b.toString();
    }

    static CsUsdcMint worstCase() {
        CsUsdcMint x = new CsUsdcMint();
        x.core.now(T0);
        x.core.state = CsUsdcMint.Core.ST_NORMAL;
        CsUsdcMint.GenesisData g = new CsUsdcMint.GenesisData();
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
        x.core.copy = new CsUsdcMint.Copy();
        x.core.copy.genesis(CsUsdcMint.Members.parse(members(64)), T0);
        // the window: every id of it minted but the first, so the watermark cannot move; 256 records in full
        long base = Long.MAX_VALUE / 2;
        x.mints.done.below = base;
        for (long i = 1; i < CsUsdcMint.Done.WINDOW; i++) {
            x.mints.done.add(base + i);
        }
        x.mints.above = base + CsUsdcMint.Done.WINDOW;
        for (int i = 0; i < CsUsdcMint.Mints.KEPT; i++) {
            CsUsdcMint.Mints.Rec r = new CsUsdcMint.Mints.Rec();
            r.hash = Keys.key(3, i);
            r.otherAll = Long.MAX_VALUE;
            r.oh = Keys.key(4, i * 4);
            r.oh = java.util.Arrays.copyOf(r.oh, 32 * CsUsdcMint.Mints.OTHERS);
            for (int k = 1; k < CsUsdcMint.Mints.OTHERS; k++) {
                System.arraycopy(Keys.key(4, i * 4 + k), 0, r.oh, 32 * k, 32);
            }
            r.om = new long[CsUsdcMint.Mints.OTHERS];
            java.util.Arrays.fill(r.om, Long.MAX_VALUE);
            r.frozen = true;
            r.nonce = Long.MAX_VALUE;
            r.resolved = true;
            r.mask = Long.MAX_VALUE;
            r.orphans = Long.MAX_VALUE;
            r.time = Long.MAX_VALUE;
            x.mints.recs.put(base + 10_000 + i, r);
        }
        x.mints.mismatch = Long.MAX_VALUE;
        x.mints.mmA = Keys.key(6, 0);
        x.mints.mmB = Keys.key(6, 1);
        x.mints.mmSince = Long.MAX_VALUE;
        x.mints.blocked = true;
        x.mints.blockedAt = Long.MAX_VALUE;
        x.mints.blockLimit = Long.MAX_VALUE;
        for (int i = 0; i < CsUsdcMint.Orders.KEPT; i++) {
            x.orders.add(base + 20_000 + i, Keys.key(5, i), Long.MAX_VALUE, Long.MAX_VALUE, Long.MAX_VALUE, Long.MAX_VALUE);
        }
        x.view.hour = Long.MAX_VALUE;
        x.view.userUsdc = Long.MAX_VALUE;
        x.view.nextDepositId = Long.MAX_VALUE;
        x.view.cap = Long.MAX_VALUE;
        x.view.dailyCap = Long.MAX_VALUE;
        x.params.bridgeFee = Long.MAX_VALUE;
        x.params.bridgeFeeRate = Long.MAX_VALUE;
        x.params.minDeposit = Long.MAX_VALUE;
        x.params.rate = Long.MAX_VALUE;
        x.params.convMin = Long.MAX_VALUE;
        x.params.convMax = Long.MAX_VALUE;
        x.params.swapFee = Long.MAX_VALUE;
        // the witness: orphan entries at their bound (marks full, flags raised), open epochs and closed payloads
        CsUsdcMint.Witness w = x.witness;
        for (int i = 0; i < CsUsdcMint.Witness.MAX_ORPHANS; i++) {
            CsUsdcMint.Witness.Orphan o = new CsUsdcMint.Witness.Orphan();
            o.marks = new long[CsUsdcMint.Witness.MAX_MARKS];
            java.util.Arrays.fill(o.marks, Long.MAX_VALUE);
            o.on = true;
            w.orphans.put(CsUsdcMint.Enc.encode(Keys.key(7, i)), o);
        }
        for (int e = 0; e < CsUsdcMint.Witness.MAX_OPEN; e++) {
            CsUsdcMint.Witness.Part p = new CsUsdcMint.Witness.Part();
            p.expected = CsUsdcMint.Witness.COUNT_CAP;
            for (int i = 0; i < CsUsdcMint.Witness.MAX_WALLETS; i++) {
                p.done.put(CsUsdcMint.Enc.encode(Keys.key(7, i)), CsUsdcMint.Witness.COUNT_CAP);
            }
            w.open.put(Long.MAX_VALUE - e, p);
        }
        String payload = "x".repeat(64 * 61 - 1);                              // 64 x (44 + 2 x 7 digits + 3 separators) - 1
        for (int e = 0; e < CsUsdcMint.Witness.KEPT; e++) {
            w.closed.put(Long.MAX_VALUE - e, "9223372036854775807|9|0x" + "ab".repeat(32) + "|" + payload);
        }
        for (int i = 0; i < CsUsdcMint.Flags.MAX; i++) {
            x.flags.set(Keys.key(7, i), CsUsdcMint.Witness.REASON, true, Long.MAX_VALUE - i);
        }
        x.flags.seq = Long.MAX_VALUE - 1000;
        for (int i = 0; i < CsUsdcMint.Decisions.MAX_PENDING; i++) {
            CsUsdcMint.Decisions.Pending p = new CsUsdcMint.Decisions.Pending();
            p.key = "k".repeat(CsUsdcMint.Decisions.MAX_KEY);
            p.value = "v".repeat(CsUsdcMint.Decisions.MAX_VALUE);
            p.kind = 1;
            p.proposalId = Long.MAX_VALUE - i;
            p.seq = Long.MAX_VALUE;
            p.executedAt = Long.MAX_VALUE;
            p.due = Long.MAX_VALUE;
            x.decisions.pending.add(p);
        }
        for (int i = 0; i < CsUsdcMint.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.set("1:" + String.format("%080d", i), Long.MAX_VALUE);
        }
        x.decisionWin.below = Long.MAX_VALUE / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, Long.MAX_VALUE);
        for (CsUsdcMint.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        long[] v = new long[4];
        java.util.Arrays.fill(v, Long.MAX_VALUE);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testMintWorstCase() {
        CsUsdcMint x = worstCase();
        Check.eq(256, x.mints.recs.size());
        Check.eq(1024, x.orders.kept.size());
        // every new structure has an explicit bound, asserted here
        Check.eq(CsUsdcMint.Witness.MAX_ORPHANS, x.witness.orphans.size());
        Check.eq(CsUsdcMint.Witness.MAX_OPEN, x.witness.open.size());
        Check.eq(CsUsdcMint.Witness.KEPT, x.witness.closed.size());
        Check.eq(CsUsdcMint.Flags.MAX, x.flags.entries.size());
        Check.eq(CsUsdcMint.Decisions.MAX_PENDING, x.decisions.pending.size());
        Check.eq(CsUsdcMint.Decisions.MAX_SUBJECTS, x.decisions.seqs.last.size());
        Check.eq(128, CsUsdcMint.Flags.MAX);
        {   // the real longest payload: 64 wallets (44-character base58 names), counts of 7 digits, through close()
            CsUsdcMint.Witness real = new CsUsdcMint.Witness();
            real.mint(0);
            real.open.get(0L).expected = CsUsdcMint.Witness.COUNT_CAP;
            CsUsdcMint.Members m = CsUsdcMint.Members.parse(members(64));
            for (byte[] n : m.nodes) {
                real.open.get(0L).done.put(CsUsdcMint.Enc.encode(n), CsUsdcMint.Witness.COUNT_CAP);
            }
            real.close(Long.MAX_VALUE / 2, 0, m, new CsUsdcMint.Chan("participation.mint"), Keys.key(1, 0),
                    new CsUsdcMint.Budget(50));
            String text = real.closed.get(0L);
            int len = text.split("\\|", 4)[3].length();
            Check.isTrue(len <= 64 * 61 - 1 && len < 4096, "the participation payload is at most 64 x 61 - 1 characters");
        }
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("mint window and 256 records", x.mints);
        BudgetSupport.part("orders (1,024)", x.orders);
        BudgetSupport.part("orphans (128), open epochs (4 x 64), closed payloads (4)", x.witness);
        BudgetSupport.part("flags.mint (128)", x.flags);
        BudgetSupport.part("decisions (16 pending, 256 subjects), window, late ring", new Object[] {x.decisions,
            x.decisionWin, x.late});
        BudgetSupport.part("vault view and parameters", new Object[] {x.view, x.params});
        BudgetSupport.part("channel ends (6) and snapshots", new Object[] {x.ends, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcMint", size, 250 * 1024);
        Check.isTrue(size > 0);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcMint.Cert.TYPES, new String[] {"VaultView", "Mint", "Decision"},
                new String[] {"MintOrder", "RelayerFlag", "Participation"});
    }
}
