//! module: GovParams
//! requires: Cert Enc Err
    /**
     * What Gov checks of a proposal (spec §5.9.3; plan Task 32): the kind table, who a decision goes to (Decision 5 as
     * revised: Rewards is the eighth target), the threshold, the window class and the FORMAT of key and value. Gov repeats no
     * hard cap: the targets and the vault enforce them (§5.4 "Delays and caps in the target"); only the band parameters and
     * the price, which no contract receives, are range-checked here (§11). A format error is `mismatch`, a text that is too
     * long `limit`, a value outside a hard range `cap`.
     */
    static final class GovParams {
        static final int K_PARAM = 1, K_ADMIT = 2, K_RETIRE = 3, K_PRICE = 4, K_CAP = 5, K_GAS = 6, K_MIN_DEPOSIT = 7,
            K_BOND = 8, K_BLOCK = 9, K_MIGRATION = 10, K_CONFLICT = 11, K_RESERVE = 12, K_VOID = 13, K_BOND_RELEASE = 14;
        static final String[] KINDS = {"", "param", "admitVersion", "retireVersion", "price", "cap", "gasParams", "minDeposit",
            "bond", "block", "migration", "conflict", "reserve", "voidShortfall", "bondRelease"};
        /** The decision targets in the table order of `decisions.<target>`; bit i of a mask is TARGETS[i]. */
        static final String[] TARGETS = {"Token", "Custody", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards"};
        static final int TOKEN = 1, CUSTODY = 2, REGISTRY = 4, ATTEST = 8, TALLY = 16, BONDS = 32, MINT = 64, REWARDS = 128;
        /** The governable `param` keys (minDeposit has its own kind) and the targets that hold each. */
        static final String[] PARAMS = {"bridgeFee", "swapFee", "minWithdrawal", "conversionRate", "conversionMin",
            "conversionMax", "bandDown", "bandUp", "bandMinTrade", "bandIdleDays", "ownerShare", "delegationMin", "minDonors",
            "maxDonorShare", "creditsConfirmations", "bridgeFeeRate"};
        private static final int[] HELD = {TOKEN | MINT, TOKEN | MINT, TOKEN, MINT, MINT, MINT, 0, 0, 0, 0, REWARDS, ATTEST,
            ATTEST, ATTEST, CUSTODY, TOKEN | MINT};
        /** The band parameters Gov executes for the relayers' BandDay: PARAMS[BAND0 .. BAND0 + 3]. */
        static final int BAND0 = 6;
        static final int MAX_KEY = 80;
        static final int MAX_VALUE = 120;
        static final int MAX_IDS = 64;
        /** A voidShortfall value is at most 64 debit ids of up to 19 digits, comma-joined. */
        static final int MAX_VOID_VALUE = 1279;
        static final int MAX_LIST = 1203;
        static final int MAX_ENTRIES = 16;

        private GovParams() {
        }

        static int kind(String name) {
            for (int i = 1; i < KINDS.length; i++) {
                if (KINDS[i].equals(name)) {
                    return i;
                }
            }
            throw Err.err("mismatch", "kind");
        }

        static int param(String key) {
            for (int i = 0; i < PARAMS.length; i++) {
                if (PARAMS[i].equals(key)) {
                    return i;
                }
            }
            return -1;
        }

        /** The mask of decision targets of a proposal (0: it targets none, only Gov's records and getters). */
        static int targets(int kind, String key) {
            switch (kind) {
                case K_PARAM:
                    int i = param(key);
                    return i < 0 ? 0 : HELD[i];
                case K_ADMIT:
                case K_RETIRE:
                    return REGISTRY | ATTEST | TALLY | REWARDS;
                case K_MIN_DEPOSIT:
                case K_CONFLICT:
                    return MINT;
                case K_BOND:
                case K_RESERVE:
                case K_BOND_RELEASE:
                    return BONDS;
                case K_BLOCK:
                    return TOKEN | REGISTRY | ATTEST | TALLY | BONDS | MINT | REWARDS;
                case K_MIGRATION:
                case K_VOID:
                    return TOKEN;
                default:
                    return 0;
            }
        }

        /** The executed vault actions `getApproved` lists, each with its own per-kind seq (Task 33). */
        static boolean vaultKind(int kind) {
            return kind == K_CAP || kind == K_BLOCK || kind == K_MIGRATION || kind == K_GAS || kind == K_MIN_DEPOSIT;
        }

        /** Two thirds (D4, D20, D22, N3) for cap, bond, reserve, minDeposit, voidShortfall and minWithdrawal; else a majority. */
        static boolean twoThirds(int kind, String key) {
            return kind == K_CAP || kind == K_BOND || kind == K_RESERVE || kind == K_MIN_DEPOSIT || kind == K_VOID
                    || kind == K_PARAM && key.equals("minWithdrawal");
        }

        /**
         * Whether a decision may execute from passedAt rather than from the end of the vote: the kinds whose target applies
         * them at once (versions, block, bond, minDeposit, the conflict, an `uphold` or `cancel` of the reserve); a risk-lowering
         * price or cap is decided by the caller. The others wait for the end of the vote (their targets hold the 7 days).
         */
        static boolean immediate(int kind, String value) {
            return kind == K_ADMIT || kind == K_RETIRE || kind == K_BLOCK || kind == K_BOND || kind == K_MIN_DEPOSIT
                    || kind == K_CONFLICT || kind == K_RESERVE && (value.equals("uphold") || value.equals("cancel"));
        }

        /** Printable ASCII of at most max characters: `limit`, `mismatch`. */
        static void text(String s, int max, String what) {
            if (s.length() > max) {
                throw Err.err("limit", what);
            }
            for (int i = 0; i < s.length(); i++) {
                if (s.charAt(i) < 0x20 || s.charAt(i) > 0x7e) {
                    throw Err.err("mismatch", what);
                }
            }
        }

        private static void need(boolean ok, String what) {
            if (!ok) {
                throw Err.err("mismatch", what);
            }
        }

        /** A plain decimal of at most 6 decimals, in 10^-6 units (`mismatch`). */
        static long micro(String v) {
            need(v.matches("[0-9]{1,12}(\\.[0-9]{1,6})?"), "decimal");
            return new java.math.BigDecimal(v).movePointRight(6).longValue();
        }

        private static void range(long v, long lo, long hi, String what) {
            if (v < lo || v > hi) {
                throw Err.err("cap", what);
            }
        }

        /** The value of a band parameter or the price in its stored unit (10^-6, whole days for the idle days), after its range (`cap`). */
        static long band(int i, String value) {
            long v;
            if (i == BAND0 + 3) {
                need(value.matches("[0-9]{1,2}"), "decimal");
                v = Long.parseLong(value);
                range(v, 1, 30, PARAMS[i]);
                return v;
            }
            v = micro(value);
            if (i == BAND0) {
                range(v, 10_000, 200_000, PARAMS[i]);
            } else if (i == BAND0 + 1) {
                range(v, 50_000, 1_000_000, PARAMS[i]);
            } else if (v != 10_000_000L && v != 100_000_000L && v != 1_000_000_000L && v != 10_000_000_000L) {
                throw Err.err("cap", PARAMS[i]);
            }
            return v;
        }

        private static void empty(String s, String what) {
            need(s.isEmpty(), what);
        }

        /** A canonical Credits address that is not the zero key (`address`). */
        static byte[] wallet(String s) {
            byte[] k = Enc.key(s);
            if (Enc.isZero(k)) {
                throw Err.err("address", "zero");
            }
            return k;
        }

        /**
         * The format of a `reimburse` list (spec §5.9.3, §5.6.4): 1 to 16 `wallet:amount` entries, wallets sorted by raw key
         * and distinct, amounts CS with exactly 6 decimals and at least 0.001; Bonds re-checks the sum against the reserve.
         */
        static void list(String list) {
            need(list.length() <= MAX_LIST, "list");
            String[] es = list.split(",", -1);
            need(es.length <= MAX_ENTRIES, "list");
            byte[] prev = null;
            for (String e : es) {
                int c = e.indexOf(':');
                need(c > 0 && e.substring(c + 1).matches("[0-9]{1,9}\\.[0-9]{6}")
                        && Long.parseLong(e.substring(c + 1).replace(".", "")) >= 1000, "list");
                byte[] w = wallet(e.substring(0, c));
                need(prev == null || Recs.cmp(prev, 0, w, 32) < 0, "list");
                prev = w;
            }
        }

        /**
         * The format of key and value for kind (the text bounds are the caller's): `mismatch`, `address`, `cap` (the band
         * parameters and the price only). Needs no state; the state rules (a version admitted already, the block) are Gov's.
         */
        static void format(int kind, String key, String value) {
            switch (kind) {
                case K_PARAM:
                    int i = param(key);
                    need(i >= 0, "param");
                    if (i >= BAND0 && i < BAND0 + 4) {
                        band(i, value);
                    } else if (i == 12 || i == 14) {
                        need(value.matches("[0-9]{1,5}"), "integer");
                    } else {
                        micro(value);
                    }
                    return;
                case K_ADMIT:
                case K_RETIRE:
                    empty(value, "value");
                    need(!key.isEmpty() && key.length() <= Genesis.MAX_VERSION_LENGTH, "version");
                    for (int j = 0; j < key.length(); j++) {
                        need(key.charAt(j) > 0x20 && key.charAt(j) < 0x7f, "version");
                    }
                    return;
                case K_PRICE:
                    empty(key, "key");
                    range(micro(value), 1, Long.MAX_VALUE, "price");
                    return;
                case K_CAP:
                    empty(key, "key");
                    need(value.matches("[0-9.]{1,13}\\|[0-9.]{1,13}"), "cap|dailyCap");
                    micro(value.substring(0, value.indexOf('|')));
                    micro(value.substring(value.indexOf('|') + 1));
                    return;
                case K_GAS:
                    empty(key, "key");
                    need(value.matches("(0|[1-9][0-9]{0,29})(\\|(0|[1-9][0-9]{0,29})){4}"), "gasParams");
                    return;
                case K_MIN_DEPOSIT:
                    empty(key, "key");
                    micro(value);
                    return;
                case K_BOND:
                    empty(key, "key");
                    need(value.matches("[0-9]{1,9}\\.[0-9]{6}"), "bond");
                    return;
                case K_BLOCK:
                    empty(key, "key");
                    empty(value, "value");
                    return;
                case K_MIGRATION:
                    wallet(key);
                    Enc.evm20(value);
                    return;
                case K_CONFLICT:
                    need(key.matches("[0-9]{1,18}") && value.matches("0x[0-9a-f]{64}"), "conflict");
                    return;
                case K_RESERVE:
                    if (value.equals("uphold") || value.equals("cancel")) {
                        need(key.matches("[0-9]{1,18}"), "reserve");
                    } else if (value.startsWith("reimburse|")) {
                        need(value.matches("reimburse\\|0x[0-9a-f]{64}"), "reserve");
                        if (!key.equals("pool")) {
                            wallet(key);
                        }
                    } else {
                        need(value.equals("return") || value.equals("prover"), "reserve");
                        need(key.matches("[0-9]{1,18}:" + value.charAt(0) + ""), "reserve");     // a slashId and r or p, one subject each
                    }
                    return;
                case K_VOID:
                    empty(key, "key");
                    need(value.matches("(0|[1-9][0-9]{0,18})(,(0|[1-9][0-9]{0,18})){0,63}"), "ids");
                    return;
                default:
                    if (!key.equals("final")) {
                        wallet(key);
                    }
                    empty(value, "value");
            }
        }
    }
