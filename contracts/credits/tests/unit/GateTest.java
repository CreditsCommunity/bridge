import java.util.TreeMap;

/**
 * The complete state matrix (Task 17; spec §5.12, both tables). The expected table below was
 * written from the spec text, cell by cell, not copied from Gate.row, then compared with
 * Gate.check in every state. Columns:
 *
 *   B  Bootstrap         A  AwaitingVault      N  Normal            P  Paused (single level)
 *   F  Full pause        K  Blocked            M  Blocked + migration
 *   KP Blocked + paused  MP Blocked + migration + paused
 *
 * 'y' open, 'n' closed. A closed cell answers the prefix of the first rule that refuses it: the
 * lifecycle state (`state`: closed before Normal, or "—" in the Normal table), then the block
 * (`blocked`: open in Normal, closed while blocked), then the pause (`paused`).
 */
final class GateTest {

    static final long T0 = 1_700_000_000_000L;
    static final String COLS = "BANPFKM";

    /** method → its §5.12 row over B A N P F K M (the combined columns are derived). */
    static final TreeMap<Integer, String> SPEC = new TreeMap<>();
    /** method → where the row comes from (§5.12 unless stated). */
    static final TreeMap<Integer, String> SOURCE = new TreeMap<>();

    static void row(int m, String cells, String source) {
        if (cells.length() != COLS.length() || SPEC.put(m, cells) != null) {
            throw new AssertionError("bad table row " + m);
        }
        SOURCE.put(m, source);
    }

    static {
        //                                           B A N P F K M
        // Bootstrap table: "everything else: no"; Normal table as written.
        row(CsUsdcBridge.M_TRANSFER,                "nnyyyyy", "§5.12 transfer (Bootstrap: everything else no)");
        row(CsUsdcBridge.M_TRANSFER_FROM,           "nnyyyyy", "§5.12 transferFrom");
        row(CsUsdcBridge.M_APPROVE,                 "nnyyyyy", "§5.12 approve");
        row(CsUsdcBridge.M_APPROVE_MINT,            "nnynnyy", "§5.12 approveMint (blocked: ids < blockDepositLimit, in the method)");
        row(CsUsdcBridge.M_BURN_FOR_EVM,            "nnyynyy", "§5.12 burnForEvm (paused: net < delayThreshold, in the method; none in a full pause)");
        row(CsUsdcBridge.M_MIGRATE,                 "nnnnnny", "§5.12 migrate: — / no / — / yes");
        row(CsUsdcBridge.M_DELIVER_CS,              "yyyyyyy", "§5.12 deliverCs");
        row(CsUsdcBridge.M_CLAIM_CS,                "yyyyyyy", "§5.12 claimCs");
        row(CsUsdcBridge.M_SET_RETURN,              "yyyyyyy", "§5.12 setReturnAddress");
        row(CsUsdcBridge.M_SET_RELAYER_RETURN,      "yyyyyyy", "§5.12 setRelayerReturn");
        row(CsUsdcBridge.M_PAYABLE_ORDER,           "nnynnnn", "§5.12 payable ask/sell");
        row(CsUsdcBridge.M_PLACE_BID,               "nnynnnn", "§5.12 placeBid");
        row(CsUsdcBridge.M_BUY,                     "nnynnnn", "§5.12 buy");
        row(CsUsdcBridge.M_PAYABLE_BOND,            "ynynnnn", "§5.12 payable bond (Bootstrap yes, AwaitingVault no)");
        row(CsUsdcBridge.M_APPLY_RELAYER,           "ynynnnn", "§5.12 applyRelayer");
        row(CsUsdcBridge.M_ACTIVATE,                "nnynnnn", "§5.12 activate");
        row(CsUsdcBridge.M_VOTE_APPLICATION,        "nnyyynn", "§5.12 voteApplication (paused yes: the clock stops)");
        row(CsUsdcBridge.M_REGISTER_VOTER,          "yyyyyyy", "§5.12 registerVoter");
        row(CsUsdcBridge.M_CANCEL_APPLICATION,      "yyyyyyy", "§5.12 cancelApplication (7 days / status in the method)");
        row(CsUsdcBridge.M_APPEAL,                  "nnyyyyy", "§5.12 appeal");
        row(CsUsdcBridge.M_CANCEL_ORDER,            "nnyyyyy", "§5.12 cancelAsk, cancelBid");
        row(CsUsdcBridge.M_LEAVE,                   "nyynnyy", "§5.12 leave (AwaitingVault yes, N7)");
        row(CsUsdcBridge.M_WITHDRAW_BOND,           "nyynnyy", "§5.12 withdrawBond (blocked: the end-of-life rule, in the method)");
        row(CsUsdcBridge.M_PROVE_FALSE,             "nnyyyyy", "§5.12 proveFalseSignature (— before the vault)");
        row(CsUsdcBridge.M_ATTEST,                  "yyyyyyy", "§5.12 attest (kinds per state in the method)");
        row(CsUsdcBridge.M_SUBMIT_DIGEST,           "nnyyyyy", "§5.12 submitDigest");
        row(CsUsdcBridge.M_UPDATE_STATUS,           "nnyyyyy", "§5.12 updateStatus");
        row(CsUsdcBridge.M_PROPOSE,                 "nnyyyyy", "§5.12 propose");
        row(CsUsdcBridge.M_VOTE,                    "nnyyyyy", "§5.12 vote");
        row(CsUsdcBridge.M_EXECUTE,                 "nnyyyyy", "§5.12 execute (paused: only risk-lowering kinds, in Gov)");
        row(CsUsdcBridge.M_BUYBACK_TICK,            "nnynnnn", "§5.12 buybackTick");
        row(CsUsdcBridge.M_CLOSE_EPOCH,             "nnyyyyy", "§5.12 closeEpoch");
        row(CsUsdcBridge.M_PAUSE,                   "nnyyyyy", "§5.12 pause");
        row(CsUsdcBridge.M_APPROVE_UNPAUSE,         "nnyyyyy", "§5.12 approveUnpause");
        row(CsUsdcBridge.M_ACTIVATE_BOOTSTRAP,      "ynnnnnn", "§5.12 activateBootstrap (Bootstrap only)");
        // Not in §5.12: their own source
        row(CsUsdcBridge.M_SET_SIGNATURE_URL,       "yyyyyyy", "§5.4 setSignatureUrl, immediate: like setRelayerReturn");
        row(CsUsdcBridge.M_ROTATE_SIGNER,           "nnyyyyy", "§5.4 rotateSigner: a signer set exists only from Normal");
        row(CsUsdcBridge.M_CLAIM_ORDER,             "nnyyyyy", "claimOrder (Task 12 ruling b): like cancelBid");
        row(CsUsdcBridge.M_WITHDRAW_BOND_DEPOSIT,   "yyynnyy", "plan Decision 7: any state, not while paused (C1)");
        row(CsUsdcBridge.M_RELEASE_EXCESS,          "nnynnyy", "§5.4 releaseExcessBond (D21): not while paused");
    }

