//! module: Registry
//! requires: Cert Chan Enc Err Genesis Json Recs Sets
    /**
     * One relayer record (spec §5.8; legacy Relayer without bond, slot, vote tallies, digests and slash reserve). `binds`
     * holds the latest `Bind` of every key the record has had, oldest first (at most 16, 190 B each: signer(20) ‖
     * csReturn(32) ‖ nonce(8) ‖ walletSig(65) ‖ signerSig(65), the last entry the current key; a signerSig of zeros is
     * "" : a csReturn change on the current key carries the walletSig alone). `nonce` is the next Bind or Leave nonce.
     * `seq` is the seq of the last published RelayerStatus; `dirty` marks a change not yet published (always false
     * between calls). `reasons` are the IR bits of the status rules (Task 26): 1 participation, 2 conditions,
     * 4 divergence, 8 orphans, 16 unfounded.
     */
    static final class Relayer implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int BL = 190;
        long id;
        byte[] node;
        byte[] wallet;
        byte[] cs;
        byte[] binds = Recs.EMPTY;
        long nonce;
        String url;
        String api;
        String version;
        int status;
        long seq;
        long appliedAt;
        long exitAt;
        long rejectedAt;
        long voteStart;
        long voteEnd;
        /** When the community vote passed (a VoteOutcome, Task 25); 0 = no outcome recorded. */
        long passedAt;
        /** The voteStart of the VoteOutcome received (once per (relayerId, voteStart)); 0 = none. */
        long outStart;
        /** The last flag seq applied per allowed (source, reason) pair, see Registry.pair. */
        final long[] fseq = new long[5];
        /** The latest csReturn change on the current key (setRelayerReturn): its nonce and walletSig; null = none. The Bind of the key keeps both its signatures. */
        long retNonce;
        byte[] retSig;
        long inactiveSince;
        long divergentSince;
        long exitNonce = -1L;
        long slashId = -1L;
        int reasons;
        boolean inSet;
        boolean dirty;
        /** An applied ConditionsDay listed the id (ever): such an application is never displaced. */
        boolean listed;

        int keys() {
            return binds.length / BL;
        }

        /** The current key (20 bytes). */
        byte[] signer() {
            return Recs.slice(binds, binds.length - BL, 20);
        }
    }

    /**
     * The relayer records, the keys ever registered, the nonce floors and last statuses of the compacted records, the
     * signer sets and the global status counter (spec §5.8; legacy Registry). Records leave only by compact(): the node
     * wallet's last Bind nonce and last published RelayerStatus stay in a row of `floors` (so no signature made for the
     * record passes again and the final status stays readable), the Polygon wallet becomes free, the key never (M1).
     * Keys: `history` holds the keys that entered a signer set (Custody records exactly those, so at most MAX_HISTORY = 2,048
     * in the bridge's life, M1); an application, a cancel or a rejection never consumes it; at most 16 keys per record.
     * `floors` keeps at most MAX_FLOORS = 1,024 rows (the oldest published status is dropped when full).
     */
    static final class Registry implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int APPLIED = 0, ACTIVE = 1, INACTIVE = 2, EXITING = 3, EXITED = 4, SLASHED = 5, REJECTED = 6,
            CANCELLED = 7;
        static final String[] NAMES = {"Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected",
            "Cancelled"};
        static final int R_PARTICIPATION = 1, R_DIVERGENCE = 4;
        static final int MAX = 64;
        static final int MAX_APPLIED = 8;
        static final int MAX_KEYS = 16;
        static final int MAX_HISTORY = 2048;
        static final int MAX_FLOORS = 1024;
        static final long BOOT_LIFE_MS = 30 * 86_400_000L;
        /** An application in Normal with no VoteOutcome lapses 90 days after voteEnd (spec §5.8 `activate`, the safety valve). */
        static final long OUTCOME_GRACE_MS = 90 * 86_400_000L;
        static final int MAX_URL = 200;
        static final int MAX_API = 128;
        static final int MAX_LIST = 100;
        static final long DAY_MS = 86_400_000L;
        static final long APPLY_LOCK_MS = 7 * DAY_MS;
        static final long REJECT_KEEP_MS = 7 * DAY_MS;
        static final long EXIT_MS = 30 * DAY_MS;
        static final long LOST_KEY_MS = 180 * DAY_MS;
        static final long DIVERGENT_MS = 7 * DAY_MS;
        static final long VOTE_MS = 14 * DAY_MS;
        static final long DISPLACE_MS = 3 * DAY_MS;
        /** A floors row: node(32) ‖ nonce(8) ‖ seq(8) ‖ relayerId(8) ‖ status(1) ‖ csReturn(32) ‖ voteStart(8) ‖ voteEnd(8) ‖ reasons(1) ‖ the 5 flag seqs(40). */
        static final int FR = 146;

        final java.util.TreeMap<Long, Relayer> relayers = new java.util.TreeMap<>();
        long nextId;
        /** The global status counter (M6): the last seq published. */
        long statusSeq;
        /** Every signer key ever registered, sorted 20-byte records. */
        byte[] history = Recs.EMPTY;
        byte[] floors = Recs.EMPTY;
        final Sets sets = new Sets();

        // ---- lookups -----------------------------------------------------------------------------

        Relayer byId(long id) {
            return relayers.get(id);
        }

        Relayer byNode(byte[] node) {
            for (Relayer r : relayers.values()) {
                if (java.util.Arrays.equals(r.node, node)) {
                    return r;
                }
            }
            return null;
        }

        int count(int status) {
            int n = 0;
            for (Relayer r : relayers.values()) {
                n += r.status == status ? 1 : 0;
            }
            return n;
        }

        boolean hasSigner(byte[] k) {
            return Recs.find(history, 20, k, 20) >= 0;
        }

        int signerCount() {
            return history.length / 20;
        }

        private void addSigner(byte[] k) {
            history = Recs.insert(history, 20, -Recs.find(history, 20, k, 20) - 1, k);
        }

        /** The Bind nonce an application of this node wallet signs: 0, or what its compacted records used. */
        long applyNonce(byte[] node) {
            int i = Recs.find(floors, FR, node, 32);
            return i < 0 ? 0L : Recs.getLong(floors, i * FR + 32);
        }

        // ---- applying, rotating, the return address ------------------------------------------------

        /** A csReturn that is zero, Registry's own address or (once the genesis is applied) one of the nine (`address`). */
        static boolean reserved(byte[] r, byte[] own, GenesisData g) {
            boolean bad = Enc.isZero(r) || java.util.Arrays.equals(r, own);
            if (g != null) {
                for (byte[] a : new byte[][] {g.bridge, g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds,
                    g.mint, g.rewards}) {
                    bad |= java.util.Arrays.equals(a, r);
                }
            }
            return bad;
        }

        /** True when a live record holds the key in any of its Binds. */
        private boolean liveKey(byte[] k) {
            for (Relayer r : relayers.values()) {
                for (int i = 0; i < r.keys(); i++) {
                    if (Recs.cmp(r.binds, i * Relayer.BL, k, 20) == 0) {
                        return true;
                    }
                }
            }
            return false;
        }

        /**
         * A signer key that may be registered now for a relayer with this Polygon wallet (M1): not the wallet, not
         * a key that was in a set (history) or is in a live record's Binds, not the Polygon wallet of a record.
         */
        private void checkSigner(byte[] signer, byte[] wallet) {
            if (java.util.Arrays.equals(signer, wallet)) {
                throw Err.err("address", "evmSigner is evmWallet");
            }
            if (hasSigner(signer) || liveKey(signer)) {
                throw Err.err("address", "signer key registered before");
            }
            for (Relayer r : relayers.values()) {
                if (java.util.Arrays.equals(r.wallet, signer)) {
                    throw Err.err("address", "signer key is a relayer's evmWallet");
                }
            }
        }

        /**
         * A key enters a signer set (activation or rotation): it joins the history once; the 2,049th distinct key is
         * `limit` and the caller's activation or rotation is refused (the application stays); a held key never counts again.
         */
        void enter(byte[] k) {
            if (!hasSigner(k)) {
                if (signerCount() >= MAX_HISTORY) {
                    throw Err.err("limit", "signer-set keys");
                }
                addSigner(k);
            }
        }

        /**
         * The application a new one displaces on a full list (I-4): the oldest voteStart (then id) among the Applied
         * records 3 days into their vote window, never listed and with no passed outcome; null = none. A record of
         * Bootstrap or AwaitingVault has no voteStart and is never one.
         */
        private Relayer displaceable(long now) {
            Relayer v = null;
            for (Relayer r : relayers.values()) {
                if (r.status == APPLIED && !r.listed && r.passedAt == 0L && r.voteStart > 0L
                        && now >= r.voteStart + DISPLACE_MS && (v == null || r.voteStart < v.voteStart)) {
                    v = r;
                }
            }
            return v;
        }

        /** An applied ConditionsDay lists these ids. */
        void markListed(long[] ids) {
            for (long id : ids) {
                Relayer r = relayers.get(id);
                if (r != null) {
                    r.listed = true;
                }
            }
        }

        /**
         * Every rule of add that needs no signature; changes nothing. Returns the application the caller displaces once
         * the Binds are verified, or null.
         */
        Relayer checkNew(byte[] node, byte[] wallet, byte[] signer, long now) {
            if (byNode(node) != null) {
                throw Err.err("state", "already a relayer");
            }
            int row = Recs.find(floors, FR, node, 32);
            if (row >= 0 && floors[row * FR + 56] == SLASHED) {
                throw Err.err("state", "slashed");
            }
            for (Relayer r : relayers.values()) {
                if (java.util.Arrays.equals(r.wallet, wallet)) {
                    throw Err.err("address", "evmWallet bound to another relayer");
                }
            }
            if (hasSigner(wallet) || liveKey(wallet)) {
                throw Err.err("address", "evmWallet is a registered signer key");
            }
            checkSigner(signer, wallet);
            Relayer out = null;
            if (count(APPLIED) >= MAX_APPLIED) {   // lapsed ones are cancelled by begin before this
                out = displaceable(now);
                if (out == null) {
                    throw Err.err("limit", "applications");
                }
            }
            if (out == null && relayers.size() >= MAX) {
                throw Err.err("limit", "records");
            }
            return out;
        }

        private static byte[] entry(byte[] signer, byte[] cs, long nonce, String walletSig, String signerSig) {
            byte[] e = new byte[Relayer.BL];
            System.arraycopy(signer, 0, e, 0, 20);
            System.arraycopy(cs, 0, e, 20, 32);
            Recs.putLong(e, 52, nonce);
            System.arraycopy(Enc.bytes(walletSig, 65, "signature"), 0, e, 60, 65);
            if (signerSig != null) {
                System.arraycopy(Enc.bytes(signerSig, 65, "signature"), 0, e, 125, 65);
            }
            return e;
        }

        /** A new Applied record (the caller checked checkNew and the Bind); it signed applyNonce(node). Dirty: published. */
        Relayer add(byte[] node, byte[] wallet, byte[] signer, byte[] cs, String url, String api, String version,
                    String walletSig, String signerSig, long now) {
            long n = applyNonce(node);
            Relayer r = new Relayer();
            r.id = nextId++;
            r.node = node;
            r.wallet = wallet;
            r.cs = cs;
            r.binds = entry(signer, cs, n, walletSig, signerSig);
            r.nonce = n + 1;
            r.url = url;
            r.api = api;
            r.version = version;
            r.status = APPLIED;
            r.appliedAt = now;
            r.dirty = true;
            int i = Recs.find(floors, FR, node, 32);
            if (i >= 0) {
                r.reasons = floors[i * FR + 105];                    // a flag still raised stays raised, the seqs are floors
                for (int k = 0; k < 5; k++) {
                    r.fseq[k] = Recs.getLong(floors, i * FR + 106 + 8 * k);
                }
                r.divergentSince = (r.reasons & R_DIVERGENCE) != 0 ? now : 0L;
                floors = Recs.remove(floors, FR, i);
            }
            relayers.put(r.id, r);
            return r;
        }

        /**
         * The rules of rotate; changes nothing. Active or Inactive only (an applicant is in no set and may cancel and
         * reapply). In the latest set, a set carrying the new key must be recordable: with fewer than 2 members the
         * vault would keep the old key (F5). At most 16 keys per record.
         */
        void checkRotate(Relayer r, byte[] signer, long now) {
            if (r.status != ACTIVE && r.status != INACTIVE) {
                throw Err.err("state", "status " + NAMES[r.status]);
            }
            if (sets.inLast(r.node) && memberCount(now) < 2) {
                throw Err.err("state", "no set of 2 members");
            }
            checkSigner(signer, r.wallet);
            if (r.keys() >= MAX_KEYS) {
                throw Err.err("limit", "keys of one record");
            }
            if (signerCount() >= MAX_HISTORY) {
                throw Err.err("limit", "signer-set keys");
            }
        }

        /** The new key's Bind (both signatures, the unchanged csReturn, the record's nonce), which then grows. */
        void rotate(Relayer r, byte[] signer, String walletSig, String signerSig) {
            r.binds = Recs.insert(r.binds, Relayer.BL, r.keys(), entry(signer, r.cs, r.nonce, walletSig, signerSig));
            r.nonce++;
            r.retSig = null;
            enter(signer);
        }

        /**
         * A new csReturn on the current key (walletSig alone, D15): the key's Bind keeps both its signatures (the Bind that
         * bound the key, still verifiable), and the change is kept beside it (nonce and walletSig, `update` of getBind);
         * published.
         */
        void setReturn(Relayer r, byte[] cs, String walletSig) {
            r.retNonce = r.nonce;
            r.retSig = Enc.bytes(walletSig, 65, "signature");
            r.cs = cs;
            r.nonce++;
            r.dirty = true;
        }

        /** leave with an empty signature (§5.8, finding 12): Inactive for at least 180 days. */
        static boolean lostKey(Relayer r, long now) {
            return r.status == INACTIVE && r.inactiveSince > 0 && now >= r.inactiveSince + LOST_KEY_MS;
        }

        /** The rules of leave; changes nothing: Active or Inactive, and the set keeps at least 2 members (F5). */
        void checkLeave(Relayer r, long now) {
            if (r.status != ACTIVE && r.status != INACTIVE) {
                throw Err.err("state", "status " + NAMES[r.status]);
            }
            if (isMember(r, now) && memberCount(now) < 3) {
                throw Err.err("state", "set below 2");
            }
        }

        // ---- status and membership --------------------------------------------------------------------

        /** The status changes (published at the end of the call); inactiveSince is the start of an Inactive spell. */
        void setStatus(Relayer r, int status, long now) {
            if (r.status != status) {
                if (status == INACTIVE) {
                    r.inactiveSince = now;
                } else if (r.status == INACTIVE) {
                    r.inactiveSince = 0L;
                }
                if (status == REJECTED) {
                    r.rejectedAt = now;
                }
                r.status = status;
                r.dirty = true;
            }
        }

        /** In the signer set: Active, or Inactive for divergence alone for less than 7 days (Decision 14). */
        boolean isMember(Relayer r, long now) {
            return r.status == ACTIVE
                    || r.status == INACTIVE && r.reasons == R_DIVERGENCE && now < r.divergentSince + DIVERGENT_MS;
        }

        int memberCount(long now) {
            int n = 0;
            for (Relayer r : relayers.values()) {
                n += isMember(r, now) ? 1 : 0;
            }
            return n;
        }

        /**
         * Records the next set from the members of now (sorted by signer, `freezeFounders` false for nonce 0 only) and
         * returns it; fewer than 2 members record nothing (F5: the last set stays current). A relayer of the previous
         * set that is no member gets this nonce as its exitNonce; a member's is cleared.
         */
        Sets.SetRec record(long now) {
            java.util.TreeMap<String, Relayer> m = new java.util.TreeMap<>();
            for (Relayer r : relayers.values()) {
                if (isMember(r, now)) {
                    m.put(Enc.of(r.signer()), r);
                }
            }
            int n = m.size();
            if (n < 2) {
                return null;
            }
            Members ms = new Members(new String[n], new byte[n][], new String[n]);
            int i = 0;
            for (java.util.Map.Entry<String, Relayer> e : m.entrySet()) {
                ms.signers[i] = e.getKey();
                ms.nodes[i] = e.getValue().node;
                ms.evms[i++] = Enc.of(e.getValue().wallet);
            }
            Sets.SetRec s = sets.add(ms, sets.next() != 0, now);
            for (Relayer r : relayers.values()) {
                if (m.get(Enc.of(r.signer())) == r) {
                    r.inSet = true;
                    r.exitNonce = -1L;
                } else if (r.inSet) {
                    r.inSet = false;
                    r.exitNonce = s.nonce;
                }
            }
            return s;
        }

        /**
         * At the end of a call in Normal: one new set when the membership of now differs from the latest set, or when
         * force (a rotation of a member's key); null when nothing changed or no set of 2 can be recorded.
         */
        Sets.SetRec sync(long now, boolean force) {
            boolean diff = force;
            for (Relayer r : relayers.values()) {
                diff |= r.inSet != isMember(r, now);
            }
            return diff ? record(now) : null;
        }

        /** Forgets every set: AwaitingVault re-records set 0, back in Bootstrap there is none. */
        void resetSets() {
            sets.reset();
            for (Relayer r : relayers.values()) {
                r.inSet = false;
                r.exitNonce = -1L;
            }
        }

        int activeCount() {
            return count(ACTIVE);
        }

        /**
         * activateBootstrap (§5.14 step 4): the founders become Active with their current key as their set-0 key, set 0 is
         * recorded (sorted by signer, freezeFounders false). Each key enters the history (`limit` at the cap).
         */
        void activateFounders(java.util.List<Relayer> founders, long now) {
            for (Relayer r : founders) {
                enter(r.signer());
            }
            for (Relayer r : founders) {
                setStatus(r, ACTIVE, now);
            }
            resetSets();
            if (record(now) == null) {
                throw Err.err("state", "no set 0");
            }
        }

        /** The qualified applicants without a raised flag (restored from a floors row): a flagged applicant never becomes a founder. */
        java.util.List<Relayer> unflagged(java.util.List<Relayer> qualified) {
            java.util.List<Relayer> out = new java.util.ArrayList<>();
            for (Relayer r : qualified) {
                if (r.reasons == 0) {
                    out.add(r);
                }
            }
            return out;
        }

        /**
         * leave in AwaitingVault (N7), after the Leave signature: an Active founder becomes Exiting; no vault holds a set
         * yet, so set 0 is the founders left: with at least 3 it is recorded again (nonce 0), with fewer the remaining
         * founders become applicants again and no set exists. True when back to Bootstrap.
         */
        boolean leaveAwaiting(Relayer r, long now) {
            r.exitAt = now;
            setStatus(r, EXITING, now);
            resetSets();
            if (activeCount() >= 3 && record(now) != null) {
                return false;
            }
            for (Relayer x : relayers.values()) {
                if (x.status == ACTIVE || x.status == INACTIVE) {
                    setStatus(x, APPLIED, now);
                }
            }
            return true;
        }

        /**
         * The index of a flag pair allowed by revision 9.6 (plan Decision 5): Token (source 1) reason 16, Mint (9) 8, Attest
         * (5) 2, Tally (6) 4 and Rewards (10) 1 (revision 9.9: the participation flag moved from Tally); -1 for any other pair.
         */
        static int pair(int source, int reason) {
            return source == 1 && reason == 16 ? 0 : source == 9 && reason == 8 ? 1 : source == 5 && reason == 2 ? 2
                    : source == 10 && reason == 1 ? 3 : source == 6 && reason == 4 ? 4 : -1;
        }

        /** The channel window (flags.token, attest, tally, mint, rewards) of a source. */
        static int window(int source) {
            return source == 1 ? 0 : source == 5 ? 1 : source == 6 ? 2 : source == 10 ? 4 : 3;
        }

        /** A record a flag can be applied to: Active or Inactive. */
        static boolean flaggable(Relayer r) {
            return r.status == ACTIVE || r.status == INACTIVE;
        }

        /** Sets or clears a reason bit; divergentSince starts when the divergence bit turns on and clears with it. */
        void setFlag(Relayer r, int reason, boolean on, long now) {
            boolean was = (r.reasons & reason) != 0;
            r.reasons = on ? r.reasons | reason : r.reasons & ~reason;
            if (reason == R_DIVERGENCE && on != was) {
                r.divergentSince = on ? now : 0L;
            }
            refresh(r, now);
        }

        /**
         * The status rules (§5.8): Inactive while a reason is set, Active again once none is left; a participation-only
         * reason on an Active relayer waits while fewer than max(3, T) would stay Active (never refused, never lost: the
         * bit stays and updateStatus applies it later). True when the status changed.
         */
        boolean refresh(Relayer r, long now) {
            if (!flaggable(r)) {
                return false;
            }
            int want = r.reasons == 0 ? ACTIVE : INACTIVE;
            Sets.SetRec s = sets.last();
            if (want == INACTIVE && r.status == ACTIVE && r.reasons == R_PARTICIPATION
                    && activeCount() - 1 < Math.max(3, Cert.threshold(s == null ? 0 : s.size()))) {
                want = ACTIVE;
            }
            if (want == r.status) {
                return false;
            }
            setStatus(r, want, now);
            return true;
        }

        /** updateStatus: refreshes r, then up to MAX_REFRESH = 16 other records in id order; the number refreshed. */
        int refreshAll(Relayer r, long now) {
            int n = refresh(r, now) ? 1 : 0;
            for (Relayer x : relayers.values()) {
                if (x != r && n < 16 && refresh(x, now)) {
                    n++;
                }
            }
            return n;
        }

        /**
         * A Slashed certificate applies to the record of its node wallet, terminal: a record that is or was a member (Active,
         * Inactive, Exiting, Exited) when it holds the key; an application (Applied, Rejected, Cancelled) whatever its keys,
         * since it is a new life of a wallet whose slashed life is compacted (as rowSlash marks a wallet with no record).
         */
        boolean slash(Relayer r, byte[] signer, long id, long now) {
            boolean held = r.status == APPLIED || r.status > SLASHED;
            for (int i = 0; i < r.keys(); i++) {
                held |= Recs.cmp(r.binds, i * Relayer.BL, signer, 20) == 0;
            }
            if (!held || r.status == SLASHED) {
                return false;
            }
            r.slashId = id;
            setStatus(r, SLASHED, now);
            return true;
        }

        // ---- publication and compaction ----------------------------------------------------------------

        private static String statusText(long seq, long id, byte[] node, int status, byte[] cs, long vs, long ve) {
            return seq + "|" + id + "|" + Enc.of(node) + "|" + status + "|" + Enc.of(cs) + "|" + vs + "|" + ve;
        }

        /**
         * Publishes every changed record as one RelayerStatus with the next value of the global counter (M6), in id
         * order, and adds it to the `statuses` source end (key nodeWallet:seq, hashStruct(RelayerStatus)).
         */
        void flush(byte[] bridge, Chan end) {
            for (Relayer r : relayers.values()) {
                if (r.dirty) {
                    r.dirty = false;
                    r.seq = ++statusSeq;
                    Cert c = Cert.parse("RelayerStatus", statusText(r.seq, r.id, r.node, r.status, r.cs, r.voteStart,
                            r.voteEnd), "", bridge);
                    end.add(Cert.key(c), Cert.hashStruct(c));
                }
            }
        }

        /**
         * The floors row dropped when the table is full: the oldest published status among the rows that hold no flag seq,
         * then among those with a seq floor but no raised flag; -1 when every row holds a raised flag (never dropped).
         */
        private int evictable() {
            int best = -1;
            boolean bestClean = false;
            for (int j = 0; j < floors.length / FR; j++) {
                if (floors[j * FR + 105] != 0 || floors[j * FR + 56] == SLASHED) {
                    continue;
                }
                boolean clean = true;
                for (int k = 0; k < 5; k++) {
                    clean &= Recs.getLong(floors, j * FR + 106 + 8 * k) == 0L;
                }
                if (best < 0 || clean && !bestClean
                        || clean == bestClean && Recs.getLong(floors, j * FR + 40) < Recs.getLong(floors, best * FR + 40)) {
                    best = j;
                    bestClean = clean;
                }
            }
            return best;
        }

        /** A Slashed certificate for a compacted record: its floors row keeps SLASHED (never evicted, a reapply is refused). */
        boolean rowSlash(byte[] node) {
            int i = Recs.find(floors, FR, node, 32);
            if (i < 0) {
                return false;
            }
            floors[i * FR + 56] = (byte) SLASHED;
            return true;
        }

        /**
         * A flag for a node wallet with no record: applied to its floors row (the seq floor and the bit) when its seq is
         * greater; false when it is not (or there is no row: an unknown wallet).
         */
        boolean rowFlag(byte[] node, int p, int reason, long seq, boolean on) {
            int i = Recs.find(floors, FR, node, 32);
            if (i < 0 || seq <= Recs.getLong(floors, i * FR + 106 + 8 * p)) {
                return false;
            }
            Recs.putLong(floors, i * FR + 106 + 8 * p, seq);
            floors[i * FR + 105] = (byte) (on ? floors[i * FR + 105] | reason : floors[i * FR + 105] & ~reason);
            return true;
        }

        /** Removes a record, keeping its node wallet's nonce floor and last published status (a row of `floors`). */
        boolean compact(Relayer r) {
            byte[] row = new byte[FR];
            System.arraycopy(r.node, 0, row, 0, 32);
            Recs.putLong(row, 32, r.nonce);
            Recs.putLong(row, 40, r.seq);
            Recs.putLong(row, 48, r.id);
            row[56] = (byte) r.status;
            System.arraycopy(r.cs, 0, row, 57, 32);
            Recs.putLong(row, 89, r.voteStart);
            Recs.putLong(row, 97, r.voteEnd);
            row[105] = (byte) r.reasons;
            for (int k = 0; k < 5; k++) {
                Recs.putLong(row, 106 + 8 * k, r.fseq[k]);
            }
            int i = Recs.find(floors, FR, r.node, 32);
            if (i < 0 && floors.length / FR >= MAX_FLOORS) {
                int old = evictable();
                if (old < 0) {
                    if (r.reasons != 0) {
                        return false;                   // a raised flag is never lost: the record stays in the table
                    }
                    relayers.remove(r.id);              // no row can go: this one carries nothing to keep, it is not recorded
                    return true;
                }
                floors = Recs.remove(floors, FR, old);
                i = Recs.find(floors, FR, r.node, 32);
            }
            floors = i >= 0 ? Recs.insert(Recs.remove(floors, FR, i), FR, i, row) : Recs.insert(floors, FR, -i - 1, row);
            relayers.remove(r.id);
            return true;
        }

        /**
         * Frees one slot of a full table for the application of `keep`: the first victim (in the order of victim) that can be
         * compacted, at most MAX tries; a record that cannot (the floors table is full of raised rows) is skipped.
         */
        boolean makeRoom(long now, byte[] keep) {
            java.util.Set<Long> tried = new java.util.HashSet<>();
            for (int i = 0; i < MAX; i++) {
                Relayer v = victim(now, tried);
                if (v == null) {
                    return false;
                }
                if (!java.util.Arrays.equals(v.node, keep) && compact(v)) {
                    return true;
                }
                tried.add(v.id);
            }
            return false;
        }

        /** After the publication: the Cancelled and Exited records leave the table at once. */
        void compactDone() {
            for (Relayer r : new java.util.ArrayList<>(relayers.values())) {
                if (r.status == CANCELLED || r.status == EXITED) {
                    compact(r);                  // false: it stays in the table and is retried on the next call
                }
            }
        }

        /**
         * The Rejected record a new application on a full table evicts: the oldest (rejectedAt, then id) of those kept for
         * 7 days; with none, the oldest Rejected record already published (so a table full of fresh Rejected records never
         * blocks an application; SPEC-AMEND T38). Never an Applied, Active, Inactive, Exiting or Slashed record.
         */
        Relayer victim(long now) {
            return victim(now, java.util.Collections.<Long>emptySet());
        }

        Relayer victim(long now, java.util.Set<Long> tried) {
            Relayer aged = null;
            Relayer any = null;
            for (Relayer r : relayers.values()) {
                if (r.status != REJECTED || r.dirty || tried.contains(r.id)) {
                    continue;
                }
                if (any == null || r.rejectedAt < any.rejectedAt) {
                    any = r;
                }
                if (now >= r.rejectedAt + REJECT_KEEP_MS && (aged == null || r.rejectedAt < aged.rejectedAt)) {
                    aged = r;
                }
            }
            return aged != null ? aged : any;
        }

        /**
         * The first Applied record past its lifetime, or null (spec §5.8 `activate`): with a recorded outcome, passedAt + 90
         * days; in Normal with none, voteEnd + 90 days; in Bootstrap 30 days after applying (SPEC-AMEND T38). A failed
         * outcome rejects at once (Task 25).
         */
        Relayer dueLapse(long now) {
            for (Relayer r : relayers.values()) {
                if (r.status == APPLIED
                        && now >= (r.passedAt != 0 ? r.passedAt + OUTCOME_GRACE_MS
                            : r.voteEnd != 0 ? r.voteEnd + OUTCOME_GRACE_MS : r.appliedAt + BOOT_LIFE_MS)) {
                    return r;
                }
            }
            return null;
        }

        /** The first Exiting record 30 days past its exit, or null (the lazy Exited step). */
        Relayer dueExit(long now) {
            for (Relayer r : relayers.values()) {
                if (r.status == EXITING && now >= r.exitAt + EXIT_MS) {
                    return r;
                }
            }
            return null;
        }

        // ---- getters ---------------------------------------------------------------------------------------

        /** getRelayer: one record ("" when none), the legacy keys that remain, with inactiveSince. */
        String json(Relayer r) {
            return Json.obj().put("id", r.id).put("nodeWallet", Enc.encode(r.node)).put("evmWallet", Enc.of(r.wallet))
                    .put("evmSigner", Enc.of(r.signer())).put("csReturn", Enc.encode(r.cs)).put("signatureUrl", r.url)
                    .put("nodeApi", r.api).put("status", NAMES[r.status]).put("appliedAt", r.appliedAt)
                    .put("bindNonce", r.nonce).put("inactiveReasons", r.reasons).put("version", r.version)
                    .put("exitAt", r.exitAt).put("exitNonce", r.exitNonce).put("voteStart", r.voteStart)
                    .put("voteEnd", r.voteEnd).put("inactiveSince", r.inactiveSince).put("keys", r.keys())
                    .put("slashId", r.slashId).put("listed", r.listed ? 1 : 0).end();
        }

        /** getRelayers: the records by id, at most 100. */
        String jsonAll() {
            StringBuilder b = new StringBuilder("[");
            int n = 0;
            for (Relayer r : relayers.values()) {
                if (n++ == MAX_LIST) {
                    break;
                }
                b.append(n == 1 ? "" : ",").append(json(r));
            }
            return b.append(']').toString();
        }

        /** getBind: the latest Bind of key keyIndex of record id, "" when there is none. */
        String bindJson(Relayer r, int k) {
            if (r == null || k < 0 || k >= r.keys()) {
                return "";
            }
            int o = k * Relayer.BL;
            byte[] b = r.binds;
            boolean one = false;
            for (int i = 125; i < 190; i++) {
                one |= b[o + i] != 0;
            }
            return Json.obj().put("nodeWallet", Enc.encode(r.node)).put("evmWallet", Enc.of(r.wallet))
                    .put("evmSigner", Enc.of(Recs.slice(b, o, 20))).put("csReturn", Enc.encode(Recs.slice(b, o + 20, 32)))
                    .put("nonce", Recs.getLong(b, o + 52)).put("walletSig", Enc.of(Recs.slice(b, o + 60, 65)))
                    .put("signerSig", one ? Enc.of(Recs.slice(b, o + 125, 65)) : "")
                    .raw("update", r.retSig == null || k != r.keys() - 1 ? "null"
                        : Json.obj().put("csReturn", Enc.encode(r.cs)).put("nonce", r.retNonce)
                            .put("walletSig", Enc.of(r.retSig)).end()).end();
        }

        /**
         * getRelayerStatus: the RelayerStatus fields after bridge, in catalogue order, of the last status published for
         * the node wallet (its record, or the row a compacted record left); "" when none.
         */
        String statusJson(byte[] node) {
            Relayer r = byNode(node);
            long seq;
            long id;
            int st;
            byte[] cs;
            long vs;
            long ve;
            if (r != null) {
                seq = r.seq;
                id = r.id;
                st = r.status;
                cs = r.cs;
                vs = r.voteStart;
                ve = r.voteEnd;
            } else {
                int i = Recs.find(floors, FR, node, 32);
                if (i < 0) {
                    return "";
                }
                byte[] f = floors;
                int o = i * FR;
                seq = Recs.getLong(f, o + 40);
                id = Recs.getLong(f, o + 48);
                st = f[o + 56];
                cs = Recs.slice(f, o + 57, 32);
                vs = Recs.getLong(f, o + 89);
                ve = Recs.getLong(f, o + 97);
            }
            return Json.obj().put("seq", seq).put("relayerId", id).put("nodeWallet", Enc.encode(node)).put("status", st)
                    .put("csReturn", Enc.encode(cs)).put("voteStart", vs).put("voteEnd", ve).end();
        }
    }
