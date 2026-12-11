import java.io.IOException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.nio.charset.StandardCharsets;
import java.nio.file.DirectoryStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeSet;

/** The test aggregate gen/CsUsdcLib.java against src/ and manifest.json (plan Decision 1, N8). */
final class AssembleTest {

    /** unit.sh runs from contracts/credits/tests. */
    static final Path ROOT = Paths.get("..");

    static String read(Path p) {
        try {
            return new String(Files.readAllBytes(p), StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new AssertionError("cannot read " + p + ": " + e);
        }
    }

    /** The module names declared by the //! module: headers of src/<dir>/*.java. */
    static TreeSet<String> modulesIn(String dir) {
        TreeSet<String> out = new TreeSet<>();
        Path d = ROOT.resolve("src").resolve(dir);
        if (!Files.isDirectory(d)) {
            return out;
        }
        try (DirectoryStream<Path> files = Files.newDirectoryStream(d, "*.java")) {
            for (Path f : files) {
                String first = read(f).split("\n", 2)[0];
                if (first.startsWith("//! module: ")) {
                    out.add(first.substring("//! module: ".length()).trim());
                }
            }
        } catch (IOException e) {
            throw new AssertionError("cannot list " + d + ": " + e);
        }
        return out;
    }

    static void testLibAggregateHasEveryModule() throws Exception {
        TreeSet<String> expected = modulesIn("lib");
        expected.addAll(modulesIn("shared"));
        Check.isTrue(expected.contains("Err") && expected.contains("Keccak"), "src/lib modules found: " + expected);

        Map<String, Object> manifest = TestJson.obj(TestJson.parse(read(ROOT.resolve("manifest.json"))));
        Map<String, Object> lib = TestJson.obj(TestJson.obj(manifest.get("contracts")).get("CsUsdcLib"));
        Check.eq(expected, new TreeSet<>(java.util.Arrays.asList(TestJson.strings(lib.get("modules")))));

        Class<?> outer = Class.forName("CsUsdcLib");
        Check.isTrue(Modifier.isFinal(outer.getModifiers()), "CsUsdcLib is final");
        List<String> missing = new ArrayList<>();
        for (String name : expected) {
            Class<?> c;
            try {
                c = Class.forName("CsUsdcLib$" + name);
            } catch (ClassNotFoundException e) {
                missing.add(name);
                continue;
            }
            Check.eq(outer, c.getDeclaringClass());
            Check.isTrue(Modifier.isStatic(c.getModifiers()) && Modifier.isFinal(c.getModifiers()),
                    name + " is static final");
        }
        Check.eq(new ArrayList<String>(), missing);

        // every constant of Decision 3, with its default
        Check.eq(137L, outer.getDeclaredField("EVM_CHAIN_ID").get(null));
        for (String k : new String[]{"REGISTRY_KEY", "SET0_HASH", "USDC_TOKEN"}) {
            Check.eq("", outer.getDeclaredField(k).get(null));
        }

        // Err.err is the one error constructor (N2)
        Method err = Class.forName("CsUsdcLib$Err").getDeclaredMethod("err", String.class, String.class);
        Check.isTrue(Modifier.isStatic(err.getModifiers()), "Err.err is static");
        err.setAccessible(true);
        IllegalStateException e = (IllegalStateException) err.invoke(null, "amount", "too large");
        Check.eq("amount: too large", e.getMessage());
    }
}
