//! module: Enc
//! requires: Err
    /**
     * Encodings and address checks (§4.2, Decision 10; Task 6b L4 merges the former Hex, Base58 and
     * Addr): lowercase hex with 0x, base58 (Bitcoin alphabet) of Credits keys, Credits addresses as
     * base58 of 32 bytes, Polygon addresses as lowercase 0x + 40 hex, not zero.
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
    }
