/**
 * Mint's witness (plan Task 21; spec §5.5b): reports on the minted data and on other data, the orphan marks and the
 * level-triggered orphan flag (waits for room, never lost), the one conflict at T, and the participation epochs.
 */
final class WitnessTest {

    static final long T0 = 1_700_000_000_000L;
    static final byte[] BRIDGE = Keys.key(1, 0);

    static CsUsdcMint.Members members(int n) {
        return CsUsdcMint.Members.parse(StateBudgetTest.members(n));
    }

    static CsUsdcMint.Mints minted(long id, byte[] hash, long mask, long time) {
        CsUsdcMint.Mints m = new CsUsdcMint.Mints();
        m.add(id, hash, mask, time, 0);
        return m;
    }

    static final byte[] H = Keys.key(2, 0);
    static final byte[] O1 = Keys.key(2, 1);
    static final byte[] O2 = Keys.key(2, 2);

    static void testReportOnMintedDataJoinsAndCountsWithinTenMinutes() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);
        CsUsdcMint.Mints mints = minted(0, H, 0b00011, T0);
        w.mint(0);
        long[] r = w.report(mints, 0, H, 0b00110, m, 3, T0 + 600_000L, 0, 0);     // member 2 is new, 10 minutes: counts
        Check.eq("[1, 0, 0]", java.util.Arrays.toString(r));
        Check.eq(0b00111L, mints.recs.get(0L).mask);
        r = w.report(mints, 0, H, 0b11000, m, 3, T0 + 600_001L, 0, 0);            // a second too late: joins, not counted
        Check.eq("[2, 0, 0]", java.util.Arrays.toString(r));
        Check.eq(1, w.open.get(0L).done.size());
        r = w.report(mints, 0, H, 0b11111, m, 3, T0 + 1, 0, 0);                   // nobody new
        Check.eq("[0, 0, 0]", java.util.Arrays.toString(r));
    }

    static void testOtherDataMarksOnceAndMismatchAtTOnlyOnce() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);                                      // T = 3
        CsUsdcMint.Mints mints = minted(0, H, 0b00111, T0);
        mints.add(1, H, 0b00111, T0, 0);
        long[] r = w.report(mints, 0, O1, 0b00011, m, 3, T0, 0, 0);               // two signers: marks, no conflict
        Check.eq("[0, 2, 0]", java.util.Arrays.toString(r));
        r = w.report(mints, 0, O1, 0b00011, m, 3, T0, 0, 0);                      // the same again: once per id
        Check.eq("[0, 0, 0]", java.util.Arrays.toString(r));
        r = w.report(mints, 0, O2, 0b00100, m, 3, T0 + 5, 0, 0);                  // a second other hash by a third member
        Check.eq("[0, 1, 1]", java.util.Arrays.toString(r));                      // the union reaches T = 3: conflict, mmB = O1 (2 > 1)
        Check.eq(0L, mints.mismatch);
        Check.eq("0|0x" + MintsTest.hex(H) + "|0x" + MintsTest.hex(O1) + "|" + (T0 + 5), mints.mismatchText());
        r = w.report(mints, 1, O2, 0b11111, m, 3, T0 + 9, 0, 0);                  // another id: no second conflict
        Check.eq("[0, 5, 0]", java.util.Arrays.toString(r));
        Check.eq(0L, mints.mismatch);
        Check.throwsPrefix("state", () -> w.report(mints, 2, H, 1, m, 3, T0, 0, 0));
    }

    static void testEvictedRecordIsDone() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Mints mints = new CsUsdcMint.Mints();
        for (long i = 0; i < 300; i++) {
            mints.add(i, H, 1, T0, 0);
        }
        Check.throwsPrefix("done", () -> w.report(mints, 3, H, 1, members(3), 2, T0, 0, 0));
    }

    static void testOrphanFlagOnAboveThreeOffAtThreeAndWaitsForRoom() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Flags f = new CsUsdcMint.Flags(9);
        CsUsdcMint.Chan c = new CsUsdcMint.Chan("flags.mint");
        String node = CsUsdcMint.Enc.encode(Keys.key(3, 0));
        for (int i = 0; i < 3; i++) {
            Check.isTrue(w.mark(node, T0 + i));
        }
        w.flagWork(f, c, BRIDGE, T0 + 10, new CsUsdcMint.Budget(50));
        Check.eq(0L, c.count);                                                  // 3 marks: no flag
        Check.isTrue(w.mark(node, T0 + 11));
        // the flag table is full of raised flags of others: the change waits and is not lost
        for (int i = 0; i < CsUsdcMint.Flags.MAX; i++) {
            f.set(Keys.key(4, i), 8, true, T0);
        }
        w.flagWork(f, c, BRIDGE, T0 + 12, new CsUsdcMint.Budget(50));
        Check.eq(0L, c.count);
        Check.isTrue(!w.orphans.get(node).on);
        f.set(Keys.key(4, 0), 8, false, T0);                                    // an entry off, but not for 30 days
        w.flagWork(f, c, BRIDGE, T0 + 13, new CsUsdcMint.Budget(50));
        Check.eq(0L, c.count);
        w.flagWork(f, c, BRIDGE, T0 + 31L * 86_400_000L, new CsUsdcMint.Budget(0));   // no budget: nothing changes
        Check.eq(0L, c.count);
        w.flagWork(f, c, BRIDGE, T0 + 31L * 86_400_000L, new CsUsdcMint.Budget(50));  // the marks are old now: off wanted
        Check.eq(0L, c.count);                                                  // never raised, nothing to lower
        Check.eq(0, w.orphans.size());                                          // and the empty entry is dropped
    }

    static void testOrphanFlagRaisedThenLoweredWhenCountBackToThree() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Flags f = new CsUsdcMint.Flags(9);
        CsUsdcMint.Chan c = new CsUsdcMint.Chan("flags.mint");
        String node = CsUsdcMint.Enc.encode(Keys.key(3, 0));
        long day = 86_400_000L;
        for (int i = 0; i < 4; i++) {
            w.mark(node, T0 + i * day);                                         // marks on days 0, 1, 2, 3
        }
        w.flagWork(f, c, BRIDGE, T0 + 3 * day, new CsUsdcMint.Budget(50));
        Check.eq(1L, c.count);
        Check.eq("1|1|" + (T0 + 3 * day), f.text(Keys.key(3, 0), 8));
        w.flagWork(f, c, BRIDGE, T0 + 6 * day, new CsUsdcMint.Budget(50));      // day 0 is 6 days old: 4 live
        Check.eq(1L, c.count);
        w.flagWork(f, c, BRIDGE, T0 + 7 * day, new CsUsdcMint.Budget(50));      // day 0 is 7 days old: 3 live
        Check.eq(2L, c.count);
        Check.eq("2|0|" + (T0 + 7 * day), f.text(Keys.key(3, 0), 8));
        Check.eq(4, w.orphans.get(node).marks.length);
        w.mark(node, T0 + 7 * day);                                             // a fifth mark keeps the last 4
        Check.eq(4, w.orphans.get(node).marks.length);
    }

    static void testOrphanTableBoundedAndEvictsOnlyFlagsOff() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        for (int i = 0; i < CsUsdcMint.Witness.MAX_ORPHANS; i++) {
            Check.isTrue(w.mark(CsUsdcMint.Enc.encode(Keys.key(3, i)), T0 + i));
        }
        Check.isTrue(!w.mark("newcomer-a", T0 + 500));                          // every mark is live: nothing evicted
        Check.isTrue(w.mark("newcomer-a", T0 + 8L * 86_400_000L));              // marks expired: evicts the oldest
        Check.eq(CsUsdcMint.Witness.MAX_ORPHANS, w.orphans.size());
        Check.isTrue(!w.orphans.containsKey(CsUsdcMint.Enc.encode(Keys.key(3, 0))));
        for (CsUsdcMint.Witness.Orphan o : w.orphans.values()) {
            o.on = true;
        }
        Check.isTrue(!w.mark("newcomer-b", T0 + 8L * 86_400_000L + 1));                          // all flags raised: not recorded, no throw
        Check.eq(CsUsdcMint.Witness.MAX_ORPHANS, w.orphans.size());
    }

    static void testParticipationClosesTenMinutesAfterTheEpoch() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(3);
        CsUsdcMint.Chan c = new CsUsdcMint.Chan("participation.mint");
        w.mint(0);
        w.mint(0);
        w.count(0, m.nodes[1]);
        w.count(0, m.nodes[1]);
        w.count(0, Keys.key(5, 0));                                             // not a member: listed after the members
        long end = T0 + CsUsdcMint.Witness.EPOCH_MS;
        w.close(end + 599_999L, T0, m, c, BRIDGE, new CsUsdcMint.Budget(50));
        Check.eq(0L, c.count);
        w.close(end + 600_000L, T0, m, c, BRIDGE, new CsUsdcMint.Budget(0));
        Check.eq(0L, c.count);
        w.close(end + 600_000L, T0, m, c, BRIDGE, new CsUsdcMint.Budget(50));
        Check.eq(1L, c.count);
        String want = CsUsdcMint.Enc.encode(m.nodes[0]) + ":0:2," + CsUsdcMint.Enc.encode(m.nodes[1]) + ":2:2,"
                + CsUsdcMint.Enc.encode(m.nodes[2]) + ":0:2," + CsUsdcMint.Enc.encode(Keys.key(5, 0)) + ":1:2";
        String t = w.closed.get(0L);
        Check.eq("0|9|0x" + MintsTest.hex(CsUsdcMint.Enc.text(want)) + "|" + want, t);
        Check.isTrue(w.open.isEmpty());
    }

    static void testParticipationBounds() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        for (long e = 0; e < 20; e++) {
            w.mint(e);
        }
        Check.eq(CsUsdcMint.Witness.MAX_OPEN, w.open.size());                   // the third epoch is not counted
        for (int i = 0; i < 100; i++) {
            w.count(0, Keys.key(5, i));
        }
        Check.eq(CsUsdcMint.Witness.MAX_WALLETS, w.open.get(0L).done.size());
        for (int i = 0; i < 5; i++) {
            CsUsdcMint.Witness.Part p = w.open.get(0L);
            p.done.put(CsUsdcMint.Enc.encode(Keys.key(5, 0)), CsUsdcMint.Witness.COUNT_CAP);
            w.count(0, Keys.key(5, 0));
        }
        Check.eq(CsUsdcMint.Witness.COUNT_CAP, (long) w.open.get(0L).done.get(CsUsdcMint.Enc.encode(Keys.key(5, 0))));
        // the longest payload is below the certificate's 4,096 B and Cert.parse accepts its Participation
        CsUsdcMint.Members m = members(64);
        for (long e = 0; e < 2; e++) {
            w.open.get(e).expected = CsUsdcMint.Witness.COUNT_CAP;
        }
        for (int i = 0; i < 64; i++) {
            w.open.get(0L).done.put(CsUsdcMint.Enc.encode(m.nodes[i]), CsUsdcMint.Witness.COUNT_CAP);
        }
        CsUsdcMint.Chan c = new CsUsdcMint.Chan("participation.mint");
        w.close(T0 + 10 * CsUsdcMint.Witness.EPOCH_MS, T0, m, c, BRIDGE, new CsUsdcMint.Budget(50));
        Check.eq(2L, c.count);
        Check.eq(CsUsdcMint.Witness.MAX_OPEN, w.closed.size());
        Check.isTrue(w.closed.get(1L).length() < 4096 + 100);
    }

    /** One member sends junk X, then T members send Y: the mismatch opens and names Y (most signers). */
    static void testJunkFirstDoesNotBlindDetection() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);                                      // T = 3
        CsUsdcMint.Mints mints = minted(0, H, 0b00111, T0);
        w.report(mints, 0, O1, 0b00001, m, 3, T0, 0, 0);                        // member A: junk
        Check.eq(-1L, mints.mismatch);
        w.report(mints, 0, O2, 0b00110, m, 3, T0, 0, 0);
        Check.eq(0L, mints.mismatch);                                           // A, B, C: three members, the union is T
    }

    static void testJunkThenTMembersNamesY() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(7);                                      // T = 4
        CsUsdcMint.Mints mints = minted(0, H, 0b0000111, T0);
        w.report(mints, 0, O1, 0b0000001, m, 4, T0, 0, 0);
        w.report(mints, 0, O2, 0b0001110, m, 4, T0, 0, 0);                      // union 4 = T
        Check.eq(0L, mints.mismatch);
        Check.eq("0|0x" + MintsTest.hex(H) + "|0x" + MintsTest.hex(O2) + "|" + T0, mints.mismatchText());
    }

    static void testSplitAcrossThreeHashesIsAMismatch() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);                                      // T = 3
        CsUsdcMint.Mints mints = minted(0, H, 0b00001, T0);
        Check.eq(0L, w.report(mints, 0, Keys.key(9, 1), 0b00010, m, 3, T0, 0, 0)[2]);
        Check.eq(0L, w.report(mints, 0, Keys.key(9, 2), 0b00100, m, 3, T0, 0, 0)[2]);
        Check.eq(1L, w.report(mints, 0, Keys.key(9, 3), 0b01000, m, 3, T0, 0, 0)[2]);
        Check.eq("0|0x" + MintsTest.hex(H) + "|0x" + MintsTest.hex(Keys.key(9, 1)) + "|" + T0, mints.mismatchText());   // tie: earliest
    }

    /** A member's later report of another hash moves its bit; hashes with the same first 8 bytes stay distinct. */
    static void testMemberMovesAndFullHashesCompared() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);
        CsUsdcMint.Mints mints = minted(0, H, 0b00001, T0);
        byte[] a = Keys.key(9, 1);
        byte[] b = a.clone();
        b[31] ^= 1;                                                             // the same 8-byte prefix and more
        w.report(mints, 0, a, 0b00010, m, 4, T0, 0, 0);
        w.report(mints, 0, b, 0b00100, m, 4, T0, 0, 0);
        CsUsdcMint.Mints.Rec r = mints.recs.get(0L);
        Check.eq(2, r.om.length);
        Check.eq(0b00010L, r.om[0]);
        Check.eq(0b00100L, r.om[1]);
        w.report(mints, 0, b, 0b00010, m, 4, T0, 0, 0);                         // member 1 moves from a to b
        Check.eq(0L, r.om[0]);
        Check.eq(0b00110L, r.om[1]);
        Check.eq(0b00110L, r.otherAll);
    }

    /** With the slots taken a new hash only sets the member's union bit (and it still counts toward T). */
    static void testSlotsFullKeepsUnionBit() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(7);                                      // T = 5
        CsUsdcMint.Mints mints = minted(0, H, 0b0000001, T0);
        for (int i = 0; i < CsUsdcMint.Mints.OTHERS; i++) {
            w.report(mints, 0, Keys.key(9, i), 1 << (i + 1), m, 5, T0, 0, 0);
        }
        Check.eq(-1L, mints.mismatch);
        long[] r = w.report(mints, 0, Keys.key(9, 8), 0b1111000, m, 5, T0, 0, 0);   // members 3..6: no slot left
        Check.eq(1L, r[2]);                                                      // the union reaches 5
        Check.eq(CsUsdcMint.Mints.OTHERS, mints.recs.get(0L).om.length);
        Check.eq(0b1111110L, mints.recs.get(0L).otherAll);
    }

    /** A rotation restarts the conflict masks and stops this id's participation and orphan accounting (no double count). */
    static void testRotationDoesNotMixOrDoubleCount() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        CsUsdcMint.Members m = members(5);                                      // T = 3
        CsUsdcMint.Mints mints = minted(0, H, 0b00111, T0);
        w.mint(0);
        w.report(mints, 0, O1, 0b00011, m, 3, T0, 0, 0);                         // set 0: two members, two marks
        long[] r = w.report(mints, 0, O1, 0b00100, m, 3, T0, 0, 1);              // set 1: the bits mean other members
        Check.eq("[0, 0, 0]", java.util.Arrays.toString(r));                      // frozen: no further marks
        Check.eq(-1L, mints.mismatch);                                           // 2 + 1 are not mixed
        Check.eq(true, mints.recs.get(0L).frozen);
        r = w.report(mints, 0, H, 0b11111, m, 3, T0, 0, 1);                      // the main hash: joins, nobody counted
        Check.eq(5L, r[0]);
        Check.eq(0, w.open.get(0L).done.size());
        r = w.report(mints, 0, O1, 0b01011, m, 3, T0, 0, 1);                     // T members of set 1 in all: conflict
        Check.eq(1L, r[2]);
    }

    /** A full table: an entry with a wanted flag (more than 3 live marks, `on` false) is never evicted, nor live evidence. */
    static void testEvictionKeepsPendingFlagAndLiveEvidence() {
        CsUsdcMint.Witness w = new CsUsdcMint.Witness();
        for (int i = 0; i < CsUsdcMint.Witness.MAX_ORPHANS; i++) {
            Check.isTrue(w.mark(CsUsdcMint.Enc.encode(Keys.key(3, i)), T0 + i));
        }
        String pending = CsUsdcMint.Enc.encode(Keys.key(3, 0));                  // the oldest: four live marks, flag not raised
        for (int i = 1; i < 4; i++) {
            Check.isTrue(w.mark(pending, T0 + 10 + i));
        }
        Check.isTrue(!w.orphans.get(pending).on && w.orphans.get(pending).live(T0 + 20) > 3);
        Check.isTrue(!w.mark("newcomer", T0 + 20));                              // every entry has live marks: not recorded
        Check.isTrue(w.orphans.containsKey(pending));
        Check.eq(CsUsdcMint.Witness.MAX_ORPHANS, w.orphans.size());
        long late = T0 + 8L * 86_400_000L;                                       // all marks are old: an empty entry goes
        Check.isTrue(w.mark("newcomer", late));
        Check.isTrue(w.orphans.containsKey("newcomer"));
        Check.eq(CsUsdcMint.Witness.MAX_ORPHANS, w.orphans.size());
    }
}
