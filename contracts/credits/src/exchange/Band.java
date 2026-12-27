//! module: Band
//! requires: Amt Err
    /**
     * The held band and the fill accumulator (spec §5.7.3; revisions 9.6-9.8). The band rules moved to the
     * relayers: Exchange holds day, ref, floor and ceil of the last applied BandDay (at the genesis: the
     * conservative price with the initial 5 % down and 20 % up) and, for today, yesterday and the day before,
     * the Σ CS, Σ csUSDC and count of the fills with taker ≠ maker of at least each of the four thresholds
     * 10, 100, 1,000 and 10,000 csUSDC, plus per threshold the last day with a qualifying fill as of that day's
     * end (lastQualifying, a pure on-chain input of the relayers' BandDay: a later fill never changes an earlier
     * day's answer; an idle day carries the value of the day before it). lastPrice and the 7-day VWAP of every
     * fill (vwap7) are display values only. Units of 10^-6.
     */
    static final class Band implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long DAY_MS = 86_400_000L;
        static final long[] THRESHOLDS = {10_000_000L, 100_000_000L, 1_000_000_000L, 10_000_000_000L};
        /** Days of accumulators kept (spec 9.8, review L-a) and days of display volume (vwap7: 7 before today). */
        static final int DAYS = 3, VOL = 8;
        /** One accumulator day: day, then per threshold cs, usdc, n and the last qualifying day as of its end. */
        static final int SLOT = 17;
        static final long MAX_PRICE = 1_000_000_000_000L;

        long day = -1;
        long ref;
        long floor;
        long ceil;
        /** DAYS slots, newest first; slot day -1 = never written. */
        final long[] acc = new long[DAYS * SLOT];
        long lastPrice;
        /** Applied BandDay days: bit i set = day - i was applied (the genesis band is not). */
        long applied;
        /** [day, cs, usdc] of every fill, VOL days, newest first. */
        final long[] vol = new long[VOL * 3];

        Band() {
            for (int d = 0; d < DAYS; d++) {
                acc[d * SLOT] = -1;
                for (int t = 0; t < 4; t++) {
                    acc[d * SLOT + 4 + 4 * t] = -1;
                }
            }
            for (int d = 0; d < VOL; d++) {
                vol[d * 3] = -1;
            }
        }

        /** Opens the band at the genesis (§5.14 step 6): ref = the conservative price, 5 % down, 20 % up. */
        void open(long today, long conservative) {
            day = today;
            ref = Math.max(1L, Math.min(conservative, 1_000_000_000_000L));
            floor = (ref * 95 + 99) / 100;
            ceil = Math.max(ref * 120 / 100, ref + 1);
        }

        /**
         * relay BandDay(d, r, f, c) at today (spec §5.7.3): `done` for a day not newer than the held one; `time`
         * unless today or yesterday; `cap` outside the ratchet: with n = d - day, r within [held ref × (1 - down)^n
         * floored day by day, at least 10^-6; held ref × (1 + up)^n, at most 10^6], ceil6(r × (1 - down)) ≤ f ≤ r
         * and r + 10^-6 ≤ c ≤ floor6(r × (1 + up)); down and up in percent (BAND_DOWN_MAX, BAND_UP_MAX). Applies it.
         */
        void certify(long d, long today, long r, long f, long c, int down, int up) {
            if (d <= day) {
                throw Err.err("done", "band day");
            }
            if (d > today || d < today - 1) {
                throw Err.err("time", "band day");
            }
            long n = d - day;
            long lo = ref;
            long hi = ref;
            for (long i = 0; i < n && lo > 1; i++) {
                lo = lo * (100 - down) / 100;
            }
            for (long i = 0; i < n && hi < MAX_PRICE; i++) {
                hi = Math.min(MAX_PRICE, hi * (100 + up) / 100);
            }
            if (r < Math.max(1L, lo) || r > hi || f < (r * (100 - down) + 99) / 100 || f > r || c < r + 1
                    || c > r * (100 + up) / 100) {
                throw Err.err("cap", "band ratchet");
            }
            applied = n >= 64 ? 1L : applied << n | 1L;
            day = d;
            ref = r;
            floor = f;
            ceil = c;
        }

        /** getCertDone("BandDay", d) at today: applied, none (still possible) or stale. */
        String done(long d, long today) {
            if (d > day) {
                return d >= today - 1 ? "none" : "stale";
            }
            return day - d < 64 && (applied >>> (day - d) & 1) != 0 ? "applied" : "stale";
        }

        /** {floor, ceil} of the held band (the asks' price range and the matching range). */
        long[] floorCeil() {
            return new long[] {floor, ceil};
        }

        /** Shifts the display table (newest first, day -1 = empty) so that entry 0 is day d. */
        private void rollVol(long d) {
            if (vol[0] == d) {
                return;
            }
            long shift = vol[0] < 0 ? VOL : Math.min(VOL, d - vol[0]);
            for (int i = VOL - 1; i >= 0; i--) {
                long src = i - shift;
                for (int j = 0; j < 3; j++) {
                    vol[i * 3 + j] = src < 0 ? (j == 0 ? -1 : 0) : vol[(int) src * 3 + j];
                }
            }
            vol[0] = d;
        }

        /**
         * Shifts the accumulator slots so that slot 0 is day d. Every new slot is a day after the newest kept
         * (d, d-1, ... down to it): zero sums and the newest slot's last qualifying days, carried forward.
         */
        private void rollAcc(long d) {
            long top = acc[0];
            if (top == d) {
                return;
            }
            long[] carry = {acc[4], acc[8], acc[12], acc[16]};
            long shift = top < 0 ? DAYS : Math.min(DAYS, d - top);
            for (int i = DAYS - 1; i >= 0; i--) {
                long src = i - shift;
                for (int j = 0; j < SLOT; j++) {
                    acc[i * SLOT + j] = src >= 0 ? acc[(int) src * SLOT + j]
                            : j == 0 ? d - i : j % 4 == 0 ? carry[j / 4 - 1] : 0;
                }
            }
        }

        /**
         * One fill on day d (today: time never goes back in a call, so d is never before the newest day kept):
         * the display values always (lastPrice: floor6 of the fill's csUSDC per CS); for each threshold the
         * fill reaches, Σ CS, Σ csUSDC, count and the day's last qualifying day, only when taker ≠ maker (the
         * taker of a slice is the zero wallet).
         */
        void addFill(long d, byte[] taker, byte[] maker, long cs, long usdc) {
            rollVol(d);
            vol[1] += cs;
            vol[2] += usdc;
            lastPrice = cs > 0 ? usdc * 1_000_000L / cs : lastPrice;
            rollAcc(d);
            if (java.util.Arrays.equals(taker, maker)) {
                return;
            }
            for (int t = 0; t < 4; t++) {
                if (usdc >= THRESHOLDS[t]) {
                    acc[1 + 4 * t] += cs;
                    acc[2 + 4 * t] += usdc;
                    acc[3 + 4 * t]++;
                    acc[4 + 4 * t] = d;
                }
            }
        }

        /**
         * getBandDay(d) for d in [today - 2, today]: d|cs10|usdc10|n10|last10|cs100|...|last10000, last the
         * last qualifying day per threshold as of d's end (-1: none yet); a day without fills answers zero sums
         * and the value carried from the day before. "" outside that range. A pure function of the fills up to
         * d's end: later fills never change it.
         */
        String dayText(long d, long today) {
            if (d < 0 || d < today - 2 || d > today) {
                return "";
            }
            int k = 0;
            while (k < DAYS && acc[k * SLOT] != d) {
                k++;
            }
            StringBuilder b = new StringBuilder(Long.toString(d));
            for (int t = 0; t < 4; t++) {
                int o = 1 + 4 * t;
                boolean kept = k < DAYS;
                long last = kept ? acc[k * SLOT + o + 3] : acc[0] >= 0 && acc[0] < d ? acc[o + 3] : -1;
                b.append('|').append(Amt.dec(kept ? acc[k * SLOT + o] : 0)).append('|')
                        .append(Amt.dec(kept ? acc[k * SLOT + o + 1] : 0)).append('|')
                        .append(kept ? acc[k * SLOT + o + 2] : 0).append('|').append(last);
            }
            return b.toString();
        }

        /** The VWAP of every fill of the 7 days before today, floor6; 0 without volume. */
        long vwap7(long today) {
            java.math.BigInteger cs = java.math.BigInteger.ZERO;
            java.math.BigInteger usdc = java.math.BigInteger.ZERO;
            for (int k = 0; k < VOL; k++) {
                long d = vol[k * 3];
                if (d >= 0 && d < today && d >= today - 7) {
                    cs = cs.add(java.math.BigInteger.valueOf(vol[k * 3 + 1]));
                    usdc = usdc.add(java.math.BigInteger.valueOf(vol[k * 3 + 2]));
                }
            }
            return cs.signum() == 0 ? 0 : usdc.multiply(java.math.BigInteger.valueOf(1_000_000L)).divide(cs).longValue();
        }

        /** getBand: day|ref|floor|ceil as held. */
        String held() {
            return day + "|" + Amt.dec(ref) + "|" + Amt.dec(floor) + "|" + Amt.dec(ceil);
        }

        /** getMarket: ref|floor|ceil|day|lastPrice|vwap7. */
        String text(long today) {
            return Amt.dec(ref) + "|" + Amt.dec(floor) + "|" + Amt.dec(ceil) + "|" + day + "|" + Amt.dec(lastPrice) + "|"
                    + Amt.dec(vwap7(today));
        }
    }
