//! module: Credits
//! requires: Amt Enc Recs
    /**
     * Token's credit records to Exchange (spec §5.5.1 `credits`, §5.5.2; plan Decision 25). Task 15 opens the kind-1
     * credit of a mint order's conversion; Task 17 adds toExchange (kind 0) and the buyback slices (kind 2), Task 18
     * the debits that lower and settle them. Record: kind ‖ wallet32 ‖ amount ‖ price ‖ time ‖ residual (REC bytes),
     * by credit id from 0 (as Exchange's debit ids). A record is kept while open (residual > 0) and among the last
     * KEPT ids; at most MAX_OPEN are open (a mint order's conversion is then added to its net, N1). residuals is
     * Σ residual of the open credits, the backing counter of Decision 25.
     */
    static final class Credits implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX_OPEN = 1024;
        static final int KEPT = 512;
        static final int REC = 80;
        static final int AMOUNT = 40;
        static final int RESIDUAL = 72;
        final java.util.TreeMap<Long, byte[]> recs = new java.util.TreeMap<>();
        long next;
        int open;
        long residuals;

        boolean full() {
            return open >= MAX_OPEN;
        }

        /** Records credit next of kind for wallet (units, price at now), open; evicts settled records out of KEPT. */
        long open(int kind, byte[] wallet, long units, long price, long now) {
            byte[] r = new byte[REC];
            Recs.putLong(r, 0, kind);
            System.arraycopy(wallet, 0, r, 8, 32);
            Recs.putLong(r, AMOUNT, units);
            Recs.putLong(r, 48, price);
            Recs.putLong(r, 56, now);
            Recs.putLong(r, RESIDUAL, units);
            long id = next++;
            recs.put(id, r);
            open++;
            residuals += units;
            for (java.util.Iterator<byte[]> it = recs.headMap(next - KEPT).values().iterator(); it.hasNext(); ) {
                if (Recs.getLong(it.next(), RESIDUAL) == 0) {
                    it.remove();
                }
            }
            return id;
        }

        /** The ExchangeCredit fields after bridge (creditId|kind|wallet|amount|price) of record r, as created (R3). */
        static String fields(long id, byte[] r) {
            return id + "|" + Recs.getLong(r, 0) + "|" + Enc.of(Recs.slice(r, 8, 32)) + "|" + Recs.getLong(r, AMOUNT) + "|"
                    + Recs.getLong(r, 48);
        }

        /** getCredit: id|kind|wallet|amount|price|time|residual, "" when not kept. */
        String text(long id) {
            byte[] r = recs.get(id);
            return r == null ? "" : id + "|" + Recs.getLong(r, 0) + "|" + Enc.encode(Recs.slice(r, 8, 32)) + "|"
                    + Amt.dec(Recs.getLong(r, AMOUNT)) + "|" + Amt.dec(Recs.getLong(r, 48)) + "|" + Recs.getLong(r, 56) + "|"
                    + Amt.dec(Recs.getLong(r, RESIDUAL));
        }
    }
