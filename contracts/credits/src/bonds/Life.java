//! module: Life
//! requires: Bonds Cert Enc VaultView
    /**
     * Bonds' end of life (spec §5.6.5, Q2-B): the block (blocked, blockedAt = the executedAt of the block decision,
     * the members of Bonds' copy at the block) and the applied bondRelease decisions (node wallets released early,
     * at most 64, and `final`). Gov decides when the end-of-life rules hold; Bonds keeps only its hard checks
     * (holds, at a bondRelease's arrival and again at its application, Task 14). An applied bondRelease only lifts
     * the end-of-life hold of the bond-out paths, which keep their other rules.
     */
    static final class Life implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long DAY_MS = 86_400_000L;
        static final long EARLY_MS = 365L * DAY_MS;
        static final long FINAL_MS = 730L * DAY_MS;
        static final long VAULT_MS = 30L * DAY_MS;
        static final int MAX_RELEASES = 64;
        static final String FINAL = "final";
        boolean blocked;
        long blockedAt;
        boolean released;
        /** Node wallets (0x + 64 hex) released early. */
        final java.util.TreeSet<String> releases = new java.util.TreeSet<>();
        /** Node wallets (0x + 64 hex) members of the copy at the block: the end of life binds them. */
        final java.util.TreeSet<String> atBlock = new java.util.TreeSet<>();

        /** The block decision (at once): blockedAt = executedAt; the members of the copy m at the block. Once. */
        void block(long executedAt, Members m) {
            if (blocked) {
                return;
            }
            blocked = true;
            blockedAt = executedAt;
            for (byte[] n : m.nodes) {
                atBlock.add(Enc.of(n));
            }
        }

        /**
         * The hard checks of a bondRelease of key (a node wallet as 0x + 64 hex, or `final`) at now (§5.6.5):
         * blocked; for a node wallet, now ≥ blockedAt + 365 days, not in the copy m, the vault view shows
         * signerNonce ≥ exitNonce and now ≥ removedFromVaultAt + 30 days, its bond held; for `final`, now ≥
         * blockedAt + 730 days or a view of an hour after blockedAt with userUsdc 0.
         */
        boolean holds(String key, Bonds bonds, Members m, VaultView v, long now) {
            if (!blocked) {
                return false;
            }
            if (FINAL.equals(key)) {
                return now >= blockedAt + FINAL_MS || v.hour * VaultView.HOUR_MS > blockedAt && v.userUsdc == 0;
            }
            Bond b = bonds.bonds.get(key);
            return now >= blockedAt + EARLY_MS && b != null && b.held() && m.indexOfNode(b.node) < 0
                    && b.exitNonce >= 0 && v.signerNonce >= b.exitNonce && b.removedAt > 0 && now >= b.removedAt + VAULT_MS;
        }

        /** An applied bondRelease (the caller checked holds at application). */
        void release(String key) {
            if (FINAL.equals(key)) {
                released = true;
            } else if (releases.size() < MAX_RELEASES) {
                releases.add(key);
            }
        }

        /** Whether the end of life holds the bond of node (0x + 64 hex): blocked, a member at the block, no release. */
        boolean holdsBond(String node) {
            return blocked && atBlock.contains(node) && !released && !releases.contains(node);
        }
    }
