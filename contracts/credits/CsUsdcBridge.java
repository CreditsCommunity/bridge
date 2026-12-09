import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v1.ExtensionTokenStandard;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Map;
import java.util.TreeMap;

/**
 * CsUsdcBridge: csUSDC on Credits, issued against the USDC held by the UsdcVault on Polygon PoS.
 * Specification: docs/spec.md §5 (revision 8). Plan: docs/superpowers/plans/2026-12-08-credits-contract.md.
 *
 * Layout (plan Decision 1): constants, helpers, ledgers, bridge, registry, attestations, voting,
 * proofs, book, band, rewards, governance, pause, lifecycle, gate, outer methods. Every nested
 * class is static and never touches the SmartContract API: it takes the time, the caller and
 * every input as parameters, so the unit tests in tests/unit drive it without an executor.
 *
 * Determinism (byte-identical results on executor 1518 and the community executor): only
 * TreeMap/TreeSet/ArrayList/arrays in state, int constants instead of enums, no lambdas or streams
 * in state paths, no floating point except the one double given to sendTransaction.
 */
public class CsUsdcBridge extends SmartContract implements ExtensionTokenStandard {

    private static final long serialVersionUID = 1L;

    // =============================================================================================
    // Constants
    // =============================================================================================

    // Tunable compile-time constants: one line each, rewritten by tests/variants.py (Decision 5).
    static final long EVM_CHAIN_ID = 137L;
    static final long BOND_INITIAL = 100000L;
    static final long MIN_BOND = 50000L;
    static final long BOND_MIN_PAYMENT = 10000L;
    static final long WITHDRAWAL_BUCKET = 1024L;
    static final String USDC_TOKEN = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359";

    static final String NAME = "Credits Bridged USDC";
    static final String SYMBOL = "csUSDC";
    static final int DECIMALS = 6;

    // lifecycle states (§5.14)
    static final int ST_BOOTSTRAP = 0, ST_AWAITING = 1, ST_NORMAL = 2;

    // relayer statuses (§5.3)
    static final int RS_APPLIED = 0, RS_ACTIVE = 1, RS_INACTIVE = 2, RS_EXITING = 3, RS_EXITED = 4,
            RS_SLASHED = 5, RS_REJECTED = 6, RS_CANCELLED = 7;

    // one id per public state-changing method, for the state matrix (Gate)
    static final int M_TRANSFER = 0, M_TRANSFER_FROM = 1, M_APPROVE = 2;

    // bounds
    static final int MAX_ALLOWANCES = 20;          // non-zero spenders per owner (Decision 20)

    static IllegalStateException err(String prefix, String detail) {
        return new IllegalStateException(prefix + ": " + detail);
    }

    // =============================================================================================
    // Helpers
    // =============================================================================================

    /** Amounts and prices (§4.2): csUSDC, CS and prices at scale 6; units of 10^-6. */
    static final class Amt {
        static final BigDecimal ZERO = BigDecimal.ZERO.setScale(6);
        static final BigDecimal UNIT = new BigDecimal("0.000001");
        /** Largest csUSDC amount accepted anywhere: far above any USDC supply, below absurd values. */
        static final BigDecimal MAX_USDC = new BigDecimal("1000000000000000");
        /** Largest CS amount in one payment or one emitted transfer (L1: a double holds 15 digits). */
        static final BigDecimal MAX_CS = new BigDecimal("100000000");
        /** Largest price (csUSDC per CS): a price times MAX_CS stays below MAX_USDC. */
        static final BigDecimal MAX_PRICE = new BigDecimal("1000000");

        private Amt() {
        }

        /** v at scale 6 if 0 ≤ v ≤ max with at most 6 decimals (positive when positive is set). */
        private static BigDecimal checked(BigDecimal v, BigDecimal max, boolean positive, String what) {
            if (v == null) {
                throw err("amount", what + " missing");
            }
            if (positive ? v.signum() <= 0 : v.signum() < 0) {
                throw err("amount", what + (positive ? " must be positive" : " must not be negative"));
            }
            if (v.compareTo(max) > 0) {
                throw err("amount", what + " above " + max.toPlainString());
            }
            if (v.scale() > 6 && v.stripTrailingZeros().scale() > 6) {
                throw err("amount", what + " has more than 6 decimals");
            }
            return v.setScale(6, RoundingMode.UNNECESSARY);
        }

