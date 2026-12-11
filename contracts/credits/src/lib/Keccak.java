//! module: Keccak
    /** Keccak-256 (Ethereum's, padding 0x01), pure Java; copied from probes/executor/SigProbe.java. */
    static final class Keccak {
        private static final long[] RC = {
            0x0000000000000001L, 0x0000000000008082L, 0x800000000000808aL, 0x8000000080008000L,
            0x000000000000808bL, 0x0000000080000001L, 0x8000000080008081L, 0x8000000000008009L,
            0x000000000000008aL, 0x0000000000000088L, 0x0000000080008009L, 0x000000008000000aL,
            0x000000008000808bL, 0x800000000000008bL, 0x8000000000008089L, 0x8000000000008003L,
            0x8000000000008002L, 0x8000000000000080L, 0x000000000000800aL, 0x800000008000000aL,
            0x8000000080008081L, 0x8000000000008080L, 0x0000000080000001L, 0x8000000080008008L};
        private static final int[] ROT = {0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8,
            18, 2, 61, 56, 14};

        private Keccak() {
        }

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
