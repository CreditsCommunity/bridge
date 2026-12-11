//! module: Recs
//! requires: Err
    /**
     * Sorted fixed-length records in one byte[] (D24 compact state). Record i is the bytes
     * [i * len, (i + 1) * len); records are ordered by their first klen bytes compared unsigned, keys
     * unique, and the array holds exactly the records (length = n * len), so the serialized size is
     * n * len plus one array header. An insert or a removal copies the array once: 40 bytes per
     * balance, well below a millisecond at MAX_HOLDERS (LedgerTest measures it).
     */
    static final class Recs {
        static final byte[] EMPTY = new byte[0];

        private Recs() {
        }

        static int count(byte[] a, int len) {
            return a.length / len;
        }

        /** Unsigned comparison of record bytes a[off..off+klen) with key[0..klen). */
        static int cmp(byte[] a, int off, byte[] key, int klen) {
            for (int i = 0; i < klen; i++) {
                int x = a[off + i] & 0xff;
                int y = key[i] & 0xff;
                if (x != y) {
                    return x < y ? -1 : 1;
                }
            }
            return 0;
        }

        /** The first record whose key (first klen bytes) is ≥ key; count when none. */
        static int lower(byte[] a, int len, byte[] key, int klen) {
            int lo = 0;
            int hi = a.length / len;
            while (lo < hi) {
                int mid = (lo + hi) >>> 1;
                if (cmp(a, mid * len, key, klen) < 0) {
                    lo = mid + 1;
                } else {
                    hi = mid;
                }
            }
            return lo;
        }

        /** The index of the record with this key, or -(insertion point) - 1. */
        static int find(byte[] a, int len, byte[] key, int klen) {
            int i = lower(a, len, key, klen);
            return i < a.length / len && cmp(a, i * len, key, klen) == 0 ? i : -i - 1;
        }

        /** a with rec (len bytes) inserted as record at. */
        static byte[] insert(byte[] a, int len, int at, byte[] rec) {
            byte[] x = new byte[a.length + len];
            System.arraycopy(a, 0, x, 0, at * len);
            System.arraycopy(rec, 0, x, at * len, len);
            System.arraycopy(a, at * len, x, at * len + len, a.length - at * len);
            return x;
        }

        /** a without record at. */
        static byte[] remove(byte[] a, int len, int at) {
            byte[] x = new byte[a.length - len];
            System.arraycopy(a, 0, x, 0, at * len);
            System.arraycopy(a, at * len + len, x, at * len, a.length - at * len - len);
            return x;
        }

        static byte[] slice(byte[] a, int off, int n) {
            return Arrays.copyOfRange(a, off, off + n);
        }

        static long getLong(byte[] a, int off) {
            long v = 0L;
            for (int i = 0; i < 8; i++) {
                v = (v << 8) | (a[off + i] & 0xffL);
            }
            return v;
        }

        static void putLong(byte[] a, int off, long v) {
            for (int i = 0; i < 8; i++) {
                a[off + i] = (byte) (v >>> (56 - 8 * i));
            }
        }

        static int getInt(byte[] a, int off) {
            int v = 0;
            for (int i = 0; i < 4; i++) {
                v = (v << 8) | (a[off + i] & 0xff);
            }
            return v;
        }

        static void putInt(byte[] a, int off, int v) {
            for (int i = 0; i < 4; i++) {
                a[off + i] = (byte) (v >>> (24 - 8 * i));
            }
        }

        /** Unsigned big-endian n bytes at off. */
        static BigInteger getUnsigned(byte[] a, int off, int n) {
            return new BigInteger(1, slice(a, off, n));
        }

        /** v (0 ≤ v < 2^(8n)) as n unsigned big-endian bytes at off. */
        static void putUnsigned(byte[] a, int off, int n, BigInteger v) {
            if (v.signum() < 0 || v.bitLength() > 8 * n) {
                throw Err.err("amount", "not representable in " + n + " bytes");
            }
            byte[] b = v.toByteArray();
            int skip = b.length > n ? b.length - n : 0;     // the sign byte
            Arrays.fill(a, off, off + n, (byte) 0);
            System.arraycopy(b, skip, a, off + n - (b.length - skip), b.length - skip);
        }

        /** A new record of len bytes starting with key. */
        static byte[] rec(int len, byte[] key) {
            byte[] r = new byte[len];
            System.arraycopy(key, 0, r, 0, key.length);
            return r;
        }
    }
