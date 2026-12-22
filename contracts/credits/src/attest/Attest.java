//! module: Attest
//! requires: Cert Enc Err Mirror Recs Tallies Trust
    /**
     * Attest's two kinds (spec §5.9.1; legacy `Attest` flows, Tasks 4, 7, 9): `conditions` and `participation`, on the
     * pending tallies of `Tallies` and the report window of `Trust`. A submitter and a subject are mirror slots; the
     * caller (Outer) passes `me` (the slot of the member who calls), `attesters` (the slots of the copy's members) and
     * n (the copy's member count: thresholds are those of the copy, T(n) positive, a majority negative).
     *
     * conditions: `relayerId:DTFB,...` for today or yesterday, sorted by id, once each, every id a subject (Applied,
     * Active or Inactive in the mirror), the submitter's own entry `uuuu`; each of D delegations, T trusted, F full node
     * and B bond (read by the relayers from Bonds' getBond and getKey) is `1`, `0` or `u`. Tallied per element: positive
     * at T, negative at a majority, decided once. A day with the four decided true continues the ok run; one decided false
     * continues the fail run (and counts a decided day in failDays: 30 of them raise the conditions flag, Task 28); an
     * undecided day extends neither. A value that differs from the decided one on two consecutive days is a condition
     * divergence of its submitter (diverge[slot], rewards only: it never feeds a status rule).
     *
     * participation: `day|chunkIndex|chunkCount|listHash|w1,...` for one of the 30 days before today, any order, at most
     * 128 wallets in at most 2 chunks of 64: any report accepted at T counts for its day, reports OR-ed (Trust).
     */
    static final class Attest implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final String K_CONDITIONS = "conditions";
        static final String K_PARTICIPATION = "participation";
        static final int ELEMS = 4;
        static final int CHUNK = 64;
        static final int MAX_WALLETS = 128;
        static final int MAX_BODIES = 8;
        static final int PERIODS = 2;
        static final long DAY_MS = 86_400_000L;
        final Tallies tallies = new Tallies();
        /** Per mirror slot, as a subject: the ok and fail runs (ms of the first day), the last decided day, decided false days. */
        final long[] okSince = new long[Mirror.MAX];
        final long[] failSince = new long[Mirror.MAX];
        final long[] acceptedDay = new long[Mirror.MAX];
        final int[] failDays = new int[Mirror.MAX];
        /** Per mirror slot, as a submitter: condition divergences counted (kept across a new life of the record). */
        final int[] diverge = new int[Mirror.MAX];
        /** Per slot, as a submitter: the last day its conditions (today's) and its report (yesterday's) counted for participation. */
        final long[] condDay = new long[Mirror.MAX];
        final long[] repDay = new long[Mirror.MAX];
        /** Per slot, as a submitter: divergences counted since Outputs last took them (each costs one done in the open epoch). */
        final int[] penal = new int[Mirror.MAX];

        static boolean isKind(String kind) {
            return K_CONDITIONS.equals(kind) || K_PARTICIPATION.equals(kind);
        }

        /** A decimal integer of 1-18 digits without sign or leading zeros (`mismatch` otherwise). */
        static long number(String s) {
            boolean ok = s.length() > 0 && s.length() <= 18 && (s.length() == 1 || s.charAt(0) != '0');
            for (int i = 0; ok && i < s.length(); i++) {
                ok = s.charAt(i) >= '0' && s.charAt(i) <= '9';
            }
            if (!ok) {
                throw Err.err("mismatch", "a decimal number");
            }
            return Long.parseLong(s);
        }

        /** Slot s is freed: nothing it submitted or was counted for stays. */
        void free(int s) {
            tallies.clearSubmitter(s);
            diverge[s] = 0;
            condDay[s] = 0L;
            repDay[s] = 0L;
            penal[s] = 0;
            reset(s);
        }

        /** Slot s counts today's conditions or yesterday's report for participation once per day: true the first time. */
        boolean credit(int s, boolean conditions, long day) {
            long[] a = conditions ? condDay : repDay;
            if (a[s] >= day) {
                return false;
            }
            a[s] = day;
            return true;
        }

        /** The subject of slot s is a new life: its values, decisions and runs go. */
        void reset(int s) {
            tallies.clearSubject(s);
            okSince[s] = 0L;
            failSince[s] = 0L;
            acceptedDay[s] = 0L;
            failDays[s] = 0;
        }

        // ---- conditions ----------------------------------------------------------------------------------

        /** The outcome of element (slot, k) of day by the rule now: YES, NO or 0. */
        private int outcome(long day, int slot, int k, long attesters, int n) {
            long[] m = tallies.masks(K_CONDITIONS, day, slot, k);
            if (Tallies.accepted(m[0], attesters, n, true)) {
                return Tallies.YES;
            }
            return Tallies.accepted(m[1], attesters, n, false) ? Tallies.NO : 0;
        }

        /**
         * conditions: parses the payload, records the submission and decides every element of it by the rule now (a
         * decided element is final); a day that is decided for a subject updates its runs. The same payload again records
         * nothing and is judged by the rule of now (§5.9.1: a threshold that dropped decides it); another is `limit`. Returns "accepted" when
         * every definite value of the payload is decided, else "pending k" (k submitters counted).
         */
        String conditions(Mirror mir, int me, long period, String payload, long today, long attesters, int n) {
            if (period != today && period != today - 1) {
                throw Err.err("time", "period");
            }
            String[] items = payload.split(",", -1);
            if (items.length > Mirror.MAX) {
                throw Err.err("limit", "entries");
            }
            int[] subjects = new int[items.length];
            int[][] values = new int[items.length][];
            long prev = -1L;
            for (int i = 0; i < items.length; i++) {
                String it = items[i];
                int c = it.indexOf(':');
                if (c < 0 || it.length() != c + 1 + ELEMS) {
                    throw Err.err("mismatch", "entry");
                }
                long id = number(it.substring(0, c));
                if (id <= prev) {
                    throw Err.err("mismatch", "order");
                }
                prev = id;
                int s = mir.slotOfId(id);
                if (s < 0 || !mir.subject(s)) {
                    throw Err.err("mismatch", "subject");
                }
                values[i] = new int[ELEMS];
                for (int k = 0; k < ELEMS; k++) {
                    char ch = it.charAt(c + 1 + k);
                    if (ch != '1' && ch != '0' && ch != 'u') {
                        throw Err.err("mismatch", "value");
                    }
                    values[i][k] = ch == '1' ? 1 : ch == '0' ? 0 : -1;
                    if (s == me && values[i][k] >= 0) {
                        throw Err.err("mismatch", "own entry");
                    }
                }
                subjects[i] = s;
            }
            tallies.removeBefore(K_CONDITIONS, today - 1);
            boolean resend = tallies.sameElements(K_CONDITIONS, period, me, subjects, values, Mirror.MAX, ELEMS);
            if (!resend) {
                tallies.submitElements(K_CONDITIONS, period, me, subjects, values, Mirror.MAX, ELEMS, PERIODS);
            }
            int definite = 0;
            int open = 0;
            for (int i = 0; i < subjects.length; i++) {
                int s = subjects[i];
                boolean changed = false;
                for (int k = 0; k < ELEMS; k++) {
                    int d = tallies.decided(K_CONDITIONS, period, s, k);
                    if (d == 0) {
                        d = outcome(period, s, k, attesters, n);
                        if (d != 0) {
                            tallies.decide(K_CONDITIONS, period, s, k, d);
                            changed = true;
                            long[] m = tallies.masks(K_CONDITIONS, period, s, k);
                            diverged((d == Tallies.YES ? m[1] : m[0]) & attesters, period, s, k);
                        }
                    } else if (!resend && tallies.differs(K_CONDITIONS, period, me, s, k)) {
                        diverged(1L << me & attesters, period, s, k);
                    }
                    if (values[i][k] >= 0) {
                        definite++;
                        open += d == 0 ? 1 : 0;
                    }
                }
                if (changed) {
                    run(s, period);
                }
            }
            return definite > 0 && open == 0 ? "accepted"
                    : "pending " + Long.bitCount(tallies.submitted(K_CONDITIONS, period) & attesters);
        }

        /** The slots of mask differ from the decided value of (subject, index) on day: one divergence per pair of consecutive days. */
        private void diverged(long mask, long day, int subject, int index) {
            for (long m = mask; m != 0; m &= m - 1) {
                int slot = Long.numberOfTrailingZeros(m);
                int k = tallies.divergencePairs(K_CONDITIONS, day, slot, subject, index);
                diverge[slot] += k;
                penal[slot] += k;
            }
        }

        /**
         * The runs after a decision about subject s on day: all four true continues or starts the ok run and ends the
         * fail run; one false does the reverse, counting the day once in failDays; undecided values change nothing, and
         * a day before the last decided one changes nothing.
         */
        private void run(int s, long day) {
            int ok = 0;
            boolean fail = false;
            for (int k = 0; k < ELEMS; k++) {
                int d = tallies.decided(K_CONDITIONS, day, s, k);
                ok += d == Tallies.YES ? 1 : 0;
                fail |= d == Tallies.NO;
            }
            if (!fail && ok < ELEMS || day < acceptedDay[s]) {
                return;
            }
            if (fail) {
                if (failSince[s] == 0) {
                    failSince[s] = day * DAY_MS;
                    failDays[s] = 1;
                } else if (day > acceptedDay[s]) {
                    failDays[s]++;
                }
                okSince[s] = 0;
            } else {
                if (okSince[s] == 0) {
                    okSince[s] = day * DAY_MS;
                }
                failSince[s] = 0;
                failDays[s] = 0;
            }
            acceptedDay[s] = day;
        }

        /** The decided values of subject s on day as `1`, `0` or `u`, four characters. */
        String text(int s, long day) {
            char[] c = new char[ELEMS];
            for (int k = 0; k < ELEMS; k++) {
                int d = s < 0 ? 0 : tallies.decided(K_CONDITIONS, day, s, k);
                c[k] = d == Tallies.YES ? '1' : d == Tallies.NO ? '0' : 'u';
            }
            return new String(c);
        }

        // ---- participation -------------------------------------------------------------------------------

        /**
         * participation: parses the payload and its chunk, records the submission and applies the list when a hash is
         * accepted at T: a whole list at once, one of two chunks when the other chunk of the same (listHash, count) is
         * accepted too; the two must form one sorted list whose keccak is listHash (`mismatch`). Every accepted list is
         * OR-ed into the trusted days. Returns "evicted" (nothing recorded), "pending k" or "accepted".
         */
        String participation(Trust trust, int me, long period, String payload, long today, long attesters, int n) {
            String[] f = payload.split("\\|", -1);
            if (f.length != 5) {
                throw Err.err("mismatch", "fields");
            }
            long day = number(f[0]);
            if (day != period) {
                throw Err.err("mismatch", "day");
            }
            int chunk = (int) Math.min(number(f[1]), 99L);
            int count = (int) Math.min(number(f[2]), 99L);
            if (count < 1 || count > MAX_WALLETS / CHUNK || chunk >= count) {
                throw Err.err("mismatch", "chunk");
            }
            byte[] listHash = Enc.bytes(f[3], 32, "mismatch");
            String[] ws = f[4].isEmpty() ? new String[0] : f[4].split(",", -1);
            if (ws.length > CHUNK || (chunk < count - 1 && ws.length != CHUNK) || (ws.length == 0 && count != 1)) {
                throw Err.err("mismatch", "wallets");
            }
            byte[] keys = new byte[32 * ws.length];
            for (int i = 0; i < ws.length; i++) {
                System.arraycopy(Enc.credits(ws[i]), 0, keys, 32 * i, 32);
            }
            if (!sortedKeys(keys)) {
                throw Err.err("mismatch", "order");
            }
            if (day >= today || day < today - Trust.WINDOW) {
                throw Err.err("time", "day");
            }
            if (count == 1 && !java.util.Arrays.equals(Enc.hash(keys), listHash)) {
                throw Err.err("mismatch", "listHash");
            }
            byte[] hash = Enc.hash(payload.getBytes(java.nio.charset.StandardCharsets.US_ASCII));
            tallies.removeBefore(K_PARTICIPATION, today - Trust.WINDOW);
            long mask = tallies.submitExact(K_PARTICIPATION, day, chunk, hash, me, attesters, MAX_WALLETS / CHUNK,
                    Trust.WINDOW, false);
            if (mask == 0L) {
                return "evicted";
            }
            ExactTally t = tallies.tally(K_PARTICIPATION, day, chunk);
            int i = t.find(ExactTally.words(hash));
            if (t.states[i] != ExactTally.OPEN) {
                return "accepted";
            }
            if (!Tallies.accepted(mask, attesters, n, true)) {
                return "pending " + Long.bitCount(mask & attesters);
            }
            byte[] head = java.util.Arrays.copyOf(listHash, 33);
            head[32] = (byte) count;
            if (count == 1) {
                trust.acceptReport(day, keys, today);
                t.states[i] = ExactTally.DONE;
                t.info[i] = head;
                return "accepted";
            }
            ExactTally o = tallies.tally(K_PARTICIPATION, day, 1 - chunk);
            boolean candidate = false;
            for (int j = 0; o != null && j < o.n(); j++) {
                if (o.states[j] != ExactTally.ACCEPTED || !java.util.Arrays.equals(java.util.Arrays.copyOf(o.info[j], 33), head)) {
                    continue;
                }
                candidate = true;
                byte[] theirs = java.util.Arrays.copyOfRange(o.info[j], 33, o.info[j].length);
                byte[] all = chunk == 0 ? Enc.concat(keys, theirs) : Enc.concat(theirs, keys);
                if (sortedKeys(all) && java.util.Arrays.equals(Enc.hash(all), listHash)) {
                    trust.acceptReport(day, all, today);
                    t.states[i] = ExactTally.DONE;
                    t.info[i] = head;
                    o.states[j] = ExactTally.DONE;
                    o.info[j] = head;
                    return "accepted";
                }
            }
            if (candidate) {
                throw Err.err("mismatch", "chunks");
            }
            if (waiting() >= MAX_BODIES) {
                throw Err.err("limit", "bodies");
            }
            t.states[i] = ExactTally.ACCEPTED;
            t.info[i] = Enc.concat(head, keys);
            return "accepted";
        }

        /** Report chunks accepted and waiting for their other chunk. */
        int waiting() {
            int n = 0;
            for (ExactTally t : tallies.exact.values()) {
                for (byte s : t.states) {
                    n += s == ExactTally.ACCEPTED ? 1 : 0;
                }
            }
            return n;
        }

        /** Raw 32-byte keys, strictly ascending as unsigned bytes (the order of wallet lists). */
        static boolean sortedKeys(byte[] keys) {
            for (int i = 32; i < keys.length; i += 32) {
                if (Recs.cmp(keys, i, Recs.slice(keys, i - 32, 32), 32) <= 0) {
                    return false;
                }
            }
            return true;
        }
    }
