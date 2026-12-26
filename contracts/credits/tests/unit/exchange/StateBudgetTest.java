/**
 * Exchange's whole state at its bounds (plan Task 9, S16; spec §5.11, target 500 KB): a copy of 64 members
 * and a full genesis, 1,000 asks, 1,024 claims, 512 debit records, 256 applied credits, 4 epoch pots, the
 * band with three days of accumulators and eight days of display volume, four channel ends and two
 * snapshots. No decision table (revision 9.6). Task 10: the 512 debit records, the 256 applied credits with the
 * credit window (Done) and the 24 hourly buckets at their maxima. Task 11: 4 open epochs with their parts and
 * 256 pending payout entries.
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

    static CsUsdcExchange worstCase() {
        CsUsdcExchange x = new CsUsdcExchange();
        x.core.now(T0);
        x.core.state = CsUsdcExchange.Core.ST_NORMAL;
        CsUsdcExchange.GenesisData g = new CsUsdcExchange.GenesisData();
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
        x.core.copy = new CsUsdcExchange.Copy();
        x.core.copy.genesis(CsUsdcExchange.Members.parse(members(64)), T0);
        x.band.open(T0 / CsUsdcExchange.Band.DAY_MS, 50_000L);
        for (int i = 0; i < CsUsdcExchange.Book.MAX_ASKS; i++) {
            x.book.add(Keys.key(3, i / CsUsdcExchange.Book.MAX_PER_WALLET), Long.MAX_VALUE / 2000, 1_000_000_000_000L - i, T0);
        }
        for (int i = 0; i < CsUsdcExchange.CsClaims.MAX; i++) {
            x.claims.credit(Keys.key(4, i), java.math.BigDecimal.valueOf(Long.MAX_VALUE / 4096, 6), T0, true);
        }
        for (int i = 0; i < CsUsdcExchange.MAX_DEBITS; i++) {
            byte[] r = new byte[72];
            java.util.Arrays.fill(r, (byte) 0x7f);
            x.debits.add(r);
        }
        for (long i = 0; i < CsUsdcExchange.Done.WINDOW; i++) {
            x.applied.put(Long.MAX_VALUE - i, new long[] {Long.MAX_VALUE, Long.MAX_VALUE, Long.MAX_VALUE, Long.MAX_VALUE});
            x.credits.add(i);
        }
        x.hashes = new byte[CsUsdcExchange.Done.WINDOW * 32];
        java.util.Arrays.fill(x.hashes, (byte) 0x7f);
        java.util.Arrays.fill(x.win, Long.MAX_VALUE);
        x.winHour = Long.MAX_VALUE;
        for (long e = 0; e < CsUsdcExchange.Pots.OPEN; e++) {
            x.pots.ep.put(Long.MAX_VALUE / 128 - e, new long[] {Long.MAX_VALUE, Long.MAX_VALUE, Long.MAX_VALUE, -1L, 0L});
            byte[] b = new byte[CsUsdcExchange.Pots.MAX_ENTRIES * CsUsdcExchange.Pots.PE];
            java.util.Arrays.fill(b, (byte) 0x7f);
            x.pots.pend.put(Long.MAX_VALUE - e, b);                 // 4 parts × 64 entries = MAX_PENDING
        }
        x.pots.closedBelow = Long.MAX_VALUE;
        x.pots.rolled = Long.MAX_VALUE;
        long d = T0 / CsUsdcExchange.Band.DAY_MS;
        for (int k = 0; k < 8; k++) {
            x.band.addFill(d + k, Keys.key(5, 1), Keys.key(5, 2), 1_000_000_000L, 10_000_000_000L);
        }
        for (CsUsdcExchange.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        long[] v = new long[7];
        java.util.Arrays.fill(v, Long.MAX_VALUE);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testExchangeWorstCase() {
        CsUsdcExchange x = worstCase();
        Check.eq(CsUsdcExchange.Book.MAX_ASKS, x.book.count());
        Check.eq(CsUsdcExchange.CsClaims.MAX, x.claims.count());
        Check.eq(CsUsdcExchange.Pots.MAX_PENDING, x.pots.pending());
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("asks (1,000)", x.book);
        BudgetSupport.part("claims (1,024)", x.claims);
        BudgetSupport.part("debits (512)", x.debits);
        BudgetSupport.part("applied credits (256), Done window, 24 hourly buckets", new Object[] {x.applied, x.credits,
                x.win});
        BudgetSupport.part("applied credit hashes (256)", x.hashes);
        BudgetSupport.part("pots (4 open epochs, 256 pending payout entries)", x.pots);
        BudgetSupport.part("band (3 days, 8 display days)", x.band);
        BudgetSupport.part("channel ends (4) and snapshots", new Object[] {x.ends, x.snap});
        BudgetSupport.assertBudget("CsUsdcExchange", BudgetSupport.serializedSize(x), 500 * 1024);
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcExchange.Cert.TYPES, new String[] {"ExchangeCredit", "Payout", "BandDay"},
                new String[] {"ExchangeDebits"});
    }
}
