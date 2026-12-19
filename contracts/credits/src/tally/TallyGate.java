//! module: TallyGate
//! requires: Cert Enc Err
    /**
     * Tally's rows of the state matrix (spec §5.12). Tally is Unlinked before the genesis, then Normal; `blocked` is a flag
     * on Normal (set by a `block` Decision). It has no pause. Before Normal only `registerVoter` and `relay` are
     * open (relay accepts only Genesis in the contract); in Normal every method is open (`submitVoters`, `submitDigest`) except `voteApplication`, which a
     * block closes (`blocked`). A closed column throws `state`. Getters and `payable` (always a throw) are not gated here.
     */
    static final class TallyGate implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int M_RELAY = 0, M_REGISTER = 1, M_SUBMIT_VOTERS = 2, M_VOTE = 3, M_DIGEST = 4;
        /** Open before Normal: relay and registerVoter. */
        private static final int OPEN_UNLINKED = 1 << M_RELAY | 1 << M_REGISTER;

        static void check(int method, boolean linked, boolean blocked) {
            if (!linked && (OPEN_UNLINKED >> method & 1) == 0) {
                throw Err.err("state", "closed");
            }
            if (blocked && method == M_VOTE) {
                throw Err.err("blocked", "closed");
            }
        }

        // ---- the decisions Tally holds (plan Task 31b) ----
        /**
         * Tally's decision handler (spec §5.9.2, §5.12; plan Task 31b): the three kinds Tally holds, `admitVersion` (2),
         * `retireVersion` (3) (key = the version, empty value; both at once, a retired version stays valid 14 days; at most 16
         * versions: `limit`) and `block` (9, at once, any key and value); all at a majority of the copy. The same replay guards as
         * Attest's `decision()` and `Policy`, without the Decisions module (nothing here waits): the seq per (kind, key) subject
         * (34 at most: 16 versions x 2 and the block, `limit` past that), an executedAt more than an hour ahead of now is `time`
         * (unsigned compare), a version decision whose subject is absent from the seq table and whose executedAt is 14 days old
         * or older is `done` (a subject is dropped only 14 days plus the skew after its retire, and every certificate it ever
         * applied was executed before that), and the retired versions are dropped with their two subjects once 14 days and the
         * skew are over. A block closes `voteApplication` and nothing else (`blocked`).
         */
        static final int K_ADMIT = 2;
        static final int K_RETIRE = 3;
        static final int K_BLOCK = 9;
        static final int MAX_VERSIONS = 16;
        static final int MAX_KEY = 80;
        static final int MAX_VALUE = 1280;
        static final long RETIRE_MS = 14L * 86_400_000L;
        /** Block-time skew between Gov's chain and ours. */
        static final long SKEW_MS = 3_600_000L;
        /** Admitted version -> the time it retires (Long.MAX_VALUE: none). */
        final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
        boolean blocked;
        /** "kind:key" -> the last accepted seq (at most 34 subjects: `limit`). */
        final java.util.TreeMap<String, Long> seqs = new java.util.TreeMap<>();

        boolean admitted(String v, long now) {
            Long r = v == null ? null : versions.get(v);
            return r != null && now < r;
        }

        /** Drops the versions retired for 14 days plus the skew, with their admit and retire subjects. */
        void prune(long now) {
            for (java.util.Iterator<java.util.Map.Entry<String, Long>> it = versions.entrySet().iterator(); it.hasNext();) {
                java.util.Map.Entry<String, Long> e = it.next();
                if (e.getValue() != Long.MAX_VALUE && now >= e.getValue() + SKEW_MS) {
                    seqs.remove(K_ADMIT + ":" + e.getKey());
                    seqs.remove(K_RETIRE + ":" + e.getKey());
                    it.remove();
                }
            }
        }

        /** Receives Decision c (payload `key|value`) signed by mask of n members; answers `applied`. Changes nothing when it throws. */
        String receive(Cert c, String payload, long mask, int n, long now) {
            long executedAt = c.u64(5);
            if (Long.compareUnsigned(executedAt, now + SKEW_MS) > 0) {
                throw Err.err("time", "executedAt");
            }
            int kind = c.u8(1);
            int bar = payload.indexOf('|');
            boolean version = kind == K_ADMIT || kind == K_RETIRE;
            if (version && bar > 0 && !seqs.containsKey(kind + ":" + payload.substring(0, bar))
                    && Long.compareUnsigned(executedAt, now - RETIRE_MS) <= 0) {
                throw Err.err("done", "seq");
            }
            if (!c.payload.equals(payload) || bar < 0) {
                throw Cert.bad();
            }
            String key = payload.substring(0, bar);
            String value = payload.substring(bar + 1);
            if (key.length() > MAX_KEY || value.length() > MAX_VALUE || !java.util.Arrays.equals(c.b32(3), Enc.text(key))
                    || !java.util.Arrays.equals(c.b32(4), Enc.text(value))) {
                throw Cert.bad();
            }
            Cert.need(mask, Cert.majority(n));
            String sk = kind + ":" + key;
            long seq = c.u64(2);
            Long last = seqs.get(sk);
            if (last != null && Long.compareUnsigned(seq, last) <= 0) {
                throw Err.err("done", "decision seq not newer");
            }
            if (!version && kind != K_BLOCK) {
                throw Err.err("state", "decision key not held");
            }
            if (version) {
                boolean ok = !key.isEmpty() && key.length() <= MAX_KEY;
                for (int i = 0; ok && i < key.length(); i++) {
                    ok = key.charAt(i) > 0x20 && key.charAt(i) < 0x7f;
                }
                if (!ok) {
                    throw Err.err("version", "1-80 printable characters");
                }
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
            }
            if (last == null && seqs.size() >= 2 * MAX_VERSIONS + 2) {
                throw Err.err("limit", "too many subjects");
            }
            seqs.put(sk, seq);
            if (kind == K_BLOCK) {
                blocked = true;
            } else {
                versions.put(key, kind == K_ADMIT ? Long.MAX_VALUE : now + RETIRE_MS);
            }
            return "applied";
        }
    }
