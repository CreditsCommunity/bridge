import java.util.ArrayList;
import java.util.List;

/** testvectors/fees.txt, the bridge fee vectors the Java contracts and the Go simulator share (cwd: tests). */
final class FeeVectors {

    private FeeVectors() {
    }

    /** The numbers of every row of the kind, at least one. */
    static List<long[]> rows(String kind) throws Exception {
        List<long[]> out = new ArrayList<>();
        for (String line : java.nio.file.Files.readAllLines(java.nio.file.Paths.get("../../../testvectors/fees.txt"))) {
            String[] f = line.split(" ");
            if (!f[0].equals(kind)) {
                continue;
            }
            long[] v = new long[f.length - 1];
            for (int i = 1; i < f.length; i++) {
                v[i - 1] = Long.parseLong(f[i]);
            }
            out.add(v);
        }
        Check.isTrue(!out.isEmpty(), "no " + kind + " vectors");
        return out;
    }
}
