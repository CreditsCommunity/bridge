//! module: Tallies
//! requires: Cert Enc Err Mirror
    /**
     * The submissions of one exact-payload key (kind, period, chunk): at most Tallies.MAX_HASHES payload hashes in
     * insertion order, each with the mask of its submitter slots and a state (OPEN; ACCEPTED: a chunk waiting for the
     * other chunk of its list; DONE). evicted: the slots whose hash was evicted; they may rejoin a present hash, never
     * add one (so fewer than T attackers cannot churn the honest hash out). Called ExactTally (legacy `Tally`).
     */
    static final class ExactTally implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final byte OPEN = 0, ACCEPTED = 1, DONE = 2;
        final long period;
        long[] words = new long[0];     // 4 big-endian 64-bit words per hash
        long[] masks = new long[0];     // submitter slots per hash
        byte[] states = new byte[0];    // per hash: OPEN, ACCEPTED, DONE
        byte[][] info = new byte[0][];  // per hash, free for the owner of the kind (participation: listHash, count, keys)
        long evicted;

        ExactTally(long period) {
            this.period = period;
        }

        int n() {
            return masks.length;
        }

        long seen() {
            long s = 0L;
            for (long m : masks) {
                s |= m;
            }
            return s;
        }

        /** The hash h (32 bytes) as four words. */
        static long[] words(byte[] h) {
            long[] w = new long[4];
            for (int i = 0; i < 32; i++) {
                w[i / 8] = w[i / 8] << 8 | (h[i] & 0xff);
            }
            return w;
        }

        int find(long[] w) {
            for (int i = 0; i < masks.length; i++) {
                int o = 4 * i;
                if (words[o] == w[0] && words[o + 1] == w[1] && words[o + 2] == w[2] && words[o + 3] == w[3]) {
                    return i;
                }
            }
            return -1;
        }

        void append(long[] w) {
            int n = masks.length;
            words = java.util.Arrays.copyOf(words, 4 * n + 4);
            System.arraycopy(w, 0, words, 4 * n, 4);
            masks = java.util.Arrays.copyOf(masks, n + 1);
            states = java.util.Arrays.copyOf(states, n + 1);
            info = java.util.Arrays.copyOf(info, n + 1);
        }

        void removeAt(int i) {
            int n = masks.length;
            long[] w = new long[4 * n - 4];
            System.arraycopy(words, 0, w, 0, 4 * i);
            System.arraycopy(words, 4 * i + 4, w, 4 * i, 4 * (n - i - 1));
            words = w;
            long[] m = new long[n - 1];
            byte[] s = new byte[n - 1];
            byte[][] f = new byte[n - 1][];
            for (int j = 0, k = 0; j < n; j++) {
                if (j != i) {
                    m[k] = masks[j];
                    s[k] = states[j];
                    f[k++] = info[j];
                }
            }
            masks = m;
            states = s;
            info = f;
        }

        String hashHex(int i) {
            byte[] b = new byte[32];
            for (int k = 0; k < 32; k++) {
                b[k] = (byte) (words[4 * i + k / 8] >>> (56 - 8 * (k % 8)));
            }
            return Enc.of(b);
        }
    }

    /**
     * The per-element tally of a list kind for one period: subjects are dense indices (the mirror slot), each with
     * `indices` values; per (subject, index) a yes-mask, a no-mask and the decided outcome. `u` sets neither mask.
     */
    static final class ElemTally implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        final long period;
        final int subjects;
        final int indices;
        long submitted;                 // slots that submitted for this (kind, period)
        final long[] cells;             // [2 * (subject * indices + index)] yes, [+1] no
        final byte[] decided;           // [subject * indices + index]: 0 open, Tallies.YES, Tallies.NO

        ElemTally(long period, int subjects, int indices) {
            this.period = period;
            this.subjects = subjects;
            this.indices = indices;
            cells = new long[2 * subjects * indices];
            decided = new byte[subjects * indices];
        }
    }

    /**
     * The pending tallies of a contract (plan Task 27; shared by Attest and Tally): exact-payload tallies by
     * "kind|period|chunk" and element tallies by "kind|period". A submitter is a slot 0..63 (the mirror slot of its
     * node wallet); every method is the same rule for every kind, and the kinds' geometry (chunks, periods, subjects)
     * comes from the caller. Interface:
     *
     *   acceptance      accepted(votes, attesters, n, positive): positive at T(n), negative at a majority of n;
     *   exact payloads  submitExact (4 hashes per key, eviction, rejoin), tally, json, removePeriod,
     *                   removeBefore;
     *   element lists   submitElements, masks, decided, decide, submitted, differs, divergencePairs, clearSubject;
     *   slot lifecycle  clearSubmitter (a slot's submissions and evictions leave every tally).
     */
    static final class Tallies implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int YES = 1, NO = 2;
        static final int MAX_HASHES = 4;

        final java.util.TreeMap<String, ExactTally> exact = new java.util.TreeMap<>();
        final java.util.TreeMap<String, ElemTally> elems = new java.util.TreeMap<>();

        /**
         * The acceptance rule (§5.9.1): a positive value at popcount(votes & attesters) >= T(n), a negative one at more
         * than n/2, n = the members of the copy.
         */
        static boolean accepted(long votes, long attesters, int n, boolean positive) {
            int c = Long.bitCount(votes & attesters);
            return positive ? c >= Cert.threshold(n) : 2 * c > n;
        }

        static long bit(int slot) {
            if (slot < 0 || slot >= Mirror.MAX) {
                throw Err.err("not relayer", "no relayer slot");
            }
            return 1L << slot;
        }

        static String key(String kind, long period, int chunk) {
            return kind + "|" + period + "|" + chunk;
        }

        static String elemKey(String kind, long period) {
            return kind + "|" + period;
        }

        /** The entries of one kind: keys "kind|..." ('}' follows '|'). */
        private static <V> java.util.SortedMap<String, V> ofKind(java.util.TreeMap<String, V> m, String kind) {
            return m.subMap(kind + "|", kind + "}");
        }

        /**
         * Room for a new period of kind in an exact or an element map: with the period present nothing changes; below
         * max periods a new one is added; at max, drop = true removes the oldest (`time` when the new one is older than
         * all), drop = false is `limit`. Changes nothing when it throws.
         */
        private <V> void room(java.util.TreeMap<String, V> m, String kind, long period, int max, boolean drop, boolean isExact) {
            java.util.TreeSet<Long> seen = new java.util.TreeSet<>();
            for (java.util.Map.Entry<String, V> e : ofKind(m, kind).entrySet()) {
                seen.add(isExact ? ((ExactTally) e.getValue()).period : ((ElemTally) e.getValue()).period);
            }
            if (seen.contains(period) || seen.size() < max) {
                return;
            }
            if (!drop) {
                throw Err.err("limit", "periods");
            }
            if (period < seen.first()) {
                throw Err.err("time", "period");
            }
            removePeriod(kind, seen.first());
        }

        /**
         * Records slot's submission of payloadHash for (kind, period, chunk) and returns that hash's submitter mask, or 0
         * when nothing was recorded because slot was evicted from this key and the hash is absent (it may only rejoin a
         * present hash: re-send while not counted). One submission per slot and key: a slot that backs a hash may send
         * the same hash again, which records nothing and returns the mask, so the caller re-evaluates the tally against
         * the T of now (a threshold drop); another hash is `limit`. A fifth distinct hash evicts the OPEN hash with the
         * fewest `counted` submitters (ties: the newest), whose submitters become evicted; with no OPEN hash to evict,
         * `limit`. chunk is below maxChunks (`limit`); a new period is made room for by room(maxPeriods, drop).
         */
        long submitExact(String kind, long period, int chunk, byte[] payloadHash, int slot, long counted, int maxChunks,
                         int maxPeriods, boolean drop) {
            long bit = bit(slot);
            if (chunk < 0 || chunk >= maxChunks) {
                throw Err.err("limit", "chunk");
            }
            String key = key(kind, period, chunk);
            ExactTally t = exact.get(key);
            long[] w = ExactTally.words(payloadHash);
            int i = t == null ? -1 : t.find(w);
            if (t != null && (t.seen() & bit) != 0) {
                if (i >= 0 && (t.masks[i] & bit) != 0) {
                    return t.masks[i];              // the same hash again: nothing new, re-evaluated by the caller
                }
                throw Err.err("limit", "submitted");
            }
            if (i < 0 && t != null && (t.evicted & bit) != 0) {
                return 0L;
            }
            int victim = -1;
            if (i < 0 && t != null && t.n() >= MAX_HASHES) {
                victim = weakest(t, counted);
                if (victim < 0) {
                    throw Err.err("limit", "accepted");
                }
            }
            if (t == null) {
                room(exact, kind, period, maxPeriods, drop, true);
                t = new ExactTally(period);
                exact.put(key, t);
            }
            if (i < 0) {
                if (victim >= 0) {
                    t.evicted |= t.masks[victim];
                    t.removeAt(victim);
                }
                t.append(w);
                i = t.n() - 1;
            }
            t.masks[i] |= bit;
            return t.masks[i];
        }

        /** The OPEN hash with the fewest counted submitters (ties: the newest), or -1. */
        private static int weakest(ExactTally t, long counted) {
            int best = -1;
            int min = Integer.MAX_VALUE;
            for (int i = 0; i < t.n(); i++) {
                int c = Long.bitCount(t.masks[i] & counted);
                if (t.states[i] == ExactTally.OPEN && c <= min) {
                    min = c;
                    best = i;
                }
            }
            return best;
        }

        ExactTally tally(String kind, long period, int chunk) {
            return exact.get(key(kind, period, chunk));
        }

        /** Drops every tally of (kind, period). */
        void removePeriod(String kind, long period) {
            java.util.Iterator<ExactTally> it = ofKind(exact, kind).values().iterator();
            while (it.hasNext()) {
                if (it.next().period == period) {
                    it.remove();
                }
            }
            elems.remove(elemKey(kind, period));
        }

        /** Drops every tally of a kind whose period is below min. */
        void removeBefore(String kind, long min) {
            java.util.Iterator<ExactTally> it = ofKind(exact, kind).values().iterator();
            while (it.hasNext()) {
                if (it.next().period < min) {
                    it.remove();
                }
            }
            java.util.Iterator<ElemTally> ie = ofKind(elems, kind).values().iterator();
            while (ie.hasNext()) {
                if (ie.next().period < min) {
                    ie.remove();
                }
            }
        }

        /**
         * Records slot's list submission for (kind, period): values[i][index] is 1, 0 or -1 (`u`, sets nothing) for
         * subjects[i] (dense indices below nSubjects, `nIndices` values each). One submission per slot and (kind, period)
         * (`limit`). A new period drops the oldest at maxPeriods (`time` when older than all). Changes nothing when it
         * throws.
         */
        void submitElements(String kind, long period, int slot, int[] subjects, int[][] values, int nSubjects, int nIndices,
                            int maxPeriods) {
            long bit = bit(slot);
            ElemTally e = elems.get(elemKey(kind, period));
            if (e != null && (e.submitted & bit) != 0) {
                throw Err.err("limit", "submitted");
            }
            if (subjects.length != values.length) {
                throw Err.err("mismatch", "length");
            }
            if (e == null) {
                room(elems, kind, period, maxPeriods, true, false);
                e = new ElemTally(period, nSubjects, nIndices);
                elems.put(elemKey(kind, period), e);
            }
            e.submitted |= bit;
            for (int i = 0; i < subjects.length; i++) {
                for (int k = 0; k < nIndices; k++) {
                    int cell = subjects[i] * nIndices + k;
                    if (values[i][k] == 1) {
                        e.cells[2 * cell] |= bit;
                    } else if (values[i][k] == 0) {
                        e.cells[2 * cell + 1] |= bit;
                    }
                }
            }
        }

        /**
         * True when slot has submitted for (kind, period) exactly these values: every listed subject's cells hold the 1, 0
         * or `u` of values and no other subject has a bit of slot. A re-send of the same list (§5.9.1) records nothing.
         */
        boolean sameElements(String kind, long period, int slot, int[] subjects, int[][] values, int nSubjects, int nIndices) {
            ElemTally e = elems.get(elemKey(kind, period));
            long bit = bit(slot);
            if (e == null || (e.submitted & bit) == 0) {
                return false;
            }
            int[][] want = new int[nSubjects][nIndices];
            for (int[] w : want) {
                java.util.Arrays.fill(w, -1);
            }
            for (int i = 0; i < subjects.length; i++) {
                want[subjects[i]] = values[i];
            }
            for (int s = 0; s < nSubjects; s++) {
                for (int k = 0; k < nIndices; k++) {
                    int cell = s * nIndices + k;
                    int have = (e.cells[2 * cell] & bit) != 0 ? 1 : (e.cells[2 * cell + 1] & bit) != 0 ? 0 : -1;
                    if (have != want[s][k]) {
                        return false;
                    }
                }
            }
            return true;
        }

        private ElemTally elem(String kind, long period, int subject, int index) {
            ElemTally e = elems.get(elemKey(kind, period));
            return e == null || subject < 0 || subject >= e.subjects || index < 0 || index >= e.indices ? null : e;
        }

        /** {yesMask, noMask} of one element; zeros when nothing was submitted. */
        long[] masks(String kind, long period, int subject, int index) {
            ElemTally e = elem(kind, period, subject, index);
            if (e == null) {
                return new long[2];
            }
            int cell = subject * e.indices + index;
            return new long[] {e.cells[2 * cell], e.cells[2 * cell + 1]};
        }

        int decided(String kind, long period, int subject, int index) {
            ElemTally e = elem(kind, period, subject, index);
            return e == null ? 0 : e.decided[subject * e.indices + index];
        }

        void decide(String kind, long period, int subject, int index, int outcome) {
            ElemTally e = elem(kind, period, subject, index);
            e.decided[subject * e.indices + index] = (byte) outcome;
        }

        long submitted(String kind, long period) {
            ElemTally e = elems.get(elemKey(kind, period));
            return e == null ? 0L : e.submitted;
        }

        /** True when slot's value for a decided element of day differs from the decided one (`u` never does). */
        boolean differs(String kind, long day, int slot, int subject, int index) {
            int d = decided(kind, day, subject, index);
            long[] m = masks(kind, day, subject, index);
            long bit = 1L << slot;
            return d == YES && (m[1] & bit) != 0 || d == NO && (m[0] & bit) != 0;
        }

        /**
         * A divergence of slot on element (subject, index) of day was just established: the number of neighbouring days
         * (day - 1, day + 1, still kept) on which slot also differed on the same element. Each pair of consecutive days is
         * so counted once, when its second divergence is established (§5.9.1: a value is divergent only on two
         * consecutive days).
         */
        int divergencePairs(String kind, long day, int slot, int subject, int index) {
            return (differs(kind, day - 1, slot, subject, index) ? 1 : 0)
                    + (differs(kind, day + 1, slot, subject, index) ? 1 : 0);
        }

        /** A subject changes hands (its record is a new life): its values and decisions leave every pending period. */
        void clearSubject(int subject) {
            for (ElemTally e : elems.values()) {
                for (int k = 0; k < e.indices && subject < e.subjects; k++) {
                    int cell = subject * e.indices + k;
                    e.cells[2 * cell] = 0L;
                    e.cells[2 * cell + 1] = 0L;
                    e.decided[cell] = 0;
                }
            }
        }

        /** A slot is freed: its submissions and evictions leave every tally (a submitter, never a subject here). */
        void clearSubmitter(int slot) {
            long keep = ~bit(slot);
            for (ExactTally t : exact.values()) {
                t.evicted &= keep;
                for (int i = 0; i < t.n(); i++) {
                    t.masks[i] &= keep;
                }
            }
            for (ElemTally e : elems.values()) {
                e.submitted &= keep;
                for (int i = 0; i < e.cells.length; i++) {
                    e.cells[i] &= keep;
                }
            }
        }

        /**
         * getAttestation, text: the first line is kind|period|chunk|evicted (evicted: the slots evicted and not counted now:
         * they re-send, `,`-joined, ascending, empty when none), then one line per hash, `\n`-joined: hash|count|slots|state
         * (count: counted submitters; slots: the submitters' slots, `,`-joined; state open|accepted|done). "" when nothing is
         * pending for the key.
         */
        String text(String kind, long period, int chunk, long counted) {
            ExactTally t = tally(kind, period, chunk);
            if (t == null) {
                return "";
            }
            StringBuilder b = new StringBuilder(kind).append('|').append(period).append('|').append(chunk).append('|')
                    .append(slots(t.evicted & ~t.seen()));
            String[] st = {"open", "accepted", "done"};
            for (int i = 0; i < t.n(); i++) {
                b.append('\n').append(t.hashHex(i)).append('|').append(Long.bitCount(t.masks[i] & counted)).append('|')
                        .append(slots(t.masks[i])).append('|').append(st[t.states[i]]);
            }
            return b.toString();
        }

        /** The slots of a mask, `,`-joined, ascending. */
        static String slots(long mask) {
            StringBuilder b = new StringBuilder();
            for (long m = mask; m != 0; m &= m - 1) {
                b.append(b.length() > 0 ? "," : "").append(Long.numberOfTrailingZeros(m));
            }
            return b.toString();
        }
    }
