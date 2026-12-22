/**
 * SeqWin (plan Decision 18, spec §7.11): the received-seq dedup window of a superseding target. It
 * decides counting only (first receipt feeds Chan.add); getCertDone's receipt answers.
 */
final class SeqWinTest {

    static void testFirstOncePerSeq() {
        CsUsdcLib.SeqWin w = new CsUsdcLib.SeqWin();
        Check.isTrue(w.first(5), "first receipt of 5");
        Check.isTrue(!w.first(5), "a repeat is not first");
        Check.isTrue(w.first(1), "an earlier seq inside the window is first (any order)");
        Check.isTrue(w.first(255), "the top of the first window");
        Check.isTrue(!w.first(255), "repeat");
        Check.eq(0L, w.below);
        // 300 slides the window: [45, 301)
        Check.isTrue(w.first(300), "a seq past the window slides it");
        Check.eq(45L, w.below);
        Check.isTrue(!w.first(5), "5 is now below the window");
        Check.isTrue(!w.first(44), "below the window");
        Check.isTrue(!w.first(255), "255 kept its bit across the slide");
        Check.isTrue(!w.first(300), "repeat after the slide");
        Check.isTrue(w.first(45), "the bottom of the new window, never received");
        Check.isTrue(w.first(299), "inside, never received");
        // a far jump clears the window
        Check.isTrue(w.first(10_000), "far ahead");
        Check.eq(10_000L - 255, w.below);
        Check.isTrue(!w.first(300), "below now");
        Check.isTrue(w.first(10_000 - 255), "bottom of the window");
        Check.isTrue(!w.first(10_000), "repeat");
        Check.isTrue(!w.first(-1), "a negative seq is below");
        // slides by every distance 1..256 keep exactly the bits still inside
        for (int d = 1; d <= 257; d++) {
            CsUsdcLib.SeqWin x = new CsUsdcLib.SeqWin();
            for (long s = 0; s < 256; s += 3) {
                x.first(s);
            }
            x.first(255 + d);
            for (long s = 0; s < 256; s++) {
                boolean inside = s >= d;
                boolean had = s % 3 == 0;
                Check.isTrue(x.first(s) == (inside && !had), "slide " + d + " seq " + s);
            }
        }
    }

    static void testReceipt() {
        CsUsdcLib.SeqWin w = new CsUsdcLib.SeqWin();
        w.first(10);
        w.first(11);
        // inside the window
        Check.eq("applied", w.receipt(10, true, true));
        Check.eq("received", w.receipt(11, false, false));       // counted, superseded or ignored
        Check.eq("none", w.receipt(12, false, true));            // not received: re-sent
        Check.eq("none", w.receipt(400, false, true));           // above the window, not received
        w.first(600);                                             // window [345, 601)
        // below the window: applied (late), not appliable (stale), still appliable (none)
        Check.eq("late", w.receipt(10, true, true));
        Check.eq("stale", w.receipt(11, false, false));
        Check.eq("none", w.receipt(12, false, true));
        Check.eq("applied", w.receipt(600, true, true));
    }
}
