/** The lazy-work budget of one call (plan Task 7, B1; Global "at most 50 lazy updates"). */
final class BudgetTest {

    static void testChargedBeforeChangeNeverExceeded() {
        CsUsdcLib.Budget b = new CsUsdcLib.Budget(3);
        Check.eq(0, b.used());
        int changes = 0;
        for (int i = 0; i < 10; i++) {
            if (!b.take()) {
                break;
            }
            changes++;                      // a change happens only after a successful charge
        }
        Check.eq(3, changes);
        Check.eq(3, b.used());
        Check.isTrue(!b.take(), "an exhausted budget refuses");
        Check.eq(3, b.used());              // a refused charge is not counted

        CsUsdcLib.Budget none = new CsUsdcLib.Budget(0);
        Check.isTrue(!none.take(), "a zero budget never charges");
        Check.eq(0, none.used());
    }
}
