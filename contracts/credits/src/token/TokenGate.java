//! module: TokenGate
//! requires: Err
    /**
     * Token's rows of the state matrix (spec §5.12): Unlinked before the genesis, then Normal, with the block on top
     * (the two pause levels come with Task 19). OPEN: open before the genesis (relay, which accepts only Genesis
     * there); NOT_BLOCKED: closed by the block (toExchange). Every other method needs the genesis (`state`).
     */
    static final class Gate {
        static final int OPEN = 1;
        static final int NOT_BLOCKED = 2;

        private Gate() {
        }

        static void check(int row, boolean linked, boolean blocked) {
            if (!linked && (row & OPEN) == 0) {
                throw Err.err("state", "closed");
            }
            if (blocked && (row & NOT_BLOCKED) != 0) {
                throw Err.err("blocked", "closed");
            }
        }
    }
