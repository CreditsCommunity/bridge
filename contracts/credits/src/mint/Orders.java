//! module: Orders
//! requires: Enc Recs
    /**
     * The mint orders Mint keeps (spec §5.5b `orders`, revision 9.7 review H-3): the last 1,024 by depositId, each
     * to (32) ‖ net ‖ fee ‖ conversion ‖ maxCsPrice (8 each), the source of the MintOrder certificate. An older order
     * is signed from the relayers' archives.
     */
    static final class Orders implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEPT = 1024;
        final java.util.TreeMap<Long, byte[]> kept = new java.util.TreeMap<>();

        void add(long id, byte[] to, long net, long fee, long conv, long price) {
            byte[] r = new byte[64];
            System.arraycopy(to, 0, r, 0, 32);
            long[] v = {net, fee, conv, price};
            for (int i = 0; i < 4; i++) {
                Recs.putLong(r, 32 + 8 * i, v[i]);
            }
            kept.put(id, r);
            if (kept.size() > KEPT) {
                kept.remove(kept.firstKey());
            }
        }

        /** The MintOrder relay fields after bridge, in catalogue order: depositId|to|net|fee|conversion|maxCsPrice; "" when not kept. */
        String fields(long id) {
            byte[] r = kept.get(id);
            if (r == null) {
                return "";
            }
            return id + "|" + Enc.of(java.util.Arrays.copyOf(r, 32)) + "|" + Recs.getLong(r, 32) + "|" + Recs.getLong(r, 40)
                    + "|" + Recs.getLong(r, 48) + "|" + Recs.getLong(r, 56);
        }

        /** The kept orders among the ids id to id + min(n, 100), one line each, joined by \n. */
        String from(long id, int n) {
            StringBuilder b = new StringBuilder();
            for (long k = Math.max(0, id); k < Math.max(0, id) + Math.min(n, 100); k++) {
                String t = fields(k);
                if (!t.isEmpty()) {
                    b.append(b.length() == 0 ? "" : "\n").append(t);
                }
            }
            return b.toString();
        }
    }