    /**
     * The cells where Gate differs from the spec text on purpose (reviewed; the README lists them).
     * Each is a method that can do nothing before Normal (no csUSDC, no order, no bond to release
     * in a way the spec forbids), so the difference is only the error prefix:
     *  - transfer/transferFrom/approve in Bootstrap and AwaitingVault: open (no balance exists before
     *    the first mint, so they fail with `amount`/`state` in the method; the token standard's calls stay open);
     *  - cancelAsk/cancelBid/claimOrder before Normal: open (no order exists before Normal);
     *  - withdrawBond in Bootstrap: open (N7: a founder that left in AwaitingVault after the state went
     *    back to Bootstrap withdraws 7 days later; Task 8 SPEC-AMEND).
     */
    static final String[][] DEVIATIONS = {
        {"" + CsUsdcBridge.M_TRANSFER, "B"}, {"" + CsUsdcBridge.M_TRANSFER, "A"},
        {"" + CsUsdcBridge.M_TRANSFER_FROM, "B"}, {"" + CsUsdcBridge.M_TRANSFER_FROM, "A"},
        {"" + CsUsdcBridge.M_APPROVE, "B"}, {"" + CsUsdcBridge.M_APPROVE, "A"},
        {"" + CsUsdcBridge.M_CANCEL_ORDER, "B"}, {"" + CsUsdcBridge.M_CANCEL_ORDER, "A"},
        {"" + CsUsdcBridge.M_CLAIM_ORDER, "B"}, {"" + CsUsdcBridge.M_CLAIM_ORDER, "A"},
        {"" + CsUsdcBridge.M_WITHDRAW_BOND, "B"},
    };

