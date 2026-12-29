//! module: FalseClaims
//! requires: Enc Recs
    /**
     * Custody's false-claim records (spec §5.6.1, §5.6.4; plan Task 23): the last KEPT = 256 in full, then the counter.
     * Each is packed as history index(2) ‖ withdrawalId(8) ‖ claimHash(32) ‖ prover(32) ‖ provedAt(8) in a ring of 256
     * slots; the signer comes from the history entry, the falseId is the slot's number. falseIds are 0, 1, 2, ... and each
     * key has one, so there are at most 2,048.
     */
    static final class FalseClaims implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEPT = 256;
        static final int REC = 82;
        long next;
        byte[] ring = new byte[0];

        /** Records a claim and returns its falseId. */
        long add(int hist, long withdrawalId, byte[] claimHash, byte[] prover, long now) {
            byte[] p = new byte[REC];
            p[0] = (byte) (hist >> 8);
            p[1] = (byte) hist;
            Recs.putLong(p, 2, withdrawalId);
            System.arraycopy(claimHash, 0, p, 10, 32);
            System.arraycopy(prover, 0, p, 42, 32);
            Recs.putLong(p, 74, now);
            int slot = (int) (next % KEPT);
            if (ring.length < (slot + 1) * REC) {
                ring = java.util.Arrays.copyOf(ring, (slot + 1) * REC);
            }
            System.arraycopy(p, 0, ring, slot * REC, REC);
            return next++;
        }

        /** The packed record of falseId, or null when evicted or not yet made. */
        byte[] get(long id) {
            if (id < 0 || id >= next || id < next - KEPT) {
                return null;
            }
            int s = (int) (id % KEPT) * REC;
            return java.util.Arrays.copyOfRange(ring, s, s + REC);
        }

        /** getFalseClaim: the FalseClaim fields in catalogue order, falseId|signer|withdrawalId|claimHash|prover|provedAt. */
        String text(long id, History h) {
            byte[] p = get(id);
            if (p == null) {
                return "";
            }
            int i = (p[0] & 0xff) << 8 | p[1] & 0xff;
            return id + "|" + Enc.of(h.signer(i)) + "|" + Long.toUnsignedString(Recs.getLong(p, 2)) + "|"
                    + Enc.of(java.util.Arrays.copyOfRange(p, 10, 42)) + "|"
                    + Enc.of(java.util.Arrays.copyOfRange(p, 42, 74)) + "|" + Recs.getLong(p, 74);
        }
    }
