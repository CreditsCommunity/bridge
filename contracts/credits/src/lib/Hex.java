//! module: Hex
//! requires: Err
    /** Lowercase hex with 0x (§4.2, Decision 10). */
    static final class Hex {
        private static final String DIGITS = "0123456789abcdef";

        private Hex() {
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
                throw Err.err(prefix, "expected 0x and " + (2 * n) + " lowercase hex digits");
            }
            byte[] out = new byte[n];
            for (int i = 0; i < n; i++) {
                int hi = DIGITS.indexOf(s.charAt(2 + 2 * i));
                int lo = DIGITS.indexOf(s.charAt(3 + 2 * i));
                if (hi < 0 || lo < 0) {
                    throw Err.err(prefix, "expected 0x and " + (2 * n) + " lowercase hex digits");
                }
                out[i] = (byte) ((hi << 4) | lo);
            }
            return out;
        }
    }
