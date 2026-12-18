//! module: Versions
//! requires: Err Json
    /**
     * The admitted relayer versions (spec §5.8, Decision 15): at most MAX = 16, each 1-80 characters, with the time it
     * retires (Long.MAX_VALUE = none; a retired version stays valid until then, 14 days after a `retireVersion`).
     * In `Bootstrap` any version of 1-80 characters is accepted (the contract decides); from `activateBootstrap` on
     * only an admitted version that has not retired (Task 25 sets the first ones, Task 26 admits and retires). Rendered by getVersions: [{"version","retiresAt"}] (-1 = none).
     */
    static final class Versions implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX = 16;
        static final int MAX_LEN = 80;
        final java.util.TreeMap<String, Long> m = new java.util.TreeMap<>();

        /** 1-80 printable characters (`version` otherwise). */
        static String check(String v) {
            boolean ok = v != null && !v.isEmpty() && v.length() <= MAX_LEN;
            for (int i = 0; ok && i < v.length(); i++) {
                ok = v.charAt(i) > 0x20 && v.charAt(i) < 0x7f;
            }
            if (!ok) {
                throw Err.err("version", "1-80 printable characters");
            }
            return v;
        }

        boolean admitted(String v, long now) {
            Long r = m.get(v);
            return r != null && now < r;
        }

        /** The admitted versions become exactly these (activateBootstrap: the founders' declared ones), none retiring. */
        void reset(java.util.Collection<String> vs) {
            if (vs.size() > MAX) {
                throw Err.err("limit", "at most 16 versions");
            }
            m.clear();
            for (String v : vs) {
                m.put(v, Long.MAX_VALUE);
            }
        }

        String json() {
            StringBuilder b = new StringBuilder("[");
            for (java.util.Map.Entry<String, Long> e : m.entrySet()) {
                b.append(b.length() == 1 ? "" : ",").append(Json.obj().put("version", e.getKey())
                        .put("retiresAt", e.getValue() == Long.MAX_VALUE ? -1L : e.getValue()).end());
            }
            return b.append(']').toString();
        }
    }
