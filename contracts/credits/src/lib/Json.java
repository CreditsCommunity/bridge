//! module: Json
    /** Compact JSON with keys in the order they are put (Decision 21). Not stored in state. */
    static final class Json {
        private final StringBuilder sb = new StringBuilder("{");

        static Json obj() {
            return new Json();
        }

        private Json key(String k) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            quote(sb, k);
            sb.append(':');
            return this;
        }

        Json put(String k, String v) {
            key(k);
            if (v == null) {
                sb.append("null");
            } else {
                quote(sb, v);
            }
            return this;
        }

        Json put(String k, long v) {
            key(k);
            sb.append(v);
            return this;
        }

        Json put(String k, boolean v) {
            key(k);
            sb.append(v);
            return this;
        }

        /** A JSON array of strings. */
        static String strings(String[] a) {
            StringBuilder out = new StringBuilder("[");
            for (int i = 0; i < a.length; i++) {
                if (i > 0) {
                    out.append(',');
                }
                quote(out, a[i]);
            }
            return out.append(']').toString();
        }

        /** An amount as a string of its plain decimal form. */
        Json put(String k, BigDecimal v) {
            return put(k, v == null ? null : v.toPlainString());
        }

        /** An already encoded JSON value. */
        Json raw(String k, String json) {
            key(k);
            sb.append(json);
            return this;
        }

        String end() {
            return sb.toString() + "}";
        }

        static void quote(StringBuilder out, String s) {
            out.append('"');
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if (c == '"' || c == '\\') {
                    out.append('\\').append(c);
                } else if (c < 0x20) {
                    String h = Integer.toHexString(c);
                    out.append("\\u");
                    for (int p = h.length(); p < 4; p++) {
                        out.append('0');
                    }
                    out.append(h);
                } else {
                    out.append(c);
                }
            }
            out.append('"');
        }
    }
