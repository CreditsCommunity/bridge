//! module: Trust
//! requires: Enc Err Recs
    /**
     * Accepted participation reports (§5.9.1 recentTrusted and reportDays): the window is the WINDOW days before baseDay;
     * bit i of every bitmap is day baseDay - 1 - i. Days are accepted in any order and every accepted report of a day is
     * OR-ed in. The bitmaps move with the window lazily (shift) when a report is accepted; the getters compute the
     * moved view without changing the state. recentTrusted is a sorted array of TR-byte records (wallet key32 followed by
     * the day bits as an int; entries are never 0), at most MAX wallets.
     */
    static final class Trust implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int WINDOW = 30;
        static final int MIN_DAYS = 20;
        static final int MAX = 1024;
        static final int WINDOW_MASK = (1 << WINDOW) - 1;
        static final int TR = 36;
        byte[] recentTrusted = Recs.EMPTY;
        int reportDays;
        long baseDay;

        /** bits relative to day from, seen from day to (>= from). */
        static int moved(int bits, long from, long to) {
            long d = to - from;
            if (d <= 0) {
                return bits;
            }
            return d >= WINDOW ? 0 : (bits << d) & WINDOW_MASK;
        }

        /** Moves the window to today (never back); entries left empty are removed. */
        void shift(long today) {
            if (today <= baseDay) {
                return;
            }
            byte[] x = new byte[recentTrusted.length];
            int n = 0;
            for (int off = 0; off < recentTrusted.length; off += TR) {
                int b = moved(Recs.getInt(recentTrusted, off + 32), baseDay, today);
                if (b != 0) {
                    System.arraycopy(recentTrusted, off, x, n, 32);
                    Recs.putInt(x, n + 32, b);
                    n += TR;
                }
            }
            recentTrusted = java.util.Arrays.copyOf(x, n);
            reportDays = moved(reportDays, baseDay, today);
            baseDay = today;
        }

        private long base(long today) {
            return Math.max(today, baseDay);
        }

        /**
         * An accepted report of day `day` listing the wallets in keys (32 bytes each): the day's bit in reportDays and in
         * each wallet's entry. A further report of the same day only adds its wallets (any report counts). `time` outside
         * the window, `limit` when the new wallets would take recentTrusted above MAX.
         */
        void acceptReport(long day, byte[] keys, long today) {
            long b0 = base(today);
            if (day >= b0 || day < b0 - WINDOW) {
                throw Err.err("time", "a report is for one of the " + WINDOW + " days before today");
            }
            shift(today);
            int bit = 1 << (int) (baseDay - 1 - day);
            int fresh = 0;
            for (int o = 0; o < keys.length; o += 32) {
                fresh += Recs.find(recentTrusted, TR, Recs.slice(keys, o, 32), 32) < 0 ? 1 : 0;
            }
            if (recentTrusted.length / TR + fresh > MAX) {
                throw Err.err("limit", "at most " + MAX + " wallets in the reports of the last " + WINDOW + " days");
            }
            reportDays |= bit;
            for (int o = 0; o < keys.length; o += 32) {
                byte[] k = Recs.slice(keys, o, 32);
                int i = Recs.find(recentTrusted, TR, k, 32);
                if (i < 0) {
                    i = -i - 1;
                    recentTrusted = Recs.insert(recentTrusted, TR, i, Recs.rec(TR, k));
                }
                Recs.putInt(recentTrusted, i * TR + 32, Recs.getInt(recentTrusted, i * TR + 32) | bit);
            }
        }

        int trustedDays(byte[] key, long today) {
            int i = Recs.find(recentTrusted, TR, key, 32);
            return i < 0 ? 0 : Integer.bitCount(moved(Recs.getInt(recentTrusted, i * TR + 32), baseDay, base(today)));
        }

        int reportDayCount(long today) {
            return Integer.bitCount(moved(reportDays, baseDay, base(today)));
        }

        /** 1 trusted, 0 not (at least 20 of the last 30 days reported without it), -1 unknown (§5.9.1). */
        int trusted(byte[] key, long today) {
            if (trustedDays(key, today) > 0) {
                return 1;
            }
            return reportDayCount(today) >= MIN_DAYS ? 0 : -1;
        }

        /** The accepted report days of the window, ascending, as a JSON array. */
        String days(long today) {
            long b = base(today);
            int bits = moved(reportDays, baseDay, b);
            StringBuilder sb = new StringBuilder("[");
            for (int i = WINDOW - 1; i >= 0; i--) {
                if ((bits & (1 << i)) != 0) {
                    sb.append(sb.length() > 1 ? "," : "").append(b - 1 - i);
                }
            }
            return sb.append(']').toString();
        }
    }
