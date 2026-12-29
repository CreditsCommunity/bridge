//! module: MintGate
//! requires: Err
    /**
     * Mint's rows of the state matrix (spec §5.12): Unlinked before the genesis, then Normal. Mint has no pause; its
     * `mismatch` and the block are checked where they apply. relay is open in every state (it accepts only Genesis
     * before Normal, in the contract); mint and reportMintSigs need Normal (`state` otherwise).
     */
    static final class MintGate {
        static final int M_RELAY = 0, M_MINT = 1, M_REPORT = 2;

        private MintGate() {
        }

        static void check(int method, boolean linked) {
            if (!linked && method != M_RELAY) {
                throw Err.err("state", "closed");
            }
        }
    }