        /** A csUSDC amount: positive, at most 6 decimals, at most 10^15. */
        static BigDecimal usdc(BigDecimal v) {
            return checked(v, MAX_USDC, true, "csUSDC amount");
        }

        /** A csUSDC amount that may be zero (allowances). */
        static BigDecimal usdcOrZero(BigDecimal v) {
            return checked(v, MAX_USDC, false, "csUSDC amount");
        }

        /** A CS amount: positive, at most 6 decimals, at most 10^8. */
        static BigDecimal cs(BigDecimal v) {
            return checked(v, MAX_CS, true, "CS amount");
        }

        /** A price in csUSDC per CS: at least 0 (0 = no limit where allowed), at most 6 decimals. */
        static BigDecimal price(BigDecimal v) {
            return checked(v, MAX_PRICE, false, "price");
        }

        /** csUSDC (or a price) in 10^-6 units: the EVM amount, no rescaling (D23). */
        static BigInteger units(BigDecimal v) {
            return checked(v, MAX_USDC, false, "amount").unscaledValue();
        }

        /**
         * What one emitted transfer may carry of owed CS (L1): at most 10^8, rounded down to 6
         * decimals, lowered by 10^-6 while the double would carry more than intended.
         */
        static BigDecimal emittable(BigDecimal owed) {
            if (owed == null || owed.signum() <= 0) {
                return ZERO;
            }
            BigDecimal e = owed.min(MAX_CS).setScale(6, RoundingMode.DOWN);
            for (int i = 0; i < 3 && e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0; i++) {
                e = e.subtract(UNIT);
            }
            if (e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0) {
                throw err("amount", "not representable as a double: " + e.toPlainString());
            }
            return e.signum() > 0 ? e : ZERO;
        }
    }

    /** Base58 (Bitcoin alphabet) decoding of Credits addresses. Task 2 adds encoding and vectors. */
    static final class Base58 {
        static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
        private static final BigInteger RADIX = BigInteger.valueOf(58);

        private Base58() {
        }

        /** The bytes of s, or null when s is not base58. */
        static byte[] decode(String s) {
            if (s == null || s.isEmpty() || s.length() > 64) {
                return null;
            }
            BigInteger n = BigInteger.ZERO;
            int zeros = 0;
            boolean leading = true;
            for (int i = 0; i < s.length(); i++) {
                int d = ALPHABET.indexOf(s.charAt(i));
                if (d < 0) {
                    return null;
                }
                if (leading && d == 0) {
                    zeros++;
                } else {
                    leading = false;
                }
                n = n.multiply(RADIX).add(BigInteger.valueOf(d));
            }
            byte[] body = n.signum() == 0 ? new byte[0] : n.toByteArray();
            int skip = body.length > 1 && body[0] == 0 ? 1 : 0;     // BigInteger sign byte
            byte[] out = new byte[zeros + body.length - skip];
            System.arraycopy(body, skip, out, zeros, body.length - skip);
            return out;
        }
    }

    /** Address checks (§4.2). Task 2 adds the Polygon side and the edge cases. */
    static final class Addr {
        private Addr() {
        }

        /** A Credits address: base58 of exactly 32 bytes; returned unchanged. */
        static String credits(String s) {
            byte[] b = Base58.decode(s);
            if (b == null || b.length != 32) {
                throw err("address", "not a Credits address");
            }
            return s;
        }
    }

    /** Compact JSON with keys in the order they are put (Decision 21). Not stored in state. */
    static final class Json {
        private final StringBuilder sb = new StringBuilder("{");

        static Json obj() {
            return new Json();
        }

        private Json key(String k) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            quote(sb, k);
            sb.append(':');
            return this;
        }

        Json put(String k, String v) {
            key(k);
            if (v == null) {
                sb.append("null");
            } else {
                quote(sb, v);
            }
            return this;
        }

