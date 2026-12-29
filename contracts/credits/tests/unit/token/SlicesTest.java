/**
 * Token's buyback slices (plan Task 17; spec §5.5.2, D1, N3; legacy Rewards): epochs of 168 hour slots from t0; at the
 * roll sliceBudget = floor6(buybackFund / 168); each slot moves min(sliceBudget, fund, SLICE_MAX), 0 while 1,024 credits
 * are open; fees arriving during an epoch wait for the next roll.
 */
final class SlicesTest {

    static void testRollAndSlice() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        Check.eq(-1L, l.slot);
        l.fund = 1_680_000L;
        Check.eq(0L, l.slot(0));                     // epoch 0: no budget yet (the fund at genesis is 0)
        Check.eq(0L, l.slot);
        Check.eq(0L, l.slot(167));
        Check.eq(10_000L, l.slot(168));              // the roll: 1.68 / 168
        Check.eq(1L, l.epoch);
        Check.eq(10_000L, l.slice);
        l.fund = 5_000_000L;                         // fees during the epoch: the budget waits
        Check.eq(10_000L, l.slot(200));
        Check.eq(29_761L, l.slot(3 * 168));          // whole epochs: floor(5,000,000 / 168)
        Check.eq(3L, l.epoch);
        l.fund = 7L;
        Check.eq(7L, l.slot(3 * 168 + 1));           // at most what is left of the fund
    }

    static void testSliceMaxAndFullTable() {
        CsUsdcToken.Ledger l = new CsUsdcToken.Ledger();
        l.fund = 1_000_000_000L * 200;               // 200,000 csUSDC: the budget exceeds SLICE_MAX
        Check.eq(CsUsdcToken.Ledger.SLICE_MAX, l.slot(168));
        l.open = CsUsdcToken.Ledger.MAX_OPEN;
        Check.eq(0L, l.slot(169));                   // skipped, the slot consumed
        Check.eq(169L, l.slot);
    }
}
