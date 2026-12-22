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

        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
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

    /** An override reached only through the base type: FixSub.f stays, the base's dead method goes. */
    static class FixBase {
        int f() {
            return 1;
        }

        int g() {
            return f();
        }

        int baseDead() {
            return 0;
        }
    }

    static final class FixSub extends FixBase {
        @Override
        int f() {
            return 2;
        }
    }

    /** A lambda and a method reference: viaRef is reached only through a method handle. */
    static final class FixLam {
        static int run() {
            java.util.function.IntSupplier s = FixLam::viaRef;
            java.util.function.IntSupplier t = () -> viaLambda();
            return s.getAsInt() + t.getAsInt();
        }

        static int viaRef() {
            return 3;
        }

        static int viaLambda() {
            return helper();
        }

        static int helper() {
            return 4;
        }

        static int dead() {
            return 5;
        }
    }

    /** Same-name overloads stay together. */
    static final class FixOvl {
        static int h(int x) {
            return 10;
        }

        static int h(long x) {
            return 20;
        }

        static int h(Object x) {
            return 30;
        }
    }

    /** A static {} block keeps its whole initialiser, w included. */
    static final class FixBlk {
        static int v;
        static int w;

        static {
            v = init();
            w = 7;
        }

        static int init() {
            return 5;
        }
    }

    /** Serializable without a declared UID: every member stays (the computed UID depends on them). */
    static final class FixNoUid implements java.io.Serializable {
        long v;

        FixNoUid(long v) {
            this.v = v;
        }

        long unused() {
            return v;
        }
    }

    /** An enum and a nested interface: kept whole. */
    enum FixColor {
        RED, GREEN;

        int code() {
            return ordinal() + 1;
        }

        int unusedEnum() {
            return 2;
        }
    }

    interface FixShape {
        int area();
    }

    /** Anonymous and local classes live inside the method that declares them. */
    static final class FixAnon {
        static int anon() {
            FixShape s = new FixShape() {
                public int area() {
                    return 6;
                }
            };
            return s.area();
        }

        static int local() {
            class Sq implements FixShape {
                public int area() {
                    return 9;
                }

                int deadLocal() {
                    return 0;
                }
            }
            return new Sq().area();
        }
    }

    /** A generic bridge: FixStr has a synthetic Object make() calling String make(). */
    abstract static class FixGen<T> {
        abstract T make();
    }

    static final class FixStr extends FixGen<String> {
        @Override
        String make() {
            return "gen";
        }

        String deadStr() {
            return "";
        }
    }

    /** An inner (non-static) class. */
    static final class FixHolder {
        final Inner in = new Inner();

        int get() {
            return in.val();
        }

        int outerHelp() {
            return 9;
        }

        int dead() {
            return 1;
        }

        final class Inner {
            int val() {
                return outerHelp();
            }

            int deadInner() {
                return 0;
            }
        }
    }

    /** A constant used only in a switch label stays; its unused neighbour goes. */
    static final class FixSwitch {
        static final int LABEL = 3;
        static final int NOT_USED = 4;

        static int pick(int x) {
            switch (x) {
                case LABEL:
                    return 1;
                default:
                    return 0;
            }
        }
    }

    /**
     * Static initialisers with effects on what is used (review fix rounds 1 and 2): SIDE writes ARR, ADDED
     * adds to LIST, Cnt.S and Cnt.S2 run C's toString, Pr.P advances R. Nobody reads them, but the static
     * initialiser of a class in use stays whole, so they all stay (UNUSED_BIG too).
     */
    static final class FixHide {
        static final long[] ARR = new long[2];
        static final int SIDE = (int) (ARR[0] = 5);
        static final java.util.ArrayList<String> LIST = new java.util.ArrayList<>();
        static final boolean ADDED = LIST.add("x");
        static final java.math.BigInteger UNUSED_BIG = java.math.BigInteger.valueOf(7);
        static final String[] TABLE = {"a", "b"};

        /** Review fix round 2, hole A: concatenation and String.valueOf run C's toString, which counts. */
        static final class Cnt {
            int n;

            @Override
            public String toString() {
                n++;
                return "c";
            }

            static final Cnt C = new Cnt();
            static final String S = "" + C;
            static final String S2 = String.valueOf(C);
        }

        /** Hole B: probablePrime advances the shared Random R. */
        static final class Pr {
            static final java.util.Random R = new java.util.Random(1);
            static final java.math.BigInteger P = java.math.BigInteger.probablePrime(16, R);
        }
    }
