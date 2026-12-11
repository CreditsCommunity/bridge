import java.math.BigInteger;

/**
 * Test-only secp256k1 signer (plan Task 6): deterministic keys and Ethereum-style signatures
 * (r ‖ s ‖ v, low-s, v 27/28) over a 32-byte digest, so the unit tests can build sets of up to 65
 * members. Affine arithmetic, independent of CsUsdcLib.Secp; only Keccak and Hex come from the lib.
 * Never part of a contract.
 */
final class Sign {
    static final BigInteger P = new BigInteger("fffffffffffffffffffffffffffffffffffffffffffffffffffffffefffffc2f", 16);
    static final BigInteger N = new BigInteger("fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141", 16);
    static final BigInteger[] G = {
        new BigInteger("79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798", 16),
        new BigInteger("483ada7726a3c4655da4fbfc0e1108a8fd17b448a68554199c47d08ffb10d4b8", 16)};

    private Sign() {
    }

    /** The private key of test member i (keccak of "member-" + i, reduced mod n). */
    static BigInteger key(int i) {
        return new BigInteger(1, CsUsdcLib.Keccak.hash(("member-" + i).getBytes())).mod(N);
    }

    static BigInteger[] add(BigInteger[] a, BigInteger[] b) {
        if (a == null) {
            return b;
        }
        if (b == null) {
            return a;
        }
        BigInteger l;
        if (a[0].equals(b[0])) {
            if (!a[1].equals(b[1]) || a[1].signum() == 0) {
                return null;
            }
            l = a[0].pow(2).multiply(BigInteger.valueOf(3)).multiply(a[1].shiftLeft(1).modInverse(P)).mod(P);
        } else {
            l = b[1].subtract(a[1]).multiply(b[0].subtract(a[0]).modInverse(P)).mod(P);
        }
        BigInteger x = l.pow(2).subtract(a[0]).subtract(b[0]).mod(P);
        return new BigInteger[]{x, l.multiply(a[0].subtract(x)).subtract(a[1]).mod(P)};
    }

    static BigInteger[] mul(BigInteger k) {
        BigInteger[] r = null;
        BigInteger[] q = G;
        for (int i = 0; i < k.bitLength(); i++) {
            if (k.testBit(i)) {
                r = add(r, q);
            }
            q = add(q, q);
        }
        return r;
    }

    static byte[] word(BigInteger v) {
        byte[] w = new byte[32];
        byte[] b = v.toByteArray();
        int n = Math.min(b.length, 32);
        System.arraycopy(b, b.length - n, w, 32 - n, n);
        return w;
    }

    /** The Polygon address (0x + 40 lowercase hex) of key d. */
    static String address(BigInteger d) {
        BigInteger[] q = mul(d);
        byte[] pub = new byte[64];
        System.arraycopy(word(q[0]), 0, pub, 0, 32);
        System.arraycopy(word(q[1]), 0, pub, 32, 32);
        byte[] h = CsUsdcLib.Keccak.hash(pub);
        byte[] a = new byte[20];
        System.arraycopy(h, 12, a, 0, 20);
        return CsUsdcLib.Hex.of(a);
    }

    /** 65 bytes r ‖ s ‖ v of d over digest: deterministic nonce, low-s, v 27 or 28. */
    static byte[] sign(BigInteger d, byte[] digest) {
        BigInteger e = new BigInteger(1, digest);
        for (int c = 0; ; c++) {
            BigInteger k = new BigInteger(1, CsUsdcLib.Keccak.hash(word(d), digest, new byte[]{(byte) c})).mod(N);
            if (k.signum() == 0) {
                continue;
            }
            BigInteger[] r = mul(k);
            BigInteger rx = r[0].mod(N);
            if (rx.signum() == 0 || r[0].compareTo(N) >= 0) {
                continue;
            }
            BigInteger s = k.modInverse(N).multiply(e.add(rx.multiply(d))).mod(N);
            if (s.signum() == 0) {
                continue;
            }
            int rec = r[1].testBit(0) ? 1 : 0;
            if (s.compareTo(N.shiftRight(1)) > 0) {
                s = N.subtract(s);
                rec ^= 1;
            }
            byte[] out = new byte[65];
            System.arraycopy(word(rx), 0, out, 0, 32);
            System.arraycopy(word(s), 0, out, 32, 32);
            out[64] = (byte) (27 + rec);
            return out;
        }
    }

    /** The high-s twin of a signature (s' = n - s, v flipped): valid ECDSA, refused by low-s rules. */
    static byte[] highS(byte[] sig) {
        byte[] out = sig.clone();
        BigInteger s = new BigInteger(1, java.util.Arrays.copyOfRange(sig, 32, 64));
        System.arraycopy(word(N.subtract(s)), 0, out, 32, 32);
        out[64] = (byte) (sig[64] == 27 ? 28 : 27);
        return out;
    }

    /** The relay text of signatures: 0x + 130 hex each, concatenated in the order given. */
    static String text(byte[]... sigs) {
        StringBuilder sb = new StringBuilder();
        for (byte[] s : sigs) {
            sb.append(CsUsdcLib.Hex.of(s));
        }
        return sb.toString();
    }
}
