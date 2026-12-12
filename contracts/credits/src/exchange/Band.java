//! module: Band
//! requires: Amt Err
    /**
     * The held band and the fill accumulator (spec §5.7.3; revisions 9.6-9.8). The band rules moved to the
     * relayers: Exchange holds day, ref, floor and ceil of the last applied BandDay (at the genesis: the
     * conservative price with the initial 5 % down and 20 % up) and, for today, yesterday and the day before,
     * the Σ CS, Σ csUSDC and count of the fills with taker ≠ maker of at least each of the four thresholds
     * 10, 100, 1,000 and 10,000 csUSDC, plus per threshold the last day with a qualifying fill. lastPrice and
     * the 7-day VWAP of every fill (vwap7) are display values only. Units of 10^-6.
     */
    static final class Band implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long DAY_MS = 86_400_000L;
        static final long[] THRESHOLDS = {10_000_000L, 100_000_000L, 1_000_000_000L, 10_000_000_000L};
        /** Days of accumulators kept (spec 9.8, review L-a) and days of display volume (vwap7: 7 before today). */
        static final int DAYS = 3, VOL = 8;
        /** One accumulator day: day, then cs, usdc, n per threshold. */
        static final int SLOT = 13;

        long day = -1;
        long ref;
        long floor;
        long ceil;
        final long[] acc = new long[DAYS * SLOT];
        final long[] last = {-1, -1, -1, -1};
        long lastPrice;
        /** [day, cs, usdc] of every fill, VOL days, newest first. */
        final long[] vol = new long[VOL * 3];

        Band() {
            for (int d = 0; d < DAYS; d++) {
                acc[d * SLOT] = -1;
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

        /** {floor, ceil} of the held band (the asks' price range and the matching range). */
        long[] floorCeil() {
            return new long[] {floor, ceil};
        }

        /** Shifts a table of days (width w longs, n entries, newest first, day -1 = empty) so that entry 0 is day d. */
        private static void roll(long[] a, int w, int n, long d) {
            if (a[0] == d) {
                return;
            }
            long shift = a[0] < 0 ? n : Math.min(n, d - a[0]);
            for (int i = n - 1; i >= 0; i--) {
                long src = i - shift;
                for (int j = 0; j < w; j++) {
                    a[i * w + j] = src < 0 ? (j == 0 ? -1 : 0) : a[(int) src * w + j];
                }
            }
            a[0] = d;
        }

        /**
         * One fill on day d (today: time never goes back in a call, so d is never before the newest day kept):
         * the display values always (lastPrice: floor6 of the fill's csUSDC per CS); for each threshold the fill reaches, Σ CS, Σ csUSDC, count and the last
         * qualifying day, only when taker ≠ maker (the taker of a slice is the zero wallet).
         */
        void addFill(long d, byte[] taker, byte[] maker, long cs, long usdc) {
            roll(vol, 3, VOL, d);
            vol[1] += cs;
            vol[2] += usdc;
            lastPrice = cs > 0 ? usdc * 1_000_000L / cs : lastPrice;
            roll(acc, SLOT, DAYS, d);
            if (java.util.Arrays.equals(taker, maker)) {
                return;
            }
            for (int t = 0; t < 4; t++) {
                if (usdc >= THRESHOLDS[t]) {
                    acc[1 + 3 * t] += cs;
                    acc[2 + 3 * t] += usdc;
                    acc[3 + 3 * t]++;
                    last[t] = d;
                }
            }
        }

        /**
         * getBandDay(d): d|cs10|usdc10|n10|last10|cs100|...|last10000 for a day still kept (today, yesterday,
         * the day before), "" otherwise; last is the last qualifying day per threshold (-1: none yet).
         */
        String dayText(long d) {
            for (int k = 0; k < DAYS; k++) {
                if (acc[k * SLOT] == d && d >= 0) {
                    StringBuilder b = new StringBuilder(Long.toString(d));
                    for (int t = 0; t < 4; t++) {
                        int o = k * SLOT + 1 + 3 * t;
                        b.append('|').append(Amt.dec(acc[o])).append('|').append(Amt.dec(acc[o + 1])).append('|')
                                .append(acc[o + 2]).append('|').append(last[t]);
                    }
                    return b.toString();
                }
            }
            return "";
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

        /** getMarket: ref|floor|ceil|day|lastPrice|vwap7. */
        String text(long today) {
            return Amt.dec(ref) + "|" + Amt.dec(floor) + "|" + Amt.dec(ceil) + "|" + day + "|" + Amt.dec(lastPrice) + "|"
                    + Amt.dec(vwap7(today));
        }
    }
