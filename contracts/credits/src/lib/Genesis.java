//! module: Genesis
//! requires: Cert Enc Err
    /**
     * What a contract keeps of the applied Genesis (§5.14 step 6): the ten keys (revision 9.9: bonds, mint, rewards), the vault, the hash
     * of set 0, the vault's initial cap and daily cap and the conservative price (10^-6 units), t0, the
     * versions, and hash = hashStruct(Genesis) (getGenesis, plan Decision 13). Set 0 itself goes to the
     * copy (Copy.genesis), not here.
     */
    static final class GenesisData implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        byte[] bridge;
        byte[] token;
        byte[] custody;
        byte[] exchange;
        byte[] attest;
        byte[] tally;
        byte[] gov;
        byte[] bonds;
        byte[] mint;
        byte[] rewards;
        String vault;
        byte[] initialSetHash;
        long cap;
        long dailyCap;
        long conservativePrice;
        long t0;
        String[] versions;
        byte[] hash;
    }

    /**
     * The checks every contract makes on a Genesis (§5.14 step 6, N4, H6); the contract adds its own.
     * A set 0 is never accepted on its own payload's word alone: check needs a set-0 hash (SET0_HASH in
     * the seven contracts of wave 2, Registry's recorded set 0), and checkBonded, Bonds' only (wave 1,
     * no SET0_HASH; tools/assemble.py allows no other caller), needs the Bonds hook that requires and
     * locks the bond of every set-0 member, so a hijacked genesis locks nobody else's bond.
     * Genesis is applied once: each caller throws `done` when it already holds a genesis, before it
     * calls check or checkBonded (so a second genesis never reaches the Bonds hook and locks nothing).
     */
    static final class Genesis {
        static final int MAX_VERSIONS = 16;
        static final int MAX_VERSION_LENGTH = 80;

        /** Bonds' anchor of a genesis without SET0_HASH (§5.14 step 6, §5.6.3 item 3; plan Task 12). */
        interface Bonds {
            /**
             * Called once, after every other check passed and before the data is returned: throws (`bond`)
             * unless every member of set0 has a bond of bondAmount bound in Bonds with its set-0 key, and
             * locks the bonds of the members in signed only, the member-index mask of set 0 whose signatures
             * the certificate engine recovered (spec 9.8, review N-1: the owner approves the lock by signing).
             */
            void lock(Members set0, long signed);
        }

        private Genesis() {
        }

        /**
         * Checks Genesis p and returns its data; set 0 is left in p.members for the copy. registryKey is
         * REGISTRY_KEY, or Registry's own key (N4); set0Hash is SET0_HASH, or the hash of the set 0
         * Registry recorded at activateBootstrap. Either empty throws `state` (a broken build, or a
         * Registry with no recorded set 0). See verify for the other checks.
         */
        static GenesisData check(long chainId, Cert p, String payload, String sigs, String registryKey, String set0Hash) {
            if (set0Hash.isEmpty()) {
                throw Err.err("state", "no set-0 hash");
            }
            return verify(chainId, p, payload, sigs, registryKey, set0Hash, null);
        }

        /**
         * Bonds' genesis (wave 1, no SET0_HASH): the checks of check without the set-0 hash, then
         * bonds.lock(set 0, the recovered signers), which cannot be skipped (null throws `state`).
         */
        static GenesisData checkBonded(long chainId, Cert p, String payload, String sigs, String registryKey, Bonds bonds) {
            if (bonds == null) {
                throw Err.err("state", "no bond check");
            }
            return verify(chainId, p, payload, sigs, registryKey, "", bonds);
        }

        /**
         * Genesis p, payload `signer:nodeWallet:evmWallet,...|v1,v2,...` (the certificate's): not a
         * Genesis or an empty registryKey `state`; the payload set hashes (nonce 0, freezeFounders false)
         * to initialSetHash and the versions (1-16, sorted, distinct, 1-80 characters) to versionsHash,
         * bridge = registryKey, initialSetHash = set0Hash unless it is empty (checkBonded): `mismatch`;
         * more than half of set 0 signed, in the certificate domain of chainId: `signature`. Then bonds.
         */
        private static GenesisData verify(long chainId, Cert p, String payload, String sigs, String registryKey,
                                          String set0Hash, Bonds bonds) {
            if (p.type != Cert.C_GENESIS) {
                throw Err.err("state", "not a genesis");
            }
            if (registryKey.isEmpty()) {
                throw Err.err("state", "REGISTRY_KEY is empty");
            }
            int bar = payload.indexOf('|');
            if (!p.payload.equals(payload) || bar < 0) {
                throw Cert.bad();
            }
            Members set0 = Members.parse(payload.substring(0, bar));
            String vs = payload.substring(bar + 1);
            String[] versions = vs.split(",", -1);
            boolean ok = versions.length <= MAX_VERSIONS
                    && java.util.Arrays.equals(p.b32(15), Enc.text(vs));
            for (int i = 0; ok && i < versions.length; i++) {
                int len = versions[i].length();
                ok = len > 0 && len <= MAX_VERSION_LENGTH && (i == 0 || versions[i].compareTo(versions[i - 1]) > 0);
            }
            byte[] h0 = set0.hashStruct(0, false);
            if (!ok || !java.util.Arrays.equals(h0, p.b32(10))
                    || !java.util.Arrays.equals(p.bridge, Enc.credits(registryKey))
                    || !set0Hash.isEmpty() && !set0Hash.equals(Enc.of(h0))) {
                throw Cert.bad();
            }
            long signed = Cert.signers(Cert.digest(chainId, p), sigs, set0, 0L);
            Cert.need(signed, Cert.majority(set0.signers.length));
            if (bonds != null) {
                bonds.lock(set0, signed);
            }
            p.members = set0;
            GenesisData g = new GenesisData();
            g.bridge = p.bridge.clone();
            g.token = p.b32(0);
            g.custody = p.b32(1);
            g.exchange = p.b32(2);
            g.attest = p.b32(3);
            g.tally = p.b32(4);
            g.gov = p.b32(5);
            g.bonds = p.b32(6);
            g.mint = p.b32(7);
            g.rewards = p.b32(8);
            g.vault = p.addr(9);
            g.initialSetHash = h0;
            g.cap = p.units(11);
            g.dailyCap = p.units(12);
            g.conservativePrice = p.units(13);
            g.t0 = p.u64(14);
            g.versions = versions;
            g.hash = Cert.hashStruct(p);
            return g;
        }
    }
