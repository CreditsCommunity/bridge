//! module: Proof
//! requires: Enc Err Secp Withdrawals
    /**
     * The pure rules of proveFalseSignature (spec §5.6.4; revision 8 §8.8 with the D24 folds). A signature over Claim
     * data is false when: id ≥ nextWithdrawalId + 64 (unsigned, the vault's uint64); or the record is kept
     * (merklePath "", `proof` otherwise), its hash differs and it is at least proofDepth old; or the record is no longer
     * kept and the merklePath proves a different leaf. Inside the margin an id is not provable.
     */
    static final class Proof {
        static final long MARGIN = 64L;
        static final long BLOCK_MS = 2000L;

        private Proof() {
        }

        /** proofDepth as time: max(100, 10 x creditsConfirmations) blocks of 2,000 ms (200 s at 10). */
        static long depthMs(long creditsConfirmations) {
            return Math.max(100L, 10L * creditsConfirmations) * BLOCK_MS;
        }

        /** The signer (0x + 40 hex) of digest; a malformed, invalid or high-s signature, or v not 27/28: `proof`. */
        static String signer(byte[] digest, String sigHex) {
            String s = Secp.recoverAddress(digest, Enc.bytes(sigHex, 65, "proof"));
            if (s == null || s.isEmpty()) {
                throw Err.err("proof", "signature");
            }
            return s;
        }

        /** Whether the signed hash of id is false (class comment); merklePath only for an id in a root. */
        static boolean isFalse(long id, byte[] signed, Withdrawals w, long now, long depthMs, String merklePath) {
            long next = w.next();
            if (Long.compareUnsigned(id, next + MARGIN) >= 0) {
                return true;
            }
            if (id >= next) {
                return false;
            }
            byte[] p = w.rec(id);
            if (p != null) {
                if (merklePath != null && !merklePath.isEmpty()) {
                    throw Err.err("proof", "kept");
                }
                return !java.util.Arrays.equals(Withdrawals.leaf(id, p), signed) && now - Withdrawals.time(p) >= depthMs;
            }
            return !java.util.Arrays.equals(w.roots.proven(id, merklePath), signed);
        }
    }
