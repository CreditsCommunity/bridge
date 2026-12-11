import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * Minimal JSON reader for the shared test vectors (testvectors/*.json): objects become
 * LinkedHashMap, arrays ArrayList, strings String, numbers their text, true/false Boolean, null
 * null. Test code only; never part of the contract.
 */
final class TestJson {
    private final String s;
    private int i;

    private TestJson(String s) {
        this.s = s;
    }

    /** The vectors file, relative to the repository root (unit.sh runs from contracts/credits/tests). */
    static Map<String, Object> vectors(String name) {
        try {
            byte[] b = Files.readAllBytes(Paths.get("..", "..", "..", "testvectors", name));
            return obj(parse(new String(b, StandardCharsets.UTF_8)));
        } catch (IOException e) {
            throw new AssertionError("cannot read testvectors/" + name + ": " + e);
        }
    }

    /** The vector called name in a vectors file. */
    static Map<String, Object> vector(Map<String, Object> file, String name) {
        for (Object v : list(file.get("vectors"))) {
            if (name.equals(obj(v).get("name"))) {
                return obj(v);
            }
        }
        throw new AssertionError("no vector " + name);
    }

    @SuppressWarnings("unchecked")
    static Map<String, Object> obj(Object o) {
        return (Map<String, Object>) o;
    }

    @SuppressWarnings("unchecked")
    static List<Object> list(Object o) {
        return (List<Object>) o;
    }

    static String[] strings(Object o) {
        List<Object> l = list(o);
        String[] out = new String[l.size()];
        for (int k = 0; k < out.length; k++) {
            out[k] = (String) l.get(k);
        }
        return out;
    }

    static Object parse(String text) {
        TestJson p = new TestJson(text);
        Object v = p.value();
        p.ws();
        if (p.i != p.s.length()) {
            throw new AssertionError("trailing JSON at " + p.i);
        }
        return v;
    }

    private void ws() {
        while (i < s.length() && Character.isWhitespace(s.charAt(i))) {
            i++;
        }
    }

    private void expect(char c) {
        ws();
        if (i >= s.length() || s.charAt(i) != c) {
            throw new AssertionError("expected '" + c + "' at " + i);
        }
        i++;
    }

    private Object value() {
        ws();
        char c = s.charAt(i);
        if (c == '{') {
            Map<String, Object> m = new LinkedHashMap<>();
            i++;
            ws();
            if (s.charAt(i) == '}') {
                i++;
                return m;
            }
            while (true) {
                ws();
                String k = string();
                expect(':');
                m.put(k, value());
                ws();
                if (s.charAt(i) == ',') {
                    i++;
                    continue;
                }
                expect('}');
                return m;
            }
        }
        if (c == '[') {
            List<Object> l = new ArrayList<>();
            i++;
            ws();
            if (s.charAt(i) == ']') {
                i++;
                return l;
            }
            while (true) {
                l.add(value());
                ws();
                if (s.charAt(i) == ',') {
                    i++;
                    continue;
                }
                expect(']');
                return l;
            }
        }
        if (c == '"') {
            return string();
        }
        if (s.startsWith("true", i)) {
            i += 4;
            return Boolean.TRUE;
        }
        if (s.startsWith("false", i)) {
            i += 5;
            return Boolean.FALSE;
        }
        if (s.startsWith("null", i)) {
            i += 4;
            return null;
        }
        int start = i;
        while (i < s.length() && "+-0123456789.eE".indexOf(s.charAt(i)) >= 0) {
            i++;
        }
        if (start == i) {
            throw new AssertionError("bad JSON at " + i);
        }
        return s.substring(start, i);
    }

    private String string() {
        if (s.charAt(i) != '"') {
            throw new AssertionError("expected a string at " + i);
        }
        i++;
        StringBuilder sb = new StringBuilder();
        while (true) {
            char c = s.charAt(i++);
            if (c == '"') {
                return sb.toString();
            }
            if (c == '\\') {
                char e = s.charAt(i++);
                switch (e) {
                    case 'n': sb.append('\n'); break;
                    case 't': sb.append('\t'); break;
                    case 'r': sb.append('\r'); break;
                    case 'b': sb.append('\b'); break;
                    case 'f': sb.append('\f'); break;
                    case 'u': sb.append((char) Integer.parseInt(s.substring(i, i + 4), 16)); i += 4; break;
                    default: sb.append(e);
                }
            } else {
                sb.append(c);
            }
        }
    }
}
