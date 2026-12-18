//! module: Witness
//! requires: Budget Cert Chan Enc Err Flags Mints
    /**
     * Mint's witness (spec §5.5b; plan Task 21): reportMintSigs on a minted id whose record is kept, the orphan marks
     * and the orphan flag (reason 8, Flags source 9), the mint participation per epoch and the conflict state.
     *
     * Report: on the minted data each new signer joins the record's mask and, within 10 minutes of the mint, counts for
     * participation (once per signer and id, since only new signers count); on other data each signer gets an orphan
     * mark once per id; when T members together reported any hash other than the minted one (the union of their masks: a
     * reading of spec 5.5b "the second hash at T members", SPEC-AMEND T38) Mint enters `mismatch` (one conflict at a
     * time); up to 2 other hashes are kept (full hash, own mask, a member counts for its last one) only to name the one
     * with most signers. After a SignerSet the conflict masks restart and the id's participation and orphan accounting
     * stops (the masks cannot be translated: Mint keeps only the current copy).
     *
     * Orphan rule: more than 3 marks in 7 days for a node wallet sets its flag, 3 or fewer clear it. The flag is level
     * triggered: the lazy step compares each entry's wanted state with its flag and changes it when the flag table has
     * room, so a change that waits for room is never lost and never refuses a call. Bounds: 128 orphan entries (a new
     * wallet on a full table evicts an entry with no flag and no live mark, the one with the oldest mark; with none, its
     * mark is not recorded and a later report of the id retries), 4 marks per entry, 2 open epochs (an epoch closes at the first call 10 minutes after its end, so only the current and the previous one can be open; a mint in a third is not counted), 64 wallets and counts of at
     * most 9,999,999 per epoch (so a payload stays below 4,096 B), 4 closed epochs kept.
     *
     * Participation: per epoch (7 days from t0) the mints made and each member's mint signatures within 10 minutes
     * of a mint. An epoch closes at its end + 10 minutes (lazy step): its payload `nodeWallet:done:expected,...` (the
     * members of the copy first, then other counted wallets, at most 64) and its Participation record (source 9) on the
     * participation.mint source end. An epoch without a mint has no record.
     */
    static final class Witness implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int REASON = 8;
        static final int SOURCE = 9;
        static final int MAX_ORPHANS = 128;
        static final int MAX_MARKS = 4;
        static final int MAX_OPEN = 2;
        static final int KEPT = 4;
        static final int MAX_WALLETS = 64;
        static final long COUNT_CAP = 9_999_999L;
        static final long WEEK_MS = 7L * 86_400_000L;
        static final long EPOCH_MS = WEEK_MS;
        static final long PART_MS = 600_000L;

        /** The last marks (times, oldest first) of one node wallet and whether its flag was raised. */
        static final class Orphan implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long[] marks = new long[0];
            boolean on;

            int live(long now) {
                int n = 0;
                for (long t : marks) {
                    n += now - t < WEEK_MS ? 1 : 0;
                }
                return n;
            }
        }

        /** One open epoch: the mints made and the signatures counted per node wallet (base58). */
        static final class Part implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long expected;
            final java.util.TreeMap<String, Long> done = new java.util.TreeMap<>();
        }

        /** Node wallet (base58) -> its orphan marks. */
        final java.util.TreeMap<String, Orphan> orphans = new java.util.TreeMap<>();
        final java.util.TreeMap<Long, Part> open = new java.util.TreeMap<>();
        /** Closed epoch -> its getParticipation text. */
        final java.util.TreeMap<Long, String> closed = new java.util.TreeMap<>();

        /** One orphan mark at now; false (nothing recorded, the caller's bit stays unset so the next report retries) when the table
         * is full and no entry is both unflagged and without a live mark: only such an entry is evicted, never a flag
         * waiting for room nor live evidence. */
        boolean mark(String node, long now) {
            Orphan o = orphans.get(node);
            if (o == null) {
                if (orphans.size() >= MAX_ORPHANS) {
                    String victim = null;
                    long oldest = Long.MAX_VALUE;
                    for (java.util.Map.Entry<String, Orphan> e : orphans.entrySet()) {
                        Orphan x = e.getValue();
                        long last = x.marks.length == 0 ? -1 : x.marks[x.marks.length - 1];
                        if (!x.on && x.live(now) == 0 && last < oldest) {
                            victim = e.getKey();
                            oldest = last;
                        }
                    }
                    if (victim == null) {
                        return false;
                    }
                    orphans.remove(victim);
                }
                o = new Orphan();
                orphans.put(node, o);
            }
            int keep = Math.min(o.marks.length, MAX_MARKS - 1);
            long[] x = new long[keep + 1];
            System.arraycopy(o.marks, o.marks.length - keep, x, 0, keep);
            x[keep] = now;
            o.marks = x;
            return true;
        }

        /** A mint in epoch e. */
        void mint(long e) {
            Part p = open.get(e);
            if (p == null && open.size() < MAX_OPEN) {
                p = new Part();
                open.put(e, p);
            }
            if (p != null) {
                p.expected = Math.min(p.expected + 1, COUNT_CAP);
            }
        }

        /** One counted signature of node in epoch e (its epoch must be open). */
        void count(long e, byte[] node) {
            Part p = open.get(e);
            String k = Enc.encode(node);
            if (p != null && (p.done.containsKey(k) || p.done.size() < MAX_WALLETS)) {
                Long d = p.done.get(k);
                p.done.put(k, Math.min((d == null ? 0 : d) + 1, COUNT_CAP));
            }
        }

        /**
         * Applies a report of data hash by the members in mask on minted id (its record is kept: `state` for an id not
         * minted, `done` for one whose record is gone). Returns {joined, marks, opened}.
         */
        long[] report(Mints mints, long id, byte[] hash, long mask, Members m, int t, long now, long epoch, long nonce) {
            Mints.Rec r = mints.recs.get(id);
            if (r == null) {
                throw Err.err(mints.done.has(id) ? "done" : "state", "record");
            }
            if (r.nonce != nonce) {
                // The masks are bits over one signer copy and Mint keeps only the current one, so they cannot be
                // translated: the conflict masks restart (T is never reached by mixing two sets) and the participation
                // and orphan accounting of this id stops (no double count of a member under both sets).
                r.nonce = nonce;
                r.mask = 0;
                r.clearOthers();
                r.frozen = true;
            }
            long joined = 0;
            long marks = 0;
            long opened = 0;
            if (java.util.Arrays.equals(hash, r.hash)) {
                long add = mask & ~r.mask;
                r.mask |= add;
                joined = Long.bitCount(add);
                for (int i = 0; i < m.nodes.length && !r.frozen; i++) {
                    if ((add >>> i & 1) != 0 && now - r.time <= PART_MS) {
                        count(epoch, m.nodes[i]);
                    }
                }
            } else {
                if (!r.resolved) {
                    other(r, hash, mask);
                }
                for (int i = 0; i < m.nodes.length && !r.frozen; i++) {
                    if ((mask >>> i & 1) != 0 && (r.orphans >>> i & 1) == 0 && mark(Enc.encode(m.nodes[i]), now)) {
                        r.orphans |= 1L << i;
                        marks++;
                    }
                }
                if (!r.resolved && mints.mismatch < 0 && Long.bitCount(r.otherAll) >= t) {
                    int b = r.best();
                    mints.mismatch = id;
                    mints.mmA = r.hash;
                    mints.mmB = b < 0 ? hash : r.slot(b);
                    mints.mmSince = now;
                    opened = 1;
                }
            }
            return new long[] {joined, marks, opened};
        }

        /**
         * One report of other data: the members join the union (T of them disagreeing proves a conflict whatever the
         * hashes) and the slot of their hash; a member's earlier other hash loses its bit (each member counts once).
         * A new hash takes a free slot, else nothing but the union is kept.
         */
        private static void other(Mints.Rec r, byte[] hash, long mask) {
            r.otherAll |= mask;
            int n = r.om.length;
            int slot = -1;
            for (int i = 0; i < n; i++) {
                if (java.util.Arrays.equals(hash, r.slot(i))) {
                    slot = i;
                } else {
                    r.om[i] &= ~mask;
                }
            }
            if (slot < 0) {
                for (int i = 0; i < n && slot < 0; i++) {
                    slot = r.om[i] == 0 ? i : -1;
                }
                if (slot < 0 && n < Mints.OTHERS) {
                    r.oh = java.util.Arrays.copyOf(r.oh, 32 * (n + 1));
                    r.om = java.util.Arrays.copyOf(r.om, n + 1);
                    slot = n;
                }
                if (slot >= 0) {
                    System.arraycopy(hash, 0, r.oh, 32 * slot, 32);
                }
            }
            if (slot >= 0) {
                r.om[slot] |= mask;
            }
        }

        /**
         * The lazy step of the orphan flags (each change charged to b before it): a flag whose wanted state (more than 3
         * live marks) differs from its raised state is changed when the flag table has room; an entry with no live mark
         * and no flag is dropped. Each change goes to the `flags.mint` source end.
         */
        void flagWork(Flags f, Chan c, byte[] bridge, long now, Budget b) {
            for (java.util.Iterator<java.util.Map.Entry<String, Orphan>> it = orphans.entrySet().iterator(); it.hasNext(); ) {
                java.util.Map.Entry<String, Orphan> e = it.next();
                Orphan o = e.getValue();
                int live = o.live(now);
                boolean want = live > 3;
                if (want != o.on) {
                    byte[] n = Enc.key(e.getKey());
                    if (f.room(n, REASON, now)) {
                        if (!b.take()) {
                            return;
                        }
                        if (f.set(n, REASON, want, now)) {
                            f.emit(c, n, REASON, bridge);
                        }
                        o.on = want;
                    }
                } else if (live == 0 && !o.on) {
                    if (!b.take()) {
                        return;
                    }
                    it.remove();
                }
            }
        }

        /** Epoch of time now from t0 (0 before it). */
        static long epoch(long now, long t0) {
            return now < t0 ? 0 : (now - t0) / EPOCH_MS;
        }

        /**
         * The lazy step of the epochs: each open epoch ended 10 minutes ago is closed (charged to b): its payload for the
         * members of m, kept as `epoch|source|payloadHash|payload`, its Participation record on the source end c.
         */
        void close(long now, long t0, Members m, Chan c, byte[] bridge, Budget b) {
            while (!open.isEmpty() && t0 + (open.firstKey() + 1) * EPOCH_MS + PART_MS <= now) {
                if (!b.take()) {
                    return;
                }
                long e = open.firstKey();
                Part p = open.remove(e);
                StringBuilder s = new StringBuilder();
                java.util.TreeSet<String> seen = new java.util.TreeSet<>();
                for (byte[] n : m.nodes) {
                    wallet(s, seen, p, Enc.encode(n));
                }
                for (String k : p.done.keySet()) {
                    wallet(s, seen, p, k);
                }
                String payload = s.toString();
                String f = e + "|" + SOURCE + "|" + Enc.of(Enc.text(payload));
                c.add(e + ":" + SOURCE, Cert.hashStruct(Cert.parse("Participation", f, payload, bridge)));
                closed.put(e, f + "|" + payload);
                if (closed.size() > KEPT) {
                    closed.remove(closed.firstKey());
                }
            }
        }

        private static void wallet(StringBuilder s, java.util.TreeSet<String> seen, Part p, String k) {
            if (seen.size() < MAX_WALLETS && seen.add(k)) {
                Long d = p.done.get(k);
                s.append(s.length() == 0 ? "" : ",").append(k).append(':').append(d == null ? 0 : d).append(':')
                        .append(p.expected);
            }
        }
    }
