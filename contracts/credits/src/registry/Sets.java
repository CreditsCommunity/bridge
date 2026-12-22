//! module: Sets
//! requires: Cert Enc Err Json Recs
    /**
     * Registry's recorded signer sets (spec §5.3, §5.8; legacy SetRec): the last KEEP = 64 in full, then the hashes of the
     * OLD = 256 before them. A member is the triple signer(20) ‖ node wallet(32) ‖ Polygon wallet(20) held once in a pool
     * with a reference count; a set keeps 2 bytes per member (its pool slot), members sorted by signer. At most 64
     * sets x 64 members, but the pool holds only distinct triples: a set differs from the last by the members one
     * call changes (at most 17), so at most 64 + 63 x 17 slots of 72 B. hashStruct(SignerSet) is the vault's
     * (Members.hashStruct), freezeFounders false for nonce 0 only. Rendered as JSON (getSignerSet).
     */
    static final class Sets implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int KEEP = 64;
        static final int OLD = 256;
        static final int PM = 72;

        /** One recorded set: nonce, freeze, hash, time and the pool slots of its members. */
        static final class SetRec implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long nonce;
            boolean freeze;
            byte[] hash;
            long at;
            byte[] slots;

            int size() {
                return slots.length / 2;
            }

            int slot(int i) {
                return (slots[2 * i] & 0xff) << 8 | slots[2 * i + 1] & 0xff;
            }
        }

        final java.util.ArrayList<SetRec> recs = new java.util.ArrayList<>();
        byte[] pool = Recs.EMPTY;
        int[] refs = new int[0];
        /** Hashes of the older sets, 32 B each, nonces olderFirst.. */
        byte[] older = Recs.EMPTY;
        long olderFirst;

        /** The nonce the next recorded set takes. */
        long next() {
            return recs.isEmpty() ? olderFirst + older.length / 32 : recs.get(recs.size() - 1).nonce + 1;
        }

        /** The latest set, or null. */
        SetRec last() {
            return recs.isEmpty() ? null : recs.get(recs.size() - 1);
        }

        /** The nonce of the latest set, or -1. */
        long nonce() {
            return recs.isEmpty() ? -1L : last().nonce;
        }

        private int slot(byte[] m) {
            int free = -1;
            for (int i = 0; i < refs.length; i++) {
                if (refs[i] > 0 && Recs.cmp(pool, i * PM, m, PM) == 0) {
                    return i;
                }
                if (refs[i] == 0 && free < 0) {
                    free = i;
                }
            }
            if (free >= 0) {
                System.arraycopy(m, 0, pool, free * PM, PM);
                return free;
            }
            if (refs.length >= 0xffff) {
                throw Err.err("limit", "set members");
            }
            pool = Recs.insert(pool, PM, refs.length, m);
            refs = java.util.Arrays.copyOf(refs, refs.length + 1);
            return refs.length - 1;
        }

        /** Records m (sorted by signer) as the next set and returns it; the 65th set's predecessor moves to the hashes. */
        SetRec add(Members m, boolean freeze, long now) {
            SetRec s = new SetRec();
            s.nonce = next();
            s.freeze = freeze;
            s.hash = m.hashStruct(s.nonce, freeze);
            s.at = now;
            s.slots = new byte[2 * m.signers.length];
            for (int i = 0; i < m.signers.length; i++) {
                byte[] t = new byte[PM];
                System.arraycopy(Enc.bytes(m.signers[i], 20, "address"), 0, t, 0, 20);
                System.arraycopy(m.nodes[i], 0, t, 20, 32);
                System.arraycopy(Enc.bytes(m.evms[i], 20, "address"), 0, t, 52, 20);
                int p = slot(t);
                refs[p]++;
                s.slots[2 * i] = (byte) (p >>> 8);
                s.slots[2 * i + 1] = (byte) p;
            }
            recs.add(s);
            if (recs.size() > KEEP) {
                SetRec o = recs.remove(0);
                for (int i = 0; i < o.size(); i++) {
                    refs[o.slot(i)]--;
                }
                older = java.util.Arrays.copyOf(older, older.length + 32);
                System.arraycopy(o.hash, 0, older, older.length - 32, 32);
                if (older.length / 32 > OLD) {
                    older = java.util.Arrays.copyOfRange(older, 32, older.length);
                    olderFirst++;
                }
            }
            return s;
        }

        /** The set kept in full with this nonce, or null. */
        SetRec get(long nonce) {
            long i = recs.isEmpty() ? -1 : nonce - recs.get(0).nonce;
            return i < 0 || i >= recs.size() ? null : recs.get((int) i);
        }

        Members members(SetRec s) {
            int n = s.size();
            Members m = new Members(new String[n], new byte[n][], new String[n]);
            for (int i = 0; i < n; i++) {
                int o = s.slot(i) * PM;
                m.signers[i] = Enc.of(Recs.slice(pool, o, 20));
                m.nodes[i] = Recs.slice(pool, o + 20, 32);
                m.evms[i] = Enc.of(Recs.slice(pool, o + 52, 20));
            }
            return m;
        }

        /** True when the node wallet is a member of the latest set. */
        boolean inLast(byte[] node) {
            SetRec c = last();
            for (int i = 0; c != null && i < c.size(); i++) {
                if (Recs.cmp(pool, c.slot(i) * PM + 20, node, 32) == 0) {
                    return true;
                }
            }
            return false;
        }

        /** Forgets every set (AwaitingVault re-records set 0; back in Bootstrap there is none). */
        void reset() {
            recs.clear();
            pool = Recs.EMPTY;
            refs = new int[0];
            older = Recs.EMPTY;
            olderFirst = 0L;
        }

        /**
         * getSignerSet (nonce -1 = the latest): {"nonce","signers","nodeWallets","evmWallets","foundersToAdd",
         * "freezeFounders","hash","recordedAt"} for a set kept in full; {"nonce","hash"} for one of the older hashes; "" else.
         */
        String json(long nonce) {
            SetRec s = nonce == -1L ? last() : get(nonce);
            if (s == null) {
                long i = nonce - olderFirst;
                return i < 0 || i >= older.length / 32 ? ""
                        : Json.obj().put("nonce", nonce).put("hash", Enc.of(Recs.slice(older, (int) i * 32, 32))).end();
            }
            Members m = members(s);
            String[] nodes = new String[m.nodes.length];
            for (int i = 0; i < nodes.length; i++) {
                nodes[i] = Enc.encode(m.nodes[i]);
            }
            return Json.obj().put("nonce", s.nonce).raw("signers", Json.strings(m.signers))
                    .raw("nodeWallets", Json.strings(nodes)).raw("evmWallets", Json.strings(m.evms))
                    .raw("foundersToAdd", "[]").put("freezeFounders", s.freeze).put("hash", Enc.of(s.hash))
                    .put("recordedAt", s.at).end();
        }
    }
