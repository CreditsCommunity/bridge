//! module: Book
//! requires: Amt Enc Err Recs
    /**
     * The asks of the CS/csUSDC book (spec §5.7.3; legacy Book, asks only since Q1: no bids). Asks escrow CS;
     * the book moves asks and reports what moved, the outer class moves the money. Storage (D24): one sorted
     * byte[] of ASK-byte records priceUnits ‖ id ‖ owner32 ‖ remaining CS units ‖ placed at, ordered by price
     * then id. Prices and amounts are 10^-6 units. Limits: MAX_ASKS open asks (every record is an open ask:
     * with no bids there are no closed records), MAX_PER_WALLET per wallet; a new ask strictly better than the
     * worst ask of a full book evicts it (place reports it, the outer class returns its CS).
     */
    static final class Book implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int ASK = 64, ID = 8, OWNER = 16, REM = 48, AT = 56;
        static final int MAX_ASKS = 1000;
        static final int MAX_PER_WALLET = 20;
        static final long MIN_ASK = 10_000_000L;
        static final long MAX_PRICE = 1_000_000_000_000L;

        byte[] asks = Recs.EMPTY;
        long escrow;
        long nextId = 1;

        int count() {
            return asks.length / ASK;
        }

        /** The index of ask id, or -1. */
        int indexOf(long id) {
            for (int i = 0; i < count(); i++) {
                if (Recs.getLong(asks, i * ASK + ID) == id) {
                    return i;
                }
            }
            return -1;
        }

        /** A copy of record i. */
        byte[] rec(int i) {
            return Recs.slice(asks, i * ASK, ASK);
        }

        /**
         * Checks an ask of units CS at price pu by owner: `amount` below 10 CS; `limit` at 20 asks of the wallet,
         * or with a full book and a price not strictly below the worst ask's. Returns the index of the ask it
         * would evict, or -1. Changes nothing.
         */
        int check(byte[] owner, long units, long pu) {
            if (units < MIN_ASK) {
                throw Err.err("amount", "ask below 10 CS");
            }
            int n = 0;
            for (int off = OWNER; off < asks.length; off += ASK) {
                n += Recs.cmp(asks, off, owner, 32) == 0 ? 1 : 0;
            }
            if (n >= MAX_PER_WALLET) {
                throw Err.err("limit", "asks of the wallet");
            }
            if (count() < MAX_ASKS) {
                return -1;
            }
            int w = count() - 1;
            if (pu >= Recs.getLong(asks, w * ASK)) {
                throw Err.err("limit", "asks");
            }
            return w;
        }

        /** Removes record i and returns it; its CS leave the escrow. */
        byte[] remove(int i) {
            byte[] r = rec(i);
            asks = Recs.remove(asks, ASK, i);
            escrow -= Recs.getLong(r, REM);
            return r;
        }

        /** Adds an ask (checked by check, the eviction already removed); returns its id. */
        long add(byte[] owner, long units, long pu, long now) {
            long id = nextId++;
            byte[] r = new byte[ASK];
            Recs.putLong(r, 0, pu);
            Recs.putLong(r, ID, id);
            System.arraycopy(owner, 0, r, OWNER, 32);
            Recs.putLong(r, REM, units);
            Recs.putLong(r, AT, now);
            asks = Recs.insert(asks, ASK, -Recs.find(asks, ASK, r, 16) - 1, r);
            escrow += units;
            return id;
        }

        /** ceil(q × p / 10^6): the csUSDC units q CS units cost at p. */
        static long cost(long q, long p) {
            java.math.BigInteger[] d = java.math.BigInteger.valueOf(q).multiply(java.math.BigInteger.valueOf(p))
                    .divideAndRemainder(java.math.BigInteger.valueOf(1_000_000L));
            return d[0].longValueExact() + (d[1].signum() > 0 ? 1 : 0);
        }

        /**
         * A buyer takes asks from the lowest price, then the oldest (§5.7.2, F9 closed form, no swap fee in
         * Exchange since revision 9.6), spending at most budget csUSDC units, from the first ask at or above lo
         * to the last at or below hi, at most maxFills fills. A fill takes qty = min(remaining, floor(left ×
         * 10^6 / price)) CS units for ceil(qty × price / 10^6) csUSDC units (never more than is left); a fill of
         * 0 stops. Each fill is added to out as {askId, price, qty, cost} and its maker to makers. With apply
         * false nothing changes (a preview). Returns the units spent.
         */
        long take(long budget, long lo, long hi, int maxFills, boolean apply, java.util.List<long[]> out,
                  java.util.List<byte[]> makers) {
            long rem = budget;
            byte[] k = new byte[16];
            Recs.putLong(k, 0, lo);
            int i = Recs.lower(asks, ASK, k, 16);
            while (i < count() && out.size() < maxFills) {
                int off = i * ASK;
                long p = Recs.getLong(asks, off);
                long left = Recs.getLong(asks, off + REM);
                long q = Math.min(left, java.math.BigInteger.valueOf(rem).multiply(java.math.BigInteger.valueOf(1_000_000L))
                        .divide(java.math.BigInteger.valueOf(p)).min(java.math.BigInteger.valueOf(left)).longValue());
                if (p > hi || q <= 0) {
                    break;
                }
                long c = cost(q, p);
                out.add(new long[] {Recs.getLong(asks, off + ID), p, q, c});
                makers.add(Recs.slice(asks, off + OWNER, 32));
                rem -= c;
                if (apply) {
                    escrow -= q;
                    if (q == left) {
                        asks = Recs.remove(asks, ASK, i);
                        continue;
                    }
                    Recs.putLong(asks, off + REM, left - q);
                }
                i++;
            }
            return budget - rem;
        }

        /** id|owner|price|remaining|at of record r (prices and CS as 6-decimal text). */
        static String text(byte[] r) {
            return Recs.getLong(r, ID) + "|" + Enc.encode(Recs.slice(r, OWNER, 32)) + "|" + Amt.dec(Recs.getLong(r, 0))
                    + "|" + Amt.dec(Recs.getLong(r, REM)) + "|" + Recs.getLong(r, AT);
        }
    }
