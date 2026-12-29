//! module: Err
    /** The one error constructor (Decision 1, N2): IllegalStateException("<prefix>: <detail>"). */
    static final class Err {
        private Err() {
        }

        static IllegalStateException err(String prefix, String detail) {
            return new IllegalStateException(prefix + ": " + detail);
        }
    }
