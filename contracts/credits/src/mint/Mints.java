//! module: Mints
//! requires: Cert Enc Err
    /**
     * The mint records (spec §5.5b `mints`, `mismatch`, `blocked`): the watermark and window of 256 over depositId (Done:
     * mintedBelow, and mintedAbove as the highest minted id + 1), the last 256 records (the hashStruct(Mint) that
     * reached T, the mask of the members who signed it, the mint time, and up to 2 other hashes with their masks, the union mask of the members who reported another hash and the
     * orphan marks already given, which the witness of Task 21 fills), and the block with the first deposit limit.
     */
    static final class Mints implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEPT = 256;
        /** A deposit id is taken below the vault view's nextDepositId + AHEAD: the view comes once an hour. */
        static final int AHEAD = 4_096;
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
            /** The signer-set nonce the masks (positional bits over that copy) belong to. */
            long nonce;
            /** The members who reported any hash other than the minted one (conflict trigger: T of them). */
            long otherAll;
            /** Up to OTHERS (2: the state bound of 250 KB; 4 cost 275 KB) other hashes, each 32 bytes in oh with the mask of its signers in om (0 = free slot). */
            byte[] oh = new byte[0];
            long[] om = new long[0];
            long orphans;
            boolean resolved;
            /** Participation and orphan accounting stopped: the masks of an earlier signer copy cannot be translated. */
            boolean frozen;

            /** The slot with most signers (ties to the earliest), -1 none. */
            int best() {
                int b = -1;
                for (int i = 0; i < om.length; i++) {
                    if (om[i] != 0 && (b < 0 || Long.bitCount(om[i]) > Long.bitCount(om[b]))) {
                        b = i;
                    }
                }
                return b;
            }

            byte[] slot(int i) {
                return java.util.Arrays.copyOfRange(oh, 32 * i, 32 * i + 32);
            }

            /** The masks of the conflict: nothing kept, reported again from empty. */
            void clearOthers() {
                otherAll = 0;
                oh = new byte[0];
                om = new long[0];
            }
        }
        static final int OTHERS = 2;

        /**
         * The checks of a mint of id before any change (§5.5b step 1): below the vault's next deposit id + AHEAD and
         * mintedBelow + 256 (`limit`), not minted (`done`), while blocked with a limit set below it (`blocked`).
         */
        void check(long id, long nextDeposit) {
            String w = refusal(id, nextDeposit);
            if (w != null) {
                throw Err.err(w, "limit".equals(w) ? "window" : "done".equals(w) ? "mint" : "limit");
            }
        }

        /** The word check throws for id (`limit`, `done`, `blocked`), null when a mint of id passes it. */
        String refusal(long id, long nextDeposit) {
            if (id - nextDeposit >= AHEAD || id - done.below >= Done.WINDOW) {
                return "limit";
            }
            if (done.has(id)) {
                return "done";
            }
            return blocked && blockLimit >= 0 && id >= blockLimit ? "blocked" : null;
        }

        void add(long id, byte[] hash, long mask, long now, long nonce) {
            done.add(id);
            above = Math.max(above, id + 1);
            Rec r = new Rec();
            r.hash = hash;
            r.mask = mask;
            r.time = now;
            r.nonce = nonce;
            recs.put(id, r);
            if (recs.size() > KEPT) {
                recs.remove(recs.firstKey());
            }
        }

        /** getMismatch: depositId|hashA|hashB|since, "" when there is none. */
        String mismatchText() {
            return mismatch < 0 ? "" : mismatch + "|" + Enc.of(mmA) + "|" + Enc.of(mmB) + "|" + mmSince;
        }

        /** getMint: id|status|hash|mask|time|other|otherMask (the other hash with most signers; otherMask = every member who reported another hash); status 0 not minted, 1 minted (record kept), 2 minted (record evicted). */
        String text(long id) {
            Rec r = recs.get(id);
            if (r == null) {
                return id + "|" + (id >= 0 && done.has(id) ? 2 : 0) + "|||0||0";
            }
            int b = r.best();
            return id + "|1|" + Enc.of(r.hash) + "|" + r.mask + "|" + r.time + "|" + (b < 0 ? "" : Enc.of(r.slot(b)))
                    + "|" + r.otherAll;
        }
    }
