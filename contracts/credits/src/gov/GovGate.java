//! module: GovGate
//! requires: Err
    /**
     * Gov's rows of the state matrix (spec §5.12). Gov is Unlinked before its genesis, then Normal; it has no pause and its
     * own block flag closes nothing (`propose`, `vote`, `execute` and `attachReserveList` are open "Blocked" too). Before
     * Normal only `relay` (of the Genesis) is open; a closed column throws `state`. Getters and `payable` (always a throw) are
     * not gated here.
     */
    static final class GovGate {
        static final int M_RELAY = 0, M_PROPOSE = 1, M_VOTE = 2, M_EXECUTE = 3, M_ATTACH = 4;

        private GovGate() {
        }

        static void check(int method, boolean linked) {
            if (!linked && method != M_RELAY) {
                throw Err.err("state", "closed");
            }
        }
    }
