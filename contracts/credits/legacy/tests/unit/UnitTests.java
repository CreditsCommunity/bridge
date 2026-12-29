import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.util.ArrayList;
import java.util.List;

/**
 * Zero-dependency runner: runs the static no-argument test* methods of the classes named on the
 * command line, in name order. An argument is a class name (AmtTest) or a single method
 * (AmtTest.testUnitsConversion). Prints one line per failure and "N passed, M failed".
 */
public final class UnitTests {

    public static void main(String[] args) throws Exception {
        int passed = 0;
        int failed = 0;
        for (String arg : args) {
            int dot = arg.indexOf('.');
            String cls = dot < 0 ? arg : arg.substring(0, dot);
            String only = dot < 0 ? null : arg.substring(dot + 1);
            Class<?> c = Class.forName(cls);
            List<Method> tests = new ArrayList<>();
            for (Method m : c.getDeclaredMethods()) {
                if (m.getName().startsWith("test") && m.getParameterCount() == 0
                        && Modifier.isStatic(m.getModifiers()) && (only == null || only.equals(m.getName()))) {
                    tests.add(m);
                }
            }
            if (tests.isEmpty()) {
                System.out.println("FAIL " + arg + ": no test found");
                failed++;
                continue;
            }
            tests.sort((a, b) -> a.getName().compareTo(b.getName()));
            for (Method m : tests) {
                m.setAccessible(true);
                try {
                    m.invoke(null);
                    passed++;
                } catch (InvocationTargetException e) {
                    failed++;
                    Throwable t = e.getCause();
                    System.out.println("FAIL " + cls + "." + m.getName() + ": " + t);
                    for (StackTraceElement s : t.getStackTrace()) {
                        if (s.getClassName().equals(cls)) {
                            System.out.println("    at " + s);
                            break;
                        }
                    }
                }
            }
        }
        System.out.println(passed + " passed, " + failed + " failed");
        System.exit(failed == 0 && passed > 0 ? 0 : 1);
    }
}
