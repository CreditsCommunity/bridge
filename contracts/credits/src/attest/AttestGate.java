//! module: AttestGate
//! requires: Err
    /**
     * Attest's rows of the state matrix (spec §5.12): Unlinked before the genesis, then Normal. Attest has no pause and
     * no block gate yet (Task 28 adds the `block` decision). relay is open in every
     * state (it accepts only Genesis before Normal, in the contract); `attest` needs Normal (`state` otherwise).
     */
    static final class AttestGate {
        static final int M_RELAY = 0, M_ATTEST = 1;

        private AttestGate() {
        }

        static void check(int method, boolean linked) {
            if (!linked && method != M_RELAY) {
                throw Err.err("state", "closed");
            }
        }
    }
