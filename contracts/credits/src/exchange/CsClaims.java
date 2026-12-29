//! module: CsClaims
//! requires: Amt Emit Enc Err Recs
    /**
     * CS owed to wallets (spec §5.7.3; legacy CsBook without return addresses: CS go to the claim's own
     * wallet). Storage (D24): sorted byte[] of CLM-byte records wallet32 ‖ units ‖ untouchedSince, at most MAX
     * claims, amounts at scale 6 (10^-6 CS units). A claim is untouched since its last credit or its last
     * successful delivery (N8, R4). A new claim in a table of MAX - RESERVED claims or more, before any change: the smallest
     * claim below 0.001 CS (never deliverable; ties: the lowest key) goes to the CS dust; else the claim untouched longest (ties: the
     * lowest key), if untouched for CLAIM_EVICT_MS (180 days: relayers deliver every claim untouched for 30 days, so it cannot
     * be delivered) gives way to it; else none, and the new claim needs a free slot. So claims nobody can deliver hold
     * new wallets out for at most 180 days (S1-1). A claim of at least 0.001 CS is otherwise never dropped or displaced.
     */
    static final class CsClaims implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int CLM = 48;
        static final int MAX = 1024;
        /** Slots only rewards and returns of evicted asks may take (final review I-2): buys and conversions stop at MAX - RESERVED. */
        static final int RESERVED = MAX / 4;
        static final long MIN_DELIVERY = 1000L;
        static final long ONE_CS = 1_000_000L;
        static final long CLAIM_EVICT_MS = 180L * 86_400_000L;

        byte[] claims = Recs.EMPTY;
        long dust;

        int count() {
            return claims.length / CLM;
        }

        long of(byte[] wallet) {
            int i = Recs.find(claims, CLM, wallet, 32);
            return i < 0 ? 0 : Recs.getLong(claims, i * CLM + 32);
        }

        /** The index of the claim that gives way to a new one at now, or -1 (see the class). */
        private int victim(long now) {
            int small = -1;
            int old = -1;
            for (int i = 0; i < count(); i++) {
                long u = Recs.getLong(claims, i * CLM + 32);
                long at = Recs.getLong(claims, i * CLM + 40);
                if (u < MIN_DELIVERY && (small < 0 || u < Recs.getLong(claims, small * CLM + 32))) {
                    small = i;
                }
                if (now - at >= CLAIM_EVICT_MS && (old < 0 || at < Recs.getLong(claims, old * CLM + 40))) {
                    old = i;
                }
            }
            return small >= 0 ? small : old;
        }

        /**
         * True when a buy or conversion can credit wallet at now: it has a claim, or the table is below MAX - RESERVED,
         * or a claim gives way (an insertion into the table's last RESERVED slots is for credit() by
         * rewards and returned asks alone, so claims no one can deliver never starve a payout). Changes nothing.
         */
        boolean room(byte[] wallet, long now) {
            return Recs.find(claims, CLM, wallet, 32) >= 0 || count() < MAX - RESERVED || victim(now) >= 0;
        }

        /**
         * Credits cs (scale 6) to wallet's claim at now; the claim is touched. A new claim needs room (else
         * false, nothing changes) and, unless exempt (conversions, rewards, returned asks), at least 1 CS
         * (else false: the buy is skipped, spec §5.7.2). True when credited; 0 credits nothing and answers true.
         */
        boolean credit(byte[] wallet, BigDecimal cs, long now, boolean exempt) {
            long u = cs.setScale(6, RoundingMode.UNNECESSARY).unscaledValue().longValueExact();
            if (u <= 0) {
                return u == 0;
            }
            int i = Recs.find(claims, CLM, wallet, 32);
            if (i >= 0) {
                Recs.putLong(claims, i * CLM + 32, Math.addExact(Recs.getLong(claims, i * CLM + 32), u));
                Recs.putLong(claims, i * CLM + 40, now);
                return true;
            }
            int v = count() >= MAX - RESERVED ? victim(now) : -1;
            if (!exempt && u < ONE_CS || count() >= MAX && v < 0) {
                return false;
            }
            if (v >= 0) {
                dust += Recs.getLong(claims, v * CLM + 32);
                claims = Recs.remove(claims, CLM, v);
                i = Recs.find(claims, CLM, wallet, 32);
            }
            byte[] r = Recs.rec(CLM, wallet);
            Recs.putLong(r, 32, u);
            Recs.putLong(r, 40, now);
            claims = Recs.insert(claims, CLM, -i - 1, r);
            return true;
        }

        /**
         * deliverCs: what one emitted transfer carries of wallet's claim (Emit.emittable, at most 10^8 CS, L1),
         * taken out of it; the rest stays, touched. `amount` below 0.001 CS (nothing to deliver).
         */
        BigDecimal take(byte[] wallet, long now) {
            int i = Recs.find(claims, CLM, wallet, 32);
            long owed = i < 0 ? 0 : Recs.getLong(claims, i * CLM + 32);
            BigDecimal e = Emit.emittable(BigDecimal.valueOf(owed, 6));
            long u = e.unscaledValue().longValue();
            if (u < MIN_DELIVERY) {
                throw Err.err("amount", "below 0.001 CS");
            }
            if (u == owed) {
                claims = Recs.remove(claims, CLM, i);
            } else {
                Recs.putLong(claims, i * CLM + 32, owed - u);
                Recs.putLong(claims, i * CLM + 40, now);
            }
            return e;
        }

        long sum() {
            long s = 0;
            for (int i = 0; i < count(); i++) {
                s += Recs.getLong(claims, i * CLM + 32);
            }
            return s;
        }

        /** getClaims(from, count): wallet|cs|untouchedSince lines of claims from..from+count-1 (key order). */
        String text(int from, int n) {
            StringBuilder b = new StringBuilder();
            for (int i = Math.max(0, from); i < Math.min(count(), Math.max(0, from) + Math.min(n, 100)); i++) {
                int o = i * CLM;
                b.append(b.length() == 0 ? "" : "\n").append(Enc.encode(Recs.slice(claims, o, 32))).append('|')
                        .append(Amt.dec(Recs.getLong(claims, o + 32))).append('|').append(Recs.getLong(claims, o + 40));
            }
            return b.toString();
        }
    }
