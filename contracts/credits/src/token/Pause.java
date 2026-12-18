//! module: Pause
//! requires: Budget Cert Chan Enc Err Flags
    /**
     * Token's pause, both levels (spec §5.10, §8.9; plan Decisions 20 and S7; the vault's PauseLib is the model). One
     * pause per episode, numbered by nonce. pause(who) by a member of the contract's copy (the caller checks it): once
     * per episode (`state`), not within 7 days of its last pause here nor 30 days after an unfounded one (`time`). The
     * first pauser opens the single level. A further distinct pauser, while the episode is open, makes the full level
     * until now + 72 h (D9, D16: the first such is `second`); another distinct pauser renews it for 72 h from its own
     * pause. The full level counts only while now < fullUntil: there is no automatic or non-expiring full pause (revision
     * 9.6). approve(who) by members: the episode ends when the approvals of current members reach U; at least U
     * declaring it unfounded makes it unfounded: no pause by its pausers for 30 days and, for the same 30 days, the
     * RelayerFlag reason 16 of each (Flags source 1), raised by a lazy step that waits for room and never refuses a
     * call (spec §3.3, N2) and lowered 30 days after the episode ended. Pausers and approvers are node wallets (0x + 64
     * hex), counted against the copy at the time of counting, so a member that left stops counting.
     */
    static final class Pause implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long COOLDOWN_MS = 7L * 86_400_000L;
        static final long UNFOUNDED_MS = 30L * 86_400_000L;
        static final long FULL_MS = 72L * 3_600_000L;
        static final int MAX_REASON = 80;
        static final int MAX_UNTIL = 128;
        static final int REASON = 16;
        boolean on;
        long nonce;
        long since;
        long fullUntil;
        String by = "";
        String second = "";
        final java.util.TreeSet<String> pausers = new java.util.TreeSet<>();
        final java.util.TreeSet<String> approvers = new java.util.TreeSet<>();
        final java.util.TreeSet<String> unfounded = new java.util.TreeSet<>();
        /** Node wallet -> no pause before this time (cooldown and unfounded); expired entries are dropped. */
        final java.util.TreeMap<String, Long> until = new java.util.TreeMap<>();
        /** Node wallet -> {flag off at, raised (1/0)}: the unfounded flags to raise (waiting for room) and to lower. */
        final java.util.TreeMap<String, long[]> flagged = new java.util.TreeMap<>();

        /** The full level holds at now. */
        boolean full(long now) {
            return on && now < fullUntil;
        }

        /**
         * A pause by member who: a reason of at most 80 printable ASCII characters (`limit`, `mismatch`), once per
         * episode (`state`), after its cooldown (`time`). True when it makes or renews the full level.
         */
        boolean pause(String who, String why, long now) {
            if (why.length() > MAX_REASON) {
                throw Err.err("limit", "reason");
            }
            for (int i = 0; i < why.length(); i++) {
                if (why.charAt(i) < 0x20 || why.charAt(i) > 0x7e) {
                    throw Err.err("mismatch", "reason");
                }
            }
            if (on && pausers.contains(who)) {
                throw Err.err("state", "paused already");
            }
            Long u = until.get(who);
            if (u != null && now < u) {
                throw Err.err("time", "cooldown");
            }
            for (java.util.Iterator<Long> it = until.values().iterator(); it.hasNext(); ) {
                if (it.next() <= now) {
                    it.remove();
                }
            }
            if (!until.containsKey(who) && until.size() >= MAX_UNTIL) {
                throw Err.err("limit", "pausers");
            }
            boolean more = on;
            if (!more) {
                on = true;
                nonce++;
                since = now;
                by = who;
                second = "";
                fullUntil = 0;
                pausers.clear();
                approvers.clear();
                unfounded.clear();
            } else {
                if (second.isEmpty()) {
                    second = who;
                }
                fullUntil = now + FULL_MS;
            }
            pausers.add(who);
            until.put(who, now + COOLDOWN_MS);
            return more;
        }

        private static int count(java.util.Set<String> s, Members m) {
            int n = 0;
            for (byte[] node : m.nodes) {
                n += s.contains(Enc.of(node)) ? 1 : 0;
            }
            return n;
        }

        int approvals(Members m) {
            return count(approvers, m);
        }

        /** An approval of the open episode `nonce` by member who (once each: a repeat changes nothing): the approvals so far. */
        int approve(String who, boolean unf, Members m) {
            if (approvers.add(who) && unf) {
                unfounded.add(who);
            }
            return approvals(m);
        }

        /** At least U current members declared it unfounded. */
        boolean unfounded(Members m) {
            return count(unfounded, m) >= Cert.unpause(m.signers.length);
        }

        /**
         * Ends the episode at now: the pausers' cooldown stays; unfounded: no pause by them for 30 days and their flag
         * (reason 16) is due for 30 days (raised later by flagWork). Every pauser always gets its ban and its
         * flag. `until` stays within MAX_UNTIL: expired entries go first, then entries of other members (their cooldowns),
         * soonest expiry first; the pausers are at most MAX_UNTIL (each needed a free or own entry when it paused), so
         * they always fit.
         */
        void end(long now, boolean unf) {
            if (unf) {
                for (java.util.Iterator<Long> it = until.values().iterator(); it.hasNext(); ) {
                    if (it.next() <= now) {
                        it.remove();
                    }
                }
                int need = until.size();
                for (String p : pausers) {
                    need += until.containsKey(p) ? 0 : 1;
                }
                while (need-- > MAX_UNTIL) {
                    String victim = null;
                    for (java.util.Map.Entry<String, Long> e : until.entrySet()) {
                        if (!pausers.contains(e.getKey()) && (victim == null || e.getValue() < until.get(victim))) {
                            victim = e.getKey();
                        }
                    }
                    until.remove(victim);
                }
                for (String p : pausers) {
                    until.put(p, now + UNFOUNDED_MS);
                    flagged.put(p, new long[] {now + UNFOUNDED_MS, 0});
                }
            }
            on = false;
            by = "";
            second = "";
            fullUntil = 0;
            pausers.clear();
            approvers.clear();
            unfounded.clear();
        }

        /**
         * The lazy step of the unfounded flags (each change charged to b before it): a flag due and not yet raised is
         * raised when the table has room (else it waits, and is dropped when its 30 days pass first); a raised one is
         * lowered when its 30 days have passed, and the entry goes. Each change is added to the `flags.token` source end.
         */
        void flagWork(Flags f, Chan c, byte[] bridge, long now, Budget b) {
            for (java.util.Iterator<java.util.Map.Entry<String, long[]>> it = flagged.entrySet().iterator(); it.hasNext(); ) {
                java.util.Map.Entry<String, long[]> e = it.next();
                long[] v = e.getValue();
                byte[] n = Enc.bytes(e.getKey(), 32, "mismatch");
                boolean live = now < v[0];
                if (live && v[1] == 0 && f.room(n, REASON, now) || !live && v[1] == 1) {
                    if (!b.take()) {
                        return;
                    }
                    if (f.set(n, REASON, live, now)) {
                        f.emit(c, n, REASON, bridge);
                    }
                    v[1] = 1;
                }
                if (!live) {
                    it.remove();
                }
            }
        }

        /** getPause: kind|nonce|by|second|since|fullUntil; kind 0 none, 1 single, 2 full; -1 for none. */
        String text(long now) {
            return (on ? full(now) ? 2 : 1 : 0) + "|" + nonce + "|" + (by.isEmpty() ? "-1" : by) + "|" + (second.isEmpty() ? "-1" : second)
                    + "|" + (on ? since : -1) + "|" + (fullUntil == 0 ? -1 : fullUntil);
        }
    }
