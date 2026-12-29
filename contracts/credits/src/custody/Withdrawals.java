//! module: Withdrawals
//! requires: Amt Claims Enc Err Recs Roots
//! consts: WITHDRAWAL_BUCKET
    /**
     * Custody's withdrawal records (spec §5.6.2, D24), created from Burn certificates in id order (the
     * ids are Token's). A record is packed: kind(1) ‖ from32 ‖ to20 ‖ time(8) ‖ units(8), and for kind 1
     * ‖ creditsTo32 ‖ fallback20. Its leaf is hashStruct(Claim) of its own fields, recomputed (never
     * stored as a record field, never taken from a caller) and added to the source roots at creation
     * (Decision 8: a bucket root is computed when its last id is created). Keep rule: when KEEP = 2 x
     * BUCKET records are kept, the oldest BUCKET go (their bucket root exists), so 256-511 stay in full.
     */
    static final class Withdrawals implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int BUCKET = (int) WITHDRAWAL_BUCKET;
        static final int KEEP = 2 * BUCKET;
        static final int ROOT_FOLD = 1024;
        static final int MAX_FOLDS = 256;
        static final int MAX_LIST = 100;
        private static final int O_FROM = 1, O_TO = 33, O_TIME = 53, O_UNITS = 61, LEN0 = 69, O_CT = 69, O_FB = 101,
                LEN1 = 121;

        final java.util.ArrayList<byte[]> recent = new java.util.ArrayList<>();
        long firstKept;
        final Roots roots = new Roots(BUCKET, ROOT_FOLD, MAX_FOLDS);

        long next() {
            return roots.next;
        }

        /**
         * Records withdrawal id (= next, `state` otherwise; `limit` beyond the folds) of kind 0 or 1
         * (`mismatch`) with a positive amount of units (`amount`), at now; kind 0 carries zero creditsTo
         * and fallback, kind 1 non-zero ones (`mismatch`). Returns its leaf, hashStruct(Claim).
         */
        byte[] add(long id, int kind, byte[] from32, byte[] to20, long units, byte[] ct32, byte[] fb20, long now) {
            if (id != next()) {
                throw Err.err("state", "withdrawal id");
            }
            boolean k1 = kind == Claims.KIND_MIGRATION;
            if (kind != Claims.KIND_EVM && !k1 || Enc.isZero(ct32) == k1 || Enc.isZero(fb20) == k1) {
                throw Err.err("mismatch", "kind");
            }
            if (units <= 0) {
                throw Err.err("amount", "net");
            }
            byte[] p = new byte[k1 ? LEN1 : LEN0];
            p[0] = (byte) kind;
            System.arraycopy(from32, 0, p, O_FROM, 32);
            System.arraycopy(to20, 0, p, O_TO, 20);
            Recs.putLong(p, O_TIME, now);
            Recs.putLong(p, O_UNITS, units);
            if (k1) {
                System.arraycopy(ct32, 0, p, O_CT, 32);
                System.arraycopy(fb20, 0, p, O_FB, 20);
            }
            byte[] leaf = leaf(id, p);
            roots.add(id, leaf);
            recent.add(p);
            if (recent.size() >= KEEP) {
                recent.subList(0, BUCKET).clear();
                firstKept += BUCKET;
            }
            return leaf;
        }

        /**
         * hashStruct(Claim) of any claim the vault accepts (the claimHash getter and the proof): kind 0 (creditsTo and
         * fallback "", `address` otherwise) or 1 (`proof` for any other kind); amount positive with at most 6
         * decimals, any uint256 of units (`amount`; the magnitude is judged before any rescaling).
         */
        static byte[] claimHash(long id, int kind, String to, java.math.BigDecimal amount, String creditsTo,
                String fallback) {
            if (kind != Claims.KIND_EVM && kind != Claims.KIND_MIGRATION) {
                throw Err.err("proof", "kind");
            }
            if (amount == null || amount.signum() <= 0) {
                throw Err.err("amount", "claim");
            }
            Amt.sane(amount, 72, "claim");
            java.math.BigInteger units = amount.setScale(6, java.math.RoundingMode.UNNECESSARY).unscaledValue();
            if (kind == Claims.KIND_EVM) {
                if (!"".equals(creditsTo) || !"".equals(fallback)) {
                    throw Err.err("address", "kind 0");
                }
                return Claims.hashClaimUnits(id, kind, to, units, null, null);
            }
            return Claims.hashClaimUnits(id, kind, to, units, Enc.credits(creditsTo), fallback);
        }

        /** hashStruct(Claim) of a packed record (§6.2). */
        static byte[] leaf(long id, byte[] p) {
            boolean k1 = p[0] == Claims.KIND_MIGRATION;
            return Claims.hashClaimUnits(id, p[0], Enc.of(java.util.Arrays.copyOfRange(p, O_TO, O_TO + 20)),
                    java.math.BigInteger.valueOf(Recs.getLong(p, O_UNITS)),
                    k1 ? java.util.Arrays.copyOfRange(p, O_CT, O_CT + 32) : null,
                    k1 ? Enc.of(java.util.Arrays.copyOfRange(p, O_FB, O_FB + 20)) : null);
        }

        /** The packed record of a kept id, or null. */
        byte[] rec(long id) {
            return id < firstKept || id >= next() ? null : recent.get((int) (id - firstKept));
        }

        static long time(byte[] p) {
            return Recs.getLong(p, O_TIME);
        }

        /** getWithdrawal: id|kind|from|to|creditsTo|fallback|amount|time|hash ("" when not kept). */
        String text(long id) {
            byte[] p = rec(id);
            if (p == null) {
                return "";
            }
            boolean k1 = p[0] == Claims.KIND_MIGRATION;
            return id + "|" + p[0] + "|" + Enc.encode(java.util.Arrays.copyOfRange(p, O_FROM, O_FROM + 32)) + "|"
                    + Enc.of(java.util.Arrays.copyOfRange(p, O_TO, O_TO + 20)) + "|"
                    + (k1 ? Enc.encode(java.util.Arrays.copyOfRange(p, O_CT, O_CT + 32)) : "") + "|"
                    + (k1 ? Enc.of(java.util.Arrays.copyOfRange(p, O_FB, O_FB + 20)) : "") + "|"
                    + java.math.BigDecimal.valueOf(Recs.getLong(p, O_UNITS), 6).toPlainString() + "|" + time(p) + "|"
                    + Enc.of(leaf(id, p));
        }

        /** getWithdrawalsFrom: up to min(n, 100) kept records from id on, one per line. */
        String from(long id, int n) {
            StringBuilder b = new StringBuilder();
            int k = 0;
            for (long i = Math.max(id, firstKept); k < Math.min(n, MAX_LIST) && i < next(); i++, k++) {
                b.append(k == 0 ? "" : "\n").append(text(i));
            }
            return b.toString();
        }
    }
