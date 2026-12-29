//! module: Ledger
//! requires: Amt Cert Decisions Enc Err Recs
//! consts: HOLDER_CAP
    /**
     * The csUSDC ledger (spec §5.5.1, §5.5.2; legacy Ledger, D24 packing): balances key32 ‖ units (BAL bytes), sorted
     * by key; allowances owner32 ‖ spender32 ‖ units (9 bytes, up to Amt.MAX_USDC); the supply, the dust swept from
     * balances left below 0.01 and the buybackFund, all in 10^-6 units. I5: supply = Σ balances + dust + fund + parked
     * (parked: the balances moved into a Merkle root and not yet taken back, spec §5.5.2 "Parking").
     *
     * Holder policy (D24): a transfer creates a holder only with at least 1 csUSDC and while fewer than MAX_HOLDERS
     * entries exist (`limit`); a balance left below 0.01 goes to the dust and its entry (with its allowances) is
     * removed; transferFrom never leaves its owner 0 < rest < 0.01 (`amount`); a new allowance needs an owner with a
     * balance, at most 20 per owner and 512 in all. credit (a mint order) and pay (an applied debit) are exempt
     * from the holder rules (N1): a payout below 0.01 to a wallet with no entry goes to the dust like any balance left
     * below 0.01 (Task 18, the holder policy's consequence).
     *
     * EXCHANGE, the key of 32 zero bytes, holds the csUSDC in flight to and inside Exchange: no user method accepts
     * it as an argument (`address`), and it is exempt from the dust sweep and the holder rules (review M-5). It is a
     * system account, not a holder (controller ruling, Task 16): holders() leaves it out, so the holder cap and the
     * holder count of getState and getBounds count users only.
     *
     * Lever 3 (Task 16) folds into this class, one serialized object: Token's parameters (spec §5.5.1 `params`, §11;
     * bridgeFee, minWithdrawal, swapFee in parts per million, the fixed delayThreshold of the pause, bridgeFeeRate in parts per million), the applied mint
     * orders (spec §5.5.3, Decision 24: the Done window of 256 over depositId and mintedAbove), the block (blocked,
     * blockedAt) and Token's decision target (§5.4, §5.5.5, §5.9.3, §11; Decisions 5 and 22, Task 18):
     * - block (majority) and migration (majority; the new Token, canonical and not zero, and the new vault; once; it
     *   blocks too, §5.5.5) at once (RISK_NOW); migrate opens 7 days after the migration arrived;
     * - param (majority; two thirds for minWithdrawal) for bridgeFee, bridgeFeeRate, minWithdrawal and swapFee, a decimal of at most 6
     *   decimals (`mismatch`), within the hard caps (`cap`: bridgeFee ≤ 1 and minWithdrawal ≥ bridgeFee + 1, swapFee ≤
     *   1 %) at arrival and again at application (skipped then if no longer within); a raise 7 days after arrival, a
     *   lowering or a no-op at once; any other key -1 (`state`, L4);
     * - voidShortfall (two thirds, 7 days; bugs only, §3.3 item 28): 1 to RANGE canonical debit ids, comma-joined
     *   (`limit` above, `mismatch` otherwise), only while a range is refused and pending (the last shortfall's fromId is
     *   the next debit id) and only ids of that range, fromId to fromId + RANGE − 1 (`state` otherwise, at arrival);
     *   applied, the ids still in the pending refused range replace the voided list (none if no range is refused then), and the
     *   list ends when that range applies (named ids mean something only while the range is pending, fix round 2);
     * - every other kind is not held (-1).
     *
     * Task 17 folds in the burn requests (spec §5.5.1 `burns`, §5.5.4; Task 16) and the credit records to Exchange
     * (§5.5.1 `credits`, §5.5.2), one serialized object (Task 16 concern 1, size):
     * - Burn requests: id = withdrawal id, from 0 (nextBurn is nextWithdrawalId). The last KEPT are kept in full in a
     *   ring that grows to its bound; no bucket or fold roots (revision 9.6): an older request is kept by the relayers'
     *   archives and can always be rebuilt by replaying Token's calls (C1). Never refused for the relayers' sake (N2).
     *   Record: kind ‖ from32 ‖ to20 ‖ amount ‖ creditsTo32 ‖ fallback20 ‖ time (BURN bytes); a kind-0 request has
     *   creditsTo and fallback zero.
     * - Credit records: by credit id from 0 (as Exchange's debit ids), kind byte ‖ wallet32 ‖ amount ‖ price ‖ time ‖
     *   residual (CREDIT bytes). A record is kept while open (residual > 0) and among the last KEPT ids; at most
     *   MAX_OPEN are open. residuals is Σ residual of the open credits, the backing counter (Decision 25, review M-4).
     *   The record carries what the debit rules of Task 18 need: its kind and its wallet (a kind-0 debit only against
     *   a credit of kind 0 or 1 and only to its wallet; a kind-2 debit only against a kind-2 credit, to buybackFund).
     *   R1 (Decision 11): toExchange is refused `limit` when its wallet has PER_WALLET open credits (of any kind naming
     *   it), when MAX_OPEN − RESERVED or more are open and it has one, or when MAX_OPEN are open; kinds 1 and 2 take any
     *   free slot up to MAX_OPEN. Its swap fee is max(swapFee × amount rounded up, 0.05) on the whole amount (P2).
     * - Buyback slices (§5.5.2, D1, N3; the epoch and slot logic of the legacy Rewards): epochs of SLOTS hour slots from
     *   the genesis t0. At the roll sliceBudget (slice) = floor6(buybackFund / 168); the first call of each slot moves
     *   min(slice, fund, SLICE_MAX) to EXCHANGE with a credit of kind 2 (none while MAX_OPEN are open: the slot is
     *   consumed). Skipped slots are not caught up; fees arriving during an epoch wait for the next roll.
     */
    static final class Ledger implements java.io.Serializable, Decisions.Target {
        private static final long serialVersionUID = 1L;
        static final int BAL = 40;
        static final int ALW = 73;
        /** Balance entries a transfer may create (spec §11; Task 19 fixes the final value). */
        static final int MAX_HOLDERS = (int) HOLDER_CAP;
        static final int MAX_SPENDERS = 20;
        static final int MAX_ALLOWANCES = 512;
        static final long ONE = 1_000_000L;
        static final long DUST_BELOW = 10_000L;
        /** A balance, the supply and every sum of them stay below 2^62 units. */
        static final long BOUND = 1L << 62;
        static final byte[] EXCHANGE = new byte[32];
        /** Burns of net amounts at or above it wait for the unpause (1,000 csUSDC, D2). */
        static final long DELAY_THRESHOLD = 1_000_000_000L;
        /** 1,000,000 USDC, the vault's MAX_CAP (spec §11). */
        static final long MAX_DEPOSIT = 1_000_000_000_000L;
        /**
         * A mint order's fee is at most this plus 1 % of net + fee + conversion: the minimum bridge fee's hard cap of 1 and
         * 1 % of CONVERSION_MAX_HARD (the swap fee), plus the bridge fee at the highest rate. No parameter is read: an
         * order made before a change of them still applies.
         */
        static final long MAX_ORDER_FEE = 2_000_000L;
        static final long CONVERSION_MAX_HARD = 100_000_000L;

        byte[] bal = Recs.EMPTY;
        byte[] allow = Recs.EMPTY;
        long supply;
        long dust;
        long fund;
        long bridgeFee = 50_000L;
        long minWithdrawal = 5_000_000L;
        long swapFeePpm = 1_000L;
        long bridgeFeeRate = 5_000L;
        /** The applied mint orders: mintedBelow is done.below, mintedAbove the highest applied depositId + 1. */
        final Done done = new Done();
        long above;
        boolean blocked;
        long blockedAt;
        /** The record hash of the applied mint order at 32 × (depositId mod 256); grown to the highest slot written. */
        byte[] hashes = Recs.EMPTY;

        /** Keeps the record hash of order id, just applied: only a later id takes the slot (the window of 256). */
        void keep(long id, byte[] hash) {
            int o = (int) (id % Done.WINDOW) * 32;
            if (o >= hashes.length) {
                hashes = Arrays.copyOf(hashes, o + 32);
            }
            System.arraycopy(hash, 0, hashes, o, 32);
        }

        /** A positive csUSDC argument (at most 6 decimals) in units, below the ledger bound (`amount`). */
        static long units(BigDecimal v) {
            BigInteger u = Amt.usdc(v).unscaledValue();
            if (u.bitLength() > 62) {
                throw Err.err("amount", "too large");
            }
            return u.longValue();
        }

        private static long add(long a, long b) {
            if (b >= BOUND - a) {
                throw Err.err("amount", "too large");
            }
            return a + b;
        }

        /** No user argument names EXCHANGE (spec §5.5.2). */
        private static void arg(byte[] k) {
            if (Arrays.equals(k, EXCHANGE)) {
                throw Err.err("address", "EXCHANGE");
            }
        }

        /** The balance entries of users: EXCHANGE, a system account, is not counted (controller ruling, Task 16). */
        int holders() {
            return bal.length / BAL - (of(EXCHANGE) < 0 ? 0 : 1);
        }

        /** The units of key k, or -1 when it has no entry. */
        long of(byte[] k) {
            int i = Recs.find(bal, BAL, k, 32);
            return i < 0 ? -1L : Recs.getLong(bal, i * BAL + 32);
        }

        /** balanceOf: 0 for no entry and for EXCHANGE, which is not an owner argument. */
        long balance(byte[] k) {
            return Arrays.equals(k, EXCHANGE) ? 0 : Math.max(0, of(k));
        }

        private static byte[] pair(byte[] o, byte[] sp) {
            byte[] p = new byte[64];
            System.arraycopy(o, 0, p, 0, 32);
            System.arraycopy(sp, 0, p, 32, 32);
            return p;
        }

        BigInteger allowance(byte[] o, byte[] sp) {
            int i = Recs.find(allow, ALW, pair(o, sp), 64);
            return i < 0 ? BigInteger.ZERO : Recs.getUnsigned(allow, i * ALW + 64, 9);
        }

        /** The non-zero allowances of owner o. */
        int spenders(byte[] o) {
            int n = 0;
            for (int i = Recs.lower(allow, ALW, o, 32); i < allow.length / ALW && Recs.cmp(allow, i * ALW, o, 32) == 0; i++) {
                n++;
            }
            return n;
        }

        /**
         * Writes u units for k. Below 0.01 the units go to the dust and the entry and its allowances go, except for
         * EXCHANGE, which keeps any non-zero amount (review M-5).
         */
        private void put(byte[] k, long u) {
            int i = Recs.find(bal, BAL, k, 32);
            if (u < DUST_BELOW && (u == 0 || !Arrays.equals(k, EXCHANGE))) {
                dust += u;
                if (i >= 0) {
                    bal = Recs.remove(bal, BAL, i);
                    int from = Recs.lower(allow, ALW, k, 32);
                    int to = from + spenders(k);
                    byte[] x = new byte[allow.length - (to - from) * ALW];
                    System.arraycopy(allow, 0, x, 0, from * ALW);
                    System.arraycopy(allow, to * ALW, x, from * ALW, allow.length - to * ALW);
                    allow = x;
                }
                return;
            }
            if (i < 0) {
                i = -i - 1;
                bal = Recs.insert(bal, BAL, i, Recs.rec(BAL, k));
            }
            Recs.putLong(bal, i * BAL + 32, u);
        }

        /** The balance of f, at least u (`amount`). */
        private long debitable(byte[] f, long u) {
            long b = Math.max(0, of(f));
            if (b < u) {
                throw Err.err("amount", "balance");
            }
            return b;
        }

        /**
         * Moves u from f to t (supply unchanged); a self-transfer changes nothing. A new holder needs 1 csUSDC and an
         * entry below MAX_HOLDERS, counting the entry the same transfer frees (`amount`, `limit`).
         */
        void transfer(byte[] f, byte[] t, long u) {
            arg(f);
            arg(t);
            long rest = debitable(f, u) - u;
            if (Arrays.equals(f, t)) {
                return;
            }
            long b = of(t);
            if (b < 0) {
                if (u < ONE) {
                    throw Err.err("amount", "new holder");
                }
                if (holders() - (rest < DUST_BELOW ? 1 : 0) >= MAX_HOLDERS) {
                    throw Err.err("limit", "holders");
                }
            }
            long nb = add(Math.max(0, b), u);
            put(f, rest);
            put(t, nb);
        }

        /**
         * transfer by spender sp within the allowance f gave it, which decreases by u; never leaves f 0 < rest < 0.01
         * (`amount`). An emptied owner's allowances go with its entry.
         */
        void transferFrom(byte[] sp, byte[] f, byte[] t, long u) {
            arg(sp);
            arg(f);
            arg(t);
            BigInteger a = allowance(f, sp);
            if (a.compareTo(BigInteger.valueOf(u)) < 0) {
                throw Err.err("amount", "allowance");
            }
            long rest = debitable(f, u) - u;
            if (rest > 0 && rest < DUST_BELOW) {
                throw Err.err("amount", "rest");
            }
            transfer(f, t, u);
            if (of(f) >= 0) {
                setAllowance(f, sp, a.subtract(BigInteger.valueOf(u)));
            }
        }

        /**
         * Sets the allowance of o to sp (zero removes it). A new one needs a balance entry (`state`), at most
         * MAX_SPENDERS per owner and MAX_ALLOWANCES in all (`limit`).
         */
        void approve(byte[] o, byte[] sp, BigInteger u) {
            arg(o);
            arg(sp);
            if (u.signum() != 0 && Recs.find(allow, ALW, pair(o, sp), 64) < 0) {
                if (of(o) < 0) {
                    throw Err.err("state", "no balance");
                }
                if (spenders(o) >= MAX_SPENDERS || allow.length / ALW >= MAX_ALLOWANCES) {
                    throw Err.err("limit", "allowances");
                }
            }
            setAllowance(o, sp, u);
        }

        private void setAllowance(byte[] o, byte[] sp, BigInteger u) {
            byte[] p = pair(o, sp);
            int i = Recs.find(allow, ALW, p, 64);
            if (u.signum() == 0) {
                if (i >= 0) {
                    allow = Recs.remove(allow, ALW, i);
                }
                return;
            }
            if (i < 0) {
                i = -i - 1;
                allow = Recs.insert(allow, ALW, i, Recs.rec(ALW, p));
            }
            Recs.putUnsigned(allow, i * ALW + 64, 9, u);
        }

        /** A mint (mint order, N1): the supply grows by u, credited to t; exempt from the holder rules. */
        void credit(byte[] t, long u) {
            supply = add(supply, u);
            pay(t, u);
        }

        /** Adds u to t's balance, supply unchanged (an applied debit; credit): exempt from the holder rules. */
        void pay(byte[] t, long u) {
            put(t, add(Math.max(0, of(t)), u));
        }

        /**
         * A burn request's debit (spec §5.5.4): u units from f (`amount` above its balance; f not EXCHANGE), fee of them
         * to the buybackFund, the rest burnt from the supply; a balance left below 0.01 goes to the dust.
         */
        void burn(byte[] f, long u, long fee) {
            arg(f);
            put(f, debitable(f, u) - u);
            fund += fee;
            supply -= u - fee;
        }

        /** A mint into the buybackFund (a mint order's fee): the supply grows by u. */
        void toFund(long u) {
            supply = add(supply, u);
            fund += u;
        }

        /**
         * Checks mint order id with its net, fee and conversion and its to (before any change): applied `done`; at or
         * beyond mintedBelow + 256 `limit`, never recorded (review H-3); the hard caps `cap`; to EXCHANGE (zero)
         * `address`. Then records it (no strict order, N1).
         */
        void order(long id, byte[] to, long net, long fee, long conv) {
            if (done.has(id)) {
                throw Err.err("done", "order");
            }
            if (id - done.below >= Done.WINDOW) {
                throw Err.err("limit", "window");
            }
            // each part is bounded before the sum, which then cannot overflow
            if (fee > MAX_DEPOSIT || conv > CONVERSION_MAX_HARD || net > MAX_DEPOSIT || net + fee + conv > MAX_DEPOSIT
                    || net + fee + conv == 0 || fee > MAX_ORDER_FEE + (net + fee + conv) / 100) {
                throw Err.err("cap", "order");
            }
            arg(to);
            done.add(id);
            above = Math.max(above, id + 1);
        }

        @Override
        public int risk(int kind, String key, String value) {
            if (kind == K_PARAM) {
                long cur = param(key);
                if (cur < 0) {
                    return -1;
                }
                long v = amount(value);
                if (!fits(key, v)) {
                    throw Err.err("cap", key);
                }
                return v > cur ? Decisions.RISK_RAISE : Decisions.RISK_LOWER;
            }
            if (kind == K_MIGRATION) {
                if (migrationAt > 0) {
                    throw Err.err("state", "migration set");
                }
                if (Enc.isZero(Enc.key(key))) {
                    throw Err.err("address", "zero");
                }
                Enc.evm20(value);
            } else if (kind == K_VOID_SHORTFALL) {
                long[] x = ids(value);
                if (sfFrom != nextDebit || within(x, sfFrom, RANGE).length < x.length) {
                    throw Err.err("state", "no refused range");
                }
                bind(key);
                return Decisions.RISK_RAISE;
            } else if (kind != K_BLOCK) {
                return -1;
            }
            return Decisions.RISK_NOW;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return kind == K_VOID_SHORTFALL || kind == K_PARAM && key.equals("minWithdrawal") ? Cert.twoThirds(n)
                    : Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            if (kind == K_PARAM) {
                long v = amount(value);
                if (fits(key, v)) {
                    if (key.equals("bridgeFee")) {
                        bridgeFee = v;
                    } else if (key.equals("swapFee")) {
                        swapFeePpm = v;
                    } else if (key.equals("bridgeFeeRate")) {
                        bridgeFeeRate = v;
                    } else {
                        minWithdrawal = v;
                    }
                }
            } else if (kind == K_VOID_SHORTFALL) {
                Long f = bound.remove(key);
                voided = within(ids(value), sfFrom, f != null && f == sfFrom && sfFrom == nextDebit ? RANGE : 0);
            } else {
                if (!blocked) {
                    blocked = true;
                    blockedAt = executedAt;
                }
                if (kind == K_MIGRATION && migrationAt == 0) { // set once: a second one that waited is skipped
                    migrationToken = Enc.key(key);
                    migrationVault = Enc.evm20(value);
                    migrationAt = now;
                }
            }
        }

        /** The value of Token's parameter key, -1 for a key Token does not hold. */
        long param(String key) {
            return key.equals("bridgeFee") ? bridgeFee : key.equals("minWithdrawal") ? minWithdrawal
                    : key.equals("swapFee") ? swapFeePpm : key.equals("bridgeFeeRate") ? bridgeFeeRate : -1;
        }

        /** The hard caps of §11 for v as key's new value, against the other current values. */
        boolean fits(String key, long v) {
            // a withdrawal of the minimum leaves at least 1 csUSDC after the fee; a larger one leaves no less
            return key.equals("bridgeFee") ? v <= ONE && minWithdrawal - v >= ONE
                    : key.equals("swapFee") ? v <= SWAP_FEE_CAP
                    : key.equals("bridgeFeeRate")
                    ? v <= BRIDGE_RATE_CAP && minWithdrawal - Amt.bridgeFee(minWithdrawal, bridgeFee, v) >= ONE
                    : v - Amt.bridgeFee(v, bridgeFee, bridgeFeeRate) >= ONE;
        }

        /** A decision's decimal value with at most 6 decimals, in 10^-6 units (`mismatch`). */
        static long amount(String v) {
            if (!v.matches("[0-9]{1,12}(\\.[0-9]{1,6})?")) {
                throw Cert.bad();
            }
            return new BigDecimal(v).movePointRight(6).longValue();
        }

        /** A voidShortfall value: 1 to RANGE canonical uint64 debit ids, comma-joined (`limit`, `mismatch`). */
        static long[] ids(String v) {
            String[] p = v.split(",", -1);
            if (p.length > RANGE) {
                throw Err.err("limit", "ids");
            }
            long[] x = new long[p.length];
            for (int i = 0; i < p.length; i++) {
                x[i] = Cert.uint(p[i], "uint64");
            }
            return x;
        }

        /** getOrdersApplied: mintedBelow|mintedAbove. */
        String ordersText() {
            return bar(done.below, above);
        }

        /** getParams: bridgeFee|minWithdrawal|swapFee|delayThreshold|bridgeFeeRate (swapFee and the rate as fractions). */
        String paramsText() {
            return decs(bridgeFee, minWithdrawal, swapFeePpm, DELAY_THRESHOLD, bridgeFeeRate);
        }

        /** getAccounts: supply|exchange|dust|fund (then residuals and parked, the Outer's). */
        String text() {
            return decs(supply, Math.max(0, of(EXCHANGE)), dust, fund);
        }

        // ---- burn requests (Task 16) ------------------------------------------------------------

        static final int KEPT = 512;
        static final int BURN = 121;
        byte[] ring = Recs.EMPTY;
        long nextBurn;

        /** Records burn request nextBurn (kind, from, to, the net units, creditsTo, fallback, at now); returns its id. */
        long addBurn(int kind, byte[] from, byte[] to, long units, byte[] creditsTo, byte[] fallback, long now) {
            int o = (int) (nextBurn % KEPT) * BURN;
            if (o == ring.length) {
                ring = Arrays.copyOf(ring, o + BURN);
            }
            ring[o] = (byte) kind;
            System.arraycopy(from, 0, ring, o + 1, 32);
            System.arraycopy(to, 0, ring, o + 33, 20);
            Recs.putLong(ring, o + 53, units);
            System.arraycopy(creditsTo, 0, ring, o + 61, 32);
            System.arraycopy(fallback, 0, ring, o + 93, 20);
            Recs.putLong(ring, o + 113, now);
            return nextBurn++;
        }

        /**
         * getBurn: the Burn relay fields after bridge (withdrawalId|kind|from|to|amount|creditsTo|fallback; bytes32 and
         * address as 0x hex, amount in 10^-6 units) of request id as created (R3), then |time; "" when not kept.
         */
        String burnText(long id) {
            if (id < Math.max(0, nextBurn - KEPT) || id >= nextBurn) {
                return "";
            }
            int o = (int) (id % KEPT) * BURN;
            return bar(id, ring[o], Enc.of(Recs.slice(ring, o + 1, 32)), Enc.of(Recs.slice(ring, o + 33, 20)),
                    Recs.getLong(ring, o + 53), Enc.of(Recs.slice(ring, o + 61, 32)), Enc.of(Recs.slice(ring, o + 93, 20)),
                    Recs.getLong(ring, o + 113));
        }

        // ---- credit records (Tasks 15, 17) ------------------------------------------------------

        static final int MAX_OPEN = 1024;
        static final int CREDIT = 65;
        static final int AMOUNT = 33;
        static final int RESIDUAL = 57;
        final java.util.TreeMap<Long, byte[]> recs = new java.util.TreeMap<>();
        long nextCredit;
        int open;
        long residuals;

        static final int PER_WALLET = 8;
        static final int RESERVED = 256;
        static final long MIN_SWAP_FEE = 50_000L;

        boolean full() {
            return open >= MAX_OPEN;
        }

        int openCount() {
            return open;
        }

        /** The residual of credit id, 0 when it is settled or not kept. */
        long residual(long id) {
            byte[] r = recs.get(id);
            return r == null ? 0 : Recs.getLong(r, RESIDUAL);
        }

        boolean open(long id) {
            return residual(id) > 0;
        }

        /**
         * Lowers the residual of open credit id by u ≤ its residual (an applied or written-off debit); at 0 it is
         * settled. Anything else throws `state` before any change (Task 17 review).
         */
        void settle(long id, long u) {
            long left = residual(id) - u;
            if (!open(id) || left < 0) {
                throw Err.err("state", "settle");
            }
            byte[] r = recs.get(id);
            Recs.putLong(r, RESIDUAL, left);
            residuals -= u;
            if (left == 0) {
                open--;
            }
        }

        /** R1 (Decision 11): room for a toExchange credit of wallet w (`limit`). */
        void room(byte[] w) {
            int mine = 0;
            for (long id : recs.keySet()) {
                if (open(id) && Recs.cmp(recs.get(id), 1, w, 32) == 0) {
                    mine++;
                }
            }
            if (mine >= PER_WALLET || full() || mine > 0 && open >= MAX_OPEN - RESERVED) {
                throw Err.err("limit", "open credits");
            }
        }

        /** max(swapFee × u rounded up, 0.05) (R1, P2), without overflow below the ledger bound. */
        long swapFee(long u) {
            return Math.max(MIN_SWAP_FEE, u / ONE * swapFeePpm + (u % ONE * swapFeePpm + ONE - 1) / ONE);
        }

        /** Records credit nextCredit of kind for wallet (units, price at now), open; evicts settled records out of KEPT. */
        long open(int kind, byte[] wallet, long units, long price, long now) {
            byte[] r = new byte[CREDIT];
            r[0] = (byte) kind;
            System.arraycopy(wallet, 0, r, 1, 32);
            Recs.putLong(r, AMOUNT, units);
            Recs.putLong(r, 41, price);
            Recs.putLong(r, 49, now);
            Recs.putLong(r, RESIDUAL, units);
            long id = nextCredit++;
            recs.put(id, r);
            open++;
            residuals += units;
            for (java.util.Iterator<byte[]> it = recs.headMap(nextCredit - KEPT).values().iterator(); it.hasNext(); ) {
                if (Recs.getLong(it.next(), RESIDUAL) == 0) {
                    it.remove();
                }
            }
            return id;
        }

        /** The ExchangeCredit fields after bridge (creditId|kind|wallet|amount|price) of credit id as created (R3). */
        String creditFields(long id) {
            byte[] r = recs.get(id);
            return bar(id, r[0], Enc.of(Recs.slice(r, 1, 32)), Recs.getLong(r, AMOUNT), Recs.getLong(r, 41));
        }

        /** getCredit: the ExchangeCredit fields (creditId|kind|wallet|amount|price), then |time|residual; "" when not kept. */
        String creditText(long id) {
            byte[] r = recs.get(id);
            return r == null ? "" : bar(creditFields(id), Recs.getLong(r, 49), Recs.getLong(r, RESIDUAL));
        }

        // ---- buyback slices (Task 17) -----------------------------------------------------------

        static final long HOUR = 3_600_000L;
        static final int SLOTS = 168;
        static final long SLICE_MAX = 1_000_000_000L;
        long epoch;
        long slot = -1;
        long slice;

        /**
         * Consumes slot s (> slot, hours from t0), rolling the epoch first when s is in a later one (slice = floor6(fund /
         * 168)); returns the slice to move: min(slice, fund, SLICE_MAX), 0 while MAX_OPEN credits are open.
         */
        long slot(long s) {
            if (s / SLOTS > epoch) {
                epoch = s / SLOTS;
                slice = fund / SLOTS;
            }
            slot = s;
            return full() ? 0 : Math.min(Math.min(slice, fund), SLICE_MAX);
        }
    
        // ---- debits and shortfalls (Task 18) ---------------------------------------------------

        static final int RANGE = 64;
        static final long SWAP_FEE_CAP = 10_000L;
        /** The highest bridge fee rate a vote can set, 1 % in parts per million. */
        static final long BRIDGE_RATE_CAP = 10_000L;
        /** The next debit id to apply (strict ExchangeDebits fromId), the void and the paid debits counted. */
        long nextDebit;
        long voids;
        long paid;
        /** The shortfall counter, the last refused range's fromId and debit id (-1: none), the total written off. */
        long shortfalls;
        long sfFrom = -1;
        long sfDebit = -1;
        long writtenOff;
        /** The debit ids the last applied voidShortfall named in the refused range, kept until the refused range applies, then cleared (≤ RANGE). */
        long[] voided = new long[0];
        /**
         * The refused range's fromId each pending voidShortfall arrived under, by its key (Task 19, Task 18 review): it
         * names ids only while that range is still the refused one and pending; otherwise it applies as a no-op.
         * Entries of an older range are dropped when a new one arrives; at most 16 (Decisions.MAX_PENDING).
         */
        final java.util.TreeMap<String, Long> bound = new java.util.TreeMap<>();
        /** The migration target (new Token, new vault) and when its decision arrived (0: none). */
        byte[] migrationToken;
        byte[] migrationVault;
        long migrationAt;

        /**
         * Runs debit range d (each {debitId, creditId, kind, units}, wallet w[i]; spec §5.5.2, H2, P3, review M-4) over
         * the residuals as each earlier debit of the range leaves them. A debit is valid when its credit is open, 0 <
         * units ≤ its residual and the kinds match: kind 0 only against a credit of kind 0 or 1 and only to its wallet,
         * kind 1 to a maker (not the zero key), kind 2 only against a kind-2 credit (to buybackFund). A valid debit not
         * named by voidShortfall must fit its own credit's backing, EXCHANGE − the residuals of the other open credits;
         * the first that does not is a shortfall, returned with nothing changed. With apply false nothing ever changes;
         * with apply true (after a dry run gave -1) each valid debit lowers its credit's residual by its amount u and is
         * paid from EXCHANGE to its wallet or to buybackFund: in full when its backing covers it (named or not), else
         * (named, a bug) min(u, backing) with the rest written off (controller ruling, Task 18 fix round 1), so I5 stays
         * exact and EXCHANGE + loss = Σ residuals + written off (I23). A debit that pays nothing is void; all counted.
         * Returns -1.
         */
        long debits(long[][] d, byte[][] w, boolean apply) {
            java.util.TreeMap<Long, Long> left = new java.util.TreeMap<>();
            long ex = Math.max(0, of(EXCHANGE));
            long rs = residuals;
            for (int i = 0; i < d.length; i++) {
                long c = d[i][1];
                long k = d[i][2];
                long u = d[i][3];
                byte[] r = recs.get(c);
                long l = left.containsKey(c) ? left.get(c) : residual(c);
                boolean ok = l > 0 && u > 0 && u <= l && (k == 0 ? r[0] < 2 && Recs.cmp(r, 1, w[i], 32) == 0
                        : k == 1 ? !Arrays.equals(w[i], EXCHANGE) : r[0] == 2);
                boolean v = false;
                for (long x : voided) {
                    v |= x == d[i][0];
                }
                long b = ex - (rs - l);
                if (ok && !v && b < u) {
                    return d[i][0];
                }
                long p = ok ? Math.max(0, Math.min(u, b)) : 0;
                if (ok) {
                    left.put(c, l - u);
                    rs -= u;
                    ex -= p;
                }
                if (apply) {
                    if (ok) {
                        settle(c, u);
                        writtenOff += u - p;
                    }
                    if (p > 0) {
                        put(EXCHANGE, ex);
                        if (k == 2) {
                            fund += p;
                        } else {
                            pay(w[i], p);
                        }
                        paid++;
                    } else {
                        voids++;
                    }
                }
            }
            if (apply) {
                nextDebit = d[d.length - 1][0] + 1;
                voided = new long[0];
            }
            return -1;
        }

        /** Binds the voidShortfall of key to the refused range it arrives under (`limit` past 16 of them). */
        private void bind(String key) {
            for (java.util.Iterator<Long> it = bound.values().iterator(); it.hasNext(); ) {
                if (it.next() != sfFrom) {
                    it.remove();
                }
            }
            if (bound.size() >= 16 && !bound.containsKey(key)) {
                throw Err.err("limit", "pending");
            }
            bound.put(key, sfFrom);
        }

        /** The ids x of ids with lo ≤ x < lo + n, in order (n ≤ 0: none). */
        static long[] within(long[] ids, long lo, long n) {
            long[] k = new long[ids.length];
            int m = 0;
            for (long x : ids) {
                if (x >= lo && x - lo < n) {
                    k[m++] = x;
                }
            }
            return Arrays.copyOf(k, m);
        }

        /** Counts the shortfall of range from at debit id, once per (fromId, debitId) in a row. */
        void shortfall(long from, long id) {
            if (from != sfFrom || id != sfDebit) {
                shortfalls++;
                sfFrom = from;
                sfDebit = id;
            }
        }

        /** getShortfalls: count|fromId|debitId|voided (comma-joined)|writtenOff. */
        String shortfallsText() {
            StringBuilder b = new StringBuilder();
            for (long x : voided) {
                b.append(b.length() == 0 ? "" : ",").append(x);
            }
            return bar(shortfalls, sfFrom, sfDebit, b, Amt.dec(writtenOff));
        }

        // ---- parked balances (spec §5.5.2 "Parking") ----------------------------------------------

        /** The rows of one parking (bucket), the last buckets whose rows are kept, and the most buckets ever made. */
        static final int PARK = 256;
        static final int PARK_KEPT = 4;
        static final int MAX_BUCKETS = 8192;
        /** The root of bucket b at 32 × b. */
        byte[] parkRoots = Recs.EMPTY;
        /** The rows (key32 ‖ units8, the leaves) of the last PARK_KEPT buckets; units 0: taken back. */
        byte[] parkRows = Recs.EMPTY;
        /** The sum still parked, in 10^-6 units. */
        long parked;

        /** Parks only when the ledger holds at least MAX_HOLDERS − PARK users (the other conditions: parkNow). */
        void park() {
            if (holders() >= MAX_HOLDERS - PARK) {
                parkNow();
            }
        }

        /**
         * Moves the PARK smallest rows that may be parked (below 1 csUSDC, not EXCHANGE, no open allowance), by amount
         * and then by key, into bucket number parkRoots.length / 32, whose leaves are in the order of the keys. Nothing
         * with fewer than PARK such rows or with MAX_BUCKETS buckets. It refuses nothing and throws nothing.
         */
        void parkNow() {
            int bucket = parkRoots.length / 32;
            if (bucket >= MAX_BUCKETS) {
                return;
            }
            int n = bal.length / BAL;
            boolean[] may = new boolean[n];
            long[] u = new long[n];
            int m = 0;
            for (int i = 0; i < n; i++) {
                long x = Recs.getLong(bal, i * BAL + 32);
                if (x < ONE) {
                    byte[] k = Recs.slice(bal, i * BAL, 32);
                    if (!Arrays.equals(k, EXCHANGE) && spenders(k) == 0) {
                        may[i] = true;
                        u[m++] = x;
                    }
                }
            }
            if (m < PARK) {
                return;
            }
            Arrays.sort(u, 0, m);
            // all below the PARK-th amount, and of those equal to it the first `equal` in key order
            long cut = u[PARK - 1];
            int equal = PARK;
            for (int i = 0; u[i] < cut; i++) {
                equal--;
            }
            byte[] keep = new byte[bal.length - PARK * BAL];
            byte[] rows = new byte[PARK * BAL];
            byte[][] tree = new byte[PARK][];
            int taken = 0;
            int kept = 0;
            for (int i = 0; i < n; i++) {
                long x = Recs.getLong(bal, i * BAL + 32);
                if (may[i] && (x < cut || x == cut && equal-- > 0)) {
                    System.arraycopy(bal, i * BAL, rows, taken * BAL, BAL);
                    tree[taken++] = Enc.hash(Recs.slice(bal, i * BAL, BAL));
                    parked += x;
                } else {
                    System.arraycopy(bal, i * BAL, keep, kept++ * BAL, BAL);
                }
            }
            bal = keep;
            for (int w = PARK / 2; w > 0; w /= 2) {
                for (int i = 0; i < w; i++) {
                    tree[i] = Enc.hash(tree[2 * i], tree[2 * i + 1]);
                }
            }
            parkRoots = Recs.insert(parkRoots, 32, bucket, tree[0]);
            int old = Math.min(parkRows.length, (PARK_KEPT - 1) * PARK * BAL);
            byte[] r = new byte[old + rows.length];
            System.arraycopy(parkRows, parkRows.length - old, r, 0, old);
            System.arraycopy(rows, 0, r, old, rows.length);
            parkRows = r;
        }

        /** The lowest bucket whose rows are kept. */
        private long firstKept() {
            return parkRoots.length / 32 - parkRows.length / (PARK * BAL);
        }

        /**
         * Gives t the u units parked for owner k as leaf `index` of `bucket` (path: the 8 siblings, bottom first;
         * `proof`), t not EXCHANGE (`address`). The leaf becomes 32 zero bytes, so it pays once; a kept row gets units 0.
         * The supply does not change and no holder rule applies.
         */
        void unpark(byte[] k, byte[] t, long bucket, int index, long u, byte[] path) {
            arg(t);
            if (bucket < 0 || bucket >= parkRoots.length / 32 || index < 0 || index >= PARK) {
                throw Err.err("proof", "bucket");
            }
            int o = (int) bucket * 32;
            byte[] row = Recs.rec(BAL, k);
            Recs.putLong(row, 32, u);
            // up from the leaf as it was and as it will be (32 zero bytes), over the same siblings
            byte[] was = Enc.hash(row);
            byte[] node = new byte[32];
            for (int d = 0; d < 8; d++) {
                byte[] s = Recs.slice(path, d * 32, 32);
                boolean left = (index >> d & 1) == 0;
                was = left ? Enc.hash(was, s) : Enc.hash(s, was);
                node = left ? Enc.hash(node, s) : Enc.hash(s, node);
            }
            if (Recs.cmp(parkRoots, o, was, 32) != 0) {
                throw Err.err("proof", "parked");
            }
            System.arraycopy(node, 0, parkRoots, o, 32);
            if (bucket >= firstKept()) {
                Recs.putLong(parkRows, ((int) (bucket - firstKept()) * PARK + index) * BAL + 32, 0L);
            }
            parked -= u;
            pay(t, u);
        }

        /** getParkedInfo: buckets|MAX_BUCKETS|firstKept|parked (csUSDC). */
        String parkedInfo() {
            return bar(parkRoots.length / 32, MAX_BUCKETS, firstKept(), Amt.dec(parked));
        }

        /** getParked: the root as it is now; for a kept bucket 256 lines wallet|amount, "-" taken; "" for no bucket. */
        String parkedText(long bucket) {
            if (bucket < 0 || bucket >= parkRoots.length / 32) {
                return "";
            }
            StringBuilder b = new StringBuilder(Enc.of(Recs.slice(parkRoots, (int) bucket * 32, 32)));
            if (bucket >= firstKept()) {
                int from = (int) (bucket - firstKept()) * PARK;
                for (int i = from; i < from + PARK; i++) {
                    long u = Recs.getLong(parkRows, i * BAL + 32);
                    b.append('\n');
                    if (u == 0) {
                        b.append('-');
                    } else {
                        b.append(Enc.encode(Recs.slice(parkRows, i * BAL, 32))).append('|').append(Amt.dec(u));
                    }
                }
            }
            return b.toString();
        }
    }
