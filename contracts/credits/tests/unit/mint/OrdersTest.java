/** Mint's orders (plan Task 20; spec §5.5b, review H-3): the last 1,024, the MintOrder fields as a relayer signs them. */
final class OrdersTest {

    static final byte[] TO = Keys.key(1, 0);

    static void testFieldsAndEviction() {
        CsUsdcMint.Orders o = new CsUsdcMint.Orders();
        o.add(7, TO, 97_951_000L, 51_999L, 1_997_001L, 70_000L);
        Check.eq("7|0x" + MintsTest.hex(TO) + "|97951000|51999|1997001|70000", o.fields(7));
        Check.eq("", o.fields(8));
        for (long i = 0; i < 1100; i++) {
            o.add(1000 + i, Keys.key(2, (int) i), i, 0, 0, 0);
        }
        Check.eq(CsUsdcMint.Orders.KEPT, o.kept.size());
        Check.eq(1076L, (long) o.kept.firstKey());     // the lowest ids went: 1,101 added, 1,024 kept
        Check.eq("", o.fields(7));
        Check.eq("2099|0x" + MintsTest.hex(Keys.key(2, 1099)) + "|1099|0|0|0", o.fields(2099));
    }

    static void testFromCapsAtHundredAndSkipsMissing() {
        CsUsdcMint.Orders o = new CsUsdcMint.Orders();
        for (long i = 0; i < 300; i += 2) {
            o.add(i, TO, i, 0, 0, 0);
        }
        String[] lines = o.from(0, 1000).split("\n");
        Check.eq(50, lines.length);                    // ids 0..99, the even ones
        Check.isTrue(lines[0].startsWith("0|"));
        Check.isTrue(lines[49].startsWith("98|"));
        Check.eq(2, o.from(10, 3).split("\n").length);  // 10, 12 (11 is missing)
        Check.eq("", o.from(1, 1));
        Check.eq(3, o.from(-5, 6).split("\n").length);  // ids 0, 2, 4 (negative start is 0)
    }
}
