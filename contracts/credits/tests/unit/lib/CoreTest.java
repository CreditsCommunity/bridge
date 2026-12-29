/**
 * The contract core (plan Task 8; Global "Time"; spec §7.6): time never goes back, and the hourly
 * snapshot carries the contract's values followed by count and acc per channel end.
 */
final class CoreTest {

    static final long H = 3_600_000L;
    static final long T0 = 1_700_000_000_000L / H * H;     // an hour start

    static void testTimeNeverGoesBack() {
        CsUsdcLib.Core c = new CsUsdcLib.Core();
        Check.eq(CsUsdcLib.Core.ST_UNLINKED, c.state);
        Check.eq(T0, c.now(T0));
        Check.eq(T0, c.lastTime);
        Check.eq(T0, c.now(T0 - 5_000));                     // an earlier block time: never back, never throws
        Check.eq(T0, c.lastTime);
        Check.eq(T0 + 1, c.now(T0 + 1));
        Check.eq(T0 + 1, c.now(0));
        Check.eq(T0 + 1, c.now(Long.MIN_VALUE));
        Check.eq(0, CsUsdcLib.Core.ST_UNLINKED);
        Check.eq(1, CsUsdcLib.Core.ST_BOOTSTRAP);
        Check.eq(2, CsUsdcLib.Core.ST_AWAITING);
        Check.eq(3, CsUsdcLib.Core.ST_NORMAL);
        Check.eq(50, CsUsdcLib.Core.MAX_LAZY);
        Check.eq(16, CsUsdcLib.Core.MAX_REFRESH);
        Check.isTrue(c.budget().take(), "a fresh lazy budget");
        Check.eq(50, c.budget().max);
    }

    static void testSnapshotOncePerHour() {
        CsUsdcLib.Core c = new CsUsdcLib.Core();
        CsUsdcLib.Snap s = new CsUsdcLib.Snap();
        Check.eq("", s.text());
        Check.eq("[]", s.json());
        CsUsdcLib.Chan a = ChanTest.end("burns", 1, 2);
        CsUsdcLib.Chan b = new CsUsdcLib.Chan("sets");
        CsUsdcLib.Chan[] ends = {a, b};
        long t = T0 + 10 * 60_000L;
        Check.isTrue(s.take(c.now(t), new long[] {7, 42}, ends), "the first call of the hour takes it");
        String first = (T0 / H) + "|7|42|2|" + ChanTest.acc(a) + "|0|0x" + "00".repeat(32);
        Check.eq(first, s.text());
        a.add("3", ChanTest.rec(3));                         // later in the hour: not in this hour's snapshot
        Check.isTrue(!s.take(c.now(t + 20 * 60_000L), new long[] {8, 43}, ends), "a second call of the hour");
        Check.isTrue(!s.take(c.now(T0 - 3 * H), new long[] {9, 44}, ends), "an earlier block time: same hour");
        Check.isTrue(!s.take(T0 - 3 * H, new long[] {9, 44}, ends), "an earlier hour never replaces the snapshot");
        Check.eq(first, s.text());
        Check.eq(T0 / H, s.period);
        // the next hour: a second snapshot; the previous one is kept (relayers digest the previous period)
        Check.isTrue(s.take(c.now(T0 + H), new long[] {8, 43}, ends), "the next hour");
        String second = (T0 / H + 1) + "|8|43|3|" + ChanTest.acc(a) + "|0|0x" + "00".repeat(32);
        Check.eq(first + "\n" + second, s.text());
        Check.eq("[{\"period\":" + (T0 / H) + ",\"words\":[\"7\",\"42\",\"2\",\"" + ChanTest.acc(ChanTest.end("burns", 1, 2))
                + "\",\"0\",\"0x" + "00".repeat(32) + "\"]},{\"period\":" + (T0 / H + 1) + ",\"words\":[\"8\",\"43\",\"3\",\""
                + ChanTest.acc(a) + "\",\"0\",\"0x" + "00".repeat(32) + "\"]}]", s.json());
        // only two are kept
        Check.isTrue(s.take(c.now(T0 + 5 * H), new long[] {1}, new CsUsdcLib.Chan[0]), "a later hour");
        Check.eq(second + "\n" + (T0 / H + 5) + "|1", s.text());
    }

    static void testCommonGetters() {
        CsUsdcLib.Core c = new CsUsdcLib.Core();
        Check.eq("", c.genesisHash());                       // getGenesis before the genesis (Decision 13)
        Check.eq("", c.signerSet(-1));                       // getSignerSet before the genesis
        c.genesis = new CsUsdcLib.GenesisData();
        c.genesis.hash = ChanTest.rec(1);
        Check.eq(CsUsdcLib.Enc.of(ChanTest.rec(1)), c.genesisHash());
        c.copy = new CsUsdcLib.Copy();
        Check.eq("", c.signerSet(-1));                       // a copy with no set yet
        CsUsdcLib.Members m = CsUsdcLib.Members.parse(MembersTest.set(0, 3));
        c.copy.genesis(m, T0);
        Check.eq(c.copy.text(), c.signerSet(-1));
        Check.eq(c.copy.text(), c.signerSet(0));
        Check.eq("", c.signerSet(1));                        // only the copy's current set is held
        Check.eq("", c.signerSet(-2));
    }

    static void testSnapshotDueBeforeTake() {
        CsUsdcLib.Snap s = new CsUsdcLib.Snap();
        CsUsdcLib.Chan[] none = new CsUsdcLib.Chan[0];
        Check.isTrue(s.due(T0), "due before any snapshot");
        Check.eq("", s.text());                              // due() changes nothing
        // the runner: due, then charge, then take
        CsUsdcLib.Budget b = new CsUsdcLib.Budget(1);
        Check.isTrue(s.due(T0) && b.take(), "charged");
        Check.isTrue(s.take(T0, new long[] {1}, none), "taken");
        Check.isTrue(!s.due(T0 + H - 1), "not due again in the hour");
        Check.isTrue(!s.due(T0 - H), "not due for an earlier hour");
        Check.isTrue(s.due(T0 + H), "due the next hour");
        // out of budget: not taken, still due at the next call
        Check.isTrue(!(s.due(T0 + H) && b.take()), "no budget left");
        Check.isTrue(s.due(T0 + H + 1), "still due");
    }
}
