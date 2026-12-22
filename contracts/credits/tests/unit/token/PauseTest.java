/**
 * Token's pause, both levels (plan Task 19; spec §5.10, §8.9, D2, D9, D16, H2): the single level opened by the first
 * pauser, the full level by a further distinct pauser for 72 h and its renewal, no pause twice per episode, the
 * 7-day cooldown and the 30-day ban after an unfounded one, U to end an episode, the unfounded flag (reason 16) raised
 * when the flag table has room and lowered after 30 days, the flag table never refusing anything.
 */
final class PauseTest {

    static final long T0 = 1_700_000_000_000L;
    static final long H = 3_600_000L;
    static final long D = 24 * H;

    /** 7 members: T = 4, U = 5. */
    static CsUsdcToken.Members m7() {
        return CsUsdcToken.Members.parse(StateBudgetTest.members(7));
    }

    static String w(CsUsdcToken.Members m, int i) {
        return CsUsdcToken.Enc.of(m.nodes[i]);
    }

    static void testSingleThenFullThenRenewed() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        Check.eq("0|0|-1|-1|-1|-1", p.text(T0));
        Check.isTrue(!p.pause(w(m, 0), "watchdog", T0), "first pauser: single level");
        Check.eq("1|1|" + w(m, 0) + "|-1|" + T0 + "|-1", p.text(T0));
        Check.throwsPrefix("state", () -> p.pause(w(m, 0), "again", T0 + 1));      // once per episode
        Check.isTrue(p.pause(w(m, 2), "confirmed", T0 + H), "second distinct pauser: full");
        Check.eq("2|1|" + w(m, 0) + "|" + w(m, 2) + "|" + T0 + "|" + (T0 + 73 * H), p.text(T0 + H));
        Check.isTrue(p.full(T0 + 73 * H - 1), "full until 72 h");
        Check.isTrue(!p.full(T0 + 73 * H), "the full level expires");
        Check.eq(1, Integer.parseInt(p.text(T0 + 80 * H).substring(0, 1)));        // single again, never automatic full
        Check.isTrue(p.pause(w(m, 4), "renew", T0 + 80 * H), "a third distinct pauser renews");
        Check.eq(T0 + 152 * H, p.fullUntil);
        Check.eq(w(m, 2), p.second);                                               // second stays the first further pauser
        Check.isTrue(p.on, "still the same episode");
        Check.eq(1L, p.nonce);
    }

    static void testSingleStaysSingleForever() {
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m7(), 0), "x", T0);
        Check.isTrue(!p.full(T0 + 365 * D), "no automatic full pause (revision 9.6)");
        Check.eq(1, Integer.parseInt(p.text(T0 + 365 * D).substring(0, 1)));
    }

    static void testReason() {
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        Check.throwsPrefix("limit", () -> p.pause(w(m7(), 0), "x".repeat(81), T0));
        Check.throwsPrefix("mismatch", () -> p.pause(w(m7(), 0), "tab\there", T0));
        Check.throwsPrefix("mismatch", () -> p.pause(w(m7(), 0), "caf\u00e9", T0));
        Check.isTrue(!p.on, "nothing changed");
        p.pause(w(m7(), 0), "x".repeat(80), T0);
        Check.isTrue(p.on, "80 characters pass");
    }

    /** U = 5 of 7: four approvals are not enough; a repeat does not count twice; a member that left stops counting. */
    static void testApprovalsNeedU() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m, 0), "x", T0);
        for (int i = 1; i <= 4; i++) {
            Check.eq(i, p.approve(w(m, i), false, m));
        }
        Check.eq(4, p.approve(w(m, 4), false, m));
        String[] e = StateBudgetTest.members(8).split(",");
        CsUsdcToken.Members other = CsUsdcToken.Members.parse(String.join(",", e[0], e[2], e[3], e[4], e[5], e[6], e[7]));
        Check.eq(3, p.approvals(other));                                           // member 1 left: it stops counting
        Check.eq(5, p.approve(w(m, 5), false, m));
        Check.isTrue(!p.unfounded(m), "nobody declared it unfounded");
    }

    static void testUnfoundedNeedsU() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m, 0), "x", T0);
        for (int i = 1; i <= 5; i++) {
            p.approve(w(m, i), i <= 4, m);                                          // four say unfounded
        }
        Check.isTrue(!p.unfounded(m), "4 < U");
        p.approve(w(m, 6), true, m);
        Check.isTrue(p.unfounded(m), "5 declared it unfounded");
    }

    /** Cooldown 7 days after a pause, 30 days after an unfounded one; the entry is gone once expired. */
    static void testCooldownAndBan() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m, 0), "x", T0);
        p.end(T0 + H, false);
        Check.isTrue(!p.on, "ended");
        Check.eq("0|1|-1|-1|-1|-1", p.text(T0 + H));
        Check.throwsPrefix("time", () -> p.pause(w(m, 0), "x", T0 + 7 * D - 1));
        p.pause(w(m, 0), "x", T0 + 7 * D);
        Check.eq(2L, p.nonce);
        p.end(T0 + 8 * D, true);                                                   // unfounded
        Check.throwsPrefix("time", () -> p.pause(w(m, 0), "x", T0 + 38 * D - 1));
        p.pause(w(m, 0), "x", T0 + 38 * D);
        Check.eq(3L, p.nonce);
    }

    static CsUsdcToken.Flags fullTable(CsUsdcToken.Members m) {
        CsUsdcToken.Flags f = new CsUsdcToken.Flags(CsUsdcToken.SOURCE);
        for (int i = 0; i < CsUsdcToken.Flags.MAX; i++) {
            Check.isTrue(f.set(Keys.key(6, i), 1, true, T0), "filled");
        }
        return f;
    }

    /** The flag is raised and then lowered 30 days after the episode ended; each change is one channel record. */
    static void testFlagRaisedAndLowered() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Flags f = new CsUsdcToken.Flags(CsUsdcToken.SOURCE);
        CsUsdcToken.Chan c = new CsUsdcToken.Chan("flags.token");
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m, 0), "x", T0);
        p.end(T0 + H, true);
        byte[] br = Keys.key(9, 9);
        p.flagWork(f, c, br, T0 + H, new CsUsdcToken.Budget(50));
        Check.eq("1|1|" + (T0 + H), f.text(m.nodes[0], 16));
        Check.eq(1L, c.count);
        Check.eq(1, p.flagged.size());
        p.flagWork(f, c, br, T0 + 29 * D, new CsUsdcToken.Budget(50));            // nothing yet
        Check.eq(1L, c.count);
        p.flagWork(f, c, br, T0 + H + 30 * D, new CsUsdcToken.Budget(50));
        Check.eq("2|0|" + (T0 + H + 30 * D), f.text(m.nodes[0], 16));
        Check.eq(2L, c.count);
        Check.eq(0, p.flagged.size());
    }

    /** A full flag table waits: nothing is refused; the flag is raised once an entry off for 30 days can be evicted. */
    static void testFlagWaitsForRoom() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Flags f = fullTable(m);
        CsUsdcToken.Chan c = new CsUsdcToken.Chan("flags.token");
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        byte[] br = Keys.key(9, 9);
        f.set(Keys.key(6, 0), 1, false, T0);                                       // one entry off since T0
        p.pause(w(m, 0), "x", T0 + 20 * D);
        p.end(T0 + 20 * D, true);                                                  // flag due until T0 + 50 days
        p.flagWork(f, c, br, T0 + 20 * D, new CsUsdcToken.Budget(50));
        Check.eq("0|0|0", f.text(m.nodes[0], 16));                                 // no room: waits
        Check.eq(1, p.flagged.size());
        p.flagWork(f, c, br, T0 + 30 * D, new CsUsdcToken.Budget(50));             // off for exactly 30 days: not yet
        Check.eq("0|0|0", f.text(m.nodes[0], 16));
        long at = T0 + 31 * D;
        p.flagWork(f, c, br, at, new CsUsdcToken.Budget(50));
        Check.eq(CsUsdcToken.Flags.MAX, f.entries.size());
        Check.eq((CsUsdcToken.Flags.MAX + 2) + "|1|" + at, f.text(m.nodes[0], 16));   // the seq continues above every value used
        Check.eq(1L, c.count);
    }

    /** A flag still waiting when its 30 days pass is dropped, never raised late. */
    static void testWaitingFlagExpires() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Flags f = fullTable(m);
        CsUsdcToken.Chan c = new CsUsdcToken.Chan("flags.token");
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        p.pause(w(m, 0), "x", T0);
        p.end(T0, true);
        p.flagWork(f, c, Keys.key(9, 9), T0 + 31 * D, new CsUsdcToken.Budget(50));
        Check.eq(0, p.flagged.size());
        Check.eq("0|0|0", f.text(m.nodes[0], 16));
        Check.eq(0L, c.count);
    }

    /** Each change is charged to the budget before it; a spent budget leaves the work for the next call. */
    static void testFlagWorkBudget() {
        CsUsdcToken.Members m = m7();
        CsUsdcToken.Flags f = new CsUsdcToken.Flags(CsUsdcToken.SOURCE);
        CsUsdcToken.Chan c = new CsUsdcToken.Chan("flags.token");
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        for (int i = 0; i < 3; i++) {
            p.pause(w(m, i), "x", T0);
        }
        p.end(T0, true);
        CsUsdcToken.Budget b = new CsUsdcToken.Budget(2);
        p.flagWork(f, c, Keys.key(9, 9), T0, b);
        Check.eq(2L, c.count);
        p.flagWork(f, c, Keys.key(9, 9), T0, new CsUsdcToken.Budget(2));
        Check.eq(3L, c.count);
    }

    /** One call's lazy budget is 50: 60 waiting flags are raised 50 at a time; a second budget is never taken (§5.11). */
    static void testFlagWorkNeverMoreThanTheBudget() {
        CsUsdcToken.Pause p = new CsUsdcToken.Pause();
        for (int i = 0; i < 60; i++) {
            p.flagged.put(CsUsdcToken.Enc.of(Keys.key(7, i)), new long[] {T0 + 30 * D, 0});
        }
        CsUsdcToken.Flags f = new CsUsdcToken.Flags(CsUsdcToken.SOURCE);
        CsUsdcToken.Chan c = new CsUsdcToken.Chan("flags.token");
        CsUsdcToken.Budget b = new CsUsdcToken.Budget(50);
        p.flagWork(f, c, Keys.key(9, 9), T0, b);
        Check.eq(50L, c.count);
        Check.eq(50, b.used);
        p.flagWork(f, c, Keys.key(9, 9), T0, new CsUsdcToken.Budget(50));
        Check.eq(60L, c.count);
    }

    /**
     * end() keeps the cooldown table within MAX_UNTIL without ever skipping a sanction: with 128 live cooldowns of other
     * members and N pausers (some expired out of the table), every pauser gets its 30-day ban and its flag, and the
     * soonest-expiring other cooldowns go.
     */
    static void testEndNeverSkipsASanctionAndKeepsUntilBounded() {
        for (int n : new int[] {1, 5, 64}) {
            CsUsdcToken.Pause p = new CsUsdcToken.Pause();
            p.on = true;
            for (int i = 0; i < n; i++) {
                p.pausers.add(CsUsdcToken.Enc.of(Keys.key(7, i)));
            }
            for (int i = 0; i < CsUsdcToken.Pause.MAX_UNTIL; i++) {
                p.until.put(CsUsdcToken.Enc.of(Keys.key(8, i)), T0 + (i == 0 ? 1 : 10 + i) * D);   // live, i = 0 soonest
            }
            p.until.put(CsUsdcToken.Enc.of(Keys.key(8, 999)), T0 - 1);                              // expired
            p.end(T0, true);
            Check.isTrue(p.until.size() <= CsUsdcToken.Pause.MAX_UNTIL, "until within the bound");
            Check.eq(n, p.flagged.size());
            for (String w : p.flagged.keySet()) {
                Check.eq(T0 + 30 * D, p.until.get(w));
                Check.eq(T0 + 30 * D, p.flagged.get(w)[0]);
            }
            Check.isTrue(!p.until.containsKey(CsUsdcToken.Enc.of(Keys.key(8, 999))), "expired entry pruned");
            if (n > 1) {
                Check.isTrue(!p.until.containsKey(CsUsdcToken.Enc.of(Keys.key(8, 0))), "soonest other cooldown evicted first");
            }
        }
    }
}
