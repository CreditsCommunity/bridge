/**
 * Token's credit records (plan Task 17, Decision 11; spec §5.5.1 `credits`, §5.5.2, R1, P3): ids from 0, the residual
 * and its settlement (Task 18 calls settle), the open count and the backing counter, the swap fee of toExchange and the
 * R1 room (8 per wallet, the last 256 for wallets with no open credit, 1,024 in all; kinds 1 and 2 are not checked).
 */
final class CreditsTest {

    static final byte[] A = Keys.key(1, 0);
    static final byte[] B = Keys.key(1, 1);

    static void testResidualAndSettle() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq(0L, l.open(0, A, 5_000_000L, 70_000L, 1_000L));
        Check.eq(1L, l.open(2, CsUsdcToken.Ledger.EXCHANGE, 10_000L, 0L, 2_000L));
        Check.eq(2, l.openCount());
        Check.eq(5_010_000L, l.residuals);
        Check.eq(5_000_000L, l.residual(0));
        Check.isTrue(l.open(0L) && l.open(1L), "both open");
        Check.isTrue(!l.open(2L), "never recorded");
        Check.eq(0L, l.residual(2));
        l.settle(0L, 1_000_000L);
        Check.eq(4_000_000L, l.residual(0));
        Check.eq(4_010_000L, l.residuals);
        Check.eq(2, l.openCount());
        l.settle(0L, 4_000_000L);
        Check.isTrue(!l.open(0L), "settled at residual 0");
        Check.eq(1, l.openCount());
        Check.eq(10_000L, l.residuals);
        // the record as created: the fields keep the amount, the text shows the residual
        Check.eq("0|0|" + hex(A) + "|5000000|70000|1000|0", l.creditText(0));
        Check.eq("0|0|" + hex(A) + "|5000000|70000", l.creditFields(0));
        Check.eq("1|2|0x" + "00".repeat(32) + "|10000|0|2000|10000", l.creditText(1));
        Check.eq(CsUsdcToken.Ledger.CREDIT, l.recs.get(0L).length);
        Check.eq(65, CsUsdcToken.Ledger.CREDIT);       // kind byte ‖ wallet32 ‖ amount ‖ price ‖ time ‖ residual
    }

    /** Task 17 review: settle(id, u) throws `state` unless id is open and u ≤ its residual, before any change. */
    static void testSettleGuard() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.open(0, A, 5_000_000L, 0L, 0L);
        Check.throwsPrefix("state", () -> l.settle(0L, 5_000_001L));      // above the residual
        Check.throwsPrefix("state", () -> l.settle(1L, 1L));              // never recorded
        Check.eq(5_000_000L, l.residual(0));
        Check.eq(5_000_000L, l.residuals);
        l.settle(0L, 5_000_000L);
        Check.throwsPrefix("state", () -> l.settle(0L, 1L));              // settled
        Check.eq(0, l.openCount());
        Check.eq(0L, l.residuals);
    }

    /** R1 (Decision 11): 8 open per wallet; from 768 open only wallets with none; 1,024 for everyone. */
    static void testRoom() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        for (int i = 0; i < 8; i++) {
            l.room(A);
            l.open(0, A, 1L, 0L, 0L);
        }
        Check.eq("limit: open credits", Check.throwsPrefix("limit", () -> l.room(A)));
        l.settle(3L, 1L);
        l.room(A);                                   // a settled credit frees the wallet's place
        l.open(1, A, 1L, 0L, 0L);                    // any kind naming the wallet counts
        Check.throwsPrefix("limit", () -> l.room(A));
        while (l.openCount() < CsUsdcToken.Ledger.MAX_OPEN - CsUsdcToken.Ledger.RESERVED - 1) {
            l.open(1, Keys.key(2, l.openCount()), 1L, 0L, 0L);
        }
        l.open(0, B, 1L, 0L, 0L);                    // 767 open before it
        Check.eq(768, l.openCount());
        Check.throwsPrefix("limit", () -> l.room(B));
        l.room(Keys.key(3, 0));
        while (!l.full()) {
            l.open(2, CsUsdcToken.Ledger.EXCHANGE, 1L, 0L, 0L);
        }
        Check.throwsPrefix("limit", () -> l.room(Keys.key(3, 0)));
    }

    /** R1/P2: max(swapFee × amount rounded up, 0.05) on the whole amount; no overflow at the ledger bound. */
    static void testSwapFee() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq(50_000L, l.swapFee(1_000_000L));
        Check.eq(50_000L, l.swapFee(50_000_000L));
        Check.eq(50_001L, l.swapFee(50_000_001L));
        Check.eq(100_000L, l.swapFee(100_000_000L));
        l.swapFeePpm = 10_000L;                      // the 1 % hard cap
        Check.eq((CsUsdcToken.Ledger.BOUND - 1) / 100 + 1, l.swapFee(CsUsdcToken.Ledger.BOUND - 1));
    }

    static String hex(byte[] b) {
        StringBuilder s = new StringBuilder("0x");
        for (byte x : b) {
            s.append(String.format("%02x", x & 0xff));
        }
        return s.toString();
    }
}