    static boolean deviation(int m, char col) {
        for (String[] d : DEVIATIONS) {
            if (Integer.parseInt(d[0]) == m && d[1].charAt(0) == col) {
                return true;
            }
        }
        return false;
    }

    /** A Life and PauseState in the given column (combined columns: "KP", "MP"). */
    static Object[] state(String col) {
        CsUsdcBridge.Life life = new CsUsdcBridge.Life(T0);
        CsUsdcBridge.PauseState p = new CsUsdcBridge.PauseState();
        if (col.equals("B")) {
            return new Object[]{life, p};
        }
        if (col.equals("A")) {
            life.state = CsUsdcBridge.ST_AWAITING;
            return new Object[]{life, p};
        }
        life.state = CsUsdcBridge.ST_NORMAL;
        if (col.contains("P") || col.equals("F")) {
            p.on = true;
        }
        if (col.equals("F")) {
            p.fullUntil = T0 + 1;
        }
        if (col.startsWith("K") || col.startsWith("M")) {
            life.blocked = true;
            life.blockedAt = T0;
        }
        if (col.startsWith("M")) {
            life.migrationAt = T0;
            life.migrationVault = "0x" + "22".repeat(20);
            life.migrationCredits = Keys.wallet(50, 1);
        }
        return new Object[]{life, p};
    }

    /** null = open, else the expected prefix, from the spec table alone. */
    static String expected(int m, String col) {
        String cells = SPEC.get(m);
        char c = col.charAt(0);
        boolean normalOpen = cells.charAt(COLS.indexOf('N')) == 'y';
        boolean open = cells.charAt(COLS.indexOf(c)) == 'y' || deviation(m, c);
        if (col.length() == 2) {                    // blocked (+ migration) and paused
            if (!open) {
                return normalOpen ? "blocked" : "state";
            }
            return cells.charAt(COLS.indexOf('P')) == 'y' ? null : "paused";
        }
        if (open) {
            return null;
        }
        switch (c) {
            case 'B':
            case 'A':
            case 'N':
                return "state";
            case 'P':
            case 'F':
                return normalOpen ? "paused" : "state";
            default:
                return normalOpen ? "blocked" : "state";
        }
    }

    /** Every method of §5.12 (and the others) in every state: Gate.check against the table above. */
    static void testMatrix() {
        String[] cols = {"B", "A", "N", "P", "F", "K", "M", "KP", "MP"};
        StringBuilder bad = new StringBuilder();
        int cells = 0;
        for (int m : SPEC.keySet()) {
            for (String col : cols) {
                Object[] s = state(col);
                CsUsdcBridge.Life life = (CsUsdcBridge.Life) s[0];
                CsUsdcBridge.PauseState p = (CsUsdcBridge.PauseState) s[1];
                String want = expected(m, col);
                String got = null;
                try {
                    CsUsdcBridge.Gate.check(m, life, p, T0);
                } catch (IllegalStateException e) {
                    String msg = e.getMessage();
                    got = msg.substring(0, msg.indexOf(':'));
                }
                cells++;
                if (want == null ? got != null : !want.equals(got)) {
                    bad.append("\n  method ").append(m).append(" (").append(SOURCE.get(m)).append(") in ").append(col)
                            .append(": spec ").append(want == null ? "open" : want).append(", Gate ")
                            .append(got == null ? "open" : got);
                }
            }
        }
        Check.isTrue(bad.length() == 0, "Gate differs from §5.12:" + bad);
        Check.eq(SPEC.size() * cols.length, cells);
    }

    /** Every method id has a row here and in Gate: nothing is left to the default (closed). */
    static void testEveryMethodCovered() {
        for (int m = 0; m <= CsUsdcBridge.M_MIGRATE; m++) {
            Check.isTrue(SPEC.containsKey(m), "method " + m + " has no row in the spec table");
            Check.isTrue(CsUsdcBridge.Gate.row(m) != 0, "method " + m + " has no row in Gate");
        }
    }

    /** The deviations are exactly the cells where the spec says no and Gate opens: none is stale. */
    static void testDeviationsAreReal() {
        for (String[] d : DEVIATIONS) {
            int m = Integer.parseInt(d[0]);
            Check.eq('n', SPEC.get(m).charAt(COLS.indexOf(d[1].charAt(0))));
            Object[] s = state(d[1]);
            CsUsdcBridge.Gate.check(m, (CsUsdcBridge.Life) s[0], (CsUsdcBridge.PauseState) s[1], T0);
        }
    }
}
