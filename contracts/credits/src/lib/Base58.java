//! module: Base58
    /** Base58 (Bitcoin alphabet) of Credits addresses. */
    static final class Base58 {
        static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
        private static final BigInteger RADIX = BigInteger.valueOf(58);

        private Base58() {
        }

        /** The bytes of s, or null when s is not base58. */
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
    }
