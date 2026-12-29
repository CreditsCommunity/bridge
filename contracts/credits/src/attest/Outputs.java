//! module: Outputs
//! requires: Attest Budget Cert Chan Enc Flags Mirror Tallies
    /**
     * What Attest certifies (spec §5.9.1; plan Task 28): the `ConditionsDay` of each ended UTC day, the conditions flag and
     * the participation of each epoch, all lazy steps charged to the call's budget (each change one unit, before it).
     *
     * ConditionsDay: at the first call after UTC day d ends, the ids of the relayers (Applied, Active or Inactive in the
     * mirror) whose four conditions are decided true for d, sorted, `,`-joined; its record `d` -> hashStruct on the
     * `conditionsDays` source end and `getConditionsDay(d)` (the last 4 are kept). A day without such a relayer has no
     * record; a value attested for d after that call changes the runs and the flag but not the record.
     *
     * The conditions flag (RelayerFlag source 5, reason 2): level triggered, so a change that waits for room is never
     * lost and never refuses a call. A node wallet is wanted flagged when its subject has 30 or more decided-false days
     * (Attest.failDays); an `on` flag of a wallet not wanted (the ok run ended the fail run, the record is gone or a new
     * life) goes `off`. The flag table keeps the seq counter (Flags), so nothing here evicts an `on`.
     *
     * Participation, per epoch of 7 days from the genesis time t0 and per node wallet: expected = 2 per UTC day for each
     * member of the copy (today's conditions and yesterday's report, added at the first call of the day), done = 1 per
     * day with a conditions submission for that day and 1 per day with a report of the previous day (the first submission
     * counts, a repeat does not), less one per condition divergence counted in the epoch (never below 0). At most 64
     * wallets per epoch, 2 epochs open, 4 closed kept. The epoch closes at its end + 10 minutes: the payload
     * `nodeWallet:done:expected,...` (the members first), its Participation record (source 5) on `participation.attest`.
     * An epoch with no day expected has no record.
     */
    static final class Outputs implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int SOURCE = 5;
        static final int REASON = 2;
        static final int FAIL_DAYS = 30;
        static final int KEPT = 4;
        static final int MAX_OPEN = 2;
        static final int MAX_WALLETS = 64;
        static final long EPOCH_MS = 7L * 86_400_000L;
        static final long PART_MS = 600_000L;
        long lastDay;
        long lastExpect;
        /** Closed conditions day -> getConditionsDay text `day|payloadHash|payload`. */
        final java.util.TreeMap<Long, String> days = new java.util.TreeMap<>();
        /** Open epoch -> node wallet (base58) -> {done, expected, penalty}. */
        final java.util.TreeMap<Long, java.util.TreeMap<String, long[]>> open = new java.util.TreeMap<>();
        /** Closed epoch -> getParticipation text `epoch|source|payloadHash|payload`. */
        final java.util.TreeMap<Long, String> closed = new java.util.TreeMap<>();

        static long epoch(long now, long t0) {
            return now < t0 ? 0L : (now - t0) / EPOCH_MS;
        }

        private java.util.TreeMap<String, long[]> part(long e) {
            java.util.TreeMap<String, long[]> p = open.get(e);
            if (p == null && open.size() < MAX_OPEN) {
                p = new java.util.TreeMap<>();
                open.put(e, p);
            }
            return p;
        }

        private static long[] entry(java.util.TreeMap<String, long[]> p, String wallet) {
            long[] w = p == null ? null : p.get(wallet);
            if (w == null && p != null && p.size() < MAX_WALLETS) {
                w = new long[3];
                p.put(wallet, w);
            }
            return w;
        }

        /** The first call of a UTC day: 2 expected for every member of the copy, in the epoch of now. One unit of b. */
        void expectDay(long today, long now, long t0, byte[][] members, Budget b) {
            if (today <= lastExpect || !b.take()) {
                return;
            }
            lastExpect = today;
            java.util.TreeMap<String, long[]> p = part(epoch(now, t0));
            for (byte[] n : members) {
                long[] w = entry(p, Enc.encode(n));
                if (w != null) {
                    w[1] += 2L;
                }
            }
        }

        /** Slot s counted a conditions submission (today's) or a report (yesterday's) at now. */
        void credit(Attest a, Mirror mir, int s, boolean conditions, long day, long now, long t0) {
            if (a.credit(s, conditions, day)) {
                long[] w = entry(part(epoch(now, t0)), Enc.encode(mir.recs[s].node));
                if (w != null) {
                    w[0]++;
                }
            }
        }

        /** The divergences counted since the last call cost the submitters one done each in the open epoch. */
        void penalize(Attest a, Mirror mir, long now, long t0) {
            for (int s = 0; s < Mirror.MAX; s++) {
                if (a.penal[s] > 0) {
                    long[] w = mir.recs[s] == null ? null : entry(part(epoch(now, t0)), Enc.encode(mir.recs[s].node));
                    if (w != null) {
                        w[2] += a.penal[s];
                    }
                    a.penal[s] = 0;
                }
            }
        }

        /** The ConditionsDay of each ended day not yet emitted (the days the element tallies still hold), oldest first. */
        void conditionsDay(Attest a, Mirror mir, long today, Chan c, byte[] bridge, Budget b) {
            while (true) {
                long d = Long.MAX_VALUE;
                for (ElemTally e : a.tallies.elems.values()) {
                    d = e.period < today && e.period > lastDay && e.period < d ? e.period : d;
                }
                if (d == Long.MAX_VALUE || !b.take()) {
                    return;
                }
                ElemTally e = a.tallies.elems.get(Tallies.elemKey(Attest.K_CONDITIONS, d));
                java.util.TreeSet<Long> ids = new java.util.TreeSet<>();
                for (int s = 0; s < Mirror.MAX; s++) {
                    int ok = 0;
                    for (int k = 0; k < Attest.ELEMS; k++) {
                        ok += e.decided[s * Attest.ELEMS + k] == Tallies.YES ? 1 : 0;
                    }
                    if (ok == Attest.ELEMS && mir.subject(s) && mir.recs[s].id >= 0) {
                        ids.add(mir.recs[s].id);
                    }
                }
                lastDay = d;
                if (!ids.isEmpty()) {
                    StringBuilder p = new StringBuilder();
                    for (long id : ids) {
                        p.append(p.length() == 0 ? "" : ",").append(id);
                    }
                    String payload = p.toString();
                    String f = d + "|" + Enc.of(Enc.text(payload));
                    c.add(Long.toString(d), Cert.hashStruct(Cert.parse("ConditionsDay", f, payload, bridge)));
                    days.put(d, f + "|" + payload);
                    if (days.size() > KEPT) {
                        days.remove(days.firstKey());
                    }
                }
            }
        }

        /**
         * The conditions flag of each wallet by its subject's failDays, each change charged to b before it: a wanted wallet
         * not flagged goes `on` when the flag table has room (else it waits); a flagged wallet not wanted goes `off`.
         */
        void flagWork(Flags f, Chan c, byte[] bridge, Attest a, Mirror mir, long now, Budget b) {
            for (int s = 0; s < Mirror.MAX; s++) {
                long[] e = mir.subject(s) && a.failDays[s] >= FAIL_DAYS ? f.entries.get(Enc.of(mir.recs[s].node) + ":" + REASON) : null;
                if (mir.subject(s) && a.failDays[s] >= FAIL_DAYS && (e == null || e[1] == 0)
                        && f.room(mir.recs[s].node, REASON, now)) {
                    if (!b.take()) {
                        return;
                    }
                    f.set(mir.recs[s].node, REASON, true, now);
                    f.emit(c, mir.recs[s].node, REASON, bridge);
                }
            }
            for (java.util.Map.Entry<String, long[]> e : f.entries.entrySet()) {
                if (e.getValue()[1] == 0 || !e.getKey().endsWith(":" + REASON)) {
                    continue;
                }
                byte[] n = Enc.bytes(e.getKey().substring(0, e.getKey().indexOf(':')), 32, "mismatch");
                int s = mir.slot(n);
                if (s >= 0 && mir.subject(s) && a.failDays[s] >= FAIL_DAYS) {
                    continue;
                }
                if (!b.take()) {
                    return;
                }
                f.set(n, REASON, false, now);
                f.emit(c, n, REASON, bridge);
            }
        }

        /** Closes each open epoch ended 10 minutes ago (one unit of b each): payload, getParticipation text, record. */
        void close(long now, long t0, byte[][] members, Chan c, byte[] bridge, Budget b) {
            while (!open.isEmpty() && t0 + (open.firstKey() + 1) * EPOCH_MS + PART_MS <= now) {
                if (!b.take()) {
                    return;
                }
                long e = open.firstKey();
                java.util.TreeMap<String, long[]> p = open.remove(e);
                StringBuilder s = new StringBuilder();
                java.util.TreeSet<String> seen = new java.util.TreeSet<>();
                long expected = 0L;
                for (byte[] n : members) {
                    expected += wallet(s, seen, p, Enc.encode(n));
                }
                for (String k : p.keySet()) {
                    expected += wallet(s, seen, p, k);
                }
                if (expected > 0L) {
                    String payload = s.toString();
                    String f = e + "|" + SOURCE + "|" + Enc.of(Enc.text(payload));
                    c.add(e + ":" + SOURCE, Cert.hashStruct(Cert.parse("Participation", f, payload, bridge)));
                    closed.put(e, f + "|" + payload);
                    if (closed.size() > KEPT) {
                        closed.remove(closed.firstKey());
                    }
                }
            }
        }

        /** Appends `wallet:done:expected` once; returns its expected (0 when seen or absent). */
        private static long wallet(StringBuilder s, java.util.TreeSet<String> seen, java.util.TreeMap<String, long[]> p, String k) {
            long[] w = p.get(k);
            if (w == null || seen.size() >= MAX_WALLETS || !seen.add(k)) {
                return 0L;
            }
            s.append(s.length() == 0 ? "" : ",").append(k).append(':').append(Math.max(0L, w[0] - w[2])).append(':').append(w[1]);
            return w[1];
        }
    }
