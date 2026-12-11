/**
 * The flags of a flag source (plan Task 8, Decision 14, S1; spec §5.4): one monotonic seq counter per
 * source, a seq only when `on` changes, 2 x 64 entries with the entries off for more than 30 days
 * evicted first, and the RelayerFlag record of each change for the flags.<source> channel.
 */
final class FlagsTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;

    static byte[] node(int i) {
        return Keys.key(3, i);
    }

    static void testSeqOnlyOnChange() {
        CsUsdcLib.Flags f = new CsUsdcLib.Flags(1);
        Check.eq("0|0|0", f.text(node(0), 8));                         // never set
        Check.eq("{\"seq\":0,\"on\":0,\"at\":0}", f.json(node(0), 8));
        Check.isTrue(!f.set(node(0), 8, false, T0), "off on a flag never set changes nothing");
        Check.eq(0, f.entries.size());
        Check.isTrue(f.set(node(0), 8, true, T0), "on: a change");
        Check.eq("1|1|" + T0, f.text(node(0), 8));
        Check.eq("{\"seq\":1,\"on\":1,\"at\":" + T0 + "}", f.json(node(0), 8));
        Check.isTrue(!f.set(node(0), 8, true, T0 + 5), "on again: no change, no seq");
        Check.eq("1|1|" + T0, f.text(node(0), 8));
        Check.isTrue(f.set(node(0), 16, true, T0 + 6), "another reason: its own entry, the same counter");
        Check.eq("2|1|" + (T0 + 6), f.text(node(0), 16));
        Check.isTrue(f.set(node(1), 8, true, T0 + 7), "another wallet");
        Check.eq("3|1|" + (T0 + 7), f.text(node(1), 8));
        Check.isTrue(f.set(node(0), 8, false, T0 + 8), "off: a change");
        Check.eq("4|0|" + (T0 + 8), f.text(node(0), 8));
        Check.eq(4L, f.seq);

        // the record of the last change, for the flags.<source> channel and the relayers' certificate
        String w = CsUsdcLib.Enc.encode(node(0));
        Check.eq("1:" + w + ":8:4", f.key(node(0), 8));
        Check.eq("1|4|" + CsUsdcLib.Enc.of(node(0)) + "|8|0|" + (T0 + 8), f.fields(node(0), 8));
        byte[] bridge = Keys.key(9, 9);
        CsUsdcLib.Cert p = CsUsdcLib.Cert.parse("RelayerFlag", f.fields(node(0), 8), "", bridge);
        Check.eq(f.key(node(0), 8), CsUsdcLib.Cert.key(p));
        Check.eq(CsUsdcLib.Enc.of(CsUsdcLib.Cert.hashStruct(p)), CsUsdcLib.Enc.of(f.recordHash(node(0), 8, bridge)));
        CsUsdcLib.Chan c = new CsUsdcLib.Chan("flags.token");
        f.emit(c, node(0), 8, bridge);
        CsUsdcLib.Chan d = new CsUsdcLib.Chan("flags.token");
        d.add(f.key(node(0), 8), CsUsdcLib.Cert.hashStruct(p));
        Check.eq(d.words()[1], c.words()[1]);
        Check.eq(1L, c.count);
    }

    /** Fills f with n entries on (wallets 100.., reason 8), at t. */
    static void fill(CsUsdcLib.Flags f, int n, long t) {
        for (int i = 0; i < n; i++) {
            Check.isTrue(f.set(node(100 + i), 8, true, t), "fill " + i);
        }
    }

    static void testSeqMonotonicAcrossEviction() {
        CsUsdcLib.Flags f = new CsUsdcLib.Flags(6);
        Check.isTrue(f.set(node(0), 1, true, T0), "on");
        Check.isTrue(f.set(node(0), 1, false, T0 + 1), "off");
        long before = f.seq;                                           // 2
        fill(f, CsUsdcLib.Flags.MAX - 1, T0 + 2);                      // full
        Check.eq(CsUsdcLib.Flags.MAX, f.entries.size());
        long high = f.seq;
        // 31 days later a new entry evicts node 0's (off for more than 30 days)
        Check.isTrue(f.set(node(1), 4, true, T0 + 31 * DAY), "a new entry evicts the stale one");
        Check.eq("0|0|0", f.text(node(0), 1));                         // evicted
        Check.eq(high + 1, f.seq);
        // node 0 again: room by another eviction (node 1 off for 31 days)
        Check.isTrue(f.set(node(1), 4, false, T0 + 31 * DAY + 1), "off");
        Check.isTrue(f.set(node(0), 1, true, T0 + 62 * DAY + 2), "re-created");
        Check.isTrue(f.seq > high + 2 && f.seq > before, "the re-created entry continues above every seq used");
        Check.eq(f.seq + "|1|" + (T0 + 62 * DAY + 2), f.text(node(0), 1));
        Check.eq(CsUsdcLib.Flags.MAX, f.entries.size());
    }

    static void testBound() {
        Check.eq(128, CsUsdcLib.Flags.MAX);
        CsUsdcLib.Flags f = new CsUsdcLib.Flags(1);
        fill(f, CsUsdcLib.Flags.MAX, T0);
        long seq = f.seq;
        // full of entries on: a new entry throws limit and changes nothing
        Check.throwsPrefix("limit", () -> f.set(node(0), 8, true, T0 + 100 * DAY));
        Check.eq(seq, f.seq);
        Check.eq(CsUsdcLib.Flags.MAX, f.entries.size());
        // an existing entry still changes when full
        Check.isTrue(f.set(node(100), 8, false, T0 + DAY), "off");
        Check.isTrue(f.set(node(101), 8, false, T0 + 2 * DAY), "off");
        // off for exactly 30 days: not evicted yet
        Check.throwsPrefix("limit", () -> f.set(node(0), 8, true, T0 + 31 * DAY));
        // off for more than 30 days: the oldest off entry goes first
        Check.isTrue(f.set(node(0), 8, true, T0 + 31 * DAY + 1), "evicts node 100");
        Check.eq("0|0|0", f.text(node(100), 8));
        Check.eq((seq + 2) + "|0|" + (T0 + 2 * DAY), f.text(node(101), 8));
        Check.eq(CsUsdcLib.Flags.MAX, f.entries.size());
        // turning an absent flag off needs no room
        Check.isTrue(!f.set(node(100), 8, false, T0 + 40 * DAY), "nothing to turn off");
    }

    static void testRoomNeverThrows() {
        CsUsdcLib.Flags f = new CsUsdcLib.Flags(1);
        Check.isTrue(f.room(node(0), 8, T0), "an empty table has room");
        fill(f, CsUsdcLib.Flags.MAX, T0);
        long seq = f.seq;
        // full of entries on: no room for a new entry, but room for every change that needs no entry
        Check.isTrue(!f.room(node(0), 8, T0 + 100 * DAY), "a new entry on a full table: no room");
        Check.isTrue(!f.room(node(0), 8, T0), "room() answers without changing or throwing");
        Check.eq(CsUsdcLib.Flags.MAX, f.entries.size());
        Check.isTrue(!f.trySet(node(0), 8, true, T0 + 100 * DAY), "trySet defers instead of throwing");
        Check.eq(seq, f.seq);
        Check.eq("0|0|0", f.text(node(0), 8));
        Check.isTrue(f.room(node(100), 8, T0 + DAY), "an existing entry always has room");
        Check.isTrue(!f.room(node(5), 16, T0 + DAY), "a new pair: none");
        // off on a flag never set needs no room
        Check.isTrue(!f.trySet(node(0), 8, false, T0 + DAY), "nothing to turn off");
        // an entry off for more than 30 days makes room; trySet then sets as set would
        Check.isTrue(f.trySet(node(100), 8, false, T0 + DAY), "off");
        Check.isTrue(!f.room(node(0), 8, T0 + 31 * DAY), "off for exactly 30 days: no room yet");
        Check.isTrue(f.room(node(0), 8, T0 + 31 * DAY + 1), "now evictable: room");
        Check.isTrue(f.trySet(node(0), 8, true, T0 + 31 * DAY + 1), "set");
        Check.eq((seq + 2) + "|1|" + (T0 + 31 * DAY + 1), f.text(node(0), 8));
    }
}
