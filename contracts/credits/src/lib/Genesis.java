//! module: Genesis
//! requires: Cert Eip712 Enc Err
    /**
     * What a contract keeps of the applied Genesis (§5.14 step 6): the seven keys, the vault, the hash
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
        String vault;
        byte[] initialSetHash;
        long cap;
        long dailyCap;
        long conservativePrice;
        long t0;
        String[] versions;
        byte[] hash;
    }

    /** The checks every contract makes on a Genesis (§5.14 step 6, N4); the contract adds its own. */
    static final class Genesis {
        static final int MAX_VERSIONS = 16;
        static final int MAX_VERSION_LENGTH = 80;

        private Genesis() {
        }

        /**
         * Checks Genesis p (payload `signer:nodeWallet:evmWallet,...|v1,v2,...`, the certificate's) and
         * returns its data; set 0 is left in p.members for the copy. registryKey is REGISTRY_KEY, or
         * Registry's own key (N4): empty throws `state` (a broken build). set0Hash is SET0_HASH, or the
         * hash Registry recorded; empty (Custody) skips that one comparison. Every check must pass:
         * the payload set hashes (nonce 0, freezeFounders false) to initialSetHash and the versions
         * (1-16, sorted, distinct, 1-80 characters) to versionsHash (`mismatch`); bridge = registryKey
         * (`mismatch`); initialSetHash = set0Hash when given (`mismatch`); more than half of set 0
         * signed, in the certificate domain of chainId (`signature`).
         */
        static GenesisData check(long chainId, Cert p, String payload, String sigs, String registryKey, String set0Hash) {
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
                    && java.util.Arrays.equals(p.b32(12), Eip712.text(vs));
            for (int i = 0; ok && i < versions.length; i++) {
                int len = versions[i].length();
                ok = len > 0 && len <= MAX_VERSION_LENGTH && (i == 0 || versions[i].compareTo(versions[i - 1]) > 0);
            }
            byte[] h0 = set0.hashStruct(0, false);
            if (!ok || !java.util.Arrays.equals(h0, p.b32(7))
                    || !java.util.Arrays.equals(p.bridge, Enc.credits(registryKey))
                    || !set0Hash.isEmpty() && !set0Hash.equals(Enc.of(h0))) {
                throw Cert.bad();
            }
            Cert.need(Cert.signers(Cert.digest(chainId, p), sigs, set0, 0L), Cert.majority(set0.signers.length));
            p.members = set0;
            GenesisData g = new GenesisData();
            g.bridge = p.bridge.clone();
            g.token = p.b32(0);
            g.custody = p.b32(1);
            g.exchange = p.b32(2);
            g.attest = p.b32(3);
            g.tally = p.b32(4);
            g.gov = p.b32(5);
            g.vault = p.addr(6);
            g.initialSetHash = h0;
            g.cap = p.units(8);
            g.dailyCap = p.units(9);
            g.conservativePrice = p.units(10);
            g.t0 = p.u64(11);
            g.versions = versions;
            g.hash = Cert.hashStruct(p);
            return g;
        }
    }
