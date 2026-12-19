//! module: TallyGate
//! requires: Err
    /**
     * Tally's rows of the state matrix (spec §5.12). Tally is Unlinked before the genesis, then Normal; `blocked` is a flag
     * on Normal (set by a `block` Decision, Task 31). It has no pause. Before Normal only `registerVoter` and `relay` are
     * open (relay accepts only Genesis in the contract); in Normal every method is open (`submitVoters`, `submitDigest`) except `voteApplication`, which a
     * block closes (`blocked`). A closed column throws `state`. Getters and `payable` (always a throw) are not gated here.
     */
    static final class TallyGate {
        static final int M_RELAY = 0, M_REGISTER = 1, M_SUBMIT_VOTERS = 2, M_VOTE = 3, M_DIGEST = 4;
        /** Open before Normal: relay and registerVoter. */
        private static final int OPEN_UNLINKED = 1 << M_RELAY | 1 << M_REGISTER;

        private TallyGate() {
        }

        static void check(int method, boolean linked, boolean blocked) {
            if (!linked && (OPEN_UNLINKED >> method & 1) == 0) {
                throw Err.err("state", "closed");
            }
            if (blocked && method == M_VOTE) {
                throw Err.err("blocked", "closed");
            }
        }
    }
