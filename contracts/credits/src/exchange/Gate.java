//! module: Gate
//! requires: Err
    /**
     * Exchange's rows of the state matrix (spec §5.12): Unlinked before the genesis, then Normal. Exchange has
     * no pause and no block (it receives no Decision): an ask is open while Token is blocked (§5.7.3). relay,
     * deliverCs and claimCs are open in every state (relay accepts only Genesis before Normal, in the
     * contract); payable ask and cancelAsk need Normal (`state` otherwise).
     */
    static final class Gate {
        static final int M_RELAY = 0, M_ASK = 1, M_CANCEL = 2, M_DELIVER = 3, M_CLAIM = 4;
        /** Per method: open before the genesis. */
        static final boolean[] UNLINKED = {true, false, false, true, true};

        private Gate() {
        }

        static void check(int method, boolean linked) {
            if (!linked && !UNLINKED[method]) {
                throw Err.err("state", "closed");
            }
        }
    }
