//! module: Pots
//! requires: Amt Enc Err Recs CsClaims
    /**
     * The reward pots and their payouts (spec §5.7.4; plan Task 11). The slices bought in an epoch, and the CS dust
     * at each roll, form that epoch's pot. Rewards' split (revision 9.9; Tally before) arrives as Payout parts (epoch, part < MAX_PARTS) of at most
     * MAX_ENTRIES `wallet:ppb` entries, sorted by key; each wallet's claim gets floor6(pot × ppb / 10^9). An entry no
     * claim slot takes stays pending in its part (at most MAX_PENDING entries in all) and is retried by later relays
     * of the same part; a part is never redistributed. Σ ppb of an epoch ≤ 10^9 (`cap`), so its credits never exceed
     * its pot (M10, I28).
     *
     * Closing (OPEN = 4 open epochs, the current one included): an epoch whose parts reach 10^9 with nothing pending
     * is closed at once and its rounding joins the current pot; at the roll to epoch e every epoch below e - 3 is
     * closed and what it has not credited (its whole pot if its payout never started, else its rounding and any
     * pending entry) joins pot e. A Payout of a closed epoch answers `done`: nothing is paid twice. Records are kept
     * for the open epochs only. Units of 10^-6 CS.
     */
    static final class Pots implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int OPEN = 4, MAX_PARTS = 64, MAX_ENTRIES = 64, MAX_PENDING = 256, PE = 40;
        static final long PPB = 1_000_000_000L;
        /** Per open epoch: {pot, paid, Σ ppb, parts accepted (bit per part), closed}. */
        final java.util.TreeMap<Long, long[]> ep = new java.util.TreeMap<>();
        /** Pending entries per part (key epoch × MAX_PARTS + part): wallet32 ‖ units each. */
        final java.util.TreeMap<Long, byte[]> pend = new java.util.TreeMap<>();
        /** Every epoch below is closed. */
        long closedBelow;
        /** The epoch of the last roll. */
        long rolled;

        private long[] at(long e) {
            long[] r = ep.get(e);
            if (r == null) {
                r = new long[5];
                ep.put(e, r);
            }
            return r;
        }

        /** Adds cs to the pot of epoch e (nothing for 0). */
        void add(long e, long cs) {
            if (cs > 0) {
                at(e)[0] += cs;
            }
        }

        /** The CS the pots hold (§10 I4): of every open epoch, its pot less what it credited. */
        long held() {
            long s = 0;
            for (long[] r : ep.values()) {
                s += r[4] == 0 ? r[0] - r[1] : 0;
            }
            return s;
        }

        int pending() {
            int n = 0;
            for (byte[] b : pend.values()) {
                n += b.length / PE;
            }
            return n;
        }

        /** Closes epoch k: what it did not credit joins pot e; its pending entries are dropped. */
        private void close(long k, long e) {
            long[] r = ep.get(k);
            if (r != null && r[4] == 0) {
                r[4] = 1;
                long rest = r[0] - r[1];
                pend.subMap(k * MAX_PARTS, (k + 1) * MAX_PARTS).clear();
                add(e, rest);
            }
        }

        /** The roll to epoch e (one lazy update): the epochs below e - 3 close, their rest joins pot e. */
        void roll(long e) {
            rolled = e;
            long lo = e - (OPEN - 1);
            while (!ep.isEmpty() && ep.firstKey() < lo) {
                long k = ep.firstKey();
                close(k, e);
                ep.remove(k);
            }
            closedBelow = Math.max(closedBelow, lo);
        }

        boolean closed(long epoch) {
            long[] r = ep.get(epoch);
            return epoch < closedBelow || r != null && r[4] != 0;
        }

        /** True when part (epoch, part) was accepted (first receipt). */
        boolean received(long epoch, int part) {
            long[] r = ep.get(epoch);
            return r != null && (r[3] >>> part & 1) != 0;
        }

        /**
         * relay Payout (epoch, part, payload) at now in epoch cur: `time` for an epoch not yet ended, `limit` for a
         * part ≥ MAX_PARTS, more than MAX_ENTRIES entries or no room for them pending, `done` for a closed epoch or a
         * part with nothing left to pay, `mismatch` for a payload that is not canonical, `cap` above 10^9 in the
         * epoch. Returns "pending" while an entry of the part waits for a claim slot, else "applied".
         */
        String payout(long now, long cur, long epoch, int part, String payload, CsClaims claims) {
            if (epoch >= cur) {
                throw Err.err("time", "epoch not ended");
            }
            if (part < 0 || part >= MAX_PARTS) {
                throw Err.err("limit", "part");
            }
            if (closed(epoch)) {
                throw Err.err("done", "epoch closed");
            }
            long key = epoch * MAX_PARTS + part;
            long[] r = at(epoch);
            if (received(epoch, part)) {
                if (!pend.containsKey(key)) {
                    throw Err.err("done", "part paid");
                }
                byte[] b = pend.remove(key);
                for (int o = 0; o < b.length; o += PE) {
                    pay(r, key, Recs.slice(b, o, 32), Recs.getLong(b, o + 32), now, claims);
                }
            } else {
                String[] es = payload.split(",", -1);
                if (es.length > MAX_ENTRIES) {
                    throw Err.err("limit", "entries");
                }
                if (pending() + es.length > MAX_PENDING) {
                    throw Err.err("limit", "pending");
                }
                byte[][] w = new byte[es.length][];
                long[] ppb = new long[es.length];
                long sum = 0;
                for (int i = 0; i < es.length; i++) {
                    int c = es[i].indexOf(':');
                    w[i] = c < 0 ? null : Enc.keyOrNull(es[i].substring(0, c));
                    String p = c < 0 ? "" : es[i].substring(c + 1);
                    if (w[i] == null || !p.matches("[1-9][0-9]{0,9}")
                            || i > 0 && Recs.cmp(w[i], 0, w[i - 1], 32) <= 0) {
                        throw Err.err("mismatch", "payout entry");
                    }
                    ppb[i] = Long.parseLong(p);
                    sum += ppb[i];
                }
                if (r[2] + sum > PPB) {
                    throw Err.err("cap", "parts above 10^9");
                }
                r[2] += sum;
                r[3] |= 1L << part;
                for (int i = 0; i < es.length; i++) {
                    pay(r, key, w[i], java.math.BigInteger.valueOf(r[0]).multiply(java.math.BigInteger.valueOf(ppb[i]))
                            .divide(java.math.BigInteger.valueOf(PPB)).longValue(), now, claims);
                }
            }
            if (r[2] == PPB && pend.subMap(epoch * MAX_PARTS, (epoch + 1) * MAX_PARTS).isEmpty()) {
                close(epoch, cur);
            }
            return pend.containsKey(key) ? "pending" : "applied";
        }

        /** Credits u to wallet's claim, or keeps it pending in part key. */
        private void pay(long[] r, long key, byte[] wallet, long u, long now, CsClaims claims) {
            if (u <= 0) {
                return;
            }
            if (claims.credit(wallet, java.math.BigDecimal.valueOf(u, 6), now, true)) {
                r[1] += u;
                return;
            }
            byte[] e = new byte[PE];
            System.arraycopy(wallet, 0, e, 0, 32);
            Recs.putLong(e, 32, u);
            byte[] b = pend.get(key);
            pend.put(key, b == null ? e : Recs.insert(b, PE, b.length / PE, e));
        }

        /** getCertDone("Payout", "epoch:part"): stale (closed), pending, applied or none. */
        String done(long epoch, int part) {
            if (closed(epoch)) {
                return "stale";
            }
            if (!received(epoch, part)) {
                return "none";
            }
            return pend.containsKey(epoch * MAX_PARTS + part) ? "pending" : "applied";
        }

        /** getPot: epoch|pot|paid|parts|closed. */
        String text(long epoch) {
            long[] r = ep.get(epoch);
            r = r == null ? new long[5] : r;
            return epoch + "|" + Amt.dec(r[0]) + "|" + Amt.dec(r[1]) + "|" + Long.bitCount(r[3]) + "|"
                    + (closed(epoch) ? 1 : 0);
        }
    }
