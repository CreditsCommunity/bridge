//! module: Voters
//! requires: Budget Cert Chan Enc Err Json Mirror Recs Tallies
    /**
     * Registered community voters (spec §5.1 voters, §5.9.2, D19; legacy `Voters`), compact (D24): one VR-byte record per
     * voter slot 0-1,023, indexed by slot (key32 ‖ registeredAt ‖ state ‖ lastPositiveDay (int) ‖ decidedDay (int); state
     * 0 = free slot, 1 unknown, 2 false, 3 true). A slot is stable while its voter stays registered.
     *
     * Eligibility (the `voters` attestation, submitted here by members of the copy as `submitVoters`): per voter slot one
     * element of a chunked list (chunk i = the wallets [64i, 64i + 64) of the list sorted by raw key, at most 16 chunks),
     * positive at T of the copy, negative at a majority, decided once per day (Tallies.accepted); the latest decided day
     * wins. A voter is eligible on a day when its last value is true and was accepted positive in the 90 days before. A
     * voter is stale with no accepted positive value for 90 days (counted from its registration when it never had one).
     *
     * Eviction (a full table at a registration, and the lazy step): a voter is evicted when it is stale or accepted false
     * (registration only), never one that holds a vote on an open application (`held`) and never one whose attestation is
     * still pending (undecided evidence in the two kept periods: a decided element protects nothing, and the periods are
     * pruned by time, so the protection ends). The oldest registration goes first (then the lowest slot); none is `limit`.
     * A wallet registers once (`state`), so a registration never resets a vote already cast.
     */
    static final class Voters implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int VR = 49;
        static final int MAX = 1024;
        static final int CHUNK = 64;
        static final int CHUNKS = MAX / CHUNK;
        static final int MAX_LIST = 100;
        static final byte FREE = 0, UNKNOWN = 1, FALSE = 2, TRUE = 3;
        static final long STALE_DAYS = 90;
        static final long DAY_MS = 86_400_000L;
        static final String KIND = "voters";

        byte[] recs = Recs.EMPTY;
        /** The pending voters attestations: element tallies of today and yesterday, the voter slot the subject. */
        final Tallies tallies = new Tallies();
        /** Period -> per chunk the submitter slots that sent it (one submission per slot, period and chunk). */
        final java.util.TreeMap<Long, long[]> chunkMasks = new java.util.TreeMap<>();

        int slots() {
            return recs.length / VR;
        }

        private byte state(int s) {
            return s >= 0 && s < slots() ? recs[s * VR + 40] : FREE;
        }

        boolean used(int s) {
            return state(s) != FREE;
        }

        int count() {
            int n = 0;
            for (int s = 0; s < slots(); s++) {
                n += used(s) ? 1 : 0;
            }
            return n;
        }

        /** The slot of a registered key, or -1. */
        int findKey(byte[] k) {
            for (int s = 0; s < slots(); s++) {
                if (recs[s * VR + 40] != FREE && Recs.cmp(recs, s * VR, k, 32) == 0) {
                    return s;
                }
            }
            return -1;
        }

        byte[] key(int s) {
            return Recs.slice(recs, s * VR, 32);
        }

        long registeredAt(int s) {
            return Recs.getLong(recs, s * VR + 32);
        }

        /** 1 true, 0 false, -1 unknown (also for a free slot). */
        int eligible(int s) {
            byte st = state(s);
            return st == TRUE ? 1 : st == FALSE ? 0 : -1;
        }

        long lastPositiveDay(int s) {
            return Recs.getInt(recs, s * VR + 41);
        }

        private long decidedDay(int s) {
            return Recs.getInt(recs, s * VR + 45);
        }

        /** Eligible on day: the last accepted value true, accepted positive in the 90 days before. */
        boolean eligibleOn(int s, long day) {
            return state(s) == TRUE && day - lastPositiveDay(s) < STALE_DAYS;
        }

        /** No accepted positive value for 90 days (from its registration day if never): stale, whatever its state. */
        boolean stale(int s, long day) {
            if (!used(s)) {
                return false;
            }
            long last = lastPositiveDay(s);
            return (last < 0 ? registeredAt(s) / DAY_MS : last) + STALE_DAYS <= day;
        }

        /** Accepted false, or stale. */
        boolean evictable(int s, long day) {
            return state(s) == FALSE || stale(s, day);
        }

        /** Undecided evidence about slot s in a kept period: a submitted value that no outcome has decided yet. */
        boolean evidence(int s) {
            for (ElemTally e : tallies.elems.values()) {
                if (s < e.subjects && e.decided[s] == 0 && (e.cells[2 * s] | e.cells[2 * s + 1]) != 0L) {
                    return true;
                }
            }
            return false;
        }

        /** A vote on an open application or pending evidence: not evicted. */
        private boolean kept(int s, byte[] held) {
            return (held[s >> 3] & 1 << (s & 7)) != 0 || evidence(s);
        }

        /**
         * registerVoter (§5.4): the wallet k gets the lowest free slot, eligibility unknown; with all 1,024 slots taken the
         * oldest evictable voter is evicted and its slot reused; none `limit`. held = the voter slots with a vote on an open
         * application (Votes.held). A wallet registers once (`state`). Returns the slot.
         */
        int register(byte[] k, long now, byte[] held) {
            if (findKey(k) >= 0) {
                throw Err.err("state", "registered");
            }
            int slot = -1;
            for (int s = 0; s < slots() && slot < 0; s++) {
                if (!used(s)) {
                    slot = s;
                }
            }
            if (slot < 0 && slots() < MAX) {
                slot = slots();
                recs = java.util.Arrays.copyOf(recs, recs.length + VR);
            }
            if (slot < 0) {
                long day = now / DAY_MS;
                for (int s = 0; s < slots(); s++) {
                    if (evictable(s, day) && !kept(s, held) && (slot < 0 || registeredAt(s) < registeredAt(slot))) {
                        slot = s;
                    }
                }
                if (slot < 0) {
                    throw Err.err("limit", "voters");
                }
            }
            int o = slot * VR;
            System.arraycopy(k, 0, recs, o, 32);
            Recs.putLong(recs, o + 32, now);
            recs[o + 40] = UNKNOWN;
            Recs.putInt(recs, o + 41, -1);
            Recs.putInt(recs, o + 45, -1);
            tallies.clearSubject(slot);
            return slot;
        }

        /**
         * The lazy eviction (one unit of b each, before the change; what the budget does not cover waits): frees, lowest
         * slot first, the stale voters that are not kept; free slots at the end are dropped. A voter accepted false more
         * recently stays until a registration needs its slot.
         */
        void evictStale(long now, byte[] held, Budget b) {
            long day = now / DAY_MS;
            boolean freed = false;
            for (int s = 0; s < slots(); s++) {
                if (stale(s, day) && !kept(s, held)) {
                    if (!b.take()) {
                        break;
                    }
                    java.util.Arrays.fill(recs, s * VR, (s + 1) * VR, (byte) 0);
                    freed = true;
                }
            }
            int keep = slots();
            while (freed && keep > 0 && !used(keep - 1)) {
                keep--;
            }
            if (keep < slots()) {
                recs = java.util.Arrays.copyOf(recs, keep * VR);
            }
        }

        /** The periods older than yesterday leave the pending tallies (one unit of b); the chunk masks go with them. */
        void prune(long today, Budget b) {
            boolean old = !chunkMasks.isEmpty() && chunkMasks.firstKey() < today - 1;
            for (ElemTally e : tallies.elems.values()) {
                old |= e.period < today - 1;
            }
            if (old && b.take()) {
                tallies.removeBefore(KIND, today - 1);
                chunkMasks.headMap(today - 1).clear();
            }
        }

        /** An accepted voters value of day for slot: 1 true, 0 false; a day before the last decided one changes nothing. */
        void setEligibility(int s, int value, long day) {
            if (!used(s) || day < decidedDay(s)) {
                return;
            }
            int o = s * VR;
            recs[o + 40] = value == 1 ? TRUE : FALSE;
            Recs.putInt(recs, o + 45, (int) day);
            if (value == 1 && day > lastPositiveDay(s)) {
                Recs.putInt(recs, o + 41, (int) day);
            }
        }

        /** Mirror slot s of a submitter is freed: its chunks and values leave every pending tally. */
        void freeSubmitter(int s) {
            tallies.clearSubmitter(s);
            for (long[] m : chunkMasks.values()) {
                for (int i = 0; i < m.length; i++) {
                    m[i] &= ~(1L << s);
                }
            }
        }

        /** The voter slots (bit s of word s >> 6) held by a member of the copy: they count once in E. */
        long[] memberMask(Members m) {
            long[] mask = new long[MAX / 64];
            for (byte[] node : m.nodes) {
                int s = findKey(node);
                if (s >= 0) {
                    mask[s >> 6] |= 1L << (s & 63);
                }
            }
            return mask;
        }

        // ---- getters -------------------------------------------------------------------------------

        /** {"slot","wallet","registeredAt","eligible"} (getVoter adds "lastPositiveDay"), "" for a free or unknown slot. */
        String json(int s, boolean full) {
            if (!used(s)) {
                return "";
            }
            Json j = Json.obj().put("slot", s).put("wallet", Enc.encode(key(s))).put("registeredAt", registeredAt(s))
                    .put("eligible", eligible(s));
            return (full ? j.put("lastPositiveDay", lastPositiveDay(s)) : j).end();
        }

        /** getVoters(from, count): the registered voters with slot >= from, by slot, at most count (<= 100). */
        String list(int from, int count) {
            StringBuilder sb = new StringBuilder("[");
            int n = 0;
            for (int s = Math.max(0, from); s < slots() && n < Math.min(count, MAX_LIST); s++) {
                if (used(s)) {
                    sb.append(n++ > 0 ? "," : "").append(json(s, false));
                }
            }
            return sb.append(']').toString();
        }

        // ---- the voters attestation ----------------------------------------------------------------

        /** A decimal integer of 1-18 digits without sign or leading zeros (`mismatch` otherwise). */
        private static long number(String s) {
            boolean ok = s.length() > 0 && s.length() <= 18 && (s.length() == 1 || s.charAt(0) != '0');
            for (int i = 0; ok && i < s.length(); i++) {
                ok = s.charAt(i) >= '0' && s.charAt(i) <= '9';
            }
            if (!ok) {
                throw Err.err("mismatch", "number");
            }
            return Long.parseLong(s);
        }

        /**
         * submitVoters (spec §5.9.2): payload `chunkIndex|chunkCount|wallet:E,...` for period today or yesterday (`time`),
         * chunkIndex equal to the chunk argument, chunkCount 1-16, chunk i the entries [64i, 64i + 64) of the list sorted by
         * raw key (64 in every chunk but the last; an empty list is one empty chunk), E `1`, `0` or `u`. Wallets that are
         * not registered voters are skipped. Tallied per element with the voter slot as subject, one submission per
         * submitter slot and chunk: the same chunk again records nothing and is judged by the T of now; another payload is
         * `limit`; a value opposite to one the slot gave the same voter in another chunk is `mismatch`. A decided element
         * sets the voter's eligibility for that day. Returns "accepted" when every definite value of the payload is
         * decided, else "pending k" (k: the counted submitters of the chunk). me is the submitter's mirror slot, attesters
         * the slots of the copy's members the mirror knows, n the copy's size.
         */
        String submit(int me, long period, int chunk, String payload, long today, long attesters, int n) {
            if (period != today && period != today - 1) {
                throw Err.err("time", "period");
            }
            String[] f = payload.split("\\|", -1);
            if (f.length != 3 || number(f[0]) != chunk) {
                throw Err.err("mismatch", "fields");
            }
            long count = number(f[1]);
            if (count < 1 || count > CHUNKS || chunk >= count) {
                throw Err.err("mismatch", "chunk");
            }
            String[] items = f[2].isEmpty() ? new String[0] : f[2].split(",", -1);
            int len = items.length;
            if (len > CHUNK || (chunk < count - 1 && len != CHUNK) || (len == 0 && count != 1)) {
                throw Err.err("mismatch", "wallets");
            }
            byte[] keys = new byte[32 * len];
            int[] vals = new int[len];
            for (int i = 0; i < len; i++) {
                int c = items[i].length() - 2;
                char ch = c < 1 ? 'x' : items[i].charAt(c + 1);
                if (c < 1 || items[i].charAt(c) != ':' || ch != '1' && ch != '0' && ch != 'u') {
                    throw Err.err("mismatch", "entry");
                }
                byte[] k = Enc.keyOrNull(items[i].substring(0, c));
                if (k == null) {
                    throw Err.err("mismatch", "wallet");
                }
                System.arraycopy(k, 0, keys, 32 * i, 32);
                vals[i] = ch == '1' ? 1 : ch == '0' ? 0 : -1;
            }
            for (int i = 32; i < keys.length; i += 32) {
                if (Recs.cmp(keys, i, Recs.slice(keys, i - 32, 32), 32) <= 0) {
                    throw Err.err("mismatch", "order");
                }
            }
            int m = 0;
            int[] subjects = new int[len];
            int[] values = new int[len];
            for (int i = 0; i < len; i++) {
                int s = findKey(Recs.slice(keys, 32 * i, 32));
                if (s >= 0) {
                    subjects[m] = s;
                    values[m++] = vals[i];
                }
            }
            tallies.removeBefore(KIND, today - 1);
            chunkMasks.headMap(today - 1).clear();
            chunk(period, chunk, me, java.util.Arrays.copyOf(subjects, m), java.util.Arrays.copyOf(values, m));
            int definite = 0;
            int open = 0;
            for (int i = 0; i < m; i++) {
                int s = subjects[i];
                int d = tallies.decided(KIND, period, s, 0);
                if (d == 0) {
                    long[] mk = tallies.masks(KIND, period, s, 0);
                    d = Tallies.accepted(mk[0], attesters, n, true) ? Tallies.YES
                            : Tallies.accepted(mk[1], attesters, n, false) ? Tallies.NO : 0;
                    if (d != 0) {
                        tallies.decide(KIND, period, s, 0, d);
                        setEligibility(s, d == Tallies.YES ? 1 : 0, period);
                    }
                }
                if (values[i] >= 0) {
                    definite++;
                    open += d == 0 ? 1 : 0;
                }
            }
            if (definite > 0 && open == 0) {
                return "accepted";
            }
            long[] cm = chunkMasks.get(period);
            return "pending " + Long.bitCount(cm[chunk] & attesters);
        }

        /** Records slot's chunk (see submit); a repeat of the same values records nothing. Changes nothing when it throws. */
        private void chunk(long period, int chunk, int slot, int[] subjects, int[] values) {
            long bit = Tallies.bit(slot);
            ElemTally e = tallies.elems.get(Tallies.elemKey(KIND, period));
            long[] cm = chunkMasks.get(period);
            boolean repeat = cm != null && (cm[chunk] & bit) != 0;
            for (int i = 0; e != null && i < subjects.length; i++) {
                int c = subjects[i];
                boolean yes = (e.cells[2 * c] & bit) != 0;
                boolean no = (e.cells[2 * c + 1] & bit) != 0;
                if (repeat && (values[i] == 1 ? !yes : values[i] == 0 ? !no : yes || no)) {
                    throw Err.err("limit", "submitted");
                }
                if (!repeat && (values[i] == 1 && no || values[i] == 0 && yes)) {
                    throw Err.err("mismatch", "opposite");
                }
            }
            if (repeat) {
                return;
            }
            if (e == null) {
                e = new ElemTally(period, MAX, 1);
                tallies.elems.put(Tallies.elemKey(KIND, period), e);
            }
            if (cm == null) {
                cm = new long[CHUNKS];
                chunkMasks.put(period, cm);
            }
            cm[chunk] |= bit;
            e.submitted |= bit;
            for (int i = 0; i < subjects.length; i++) {
                if (values[i] >= 0) {
                    e.cells[2 * subjects[i] + 1 - values[i]] |= bit;
                }
            }
        }
    }

    /**
     * The community vote on the applications of the mirror (spec §5.9.2, §8.5, D18, D19; legacy `Voters.vote`): an
     * application is a mirror record Applied with voteStart and voteEnd both set, identified by (relayer id, voteStart);
     * one App per mirror slot, so at most 64. A member of the copy votes as a relayer, anyone else as a registered voter
     * registered strictly before voteStart and eligible now. A wallet votes once, final, whichever way (a member's key is
     * kept in `rv`, a voter's slot in the `voted` bitmap; a member that is also a voter is marked on both sides, and both
     * are checked, so a wallet that changes sides cannot vote again). The vote passes as soon as yesRelayers >=
     * max(1, ceil(N/3)) and yesTotal >= max(1, ceil(E/3)), N the members of the copy, E the eligible voters registered
     * before voteStart together with the members, each wallet once; a relayer's yes counts while it is a member, a
     * voter's yes stays counted. Time is block time: a vote is refused from voteEnd on (`time`), no pause.
     *
     * The outcome is decided once per application: passed (passedAt recorded by the vote or by the lazy step that sees the
     * rule hold before voteEnd) or rejected (the lazy step at voteEnd); it becomes a VoteOutcome record on the
     * `voteOutcomes` source end, its votes are dropped and its text is kept until the application leaves the mirror, then
     * in `hist` (the last 64).
     */
    static final class Votes implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int MAX_RELAYER_VOTES = 64;
        static final int KEPT = 64;

        /** One application: its identity, the votes while open and the outcome (0 open, 1 passed, 2 rejected). */
        static final class App implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long id;
            long voteStart;
            byte[] voted;
            byte[] rv = Recs.EMPTY;
            int yesVoters;
            int no;
            long passedAt;
            int out;
        }

        final App[] apps = new App[Mirror.MAX];
        final java.util.ArrayList<String> hist = new java.util.ArrayList<>();

        /** Whether the mirror record is an open application: Applied (and still holding its id) with its vote window. */
        static boolean open(Mirror.Rec r) {
            return r != null && r.status == Mirror.APPLIED && r.id >= 0 && r.voteStart != 0L && r.voteEnd != 0L;
        }

        private boolean current(int s, Mirror.Rec r) {
            return apps[s] != null && open(r) && apps[s].id == r.id && apps[s].voteStart == r.voteStart;
        }

        /** The voter slots with a vote on an open application (they are not evicted). */
        byte[] held() {
            byte[] h = new byte[Voters.MAX / 8];
            for (App a : apps) {
                for (int i = 0; a != null && a.voted != null && i < h.length; i++) {
                    h[i] |= a.voted[i];
                }
            }
            return h;
        }

        private void retire(int s) {
            App a = apps[s];
            if (a.out != 0) {
                hist.add(text(a));
                if (hist.size() > KEPT) {
                    hist.remove(0);
                }
            }
            apps[s] = null;
        }

        /** relayerId|voteStart|passed|passedAt of a decided application. */
        static String text(App a) {
            return a.id + "|" + a.voteStart + "|" + (a.out == 1 ? 1 : 0) + "|" + (a.out == 1 ? a.passedAt : 0L);
        }

        private static boolean has(byte[] rv, byte[] who) {
            for (int i = 0; i + 33 <= rv.length; i += 33) {
                if (Recs.cmp(rv, i, who, 32) == 0) {
                    return true;
                }
            }
            return false;
        }

        /** {yesRelayers, N, yesTotal, E} of app a (null: no votes) of record r at now. */
        int[] tally(Mirror.Rec r, App a, Voters vs, Members m, long[] mv, long now) {
            int yes = 0;
            for (int i = 0; a != null && i + 33 <= a.rv.length; i += 33) {
                yes += a.rv[i + 32] == 1 && m.indexOfNode(Recs.slice(a.rv, i, 32)) >= 0 ? 1 : 0;
            }
            int e = m.nodes.length;
            for (int s = 0; s < vs.slots(); s++) {
                if (vs.eligibleOn(s, now / Voters.DAY_MS) && vs.registeredAt(s) < r.voteStart
                        && (mv[s >> 6] >>> (s & 63) & 1L) == 0L) {
                    e++;
                }
            }
            return new int[] {yes, m.nodes.length, (a == null ? 0 : a.yesVoters) + yes, e};
        }

        /** D19: at least one relayer yes and one yes in all, a third of each. */
        static boolean passes(int[] t) {
            return t[0] >= Math.max(1, (t[1] + 2) / 3) && t[2] >= Math.max(1, (t[3] + 2) / 3);
        }

        /**
         * voteApplication for who on the record of mirror slot s (`state` without an open application or once decided,
         * `time` from voteEnd, `vote` for the applicant itself, a second vote, a non-voter, a voter registered at or after
         * voteStart or one not eligible now, `limit` beyond 64 relayer votes). Returns the application; passedAt is
         * recorded when the vote makes the rule hold.
         */
        App vote(Mirror mir, int s, Voters vs, Members m, byte[] who, boolean yes, long now) {
            Mirror.Rec r = s < 0 ? null : mir.recs[s];
            if (!open(r)) {
                throw Err.err("state", "no application");
            }
            if (apps[s] != null && !current(s, r)) {
                retire(s);
            }
            App a = apps[s];
            if (a != null && a.out != 0) {
                throw Err.err("state", "decided");
            }
            if (now >= r.voteEnd) {
                throw Err.err("time", "vote ended");
            }
            if (java.util.Arrays.equals(who, r.node)) {
                throw Err.err("vote", "own application");
            }
            int v = vs.findKey(who);
            if (a != null && (has(a.rv, who) || v >= 0 && a.voted != null && (a.voted[v >> 3] & 1 << (v & 7)) != 0)) {
                throw Err.err("vote", "voted");
            }
            boolean member = m.indexOfNode(who) >= 0;
            if (member && a != null && a.rv.length >= MAX_RELAYER_VOTES * 33) {
                throw Err.err("limit", "relayer votes");
            }
            if (!member && (v < 0 || vs.registeredAt(v) >= r.voteStart || !vs.eligibleOn(v, now / Voters.DAY_MS))) {
                throw Err.err("vote", "not a voter of this vote");
            }
            if (a == null) {
                a = new App();
                a.id = r.id;
                a.voteStart = r.voteStart;
                apps[s] = a;
            }
            if (member) {
                a.rv = Enc.concat(a.rv, Enc.concat(who, new byte[] {(byte) (yes ? 1 : 0)}));
            } else {
                a.yesVoters += yes ? 1 : 0;
            }
            if (v >= 0) {
                a.voted = a.voted == null ? new byte[Voters.MAX / 8] : a.voted;
                a.voted[v >> 3] |= (byte) (1 << (v & 7));
            }
            a.no += yes ? 0 : 1;
            if (a.passedAt == 0L && passes(tally(r, a, vs, m, vs.memberMask(m), now))) {
                a.passedAt = now;
            }
            return a;
        }

        /** Decides application a: the VoteOutcome record on the source end; its votes are dropped. */
        void decide(App a, boolean passed, Chan end, byte[] bridge) {
            a.out = passed ? 1 : 2;
            a.voted = null;
            a.rv = Recs.EMPTY;
            Cert c = Cert.parse("VoteOutcome", text(a), "", bridge);
            end.add(Cert.key(c), Cert.hashStruct(c));
        }

        /**
         * The lazy step, one unit of b per change (what the budget does not cover waits for a later call): an application
         * that left the mirror or changed identity is retired; one that passed is decided; one whose rule holds before
         * voteEnd passes now; one at or past voteEnd without a pass is rejected.
         */
        void settle(Mirror mir, Voters vs, Members m, long now, Budget b, Chan end, byte[] bridge) {
            long[] mv = null;
            for (int s = 0; s < Mirror.MAX; s++) {
                Mirror.Rec r = mir.recs[s];
                if (apps[s] != null && !current(s, r)) {
                    if (!b.take()) {
                        return;
                    }
                    retire(s);
                }
                App a = apps[s];
                if (!open(r) || a != null && a.out != 0) {
                    continue;
                }
                boolean ended = now >= r.voteEnd;
                if (a != null && a.passedAt == 0L && !ended) {
                    mv = mv == null ? vs.memberMask(m) : mv;
                    if (passes(tally(r, a, vs, m, mv, now))) {
                        if (!b.take()) {
                            return;
                        }
                        a.passedAt = now;
                        decide(a, true, end, bridge);
                    }
                } else if (a != null && a.passedAt != 0L || ended) {
                    if (!b.take()) {
                        return;
                    }
                    if (a == null) {
                        a = new App();
                        a.id = r.id;
                        a.voteStart = r.voteStart;
                        apps[s] = a;
                    }
                    decide(a, a.passedAt != 0L, end, bridge);
                }
            }
        }

        /** getApplication(id): the vote of the record evaluated at now, "" for an id the mirror does not hold. */
        String json(Mirror mir, long id, Voters vs, Members m, long now) {
            int s = mir.slotOfId(id);
            if (s < 0) {
                return "";
            }
            Mirror.Rec r = mir.recs[s];
            App a = current(s, r) ? apps[s] : null;
            int[] t = m == null ? new int[4] : tally(r, a, vs, m, vs.memberMask(m), now);
            return Json.obj().put("id", id).put("status", r.status).put("voteStart", r.voteStart).put("voteEnd", r.voteEnd)
                    .put("passedAt", a == null ? 0L : a.passedAt).put("decided", a == null ? 0 : a.out)
                    .put("votesYesVoters", a == null ? 0 : a.yesVoters).put("votesNo", a == null ? 0 : a.no)
                    .put("yesRelayers", t[0]).put("n", t[1]).put("yesTotal", t[2]).put("e", t[3])
                    .put("needRelayers", Math.max(1, (t[1] + 2) / 3)).put("needTotal", Math.max(1, (t[3] + 2) / 3))
                    .put("passes", m != null && passes(t)).end();
        }

        /** getVoteOutcome(id): the VoteOutcome of the latest decided application of relayer id, "" when none. */
        String outcome(Mirror mir, long id) {
            int s = mir.slotOfId(id);
            String t = null;
            if (s >= 0 && apps[s] != null && apps[s].id == id && apps[s].out != 0) {
                t = text(apps[s]);
            }
            for (int i = hist.size() - 1; t == null && i >= 0; i--) {
                t = hist.get(i).startsWith(id + "|") ? hist.get(i) : null;
            }
            if (t == null) {
                return "";
            }
            String[] f = t.split("\\|");
            return Json.obj().put("relayerId", Long.parseLong(f[0])).put("voteStart", Long.parseLong(f[1]))
                    .put("passed", f[2].equals("1")).put("passedAt", Long.parseLong(f[3])).end();
        }
    }
