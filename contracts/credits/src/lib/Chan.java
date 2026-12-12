//! module: Chan
//! requires: Enc Err
    /**
     * One channel end (plan Decision 18, spec §7.11): a count and an order-independent accumulator acc =
     * (acc + uint256(keccak256(channelId ‖ keccak256(key text) ‖ recordHash))) mod 2^256, channelId =
     * keccak256(UTF-8 channel name). A source adds each record it emits, a target each record on first
     * receipt (also one it counts without applying). Equal (count, acc) means the same set of records in
     * any order. An alarm only: nothing is ever refused because of it. Rendered by hand (no Json: Custody).
     */
    static final class Chan implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int SOURCE = 0;
        static final int TARGET = 1;
        final byte[] id;
        long count;
        final byte[] acc = new byte[32];

        Chan(String name) {
            id = Enc.hash(name.getBytes(java.nio.charset.StandardCharsets.UTF_8));
        }

        /** Adds one record: its key text (Decision 7) and its 32-byte recordHash (`state` otherwise). */
        void add(String keyText, byte[] recordHash) {
            if (recordHash.length != 32) {
                throw Err.err("state", "record hash");
            }
            byte[] t = Enc.hash(id, Enc.hash(keyText.getBytes(java.nio.charset.StandardCharsets.UTF_8)), recordHash);
            int c = 0;
            for (int i = 31; i >= 0; i--) {
                c += (acc[i] & 0xff) + (t[i] & 0xff);
                acc[i] = (byte) c;
                c >>>= 8;
            }
            count++;
        }

        /** count (decimal) and acc (0x + 64 hex, big-endian): getChannels and the snapshot words. */
        String[] words() {
            return new String[] {Long.toString(count), Enc.of(acc)};
        }

        /** getChannels: [{"channel","role","counter","acc"}] in the given (table) order. */
        static String json(String[] names, int[] roles, Chan[] ends) {
            StringBuilder b = new StringBuilder("[");
            for (int i = 0; i < ends.length; i++) {
                String[] w = ends[i].words();
                b.append(i == 0 ? "{\"channel\":\"" : ",{\"channel\":\"").append(names[i]).append("\",\"role\":\"")
                        .append(roles[i] == SOURCE ? "source" : "target").append("\",\"counter\":").append(w[0])
                        .append(",\"acc\":\"").append(w[1]).append("\"}");
            }
            return b.append(']').toString();
        }

        /** Custody's getChannels: one channel|role|counter|acc line per end, joined by \n. */
        static String text(String[] names, int[] roles, Chan[] ends) {
            StringBuilder b = new StringBuilder();
            for (int i = 0; i < ends.length; i++) {
                String[] w = ends[i].words();
                b.append(i == 0 ? "" : "\n").append(names[i]).append(roles[i] == SOURCE ? "|source|" : "|target|")
                        .append(w[0]).append('|').append(w[1]);
            }
            return b.toString();
        }
    }

    /**
     * The received-seq dedup window of a superseding target (plan Decision 18, spec §7.11: statuses,
     * flags.<source>, and the proposal ids of decisions.<target>): a window of 256 seqs [below, below +
     * 256) with one bit per received seq; a seq past the top slides the window up to it. It governs
     * COUNTING only: first() feeds Chan.add and never the decision to apply, which stays with the
     * subject's own seq (statusSeq, the flag seq per (nodeWallet, reason), the (kind, key) seq), so a
     * status still newest for its wallet is applied however far behind it lies.
     */
    static final class SeqWin implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int WINDOW = 256;
        long below;
        final long[] mask = new long[4];

        /** True once per seq inside the window (a first receipt: count it); false below it or on a repeat. */
        boolean first(long seq) {
            if (seq < below) {
                return false;
            }
            if (seq - below >= WINDOW) {
                long d = seq - WINDOW + 1 - below;
                below += d;
                int words = d >= WINDOW ? 4 : (int) (d >>> 6);
                int bits = (int) (d & 63);
                for (int j = 0; j < 4; j++) {
                    int k = j + words;
                    long lo = k < 4 ? mask[k] : 0;
                    long hi = k + 1 < 4 ? mask[k + 1] : 0;
                    mask[j] = bits == 0 ? lo : lo >>> bits | hi << (64 - bits);
                }
            }
            long o = seq - below;
            long bit = 1L << o;
            if ((mask[(int) (o >>> 6)] & bit) != 0) {
                return false;
            }
            mask[(int) (o >>> 6)] |= bit;
            return true;
        }

        /**
         * getCertDone of a key that is not pending (spec §7.11): inside the window, `applied` or `received`
         * (counted, not applied) when received, else `none`; below it, `late` when applied (applied, may
         * not have been counted: below the window the receipt is forgotten, so a record counted while
         * inside answers `late` too once the window has passed it), `none` when still appliable (re-sent)
         * and `stale` otherwise (never re-sent). appliedNow and appliable are the target's own answer by
         * the subject's seq.
         */
        String receipt(long seq, boolean appliedNow, boolean appliable) {
            if (seq < below) {
                return appliedNow ? "late" : appliable ? "none" : "stale";
            }
            long o = seq - below;
            boolean got = o < WINDOW && (mask[(int) (o >>> 6)] >>> o & 1) != 0;
            return got ? appliedNow ? "applied" : "received" : "none";
        }
    }

    /**
     * The hourly snapshot (spec §7.6, M7): at the first call of each hour the contract's digest values,
     * then count and acc per channel end in table order, kept as text for the latest two hours (relayers
     * digest the previous period while the current one has begun). A line is period|values|count|acc...
     */
    static final class Snap implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long HOUR_MS = 3_600_000L;
        long period = -1;
        String last;
        String prev;

        /**
         * Whether now's hour has no snapshot yet. The lazy runner asks due(), charges its budget (one
         * update), then calls take(): every lazy update is charged before its change.
         */
        boolean due(long now) {
            return last == null || now / HOUR_MS > period;
        }

        /** Takes the snapshot of now's hour if due; true when taken. */
        boolean take(long now, long[] values, Chan[] chans) {
            if (!due(now)) {
                return false;
            }
            long p = now / HOUR_MS;
            StringBuilder b = new StringBuilder(Long.toString(p));
            for (long v : values) {
                b.append('|').append(v);
            }
            for (Chan c : chans) {
                String[] w = c.words();
                b.append('|').append(w[0]).append('|').append(w[1]);
            }
            prev = last;
            last = b.toString();
            period = p;
            return true;
        }

        /** getSnapshot (Custody): the kept lines, oldest first, joined by \n; "" before any. */
        String text() {
            return last == null ? "" : prev == null ? last : prev + "\n" + last;
        }

        /** getSnapshot: [{"period","words":[...]}], oldest first, the words as strings. */
        String json() {
            StringBuilder b = new StringBuilder("[");
            String t = text();
            if (!t.isEmpty()) {
                for (String line : t.split("\n")) {
                    String[] w = line.split("\\|");
                    b.append(b.length() == 1 ? "{\"period\":" : ",{\"period\":").append(w[0]).append(",\"words\":[");
                    for (int i = 1; i < w.length; i++) {
                        b.append(i == 1 ? "\"" : ",\"").append(w[i]).append('"');
                    }
                    b.append("]}");
                }
            }
            return b.append(']').toString();
        }
    }
