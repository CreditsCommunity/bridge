//! module: Core
//! requires: Budget Copy Enc Genesis
    /**
     * The core every contract keeps (plan Task 8; Global "Time" and "Bounds per call"): the last time
     * seen, the lifecycle state, the applied genesis and the signer-set copy. now() is read once per call:
     * max(block time, last time), so time never goes back and never throws. Each call's lazy work gets
     * budget() (50 updates, each charged before its change); method-body status refreshes (at most
     * MAX_REFRESH) are outside it. Every contract except Registry is ST_UNLINKED until its genesis, then
     * ST_NORMAL; Registry goes ST_BOOTSTRAP, ST_AWAITING, ST_NORMAL (§5.12).
     */
    static final class Core implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int ST_UNLINKED = 0;
        static final int ST_BOOTSTRAP = 1;
        static final int ST_AWAITING = 2;
        static final int ST_NORMAL = 3;
        static final int MAX_LAZY = 50;
        static final int MAX_REFRESH = 16;
        long lastTime;
        int state;
        GenesisData genesis;
        Copy copy;

        /** max(blockTime, lastTime), recorded: the call's now. */
        long now(long blockTime) {
            if (blockTime > lastTime) {
                lastTime = blockTime;
            }
            return lastTime;
        }

        /** The lazy budget of one call. */
        Budget budget() {
            return new Budget(MAX_LAZY);
        }

        /** getGenesis (Decision 13): 0x + hashStruct(Genesis) of the applied genesis, "" before. */
        String genesisHash() {
            return genesis == null ? "" : Enc.of(genesis.hash);
        }

        /** getSignerSet(nonce): the copy's current set (nonce -1 or its own), else "" (no older set is kept). */
        String signerSet(long nonce) {
            return copy == null || copy.members == null || nonce != -1 && nonce != copy.nonce ? "" : copy.text();
        }
    }
