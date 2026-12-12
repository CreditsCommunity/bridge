//! module: BondGate
//! requires: Err
    /**
     * Bonds' rows of the state matrix (spec §5.12; a per-contract name, Task 9 ruling): Unlinked before the
     * genesis, then Normal, with the block on top. Bonds has no pause. Getters and relay are open in every state
     * (relay accepts only Genesis before Normal, in the contract). A closed column throws `state`, a Normal
     * method closed by the block `blocked`. LAZY marks the methods that emit nothing themselves and are not relay:
     * only they run the lazy emission of a Rejected bond (one emitted transfer per call).
     */
    static final class BondGate {
        static final int UNLINKED = 1;
        static final int NOT_BLOCKED = 2;
        static final int LAZY = 4;
        static final int M_RELAY = 0;
        static final int M_BOND = 1;
        static final int M_BIND = 2;
        static final int M_BIND_UPDATE = 3;
        static final int M_LOCK = 4;
        static final int M_LEAVE = 5;
        static final int M_WITHDRAW_DEPOSIT = 6;
        static final int M_WITHDRAW_BOND = 7;
        static final int M_RELEASE_EXCESS = 8;
        static final int M_SLASH_UNBOUND = 9;
        static final int M_APPEAL = 10;
        static final int M_RETURN_SLASH = 11;
        static final int M_PAY_RESERVE = 12;
        /** Per method, the bits above. */
        static final int[] ROWS = {
            UNLINKED,                           // relay
            UNLINKED | NOT_BLOCKED,             // payable bond
            UNLINKED | NOT_BLOCKED | LAZY,      // bindBond
            UNLINKED | LAZY,                    // bindUpdate
            LAZY,                               // lockBond
            LAZY,                               // leaveBond
            UNLINKED,                           // withdrawBondDeposit
            UNLINKED,                           // withdrawBond
            0,                                  // releaseExcessBond
            LAZY,                               // slashUnbound
            LAZY,                               // appeal
            0,                                  // returnSlash
            0,                                  // payReserve
        };

        private BondGate() {
        }

        static void check(int method, boolean linked, boolean blocked) {
            int row = ROWS[method];
            if (!linked && (row & UNLINKED) == 0) {
                throw Err.err("state", "closed");
            }
            if (blocked && (row & NOT_BLOCKED) != 0) {
                throw Err.err("blocked", "closed");
            }
        }

        static boolean lazy(int method) {
            return (ROWS[method] & LAZY) != 0;
        }
    }
