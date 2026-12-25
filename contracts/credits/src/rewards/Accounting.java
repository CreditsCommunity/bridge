//! module: Accounting
//! requires: Budget Cert Chan Enc Err Flags Json Mirror Recs
    /**
     * Rewards' accounting (spec §5.9.2, §5.7.4, §7.11; legacy `Rewards`; plan Task 31). Epochs are 7 days from the
     * genesis t0. Only the LAST ENDED epoch (cur - 1) is ever accepted (Participation, Payees) or closed: the data of one
     * epoch is all the state there is (a closing in progress keeps its epoch until done, and refuses the others meanwhile),
     * and an epoch that has moved on is `time` for good, so a payout is never paid twice, not after a re-created record,
     * not after a prune: `closed` keeps the last KEPT epochs and the window does the rest.
     *
     * Inputs. Participation (majority of the copy, source 5 Attest, 6 Tally's digests or 9 Mint, once per (epoch, source)): payload
     * `nodeWallet:done:expected,...` (at most 64 wallets, canonical decimals up to 10^12), the entries of the copy's members
     * are summed per wallet over the sources that arrived. Payees (T of the copy, one per (epoch, member)): `wallet:amount,...`,
     * at most 16, whole CS 1 to 10^12, by amount descending then key. Tally's digest participation arrives as the third source (6), a Participation of its own.
     *
     * closeAccounting(epoch) decides once the three sources arrived, or 2 days after the epoch end with what arrived (at least
     * one). It is a state machine under the call's lazy budget (`more` until done): A) per member of the copy of the start,
     * eligible = a member since before the epoch, Active, done >= 80 % of expected (nothing expected counts); B) per eligible
     * member, share = floor(10^9 / eligible) parts per 10^9 (the remainder belongs to nobody and joins Exchange's next pot, it
     * is never redistributed): the owner's share (the ownerShare in force when the epoch ended) and the rounding of the payees' split go to the
     * csReturn of the member's RelayerStatus, the rest pro rata to its payees (floor of the exact product), a payee part below
     * 10^6 to nobody (it stays in the pot), and all of the rest stays there for a member with no Payees list; summed per
     * wallet into a sorted plan; C) one Payout part of at most 64 wallets per update
     * (the `payouts` source end); D) the low-participation wish (done below 50 % over this and the previous closed epoch) and
     * the epoch is closed.
     *
     * The participation flag (RelayerFlag source 10, reason 1) is level-triggered like Tally's divergence flag: it waits for
     * room, is charged to the budget and never refuses a call.
     */
    static final class Accounting implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int SOURCE = 10, REASON = 1, ACTIVE = 1, SRC_ATTEST = 5, SRC_TALLY = 6, SRC_MINT = 9, PART_WALLETS = 64, MAX_PAYEES = 16, REC = 40, KEPT = 4;
        static final long EPOCH_MS = 7L * 86_400_000L, WAIT_MS = 2L * 86_400_000L, PPB = 1_000_000_000L, MIN_PPB = 1_000_000L,
                MAX_N = 1_000_000_000_000L;

        /** One epoch's inputs: arrived sources (bit 0 Attest, 1 Mint, 2 Tally), wallet -> {done, expected}, member -> payees. */
        static final class Ep implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            int sources;
            final java.util.TreeMap<String, long[]> part = new java.util.TreeMap<>();
            final java.util.TreeMap<String, byte[]> payees = new java.util.TreeMap<>();
        }

        final java.util.TreeMap<Long, Ep> eps = new java.util.TreeMap<>();
        /** The epochs closed (the last KEPT). */
        final java.util.TreeSet<Long> closed = new java.util.TreeSet<>();
        /** Member node wallet -> the time it joined the copy (0 for a member of set 0). */
        final java.util.TreeMap<String, Long> joined = new java.util.TreeMap<>();
        // the close in progress
        long closing = -1L;
        int phase, idx, eligibleCount;
        long elig, owner;
        // ownerShare before the first change of epoch shareEpoch (-1: never changed)
        long shareBefore, shareEpoch = -1L;
        byte[][] nodes;
        final long[] curD = new long[Mirror.MAX], curE = new long[Mirror.MAX];
        // the last closed epoch's per-slot totals and the participation wish
        long prevEpoch = -1L;
        final long[] prevD = new long[Mirror.MAX], prevE = new long[Mirror.MAX];
        long wantLow;
        // the plan of the epoch closed (or closing): sorted records wallet(32) + ppb(8), the parts recorded so far
        byte[] plan = Recs.EMPTY;
        long planEpoch = -1L;
        int emitted;

        static long epoch(long now, long t0) {
            return Long.compareUnsigned(now, t0) <= 0 ? 0L : (now - t0) / EPOCH_MS;
        }

        /** The copy's members (genesis: since always; a later set: new members since now, removed ones forgotten). */
        void members(Members m, long now, boolean genesis) {
            java.util.TreeSet<String> keep = new java.util.TreeSet<>();
            for (byte[] n : m.nodes) {
                String k = Enc.encode(n);
                keep.add(k);
                joined.putIfAbsent(k, genesis ? 0L : now);
            }
            joined.keySet().retainAll(keep);
        }

        Ep ep(long e) {
            Ep x = eps.get(e);
            if (x == null) {
                x = new Ep();
                eps.put(e, x);
            }
            return x;
        }

        /** Drops what is out of the window: the epochs before cur - 1 (not the one closing), the closed list beyond KEPT. */
        void prune(long cur) {
            while (!eps.isEmpty() && eps.firstKey() < cur - 1 && eps.firstKey() != closing) {
                eps.pollFirstEntry();
            }
            while (!closed.isEmpty() && closed.first() < cur - KEPT) {
                closed.pollFirst();
            }
        }

        /** The epoch of a Participation or Payees: the last ended one, not closed, no other close in progress. */
        private void window(long e, long cur) {
            if (e != cur - 1) {
                throw Err.err("time", "only the last ended epoch");
            }
            if (closed.contains(e)) {
                throw Err.err("done", "epoch closed");
            }
            if (closing >= 0) {
                throw Err.err("state", "closing");
            }
        }

        private static long num(String s, long max) {
            if (!s.matches("0|[1-9][0-9]{0,12}") || Long.parseLong(s) > max) {
                throw Cert.bad();
            }
            return Long.parseLong(s);
        }

        /** Participation c (already counted at a majority by the caller) of the last ended epoch cur - 1. */
        String participate(Cert c, long cur, Members m) {
            int src = c.u8(1);
            if (src != SRC_ATTEST && src != SRC_MINT && src != SRC_TALLY) {
                throw Err.err("state", "source");
            }
            long e = c.u64(0);
            window(e, cur);
            int bit = src == SRC_ATTEST ? 1 : src == SRC_MINT ? 2 : 4;
            Ep old = eps.get(e);
            if (old != null && (old.sources & bit) != 0) {
                throw Err.err("done", "participation");
            }
            String[] es = c.payload.split(",", -1);
            if (es.length > PART_WALLETS) {
                throw Err.err("limit", "wallets");
            }
            java.util.TreeMap<String, long[]> in = new java.util.TreeMap<>();
            for (String s : es) {
                String[] f = s.split(":", -1);
                String k = f.length == 3 && Enc.keyOrNull(f[0]) != null ? f[0] : null;
                if (k == null || in.put(k, new long[] {num(f[1], MAX_N), num(f[2], MAX_N)}) != null) {
                    throw Cert.bad();
                }
                long[] v = in.get(k);
                v[0] = Math.min(v[0], v[1]);                  // Attest may certify done above expected (boundary days)
            }
            Ep ep = ep(e);
            ep.sources |= bit;
            for (java.util.Map.Entry<String, long[]> x : in.entrySet()) {
                if (m.indexOfNode(Enc.key(x.getKey())) >= 0) {
                    long[] w = ep.part.get(x.getKey());
                    if (w == null) {
                        w = new long[2];
                        ep.part.put(x.getKey(), w);
                    }
                    w[0] += x.getValue()[0];
                    w[1] += x.getValue()[1];
                }
            }
            return "applied";
        }

        /** Payees c (already counted at T by the caller): a member's list of up to 16 payees for the last ended epoch. */
        String payees(Cert c, long cur, Members m) {
            long e = c.u64(0);
            window(e, cur);
            byte[] node = c.b32(1);
            if (m.indexOfNode(node) < 0) {
                throw Err.err("not relayer", "payees");
            }
            String k = Enc.encode(node);
            Ep old = eps.get(e);
            if (old != null && old.payees.containsKey(k)) {
                throw Err.err("done", "payees");
            }
            String[] es = c.payload.isEmpty() ? new String[0] : c.payload.split(",", -1);
            if (es.length > MAX_PAYEES) {
                throw Err.err("limit", "payees");
            }
            byte[] pk = new byte[es.length * REC];
            long prev = MAX_N;
            byte[] prevKey = null;
            for (int i = 0; i < es.length; i++) {
                String[] f = es[i].split(":", -1);
                byte[] w = f.length == 2 ? Enc.keyOrNull(f[0]) : null;
                long a = w == null ? 0L : num(f[1], MAX_N);
                if (w == null || a < 1 || a > prev || a == prev && prevKey != null && Recs.cmp(prevKey, 0, w, 32) >= 0) {
                    throw Cert.bad();
                }
                System.arraycopy(w, 0, pk, i * REC, 32);
                Recs.putLong(pk, i * REC + 32, a);
                prev = a;
                prevKey = w;
            }
            ep(e).payees.put(k, pk);
            return "applied";
        }

        /**
         * ownerShare changed from `before` at `at` (the time it came into force: a raise's due time, a cut's arrival): the
         * value before the first change of an epoch is the one the epochs ended before it are split with.
         */
        void shareChanged(long before, long at, long t0) {
            long e = epoch(at, t0);
            if (e != shareEpoch) {
                shareBefore = before;
                shareEpoch = e;
            }
        }

        /** Slot s is freed (its record left the mirror): its last totals and wish go. */
        void free(int s) {
            curD[s] = 0L;
            curE[s] = 0L;
            prevD[s] = 0L;
            prevE[s] = 0L;
            wantLow &= ~(1L << s);
        }

        /**
         * The split of one relayer's share (parts per 10^9, exact integers): result[0] is what csReturn gets (the owner's share
         * ownerPpm / 10^6 of share and the rounding of the payees' split), result[1 + j] payee j's floor(rest * amount_j / sum
         * of amounts), or 0 when that is below MIN_PPB: such a part is paid to nobody and stays in Exchange's pot (review F2
         * M-2), so the parts add up to share less those. A member with no Payees list (`listed` false; an empty list is a
         * list) gets the owner's share only and the rest stays in the pot too (review F3-2).
         */
        static long[] split(long share, long ownerPpm, long[] amounts, boolean listed) {
            long[] r = new long[amounts.length + 1];
            long rest = share - share * ownerPpm / 1_000_000L;
            r[0] = share - rest;
            long sum = 0L;
            for (long a : amounts) {
                sum += a;
            }
            // F3-2, not confirmed by the owner yet: to take the rule out, start `exact` at 0 whatever `listed` is
            long exact = listed ? 0L : rest;
            for (int j = 0; j < amounts.length; j++) {
                long p = java.math.BigInteger.valueOf(rest).multiply(java.math.BigInteger.valueOf(amounts[j]))
                        .divide(java.math.BigInteger.valueOf(sum)).longValue();
                exact += p;
                r[j + 1] = p >= MIN_PPB ? p : 0L;
            }
            r[0] += rest - exact;
            return r;
        }

        private void add(byte[] key, long v) {
            int i = Recs.find(plan, REC, key, 32);
            if (i >= 0) {
                Recs.putLong(plan, i * REC + 32, Recs.getLong(plan, i * REC + 32) + v);
            } else {
                byte[] r = Recs.rec(REC, key);
                Recs.putLong(r, 32, v);
                plan = Recs.insert(plan, REC, -i - 1, r);
            }
        }

        int planEntries() {
            return plan.length / REC;
        }

        /**
         * Whether an eligible member (the rule of phase A, on the participation held now) has not sent its Payees yet: an early
         * close (all three sources in) waits for them, or for the epoch end + WAIT_MS, so nobody loses its list to a caller's haste.
         */
        private boolean awaitsPayees(Ep ep, long epoch, long t0, Mirror mir, Members m) {
            for (byte[] node : m.nodes) {
                String k = Enc.encode(node);
                int s = mir.slot(node);
                long[] p = ep.part.get(k);
                Long j = joined.get(k);
                if (s >= 0 && mir.recs[s].status == ACTIVE && j != null && Long.compareUnsigned(j, t0 + epoch * EPOCH_MS) <= 0
                        && 5L * (p == null ? 0L : p[0]) >= 4L * (p == null ? 0L : p[1]) && !ep.payees.containsKey(k)) {
                    return true;
                }
            }
            return false;
        }

        /** Whether the close of epoch is complete. `more` (false) when b ran out: call again. */
        boolean close(long epoch, long now, long t0, Mirror mir, Members m, Budget b, Chan out, byte[] bridge, long ownerPpm) {
            long cur = epoch(now, t0);
            if (closed.contains(epoch)) {
                throw Err.err("done", "epoch closed");
            }
            if (epoch < 0 || epoch >= cur) {
                throw Err.err("time", "the epoch has not ended");
            }
            if (closing != epoch) {
                Ep ep = eps.get(epoch);
                int src = ep == null ? 0 : ep.sources;
                if (epoch != cur - 1 || src == 0 || Long.compareUnsigned(now, t0 + (epoch + 1) * EPOCH_MS + WAIT_MS) < 0
                        && (src != 7 || awaitsPayees(ep, epoch, t0, mir, m))) {
                    throw Err.err("time", "not ready");
                }
                if (closing >= 0) {
                    throw Err.err("state", "closing");
                }
                if (!b.take()) {
                    return false;
                }
                closing = epoch;
                phase = 0;
                idx = 0;
                nodes = m.nodes.clone();
                owner = shareEpoch > epoch ? shareBefore : ownerPpm;       // the share in force when the epoch ended
                elig = 0L;
                eligibleCount = 0;
                emitted = 0;
                plan = Recs.EMPTY;
                planEpoch = epoch;
                java.util.Arrays.fill(curD, 0L);
                java.util.Arrays.fill(curE, 0L);
            }
            Ep ep = eps.get(epoch);
            int n = nodes.length;
            if (phase == 0) {
                for (; idx < n; idx++) {
                    if (!b.take()) {
                        return false;
                    }
                    String k = Enc.encode(nodes[idx]);
                    int s = mir.slot(nodes[idx]);
                    long[] p = ep.part.get(k);
                    long d = p == null ? 0L : p[0];
                    long e = p == null ? 0L : p[1];
                    if (s >= 0) {
                        curD[s] = d;
                        curE[s] = e;
                    }
                    Long j = joined.get(k);
                    if (s >= 0 && mir.recs[s].status == ACTIVE && j != null && Long.compareUnsigned(j, t0 + epoch * EPOCH_MS) <= 0
                            && 5L * d >= 4L * e) {
                        elig |= 1L << idx;
                    }
                }
                eligibleCount = Long.bitCount(elig);
                phase = 1;
                idx = 0;
            }
            if (phase == 1) {
                long share = eligibleCount == 0 ? 0L : PPB / eligibleCount;
                for (; idx < n; idx++) {
                    if ((elig >>> idx & 1L) == 0L) {
                        continue;
                    }
                    if (!b.take()) {
                        return false;
                    }
                    int s = mir.slot(nodes[idx]);
                    if (s < 0) {
                        continue;
                    }
                    byte[] pk = ep.payees.get(Enc.encode(nodes[idx]));
                    int c = pk == null ? 0 : pk.length / REC;
                    long[] a = new long[c];
                    for (int j = 0; j < c; j++) {
                        a[j] = Recs.getLong(pk, j * REC + 32);
                    }
                    long[] r = split(share, owner, a, pk != null);
                    if (r[0] > 0L) {                                   // Exchange refuses a `:0` line for the whole part
                        add(mir.recs[s].csReturn, r[0]);
                    }
                    for (int j = 0; j < c; j++) {
                        if (r[j + 1] > 0L) {
                            add(Recs.slice(pk, j * REC, 32), r[j + 1]);
                        }
                    }
                }
                phase = 2;
            }
            if (phase == 2) {
                for (; emitted * PART_WALLETS < planEntries(); emitted++) {
                    if (!b.take()) {
                        return false;
                    }
                    String p = payload(emitted);
                    Cert c = Cert.parse("Payout", epoch + "|" + emitted + "|" + Enc.of(Enc.text(p)), p, bridge);
                    out.add(Cert.key(c), Cert.hashStruct(c));
                }
                phase = 3;
            }
            if (!b.take()) {
                return false;
            }
            wish(epoch, mir, Cert.threshold(m.nodes.length));
            for (int s = 0; s < Mirror.MAX; s++) {
                prevD[s] = curD[s];
                prevE[s] = curE[s];
            }
            prevEpoch = epoch;
            closed.add(epoch);
            while (closed.size() > KEPT) {
                closed.pollFirst();
            }
            eps.remove(epoch);
            closing = -1L;
            nodes = null;
            return true;
        }

        /** The low-participation wish: done < 50 % over this and the previous closed epoch, lowest ratio first, keeping max(3, t) Active. */
        private void wish(long epoch, Mirror mir, int t) {
            int active = 0;
            for (Mirror.Rec r : mir.recs) {
                active += r != null && r.status == ACTIVE ? 1 : 0;
            }
            int room = active - Math.max(3, t);
            wantLow = 0L;
            boolean two = prevEpoch == epoch - 1;
            for (int s = 0; s < Mirror.MAX; s++) {
                long d = curD[s] + (two ? prevD[s] : 0L);
                long e = curE[s] + (two ? prevE[s] : 0L);
                if (mir.recs[s] != null && e > 0L && 2L * d < e) {
                    wantLow |= 1L << s;
                }
            }
            long cand = wantLow;
            for (long w = cand; w != 0L; w &= w - 1) {
                int s = Long.numberOfTrailingZeros(w);
                if (mir.recs[s].status == ACTIVE) {
                    int below = 0;
                    for (long v = cand; v != 0L; v &= v - 1) {
                        int o = Long.numberOfTrailingZeros(v);
                        below += mir.recs[o].status == ACTIVE && (lower(o, s, two) || !lower(s, o, two) && o < s) ? 1 : 0;
                    }
                    wantLow &= below < room ? -1L : ~(1L << s);
                }
            }
        }

        /** Whether slot a's done/expected over the two epochs is below slot b's, exactly (cross products in BigInteger: they reach 10^25). */
        private boolean lower(int a, int b, boolean two) {
            return BigInteger.valueOf(curD[a] + (two ? prevD[a] : 0L)).multiply(BigInteger.valueOf(curE[b] + (two ? prevE[b] : 0L)))
                    .compareTo(BigInteger.valueOf(curD[b] + (two ? prevD[b] : 0L)).multiply(BigInteger.valueOf(curE[a] + (two ? prevE[a] : 0L)))) < 0;
        }

        private String payload(int part) {
            StringBuilder b = new StringBuilder();
            for (int i = part * PART_WALLETS; i < Math.min(planEntries(), (part + 1) * PART_WALLETS); i++) {
                b.append(b.length() == 0 ? "" : ",").append(Enc.encode(Recs.slice(plan, i * REC, 32))).append(':')
                        .append(Recs.getLong(plan, i * REC + 32));
            }
            return b.toString();
        }

        /** The participation flag of each wallet by the wish: a wanted wallet not flagged goes on while the table has room (it waits otherwise, nothing is refused), a flagged one no longer wanted (or whose slot is gone) goes off; each change charged to b first. */
        void flagWork(Flags f, Chan c, byte[] bridge, Mirror mir, long now, Budget b) {
            long want = wantLow;
            for (int s = 0; s < Mirror.MAX; s++) {
                if ((want >>> s & 1L) == 0L || mir.recs[s] == null) {
                    continue;
                }
                byte[] n = mir.recs[s].node;
                long[] e = f.entries.get(Enc.of(n) + ":" + REASON);
                if ((e == null || e[1] == 0) && f.room(n, REASON, now)) {
                    if (!b.take()) {
                        return;
                    }
                    f.set(n, REASON, true, now);
                    f.emit(c, n, REASON, bridge);
                }
            }
            for (java.util.Map.Entry<String, long[]> e : f.entries.entrySet()) {
                if (e.getValue()[1] == 0 || !e.getKey().endsWith(":" + REASON)) {
                    continue;
                }
                byte[] n = Enc.bytes(e.getKey().substring(0, e.getKey().indexOf(':')), 32, "mismatch");
                int s = mir.slot(n);
                if (s >= 0 && (want >>> s & 1L) != 0L) {
                    continue;
                }
                if (!b.take()) {
                    return;
                }
                f.set(n, REASON, false, now);
                f.emit(c, n, REASON, bridge);
            }
        }

        /** getPayout(epoch, part): {"epoch","part","payloadHash","payload"} of a part recorded for the last closed epoch, "" otherwise. */
        String payout(long epoch, int part, byte[] bridge) {
            if (epoch != planEpoch || part < 0 || part >= emitted) {
                return "";
            }
            String p = payload(part);
            return Json.obj().put("epoch", epoch).put("part", part).put("payloadHash", Enc.of(Enc.text(p))).put("payload", p).end();
        }

        /** getCertDone for Participation (`epoch:source`) and Payees (`epoch:nodeWallet`): applied while held, late once the epoch is closed, else none. */
        String done(boolean payees, String key) {
            int c = key.indexOf(':');
            if (c < 0 || !key.substring(0, c).matches("[0-9]{1,18}")) {
                return "none";
            }
            long e = Long.parseLong(key.substring(0, c));
            Ep ep = eps.get(e);
            String k = key.substring(c + 1);
            boolean held = ep != null && (payees ? ep.payees.containsKey(k)
                    : k.matches("[569]") && (ep.sources >> (k.equals("5") ? 0 : k.equals("9") ? 1 : 2) & 1) != 0);
            return held ? "applied" : closed.contains(e) && (payees ? Enc.keyOrNull(k) != null : k.matches("[569]")) ? "late" : "none";
        }

        /** getAccounting(epoch): {"epoch","sources","closed","parts","eligible"}. */
        String json(long epoch) {
            Ep ep = eps.get(epoch);
            return Json.obj().put("epoch", epoch).put("sources", ep == null ? 0 : ep.sources).put("closed", closed.contains(epoch) ? 1 : 0)
                    .put("parts", epoch == planEpoch ? emitted : 0).put("eligible", epoch == planEpoch ? eligibleCount : 0).end();
        }
    }
