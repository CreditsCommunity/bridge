//! module: Mints
//! requires: Cert Enc Err
    /**
     * The mint records (spec §5.5b `mints`, `mismatch`, `blocked`): the watermark and window of 256 over depositId (Done:
     * mintedBelow, and mintedAbove as the highest minted id + 1), the last 256 records (the hashStruct(Mint) that
     * reached T, the mask of the members who signed it, the mint time, and the first other hash with its mask and the
     * orphan marks already given, which the witness of Task 21 fills), and the block with the first deposit limit.
     */
    static final class Mints implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEPT = 256;
        final Done done = new Done();
        long above;
        final java.util.TreeMap<Long, Rec> recs = new java.util.TreeMap<>();
        /** The deposit id of an open conflict, -1 none; its two hashes and when it opened (`mismatch`, Task 21). */
        long mismatch = -1;
        byte[] mmA;
        byte[] mmB;
        long mmSince;
        boolean blocked;
        long blockedAt;
        /** The first blockedDepositId a withdrawOnly view gave while blocked, -1 until then. */
        long blockLimit = -1;

        static final class Rec implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            byte[] hash;
            long mask;
            long time;
            byte[] other;
            long otherMask;
            long orphans;
        }

        /**
         * The checks of a mint of id before any change (§5.5b step 1): the window over the vault's next deposit id and
         * over mintedBelow (`limit`), not minted (`done`), while blocked with a limit set below it (`blocked`).
         */
        void check(long id, long nextDeposit) {
            if (id - nextDeposit >= Done.WINDOW || id - done.below >= Done.WINDOW) {
                throw Err.err("limit", "window");
            }
            if (done.has(id)) {
                throw Err.err("done", "mint");
            }
            if (blocked && blockLimit >= 0 && id >= blockLimit) {
                throw Err.err("blocked", "limit");
            }
        }

        void add(long id, byte[] hash, long mask, long now) {
            done.add(id);
            above = Math.max(above, id + 1);
            Rec r = new Rec();
            r.hash = hash;
            r.mask = mask;
            r.time = now;
            recs.put(id, r);
            if (recs.size() > KEPT) {
                recs.remove(recs.firstKey());
            }
        }

        /** getMismatch: depositId|hashA|hashB|since, "" when there is none. */
        String mismatchText() {
            return mismatch < 0 ? "" : mismatch + "|" + Enc.of(mmA) + "|" + Enc.of(mmB) + "|" + mmSince;
        }

        /** getMint: id|status|hash|mask|time|other|otherMask; status 0 not minted, 1 minted (record kept), 2 minted (record evicted). */
        String text(long id) {
            Rec r = recs.get(id);
            if (r == null) {
                return id + "|" + (id >= 0 && done.has(id) ? 2 : 0) + "|||0||0";
            }
            return id + "|1|" + Enc.of(r.hash) + "|" + r.mask + "|" + r.time + "|" + (r.other == null ? "" : Enc.of(r.other))
                    + "|" + r.otherMask;
        }
    }
