//! module: Secp
//! requires: Eip712 Hex Keccak
    /**
     * secp256k1 public key recovery (Ethereum ecrecover), pure Java; copied from
     * probes/executor/SigProbe.java. Low-s only: a high-s signature recovers nothing.
     */
    static final class Secp {
        static final BigInteger P = new BigInteger("fffffffffffffffffffffffffffffffffffffffffffffffffffffffefffffc2f", 16);
        static final BigInteger N = new BigInteger("fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141", 16);
        static final BigInteger GX = new BigInteger("79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798", 16);
        static final BigInteger GY = new BigInteger("483ada7726a3c4655da4fbfc0e1108a8fd17b448a68554199c47d08ffb10d4b8", 16);
        static final BigInteger HALF_N = N.shiftRight(1);

        private Secp() {
        }

        /** The signer's address (0x + 40 lowercase hex) of r(32) s(32) v(1: 27 or 28), or "". */
        static String recoverAddress(byte[] digest, byte[] sig) {
            if (digest == null || sig == null || digest.length != 32 || sig.length != 65) {
                return "";
            }
            BigInteger r = new BigInteger(1, Arrays.copyOfRange(sig, 0, 32));
            BigInteger s = new BigInteger(1, Arrays.copyOfRange(sig, 32, 64));
            int v = (sig[64] & 0xff) - 27;            // only 27 or 28, like the vault's ecrecover
            if (v < 0 || v > 1 || r.signum() == 0 || s.signum() == 0 || r.compareTo(N) >= 0 || s.compareTo(HALF_N) > 0) {
                return "";
            }
            BigInteger x = r;
            BigInteger alpha = x.pow(3).add(BigInteger.valueOf(7)).mod(P);
            BigInteger y = alpha.modPow(P.add(BigInteger.ONE).shiftRight(2), P);
            if (!y.multiply(y).mod(P).equals(alpha)) {
                return "";
            }
            if (y.testBit(0) != (v == 1)) {
                y = P.subtract(y);
            }
            BigInteger e = new BigInteger(1, digest);
            BigInteger rInv = r.modInverse(N);
            BigInteger u1 = e.negate().mod(N).multiply(rInv).mod(N);
            BigInteger u2 = s.multiply(rInv).mod(N);
            BigInteger[] q = mul2(new BigInteger[]{GX, GY, BigInteger.ONE}, u1, new BigInteger[]{x, y, BigInteger.ONE}, u2);
            if (q[2].signum() == 0) {
                return "";
            }
            BigInteger zInv = q[2].modInverse(P);
            BigInteger z2 = zInv.multiply(zInv).mod(P);
            BigInteger ax = q[0].multiply(z2).mod(P);
            BigInteger ay = q[1].multiply(z2).multiply(zInv).mod(P);
            byte[] pub = new byte[64];
            Eip712.put32(pub, 0, ax);
            Eip712.put32(pub, 32, ay);
            byte[] h = Keccak.hash(pub);
            return Hex.of(Arrays.copyOfRange(h, 12, 32));
        }

        // Jacobian coordinates (X, Y, Z); Z = 0 is the point at infinity
        private static BigInteger[] dbl(BigInteger[] p) {
            if (p[2].signum() == 0 || p[1].signum() == 0) {
                return new BigInteger[]{BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
            }
            BigInteger ysq = p[1].multiply(p[1]).mod(P);
            BigInteger s = p[0].multiply(ysq).shiftLeft(2).mod(P);
            BigInteger m = p[0].multiply(p[0]).multiply(BigInteger.valueOf(3)).mod(P);
            BigInteger nx = m.multiply(m).subtract(s.shiftLeft(1)).mod(P);
            BigInteger ny = m.multiply(s.subtract(nx)).subtract(ysq.multiply(ysq).shiftLeft(3)).mod(P);
            BigInteger nz = p[1].multiply(p[2]).shiftLeft(1).mod(P);
            return new BigInteger[]{nx, ny, nz};
        }

        private static BigInteger[] add(BigInteger[] p, BigInteger[] q) {
            if (p[2].signum() == 0) {
                return q;
            }
            if (q[2].signum() == 0) {
                return p;
            }
            BigInteger pz2 = p[2].multiply(p[2]).mod(P);
            BigInteger qz2 = q[2].multiply(q[2]).mod(P);
            BigInteger u1 = p[0].multiply(qz2).mod(P);
            BigInteger u2 = q[0].multiply(pz2).mod(P);
            BigInteger s1 = p[1].multiply(qz2).multiply(q[2]).mod(P);
            BigInteger s2 = q[1].multiply(pz2).multiply(p[2]).mod(P);
            if (u1.equals(u2)) {
                if (!s1.equals(s2)) {
                    return new BigInteger[]{BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
                }
                return dbl(p);
            }
            BigInteger h = u2.subtract(u1).mod(P);
            BigInteger r = s2.subtract(s1).mod(P);
            BigInteger h2 = h.multiply(h).mod(P);
            BigInteger h3 = h2.multiply(h).mod(P);
            BigInteger u1h2 = u1.multiply(h2).mod(P);
            BigInteger nx = r.multiply(r).subtract(h3).subtract(u1h2.shiftLeft(1)).mod(P);
            BigInteger ny = r.multiply(u1h2.subtract(nx)).subtract(s1.multiply(h3)).mod(P);
            BigInteger nz = h.multiply(p[2]).multiply(q[2]).mod(P);
            return new BigInteger[]{nx, ny, nz};
        }

        /**
         * a·p + b·q in one pass (Straus/Shamir): one doubling per bit of the longer scalar and at most
         * one addition of p, q or p + q, instead of two separate multiplications.
         */
        private static BigInteger[] mul2(BigInteger[] p, BigInteger a, BigInteger[] q, BigInteger b) {
            BigInteger[] pq = add(p, q);
            BigInteger[] r = {BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
            for (int i = Math.max(a.bitLength(), b.bitLength()) - 1; i >= 0; i--) {
                r = dbl(r);
                boolean ba = a.testBit(i);
                boolean bb = b.testBit(i);
                if (ba && bb) {
                    r = add(r, pq);
                } else if (ba) {
                    r = add(r, p);
                } else if (bb) {
                    r = add(r, q);
                }
            }
            return r;
        }
    }