        Json put(String k, long v) {
            key(k);
            sb.append(v);
            return this;
        }

        /** An amount as a string of its plain decimal form. */
        Json put(String k, BigDecimal v) {
            return put(k, v == null ? null : v.toPlainString());
        }

        /** An already encoded JSON value. */
        Json raw(String k, String json) {
            key(k);
            sb.append(json);
            return this;
        }

        String end() {
            return sb.toString() + "}";
        }

        static void quote(StringBuilder out, String s) {
            out.append('"');
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if (c == '"' || c == '\\') {
                    out.append('\\').append(c);
                } else if (c < 0x20) {
                    String h = Integer.toHexString(c);
                    out.append("\\u");
                    for (int p = h.length(); p < 4; p++) {
                        out.append('0');
                    }
                    out.append(h);
                } else {
                    out.append(c);
                }
            }
            out.append('"');
        }
    }

    // =============================================================================================
    // Ledgers
    // =============================================================================================

    /**
     * csUSDC balances and allowances (§5.1, §5.4 Token). Zero balances and allowances are removed.
     * The caller validates addresses; amounts are validated here, before anything changes.
     */
    static final class Ledger implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        final TreeMap<String, BigDecimal> balances = new TreeMap<>();
        final TreeMap<String, TreeMap<String, BigDecimal>> allowed = new TreeMap<>();
        BigDecimal totalSupply = Amt.ZERO;

        BigDecimal balance(String who) {
            BigDecimal b = who == null ? null : balances.get(who);
            return b == null ? Amt.ZERO : b;
        }

        BigDecimal allowance(String owner, String spender) {
            TreeMap<String, BigDecimal> m = owner == null ? null : allowed.get(owner);
            BigDecimal a = m == null || spender == null ? null : m.get(spender);
            return a == null ? Amt.ZERO : a;
        }

        private void setBalance(String who, BigDecimal v) {
            if (v.signum() == 0) {
                balances.remove(who);
            } else {
                balances.put(who, v);
            }
        }

        /** Moves v from one holder to another; supply unchanged. A self-transfer changes nothing. */
        void transfer(String from, String to, BigDecimal v) {
            v = Amt.usdc(v);
            BigDecimal b = balance(from);
            if (b.compareTo(v) < 0) {
                throw err("amount", "balance " + b.toPlainString() + " below " + v.toPlainString());
            }
            if (from.equals(to)) {
                return;
            }
            setBalance(from, b.subtract(v));
            setBalance(to, balance(to).add(v));
        }

        /** transfer within the allowance the owner gave the spender; the allowance decreases by v. */
        void transferFrom(String spender, String from, String to, BigDecimal v) {
            v = Amt.usdc(v);
            BigDecimal a = allowance(from, spender);
            if (a.compareTo(v) < 0) {
                throw err("amount", "allowance " + a.toPlainString() + " below " + v.toPlainString());
            }
            transfer(from, to, v);
            putAllowance(from, spender, a.subtract(v));
        }

        /** Sets (not adds) the allowance; zero removes it; at most MAX_ALLOWANCES spenders per owner. */
        void approve(String owner, String spender, BigDecimal v) {
            v = Amt.usdcOrZero(v);
            TreeMap<String, BigDecimal> m = allowed.get(owner);
            if (v.signum() != 0 && m != null && !m.containsKey(spender) && m.size() >= MAX_ALLOWANCES) {
                throw err("limit", "at most " + MAX_ALLOWANCES + " spenders per owner");
            }
            putAllowance(owner, spender, v);
        }

        private void putAllowance(String owner, String spender, BigDecimal v) {
            TreeMap<String, BigDecimal> m = allowed.get(owner);
            if (v.signum() == 0) {
                if (m != null) {
                    m.remove(spender);
                    if (m.isEmpty()) {
                        allowed.remove(owner);
                    }
                }
                return;
            }
            if (m == null) {
                m = new TreeMap<>();
                allowed.put(owner, m);
            }
            m.put(spender, v);
        }

        void mint(String to, BigDecimal v) {
            v = Amt.usdc(v);
            setBalance(to, balance(to).add(v));
            totalSupply = totalSupply.add(v);
        }

        void burn(String from, BigDecimal v) {
            v = Amt.usdc(v);
            debit(from, v);
            totalSupply = totalSupply.subtract(v);
        }

        /** Takes v from a balance without changing the supply (escrow, fund moves). */
        void debit(String from, BigDecimal v) {
            v = Amt.usdc(v);
            BigDecimal b = balance(from);
            if (b.compareTo(v) < 0) {
                throw err("amount", "balance " + b.toPlainString() + " below " + v.toPlainString());
            }
            setBalance(from, b.subtract(v));
        }

        /** Adds v to a balance without changing the supply (escrow, fund moves). */
        void credit(String to, BigDecimal v) {
            v = Amt.usdc(v);
            setBalance(to, balance(to).add(v));
        }

        BigDecimal sumBalances() {
            BigDecimal s = Amt.ZERO;
            for (Map.Entry<String, BigDecimal> e : balances.entrySet()) {
                s = s.add(e.getValue());
            }
            return s;
        }
    }

    // =============================================================================================
    // Governance (parameters; Task 16 adds the rest)
    // =============================================================================================

    /** Governable parameters (§11). Task 16 adds the keys, the hard caps and validate. */
    static final class Params implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        BigDecimal bondAmount;      // CS bond for new applicants (D20)

        static Params initial() {
            Params p = new Params();
            p.bondAmount = BigDecimal.valueOf(BOND_INITIAL).setScale(6);
            return p;
        }
    }

    // =============================================================================================
    // Pause (Task 14 fills it)
    // =============================================================================================

    static final class PauseState implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        boolean on;
        boolean full;
    }

    // =============================================================================================
    // Lifecycle
    // =============================================================================================

    static final class Life implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        int state = ST_BOOTSTRAP;
        final long deployedAt;
        long lastTime;              // highest block time seen: time never goes back (Global Constraints)

        Life(long deployedAt) {
            this.deployedAt = deployedAt;
            this.lastTime = deployedAt;
        }

        /** now = max(block time, last seen time); records it. */
        long tick(long blockTime) {
            if (blockTime > lastTime) {
                lastTime = blockTime;
            }
            return lastTime;
        }
    }

    // =============================================================================================
    // Gate: the state matrix of §5.12
    // =============================================================================================

    static final class Gate {
        // condition bits: one lifecycle state, plus the modifiers that hold in Normal
        static final int C_BOOTSTRAP = 1, C_AWAITING = 2, C_NORMAL = 4, C_PAUSED = 8, C_FULL = 16,
                C_BLOCKED = 32, C_MIGRATION = 64;
        static final int ALL = C_BOOTSTRAP | C_AWAITING | C_NORMAL | C_PAUSED | C_FULL | C_BLOCKED | C_MIGRATION;

        private Gate() {
        }

        /** The conditions under which a method is open. Each task adds the rows of its methods. */
        static int row(int method) {
            switch (method) {
                case M_TRANSFER:
                case M_TRANSFER_FROM:
                case M_APPROVE:
                    return ALL;
                default:
                    return 0;
            }
        }

        static int conditions(Life life, PauseState pause) {
            switch (life.state) {
                case ST_BOOTSTRAP:
                    return C_BOOTSTRAP;
                case ST_AWAITING:
                    return C_AWAITING;
                default:
                    int c = C_NORMAL;
                    if (pause.on) {
                        c |= pause.full ? C_PAUSED | C_FULL : C_PAUSED;
                    }
                    return c;
            }
        }

        static void check(int method, Life life, PauseState pause, long now) {
            int row = row(method);
            int c = conditions(life, pause);
            int state = c & (C_BOOTSTRAP | C_AWAITING | C_NORMAL);
            if ((row & state) == 0) {
                throw err("state", "not open in this state");
            }
            if ((c & C_BLOCKED) != 0 && (row & C_BLOCKED) == 0) {
                throw err("blocked", "not open while blocked");
            }
            if ((c & C_PAUSED) != 0 && (row & C_PAUSED) == 0) {
                throw err("paused", "not open while paused");
            }
            if ((c & C_FULL) != 0 && (row & C_FULL) == 0) {
                throw err("paused", "not open during a full pause");
            }
        }
    }

    // =============================================================================================
    // Outer contract: state and methods
    // =============================================================================================

    private final Life life;
    private final Params params;
    private final Ledger ledger = new Ledger();
    private final PauseState pause = new PauseState();

    public CsUsdcBridge() {
        super();
        life = new Life(getBlockchainTimeMills());
        params = Params.initial();
    }

    /** Start of every state-changing method: the time read once, lazy updates, the state matrix. */
    private long begin(int method) {
        long now = life.tick(getBlockchainTimeMills());
        Gate.check(method, life, pause, now);
        return now;
    }

    private String target(String to) {
        String t = Addr.credits(to);
        if (t.equals(contractAddress)) {
            throw err("address", "the contract itself");
        }
        return t;
    }

    // ---- Token (standard v1, §5.4) --------------------------------------------------------------

    @Override
    @Getter
    public String getName() {
        return NAME;
    }

    @Override
    @Getter
    public String getSymbol() {
        return SYMBOL;
    }

    @Override
    @Getter
    public int getDecimal() {
        return DECIMALS;
    }

    @Override
    @Getter
    public BigDecimal totalSupply() {
        return ledger.totalSupply;
    }

    @Override
    @Getter
    public BigDecimal balanceOf(String owner) {
        return ledger.balance(owner);
    }

    @Override
    @Getter
    public BigDecimal allowance(String owner, String spender) {
        return ledger.allowance(owner, spender);
    }

    @Override
    public boolean transfer(String to, BigDecimal amount) {
        begin(M_TRANSFER);
        ledger.transfer(initiator, target(to), amount);
        return true;
    }

    @Override
    public boolean transferFrom(String from, String to, BigDecimal amount) {
        begin(M_TRANSFER_FROM);
        String f = Addr.credits(from);
        ledger.transferFrom(initiator, f, target(to), amount);
        return true;
    }

    @Override
    public void approve(String spender, BigDecimal amount) {
        begin(M_APPROVE);
        ledger.approve(initiator, Addr.credits(spender), amount);
    }

    /** Always refused: csUSDC is burnt only by burnForEvm, which records the withdrawal. */
    @Override
    public boolean burn(BigDecimal amount) {
        throw err("use burnForEvm", "burn records no withdrawal");
    }

    /** Always refused: there is no admin. */
    @Override
    public boolean setFrozen(boolean frozen) {
        throw err("state", "no admin");
    }

    @Override
    public void register() {
    }

    /** Incoming CS (§5.5). Until Task 3 every payment is refused, so the node returns the CS. */
    @Override
    public String payable(BigDecimal amount, byte[] userData) {
        throw err("state", "not yet");
    }

    // ---- Getters for relayers and tests ----------------------------------------------------------

    /** The block time the contract sees (for tests and relayers). */
    @Getter
    public long getTime() {
        return getBlockchainTimeMills();
    }

    /**
     * Every account of the two ledgers (§10 I4, I5): csUSDC (supply, balances, bid escrow, fund) and
     * CS (claimable, ask escrow, bonds, bond deposits, slash reserve, dust, liabilities). Areas not
     * built yet report 0. It iterates the balances, so it is a getter only.
     */
    @Getter
    public String getAccounts() {
        return Json.obj()
                .put("supply", ledger.totalSupply)
                .put("balances", ledger.sumBalances())
                .put("bidEscrow", Amt.ZERO)
                .put("fund", Amt.ZERO)
                .put("csClaimable", Amt.ZERO)
                .put("asksEscrow", Amt.ZERO)
                .put("bonds", Amt.ZERO)
                .put("bondDeposits", Amt.ZERO)
                .put("reserve", Amt.ZERO)
                .put("dust", Amt.ZERO)
                .put("csLiabilities", Amt.ZERO)
                .end();
    }
}
