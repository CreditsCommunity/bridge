//! module: Bonds
//! requires: Amt Cert Enc Err Recs VaultView
//! consts: BOND_INITIAL BOND_MIN_PAYMENT
    /**
     * A bound bond (spec §5.6.1 `bonds`, §5.6.3): one life of a node wallet. Its Polygon wallet, csReturn, the
     * Bind nonces (the highest applied, the first of this life, the current key's and the csReturn's), bondCs
     * (10^-6 CS units), the RelayerStatus mirror (locked bonds only), the lock (inert until locked, revision 9.7),
     * membership in Bonds' copy (exitNonce, exitAt, removedFromVaultAt; the key the copy lists and since when),
     * the leave, the applied BondClear, the excess release and the slash. Times in ms, 0 = not set; exitNonce,
     * clearedExit and slashId -1 = none.
     */
    static final class Bond implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        byte[] node;
        String evm;
        byte[] ret;
        long cs;
        long bindNonce;
        long startNonce;
        long keyNonce;
        long retNonce;
        String signer;
        int keys;
        int life;
        int status = -1;
        long statusAt;
        boolean locked;
        long lockedAt;
        boolean member;
        boolean everMember;
        /** Its node wallet or any key of this life was in an applied copy (genesis or SignerSet): its keys stay (M1). */
        boolean listed;
        long leftAt;
        long exitNonce = -1;
        long exitAt;
        long removedAt;
        long clearedExit = -1;
        long excessAt;
        long slashId = -1;
        String setKey;
        long setKeyAt;
        /** When bindBond made this life (the bond-table eviction order, owner ruling 2026-12-13). */
        long boundAt;

        /** CS held and not slashed: a bond that can be slashed or released. */
        boolean held() {
            return cs > 0 && slashId < 0;
        }
    }

    /**
     * Bond deposits, bound bonds, signer keys and the per-wallet table (spec §5.6.1, §5.6.3; legacy CsBook
     * bonds, Relayer bond fields, Payable `bond`). Packed sorted records (Recs):
     * - deposits: node32 ‖ units(8) ‖ at(8), at most 64;
     * - keys: evm20 ‖ node32 ‖ from(8) ‖ until(8) ‖ life(4), at most 2,048; a key bound here is never bound
     *   again (M1), until is the time it stopped being its bond's current key (0: current);
     * - wallets: node32 ‖ statusSeq(8) ‖ nextNonce(8) ‖ lives(4) ‖ slashed(1), at most 2,048, kept after the bond
     *   record is compacted (N7): the last applied RelayerStatus seq, the lowest Bind or Leave nonce not yet
     *   seen (M5), the number of bond lives and whether Bonds ever slashed the wallet (M7). A record is freed with
     *   the last key of its wallet when the life removed was never locked nor listed, the wallet was never slashed and
     *   its statusSeq is not above statusFloor; with a higher one the record keeps the seq alone (drop, free). On a full
     *   table a row with a statusSeq alone is evicted, its seq kept in statusFloor (evictable, I-1 of the I-4 review).
     */
    static final class Bonds implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int DEP = 48;
        static final int KEY = 72;
        static final int WAL = 53;
        static final int MAX_DEPOSITS = 64;
        static final int MAX_BONDS = 64;
        static final int MAX_KEYS = 2048;
        static final int MAX_WALLETS = 2048;
        static final int MAX_KEYS_PER_BOND = 16;
        static final long STALE_MS = 7L * 86_400_000L;
        static final long UNIT = 1_000_000L;
        byte[] deps = Recs.EMPTY;
        byte[] keys = Recs.EMPTY;
        byte[] wallets = Recs.EMPTY;
        /**
         * The highest statusSeq ever evicted from wallets: what a wallet with no row answers and a new row starts at, so
         * no old status of an evicted wallet applies again, on a new bond either (N7). Two facts bound what that costs.
         * Only status-only rows are evicted, lowest statusSeq first, so the floor stays about as many statuses behind
         * the newest one as there are status-only rows (nearly the whole table, unless locked rows fill it: the distance
         * shrinks as they do). A status at or below the floor of a wallet with no row is counted and not applied, also
         * once that wallet has bound (its row starts at the floor). So a bonded wallet misses a status only if it is that
         * late. The bond is not lost then: leaveBond (the Polygon wallet's Leave signature) starts the exit, as does a
         * newer status from Registry only if it is itself a leaving one, and the 180-day valve releases only a bond that
         * was never a member's.
         */
        long statusFloor;
        /** Node wallet (0x + 64 hex) -> its bond. */
        final java.util.TreeMap<String, Bond> bonds = new java.util.TreeMap<>();
        long bondAmount = BOND_INITIAL * UNIT;

        Bond bond(byte[] node) {
            return bonds.get(Enc.of(node));
        }

        /** The deposit units of wallet w, or -1. */
        long deposit(byte[] w) {
            int i = Recs.find(deps, DEP, w, 32);
            return i < 0 ? -1 : Recs.getLong(deps, i * DEP + 32);
        }

        long depositTotal() {
            long s = 0;
            for (int i = 0; i < deps.length / DEP; i++) {
                s += Recs.getLong(deps, i * DEP + 32);
            }
            return s;
        }

        long bondTotal() {
            long s = 0;
            for (Bond b : bonds.values()) {
                s += b.cs;
            }
            return s;
        }

        /**
         * bondAmount becomes u (a `bond` decision): a lowering gives every held bond above u its excess from now + EXIT_MS,
         * every time (a second lowering starts the wait anew, so it never releases at once).
         */
        void amount(long u, long now) {
            for (Bond b : bonds.values()) {
                if (u < bondAmount && b.held() && b.cs > u) {
                    b.excessAt = now + EXIT_MS;
                }
            }
            bondAmount = u;
        }

        /**
         * A `bond` payment of units by w at now (§5.6.3 item 1): a wallet with a bound bond pays none (`state`);
         * each payment at least BOND_MIN_PAYMENT CS and the total at most bondAmount (`bond`). A new depositor
         * on a full table evicts the stalest deposit, its last payment at least 7 days old, of a wallet with no
         * bound bond: its record (node32 ‖ units ‖ at) is returned for the caller to emit to that wallet in the
         * same call; with none, a depositor that pays the whole bondAmount at once evicts the smallest deposit below
         * it, whatever its age (64 young part deposits keep no bond out); none: `limit`. Every check comes before any change.
         */
        byte[] pay(byte[] w, long units, long now) {
            if (bond(w) != null) {
                throw Err.err("state", "bound");
            }
            long old = deposit(w);
            if (units < BOND_MIN_PAYMENT * UNIT || Math.max(old, 0) + units > bondAmount) {
                throw Err.err("bond", "payment");
            }
            byte[] evicted = null;
            if (old < 0 && deps.length / DEP >= MAX_DEPOSITS) {
                int pick = -1;
                // by `at` (offset 40) the stalest of 7 days; with none, for a whole bond, by units (32) the smallest below it
                for (int o = 40; pick < 0 && o >= (units == bondAmount ? 32 : 40); o -= 8) {
                    for (int i = 0; i < deps.length / DEP; i++) {
                        long x = Recs.getLong(deps, i * DEP + o);
                        if ((o == 40 ? now >= x + STALE_MS : x < units) && bond(Recs.slice(deps, i * DEP, 32)) == null
                                && (pick < 0 || x < Recs.getLong(deps, pick * DEP + o))) {
                            pick = i;
                        }
                    }
                }
                if (pick < 0) {
                    throw Err.err("limit", "deposits");
                }
                evicted = Recs.slice(deps, pick * DEP, DEP);
                deps = Recs.remove(deps, DEP, pick);
            }
            int i = Recs.find(deps, DEP, w, 32);
            if (i < 0) {
                i = -i - 1;
                deps = Recs.insert(deps, DEP, i, Recs.rec(DEP, w));
            }
            Recs.putLong(deps, i * DEP + 32, Math.max(old, 0) + units);
            Recs.putLong(deps, i * DEP + 40, now);
            return evicted;
        }

        /** Takes w's whole deposit out, at any time (`bond` when none). */
        long take(byte[] w) {
            int i = Recs.find(deps, DEP, w, 32);
            if (i < 0) {
                throw Err.err("bond", "no deposit");
            }
            long u = Recs.getLong(deps, i * DEP + 32);
            deps = Recs.remove(deps, DEP, i);
            return u;
        }

        // ---- wallets ----

        /**
         * The row a full table gives up (I-1): the lowest statusSeq among the rows that hold nothing else (nonce floor,
         * lives and slashed mark all 0, so the wallet never bound); -1 when every row holds more.
         */
        private int evictable() {
            int pick = -1;
            long low = Long.MAX_VALUE;
            for (int o = 0; o < wallets.length; o += WAL) {
                long seq = Recs.getLong(wallets, o + 32);
                if (seq < low && Recs.getLong(wallets, o + 40) == 0 && Recs.getInt(wallets, o + 48) == 0
                        && wallets[o + 52] == 0) {
                    pick = o / WAL;
                    low = seq;
                }
            }
            return pick;
        }

        /**
         * The wallet record of node; -1 when there is none and create is not set. A new one starts at statusFloor; on a
         * full table it takes the place of evictable(), else `limit`.
         */
        int wallet(byte[] node, boolean create) {
            int i = Recs.find(wallets, WAL, node, 32);
            if (i >= 0 || !create) {
                return i < 0 ? -1 : i;
            }
            walletRoom(node);
            if (wallets.length / WAL >= MAX_WALLETS) {
                int old = evictable();
                statusFloor = Math.max(statusFloor, Recs.getLong(wallets, old * WAL + 32));
                wallets = Recs.remove(wallets, WAL, old);
                i = Recs.find(wallets, WAL, node, 32);
            }
            byte[] r = Recs.rec(WAL, node);
            Recs.putLong(r, 32, statusFloor);
            wallets = Recs.insert(wallets, WAL, -i - 1, r);
            return -i - 1;
        }

        /** `limit` when node has no wallet record and the full table has no row to give up: checked before any change. */
        void walletRoom(byte[] node) {
            if (wallets.length / WAL >= MAX_WALLETS && Recs.find(wallets, WAL, node, 32) < 0 && evictable() < 0) {
                throw Err.err("limit", "wallets");
            }
        }

        /** The last applied RelayerStatus seq of node; statusFloor with no record. */
        long statusSeq(byte[] node) {
            int i = wallet(node, false);
            return i < 0 ? statusFloor : Recs.getLong(wallets, i * WAL + 32);
        }

        void setStatusSeq(byte[] node, long seq) {
            int i = wallet(node, true);                             // first: it may replace the wallets array
            Recs.putLong(wallets, i * WAL + 32, seq);
        }

        /** The lowest Bind or Leave nonce node has not used yet (M5). */
        long nextNonce(byte[] node) {
            int i = wallet(node, false);
            return i < 0 ? 0 : Recs.getLong(wallets, i * WAL + 40);
        }

        void seen(byte[] node, long nonce) {
            int o = wallet(node, true) * WAL + 40;
            if (nonce >= Recs.getLong(wallets, o)) {
                Recs.putLong(wallets, o, nonce + 1);
            }
        }

        /** Marks node slashed (M7: none of its keys counts again but for SignerSet). */
        void markSlashed(byte[] node) {
            int i = wallet(node, true);
            wallets[i * WAL + 52] = 1;
        }

        /** Whether Bonds ever slashed node (M7). */
        boolean slashed(byte[] node) {
            int i = wallet(node, false);
            return i >= 0 && wallets[i * WAL + 52] != 0;
        }

        // ---- keys ----

        private int keyIndex(String evm) {
            return Recs.find(keys, KEY, Enc.evm20(evm), 20);
        }

        /**
         * The bond whose current life the key evm is bound to (its node wallet's bond record and key life == b.life),
         * or null: a key of an earlier life never reaches a later bond (Task 13 carry).
         */
        Bond current(String evm) {
            int i = keyIndex(evm);
            Bond b = i < 0 ? null : bond(Recs.slice(keys, i * KEY + 20, 32));
            return b != null && Recs.getInt(keys, i * KEY + 68) == b.life ? b : null;
        }

        /** The node wallet a key is bound to, or null. */
        byte[] keyNode(String evm) {
            int i = Recs.find(keys, KEY, Enc.bytes(evm, 20, "mismatch"), 20);
            return i < 0 ? null : Recs.slice(keys, i * KEY + 20, 32);
        }

        /** Binds key evm to b (`limit` at 16 keys for the record or a full table), valid from now. */
        private void addKey(Bond b, String evm, long now, boolean current) {
            if (b.keys >= MAX_KEYS_PER_BOND || keys.length / KEY >= MAX_KEYS) {
                throw Err.err("limit", "keys");
            }
            byte[] r = Recs.rec(KEY, Enc.evm20(evm));
            System.arraycopy(b.node, 0, r, 20, 32);
            Recs.putLong(r, 52, now);
            Recs.putLong(r, 60, current ? 0 : now);
            Recs.putInt(r, 68, b.life);
            keys = Recs.insert(keys, KEY, -keyIndex(evm) - 1, r);
            b.keys++;
        }

        /**
         * The idle bond a bindBond on a full table evicts (owner ruling 2026-12-13, SPEC-AMEND §5.6.3): the one bound
         * earliest among the bonds never listed in an applied copy and not slashed that are (i) inert and bound at
         * least 7 days ago, or (ii) locked and already withdrawable by their owner as an applicant's (7 days after
         * Rejected or Cancelled, or 180 days after the lock); null when none. Bonds of current or past members are
         * listed, so never idle.
         */
        Bond idle(long now) {
            Bond pick = null;
            for (Bond b : bonds.values()) {
                if (!b.listed && b.slashId < 0 && (b.locked ? (b.status == RS_REJECTED || b.status == RS_CANCELLED)
                        && now >= b.statusAt + APPLICANT_MS || now >= b.lockedAt + VALVE_MS : now >= b.boundAt + APPLICANT_MS)
                        && (pick == null || b.boundAt < pick.boundAt)) {
                    pick = b;
                }
            }
            return pick;
        }

        /**
         * bindBond's record (§5.6.3 item 2): no bond bound for node (`state`), nonce not below the lowest unseen
         * (`state`), evmSigner never bound (`state`, M1), a deposit of exactly bondAmount (`bond`), room for the
         * record: on a full table the idle bond ev (idle(now)) is evicted, none `limit`. The deposit becomes bondCs.
         * The signatures are the caller's check, the emission of ev's CS to its node wallet the caller's too.
         */
        Bond bind(byte[] node, String evm, String signer, byte[] ret, long nonce, long now, Bond ev) {
            if (bond(node) != null || nonce < nextNonce(node) || keyIndex(signer) >= 0) {
                throw Err.err("state", "bind");
            }
            if (deposit(node) != bondAmount) {
                throw Err.err("bond", "deposit");
            }
            if (bonds.size() >= MAX_BONDS && ev == null) {
                throw Err.err("limit", "bonds");
            }
            if (keys.length / KEY >= MAX_KEYS) {
                throw Err.err("limit", "keys");
            }
            walletRoom(node);
            if (ev != null) {
                drop(ev);
            }
            int w = wallet(node, true);
            Bond b = new Bond();
            b.node = node;
            b.evm = Enc.evm(evm);
            b.ret = ret;
            b.signer = signer;
            b.bindNonce = nonce;
            b.startNonce = nonce;
            b.keyNonce = nonce;
            b.retNonce = nonce;
            b.boundAt = now;
            b.life = Recs.getInt(wallets, w * WAL + 48);
            Recs.putInt(wallets, w * WAL + 48, b.life + 1);
            addKey(b, signer, now, true);
            b.cs = take(node);
            seen(node, nonce);
            bonds.put(Enc.of(node), b);
            return b;
        }

        /**
         * A later Bind of b's evmWallet (bindUpdate, §5.6.3 item 2), in any order: nonce below the life's first
         * (`state`); a key never seen is bound (`limit` at 16 per record or a full table) and becomes the current
         * key when its nonce is above the current key's; a key bound to another wallet or life `state` (M1);
         * csReturn changes only from a nonce above the last applied for it, and only when ownRet (the node wallet's own
         * call: a third party only records keys). Nothing new: `done`.
         */
        void update(Bond b, String signer, byte[] ret, long nonce, long now, boolean ownRet) {
            if (nonce < b.startNonce) {
                throw Err.err("state", "nonce");
            }
            boolean changed = false;
            int k = keyIndex(signer);
            if (k < 0) {
                if (b.keys >= MAX_KEYS_PER_BOND || keys.length / KEY >= MAX_KEYS) {
                    throw Err.err("limit", "keys");
                }
                boolean cur = nonce > b.keyNonce;
                if (cur) {
                    Recs.putLong(keys, keyIndex(b.signer) * KEY + 60, now);
                }
                addKey(b, signer, now, cur);
                if (cur) {
                    b.signer = signer;
                    b.keyNonce = nonce;
                }
                changed = true;
            } else if (Recs.cmp(keys, k * KEY + 20, b.node, 32) != 0 || Recs.getInt(keys, k * KEY + 68) != b.life) {
                throw Err.err("state", "key bound");
            }
            if (ownRet && nonce > b.retNonce) {
                b.ret = ret;
                b.retNonce = nonce;
                changed = true;
            }
            if (!changed) {
                throw Err.err("done", "bind");
            }
            b.bindNonce = Math.max(b.bindNonce, nonce);
            seen(b.node, nonce);
        }

        /**
         * Frees the keys of a removed bond that was never listed nor slashed, locked or not (security review of Task 12,
         * final review I-1; drop checks !listed && slashId < 0). Safe: neither its node wallet nor any of its keys was
         * ever in an applied copy, so no certificate ever counted its keys (and FalseClaim and slashUnbound refuse an
         * inert bond without recording anything); a freed key can be bound again only with its own
         * signature and by the node wallet's own call. Without this a depositor could fill the 2,048 keys for good by
         * binding and withdrawing inert bonds. Keys of a listed or slashed bond stay forever (M1).
         *
         * When no key of that wallet is left, the life was never locked (a locked life keeps its record: its nonce floor,
         * M5, guards the wallet against a replayed Leave; its keys are freed since the final review, I-1) and the wallet
         * was never slashed, the record keeps nothing but a status (Task 14, table stuffing 1a; revision 9.11): it goes
         * when its statusSeq says no more than statusFloor, else its nonce floor and lives are cleared so that evictable()
         * may take it (one refundable bond recycled through 2,048 wallets must not fill the table). The nonce floor
         * (M5) is safe to lose: a later life starts only by the node wallet's own bindBond, which sets the floor above
         * its first nonce, and bindUpdate and leaveBond refuse nonces below it; an old Bind or Leave reaches a later
         * life only if the node wallet itself binds again with a nonce not above it, and then touches only that wallet's
         * own bond. lives may restart at 0: no key record of the wallet is left to share a life number.
         */
        void free(Bond b) {
            boolean kept = false;
            for (int i = keys.length / KEY - 1; i >= 0; i--) {
                if (Recs.cmp(keys, i * KEY + 20, b.node, 32) == 0) {
                    if (Recs.getInt(keys, i * KEY + 68) == b.life) {
                        keys = Recs.remove(keys, KEY, i);
                    } else {
                        kept = true;
                    }
                }
            }
            int w = wallet(b.node, false);
            if (!kept && !b.locked && w >= 0 && wallets[w * WAL + 52] == 0) {
                if (Recs.getLong(wallets, w * WAL + 32) <= statusFloor) {
                    wallets = Recs.remove(wallets, WAL, w);
                } else {
                    java.util.Arrays.fill(wallets, w * WAL + 40, w * WAL + 52, (byte) 0);     // nonce floor and lives
                }
            }
        }

        /**
         * Removes b's record (withdrawn, evicted or settled); a bond never listed and never slashed frees its keys
         * (free), locked or not (final review I-1: one free lockBond call must not make a life's keys permanent).
         */
        void drop(Bond b) {
            bonds.remove(Enc.of(b.node));
            if (!b.listed && b.slashId < 0) {
                free(b);
            }
        }

        /**
         * C-2: the ex-members whose bond is still at stake at now, from Bonds' own records: locked, not in the copy now,
         * and either held and not yet cleared for the current exit (a BondClear drains it, and a BondClear needs two
         * thirds of the plain N, never this bar), or slashed and still contestable: inside the 30 days of the appeal
         * window, or appealed and not upheld (`returnSlash` drains it 60 days after the appeal, with no decision). A
         * slash nobody appealed, or one upheld, stops counting: otherwise slashed ex-members whose payout decisions
         * need this very bar could deadlock it. Released or withdrawn bonds have no record.
         */
        int atStake(long now) {
            int k = 0;
            for (Bond b : bonds.values()) {
                if (!b.locked || !b.everMember || b.member) {
                    continue;
                }
                int o = slashAt(b.slashId);
                if (b.slashId < 0 ? b.cs > 0 && b.clearedExit != b.exitNonce
                        : o >= 0 && (appealed(o) || appealAt(o) == 0 && now < Recs.getLong(slashes, o + 60) + VAULT_MS)) {
                    k++;
                }
            }
            return k;
        }

        // ---- the copy (§5.3, §5.6.3 items 3 and 6, §5.14 step 6) ----

        /**
         * The genesis hook (Genesis.Bonds, spec 9.8 §5.14 step 6, review N-1): every member of set 0 has a bond of
         * at least bondAmount, held, bound in Bonds with its set-0 key in its current life (`bond` otherwise);
         * only the bonds of the members whose bit is set in signed (the signatures Bonds recovered) are locked.
         */
        void lockSet0(Members set0, long signed, long now) {
            Bond[] bs = new Bond[set0.nodes.length];
            for (int i = 0; i < bs.length; i++) {
                Bond b = bond(set0.nodes[i]);
                if (b == null || current(set0.signers[i]) != b || !b.held() || b.cs < bondAmount) {
                    throw Err.err("bond", "set 0");
                }
                bs[i] = b;
            }
            for (int i = 0; i < bs.length; i++) {
                if ((signed >>> i & 1) != 0) {
                    bs[i].locked = true;
                    bs[i].lockedAt = now;
                }
            }
        }

        /** Membership of b in the copy m of this nonce, at now: in, out (exitNonce, exitAt) and the key it lists. */
        static void track(Bond b, Members m, long nonce, long now) {
            int i = m.indexOfNode(b.node);
            if (i >= 0) {
                b.listed = true;
                if (!b.member) {
                    b.member = true;
                    b.everMember = true;
                    b.exitNonce = -1;
                    b.exitAt = 0;
                    b.removedAt = 0;
                }
                if (!m.signers[i].equals(b.setKey)) {
                    b.setKey = m.signers[i];
                    b.setKeyAt = now;
                }
            } else if (b.member) {
                b.member = false;
                b.exitNonce = nonce;
                b.exitAt = now;
                b.removedAt = 0;
                b.setKey = null;
            }
        }

        /**
         * track for every bond, after the copy applied set m (the genesis or a SignerSet), and marks `listed` the bond
         * of this life of every key m lists. Idempotent for the same copy: bindBond and bindUpdate call it again so a
         * key bound while it is already in the copy is marked too.
         */
        void members(Members m, long nonce, long now) {
            for (Bond b : bonds.values()) {
                track(b, m, nonce, now);
            }
            for (String signer : m.signers) {
                Bond b = current(signer);
                if (b != null) {
                    b.listed = true;
                }
            }
        }

        /**
         * The member indexes of m that never count for a certificate other than SignerSet (M7): a member whose
         * node wallet, or the wallet its key is bound to, Bonds slashed. Computed from the copy at each count, so
         * it follows every applied set.
         */
        long excluded(Members m) {
            long x = 0;
            for (int i = 0; i < m.nodes.length; i++) {
                byte[] k = keyNode(m.signers[i]);
                if (slashed(m.nodes[i]) || k != null && slashed(k)) {
                    x |= 1L << i;
                }
            }
            return x;
        }

        /**
         * getState's lists: members of m without a locked, held bond (keys false), or whose key is not bound to their
         * current bond's life (keys true: an unbound key, a key of another wallet or of an earlier life, Task 13).
         */
        String unbonded(Members m, boolean keysToo) {
            StringBuilder s = new StringBuilder();
            for (int i = 0; i < m.nodes.length; i++) {
                Bond b = bond(m.nodes[i]);
                if (keysToo ? b == null || current(m.signers[i]) != b : b == null || !b.locked || !b.held()) {
                    s.append(s.length() == 0 ? "" : ",").append(Enc.encode(m.nodes[i]));
                }
            }
            return s.toString();
        }

        // ---- slash reserve (the former Reserve module, merged here for size, lever 3) ----
        // The slash reserve (spec §5.6.1, §5.6.4): the total (= what is left of every slash), the slash records (the
        // source of Slashed) and the executed reserve payout lists still to pay (at most 4: kind(1) ‖ slashId(8), then
        // at most 16 entries to32 ‖ units(8) ‖ paid(1)).
        //
        // Slash records (packed for the state budget), in slashId order, each SL bytes: slashId(8) ‖ node32 ‖ signer20 ‖
        // slashedAt(8) ‖ prover32 ‖ reserveCs(8) ‖ left(8) ‖ falseId(4, -1: slashUnbound) ‖ appealAt(8) ‖ evidence32 ‖
        // flags(1: 1 self-proof, no prover share; 2 prover share paid; 4 upheld; 8 returned by returnSlash). The prover
        // share is 10 % of reserveCs rounded down, 0 for a self-proof; it stays in `left` until paid. A slash is settled
        // when nothing is left: then its bond record is compacted (the wallet may bond again) and its record may be
        // evicted. An unsettled slash keeps its bond record, so at most 64 are unsettled and the 257th slash always
        // evicts the oldest settled record: no leftover or unpaid share is ever dropped (Task 13 carry).
        static final int MAX_SLASHES = 256;
        static final int MAX_LISTS = 4;
        static final int MAX_ENTRIES = 16;
        static final int PAY = 41;
        static final int HEAD = 9;
        static final int SL = 161;
        static final int FLAGS = 160;
        static final int SELF = 1;
        static final int PAID = 2;
        static final int UPHELD = 4;
        static final int RETURNED = 8;
        static final int P_RETURN = 0;
        static final int P_PROVER = 1;
        static final int P_REIMBURSE = 2;
        /** The reserve total (10^-6 CS) and the next slashId. */
        long total;
        long nextId;
        byte[] slashes = Recs.EMPTY;
        /** proposalId -> kind ‖ slashId ‖ entries. */
        final java.util.TreeMap<Long, byte[]> payouts = new java.util.TreeMap<>();

        static byte[] id8(long id) {
            byte[] k = new byte[8];
            Recs.putLong(k, 0, id);
            return k;
        }

        /** The offset of slash id's record, or -1 (never made, or evicted once settled). */
        int slashAt(long id) {
            int i = id < 0 ? -1 : Recs.find(slashes, SL, id8(id), 8);
            return i < 0 ? -1 : i * SL;
        }

        long left(int o) {
            return Recs.getLong(slashes, o + 108);
        }

        long appealAt(int o) {
            return Recs.getLong(slashes, o + 120);
        }

        /**
         * Records a new slash (its CS added to total) and returns its slashId. On a full table the oldest settled
         * record goes (always one: see above; none would throw `limit`). self: the prover is the slashed node wallet or
         * its csReturn (no prover share).
         */
        long addSlash(byte[] node, byte[] signer20, long now, byte[] prover, long cs, boolean self, long falseId) {
            byte[] r = Recs.rec(SL, id8(nextId));
            System.arraycopy(node, 0, r, 8, 32);
            System.arraycopy(signer20, 0, r, 40, 20);
            Recs.putLong(r, 60, now);
            System.arraycopy(prover, 0, r, 68, 32);
            Recs.putLong(r, 100, cs);
            Recs.putLong(r, 108, cs);
            Recs.putInt(r, 116, (int) falseId);
            r[FLAGS] = (byte) (self ? SELF : 0);
            if (slashes.length / SL >= MAX_SLASHES) {
                int o = 0;
                while (o < slashes.length && left(o) != 0) {
                    o += SL;
                }
                if (o == slashes.length) {
                    throw Err.err("limit", "slashes");
                }
                slashes = Recs.remove(slashes, SL, o / SL);
            }
            slashes = Recs.insert(slashes, SL, slashes.length / SL, r);
            total += cs;
            return nextId++;
        }

        /** The prover share of the record at o: 10 % of reserveCs rounded down, 0 for a self-proof. */
        long share(int o) {
            return (slashes[o + FLAGS] & SELF) != 0 ? 0 : Recs.getLong(slashes, o + 100) / 10;
        }

        /** Its prover share still owed: not paid, not returned by returnSlash. */
        long unpaid(int o) {
            return (slashes[o + FLAGS] & (PAID | RETURNED)) != 0 ? 0 : share(o);
        }

        /** Under appeal: appealed and not upheld (no reserve payout spends it, its prover share is not paid). */
        boolean appealed(int o) {
            return appealAt(o) != 0 && (slashes[o + FLAGS] & UPHELD) == 0;
        }

        /** The prover shares not yet paid. */
        long unpaidShares() {
            long s = 0;
            for (int o = 0; o < slashes.length; o += SL) {
                s += unpaid(o);
            }
            return s;
        }

        /**
         * The free reserve (review M-6): what is left of every slash not under appeal, less its unpaid prover share
         * (the total less the unpaid shares less what is left of every slash under appeal).
         */
        long free() {
            long s = 0;
            for (int o = 0; o < slashes.length; o += SL) {
                s += appealed(o) ? 0 : left(o) - unpaid(o);
            }
            return s;
        }

        /** Takes u from slash o and from the total; a slash left with nothing settles: its bond record is compacted. */
        void lower(int o, long u) {
            long l = left(o) - u;
            Recs.putLong(slashes, o + 108, l);
            total -= u;
            Bond b = bond(Recs.slice(slashes, o + 8, 32));
            if (l == 0 && b != null && b.slashId == Recs.getLong(slashes, o)) {
                bonds.remove(Enc.of(b.node));
            }
        }

        /** A reimbursement of u (at most free()): the slashes not under appeal, oldest first, never below an unpaid share. */
        void spend(long u) {
            for (int o = 0; o < slashes.length && u > 0; o += SL) {
                long t = appealed(o) ? 0 : Math.min(u, left(o) - unpaid(o));
                if (t > 0) {
                    lower(o, t);
                    u -= t;
                }
            }
        }

        /**
         * appeal (§5.6.4): by the slashed node wallet node, of a slash with something left (`state`), once (`done`),
         * within 30 days of slashedAt (`time`); records appealAt = now and the evidence hash.
         */
        void appeal(long id, byte[] node, byte[] h, long now) {
            int o = slashAt(id);
            if (o < 0 || Recs.cmp(slashes, o + 8, node, 32) != 0 || left(o) == 0) {
                throw Err.err("state", "appeal");
            }
            if (appealAt(o) != 0) {
                throw Err.err("done", "appeal");
            }
            if (now >= Recs.getLong(slashes, o + 60) + VAULT_MS) {
                throw Err.err("time", "appeal");
            }
            Recs.putLong(slashes, o + 120, now);
            System.arraycopy(h, 0, slashes, o + 128, 32);
        }

        /**
         * getSlash: the Slashed fields in catalogue order (slashId|nodeWallet|signer|slashedAt|prover|reserveCs), then
         * reserveLeft|proverShare|proverPaid|falseId|appealAt|evidenceHash|upheld ("" none; evidenceHash "" before
         * an appeal).
         */
        String slashText(long id) {
            int o = slashAt(id);
            if (o < 0) {
                return "";
            }
            byte[] s = slashes;
            int f = s[o + FLAGS];
            long appeal = appealAt(o);
            return String.join("|", Long.toString(id), Enc.encode(Recs.slice(s, o + 8, 32)), Enc.of(Recs.slice(s, o + 40, 20)),
                    Long.toString(Recs.getLong(s, o + 60)), Enc.encode(Recs.slice(s, o + 68, 32)),
                    Amt.dec(Recs.getLong(s, o + 100)), Amt.dec(left(o)), Amt.dec(share(o)),
                    (f & PAID) != 0 ? "1" : "0", Integer.toString(Recs.getInt(s, o + 116)), Long.toString(appeal),
                    appeal == 0 ? "" : Enc.of(Recs.slice(s, o + 128, 32)), (f & UPHELD) != 0 ? "1" : "0");
        }

        /** getReserve: total|unpaidProverShares|payouts (proposalId:paid/entries, comma-joined). */
        String reserveText() {
            StringBuilder b = new StringBuilder();
            for (java.util.Map.Entry<Long, byte[]> e : payouts.entrySet()) {
                int paid = 0;
                byte[] l = e.getValue();
                int n = (l.length - HEAD) / PAY;
                for (int i = 0; i < n; i++) {
                    paid += l[HEAD + i * PAY + 40];
                }
                b.append(b.length() == 0 ? "" : ",").append(e.getKey()).append(':').append(paid).append('/').append(n);
            }
            return Amt.dec(total) + "|" + Amt.dec(unpaidShares()) + "|" + b;
        }

        // ---- end of life (spec §5.6.5, Q2-B; the former Life module, merged here for size, lever 3) ----
        // The block (blocked, blockedAt = the executedAt of the block decision, the members of Bonds' copy at the
        // block) and the applied bondRelease decisions (node wallets released early, at most 64, and `final`). Gov
        // decides when the end-of-life rules hold; Bonds keeps only its hard checks (holds, at a bondRelease's arrival
        // and again at its application). An applied bondRelease only lifts the end-of-life hold of the bond-out paths,
        // which keep their other rules (the final release: by time alone, for the members at the block).
        static final long DAY_MS = 86_400_000L;
        static final long EARLY_MS = 365L * DAY_MS;
        static final long FINAL_MS = 730L * DAY_MS;
        static final long VAULT_MS = 30L * DAY_MS;
        static final int MAX_RELEASES = 64;
        boolean blocked;
        long blockedAt;
        boolean released;
        /** Node wallets (32 B each, sorted) released early. */
        byte[] releases = Recs.EMPTY;
        /** Node wallets (32 B each, sorted) members of the copy at the block: the end of life binds them. */
        byte[] atBlock = Recs.EMPTY;

        static boolean has(byte[] set, byte[] n) {
            return Recs.find(set, 32, n, 32) >= 0;
        }

        static byte[] add(byte[] set, byte[] n) {
            int i = Recs.find(set, 32, n, 32);
            return i >= 0 ? set : Recs.insert(set, 32, -i - 1, n);
        }

        /** The block decision (at once): blockedAt = executedAt; the members of the copy m at the block. Once. */
        void block(long executedAt, Members m) {
            if (blocked) {
                return;
            }
            blocked = true;
            blockedAt = executedAt;
            for (byte[] n : m.nodes) {
                atBlock = add(atBlock, n);
            }
        }

        /**
         * The hard checks of a bondRelease of node (null: `final`) at now (§5.6.5): blocked; for a node wallet, a
         * member at the block, now ≥ blockedAt + 365 days, not in the copy m, the vault view shows signerNonce ≥
         * exitNonce and now ≥ removedFromVaultAt + 30 days, its bond held; for `final`, now ≥ blockedAt + 730 days or
         * a view of an hour after blockedAt with userUsdc 0.
         */
        boolean holds(byte[] node, Members m, VaultView v, long now) {
            if (!blocked) {
                return false;
            }
            if (node == null) {
                return now >= blockedAt + FINAL_MS || v.hour * VaultView.HOUR_MS > blockedAt && v.userUsdc == 0;
            }
            Bond b = bond(node);
            return has(atBlock, node) && now >= blockedAt + EARLY_MS && b != null && b.held() && m.indexOfNode(node) < 0
                    && b.exitNonce >= 0 && v.signerNonce >= b.exitNonce && b.removedAt > 0 && now >= b.removedAt + VAULT_MS;
        }

        /** An applied bondRelease (the caller checked holds at application). */
        void release(byte[] node) {
            if (node == null) {
                released = true;
            } else if (releases.length / 32 < MAX_RELEASES) {
                releases = add(releases, node);
            }
        }

        /** Whether the end of life holds the bond of node: blocked, a member at the block, no release. */
        boolean holdsBond(byte[] node) {
            return blocked && has(atBlock, node) && !released && !has(releases, node);
        }

        // ---- getters ----

        /**
         * getBond: nodeWallet|evmWallet|csReturn|bindNonce|bondCs|status|statusSeq|locked|exitNonce|exitAt|
         * removedFromVaultAt|clearedExitNonce|excessReleaseAt|slashId ("" none).
         */
        String text(byte[] node) {
            Bond b = bond(node);
            return b == null ? "" : String.join("|", Enc.encode(node), b.evm, Enc.encode(b.ret), Long.toString(b.bindNonce),
                    Amt.dec(b.cs), Integer.toString(b.status), Long.toString(statusSeq(node)), b.locked ? "1" : "0",
                    Long.toString(b.exitNonce), Long.toString(b.exitAt), Long.toString(b.removedAt),
                    Long.toString(b.clearedExit), Long.toString(b.excessAt), Long.toString(b.slashId));
        }

        /** getBondDeposit: amount|at ("" none). */
        String depositText(byte[] w) {
            int i = Recs.find(deps, DEP, w, 32);
            return i < 0 ? "" : Amt.dec(Recs.getLong(deps, i * DEP + 32)) + "|" + Recs.getLong(deps, i * DEP + 40);
        }

        /** getKey: nodeWallet|from|until|lifeIndex ("" none). */
        String keyText(String evm) {
            byte[] e = Enc.bytes(evm, 20, "address");
            int i = Recs.find(keys, KEY, e, 20);
            return i < 0 ? "" : Enc.encode(Recs.slice(keys, i * KEY + 20, 32)) + "|" + Recs.getLong(keys, i * KEY + 52) + "|"
                    + Recs.getLong(keys, i * KEY + 60) + "|" + Recs.getInt(keys, i * KEY + 68);
        }
    }
