//! module: RegistryGate
//! requires: Err
    /**
     * Registry's rows of the state matrix (spec §5.12). Registry goes Bootstrap, AwaitingVault, Normal (Core.ST_*); there
     * is no pause. `blocked` is a flag on Normal: `applyRelayer` and `activate` close (`blocked`), the rest stays open.
     * A closed column throws `state`. relay, `post` and the getters are open in every state (the contract decides what
     * `relay` accepts); `payable` always throws.
     */
    static final class RegistryGate {
        static final int M_APPLY = 0, M_CANCEL = 1, M_URL = 2, M_RETURN = 3, M_ROTATE = 4, M_LEAVE = 5, M_RELAY = 6,
            M_ACTIVATE = 7, M_ACTIVATE_BOOT = 8, M_UPDATE = 9, M_POST = 10;
        /** Open columns per method: bit 1 Bootstrap, 2 AwaitingVault, 4 Normal. */
        private static final int[] OPEN = {1 | 4, 7, 7, 7, 4, 2 | 4, 7, 4, 1, 4, 7};

        private RegistryGate() {
        }

        static void check(int method, int state, boolean blocked) {
            if ((OPEN[method] >> (state - 1) & 1) == 0) {
                throw Err.err("state", "closed");
            }
            if (blocked && (method == M_APPLY || method == M_ACTIVATE)) {
                throw Err.err("blocked", "closed");
            }
        }
    }
