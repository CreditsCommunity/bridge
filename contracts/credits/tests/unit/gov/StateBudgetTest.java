/**
 * Gov's whole state at its bounds (plan Task 32, S16; spec §5.11, target 200 KB): a copy of 64 members and a genesis with 16
 * versions, 48 records (32 open with the votes of all 64 members, 4 holding a 16-entry reserve list, the rest executed or
 * void-shortfall values of 64 ids), the table of 256 decision subjects, the 14 vault-action seqs, the band parameters and the
 * ten channel ends with two snapshots. Every structure's bound is asserted.
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    static final long MAX = Long.MAX_VALUE;

    static CsUsdcGov worstCase() {
        CsUsdcGov x = new CsUsdcGov();
        x.core.now(T0);
        x.core.state = CsUsdcGov.Core.ST_NORMAL;
        CsUsdcGov.GenesisData g = new CsUsdcGov.GenesisData();
        g.bridge = Keys.key(1, 0);
        g.token = Keys.key(1, 1);
        g.custody = Keys.key(1, 2);
        g.exchange = Keys.key(1, 3);
        g.attest = Keys.key(1, 4);
        g.tally = Keys.key(1, 5);
        g.gov = Keys.key(1, 6);
        g.bonds = Keys.key(1, 7);
        g.mint = Keys.key(1, 8);
        g.rewards = Keys.key(1, 11);
        g.vault = String.format("0x%040x", 99);
        g.initialSetHash = Keys.key(1, 9);
        g.versions = new String[16];
        for (int i = 0; i < 16; i++) {
            g.versions[i] = String.format("%02d", i) + "v".repeat(78);
            x.gov.versions.put(g.versions[i], MAX);
        }
        g.hash = Keys.key(1, 10);
        x.core.genesis = g;
        x.core.copy = new CsUsdcGov.Copy();
        CsUsdcGov.Members m = GovTest.members(64);
        x.core.copy.genesis(m, T0);
        byte[] allNodes = new byte[64 * 32];
        for (int i = 0; i < 64; i++) {
            System.arraycopy(m.nodes[i], 0, allNodes, i * 32, 32);
        }
        // 48 records: 32 open with every member's vote (half yes, half no), 16 executed; 4 reserve lists, the rest 64-id void values
        String list = "";
        for (int i = 0; i < 16; i++) {
            list += (i == 0 ? "" : ",") + Keys.wallet(6, i) + ":999999999.000000";
        }
        String ids = String.join(",", java.util.Collections.nCopies(64, "9".repeat(19)));
        for (int i = 0; i < CsUsdcGov.Gov.MAX_RECORDS; i++) {
            CsUsdcGov.Gov.Prop p = new CsUsdcGov.Gov.Prop();
            p.id = MAX - i;
            p.kind = i < 4 ? CsUsdcGov.GovParams.K_RESERVE : CsUsdcGov.GovParams.K_VOID;
            p.key = i < 4 ? "pool" : "";
            p.value = i < 4 ? "reimburse|0x" + "a".repeat(64) : ids;
            p.list = i < 4 ? list : null;
            p.creator = Keys.key(2, i);
            p.created = MAX;
            p.passedAt = MAX;
            p.executedAt = i < 32 ? 0 : MAX;
            p.seq = MAX - i;
            p.vseq = MAX - i;
            p.two = true;
            p.lower = true;
            p.yes = java.util.Arrays.copyOfRange(allNodes, 0, 32 * 32);
            p.no = java.util.Arrays.copyOfRange(allNodes, 32 * 32, 64 * 32);
            x.gov.props.put(p.id, p);
        }
        x.gov.nextId = MAX;
        for (int i = 0; i < CsUsdcGov.Gov.MAX_SLASHES; i++) {
            CsUsdcGov.Gov.Slash sl = new CsUsdcGov.Gov.Slash();
            sl.id = MAX - i;
            sl.node = Keys.key(5, i);
            sl.prover = Keys.key(6, i);
            sl.signer = String.format("0x%040x", i + 1);
            sl.slashedAt = MAX;
            sl.cs = MAX;
            sl.arrivedAt = MAX;
            sl.returned = true;
            sl.proverPaid = true;
            sl.autoMade = true;
            sl.autoPid = MAX;
            x.gov.slashes.put(sl.id, sl);
        }
        for (int i = 0; i < CsUsdcGov.Gov.MAX_TOMBSTONES; i++) {
            x.gov.slashEvicted.add(MAX - 1000 - i);
        }
        x.gov.slashFloor = MAX;
        for (int i = 0; i < CsUsdcGov.Gov.MAX_DEPARTED; i++) {
            x.gov.departed.put(CsUsdcGov.Enc.encode(Keys.key(9, i)), MAX - i);
        }
        x.gov.folded = Integer.MAX_VALUE;
        x.gov.foldedAt = MAX;
        for (int i = 0; i < CsUsdcGov.Gov.MAX_REIMB; i++) {
            x.gov.reimbAt.put("k".repeat(CsUsdcGov.GovParams.MAX_KEY) + i, MAX - i);
        }
        for (int i = 0; i < CsUsdcGov.Gov.MAX_SUBJECTS; i++) {
            String k = (i % 14 + 1) + ":" + "k".repeat(CsUsdcGov.GovParams.MAX_KEY - 8) + i;
            x.gov.seqs.put(k, MAX - i);
            x.gov.seqAt.put(k, MAX - i);
        }
        x.gov.floor = MAX;
        java.util.Arrays.fill(x.gov.vseq, MAX);
        x.gov.price = MAX;
        x.gov.priceAt = MAX;
        x.gov.raisedAt = MAX;
        x.gov.cap = MAX;
        x.gov.daily = MAX;
        java.util.Arrays.fill(x.gov.bandAt, MAX);
        for (CsUsdcGov.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        long[] v = {MAX};
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testGovWorstCase() {
        CsUsdcGov x = worstCase();
        // every structure has an explicit bound, asserted here
        Check.eq(48, CsUsdcGov.Gov.MAX_RECORDS);
        Check.eq(48, x.gov.props.size());
        Check.eq(16, x.gov.versions.size());
        Check.eq(16, CsUsdcGov.Gov.MAX_VERSIONS);
        Check.eq(256, CsUsdcGov.Gov.MAX_SUBJECTS);
        Check.eq(256, x.gov.seqs.size());
        Check.eq(256, x.gov.seqAt.size());
        Check.eq(15, x.gov.vseq.length);
        Check.eq(4, CsUsdcGov.Gov.MAX_LISTS);
        Check.eq(64, CsUsdcGov.Gov.MAX_SLASHES);
        Check.eq(64, x.gov.slashes.size());
        Check.eq(256, CsUsdcGov.Gov.MAX_TOMBSTONES);
        Check.eq(256, x.gov.slashEvicted.size());
        Check.eq(64, CsUsdcGov.Gov.MAX_DEPARTED);
        Check.eq(64, x.gov.departed.size());
        Check.eq(64, CsUsdcGov.Gov.MAX_REIMB);
        Check.eq(64, x.gov.reimbAt.size());
        Check.eq(10, x.ends.length);
        Check.eq(64, x.core.copy.n());
        for (CsUsdcGov.Gov.Prop p : x.gov.props.values()) {
            Check.isTrue(p.yes.length / 32 + p.no.length / 32 <= 64);
        }
        BudgetSupport.part("records (48: 32 open with 64 votes each, 4 reserve lists, 64-id void values)", x.gov.props);
        BudgetSupport.part("subjects (256), versions (16), vault seqs, band parameters", new Object[] {x.gov.seqs, x.gov.seqAt, x.gov.versions, x.gov.vseq, x.gov.band, x.gov.bandAt});
        BudgetSupport.part("slash records (64) and the tombstones (256 ids)", new Object[] {x.gov.slashes, x.gov.slashEvicted, x.gov.reimbAt, x.gov.departed});
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("channel ends (10) and snapshots", new Object[] {x.ends, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcGov", size, 200_000);
    }

    /** The lazy budget of a call is one Budget of at most 50 updates, taken only in begin(): Gov has no loop over its records that charges more. */
    static void testBudgetIsOneOfFifty() {
        Check.eq(50, CsUsdcGov.Core.MAX_LAZY);
        CsUsdcGov.Budget b = new CsUsdcGov().core.budget();
        for (int i = 0; i < 50; i++) {
            Check.isTrue(b.take());
        }
        Check.isTrue(!b.take());
    }
}
