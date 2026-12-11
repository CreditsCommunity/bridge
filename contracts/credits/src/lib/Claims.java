//! module: Claims
//! requires: Amt Eip712 Enc Err Keccak
    /**
     * hashStruct(Claim) of the vault (§6.2), for the withdrawal records and proofs of Custody (Task 6b
     * L2: split from Eip712 so that the other contracts do not carry it).
     */
    static final class Claims {
        static final String CLAIM_TYPE =
                "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)";
        static final int KIND_EVM = 0, KIND_MIGRATION = 1;

        private Claims() {
        }

        /** A non-negative integer below 2^256 as a word. */
        static byte[] uint(BigInteger v) {
            if (v.signum() < 0 || v.bitLength() > 256) {
                throw Err.err("amount", "not a uint256");
            }
            byte[] w = new byte[32];
            Eip712.put32(w, 0, v);
            return w;
        }

        /**
         * hashStruct(Claim) (§6.2). Kind 0: creditsTo and fallback are encoded as zero whatever is
         * given. Kind 1: creditsTo 32 non-zero bytes, fallback a checked Polygon address.
         */
        static byte[] hashClaim(long id, int kind, String to, BigDecimal amount, byte[] creditsTo32, String fallback) {
            return hashClaimUnits(id, kind, to, Amt.units(amount), creditsTo32, fallback);
        }

        /** hashClaim with the amount as a uint256 of 10^-6 units (Proof: any amount the vault accepts). */
        static byte[] hashClaimUnits(long id, int kind, String to, BigInteger units, byte[] creditsTo32,
                                     String fallback) {
            if (kind != KIND_EVM && kind != KIND_MIGRATION) {
                throw Err.err("amount", "bad claim kind");
            }
            byte[] toW = Eip712.addr(Enc.evm20(to));
            byte[] amountW = uint(units);
            byte[] credW = new byte[32];
            byte[] fbW = new byte[32];
            if (kind == KIND_MIGRATION) {
                if (creditsTo32 == null || creditsTo32.length != 32 || Enc.isZero(creditsTo32)) {
                    throw Err.err("address", "bad creditsTo");
                }
                credW = creditsTo32.clone();
                fbW = Eip712.addr(Enc.evm20(fallback));
            }
            return Keccak.hash(Eip712.text(CLAIM_TYPE), Eip712.u64(id), Eip712.u64(kind), toW, amountW, credW, fbW);
        }
    }
