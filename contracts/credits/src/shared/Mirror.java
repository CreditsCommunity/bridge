//! module: Mirror
//! requires: Cert Enc Err
    /**
     * The mirror of Registry's relayer records (plan Tasks 27 and 29; spec §5.9.1, §7.11 `statuses`): one record per
     * node wallet from the RelayerStatus certificates a contract applies, at most MAX = 64. Attest and Tally read it
     * for who a relayer id is (the subject of a conditions value, of a vote), what its status is and which fixed slot
     * (0..63, the bit of every submitter and subject mask) the record holds while it lives.
     *
     * Rules. A status applies when its seq is above the last applied for its node wallet (M6; the seq of Registry's
     * single status counter), or, for a wallet the mirror does not hold, above `floor`. A new id for a node wallet
     * that is held is a new life: the slot is kept, the subject state of it must go (`renewed`). A relayer id that
     * another record holds moves to the newer record (ids are Registry's, never reused in practice; the older record
     * keeps its slot and loses the id, its subject state goes too). A full mirror evicts the record with the lowest
     * seq among those Exited, Slashed, Rejected or Cancelled for at least 7 days (`HOLD_MS`) and leaves a tombstone
     * (its wallet and seq): no older status of that wallet can bring it back (a replay of old statuses could otherwise
     * fill the mirror with records that never change), while a delayed status of ANOTHER wallet still applies whatever
     * its seq. At most TOMBS = 256 tombstones: past them the one with the lowest seq goes and `floor` rises to its seq
     * (a status of an unknown wallet at or below `floor` is stale; only after 256 evictions); with none to evict,
     * `limit`: the relayer relays the older statuses first and tries again. Nothing is changed when `apply` throws.
     */
    static final class Mirror implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX = 64;
        static final long HOLD_MS = 7L * 86_400_000L;
        static final int TOMBS = 256;
        /** RelayerStatus codes: a subject of the conditions is Applied, Active or Inactive. */
        static final int APPLIED = 0;
        static final int INACTIVE = 2;
        static final int EXITING = 3;
        static final int CANCELLED = 7;

        /**
         * One relayer record: its id (-1 when a newer record took it), node wallet, status, last seq and arrival time, and
         * the csReturn, voteStart and voteEnd of its last RelayerStatus (Tally: owner shares and the community vote).
         */
        static final class Rec implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long id;
            byte[] node;
            int status;
            long seq;
            long at;
            byte[] csReturn;
            long voteStart;
            long voteEnd;
        }

        final Rec[] recs = new Rec[MAX];
        /** Evicted wallet (hex) -> the seq of its evicted record: a status of that wallet at or below it is stale. */
        final java.util.TreeMap<String, Long> tombs = new java.util.TreeMap<>();
        /** The highest seq of a tombstone dropped for room: a status of an unknown wallet at or below it is stale. */
        long floor;

        /** The seq at or below which a status of the unheld wallet node is stale. */
        private long barrier(byte[] node) {
            Long t = tombs.get(Enc.of(node));
            return Math.max(floor, t == null ? 0L : t);
        }

        /** The slot of node wallet node, or -1. */
        int slot(byte[] node) {
            for (int i = 0; i < MAX; i++) {
                if (recs[i] != null && java.util.Arrays.equals(recs[i].node, node)) {
                    return i;
                }
            }
            return -1;
        }

        /** The slot of relayer id, or -1. */
        int slotOfId(long id) {
            for (int i = 0; i < MAX; i++) {
                if (recs[i] != null && recs[i].id == id) {
                    return i;
                }
            }
            return -1;
        }

        /** The status of relayer id (Registry's codes), or -1 when unknown. */
        int status(long relayerId) {
            int s = slotOfId(relayerId);
            return s < 0 ? -1 : recs[s].status;
        }

        /** The node wallet of relayer id, or null. */
        byte[] node(long relayerId) {
            int s = slotOfId(relayerId);
            return s < 0 ? null : recs[s].node;
        }

        /** The last seq applied for node wallet node32, 0 when the mirror holds none. */
        long seq(byte[] node32) {
            int s = slot(node32);
            return s < 0 ? 0L : recs[s].seq;
        }

        /** Whether the record of slot s is a subject of the conditions: Applied, Active or Inactive. */
        boolean subject(int s) {
            return recs[s] != null && recs[s].status <= INACTIVE;
        }

        /** Whether a status of node wallet node with this seq would apply now (a getCertDone answer; evicts nothing). */
        boolean appliable(byte[] node, long seq) {
            return seq > (slot(node) < 0 ? barrier(node) : seq(node));
        }

        /**
         * Applies a RelayerStatus certificate (fields seq|relayerId|nodeWallet|status|csReturn|voteStart|voteEnd) at now.
         * Returns {applied (1) or not (0), the mask of slots freed by an eviction, the mask of slots whose subject
         * state restarts (a new life or a lost id; an evicted slot is both)}. A status above 7 is not canonical.
         */
        long[] apply(Cert c, long now) {
            long seq = c.u64(0);
            long id = c.u64(1);
            byte[] node = c.b32(2);
            if (c.u8(3) > CANCELLED) {
                throw Cert.bad();
            }
            long[] out = new long[3];
            int s = slot(node);
            if (s >= 0) {
                if (seq <= recs[s].seq) {
                    return out;
                }
                out[2] = recs[s].id == id ? 0L : 1L << s;
            } else {
                if (seq <= barrier(node)) {
                    return out;
                }
                s = room(now);
                if (recs[s] != null) {
                    tombs.put(Enc.of(recs[s].node), recs[s].seq);
                    if (tombs.size() > TOMBS) {
                        String low = null;
                        for (java.util.Map.Entry<String, Long> e : tombs.entrySet()) {
                            low = low == null || e.getValue() < tombs.get(low) ? e.getKey() : low;
                        }
                        floor = Math.max(floor, tombs.remove(low));
                    }
                    out[1] = 1L << s;
                }
                tombs.remove(Enc.of(node));
                recs[s] = new Rec();
                recs[s].node = node;
                out[2] = 1L << s;
            }
            for (int j = 0; j < MAX; j++) {
                if (j != s && recs[j] != null && recs[j].id == id) {
                    recs[j].id = -1L;
                    out[2] |= 1L << j;
                }
            }
            Rec r = recs[s];
            r.id = id;
            r.status = c.u8(3);
            r.seq = seq;
            r.at = now;
            r.csReturn = c.b32(4);
            r.voteStart = c.u64(5);
            r.voteEnd = c.u64(6);
            out[0] = 1L;
            return out;
        }

        /** A free slot, else the slot of the record to evict (still held), else `limit`. */
        private int room(long now) {
            int victim = -1;
            for (int i = 0; i < MAX; i++) {
                if (recs[i] == null) {
                    return i;
                }
                if (recs[i].status > EXITING && now >= recs[i].at + HOLD_MS
                        && (victim < 0 || recs[i].seq < recs[victim].seq)) {
                    victim = i;
                }
            }
            if (victim < 0) {
                throw Err.err("limit", "mirror");
            }
            return victim;
        }
    }
