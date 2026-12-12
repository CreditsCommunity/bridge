//! module: Bonds
//! requires: Amt Cert Enc Err Recs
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
     * - wallets: node32 ‖ statusSeq(8) ‖ nextNonce(8) ‖ lives(4) ‖ slashed(4), at most 2,048, kept after the bond
     *   record is compacted (N7): the last applied RelayerStatus seq, the lowest Bind or Leave nonce not yet
     *   seen (M5), the number of bond lives and whether Bonds ever slashed the wallet (M7).
     */
    static final class Bonds implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int DEP = 48;
        static final int KEY = 72;
        static final int WAL = 56;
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
         * A `bond` payment of units by w at now (§5.6.3 item 1): a wallet with a bound bond pays none (`state`);
         * each payment at least BOND_MIN_PAYMENT CS and the total at most bondAmount (`bond`). A new depositor
         * on a full table evicts the stalest deposit, its last payment at least 7 days old, of a wallet with no
         * bound bond: its record (node32 ‖ units ‖ at) is returned for the caller to emit to that wallet in the
         * same call; none: `limit`. Every check comes before any change.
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
                for (int i = 0; i < deps.length / DEP; i++) {
                    long at = Recs.getLong(deps, i * DEP + 40);
                    if (now >= at + STALE_MS && bond(Recs.slice(deps, i * DEP, 32)) == null
                            && (pick < 0 || at < Recs.getLong(deps, pick * DEP + 40))) {
                        pick = i;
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

        /** The wallet record of node; created (`limit` on a full table) when create is set; -1 otherwise. */
        int wallet(byte[] node, boolean create) {
            int i = Recs.find(wallets, WAL, node, 32);
            if (i >= 0 || !create) {
                return i < 0 ? -1 : i;
            }
            walletRoom(node);
            wallets = Recs.insert(wallets, WAL, -i - 1, Recs.rec(WAL, node));
            return -i - 1;
        }

        /** `limit` when node has no wallet record and the table is full: checked before any change. */
        void walletRoom(byte[] node) {
            if (wallets.length / WAL >= MAX_WALLETS && Recs.find(wallets, WAL, node, 32) < 0) {
                throw Err.err("limit", "wallets");
            }
        }

        /** The last applied RelayerStatus seq of node (0: none). */
        long statusSeq(byte[] node) {
            int i = wallet(node, false);
            return i < 0 ? 0 : Recs.getLong(wallets, i * WAL + 32);
        }

        void setStatusSeq(byte[] node, long seq) {
            Recs.putLong(wallets, wallet(node, true) * WAL + 32, seq);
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

        /** Whether Bonds ever slashed node (M7). */
        boolean slashed(byte[] node) {
            int i = wallet(node, false);
            return i >= 0 && Recs.getInt(wallets, i * WAL + 52) != 0;
        }

        // ---- keys ----

        private int keyIndex(String evm) {
            return Recs.find(keys, KEY, Enc.evm20(evm), 20);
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
         * bindBond's record (§5.6.3 item 2): no bond bound for node (`state`), nonce not below the lowest unseen
         * (`state`), evmSigner never bound (`state`, M1), a deposit of exactly bondAmount (`bond`), room for the
         * record (`limit`). The deposit becomes bondCs. The signatures are the caller's check.
         */
        Bond bind(byte[] node, String evm, String signer, byte[] ret, long nonce, long now) {
            if (bond(node) != null || nonce < nextNonce(node) || keyIndex(signer) >= 0) {
                throw Err.err("state", "bind");
            }
            if (deposit(node) != bondAmount) {
                throw Err.err("bond", "deposit");
            }
            if (bonds.size() >= MAX_BONDS) {
                throw Err.err("limit", "bonds");
            }
            if (keys.length / KEY >= MAX_KEYS) {
                throw Err.err("limit", "keys");
            }
            walletRoom(node);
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
         * Frees the keys of a bond withdrawn while inert and never listed (security review of Task 12; the caller
         * checks !locked && !listed). Safe: the bond was never locked and neither its node wallet nor any of its keys
         * was ever in an applied copy, so no certificate ever counted or reached its keys (FalseClaim and slashUnbound refuse an inert bond
         * without recording anything, and no done-set holds them); a freed key can be bound again only with its own
         * signature and by the node wallet's own call. Without this a depositor could fill the 2,048 keys for good by
         * binding and withdrawing inert bonds. Keys of a bond that was ever locked stay forever (M1). The wallet
         * record stays: it holds the nonce floor (M5) and statusSeq (N7).
         */
        void free(Bond b) {
            for (int i = keys.length / KEY - 1; i >= 0; i--) {
                if (Recs.cmp(keys, i * KEY + 20, b.node, 32) == 0 && Recs.getInt(keys, i * KEY + 68) == b.life) {
                    keys = Recs.remove(keys, KEY, i);
                }
            }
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
                int k = Recs.find(keys, KEY, Enc.evm20(set0.signers[i]), 20);
                Bond b = bond(set0.nodes[i]);
                if (k < 0 || b == null || !b.held() || b.cs < bondAmount
                        || Recs.cmp(keys, k * KEY + 20, set0.nodes[i], 32) != 0
                        || Recs.getInt(keys, k * KEY + 68) != b.life) {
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
                int k = Recs.find(keys, KEY, Enc.evm20(signer), 20);
                Bond b = k < 0 ? null : bond(Recs.slice(keys, k * KEY + 20, 32));
                if (b != null && Recs.getInt(keys, k * KEY + 68) == b.life) {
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

        /** getState's lists: members of m without a locked, held bond (keys false), or whose key is not bound to them (keys true). */
        String unbonded(Members m, boolean keysToo) {
            StringBuilder s = new StringBuilder();
            for (int i = 0; i < m.nodes.length; i++) {
                Bond b = bond(m.nodes[i]);
                byte[] k = keyNode(m.signers[i]);
                if (keysToo ? k == null || !java.util.Arrays.equals(k, m.nodes[i]) : b == null || !b.locked || !b.held()) {
                    s.append(s.length() == 0 ? "" : ",").append(Enc.encode(m.nodes[i]));
                }
            }
            return s.toString();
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
