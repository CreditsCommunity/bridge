/**
 * Mint's whole state at its bounds (plan Task 20, S16; spec §5.5b, §5.11, target 250 KB): a copy of 64 members and a
 * full genesis, the mint window with 256 records (each with a second hash, its mask and its orphan marks), the last
 * 1,024 orders, the vault view, the parameters, six channel ends and two snapshots. Task 21 adds the orphan marks and
 * participation per member, 2 x 64 flags and 16 pending decisions.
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
            r.other = Keys.key(4, i);
            r.mask = Long.MAX_VALUE;
            r.otherMask = Long.MAX_VALUE;
            r.orphans = Long.MAX_VALUE;
            r.time = Long.MAX_VALUE;
            x.mints.recs.put(base + 10_000 + i, r);
        }
        x.mints.mismatch = Long.MAX_VALUE;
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
        x.params.minDeposit = Long.MAX_VALUE;
        x.params.rate = Long.MAX_VALUE;
        x.params.convMin = Long.MAX_VALUE;
        x.params.convMax = Long.MAX_VALUE;
        x.params.swapFee = Long.MAX_VALUE;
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
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("mint window and 256 records", x.mints);
        BudgetSupport.part("orders (1,024)", x.orders);
        BudgetSupport.part("vault view and parameters", new Object[] {x.view, x.params});
        BudgetSupport.part("channel ends (6) and snapshots", new Object[] {x.ends, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcMint", size, 250 * 1024);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry); Task 21 adds Decision, RelayerFlag, Participation. */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcMint.Cert.TYPES, new String[] {"VaultView", "Mint"}, new String[] {"MintOrder"});
    }
}
