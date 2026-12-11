//! module: Addr
//! requires: Err Base58 Hex
    /** Address checks (§4.2): Credits base58 of 32 bytes, Polygon lowercase 0x + 40 hex, non-zero. */
    static final class Addr {
        private Addr() {
        }

        /** The 32-byte key of a Credits address (base58 of exactly 32 bytes). */
        static byte[] credits(String s) {
            byte[] b = Base58.decode(s);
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
            byte[] b = Hex.bytes(s, 20, "address");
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
            byte[] k = Base58.decode(s);
            return k != null && k.length == 32 && Base58.encode(k).equals(s) ? k : null;
        }
    }
