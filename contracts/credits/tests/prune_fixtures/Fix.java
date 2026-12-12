//! module: Fix
//! requires: Err Decisions
    /** Calls: called -> helper -> deeper are kept; uncalled and the unused statics go. */
    static final class FixCalls {
        static final int USED_CONST = 5;
        static final int UNUSED_CONST = 7;
        static final byte[] UNUSED_TABLE = {1, 2, 3};
        static int unusedCounter;

        static int called() {
            return helper() + USED_CONST;
        }

        static int helper() {
            return deeper() + 1;
        }

        static int deeper() {
            return 2;
        }

        /** Called by nobody. */
        static int uncalled() {
            return unusedCounter + UNUSED_TABLE.length + UNUSED_CONST;
        }
    }

    /** A static initializer that calls a method of the contract stays, even for a field read by nobody. */
    static final class FixInit {
        static int hits;
        static final int[] TABLE = fill();

        static int[] fill() {
            hits++;
            return new int[2];
        }
    }

    /** Reached only from a getter of the outer. */
    static final class FixGetter {
        static long only() {
            return 1;
        }

        static long never() {
            return 2;
        }
    }

    /** Implements Decisions.Target: every method of the interface stays, called or not. */
    static final class FixTarget implements Decisions.Target {
        public int risk(int kind, String key, String value) {
            return Decisions.RISK_NOW;
        }

        public int threshold(int kind, String key, int n) {
            return n / 2 + 1;
        }

        public void apply(int kind, String key, String value, long executedAt, long now) {
        }

        int unusedHelper() {
            return 1;
        }
    }

    /** Stored in state: Comparable, toString, the serialization hooks, an unread field and the UID stay. */
    static final class FixItem implements Comparable<FixItem>, java.io.Serializable {
        private static final long serialVersionUID = 1L;
        final long v;
        long unread;

        FixItem(long v) {
            this.v = v;
        }

        @Override
        public int compareTo(FixItem o) {
            return Long.compare(v, o.v);
        }

        @Override
        public String toString() {
            return "item " + v;
        }

        @Override
        public boolean equals(Object o) {
            return o instanceof FixItem && ((FixItem) o).v == v;
        }

        @Override
        public int hashCode() {
            return Long.hashCode(v);
        }

        private void writeObject(java.io.ObjectOutputStream out) throws java.io.IOException {
            out.defaultWriteObject();
        }

        private void readObject(java.io.ObjectInputStream in) throws java.io.IOException, ClassNotFoundException {
            in.defaultReadObject();
        }

        long unusedMethod() {
            return v;
        }
    }

    /** Referenced by nobody: the whole class goes. */
    static final class FixEmpty {
        static int nothing() {
            return 0;
        }
    }

    /**
     * Referenced by nobody, though stored-class-like: its constants share names with kept ones
     * (serialVersionUID, USED_CONST), which must not keep the class.
     */
    static final class FixUnusedStored implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int USED_CONST = 9;
        long x;
    }
