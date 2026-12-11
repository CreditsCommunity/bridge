import java.util.Arrays;

final class AddrTest {

    static byte[] seq(int n, int start) {
        byte[] b = new byte[n];
        for (int i = 0; i < n; i++) {
            b[i] = (byte) (start + 7 * i);
        }
        return b;
    }

    static void testCreditsAndEvmEdges() {
        // a 32-byte key round-trips through base58, including a leading zero byte and a high byte
        for (int start : new int[]{0, 1, 0x80, 0xff}) {
            byte[] key = seq(32, start);
            String s = CsUsdcLib.Base58.encode(key);
            Check.isTrue(Arrays.equals(key, CsUsdcLib.Addr.credits(s)), "round trip " + start);
        }
        byte[] zeros = new byte[32];
        Check.isTrue(Arrays.equals(zeros, CsUsdcLib.Addr.credits(CsUsdcLib.Base58.encode(zeros))));
        // 31 and 33 bytes, not base58, empty
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.credits(CsUsdcLib.Base58.encode(seq(31, 1))));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.credits(CsUsdcLib.Base58.encode(seq(33, 1))));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.credits("0OIl"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.credits(""));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.credits(null));

        String ok = "0x2c7536e3605d9c16a7a3d7b1898e529396a65c23";
        Check.eq(ok, CsUsdcLib.Addr.evm(ok));
        Check.eq(20, CsUsdcLib.Addr.evm20(ok).length);
        Check.eq(0x2c, CsUsdcLib.Addr.evm20(ok)[0] & 0xff);
        Check.eq(0x23, CsUsdcLib.Addr.evm20(ok)[19] & 0xff);
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0xABcd36e3605d9c16a7a3d7b1898e529396a65c23"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0x2C7536E3605D9C16A7A3D7B1898E529396A65C23"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0X2c7536e3605d9c16a7a3d7b1898e529396a65c23"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0x" + "00".repeat(20)));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0x" + "1".repeat(41)));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0x" + "1".repeat(39)));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("2c7536e3605d9c16a7a3d7b1898e529396a65c2300"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm("0x2c7536e3605d9c16a7a3d7b1898e529396a65cgg"));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm(null));
        Check.throwsPrefix("address", () -> CsUsdcLib.Addr.evm20("0x" + "00".repeat(20)));
    }

    static void testHexStrict() {
        Check.eq("0x00ff10", CsUsdcLib.Hex.of(new byte[]{0, (byte) 0xff, 0x10}));
        Check.isTrue(Arrays.equals(new byte[]{0, (byte) 0xff, 0x10}, CsUsdcLib.Hex.bytes("0x00ff10", 3, "x")));
        Check.throwsPrefix("x", () -> CsUsdcLib.Hex.bytes("0x00FF10", 3, "x"));   // uppercase
        Check.throwsPrefix("x", () -> CsUsdcLib.Hex.bytes("00ff10", 3, "x"));     // no 0x
        Check.throwsPrefix("x", () -> CsUsdcLib.Hex.bytes("0x00ff", 3, "x"));     // length
        Check.throwsPrefix("x", () -> CsUsdcLib.Hex.bytes(null, 3, "x"));
    }
}
