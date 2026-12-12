//! module: Enc
//! requires: Err
    /**
     * Encodings and address checks (§4.2, Decision 10; Task 6b L4 merges the former Hex, Base58 and
     * Addr): lowercase hex with 0x, base58 (Bitcoin alphabet) of Credits keys, Credits addresses as
     * base58 of 32 bytes, Polygon addresses as lowercase 0x + 40 hex, not zero.
     *
     * Also the EIP-712 core (§4.1, §6.2: the domains, the digest, words, the vault's SignerSet; the Claim
     * struct is in Claims, hashBind and hashLeave in shared/Bind; every uint is a big-endian 32-byte word,
     * ids, nonces, deadlines and chain ids given as long are unsigned 64-bit, so -1 encodes 2^64-1,
     * Decision 29) and Keccak-256 (Ethereum's, padding 0x01, pure Java; from probes/executor/SigProbe.java).
     * One class since Task 8b lever 2: the former Eip712 and Keccak (Decision 19).
     */
    static final class Enc {
        private static final String DIGITS = "0123456789abcdef";
        static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
        private static final BigInteger RADIX = BigInteger.valueOf(58);

        private Enc() {
        }

        /** "0x" + lowercase hex of b. */
        static String of(byte[] b) {
            char[] c = new char[2 + 2 * b.length];
            c[0] = '0';
            c[1] = 'x';
            for (int i = 0; i < b.length; i++) {
                c[2 + 2 * i] = DIGITS.charAt((b[i] >> 4) & 0xf);
                c[3 + 2 * i] = DIGITS.charAt(b[i] & 0xf);
            }
            return new String(c);
        }

        /** The n bytes of "0x" + 2n lowercase hex digits; anything else throws "prefix: ...". */
        static byte[] bytes(String s, int n, String prefix) {
            if (s == null || s.length() != 2 + 2 * n || s.charAt(0) != '0' || s.charAt(1) != 'x') {
                throw Err.err(prefix, "expected 0x and lowercase hex");
            }
            byte[] out = new byte[n];
            for (int i = 0; i < n; i++) {
                int hi = DIGITS.indexOf(s.charAt(2 + 2 * i));
                int lo = DIGITS.indexOf(s.charAt(3 + 2 * i));
                if (hi < 0 || lo < 0) {
                    throw Err.err(prefix, "expected 0x and lowercase hex");
                }
                out[i] = (byte) ((hi << 4) | lo);
            }
            return out;
        }

        /** The bytes of base58 s, or null when s is not base58. */
        static byte[] decode(String s) {
            if (s == null || s.isEmpty() || s.length() > 64) {
                return null;
            }
            BigInteger n = BigInteger.ZERO;
            int zeros = 0;
            boolean leading = true;
            for (int i = 0; i < s.length(); i++) {
                int d = ALPHABET.indexOf(s.charAt(i));
                if (d < 0) {
                    return null;
                }
                if (leading && d == 0) {
                    zeros++;
                } else {
                    leading = false;
                }
                n = n.multiply(RADIX).add(BigInteger.valueOf(d));
            }
            byte[] body = n.signum() == 0 ? new byte[0] : n.toByteArray();
            int skip = body.length > 1 && body[0] == 0 ? 1 : 0;     // BigInteger sign byte
            byte[] out = new byte[zeros + body.length - skip];
            System.arraycopy(body, skip, out, zeros, body.length - skip);
            return out;
        }

        /** base58 of b: one '1' per leading zero byte, then the digits of the unsigned rest. */
        static String encode(byte[] b) {
            int zeros = 0;
            while (zeros < b.length && b[zeros] == 0) {
                zeros++;
            }
            StringBuilder sb = new StringBuilder();
            BigInteger n = new BigInteger(1, b);
            while (n.signum() > 0) {
                BigInteger[] qr = n.divideAndRemainder(RADIX);
                sb.append(ALPHABET.charAt(qr[1].intValue()));
                n = qr[0];
            }
            for (int i = 0; i < zeros; i++) {
                sb.append('1');
            }
            return sb.reverse().toString();
        }

        /** The 32-byte key of a Credits address (base58 of exactly 32 bytes). */
        static byte[] credits(String s) {
            byte[] b = decode(s);
            if (b == null || b.length != 32) {
                throw Err.err("address", "not a Credits address");
            }
            return b;
        }

        /** A Polygon address: lowercase 0x + 40 hex, not zero; returned unchanged. */
        static String evm(String s) {
            evm20(s);
            return s;
        }

        /** The 20 bytes of a Polygon address checked by evm. */
        static byte[] evm20(String s) {
            byte[] b = bytes(s, 20, "address");
            if (isZero(b)) {
                throw Err.err("address", "zero Polygon address");
            }
            return b;
        }

        static boolean isZero(byte[] b) {
            for (byte x : b) {
                if (x != 0) {
                    return false;
                }
            }
            return true;
        }

        /** The 32-byte key of a canonical Credits address (the base58 of the key is s): the storage key (D24). */
        static byte[] key(String s) {
            byte[] k = keyOrNull(s);
            if (k == null) {
                throw Err.err("address", "not a canonical Credits address");
            }
            return k;
        }

        /** key(s), or null when s is not a canonical Credits address (getters answer zero). */
        static byte[] keyOrNull(String s) {
            byte[] k = decode(s);
            return k != null && k.length == 32 && encode(k).equals(s) ? k : null;
        }

        // ---- EIP-712 (the former Eip712) ----

        static final String DOMAIN_VAULT_TYPE =
                "EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)";
        static final String DOMAIN_BIND_TYPE = "EIP712Domain(string name,string version,uint256 chainId)";
        static final String VAULT_NAME = "CreditsUsdcVault";
        static final String BIND_NAME = "CreditsUsdcBridgeBind";
        static final String VERSION = "1";
        static final String SIGNER_SET_TYPE = "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,"
                + "address[] evmWallets,address[] foundersToAdd,bool freezeFounders)";

        /** keccak of an ASCII string (type strings, names, versions, relay payloads). */
        static byte[] text(String s) {
            byte[] b = new byte[s.length()];
            for (int i = 0; i < b.length; i++) {
                b[i] = (byte) s.charAt(i);
            }
            return Enc.hash(b);
        }

        /** v as an unsigned 64-bit big-endian word. */
        static byte[] u64(long v) {
            byte[] w = new byte[32];
            for (int i = 0; i < 8; i++) {
                w[31 - i] = (byte) (v >>> (8 * i));
            }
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
        static byte[] b32(byte[] b) {
            if (b == null || b.length != 32) {
                throw Err.err("address", "not 32 bytes");
            }
            return b.clone();
        }

        /** keccak(concat(pad32(address_i))) of an address[] (EIP-712 arrays). */
        static byte[] addrArray(String[] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = addr(Enc.evm20(a[i]));
            }
            return Enc.hash(w);
        }

        static byte[] bytes32Array(byte[][] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = b32(a[i]);
            }
            return Enc.hash(w);
        }

        /** The vault's domain separator (§6.2). */
        static byte[] domainVault(long chainId, String vault) {
            return Enc.hash(text(DOMAIN_VAULT_TYPE), text(VAULT_NAME), text(VERSION), u64(chainId),
                    addr(Enc.evm20(vault)));
        }

        /** The Bind/Leave domain separator (§4.1): no verifyingContract. */
        static byte[] domainBind(long chainId) {
            return Enc.hash(text(DOMAIN_BIND_TYPE), text(BIND_NAME), text(VERSION), u64(chainId));
        }

        /** keccak(0x19 0x01 ‖ domain ‖ struct). */
        static byte[] digest(byte[] domain, byte[] struct) {
            return Enc.hash(new byte[]{0x19, 0x01}, b32(domain), b32(struct));
        }

        /** hashStruct(SignerSet) (§6.2); arrays as keccak(concat(pad32(e_i))). */
        static byte[] hashSignerSet(long nonce, String[] signers, byte[][] nodeWallets, String[] evmWallets,
                                    String[] foundersToAdd, boolean freeze) {
            return Enc.hash(text(SIGNER_SET_TYPE), u64(nonce), addrArray(signers), bytes32Array(nodeWallets),
                    addrArray(evmWallets), addrArray(foundersToAdd), bool(freeze));
        }

        // ---- Keccak-256 (the former Keccak) ----

        private static final long[] RC = {
            0x0000000000000001L, 0x0000000000008082L, 0x800000000000808aL, 0x8000000080008000L,
            0x000000000000808bL, 0x0000000080000001L, 0x8000000080008081L, 0x8000000000008009L,
            0x000000000000008aL, 0x0000000000000088L, 0x0000000080008009L, 0x000000008000000aL,
            0x000000008000808bL, 0x800000000000008bL, 0x8000000000008089L, 0x8000000000008003L,
            0x8000000000008002L, 0x8000000000000080L, 0x000000000000800aL, 0x800000008000000aL,
            0x8000000080008081L, 0x8000000000008080L, 0x0000000080000001L, 0x8000000080008008L};
        private static final int[] ROT = {0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8,
            18, 2, 61, 56, 14};

        static byte[] hash(byte[] in) {
            int rate = 136;
            int padded = (in.length / rate + 1) * rate;
            byte[] m = new byte[padded];
            System.arraycopy(in, 0, m, 0, in.length);
            m[in.length] ^= 0x01;
            m[padded - 1] ^= (byte) 0x80;
            long[] a = new long[25];
            for (int off = 0; off < padded; off += rate) {
                for (int i = 0; i < rate / 8; i++) {
                    long v = 0;
                    for (int j = 0; j < 8; j++) {
                        v |= (m[off + 8 * i + j] & 0xffL) << (8 * j);
                    }
                    a[i] ^= v;
                }
                f(a);
            }
            byte[] out = new byte[32];
            for (int i = 0; i < 32; i++) {
                out[i] = (byte) (a[i / 8] >>> (8 * (i % 8)));
            }
            return out;
        }

        /** a ‖ b. */
        static byte[] concat(byte[] a, byte[] b) {
            byte[] out = Arrays.copyOf(a, a.length + b.length);
            System.arraycopy(b, 0, out, a.length, b.length);
            return out;
        }

        /** keccak of the concatenation of the parts. */
        static byte[] hash(byte[]... parts) {
            int n = 0;
            for (byte[] p : parts) {
                n += p.length;
            }
            byte[] all = new byte[n];
            int off = 0;
            for (byte[] p : parts) {
                System.arraycopy(p, 0, all, off, p.length);
                off += p.length;
            }
            return hash(all);
        }

        private static void f(long[] a) {
            long[] c = new long[5];
            long[] b = new long[25];
            for (int round = 0; round < 24; round++) {
                for (int x = 0; x < 5; x++) {
                    c[x] = a[x] ^ a[x + 5] ^ a[x + 10] ^ a[x + 15] ^ a[x + 20];
                }
                for (int x = 0; x < 5; x++) {
                    long d = c[(x + 4) % 5] ^ Long.rotateLeft(c[(x + 1) % 5], 1);
                    for (int y = 0; y < 25; y += 5) {
                        a[y + x] ^= d;
                    }
                }
                for (int x = 0; x < 5; x++) {
                    for (int y = 0; y < 5; y++) {
                        b[y + 5 * ((2 * x + 3 * y) % 5)] = Long.rotateLeft(a[x + 5 * y], ROT[x + 5 * y]);
                    }
                }
                for (int x = 0; x < 5; x++) {
                    for (int y = 0; y < 25; y += 5) {
                        a[y + x] = b[y + x] ^ (~b[y + (x + 1) % 5] & b[y + (x + 2) % 5]);
                    }
                }
                a[0] ^= RC[round];
            }
        }
    }
