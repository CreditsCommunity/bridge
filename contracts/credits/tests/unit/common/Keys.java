import java.math.BigInteger;

/**
 * Canonical Credits addresses for the unit tests: base58 of 32 bytes, text order = (tag, i) order.
 * Copied from legacy tests/unit/Keys.java; the base58 encoding is local so that common/ compiles
 * with any group's generated file (unit.sh compiles common/ with one gen/*.java only).
 */
final class Keys {
    private static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";

    private Keys() {
    }

    /** The 32-byte key of wallet(tag, i): 0x5a, tag, i (3 bytes), then a fixed pattern. */
    static byte[] key(int tag, int i) {
        byte[] k = new byte[32];
        for (int j = 0; j < 32; j++) {
            k[j] = (byte) (0x5a ^ (j * 31));
        }
        k[0] = (byte) 0x5a;
        k[1] = (byte) tag;
        k[2] = (byte) (i >> 16);
        k[3] = (byte) (i >> 8);
        k[4] = (byte) i;
        return k;
    }

    static String wallet(int tag, int i) {
        return base58(key(tag, i));
    }

    /** base58 (Bitcoin alphabet) of b: one '1' per leading zero byte, then the digits of the rest. */
    static String base58(byte[] b) {
        int zeros = 0;
        while (zeros < b.length && b[zeros] == 0) {
            zeros++;
        }
        StringBuilder sb = new StringBuilder();
        BigInteger n = new BigInteger(1, b);
        BigInteger radix = BigInteger.valueOf(58);
        while (n.signum() > 0) {
            BigInteger[] qr = n.divideAndRemainder(radix);
            sb.append(ALPHABET.charAt(qr[1].intValue()));
            n = qr[0];
        }
        for (int i = 0; i < zeros; i++) {
            sb.append('1');
        }
        return sb.reverse().toString();
    }
}
