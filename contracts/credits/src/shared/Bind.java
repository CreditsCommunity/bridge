//! module: Bind
//! requires: Enc Err Secp
    /**
     * The Bind and Leave messages of a relayer (§4.1; testvectors/bind.json), in the Bind domain
     * (Enc.domainBind, no verifyingContract). creditsContract is a parameter (N3, plan Decision 9): Bonds passes
     * REGISTRY_KEY, Registry its own address, so both check the same signatures. The relayer computes the
     * digests itself (no bindDigest getter, study §2.2).
     */
    static final class Bind {
        static final String BIND_TYPE = "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,"
                + "uint256 chainId,bytes32 creditsContract,uint64 nonce)";
        static final String LEAVE_TYPE = "Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)";

        private Bind() {
        }

        /** hashStruct(Bind) (§4.1); the addresses are checked by Enc.evm20 (`address`). */
        static byte[] hashBind(byte[] node32, String evmWallet, String evmSigner, byte[] csReturn32, long chainId,
                               byte[] contract32, long nonce) {
            return Enc.hash(Enc.text(BIND_TYPE), Enc.b32(node32), Enc.addr(Enc.evm20(evmWallet)),
                    Enc.addr(Enc.evm20(evmSigner)), Enc.b32(csReturn32), Enc.u64(chainId), Enc.b32(contract32),
                    Enc.u64(nonce));
        }

        /** hashStruct(Leave) (§4.1). */
        static byte[] hashLeave(byte[] node32, long chainId, byte[] contract32, long nonce) {
            return Enc.hash(Enc.text(LEAVE_TYPE), Enc.b32(node32), Enc.u64(chainId), Enc.b32(contract32), Enc.u64(nonce));
        }

        /** sig (0x + 130 hex) recovers to who (`signature` otherwise, also for a bad text). */
        static void need(byte[] digest, String sig, String who) {
            if (!who.equals(Secp.recoverAddress(digest, Enc.bytes(sig, 65, "signature")))) {
                throw Err.err("signature", "bind");
            }
        }

        /**
         * evmWallet signed the Bind (walletSig), and evmSigner too (signerSig) unless signerSig is null (plan
         * Decision 9: a csReturn change on the bound current key carries walletSig alone; the caller decides).
         */
        static void verify(long chainId, byte[] contract32, byte[] node32, String evmWallet, String evmSigner,
                           byte[] csReturn32, long nonce, String walletSig, String signerSig) {
            byte[] d = Enc.digest(Enc.domainBind(chainId),
                    hashBind(node32, evmWallet, evmSigner, csReturn32, chainId, contract32, nonce));
            need(d, walletSig, evmWallet);
            if (signerSig != null) {
                need(d, signerSig, evmSigner);
            }
        }

        /** evmWallet signed Leave with this nonce. */
        static void verifyLeave(long chainId, byte[] contract32, byte[] node32, String evmWallet, long nonce,
                                String walletSig) {
            need(Enc.digest(Enc.domainBind(chainId), hashLeave(node32, chainId, contract32, nonce)), walletSig,
                    evmWallet);
        }
    }
