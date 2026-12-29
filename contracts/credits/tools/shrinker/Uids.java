import java.io.File;
import java.io.ObjectStreamClass;
import java.io.Serializable;
import java.lang.reflect.Field;
import java.lang.reflect.Modifier;
import java.net.URL;
import java.net.URLClassLoader;

/** Serialized-form helper of tools/shrink_probe.py: java Uids JAR STUBS_JAR CLASS...
 *  One line per class, tab separated: NAME ser sc explicit uid  |  NAME MISSING  |  NAME ERR text.
 *  ser: assignable to java.io.Serializable (transitively); sc: assignable to com.credits.scapi.v3.SmartContract;
 *  explicit: the class declares a static final long serialVersionUID; uid: ObjectStreamClass's
 *  serialVersionUID (the declared one, else the one computed from the members). No class is initialized. */
public class Uids {
    public static void main(String[] a) throws Exception {
        URL[] urls = {new File(a[0]).toURI().toURL(), new File(a[1]).toURI().toURL()};
        try (URLClassLoader l = new URLClassLoader(urls, null)) {
            Class<?> sc = null;
            try { sc = Class.forName("com.credits.scapi.v3.SmartContract", false, l); } catch (Throwable t) { }
            for (int i = 2; i < a.length; i++) {
                String n = a[i].replace('/', '.');
                try {
                    Class<?> c = Class.forName(n, false, l);
                    boolean ser = Serializable.class.isAssignableFrom(c);
                    boolean isSc = sc != null && sc.isAssignableFrom(c);
                    boolean explicit = false;
                    try {
                        Field f = c.getDeclaredField("serialVersionUID");
                        explicit = f.getType() == long.class && Modifier.isStatic(f.getModifiers())
                            && Modifier.isFinal(f.getModifiers());
                    } catch (NoSuchFieldException e) { }
                    String uid = "-";
                    if (ser) uid = Long.toString(ObjectStreamClass.lookup(c).getSerialVersionUID());
                    System.out.println(n + "\t" + ser + "\t" + isSc + "\t" + explicit + "\t" + uid);
                } catch (ClassNotFoundException e) {
                    System.out.println(n + "\tMISSING");
                } catch (Throwable t) {
                    System.out.println(n + "\tERR\t" + t.toString().replace('\n', ' '));
                }
            }
        }
    }
}
