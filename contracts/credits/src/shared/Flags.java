//! module: Flags
//! requires: Cert Chan Enc Err
    /**
     * The relayer flags a source contract raises (spec §5.4 RelayerFlag; plan Decision 14, S1): per
     * (nodeWallet, reason) the seq, on and at of its last change. Every seq is drawn from ONE monotonic
     * counter of the source, only when `on` changes, so an entry evicted and re-created continues above
     * every value used before and Registry (which applies a seq above the last for that pair) never
     * refuses it. At most MAX = 2 x 64 entries: a new entry on a full table evicts the entry off for more
     * than 30 days with the oldest change (ties by key order); when none is, `limit` (an entry on is never
     * evicted, so its off change can always be recorded and relayed). Each change is one record of the
     * flags.<source> channel: key(), fields(), recordHash(), emit(). Rendered by hand (no Json: Custody).
     */
    static final class Flags implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX = 128;
        static final long OFF_KEEP_MS = 30L * 86_400_000L;
        final int source;
        long seq;
        /** "<nodeWallet hex>:<reason>" -> {seq, on (1/0), at}. */
        final java.util.TreeMap<String, long[]> entries = new java.util.TreeMap<>();

        Flags(int source) {
            this.source = source;
        }

        private static String id(byte[] node32, int reason) {
            return Enc.of(node32) + ":" + reason;
        }

        private long[] entry(byte[] node32, int reason) {
            long[] e = entries.get(id(node32, reason));
            return e == null ? new long[3] : e;
        }

        /**
         * Sets the flag; true when `on` changed (a new seq, at = now, one record for the channel), false
         * when it already was (nothing changes). A new entry on a full table evicts or throws `limit`.
         */
        boolean set(byte[] node32, int reason, boolean on, long now) {
            String k = id(node32, reason);
            long[] e = entries.get(k);
            if ((e != null && e[1] == 1) == on) {
                return false;
            }
            if (e == null) {
                if (entries.size() >= MAX) {
                    String victim = null;
                    long oldest = Long.MAX_VALUE;
                    for (java.util.Map.Entry<String, long[]> x : entries.entrySet()) {
                        long[] v = x.getValue();
                        if (v[1] == 0 && now - v[2] > OFF_KEEP_MS && v[2] < oldest) {
                            victim = x.getKey();
                            oldest = v[2];
                        }
                    }
                    if (victim == null) {
                        throw Err.err("limit", "flags full");
                    }
                    entries.remove(victim);
                }
                e = new long[3];
                entries.put(k, e);
            }
            e[0] = ++seq;
            e[1] = on ? 1 : 0;
            e[2] = now;
            return true;
        }

        /** getFlag (Custody): seq|on|at, 0|0|0 for a flag never set. */
        String text(byte[] node32, int reason) {
            long[] e = entry(node32, reason);
            return e[0] + "|" + e[1] + "|" + e[2];
        }

        /** getFlag: {"seq","on","at"}. */
        String json(byte[] node32, int reason) {
            long[] e = entry(node32, reason);
            return "{\"seq\":" + e[0] + ",\"on\":" + e[1] + ",\"at\":" + e[2] + "}";
        }

        /** The certificate key of the flag's last change (Decision 7): source:nodeWallet:reason:seq. */
        String key(byte[] node32, int reason) {
            return source + ":" + Enc.encode(node32) + ":" + reason + ":" + entry(node32, reason)[0];
        }

        /** The relay fields of its RelayerFlag (after bridge): source|seq|nodeWallet|reason|on|at. */
        String fields(byte[] node32, int reason) {
            long[] e = entry(node32, reason);
            return source + "|" + e[0] + "|" + Enc.of(node32) + "|" + reason + "|" + e[1] + "|" + e[2];
        }

        /** hashStruct(RelayerFlag) of the last change, bridge = Registry's key: the channel's recordHash. */
        byte[] recordHash(byte[] node32, int reason, byte[] bridge) {
            return Cert.hashStruct(Cert.parse("RelayerFlag", fields(node32, reason), "", bridge));
        }

        /** Adds the last change to the source end of flags.<source> (call after a set that answered true). */
        void emit(Chan c, byte[] node32, int reason, byte[] bridge) {
            c.add(key(node32, reason), recordHash(node32, reason, bridge));
        }
    }
