//! module: RewardsPolicy
//! requires: Cert Decisions Err
    /**
     * Tally's decision target (named so its class sorts after `Decisions$Target`, see Attest's Policy; spec §5.9.2, §11; plan
     * Task 31): `admitVersion` (2) and `retireVersion` (3) (key = the version, empty value; at once, a retired version stays
     * valid 14 days, at most 16: `limit`), `param` (1) with the one key `ownerShare` (the owner's share of each relayer's
     * share, a decimal of at most 6 decimals, at most 0.5: `cap`; a raise is held 7 days, a cut applies at once) and `block`
     * (9, at once: closes `voteApplication`, spec §5.12). All at a majority of the copy. The value in force when
     * `closeAccounting` starts an epoch is the one that epoch is split with (snapshot, Accounting).
     */
    static final class RewardsPolicy implements java.io.Serializable, Decisions.Target {
        private static final long serialVersionUID = 1L;
        static final int K_PARAM = 1, K_ADMIT = 2, K_RETIRE = 3, K_BLOCK = 9;
        static final int MAX_VERSIONS = 16, MAX_LEN = 80;
        static final long RETIRE_MS = 14L * 86_400_000L;
        /** Block-time skew between Gov's chain and ours (see Attest's Policy). */
        static final long SKEW_MS = 3_600_000L;
        static final long MAX_OWNER = 500_000L;
        /** Admitted version -> the time it retires (Long.MAX_VALUE: none). */
        final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
        boolean blocked;
        /** The owner's share in parts per million. */
        long ownerPpm = 200_000L;

        boolean admitted(String v, long now) {
            Long r = v == null ? null : versions.get(v);
            return r != null && now < r;
        }

        /** Drops the versions retired for 14 days (plus the skew) with their subjects in seqs. */
        void prune(long now, java.util.Map<String, Long> seqs) {
            for (java.util.Iterator<java.util.Map.Entry<String, Long>> it = versions.entrySet().iterator(); it.hasNext();) {
                java.util.Map.Entry<String, Long> e = it.next();
                if (e.getValue() != Long.MAX_VALUE && now >= e.getValue() + SKEW_MS) {
                    seqs.remove(K_ADMIT + ":" + e.getKey());
                    seqs.remove(K_RETIRE + ":" + e.getKey());
                    it.remove();
                }
            }
        }

        private static long share(String v) {
            if (!v.matches("[0-9]{1,12}(\\.[0-9]{1,6})?")) {
                throw Cert.bad();
            }
            return new java.math.BigDecimal(v).movePointRight(6).longValue();
        }

        @Override
        public int risk(int kind, String key, String value) {
            if (kind == K_BLOCK) {
                return Decisions.RISK_NOW;
            }
            if (kind == K_ADMIT || kind == K_RETIRE) {
                boolean ok = key.length() <= MAX_LEN && !key.isEmpty();
                for (int i = 0; ok && i < key.length(); i++) {
                    ok = key.charAt(i) > 0x20 && key.charAt(i) < 0x7f;
                }
                if (!ok || !value.isEmpty()) {
                    throw Cert.bad();
                }
                Long r = versions.get(key);
                if (kind == K_ADMIT ? r != null && r == Long.MAX_VALUE : r == null || r != Long.MAX_VALUE) {
                    throw Err.err("state", "version");
                }
                if (kind == K_ADMIT && r == null && versions.size() >= MAX_VERSIONS) {
                    throw Err.err("limit", "versions");
                }
                return Decisions.RISK_NOW;
            }
            if (kind != K_PARAM || !key.equals("ownerShare")) {
                return -1;
            }
            long v = share(value);
            if (v > MAX_OWNER) {
                throw Err.err("cap", key);
            }
            return v > ownerPpm ? Decisions.RISK_RAISE : Decisions.RISK_LOWER;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            if (kind == K_BLOCK) {
                blocked = true;
            } else if (kind == K_PARAM) {
                long v = share(value);
                ownerPpm = v <= MAX_OWNER ? v : ownerPpm;
            } else {
                versions.put(key, kind == K_ADMIT ? Long.MAX_VALUE : now + RETIRE_MS);
            }
        }
    }
