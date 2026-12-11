//! module: Eip712
//! requires: Addr Amt Err Keccak
    /**
     * EIP-712 hashes (§4.1, §6.2): the domains, the digest, and the vault messages the contracts
     * store or prove (SignerSet, Claim). hashBind and hashLeave are in shared/Bind (Task 9).
     * Type strings verbatim. Every uint is a big-endian 32-byte word; ids, nonces, deadlines and
     * chain ids given as long are unsigned 64-bit, so -1 encodes 2^64-1 (Decision 29).
     */
    static final class Eip712 {
        static final String DOMAIN_VAULT_TYPE =
                "EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)";
        static final String DOMAIN_BIND_TYPE = "EIP712Domain(string name,string version,uint256 chainId)";
        static final String VAULT_NAME = "CreditsUsdcVault";
        static final String BIND_NAME = "CreditsUsdcBridgeBind";
        static final String VERSION = "1";
        static final String CLAIM_TYPE =
                "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)";
        static final String SIGNER_SET_TYPE = "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,"
                + "address[] evmWallets,address[] foundersToAdd,bool freezeFounders)";

        static final int KIND_EVM = 0, KIND_MIGRATION = 1;

        private Eip712() {
        }

        /** keccak of an ASCII string (type strings, names, versions). */
        static byte[] text(String s) {
            byte[] b = new byte[s.length()];
            for (int i = 0; i < b.length; i++) {
                b[i] = (byte) s.charAt(i);
            }
            return Keccak.hash(b);
        }

        /** v as an unsigned 64-bit big-endian word. */
        static byte[] u64(long v) {
            byte[] w = new byte[32];
            for (int i = 0; i < 8; i++) {
                w[31 - i] = (byte) (v >>> (8 * i));
            }
            return w;
        }

        /** A non-negative integer below 2^256 as a word. */
        static byte[] uint(BigInteger v) {
            if (v.signum() < 0 || v.bitLength() > 256) {
                throw Err.err("amount", "not a uint256");
            }
            byte[] w = new byte[32];
            put32(w, 0, v);
            return w;
        }

        /** Writes the low 32 bytes of a non-negative v big-endian at out[off..off+32). */
        static void put32(byte[] out, int off, BigInteger v) {
            byte[] b = v.toByteArray();                 // may carry a leading sign byte 0
            int n = Math.min(b.length, 32);
            System.arraycopy(b, b.length - n, out, off + 32 - n, n);
        }

        /** 20 bytes left-padded to a word. */
        static byte[] addr(byte[] a20) {
            byte[] w = new byte[32];
            System.arraycopy(a20, 0, w, 12, 20);
            return w;
        }

        static byte[] bool(boolean b) {
            byte[] w = new byte[32];
            w[31] = (byte) (b ? 1 : 0);
            return w;
        }

        /** A 32-byte value (bytes32); anything else throws "address". */
        static byte[] b32(byte[] b, String what) {
            if (b == null || b.length != 32) {
                throw Err.err("address", what + " must be 32 bytes");
            }
            return b.clone();
        }

        /** keccak(concat(pad32(address_i))) of an address[] (EIP-712 arrays). */
        static byte[] addrArray(String[] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = addr(Addr.evm20(a[i]));
            }
            return Keccak.hash(w);
        }

        static byte[] bytes32Array(byte[][] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = b32(a[i], "node wallet");
            }
            return Keccak.hash(w);
        }

        /** The vault's domain separator (§6.2). */
        static byte[] domainVault(long chainId, String vault) {
            return Keccak.hash(text(DOMAIN_VAULT_TYPE), text(VAULT_NAME), text(VERSION), u64(chainId),
                    addr(Addr.evm20(vault)));
        }

        /** The Bind/Leave domain separator (§4.1): no verifyingContract. */
        static byte[] domainBind(long chainId) {
            return Keccak.hash(text(DOMAIN_BIND_TYPE), text(BIND_NAME), text(VERSION), u64(chainId));
        }

        /** keccak(0x19 0x01 ‖ domain ‖ struct). */
        static byte[] digest(byte[] domain, byte[] struct) {
            return Keccak.hash(new byte[]{0x19, 0x01}, b32(domain, "domain"), b32(struct, "struct hash"));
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
                throw Err.err("amount", "claim kind " + kind);
            }
            byte[] toW = addr(Addr.evm20(to));
            byte[] amountW = uint(units);
            byte[] credW = new byte[32];
            byte[] fbW = new byte[32];
            if (kind == KIND_MIGRATION) {
                credW = b32(creditsTo32, "creditsTo");
                if (Addr.isZero(credW)) {
                    throw Err.err("address", "zero creditsTo");
                }
                fbW = addr(Addr.evm20(fallback));
            }
            return Keccak.hash(text(CLAIM_TYPE), u64(id), u64(kind), toW, amountW, credW, fbW);
        }

        /** hashStruct(SignerSet) (§6.2); arrays as keccak(concat(pad32(e_i))). */
        static byte[] hashSignerSet(long nonce, String[] signers, byte[][] nodeWallets, String[] evmWallets,
                                    String[] foundersToAdd, boolean freeze) {
            return Keccak.hash(text(SIGNER_SET_TYPE), u64(nonce), addrArray(signers), bytes32Array(nodeWallets),
                    addrArray(evmWallets), addrArray(foundersToAdd), bool(freeze));
        }
    }
