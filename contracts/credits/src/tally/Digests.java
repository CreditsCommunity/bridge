//! module: Digests
//! requires: Budget Cert Chan Enc Err Flags Json Mirror Tallies
    /**
     * Tally's digests (spec §5.9.2, §7.6, §7.7; legacy `Digests`, plan Task 30). Every hour each relayer submits the hash of
     * the digest of the previous period (`submitDigest`); the first hash to reach T active submitters of the copy (T of now:
     * a re-send of the same hash is judged again) is the period's digest and the submitters of every other hash get a
     * divergence mark for the period (once per period; a submission after acceptance that differs is marked at once and its
     * hash is not kept). One digest per slot and period (a repeat of the same hash records nothing; another is `limit`). An
     * Inactive relayer's digest is compared and not counted: the caller passes the mask of the counted slots.
     *
     * Divergence: marks in WINDOW = 24 periods; MARKS = 3 of them raise the flag (RelayerFlag reason 4, source 6). The flag
     * is level-triggered and never part of a call's failure: flagWork runs in the lazy step, each change charged to the
     * budget before it, a raise waits while the table of flags has no room, and an `on` flag never outlives its record.
     *
     * The digests' own participation (spec §5.9.2, §7.7; plan Task 31b), certified for Rewards as source 6: per epoch of 7
     * days from the genesis time t0 and per mirror slot, expected = 1 per hour for each counted slot (an Active member of
     * the copy; added at the first call of the hour, one unit of the call's budget) and done = 1 per digest of an Active
     * member that agrees with the period's accepted digest (credited when the period is decided, or at once when it already
     * is; a divergent digest earns nothing, a repeat earns nothing) (a freed slot loses its counts: its record is gone). 2 epochs open, 4 closed kept. The epoch closes at its end +
     * 10 minutes (one unit of b each): the payload `nodeWallet:done:expected,...` (the members in the copy's order, done at
     * most expected), its Participation record (source 6) on `participation.tally` and `getParticipation(epoch)`; an epoch
     * with nothing expected has no record.
     *
     * Bounded: KEPT = 2 periods, each at most 64 hashes (one per slot) with their submitter masks (40 B a hash), and per
     * slot the newest marked period and a 32-bit history of the periods before it. A checksum or a mark is an alarm for the
     * relayers and Registry's status rules; it never refuses a call.
     */
    static final class Digests implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int SOURCE = 6, REASON = 4;
        static final int KEPT = 2, WINDOW = 24, MARKS = 3;
        static final int D_PERIOD = 0, D_ACCEPTED = 1, D_MARKED = 2, D_HASHES = 3, D_LEN = 5;

        /** period -> {period, accepted hash index + 1 (0 none), marked slots, then per hash 4 words and its submitters}. */
        final java.util.TreeMap<Long, long[]> tallies = new java.util.TreeMap<>();
        /** Per slot: the newest marked period and bit k = period (top - k) was marked. */
        final long[] top = new long[Mirror.MAX];
        final int[] hist = new int[Mirror.MAX];

        private static int count(long[] e) {
            return (e.length - D_HASHES) / D_LEN;
        }

        private static long maskOf(long[] e, int i) {
            return e[D_HASHES + D_LEN * i + 4];
        }

        private static int find(long[] e, long[] w) {
            for (int i = 0; i < count(e); i++) {
                int o = D_HASHES + D_LEN * i;
                if (e[o] == w[0] && e[o + 1] == w[1] && e[o + 2] == w[2] && e[o + 3] == w[3]) {
                    return i;
                }
            }
            return -1;
        }

        private static long seen(long[] e) {
            long s = e[D_MARKED];
            for (int i = 0; i < count(e); i++) {
                s |= maskOf(e, i);
            }
            return s;
        }

        /** The tally of period, a new one when absent (the oldest of KEPT dropped; older than all of them: `time`). */
        private long[] tally(long period) {
            long[] e = tallies.get(period);
            if (e != null) {
                return e;
            }
            if (tallies.size() >= KEPT && period < tallies.firstKey()) {
                throw Err.err("time", "digest period");
            }
            e = new long[D_HASHES];
            e[D_PERIOD] = period;
            return e;
        }

        private void put(long[] e) {
            tallies.put(e[D_PERIOD], e);
            while (tallies.size() > KEPT) {
                tallies.remove(tallies.firstKey());
            }
        }

        /**
         * slot submits hash for period at hour (the current or the previous: `time`); active is the mask of the slots that
         * count towards t. Returns "pending k" (k counted submitters of that hash), "accepted" (the period's digest is that
         * hash) or "divergent" (the digest is another: the slot is marked). `limit` for a second, different digest of the
         * slot in the period. Changes nothing when it throws.
         */
        String submit(long period, byte[] hash, int slot, long hour, long active, int t) {
            return submit(period, hash, slot, hour, active, t, new long[1]);
        }

        /** As above; credit[0] gets the slots this submit earns a `done` (agreeing with the accepted digest; the Active ones count). */
        String submit(long period, byte[] hash, int slot, long hour, long active, int t, long[] credit) {
            if (period != hour && period != hour - 1) {
                throw Err.err("time", "a digest is for the current or the previous hour");
            }
            long bit = Tallies.bit(slot);
            credit[0] = 0L;
            long[] w = ExactTally.words(hash);
            long[] e = tally(period);
            long marks = 0L;
            String ret;
            int i = find(e, w);
            if (e[D_ACCEPTED] > 0 && i != e[D_ACCEPTED] - 1) {
                if (i >= 0 && (maskOf(e, i) & bit) != 0) {
                    ret = "divergent";                       // its differing digest again: marked already
                } else {
                    if ((seen(e) & bit) != 0) {
                        throw Err.err("limit", "one digest per relayer per period");
                    }
                    e[D_MARKED] |= bit;
                    marks = bit;
                    ret = "divergent";
                }
                put(e);
            } else {
                if (i >= 0 && (maskOf(e, i) & bit) != 0) {
                    // the same hash again: nothing to record, judged against the T of now
                } else {
                    if ((seen(e) & bit) != 0) {
                        throw Err.err("limit", "one digest per relayer per period");
                    }
                    if (i < 0) {
                        i = count(e);
                        e = java.util.Arrays.copyOf(e, e.length + D_LEN);
                        System.arraycopy(w, 0, e, D_HASHES + D_LEN * i, 4);
                    }
                    e[D_HASHES + D_LEN * i + 4] |= bit;
                    credit[0] = bit;
                }
                int n = Long.bitCount(maskOf(e, i) & active);
                if (e[D_ACCEPTED] > 0) {
                    ret = "accepted";
                } else if (n < t) {
                    credit[0] = 0L;
                    ret = "pending " + n;
                } else {
                    e[D_ACCEPTED] = i + 1;
                    long others = 0L;
                    for (int j = 0; j < count(e); j++) {
                        others |= j == i ? 0L : maskOf(e, j);
                    }
                    marks = others & ~maskOf(e, i) & ~e[D_MARKED];
                    e[D_MARKED] |= marks;
                    credit[0] = maskOf(e, i);
                    ret = "accepted";
                }
                put(e);
            }
            for (long m = marks; m != 0L; m &= m - 1) {
                mark(Long.numberOfTrailingZeros(m), period);
            }
            return ret;
        }

        /** Slot s was marked divergent for period. */
        private void mark(int s, long period) {
            if (hist[s] == 0) {
                top[s] = period;
                hist[s] = 1;
            } else if (period > top[s]) {
                long shift = period - top[s];
                hist[s] = shift >= 32 ? 1 : hist[s] << shift | 1;
                top[s] = period;
            } else if (top[s] - period < 32) {
                hist[s] |= 1 << (top[s] - period);
            }
        }

        /** The periods of the WINDOW ending at hour in which slot s was marked. */
        int marks(int s, long hour) {
            int c = 0;
            for (int k = 0; k < 32; k++) {
                if ((hist[s] >>> k & 1) != 0 && top[s] - k > hour - WINDOW) {
                    c++;
                }
            }
            return c;
        }

        /** Slot s is freed (its record left the mirror, Decision 8): its digests, marks and history go; empty hashes go. */
        void free(int s) {
            long keep = ~(1L << s);
            top[s] = 0L;
            hist[s] = 0;
            for (java.util.Map.Entry<Long, long[]> me : tallies.entrySet()) {
                long[] e = me.getValue();
                e[D_MARKED] &= keep;
                int acc = (int) e[D_ACCEPTED] - 1;
                long[] accW = acc >= 0 ? java.util.Arrays.copyOfRange(e, D_HASHES + D_LEN * acc, D_HASHES + D_LEN * acc + 4) : null;
                for (int j = count(e) - 1; j >= 0; j--) {
                    int o = D_HASHES + D_LEN * j;
                    e[o + 4] &= keep;
                    if (e[o + 4] == 0 && j != acc) {
                        long[] x = new long[e.length - D_LEN];
                        System.arraycopy(e, 0, x, 0, o);
                        System.arraycopy(e, o + D_LEN, x, o, e.length - o - D_LEN);
                        e = x;
                        if (j < acc) {
                            acc--;
                        }
                    }
                }
                if (accW != null) {
                    e[D_ACCEPTED] = find(e, accW) + 1;
                }
                me.setValue(e);
            }
        }

        private boolean wanted(Mirror mir, int s, long hour) {
            return mir.subject(s) && marks(s, hour) >= MARKS;
        }

        /**
         * The divergence flag of each wallet by its marks in the last WINDOW periods, each change charged to b before it (a
         * unit of b is a change): a wanted wallet not flagged goes `on` when the table has room (else it waits, nothing is
         * refused), a flagged wallet no longer wanted (marks aged out, record gone) goes `off`.
         */
        void flagWork(Flags f, Chan c, byte[] bridge, Mirror mir, long now, Budget b) {
            long hour = now / 3_600_000L;
            for (int s = 0; s < Mirror.MAX; s++) {
                long[] e = wanted(mir, s, hour) ? f.entries.get(Enc.of(mir.recs[s].node) + ":" + REASON) : null;
                if (wanted(mir, s, hour) && (e == null || e[1] == 0) && f.room(mir.recs[s].node, REASON, now)) {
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
                if (s >= 0 && wanted(mir, s, hour)) {
                    continue;
                }
                if (!b.take()) {
                    return;
                }
                f.set(n, REASON, false, now);
                f.emit(c, n, REASON, bridge);
            }
        }

        private static String slots(long mask) {
            StringBuilder b = new StringBuilder();
            for (long m = mask; m != 0L; m &= m - 1) {
                b.append(b.length() == 0 ? "" : ".").append(Long.numberOfTrailingZeros(m));
            }
            return b.toString();
        }

        private static String hashHex(long[] e, int i) {
            byte[] b = new byte[32];
            int o = D_HASHES + D_LEN * i;
            for (int k = 0; k < 32; k++) {
                b[k] = (byte) (e[o + k / 8] >>> (56 - 8 * (k % 8)));
            }
            return Enc.of(b);
        }

        /**
         * getDigests: one line per kept period, oldest first, `period|accepted|marked|hash/count/slots,...` (accepted: the
         * hash or empty; marked and slots: slot numbers joined by `.`; count: counted submitters of that hash).
         */
        String json(long counted) {
            StringBuilder sb = new StringBuilder();
            for (long[] e : tallies.values()) {
                sb.append(sb.length() == 0 ? "" : "\n").append(e[D_PERIOD]).append('|')
                        .append(e[D_ACCEPTED] > 0 ? hashHex(e, (int) e[D_ACCEPTED] - 1) : "").append('|').append(slots(e[D_MARKED])).append('|');
                for (int j = 0; j < count(e); j++) {
                    sb.append(j == 0 ? "" : ",").append(hashHex(e, j)).append('/').append(Long.bitCount(maskOf(e, j) & counted))
                            .append('/').append(slots(maskOf(e, j)));
                }
            }
            return sb.toString();
        }

        // ---- the digests' own participation (source 6 for Rewards; plan Task 31b) ----
        static final int P_KEPT = 4;
        static final long EPOCH_MS = 7L * 86_400_000L;
        static final long HOUR_MS = 3_600_000L;
        static final long PART_MS = 600_000L;
        long lastHour = -1L;
        /** The two open epochs by (epoch & 1): their number (-1 none) and the per-slot done and expected counts. */
        final long[] ep = {-1L, -1L};
        final long[][] done = new long[2][Mirror.MAX];
        final long[][] exp = new long[2][Mirror.MAX];
        /** Closed epoch -> getParticipation text `epoch|source|payloadHash|payload`. */
        final java.util.TreeMap<Long, String> closed = new java.util.TreeMap<>();

        static long epochOf(long now, long t0) {
            return now < t0 ? 0L : (now - t0) / EPOCH_MS;
        }

        private int bucket(long e) {
            int b = (int) (e & 1L);
            if (ep[b] != e) {
                ep[b] = e;
                java.util.Arrays.fill(done[b], 0L);
                java.util.Arrays.fill(exp[b], 0L);
            }
            return b;
        }

        /** The first call of an hour adds one expected digest to each counted slot of the current epoch (one unit of b). */
        void expect(long now, long t0, long counted, Budget b) {
            long hour = now / HOUR_MS;
            if (hour == lastHour || !b.take()) {
                return;
            }
            lastHour = hour;
            int k = bucket(epochOf(now, t0));
            for (long m = counted; m != 0L; m &= m - 1) {
                exp[k][Long.numberOfTrailingZeros(m)]++;
            }
        }

        /** A fresh digest of the Active member in slot s. */
        void digestDone(int s, long now, long t0) {
            done[bucket(epochOf(now, t0))][s]++;
        }

        /** Slot s is freed (its record left the mirror): its counts go. */
        void freeCounts(int s) {
            for (int k = 0; k < 2; k++) {
                done[k][s] = 0L;
                exp[k][s] = 0L;
            }
        }

        /** Closes the open epochs ended 10 minutes ago, the older first (one unit of b each): payload, getParticipation text, record. */
        void closeEpochs(long now, long t0, byte[][] members, Mirror mir, Chan c, byte[] bridge, Budget b) {
            for (int n = 0; n < 2; n++) {
                int k = ep[0] >= 0L && (ep[1] < 0L || ep[0] < ep[1]) ? 0 : 1;
                long e = ep[k];
                if (e < 0L || t0 + (e + 1) * EPOCH_MS + PART_MS > now || !b.take()) {
                    return;
                }
                StringBuilder s = new StringBuilder();
                long expected = 0L;
                for (byte[] node : members) {
                    int m = mir.slot(node);
                    if (m >= 0 && exp[k][m] > 0L) {
                        s.append(s.length() == 0 ? "" : ",").append(Enc.encode(node)).append(':')
                                .append(Math.min(done[k][m], exp[k][m])).append(':').append(exp[k][m]);
                        expected += exp[k][m];
                    }
                }
                ep[k] = -1L;
                if (expected > 0L) {
                    String payload = s.toString();
                    String f = e + "|" + SOURCE + "|" + Enc.of(Enc.text(payload));
                    c.add(e + ":" + SOURCE, Cert.hashStruct(Cert.parse("Participation", f, payload, bridge)));
                    closed.put(e, f + "|" + payload);
                    if (closed.size() > P_KEPT) {
                        closed.remove(closed.firstKey());
                    }
                }
            }
        }

    }
