//! module: Orders
//! requires: Cert Err Ledger
    /**
     * The applied mint orders (spec §5.5.3; plan Decision 24): mintedBelow (the watermark of Done) and mintedAbove (the
     * highest applied depositId + 1) over a window of 256 depositIds, no strict order (N1). An order at or beyond
     * mintedBelow + 256 is refused `limit`, never `done`, and is not recorded (review H-3), so getCertDone answers
     * `none` and the relayers send it again once the window has moved. The hard caps of step 3 (`cap`, `address`).
     */
    static final class Orders implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        /** 1,000,000 USDC, the vault's MAX_CAP (spec §11). */
        static final long MAX_DEPOSIT = 1_000_000_000_000L;
        /** 2 csUSDC: the bridge fee's hard cap of 1 plus 1 % of CONVERSION_MAX_HARD. */
        static final long MAX_ORDER_FEE = 2_000_000L;
        static final long CONVERSION_MAX_HARD = 100_000_000L;
        final Done done = new Done();
        long above;

        /**
         * Checks order depositId with its net, fee and conversion and its to (before any change): applied `done`;
         * at or beyond the window `limit`; the hard caps `cap`; to EXCHANGE (zero) `address`. Then records it.
         */
        void apply(long id, byte[] to, long net, long fee, long conv) {
            if (done.has(id)) {
                throw Err.err("done", "order");
            }
            if (id - done.below >= Done.WINDOW) {
                throw Err.err("limit", "window");
            }
            if (fee > MAX_ORDER_FEE || conv > CONVERSION_MAX_HARD || net > MAX_DEPOSIT || net + fee + conv > MAX_DEPOSIT
                    || net + fee + conv == 0) {
                throw Err.err("cap", "order");
            }
            if (Arrays.equals(to, Ledger.EXCHANGE)) {
                throw Err.err("address", "to");
            }
            done.add(id);
            above = Math.max(above, id + 1);
        }

        /** getOrdersApplied: mintedBelow|mintedAbove. */
        String text() {
            return done.below + "|" + above;
        }
    }
