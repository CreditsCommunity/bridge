//! module: Boot
//! requires: Cert Err Json Registry
    /**
     * Registry's bootstrap and activation inputs (spec §5.8 `activate`, §5.14 steps 3-4; plan Task 25). `votes` keeps the
     * `BootstrapConditions` of today and yesterday: per day, per signing applicant, the values `DTFB` it gave to each
     * other applicant (`1` true, `0` false, `u` unknown); the first certificate of a signer for a day stays (a replayed
     * older one cannot flip it). A value counts per subject when at least 3 applicants exist, at least 2 signers carry it
     * and more than half of the other applicants carry it, for both outcomes (SPEC-AMEND Task 7), evaluated against the
     * applicants of now. `days` keeps the relayer ids of the `ConditionsDay` certificates of today and yesterday.
     * Bounded: 2 days of at most MAX_SIGNERS signers, rows of at most 8 applicants; 2 days of at most 64 ids.
     */
    static final class Boot implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX_SIGNERS = 16;
        static final int MAX_ENTRIES = 64;
        /** day -> signer id -> subject id -> DTFB. */
        final java.util.TreeMap<Long, java.util.TreeMap<Long, java.util.TreeMap<Long, String>>> votes = new java.util.TreeMap<>();
        /** ConditionsDay: day -> the relayer ids it lists (sorted). */
        final java.util.TreeMap<Long, long[]> days = new java.util.TreeMap<>();

        /**
         * The payload `relayerId:DTFB,...`: ids strictly ascending canonical decimals, each value 4 characters of 1, 0 and
         * u, at most 64 entries (`mismatch` otherwise). Returns id -> DTFB.
         */
        static java.util.TreeMap<Long, String> parse(String payload) {
            String[] e = payload.split(",", -1);
            if (e.length > MAX_ENTRIES) {
                throw Cert.bad();
            }
            java.util.TreeMap<Long, String> m = new java.util.TreeMap<>();
            long prev = -1L;
            for (String x : e) {
                int c = x.indexOf(':');
                if (c < 0 || x.length() - c != 5 || !x.substring(c + 1).matches("[10u]{4}")) {
                    throw Cert.bad();
                }
                long id = Cert.uint(x.substring(0, c), "uint64");
                if (id <= prev) {
                    throw Cert.bad();
                }
                prev = id;
                m.put(id, x.substring(c + 1));
            }
            return m;
        }

        /** The ids of a ConditionsDay payload `id,id,...`: ascending canonical decimals, 1 to 64 (`mismatch`). */
        static long[] ids(String payload) {
            String[] e = payload.split(",", -1);
            if (e.length > MAX_ENTRIES) {
                throw Cert.bad();
            }
            long[] out = new long[e.length];
            for (int i = 0; i < e.length; i++) {
                out[i] = Cert.uint(e[i], "uint64");
                if (i > 0 && out[i] <= out[i - 1]) {
                    throw Cert.bad();
                }
            }
            return out;
        }

        /** Forgets what is older than yesterday. */
        void prune(long today) {
            votes.headMap(today - 1).clear();
            days.headMap(today - 1).clear();
        }

        void clear() {
            votes.clear();
            days.clear();
        }

        /**
         * Records the row of an applicant for a day (only the entries about other applicants): 2 when it is new, 1 when
         * the signer already gave this very row, 0 when it already gave another one (the first stays).
         */
        int vote(long day, long signer, java.util.TreeMap<Long, String> row) {
            java.util.TreeMap<Long, java.util.TreeMap<Long, String>> d = votes.get(day);
            if (d == null) {
                d = new java.util.TreeMap<>();
                votes.put(day, d);
            }
            java.util.TreeMap<Long, String> old = d.get(signer);
            if (old != null) {
                return old.equals(row) ? 1 : 0;
            }
            if (d.size() >= MAX_SIGNERS) {
                throw Err.err("limit", "signers of a day");
            }
            d.put(signer, row);
            return 2;
        }

        /** True when any applicant gave a row for the day. */
        boolean has(long day) {
            java.util.TreeMap<Long, java.util.TreeMap<Long, String>> d = votes.get(day);
            return d != null && !d.isEmpty();
        }

        /** The applicants (Applied records) by id. */
        private static java.util.List<Relayer> applicants(Registry g) {
            java.util.List<Relayer> a = new java.util.ArrayList<>();
            for (Relayer r : g.relayers.values()) {
                if (r.status == Registry.APPLIED) {
                    a.add(r);
                }
            }
            return a;
        }

        /**
         * The accepted value of condition k (0 D, 1 T, 2 F, 3 B) of a subject on a day: `1` or `0` when at least 3
         * applicants exist, at least 2 of the others carry it and more than half of the others do, else `u`.
         */
        char value(Registry g, long day, long subject, int k) {
            java.util.List<Relayer> a = applicants(g);
            java.util.TreeMap<Long, java.util.TreeMap<Long, String>> d = votes.get(day);
            if (a.size() < 3 || d == null) {
                return 'u';
            }
            int others = 0;
            int yes = 0;
            int no = 0;
            for (Relayer o : a) {
                if (o.id == subject) {
                    continue;
                }
                others++;
                java.util.TreeMap<Long, String> row = d.get(o.id);
                String v = row == null ? null : row.get(subject);
                yes += v != null && v.charAt(k) == '1' ? 1 : 0;
                no += v != null && v.charAt(k) == '0' ? 1 : 0;
            }
            return yes >= 2 && 2 * yes > others ? '1' : no >= 2 && 2 * no > others ? '0' : 'u';
        }

        /** The four values `DTFB` of a subject on a day. */
        String values(Registry g, long day, long subject) {
            StringBuilder b = new StringBuilder();
            for (int k = 0; k < 4; k++) {
                b.append(value(g, day, subject, k));
            }
            return b.toString();
        }

        /** The applicants whose four conditions are accepted true on today or on yesterday, by id. */
        java.util.List<Relayer> qualified(Registry g, long today) {
            java.util.List<Relayer> out = new java.util.ArrayList<>();
            for (Relayer r : applicants(g)) {
                if (values(g, today, r.id).equals("1111") || values(g, today - 1, r.id).equals("1111")) {
                    out.add(r);
                }
            }
            return out;
        }

        /** getBootstrap(day): [{"id","D","T","F","B"}] of every applicant, "1" true, "0" false, "u" unknown. */
        String json(Registry g, long day) {
            StringBuilder b = new StringBuilder("[");
            for (Relayer r : applicants(g)) {
                String v = values(g, day, r.id);
                b.append(b.length() == 1 ? "" : ",").append(Json.obj().put("id", r.id).put("D", v.substring(0, 1))
                        .put("T", v.substring(1, 2)).put("F", v.substring(2, 3)).put("B", v.substring(3)).end());
            }
            return b.append(']').toString();
        }

        /** A ConditionsDay of today or yesterday lists the relayer. */
        boolean listed(long id, long today) {
            for (long day = today - 1; day <= today; day++) {
                long[] l = days.get(day);
                for (int i = 0; l != null && i < l.length; i++) {
                    if (l[i] == id) {
                        return true;
                    }
                }
            }
            return false;
        }
    }
