import java.util.Objects;

/** Assertions for the unit tests. */
final class Check {

    interface Body {
        void run() throws Exception;
    }

    private Check() {
    }

    static void eq(Object expected, Object actual) {
        if (!Objects.equals(expected, actual)) {
            throw new AssertionError("expected <" + expected + "> but was <" + actual + ">");
        }
    }

    static void isTrue(boolean condition) {
        if (!condition) {
            throw new AssertionError("expected true");
        }
    }

    static void isTrue(boolean condition, String what) {
        if (!condition) {
            throw new AssertionError(what);
        }
    }

    /** body must throw an IllegalStateException whose message starts with prefix + ":". */
    static String throwsPrefix(String prefix, Body body) {
        try {
            body.run();
        } catch (IllegalStateException e) {
            String m = e.getMessage();
            if (m == null || !m.startsWith(prefix + ":")) {
                throw new AssertionError("expected an error \"" + prefix + ": ...\" but got \"" + m + "\"");
            }
            return m;
        } catch (Exception e) {
            throw new AssertionError("expected IllegalStateException \"" + prefix + ": ...\" but got " + e);
        }
        throw new AssertionError("expected an error \"" + prefix + ": ...\" but nothing was thrown");
    }
}
