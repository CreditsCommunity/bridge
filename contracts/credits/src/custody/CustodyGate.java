//! module: CustodyGate
//! requires: Err
    /**
     * Custody's rows of the state matrix (spec §5.12). Columns: Unlinked (before the genesis) and Normal. Custody has no
     * pause and no `block`, so there is no paused or blocked column: every method that needs the copy is open in Normal
     * in every state. relay is open before the genesis (it accepts only Genesis then, in the contract); the proof (Task
     * 23) needs Normal. A closed column throws `state`.
     */
    static final class CustodyGate {
        static final int M_RELAY = 0, M_PROVE = 1;

        private CustodyGate() {
        }

        static void check(int method, boolean linked) {
            if (!linked && method != M_RELAY) {
                throw Err.err("state", "closed");
            }
        }
    }
