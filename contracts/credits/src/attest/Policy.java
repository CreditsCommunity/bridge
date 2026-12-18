//! module: Policy
//! requires: Cert Decisions Err
    /**
     * Attest's decision target (named so its class sorts after `Decisions$Target`: the executor defines the classes in name
     * order, an implementer first is `ClassNotFoundException`; spec §5.9.3, §11; plan Task 28): the kinds `admitVersion` (2) and `retireVersion` (3)
     * (key = the version, empty value; both at once, a retired version stays valid 14 days; at most 16 versions: `limit`),
     * `param` (1: `delegationMin` CS, at least 500,000; `minDonors`, 2 to 64; `maxDonorShare`, above 0 and at most 0.90; a
     * decimal of at most 6 decimals) and `block` (9, at once; Attest's `attest` stays open when blocked, spec §5.12). All at
     * a majority of the copy. A parameter change that loosens a condition (a lower minimum, fewer donors, a larger share)
     * is risk-raising: the target holds it 7 days; a stricter one applies at once. The parameters are what the relayers
     * read for the `D` condition (getParams); the contract itself checks none of them.
     *
     * Retired versions are dropped when their 14 days are over, with their admit and retire subjects in the Decisions
     * seq table (so neither the 16 versions nor the 256 subjects fill up for good); `verFloor`, the highest proposal id
     * of a dropped subject, keeps a replay of such a decision `done` (the same rule as Registry's).
     */
    static final class Policy implements java.io.Serializable, Decisions.Target {
        private static final long serialVersionUID = 1L;
        static final int K_PARAM = 1;
        static final int K_ADMIT = 2;
        static final int K_RETIRE = 3;
        static final int K_BLOCK = 9;
        static final int MAX_VERSIONS = 16;
        static final int MAX_LEN = 80;
        static final long RETIRE_MS = 14L * 86_400_000L;
        static final long MIN_DELEGATION = 500_000_000_000L;
        static final long MAX_DELEGATION = 100_000_000_000_000L;
        static final long MAX_SHARE = 900_000L;
        static final String[] KEYS = {"delegationMin", "minDonors", "maxDonorShare"};
        /** Admitted version -> the time it retires (Long.MAX_VALUE: none). */
        final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
        /** "kind:version" -> the highest proposal id applied to it (for verFloor when it is dropped). */
        final java.util.TreeMap<String, Long> pids = new java.util.TreeMap<>();
        long verFloor;
        boolean blocked;
        /** Delegation minimum (10^-6 CS), donors, largest share of one donor (10^-6). */
        long delegationMin = MIN_DELEGATION;
        long minDonors = 2L;
        long maxShare = 700_000L;

        /** 1-80 printable characters (`version` otherwise). */
        static String check(String v) {
            boolean ok = v != null && !v.isEmpty() && v.length() <= MAX_LEN;
            for (int i = 0; ok && i < v.length(); i++) {
                ok = v.charAt(i) > 0x20 && v.charAt(i) < 0x7f;
            }
            if (!ok) {
                throw Err.err("version", "1-80 printable characters");
            }
            return v;
        }

        boolean admitted(String v, long now) {
            Long r = v == null ? null : versions.get(v);
            return r != null && now < r;
        }

        /** Drops the versions retired for 14 days with their subjects in seqs (the last map of the Decisions seq table). */
        void prune(long now, java.util.Map<String, Long> seqs) {
            for (java.util.Iterator<java.util.Map.Entry<String, Long>> it = versions.entrySet().iterator(); it.hasNext();) {
                java.util.Map.Entry<String, Long> e = it.next();
                if (e.getValue() != Long.MAX_VALUE && now >= e.getValue()) {
                    for (int k = K_ADMIT; k <= K_RETIRE; k++) {
                        String sk = k + ":" + e.getKey();
                        seqs.remove(sk);
                        Long p = pids.remove(sk);
                        verFloor = Math.max(verFloor, p == null ? 0L : p);
                    }
                    it.remove();
                }
            }
        }

        private static int index(String key) {
            for (int i = 0; i < KEYS.length; i++) {
                if (KEYS[i].equals(key)) {
                    return i;
                }
            }
            return -1;
        }

        private long get(int i) {
            return i == 0 ? delegationMin : i == 1 ? minDonors : maxShare;
        }

        private static boolean fits(int i, long v) {
            return i == 0 ? v >= MIN_DELEGATION && v <= MAX_DELEGATION : i == 1 ? v >= 2L && v <= 64L : v > 0L && v <= MAX_SHARE;
        }

        /** The value of a param in its own unit: whole donors, else a decimal of at most 6 decimals in 10^-6. */
        private static long value(int i, String v) {
            if (!v.matches(i == 1 ? "[0-9]{1,3}" : "[0-9]{1,12}(\\.[0-9]{1,6})?")) {
                throw Cert.bad();
            }
            return i == 1 ? Long.parseLong(v) : new java.math.BigDecimal(v).movePointRight(6).longValue();
        }

        @Override
        public int risk(int kind, String key, String value) {
            if (kind == K_BLOCK) {
                return Decisions.RISK_NOW;
            }
            if (kind == K_ADMIT || kind == K_RETIRE) {
                check(key);
                if (!value.isEmpty()) {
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
            int i = kind == K_PARAM ? index(key) : -1;
            if (i < 0) {
                return -1;
            }
            long v = value(i, value);
            if (!fits(i, v)) {
                throw Err.err("cap", key);
            }
            return (i == 2 ? v > maxShare : v < get(i)) ? Decisions.RISK_RAISE : Decisions.RISK_LOWER;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            if (kind == K_BLOCK) {
                blocked = true;
            } else if (kind == K_ADMIT || kind == K_RETIRE) {
                versions.put(key, kind == K_ADMIT ? Long.MAX_VALUE : now + RETIRE_MS);
                pids.merge(kind + ":" + key, proposalId, Math::max);
            } else {
                int i = index(key);
                long v = value(i, value);
                if (fits(i, v)) {
                    delegationMin = i == 0 ? v : delegationMin;
                    minDonors = i == 1 ? v : minDonors;
                    maxShare = i == 2 ? v : maxShare;
                }
            }
        }
    }
