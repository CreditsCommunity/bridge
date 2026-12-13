//! module: Burns
//! requires: Enc Recs
    /**
     * Token's burn requests (spec §5.5.1 `burns`, §5.5.4; plan Task 16): id = withdrawal id, from 0 (`next` is
     * nextWithdrawalId). The last KEPT requests are kept in full in a ring that grows to its bound; there are no bucket
     * or fold roots (revision 9.6): an older request is kept by the relayers' archives and can always be rebuilt by
     * replaying Token's calls (C1). Never refused for the relayers' sake (N2, no throttle). Record: kind ‖ from32 ‖ to20
     * ‖ amount ‖ creditsTo32 ‖ fallback20 ‖ time (REC bytes); a kind-0 request has creditsTo and fallback zero.
     */
    static final class Burns implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEPT = 512;
        static final int REC = 121;
        byte[] ring = Recs.EMPTY;
        long next;

        /** Records request next (kind, from, to, the net units, creditsTo, fallback, at now) and returns its id. */
        long add(int kind, byte[] from, byte[] to, long units, byte[] creditsTo, byte[] fallback, long now) {
            int o = (int) (next % KEPT) * REC;
            if (o == ring.length) {
                ring = Arrays.copyOf(ring, o + REC);
            }
            ring[o] = (byte) kind;
            System.arraycopy(from, 0, ring, o + 1, 32);
            System.arraycopy(to, 0, ring, o + 33, 20);
            Recs.putLong(ring, o + 53, units);
            System.arraycopy(creditsTo, 0, ring, o + 61, 32);
            System.arraycopy(fallback, 0, ring, o + 93, 20);
            Recs.putLong(ring, o + 113, now);
            return next++;
        }

        /**
         * getBurn: the Burn relay fields after bridge (withdrawalId|kind|from|to|amount|creditsTo|fallback; bytes32 and
         * address as 0x hex, amount in 10^-6 units) of request id as created (R3), then |time; "" when not kept.
         */
        String text(long id) {
            if (id < Math.max(0, next - KEPT) || id >= next) {
                return "";
            }
            int o = (int) (id % KEPT) * REC;
            return bar(id, ring[o], Enc.of(Recs.slice(ring, o + 1, 32)), Enc.of(Recs.slice(ring, o + 33, 20)),
                    Recs.getLong(ring, o + 53), Enc.of(Recs.slice(ring, o + 61, 32)), Enc.of(Recs.slice(ring, o + 93, 20)),
                    Recs.getLong(ring, o + 113));
        }
    }
