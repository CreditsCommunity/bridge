/**
 * Token's whole state at its bounds (plan Task 15, S16; spec §5.11, target 1.2 MB): MAX_HOLDERS balances, 512
 * allowances, the full mint-order window, 1,024 open credit records plus 512 kept, a copy of 64 members and a full
 * genesis, the last 512 burn requests, 16 pending decisions with their subjects, the decisions window and late ring, the vault view, seven channel
 * ends and two snapshots; the credit records (65 B each since Task 17) and the buyback epoch fields are in the ledger
 * since Task 17 (N11). Task 18 adds the debits, the shortfalls (64 voided ids) and the migration target; Task 19 the pause and the flags;
 * revision 9.19 the parked balances: 8,192 roots and the rows of the last 4 buckets (spec §13.2: up to 1.55 MB).
 */
final class StateBudgetTest {

    static final long T0 = 1_700_000_000_000L;
    /** The worst state measured with parking (revision 9.19: 1,518,698 B), plus 2 %. */
    static final int TARGET = 1_549_072;

    static String members(int n) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < n; i++) {
            b.append(i == 0 ? "" : ",").append(String.format("0x%040x", i + 1)).append(':').append(Keys.wallet(2, i))
                    .append(':').append(String.format("0x%040x", i + 1000));
        }
        return b.toString();
    }

    static CsUsdcToken worstCase() {
        CsUsdcToken x = new CsUsdcToken();
        x.core.now(T0);
        x.core.state = CsUsdcToken.Core.ST_NORMAL;
        CsUsdcToken.GenesisData g = new CsUsdcToken.GenesisData();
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
        x.core.copy = new CsUsdcToken.Copy();
        x.core.copy.genesis(CsUsdcToken.Members.parse(members(64)), T0);
        // balances: MAX_HOLDERS entries (and EXCHANGE), each at the ledger bound's order of magnitude
        int cap = CsUsdcToken.Ledger.MAX_HOLDERS;
        byte[] bal = new byte[(cap + 1) * CsUsdcToken.Ledger.BAL];
        for (int i = 0; i < cap; i++) {
            System.arraycopy(Keys.key(5, i), 0, bal, (i + 1) * CsUsdcToken.Ledger.BAL, 32);
            CsUsdcToken.Recs.putLong(bal, (i + 1) * CsUsdcToken.Ledger.BAL + 32, Long.MAX_VALUE / 4 / cap);
        }
        x.ledger.bal = bal;
        x.ledger.allow = new byte[CsUsdcToken.Ledger.MAX_ALLOWANCES * CsUsdcToken.Ledger.ALW];
        java.util.Arrays.fill(x.ledger.allow, (byte) 0x7f);
        x.ledger.supply = Long.MAX_VALUE / 4;
        x.ledger.dust = Long.MAX_VALUE / 8;
        x.ledger.fund = Long.MAX_VALUE / 8;
        // the mint-order window: every id of the window applied but the first, so the watermark cannot move
        x.ledger.done.below = Long.MAX_VALUE / 2;
        for (long i = 1; i < CsUsdcToken.Done.WINDOW; i++) {
            x.ledger.done.add(Long.MAX_VALUE / 2 + i);
        }
        x.ledger.above = Long.MAX_VALUE / 2 + CsUsdcToken.Done.WINDOW;
        // the record hashes of the last 256 applied orders
        x.ledger.hashes = new byte[CsUsdcToken.Done.WINDOW * 32];
        java.util.Arrays.fill(x.ledger.hashes, (byte) 0x7f);
        // 1,024 open credit records and 512 settled ones kept
        for (int i = 0; i < CsUsdcToken.Ledger.MAX_OPEN + CsUsdcToken.Ledger.KEPT; i++) {
            byte[] r = new byte[CsUsdcToken.Ledger.CREDIT];
            java.util.Arrays.fill(r, (byte) 0x7f);
            x.ledger.recs.put(Long.MAX_VALUE / 2 - 4096 + 2L * i, r);
        }
        x.ledger.open = CsUsdcToken.Ledger.MAX_OPEN;
        x.ledger.nextCredit = Long.MAX_VALUE / 2;
        x.ledger.residuals = Long.MAX_VALUE / 4;
        // the buyback epoch, slot and slice (Task 17)
        x.ledger.epoch = Long.MAX_VALUE;
        x.ledger.slot = Long.MAX_VALUE;
        x.ledger.slice = Long.MAX_VALUE;
        // the last 512 burn requests in full (Task 16; no roots, revision 9.6)
        x.ledger.ring = new byte[CsUsdcToken.Ledger.KEPT * CsUsdcToken.Ledger.BURN];
        java.util.Arrays.fill(x.ledger.ring, (byte) 0x7f);
        x.ledger.nextBurn = Long.MAX_VALUE / 2;
        // 16 pending decisions and the subject table full
        for (int i = 0; i < CsUsdcToken.Decisions.MAX_PENDING; i++) {
            CsUsdcToken.Decisions.Pending p = new CsUsdcToken.Decisions.Pending();
            p.key = "k".repeat(CsUsdcToken.Decisions.MAX_KEY);
            p.value = "v".repeat(CsUsdcToken.Decisions.MAX_VALUE);
            p.kind = 13;
            p.proposalId = Long.MAX_VALUE - i;
            p.seq = Long.MAX_VALUE;
            p.executedAt = Long.MAX_VALUE;
            p.due = Long.MAX_VALUE;
            x.decisions.pending.add(p);
        }
        for (int i = 0; i < CsUsdcToken.Decisions.MAX_SUBJECTS; i++) {
            x.decisions.seqs.set("13:" + String.format("%080d", i), Long.MAX_VALUE);
        }
        x.decisionWin.below = Long.MAX_VALUE / 2;
        java.util.Arrays.fill(x.decisionWin.mask, -1L);
        java.util.Arrays.fill(x.late, Long.MAX_VALUE);
        x.view.hour = Long.MAX_VALUE;
        x.view.userUsdc = Long.MAX_VALUE;
        x.view.nextDepositId = Long.MAX_VALUE;
        x.view.cap = Long.MAX_VALUE;
        x.view.dailyCap = Long.MAX_VALUE;
        x.ledger.blocked = true;
        x.ledger.blockedAt = Long.MAX_VALUE;
        // the debits and shortfalls (Task 18): 64 voided ids, the counters, the migration target
        x.ledger.voided = new long[CsUsdcToken.Ledger.RANGE];
        java.util.Arrays.fill(x.ledger.voided, Long.MAX_VALUE);
        x.ledger.nextDebit = Long.MAX_VALUE;
        x.ledger.voids = Long.MAX_VALUE;
        x.ledger.paid = Long.MAX_VALUE;
        x.ledger.shortfalls = Long.MAX_VALUE;
        x.ledger.sfFrom = Long.MAX_VALUE;
        x.ledger.sfDebit = Long.MAX_VALUE;
        x.ledger.writtenOff = Long.MAX_VALUE;
        x.ledger.migrationToken = Keys.key(1, 11);
        x.ledger.migrationVault = new byte[20];
        x.ledger.migrationAt = Long.MAX_VALUE;
        // the 16 voidShortfall bindings (Task 19 carry), 80-character keys
        for (int i = 0; i < CsUsdcToken.Decisions.MAX_PENDING; i++) {
            x.ledger.bound.put(String.format("%080d", i), Long.MAX_VALUE);
        }
        // the pause (Task 19): an open full episode of 64 pausers, 64 approvers and 64 unfounded declarations, the
        // cooldown table at its 128 entries and 128 unfounded flags waiting, the flag table full
        CsUsdcToken.Pause p = x.pause;
        p.on = true;
        p.nonce = Long.MAX_VALUE;
        p.since = Long.MAX_VALUE;
        p.fullUntil = Long.MAX_VALUE;
        p.by = CsUsdcToken.Enc.of(Keys.key(2, 0));
        p.second = CsUsdcToken.Enc.of(Keys.key(2, 1));
        for (int i = 0; i < 64; i++) {
            String w = CsUsdcToken.Enc.of(Keys.key(2, i));
            p.pausers.add(w);
            p.approvers.add(w);
            p.unfounded.add(w);
        }
        for (int i = 0; i < CsUsdcToken.Pause.MAX_UNTIL; i++) {
            String w = CsUsdcToken.Enc.of(Keys.key(6, i));
            p.until.put(w, Long.MAX_VALUE);
            p.flagged.put(w, new long[] {Long.MAX_VALUE, 1});
        }
        for (int i = 0; i < CsUsdcToken.Flags.MAX; i++) {
            x.flags.set(Keys.key(6, i), CsUsdcToken.Pause.REASON, true, Long.MAX_VALUE - i);
        }
        x.flags.seq = Long.MAX_VALUE - 1000;
        for (CsUsdcToken.Chan c : x.ends) {
            c.add("9223372036854775807", Keys.key(8, 1));
        }
        // parking (revision 9.19): every bucket made, the rows of the last 4 kept
        x.ledger.parkRoots = new byte[CsUsdcToken.Ledger.MAX_BUCKETS * 32];
        java.util.Arrays.fill(x.ledger.parkRoots, (byte) 0x7f);
        x.ledger.parkRows = new byte[CsUsdcToken.Ledger.PARK_KEPT * CsUsdcToken.Ledger.PARK * CsUsdcToken.Ledger.BAL];
        java.util.Arrays.fill(x.ledger.parkRows, (byte) 0x7f);
        x.ledger.parked = Long.MAX_VALUE / 8;
        long[] v = new long[7];
        java.util.Arrays.fill(v, Long.MAX_VALUE);
        x.snap.take(T0, v, x.ends);
        x.snap.take(T0 + 3_600_000L, v, x.ends);
        return x;
    }

    static void testTokenWorstCase() {
        CsUsdcToken x = worstCase();
        Check.eq(CsUsdcToken.Ledger.MAX_HOLDERS, x.ledger.holders());   // EXCHANGE is not a holder (Task 16)
        Check.eq(CsUsdcToken.Decisions.MAX_SUBJECTS, x.decisions.seqs.last.size());
        BudgetSupport.part("core (genesis, copy of 64)", x.core);
        BudgetSupport.part("balances (" + CsUsdcToken.Ledger.MAX_HOLDERS + " and EXCHANGE)", x.ledger.bal);
        BudgetSupport.part("mint-order window", x.ledger.done);
        BudgetSupport.part("applied order hashes (256)", x.ledger.hashes);
        BudgetSupport.part("allowances (512)", x.ledger.allow);
        BudgetSupport.part("credit records (1,024 open, 512 kept)", x.ledger.recs);
        BudgetSupport.part("burn requests (512)", x.ledger.ring);
        BudgetSupport.part("voided debit ids (64)", x.ledger.voided);
        BudgetSupport.part("decisions (16 pending, 256 subjects), window, late ring", new Object[] {x.decisions,
            x.decisionWin, x.late});
        BudgetSupport.part("voidShortfall bindings (16)", x.ledger.bound);
        BudgetSupport.part("pause (64 pausers, 128 cooldowns and waiting flags)", x.pause);
        BudgetSupport.part("flags.token (128)", x.flags);
        BudgetSupport.part("parked roots (8,192) and rows (4 lists)", new Object[] {x.ledger.parkRoots, x.ledger.parkRows});
        BudgetSupport.part("vault view", x.view);
        BudgetSupport.part("channel ends (7) and snapshots", new Object[] {x.ends, x.snap});
        int size = BudgetSupport.serializedSize(x);
        BudgetSupport.assertBudget("CsUsdcToken", size, TARGET);
        // MAX_HOLDERS is the largest multiple of 500 at or below 1.2 MB without the parked balances (Q4)
        x.ledger.parkRoots = CsUsdcToken.Recs.EMPTY;
        x.ledger.parkRows = CsUsdcToken.Recs.EMPTY;
        int ledger = BudgetSupport.serializedSize(x);
        Check.isTrue(ledger <= 1_200 * 1024, "without parking " + ledger);
        Check.eq(0, CsUsdcToken.Ledger.MAX_HOLDERS % 500);
        Check.isTrue(ledger + 500L * CsUsdcToken.Ledger.BAL > 1_200 * 1024, "next multiple of 500 exceeds 1.2 MB");
    }

    /** The contract's Cert.TYPES carries what it receives and emits (Task 6b carry; Burn and RelayerFlag from 16, 19). */
    static void testTypesCoverReceivedAndEmitted() {
        TypesCheck.covers(CsUsdcToken.Cert.TYPES, new String[] {"VaultView", "MintOrder", "ExchangeDebits", "Decision"},
                new String[] {"Burn", "ExchangeCredit", "RelayerFlag"});
    }

    /** Task 7 carry: every block target answers a risk class for the block, never -1 (Token's other kinds: DebitsTest). */
    static void testBlockTargetAnswersRiskClass() {
        CsUsdcToken x = new CsUsdcToken();
        CsUsdcToken.Ledger t = x.ledger;
        Check.eq(CsUsdcToken.Decisions.RISK_NOW, t.risk(9, "", ""));
        Check.eq(-1, t.risk(11, "", ""));            // conflict targets Mint
        Check.eq(-1, t.risk(8, "", ""));             // bond targets Bonds
        Check.eq(4, t.threshold(9, "", 7));
        t.apply(9, "", "", 3, 1234L, 5678L);
        Check.isTrue(x.ledger.blocked, "blocked");
        Check.eq(1234L, x.ledger.blockedAt);
        t.apply(9, "", "", 4, 9999L, 9999L);         // a second block keeps the first blockedAt
        Check.eq(1234L, x.ledger.blockedAt);
    }
}
