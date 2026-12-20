//! module: Gov
//! requires: Budget Cert Chan Copy Enc Err GovParams Recs
    /**
     * Governance (spec §5.9.3, revision 8 §8.7; plan Task 32). Members of Gov's copy propose (at most 32 open relayer
     * proposals, 3 per creator, the last 4 for risk-lowering kinds, `block` and `conflict`; 48 records) and vote (yes or no,
     * changeable until votingEnd = created + 14 days, one vote per node wallet); passedAt is recorded at the first call where
     * the yes votes of the members of the copy NOW pass: more than half, or ceil(2N/3) for the two-thirds kinds. Anyone executes:
     * the votes must pass among the members of now, inside [start, max(passedAt, votingEnd) + 21 days], start = passedAt for
     * the immediate kinds and max(passedAt, votingEnd) for the others (the 7-day delay is in the target). Execution applies
     * Gov's own effect (the block flag, the versions, the band parameters and the price), gives the decision its seq per
     * (kind, key) and adds it to the `decisions.<target>` source end of each of its targets.
     *
     * Every structure is bounded: the records (48; a new one evicts a closed one: failed first, then expired, then the oldest
     * executed that is not the latest vault action of its kind), the votes (only members are kept, at most 64 per proposal),
     * the reserve lists (4 open), the versions (16, a retired one dropped 14 days plus the skew later) and the seq table (256
     * subjects; a subject idle 14 days plus the skew is dropped, its last seq raising `floor`, so a later decision of any new or
     * dropped subject gets a seq above every seq a target may remember).
     */
    static final class Gov implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final long DAY_MS = 86_400_000L;
        static final long VOTING_MS = 14L * DAY_MS;
        static final long EXEC_MS = 21L * DAY_MS;
        static final long RAISE_MS = 7L * DAY_MS;
        static final long GRACE_MS = 14L * DAY_MS;
        /** A (kind, key) subject is kept this long after its last decision (Bonds' own table does the same, lib Decisions IDLE_MS). */
        static final long SUBJECT_IDLE_MS = GRACE_MS + 3_600_000L;
        /** Block-time skew between the chains; a retired version and an idle subject are dropped this long after 14 days. */
        static final long SKEW_MS = 3_600_000L;
        static final int MAX_OPEN = 32;
        static final int PER_CREATOR = 3;
        static final int RESERVED = 4;
        static final int MAX_RECORDS = 48;
        static final int MAX_LISTS = 4;
        static final int MAX_SUBJECTS = 256;
        static final int MAX_VERSIONS = 16;
        static final int MAX_SLASHES = 64;
        /** At most this many automatic pay-prover proposals open at once (they use the general slots, never the reserved four). */
        static final int MAX_AUTO = 8;
        /** Evicted slashIds remembered, see slashed(). */
        static final int MAX_TOMBSTONES = 256;
        static final long AUTO_MS = 30L * DAY_MS;
        static final long POOL_RETURNED_MS = 30L * DAY_MS;
        static final long POOL_MS = 90L * DAY_MS;
        /** A node that left the copy still counts in the N of a two-thirds vote this long (30 d appeal + 60 d to the uphold). */
        static final long PEAK_MS = 90L * DAY_MS;
        /** Departed nodes remembered; past it the oldest fold into (folded, foldedAt). */
        static final int MAX_DEPARTED = 64;
        /**
         * Bonds keeps only the newest pending decision of a subject, and a reimburse's subject is its key (`pool` or a wallet): a second
         * one for the key is not proposed, and not executed, within the whole window of the first (14 d + 1 h to arrive, 7 d pending),
         * nor executed while an earlier proposal of the key has passed and waits (open proposals that did not pass block nothing).
         */
        static final long REIMB_MS = 21L * DAY_MS + 3_600_000L;
        /** Bound of the keys remembered, counted with the open reimburse proposals (at most 32). */
        static final int MAX_REIMB = 64;
        static final int OPEN = 0, PASSED = 1, EXECUTED = 2, FAILED = 3, EXPIRED = 4;

        /** One proposal. */
        static final class Prop implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long id;
            int kind;
            String key;
            String value;
            /** A reimburse proposal's attached list (null until attached). */
            String list;
            byte[] creator;
            long created;
            long passedAt;
            long executedAt;
            /** The decision's seq per (kind, key) and the vault action's seq per kind, drawn at execution. */
            long seq;
            long vseq;
            boolean two;
            boolean lower;
            /** The node wallets of the yes and no votes, sorted, 32 bytes each. */
            byte[] yes = Recs.EMPTY;
            byte[] no = Recs.EMPTY;

            long votingEnd() {
                return created + VOTING_MS;
            }

            long base() {
                return Math.max(passedAt, votingEnd());
            }

            /** The value the decision carries: the reimburse list follows the value after a `|`. */
            String full() {
                return list == null ? value : value + "|" + list;
            }
        }

        /** One Slashed of Bonds Gov received: what the per-slash reserve rules need (spec §5.9.3). */
        static final class Slash implements java.io.Serializable {
            private static final long serialVersionUID = 1L;
            long id;
            byte[] node;
            byte[] prover;
            String signer;
            long slashedAt;
            /** The reserve the slash created, 10^-6 CS. */
            long cs;
            long arrivedAt;
            /** An executed `return` took all of it; an executed `prover` took the prover's share. */
            boolean returned;
            boolean proverPaid;
            /** The automatic pay-prover proposal (autoPid) was made, or is not due: paid, pooled, a self-proof. Cleared when it failed or expired. */
            boolean autoMade;
            long autoPid;
            /** When Gov executed an `uphold` of it, the executedAt Bonds records as its appealAt: pooling and the auto prover count from it. */
            long appealSeen;
        }

        final java.util.TreeMap<Long, Prop> props = new java.util.TreeMap<>();
        final java.util.TreeMap<Long, Slash> slashes = new java.util.TreeMap<>();
        /**
         * The slashIds applied and then evicted (at most 256) and `slashFloor`: every id below it is applied, or declared late once
         * 256 evictions piled up above a gap (a Slashed withheld for that long is refused `done`). Bonds numbers slashes from 0.
         */
        /** The key of a reimburse -> when it executed, kept REIMB_MS (at most MAX_REIMB with the open ones). */
        final java.util.TreeMap<String, Long> reimbAt = new java.util.TreeMap<>();
        /** The node wallets that left the copy -> when (at most MAX_DEPARTED), and the overflow folded: its count and latest time. */
        final java.util.TreeMap<String, Long> departed = new java.util.TreeMap<>();
        int folded;
        long foldedAt;
        final java.util.TreeSet<Long> slashEvicted = new java.util.TreeSet<>();
        long slashFloor;
        long nextId;
        boolean blocked;
        boolean migrated;
        /** Admitted version -> the time it retires (Long.MAX_VALUE: none). */
        final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
        /** "kind:key" -> its last decision seq and the time it was drawn; `floor` is the greatest seq ever dropped. */
        final java.util.TreeMap<String, Long> seqs = new java.util.TreeMap<>();
        final java.util.TreeMap<String, Long> seqAt = new java.util.TreeMap<>();
        long floor;
        /** The executed vault actions' per-kind seq. */
        final long[] vseq = new long[GovParams.KINDS.length];
        /** The conservative price and the band parameters (bandDown, bandUp, bandMinTrade, idle days) with their execution times. */
        long price;
        long priceAt;
        long raisedAt;
        long cap;
        long daily;
        final long[] band = {50_000L, 200_000L, 100_000_000L, 3L};
        final long[] bandAt = new long[4];

        /** The genesis: the versions, the conservative price and the vault's cap and daily cap (10^-6 units). */
        void init(String[] genesisVersions, long conservativePrice, long vaultCap, long vaultDaily) {
            for (String v : genesisVersions) {
                versions.put(v, Long.MAX_VALUE);
            }
            price = conservativePrice;
            cap = vaultCap;
            daily = vaultDaily;
        }

        /** Drops the versions retired for 14 days plus the skew (at most 16, outside the lazy budget). */
        void prune(long now) {
            for (java.util.Iterator<java.util.Map.Entry<String, Long>> it = versions.entrySet().iterator(); it.hasNext();) {
                java.util.Map.Entry<String, Long> e = it.next();
                if (e.getValue() != Long.MAX_VALUE && now >= e.getValue() + SKEW_MS) {
                    it.remove();
                }
            }
        }

        int status(Prop p, long now) {
            if (p.executedAt > 0L) {
                return EXECUTED;
            }
            if (p.passedAt == 0L) {
                return now >= p.votingEnd() ? FAILED : OPEN;
            }
            return now > p.base() + EXEC_MS ? EXPIRED : PASSED;
        }

        static String statusName(int s) {
            return new String[] {"open", "passed", "executed", "failed", "expired"}[s];
        }

        // ---- votes -----------------------------------------------------------------------------

        /** How many of the node wallets in list are members of m now. */
        static int count(byte[] list, Members m) {
            int c = 0;
            for (int i = 0; i < list.length; i += 32) {
                c += m.indexOfNode(Recs.slice(list, i, 32)) >= 0 ? 1 : 0;
            }
            return c;
        }

        /** list without the node wallets that are not members of m. */
        private static byte[] members(byte[] list, Members m) {
            byte[] out = Recs.EMPTY;
            for (int i = 0; i < list.length; i += 32) {
                byte[] k = Recs.slice(list, i, 32);
                out = m.indexOfNode(k) >= 0 ? Recs.insert(out, 32, out.length / 32, k) : out;
            }
            return out;
        }

        private static byte[] without(byte[] list, byte[] k) {
            int i = Recs.find(list, 32, k, 32);
            return i < 0 ? list : Recs.remove(list, 32, i);
        }

        /**
         * The yes votes of the members of now pass: more than half, or ceil(2N/3) for a two-thirds kind, whose N is the members of now
         * plus the nodes that left the copy in the last 90 days and are not members again (a slash removes its victim, and a colluding
         * majority must not shrink N by slashing the honest, spec §3.3 item 38; a legitimate exit counts the same). They cannot vote.
         */
        boolean passes(Prop p, Members m, long now) {
            long n = m.signers.length;                                  // long: folded can be Integer.MAX_VALUE
            if (p.two) {
                for (java.util.Map.Entry<String, Long> d : departed.entrySet()) {
                    n += Long.compareUnsigned(now, d.getValue() + PEAK_MS) < 0 && m.indexOfNode(Enc.key(d.getKey())) < 0 ? 1 : 0;
                }
                n += Long.compareUnsigned(now, foldedAt + PEAK_MS) < 0 ? folded : 0;
            }
            return count(p.yes, m) >= (p.two ? (2 * n + 2) / 3 : Cert.majority((int) n));
        }

        /**
         * A signer set applied at now: every node of the old set missing from the new one is recorded (a node that left again keeps
         * the later time). Entries older than 90 days go; past MAX_DEPARTED the oldest folds into an aggregate (a count and the latest
         * time, counted until that time + 90 days), so N is never under-counted.
         */
        void copyChanged(Members old, Members neu, long now) {
            for (java.util.Iterator<Long> it = departed.values().iterator(); it.hasNext(); ) {
                if (Long.compareUnsigned(now, it.next() + PEAK_MS) >= 0) {
                    it.remove();
                }
            }
            for (byte[] k : old.nodes) {
                if (neu.indexOfNode(k) < 0) {
                    departed.put(Enc.encode(k), now);
                }
            }
            while (departed.size() > MAX_DEPARTED) {
                String oldest = null;
                for (java.util.Map.Entry<String, Long> d : departed.entrySet()) {
                    if (oldest == null || d.getValue() < departed.get(oldest)) {
                        oldest = d.getKey();
                    }
                }
                folded = Long.compareUnsigned(now, foldedAt + PEAK_MS) < 0 ? folded + 1 : 1;
                foldedAt = Math.max(foldedAt, departed.remove(oldest));
            }
        }

        // ---- rules of a proposal -----------------------------------------------------------------

        /**
         * The format and state rules of a proposal now (`mismatch`, `limit`, `cap`, `address`, `state`); true when it only lowers
         * risk (a retired version, the block, a lower price, a cap and daily cap not above the executed ones). The hard caps of
         * the parameters are the targets': only the band parameters and the price are ranged here.
         */
        boolean classify(int kind, String key, String value, long now) {
            GovParams.format(kind, key, value);
            Long r = versions.get(key);
            if (kind == GovParams.K_ADMIT) {
                if (r != null && r == Long.MAX_VALUE) {
                    throw Err.err("state", "version admitted");
                }
                if (r == null && versions.size() >= MAX_VERSIONS) {
                    throw Err.err("limit", "versions");
                }
            } else if (kind == GovParams.K_RETIRE) {
                if (r == null || r != Long.MAX_VALUE) {
                    throw Err.err("state", "not admitted");
                }
                return true;
            } else if (kind == GovParams.K_BLOCK) {
                if (blocked) {
                    throw Err.err("state", "blocked");
                }
                return true;
            } else if (kind == GovParams.K_MIGRATION || kind == GovParams.K_BOND_RELEASE) {
                if (!blocked || migrated && kind == GovParams.K_MIGRATION) {
                    throw Err.err("state", kind == GovParams.K_MIGRATION ? "migration" : "not blocked");
                }
            } else if (kind == GovParams.K_PRICE) {
                long v = GovParams.micro(value);
                if (v > 2 * price || v > price && raisedAt > 0L && now < raisedAt + RAISE_MS) {
                    throw Err.err("cap", "price");
                }
                return v < price;
            } else if (kind == GovParams.K_CAP) {
                int bar = value.indexOf('|');
                return GovParams.micro(value.substring(0, bar)) <= cap && GovParams.micro(value.substring(bar + 1)) <= daily;
            } else if (kind == GovParams.K_RESERVE) {
                reserveRules(key, value, now);
            }
            return false;
        }

        /**
         * The per-slash rules of a `reserve` proposal (spec §5.9.3): `uphold` and `cancel` by slashId need no record (Bonds checks
         * the slash); `reimburse` of `pool` only when a slash of Gov's is pooled; `return` and `prover` of `<slashId>:r|p` are
         * refused (`state`) for a slash Gov holds pooled or has already evicted (it was pooled), and allowed for one Gov holds
         * not yet pooled or has not received (a withheld Slashed, an early return). Checked again at execution.
         */
        private void reserveRules(String key, String value, long now) {
            if (value.equals("uphold") || value.equals("cancel")) {
                return;
            }
            if (key.equals("pool")) {
                for (Slash s : slashes.values()) {
                    if (pooled(s, now)) {
                        return;
                    }
                }
                throw Err.err("state", "nothing pooled");
            }
            if (value.startsWith("reimburse|")) {
                return;
            }
            long id = Long.parseLong(key.substring(0, key.indexOf(':')));
            Slash s = slashes.get(id);
            if (s != null ? pooled(s, now) : slashApplied(id)) {
                throw Err.err("state", "pooled");
            }
        }

        // ---- slashes -------------------------------------------------------------------------------

        /**
         * Pooled (compaction): 30 days after arrival once the executed decisions took all of it (`return` and the prover's share, or
         * a self-proof), else 90 days after max(slashedAt, the executedAt of the `uphold` Gov executed): the very date Bonds' guard
         * uses (it records an applied uphold's executedAt in appealAt, and appealAt never exceeds it once upheld), so a decision
         * Gov lets through is never refused by Bonds as pooled. From then `return` and `prover` are refused and what is left is
         * spent only by a `reimburse` of `pool`.
         */
        boolean pooled(Slash s, long now) {
            long from = Math.max(s.slashedAt, s.appealSeen);
            return now >= from + POOL_MS
                    || s.returned && (s.proverPaid || Arrays.equals(s.prover, s.node)) && now >= s.arrivedAt + POOL_RETURNED_MS;
        }

        /** Whether Gov applied this slashId: held, evicted (tombstone) or below the floor. */
        boolean slashApplied(long id) {
            return Long.compareUnsigned(id, slashFloor) < 0 || slashes.containsKey(id) || slashEvicted.contains(id);
        }

        /** Steps the floor over applied ids and, past 256 tombstones, over the oldest gap. */
        private void compact() {
            for (;;) {
                while (slashEvicted.remove(slashFloor) || slashes.containsKey(slashFloor)) {
                    slashFloor++;
                }
                if (slashEvicted.size() <= MAX_TOMBSTONES) {
                    return;
                }
                slashFloor = slashEvicted.first();
            }
        }

        /** A Slashed of Bonds (`done` for an id Gov applied): its record; at 64 the oldest pooled one goes, none pooled `limit`. */
        void slashed(long id, byte[] node, String signer, long slashedAt, byte[] prover, long cs, long now) {
            if (slashApplied(id)) {
                throw Err.err("done", "slash");
            }
            if (slashes.size() >= MAX_SLASHES) {
                Slash old = null;
                for (Slash s : slashes.values()) {
                    if (pooled(s, now) && (old == null || s.arrivedAt < old.arrivedAt)) {
                        old = s;
                    }
                }
                if (old == null) {
                    throw Err.err("limit", "slashes");
                }
                slashes.remove(old.id);
                if (old.id >= slashFloor) {
                    slashEvicted.add(old.id);
                }
            }
            Slash s = new Slash();
            s.id = id;
            s.node = node;
            s.signer = signer;
            s.slashedAt = slashedAt;
            s.prover = prover;
            s.cs = cs;
            s.arrivedAt = now;
            slashes.put(id, s);
            compact();
        }

        /**
         * The lazy step of the slashes (one update each, charged to b): the automatic `reserve`/`prover` proposal (key
         * `<slashId>:p`) of a slash 30 days after it arrived (or after its `uphold`; creator nobody; at most 8 open, only in the
         * general slots), unless it is pooled, paid, a self-proof (no share) or a prover proposal of the slash is open. One whose
         * proposal failed or expired (or was dropped) and is still unpaid is made again. Returns how many it made.
         */
        int lazy(long now, Budget b) {
            int made = 0;
            int auto = 0;
            int open = 0;
            for (Prop p : props.values()) {
                if (status(p, now) < EXECUTED) {
                    open++;
                    auto += Arrays.equals(p.creator, new byte[32]) ? 1 : 0;
                }
            }
            for (Slash s : slashes.values()) {
                if (s.autoMade && !s.proverPaid && s.autoPid >= 0) {
                    Prop a = props.get(s.autoPid);
                    s.autoMade = a != null && status(a, now) < FAILED;
                }
                if (s.autoMade || now < Math.max(s.arrivedAt, s.appealSeen) + AUTO_MS) {
                    continue;
                }
                String key = s.id + ":p";
                boolean dup = false;
                for (Prop p : props.values()) {
                    dup |= p.kind == GovParams.K_RESERVE && p.value.equals("prover") && p.key.equals(key) && status(p, now) < EXECUTED;
                }
                if (dup) {
                    continue;                   // skipped this run only: that proposal may still fail or expire
                }
                if (s.proverPaid || pooled(s, now) || Arrays.equals(s.prover, s.node)) {
                    s.autoMade = true;
                    s.autoPid = -1;
                } else if (auto < MAX_AUTO && open < MAX_OPEN - RESERVED && (props.size() < MAX_RECORDS || victim(now) != null)
                        && b.take()) {
                    s.autoPid = create(GovParams.K_RESERVE, key, "prover", new byte[32], now, false);
                    s.autoMade = true;
                    auto++;
                    open++;
                    made++;
                }
            }
            return made;
        }

        /** getSlash: the Slashed fields, when it arrived and whether it is pooled now; "" for a slash Gov does not hold. */
        String slashJson(long id, long now) {
            Slash s = slashes.get(id);
            if (s == null) {
                return "";
            }
            return Json.obj().put("slashId", s.id).put("nodeWallet", Enc.encode(s.node)).put("signer", s.signer)
                    .put("slashedAt", s.slashedAt).put("prover", Enc.encode(s.prover))
                    .put("reserveCs", java.math.BigDecimal.valueOf(s.cs, 6).toPlainString()).put("arrivedAt", s.arrivedAt)
                    .put("pooled", pooled(s, now)).end();
        }

        /**
         * getApproved: the executed vault actions (cap, gasParams, minDeposit while their record is kept, the latest of each kind
         * never evicted; block and migration while they hold) by executedAt then id, each with its per-kind `seq`.
         */
        String approvedJson() {
            java.util.ArrayList<Prop> list = new java.util.ArrayList<>();
            for (Prop p : props.values()) {
                if (p.executedAt > 0L && GovParams.vaultKind(p.kind)) {
                    list.add(p);
                }
            }
            for (int i = 1; i < list.size(); i++) {        // by executedAt, then id (insertion sort: at most 48)
                Prop x = list.get(i);
                int j = i - 1;
                while (j >= 0 && (list.get(j).executedAt > x.executedAt
                        || list.get(j).executedAt == x.executedAt && list.get(j).id > x.id)) {
                    list.set(j + 1, list.get(j));
                    j--;
                }
                list.set(j + 1, x);
            }
            StringBuilder out = new StringBuilder("[");
            for (Prop p : list) {
                String[] g = p.kind == GovParams.K_GAS ? p.value.split("\\|") : new String[5];
                String[] c = p.kind == GovParams.K_CAP ? p.value.split("\\|") : new String[2];
                out.append(out.length() == 1 ? "" : ",").append(Json.obj().put("proposalId", p.id).put("kind", GovParams.KINDS[p.kind])
                        .put("seq", p.vseq).put("cap", c[0] == null ? "" : dec(c[0])).put("dailyCap", c[1] == null ? "" : dec(c[1]))
                        .put("target", p.kind == GovParams.K_MIGRATION ? p.value : "").put("gasFee", text(g[0]))
                        .put("gasPoolTarget", text(g[1])).put("maxRefundPerTx", text(g[2])).put("maxRefundGasPrice", text(g[3]))
                        .put("maxRefundPerHour", text(g[4]))
                        .put("minDeposit", p.kind == GovParams.K_MIN_DEPOSIT ? Long.toString(GovParams.micro(p.value)) : "")
                        .put("executedAt", p.executedAt).end());
            }
            return out.append(']').toString();
        }

        private static String text(String s) {
            return s == null ? "" : s;
        }

        private static String dec(String v) {
            return java.math.BigDecimal.valueOf(GovParams.micro(v), 6).toPlainString();
        }

        // ---- propose, attach, vote --------------------------------------------------------------

        /** The record a new proposal evicts: the first failed, else the oldest expired, else the oldest executed that is not the latest vault action of its kind. */
        Long victim(long now) {
            long[] latest = new long[GovParams.KINDS.length];
            for (Prop p : props.values()) {
                if (p.executedAt > 0L && GovParams.vaultKind(p.kind)) {
                    latest[p.kind] = Math.max(latest[p.kind], p.vseq);
                }
            }
            Long expired = null;
            Long executed = null;
            for (Prop p : props.values()) {
                int s = status(p, now);
                if (s == FAILED) {
                    return p.id;
                }
                expired = s == EXPIRED && expired == null ? (Long) p.id : expired;
                executed = s == EXECUTED && executed == null && !(GovParams.vaultKind(p.kind) && latest[p.kind] == p.vseq)
                        ? (Long) p.id : executed;
            }
            return expired != null ? expired : executed;
        }

        /** propose(kind, key, value) by the member node: the new id (`limit`, `mismatch`, `cap`, `state` as classify; `limit` for the bounds). */
        long propose(String kindName, String key, String value, byte[] node, long now) {
            int kind = GovParams.kind(kindName);
            GovParams.text(key, GovParams.MAX_KEY, "key");
            GovParams.text(value, kind == GovParams.K_VOID ? GovParams.MAX_VOID_VALUE : GovParams.MAX_VALUE, "value");
            boolean lower = classify(kind, key, value, now);
            boolean re = kind == GovParams.K_RESERVE && value.startsWith("reimburse|");
            int open = 0;
            int mine = 0;
            int reOpen = 0;
            for (Prop p : props.values()) {
                if (status(p, now) < EXECUTED) {
                    if (re && reimburse(p)) {
                        reOpen++;
                    }
                    open++;
                    mine += Arrays.equals(p.creator, node) ? 1 : 0;
                }
            }
            if (mine >= PER_CREATOR) {
                throw Err.err("limit", "per creator");
            }
            if (open >= MAX_OPEN || open >= MAX_OPEN - RESERVED && !(lower || kind == GovParams.K_BLOCK
                    || kind == GovParams.K_CONFLICT)) {
                throw Err.err("limit", "open proposals");
            }
            if (re) {
                for (java.util.Iterator<Long> it = reimbAt.values().iterator(); it.hasNext(); ) {
                    if (it.next() + REIMB_MS <= now) {
                        it.remove();
                    }
                }
                if (reimbAt.containsKey(key)) {
                    throw Err.err("state", "reimburse in flight");
                }
                if (reimbAt.size() + reOpen >= MAX_REIMB) {
                    throw Err.err("limit", "reimburse keys");
                }
            }
            return create(kind, key, value, node, now, lower);
        }

        /** Adds the proposal, evicting a closed record when the 48 are used (`limit` when none can go). */
        private long create(int kind, String key, String value, byte[] node, long now, boolean lower) {
            if (props.size() >= MAX_RECORDS) {
                Long v = victim(now);
                if (v == null) {
                    throw Err.err("limit", "records");
                }
                props.remove(v);
            }
            Prop p = new Prop();
            p.id = nextId++;
            p.kind = kind;
            p.key = key;
            p.value = value;
            p.creator = node;
            p.created = now;
            p.two = GovParams.twoThirds(kind, key);
            p.lower = lower;
            props.put(p.id, p);
            return p.id;
        }

        static boolean reimburse(Prop p) {
            return p.kind == GovParams.K_RESERVE && p.value.startsWith("reimburse|");
        }

        /** attachReserveList: the list whose keccak is the proposal's hash, while it is open and holds none (at most 4 open lists, `limit`). */
        void attach(long id, String payload, long now) {
            Prop p = props.get(id);
            if (p == null || !reimburse(p) || p.list != null || status(p, now) != OPEN) {
                throw Err.err("state", "no list to attach");
            }
            GovParams.list(payload);
            if (!Arrays.equals(Enc.bytes(p.value.substring(10), 32, "mismatch"), Enc.text(payload))) {
                throw Err.err("mismatch", "list hash");
            }
            int lists = 0;
            for (Prop q : props.values()) {
                lists += q.list != null && status(q, now) < EXECUTED ? 1 : 0;
            }
            if (lists >= MAX_LISTS) {
                throw Err.err("limit", "reserve lists");
            }
            p.list = payload;
        }

        /** vote(id, yes) by the member node: "passed" once passedAt is set, else "pending <yes votes of the members>". */
        String vote(long id, boolean yes, byte[] node, long now, Members m) {
            Prop p = props.get(id);
            if (p == null || p.executedAt > 0L) {
                throw Err.err("state", "no open proposal");
            }
            if (now >= p.votingEnd()) {
                throw Err.err("time", "voting ended");
            }
            if (reimburse(p) && p.list == null) {
                throw Err.err("state", "list not attached");
            }
            p.yes = without(members(p.yes, m), node);
            p.no = without(members(p.no, m), node);
            if (yes) {
                p.yes = Recs.insert(p.yes, 32, Recs.lower(p.yes, 32, node, 32), node);
            } else {
                p.no = Recs.insert(p.no, 32, Recs.lower(p.no, 32, node, 32), node);
            }
            if (p.passedAt == 0L && passes(p, m, now)) {
                p.passedAt = now;
            }
            return p.passedAt > 0L ? "passed" : "pending " + count(p.yes, m);
        }

        // ---- execute -----------------------------------------------------------------------------

        /** The window [start, end] of a passed proposal; immediate says whether the lowering or immediate kind starts at passedAt. */
        long start(Prop p, boolean lowerNow) {
            return GovParams.immediate(p.kind, p.value) || p.lower && lowerNow ? p.passedAt : p.base();
        }

        /** The seq of a (kind, key) subject: its last + 1; a new subject takes `floor` + 1, after the idle ones made room (`limit` when none is). */
        private long subjectSeq(String sk, long now) {
            Long last = seqs.get(sk);
            if (last == null && seqs.size() >= MAX_SUBJECTS) {
                String v = null;
                long low = 0;
                for (String k : seqs.keySet()) {
                    long a = seqAt.get(k);
                    if (a <= now - SUBJECT_IDLE_MS && (v == null || a < low)) {
                        v = k;
                        low = a;
                    }
                }
                if (v == null) {
                    throw Err.err("limit", "subjects");
                }
                floor = Math.max(floor, seqs.remove(v));
                seqAt.remove(v);
            }
            long s = last == null ? floor + 1 : last + 1;
            seqs.put(sk, s);
            seqAt.put(sk, now);
            return s;
        }

        /** The Decision certificate of an executed proposal (kind, seq, hashes of key and value, executedAt; payload key|value). */
        static Cert decision(Prop p, byte[] bridge) {
            String v = p.full();
            return Cert.parse("Decision", String.join("|", Long.toString(p.id), Integer.toString(p.kind), Long.toString(p.seq),
                    Enc.of(Enc.text(p.key)), Enc.of(Enc.text(v)), Long.toString(p.executedAt)), p.key + "|" + v, bridge);
        }

        /**
         * execute(id) (anyone): not executed (`state`), not failed and the votes pass among the members of now (`vote`), inside
         * the window (`time`), the rules of the proposal again (classify), a reserve list attached (`state`); then its effect,
         * its seq and one record on the source end ends[first + i] of each target i. "executed".
         */
        String execute(long id, long now, Members m, Chan[] ends, int first, byte[] bridge) {
            Prop p = props.get(id);
            if (p == null || p.executedAt > 0L) {
                throw Err.err("state", "no proposal to execute");
            }
            if (status(p, now) == FAILED || !passes(p, m, now)) {
                throw Err.err("vote", "not passed");
            }
            if (p.passedAt == 0L) {
                p.passedAt = now;
            }
            boolean lower = classify(p.kind, p.key, p.value, now);
            if (now < start(p, lower) || now > p.base() + EXEC_MS) {
                throw Err.err("time", "window");
            }
            if (reimburse(p) && p.list == null) {
                throw Err.err("state", "list not attached");
            }
            if (reimburse(p)) {
                Long last = reimbAt.get(p.key);                      // Bonds keeps the newest pending decision of the key: one at a time
                boolean locked = last != null && now < last + REIMB_MS;
                for (Prop q : props.values()) {
                    locked |= q.id < p.id && reimburse(q) && q.key.equals(p.key) && status(q, now) == PASSED;
                }
                if (locked) {
                    throw Err.err("state", "reimburse key locked");
                }
            }
            int mask = GovParams.targets(p.kind, p.key);
            if (mask != 0) {
                p.seq = subjectSeq(p.kind + ":" + p.key, now);
            }
            apply(p, now);
            p.executedAt = now;
            if (mask != 0) {
                byte[] h = Cert.hashStruct(decision(p, bridge));
                for (int i = 0; i < GovParams.TARGETS.length; i++) {
                    if ((mask >> i & 1) != 0) {
                        ends[first + i].add(Long.toString(id), h);
                    }
                }
            }
            if (GovParams.vaultKind(p.kind)) {
                p.vseq = ++vseq[p.kind];
            }
            return "executed";
        }

        /** Gov's own effect of an executed proposal. */
        private void apply(Prop p, long now) {
            switch (p.kind) {
                case GovParams.K_BLOCK:
                    blocked = true;
                    break;
                case GovParams.K_ADMIT:
                    versions.put(p.key, Long.MAX_VALUE);
                    break;
                case GovParams.K_RETIRE:
                    versions.put(p.key, now + GRACE_MS);
                    break;
                case GovParams.K_MIGRATION:
                    migrated = true;
                    break;
                case GovParams.K_PRICE:
                    long v = GovParams.micro(p.value);
                    raisedAt = v > price ? now : raisedAt;
                    price = v;
                    priceAt = now;
                    break;
                case GovParams.K_CAP:
                    cap = GovParams.micro(p.value.substring(0, p.value.indexOf('|')));
                    daily = GovParams.micro(p.value.substring(p.value.indexOf('|') + 1));
                    break;
                case GovParams.K_PARAM:
                    int i = GovParams.param(p.key) - GovParams.BAND0;
                    if (i >= 0 && i < 4) {
                        band[i] = GovParams.band(i + GovParams.BAND0, p.value);
                        bandAt[i] = now;
                    }
                    break;
                case GovParams.K_RESERVE:
                    if (reimburse(p)) {
                        reimbAt.put(p.key, now);
                    }
                    if (p.value.equals("return") || p.value.equals("prover")) {
                        Slash s = slashes.get(Long.parseLong(p.key.substring(0, p.key.indexOf(':'))));
                        if (s != null && !pooled(s, now)) {
                            s.returned |= p.value.equals("return");
                            s.proverPaid |= p.value.equals("prover");
                        }
                    } else if (p.value.equals("uphold")) {
                        Slash s = slashes.get(Long.parseLong(p.key));
                        if (s != null) {
                            s.appealSeen = now;             // what Bonds refused while the appeal stood (a prover) is asked again
                            s.autoMade = false;
                            s.returned = false;
                            s.proverPaid = false;
                        }
                    }
                    break;
                default:
                    break;
            }
        }

        // ---- getters -----------------------------------------------------------------------------

        /** getProposal: the record as compact JSON at now, "" for an id not kept. */
        String json(long id, long now, Members m) {
            Prop p = props.get(id);
            if (p == null) {
                return "";
            }
            int s = status(p, now);
            boolean lower = p.lower;
            return Json.obj().put("id", p.id).put("kind", GovParams.KINDS[p.kind]).put("key", p.key).put("value", p.value)
                    .put("creator", Enc.encode(p.creator)).put("created", p.created).put("votingEnd", p.votingEnd())
                    .put("passedAt", p.passedAt).put("executedAt", p.executedAt).put("status", statusName(s))
                    .put("yes", count(p.yes, m)).put("no", count(p.no, m)).put("twoThirds", p.two).put("lowering", lower)
                    .put("list", p.list != null).put("seq", p.seq)
                    .put("start", p.passedAt == 0L ? -1L : start(p, lower)).put("end", p.passedAt == 0L ? -1L : p.base() + EXEC_MS).end();
        }

        /** getDecision: the Decision an executed proposal with targets carries, "" otherwise. */
        String decisionJson(long id) {
            Prop p = props.get(id);
            int mask = p == null || p.executedAt == 0L ? 0 : GovParams.targets(p.kind, p.key);
            if (mask == 0) {
                return "";
            }
            java.util.ArrayList<String> names = new java.util.ArrayList<>();
            for (int i = 0; i < GovParams.TARGETS.length; i++) {
                if ((mask >> i & 1) != 0) {
                    names.add(GovParams.TARGETS[i]);
                }
            }
            return Json.obj().put("proposalId", p.id).put("kind", p.kind).put("seq", p.seq).put("key", p.key)
                    .put("value", p.full()).put("executedAt", p.executedAt)
                    .raw("targets", Json.strings(names.toArray(new String[0]))).end();
        }

        /** getBandParams: the executed band parameters and the price, each with the time it was executed (0: the initial value). */
        String bandJson() {
            String[] unit = {"6", "6", "6", "0"};
            Json j = Json.obj();
            for (int i = 0; i < 4; i++) {
                j.raw(GovParams.PARAMS[GovParams.BAND0 + i], Json.obj().put("value", java.math.BigDecimal.valueOf(band[i], Integer.parseInt(unit[i])).toPlainString())
                        .put("executedAt", bandAt[i]).end());
            }
            return j.raw("price", Json.obj().put("value", java.math.BigDecimal.valueOf(price, 6).toPlainString())
                    .put("executedAt", priceAt).end()).end();
        }
    }
