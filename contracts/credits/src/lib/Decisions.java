//! module: Decisions
//! requires: Budget Cert Enc Err
    /**
     * Gov's decisions in a target (§5.4 "Delays and caps in the target", plan Task 7, N4, N6, L4). A
     * Decision certificate carries `key|value`, bound by keyHash and valueHash. Per (kind, key) only a
     * newer seq is accepted; a newer one replaces a pending one (its delay restarts from its own
     * arrival). The per-(kind, key) seq also covers "proposalId once" (§5.4): Gov gives each executed
     * decision of a (kind, key) a greater seq, so a replayed proposal is never newer (the spec's
     * wording is carried to Task 36). Keys are at most MAX_KEY and values MAX_VALUE characters
     * (`mismatch`). A decision whose executedAt is more than an hour ahead of now is `time`; one for a subject absent
     * from the table whose executedAt is 14 days old or older is `done` (a replay: the subject was evicted); both
     * unsigned, before any change. The target classifies each decision (Target.risk): RISK_LOWER and RISK_NOW apply
     * at once, RISK_RAISE 7 days after arrival, -1 refuses it (`state`, L4), the block (kind 9)
     * included; a block the target holds is always RISK_NOW. While the target is paused only
     * risk-lowering decisions, the block (N6) and the conflict resolution (kind 11) apply; the others
     * wait, at most MAX_PENDING of them (`limit`), and runDue applies them once due (and, while
     * paused, allowed), charged to the lazy budget.
     */
    static final class Decisions implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int RISK_LOWER = 0;
        static final int RISK_RAISE = 1;
        static final int RISK_NOW = 2;
        static final int K_BLOCK = 9;
        static final int K_CONFLICT = 11;
        static final long DELAY_MS = 7L * 86_400_000L;
        static final int MAX_PENDING = 16;
        /** A decision key: Gov's proposal key text, at most 80 characters (§5.9.3). */
        static final int MAX_KEY = 80;
        /**
         * A decision value: Gov's proposal value is at most 120 characters (§5.9.3), except a reserve
         * `reimburse` value, which carries its attached list (§5.9.3 "Reserve lists", §5.6.4 item 4: at
         * most 16 `wallet:amount` entries, about 1,070 characters with the list hash), and a voidShortfall
         * value, at most 64 debit ids of up to 19 digits, comma-joined: 1,279 characters (Task 18; it was
         * 1,200 before). 1,280 bounds all three.
         */
        static final int MAX_VALUE = 1280;
        /**
         * Bound of the (kind, key) seq table. An applied subject idle for IDLE_MS (14 days + the skew) makes room for a
         * new one (the oldest first); a pending one never does, and a full table with none to evict refuses a new subject
         * with `limit`, never `done`. A replay of an evicted subject is `done` by its age (receive): every certificate it
         * ever had was executed no later than an hour after its arrival, so 14 days after the last one it is that old.
         */
        static final int MAX_SUBJECTS = 256;
        /** The age at which an absent subject's certificate is a replay (`done`), as Registry's and Attest's guard. */
        static final long EXPIRE_MS = 14L * 86_400_000L;
        /** Block-time skew between Gov's chain and ours: an executedAt later than now by more is `time`. */
        static final long SKEW_MS = 3_600_000L;
        /** An applied subject idle this long may be evicted: every certificate it ever had is a replay by then. */
        static final long IDLE_MS = EXPIRE_MS + SKEW_MS;

        /** What a target supplies (N4): its risk class of a decision, its threshold for N members, the change. */
        interface Target {
            /** RISK_LOWER, RISK_RAISE or RISK_NOW; -1 for a key the target does not hold. May throw to refuse (cap). */
            int risk(int kind, String key, String value);

            /** The signers needed among n members (the kind's majority or ceil(2N/3)). */
            int threshold(int kind, String key, int n);

            /**
             * Applies decision proposalId (re-checking the target's hard caps; a failed check skips it, never throws).
             */
            void apply(int kind, String key, String value, long proposalId, long executedAt, long now);
        }

        /** A decision waiting for its time or for the unpause. */
        static final class Pending implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            int kind;
            int risk;
            String sk;
            String key;
            String value;
            long proposalId;
            long seq;
            long executedAt;
            long due;
        }

        /** Pending decisions, in arrival order. */
        final java.util.ArrayList<Pending> pending = new java.util.ArrayList<>();
        /** "kind:key" -> the last accepted seq. */
        final Seqs seqs = new Seqs(MAX_SUBJECTS);

        static boolean allowedPaused(int kind, int risk) {
            return risk == RISK_LOWER || kind == K_BLOCK || kind == K_CONFLICT;
        }

        private int find(int kind, String key) {
            for (int i = 0; i < pending.size(); i++) {
                Pending p = pending.get(i);
                if (p.kind == kind && p.key.equals(key)) {
                    return i;
                }
            }
            return -1;
        }

        /**
         * Room for a new subject: when the table is full it drops the applied subject idle longest, at least EXPIRE_MS +
         * SKEW_MS since its last application (a pending subject is stamped Long.MAX_VALUE: never); `limit` when none is.
         */
        private void room(long now) {
            if (seqs.last.size() >= MAX_SUBJECTS) {
                String v = null;
                long low = 0;
                for (String k : seqs.last.keySet()) {
                    long a = seqs.at.get(k);
                    if (a <= now - IDLE_MS && (v == null || a < low)) {
                        v = k;
                        low = a;
                    }
                }
                if (v == null) {
                    throw Err.err("limit", "too many subjects");
                }
                seqs.last.remove(v);
                seqs.at.remove(v);
            }
        }

        /**
         * Receives Decision d (payload `key|value`, the certificate's), counted by the caller against
         * its n members as the mask signed; answers `applied` or `pending <ms>` (the time it becomes
         * due). Throws `mismatch` (payload), `signature` (below Target.threshold), `done` (seq not
         * newer for its (kind, key)), `state` (not held, L4) or `limit` (MAX_PENDING pending, or a new
         * subject with MAX_SUBJECTS known), before any change.
         */
        String receive(Cert d, String payload, long signed, int n, long now, boolean paused, Target t) {
            if (d.type != Cert.C_DECISION) {
                throw Err.err("state", "not a decision");
            }
            int bar = payload.indexOf('|');
            if (!d.payload.equals(payload) || bar < 0) {
                throw Cert.bad();
            }
            String key = payload.substring(0, bar);
            String value = payload.substring(bar + 1);
            if (key.length() > MAX_KEY || value.length() > MAX_VALUE || !java.util.Arrays.equals(d.b32(3), Enc.text(key))
                    || !java.util.Arrays.equals(d.b32(4), Enc.text(value))) {
                throw Cert.bad();
            }
            int kind = d.u8(1);
            long seq = d.u64(2);
            long executedAt = d.u64(5);
            if (Long.compareUnsigned(executedAt, now + SKEW_MS) > 0) {
                throw Err.err("time", "executedAt");
            }
            Cert.need(signed, t.threshold(kind, key, n));
            String sk = String.join(":", Integer.toString(kind), key);
            boolean known = seqs.last.containsKey(sk);
            if (!known && now >= EXPIRE_MS && Long.compareUnsigned(executedAt, now - EXPIRE_MS) <= 0 || !seqs.newer(sk, seq)) {
                throw Err.err("done", "decision seq not newer");
            }
            int risk = t.risk(kind, key, value);
            if (risk < RISK_LOWER || risk > RISK_NOW) {
                throw Err.err("state", "decision key not held");
            }
            if (kind == K_BLOCK) {
                risk = RISK_NOW;
            }
            int i = find(kind, key);
            boolean now0 = risk != RISK_RAISE && (!paused || allowedPaused(kind, risk));
            if (!now0 && i < 0 && pending.size() >= MAX_PENDING) {
                throw Err.err("limit", "too many pending decisions");
            }
            if (!known) {
                room(now);
            }
            seqs.set(sk, seq);
            seqs.at.put(sk, now0 ? now : Long.MAX_VALUE);
            if (i >= 0) {
                pending.remove(i);
            }
            if (now0) {
                t.apply(kind, key, value, d.u64(0), executedAt, now);
                return "applied";
            }
            Pending p = new Pending();
            p.sk = sk;
            p.kind = kind;
            p.risk = risk;
            p.key = key;
            p.value = value;
            p.proposalId = d.u64(0);
            p.seq = seq;
            p.executedAt = executedAt;
            p.due = risk == RISK_RAISE ? now + DELAY_MS : now;
            pending.add(p);
            return "pending ".concat(Long.toString(p.due));
        }

        /**
         * Applies the pending decisions that are due (and, while paused, allowed), in arrival order,
         * each charged to b before its change; stops when b is spent. Returns how many it applied.
         */
        int runDue(long now, boolean paused, Target t, Budget b) {
            int done = 0;
            for (int i = 0; i < pending.size(); ) {
                Pending p = pending.get(i);
                if (p.due > now || paused && !allowedPaused(p.kind, p.risk)) {
                    i++;
                    continue;
                }
                if (!b.take()) {
                    break;
                }
                pending.remove(i);
                seqs.at.put(p.sk, now);
                t.apply(p.kind, p.key, p.value, p.proposalId, p.executedAt, now);
                done++;
            }
            return done;
        }
    }
