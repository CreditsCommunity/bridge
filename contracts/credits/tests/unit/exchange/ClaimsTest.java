import java.math.BigDecimal;

/** CS claims (plan Task 9; spec §5.7.3, N8, P4, R4): scale 6, the 1-CS rule, untouched, the 180-day eviction. */
final class ClaimsTest {

    static final long T0 = 1_700_000_000_000L;
    static final long DAY = 86_400_000L;

    static byte[] w(int i) {
        return Keys.key(7, i);
    }

    static BigDecimal cs(String s) {
        return new BigDecimal(s);
    }

    /** A full table: 1,024 claims of `each` CS credited at T0. */
    static CsUsdcExchange.CsClaims full(String each) {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        for (int i = 0; i < CsUsdcExchange.CsClaims.MAX; i++) {
            Check.isTrue(c.credit(w(i), cs(each), T0 + i, true), "slot " + i);
        }
        return c;
    }

    static void testCreditedAtScale6() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        Check.isTrue(c.credit(w(1), cs("1.5"), T0, false), "credited");
        Check.isTrue(c.credit(w(1), cs("0.000001"), T0, false), "an existing claim takes any amount");
        Check.eq(1_500_001L, c.of(w(1)));
        Check.isTrue(c.credit(w(2), cs("0"), T0, false), "zero credits nothing");
        Check.eq(1, c.count());
    }

    /** A new claim from a buy needs at least 1 CS; conversions, rewards and returns are exempt. */
    static void testNewClaimNeedsOneCs() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        Check.isTrue(!c.credit(w(1), cs("0.999999"), T0, false), "skipped");
        Check.eq(0, c.count());
        Check.isTrue(c.credit(w(1), cs("1"), T0, false), "1 CS opens a claim");
        Check.isTrue(c.credit(w(2), cs("0.000001"), T0, true), "exempt");
    }

    /** A claim is untouched since its last credit or its last delivery. */
    static void testUntouchedDefinition() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        c.credit(w(1), cs("5"), T0, true);
        Check.eq(Keys.wallet(7, 1) + "|5.000000|" + T0, c.text(0, 10));
        c.credit(w(1), cs("1"), T0 + DAY, true);
        Check.eq(Keys.wallet(7, 1) + "|6.000000|" + (T0 + DAY), c.text(0, 10));
        // a full delivery removes it; a partial one (above 10^8) touches the rest
        c.credit(w(2), cs("100000001"), T0, true);
        Check.eq(cs("100000000.000000"), c.take(w(2), T0 + 2 * DAY));
        Check.eq(1_000_000L, c.of(w(2)));
        Check.isTrue(c.text(0, 10).endsWith("|1.000000|" + (T0 + 2 * DAY)), c.text(0, 10));
        Check.eq(cs("6.000000"), c.take(w(1), T0 + 3 * DAY));
        Check.eq(0L, c.of(w(1)));
        Check.eq(1, c.count());
    }

    static void testDeliveryBelow0001Refused() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        c.credit(w(1), cs("0.000999"), T0, true);
        Check.throwsPrefix("amount", () -> c.take(w(1), T0));
        Check.throwsPrefix("amount", () -> c.take(w(2), T0));
        Check.eq(999L, c.of(w(1)));
    }

    /**
     * Final review I-2: buys and conversions (room) stop 256 slots short of the table; rewards and returns (credit)
     * still take them, so 768 claims nobody can deliver never keep a payout out. An existing claim always takes more.
     */
    static void testRoomLeavesTheLastSlotsForPayouts() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        int open = CsUsdcExchange.CsClaims.MAX - CsUsdcExchange.CsClaims.RESERVED;
        Check.eq(768, open);
        for (int i = 0; i < open; i++) {
            Check.isTrue(c.room(w(i), T0), "room " + i);
            Check.isTrue(c.credit(w(i), cs("2"), T0 + i, true), "slot " + i);
        }
        Check.isTrue(!c.room(w(5000), T0 + open), "no room for a buy or a conversion");
        Check.isTrue(c.room(w(3), T0 + open), "an existing claim");
        for (int i = open; i < CsUsdcExchange.CsClaims.MAX; i++) {
            Check.isTrue(c.credit(w(5000 + i), cs("2"), T0 + i, true), "a payout takes reserved slot " + i);
        }
        Check.eq(CsUsdcExchange.CsClaims.MAX, c.count());
        Check.isTrue(!c.room(w(9000), T0 + DAY), "full, nothing gives way");
        Check.isTrue(c.room(w(9000), T0 + CsUsdcExchange.CsClaims.CLAIM_EVICT_MS), "full, the stale claim gives way");
    }

    /** Full table: a claim untouched for 179 days is kept (no room: false), at 180 days it goes to the dust. */
    static void testEvictOnly180DaysUntouchedWhenFull() {
        CsUsdcExchange.CsClaims c = full("2");
        long at = T0 + CsUsdcExchange.CsClaims.CLAIM_EVICT_MS;
        Check.isTrue(!c.room(w(5000), at - 1), "179.99 days: no room");
        Check.isTrue(!c.credit(w(5000), cs("3"), at - 1, true), "limit");
        Check.eq(0L, c.dust);
        Check.isTrue(c.room(w(5000), at), "180 days: room");
        Check.isTrue(c.credit(w(5000), cs("3"), at, true), "credited");
        Check.eq(0L, c.of(w(0)));                    // the oldest untouched claim went
        Check.eq(2_000_000L, c.dust);
        Check.eq(2_000_000L, c.of(w(1)));
        Check.eq(CsUsdcExchange.CsClaims.MAX, c.count());
        // an existing claim is credited however full the table is
        Check.isTrue(c.credit(w(7), cs("1"), at - 5 * DAY, true), "existing");
    }

    /**
     * S1-1: from 768 claims up a new claim takes the place of one untouched for 180 days, so claims nobody can
     * deliver do not keep new wallets out for ever; below 768 nothing gives way.
     */
    static void testStaleClaimGivesWayFrom768() {
        CsUsdcExchange.CsClaims c = new CsUsdcExchange.CsClaims();
        int open = CsUsdcExchange.CsClaims.MAX - CsUsdcExchange.CsClaims.RESERVED;
        for (int i = 0; i < open; i++) {
            Check.isTrue(c.credit(w(i), cs("2"), T0 + i, true), "slot " + i);
        }
        long at = T0 + CsUsdcExchange.CsClaims.CLAIM_EVICT_MS;
        Check.isTrue(!c.room(w(5000), at - 1), "179.99 days: no room for a buy");
        Check.isTrue(c.room(w(5000), at), "180 days: the stale claim gives way to a buy");
        Check.isTrue(c.credit(w(5000), cs("3"), at, false), "credited");
        Check.eq(0L, c.of(w(0)));
        Check.eq(2_000_000L, c.dust);
        Check.eq(2_000_000L, c.of(w(1)));
        Check.eq(open, c.count());
        // a payout into the reserved slots also sends a stale claim to the dust, and the table does not grow
        Check.isTrue(c.credit(w(5001), cs("1"), at + 1, true), "payout");
        Check.eq(0L, c.of(w(1)));
        Check.eq(open, c.count());
        // with nothing stale a payout still takes a reserved slot
        Check.isTrue(c.credit(w(5002), cs("1"), at + 1, true), "payout");
        Check.eq(open + 1, c.count());
        Check.eq(4_000_000L, c.dust);
        // below 768 nothing gives way, however old
        CsUsdcExchange.CsClaims d = new CsUsdcExchange.CsClaims();
        for (int i = 0; i < open - 1; i++) {
            d.credit(w(i), cs("2"), T0, true);
        }
        Check.isTrue(d.credit(w(5000), cs("3"), T0 + 2 * CsUsdcExchange.CsClaims.CLAIM_EVICT_MS, false), "room");
        Check.eq(2_000_000L, d.of(w(0)));
        Check.eq(0L, d.dust);
        Check.eq(open, d.count());
    }

    /** The smallest claim below 0.001 CS gives way first; a claim of at least 0.001 CS is never dropped early. */
    static void testClaimAtLeast0001NeverDropped() {
        CsUsdcExchange.CsClaims c = full("0.001");
        Check.isTrue(!c.credit(w(5000), cs("100"), T0 + DAY, true), "no room");
        c.credit(w(9), cs("0"), T0, true);
        CsUsdcExchange.CsClaims d = new CsUsdcExchange.CsClaims();
        for (int i = 0; i < CsUsdcExchange.CsClaims.MAX - CsUsdcExchange.CsClaims.RESERVED; i++) {
            d.credit(w(i), cs(i == 3 ? "0.000500" : i == 4 ? "0.000400" : "1"), T0, true);
        }
        Check.isTrue(d.credit(w(5000), cs("1"), T0, true), "room from the smallest");
        Check.eq(0L, d.of(w(4)));
        Check.eq(500L, d.of(w(3)));
        Check.eq(400L, d.dust);
    }

    static void testSumAndText() {
        CsUsdcExchange.CsClaims c = full("1");
        Check.eq(1024_000_000L, c.sum());
        Check.eq(100, c.text(0, 500).split("\n").length);
        Check.eq(24, c.text(1000, 100).split("\n").length);
        Check.eq("", c.text(2000, 10));
    }
}
