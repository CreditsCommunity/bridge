/** Canonical Credits addresses for the unit tests: base58 of 32 bytes, text order = (tag, i) order. */
final class Keys {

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
        return CsUsdcBridge.Base58.encode(key(tag, i));
    }
}
