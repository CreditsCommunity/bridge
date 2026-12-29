//! module: Budget
    /**
     * The lazy-work budget of one call (plan Task 7, B1; §5.11: at most 50 lazy updates per call).
     * The caller charges it before each change (take) and stops when take answers false, so the
     * budget is never exceeded. Not stored in state: one per call.
     */
    static final class Budget {
        final int max;
        int used;

        Budget(int max) {
            this.max = max;
        }

        boolean take() {
            if (used >= max) {
                return false;
            }
            used++;
            return true;
        }

        int used() {
            return used;
        }
    }
