import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v1.ExtensionTokenStandard;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcToken (spec §5.5, §5.10, §5.14; plan Tasks 15-19): the csUSDC ledger with the EXCHANGE account, allowances,
 * supply, dust and buybackFund; the applied mint orders; the credit records to Exchange; Token's parameters; the vault
 * view; the signer-set copy; the block. Token standard v1; getters answer `|` text (no Json). Task 15 builds the
 * ledger and the holder policy, the genesis, the vault view, MintOrder (with its kind-1 credit) and the block;
 * Task 16 burnForEvm and the burn requests; Task 17 toExchange, the credit records of kinds 0-2 and the buyback slices;
 * ExchangeDebits, the other decisions and migrate (Task 18), pause and approveUnpause (Task 19) answer `state: todo`
 * until then (B3).
 */
public class CsUsdcToken extends SmartContract implements ExtensionTokenStandard {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    static final String USDC_TOKEN = "";
    static final long HOLDER_CAP = 20000L;
    /** The genesis cap while the founders reach T (spec §5.14 step 6, legacy LinkPayload; MAX_CAP is above it). */
    static final long FOUNDER_CAP = 20_000_000_000L;
    /** Decision kinds Token receives (plan Decision 5). */
    static final int K_PARAM = 1;
    static final int K_BLOCK = 9;
    static final int K_MIGRATION = 10;
    static final int K_VOID_SHORTFALL = 13;
    /** Channel ends in table order (spec §7.11): mintOrders t, burns s, credits s, debits t, sets t, flags.token s, decisions.token t. */
    static final String[] CHANNELS = {"mintOrders", "burns", "credits", "debits", "sets", "flags.token", "decisions.token"};
    static final int[] ROLES = {Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.TARGET};
    static final int MINT_ORDERS = 0;
    static final int BURNS = 1;
    static final int CREDITS = 2;
    static final int SETS = 4;
    static final int DECISIONS = 6;

    final Core core = new Core();
    final Ledger ledger = new Ledger();
    final VaultView view = new VaultView();
    final Decisions decisions = new Decisions();
    final Chan[] ends = new Chan[CHANNELS.length];
    /** Received Decision proposal ids (counting only, Decision 18). */
    final SeqWin decisionWin = new SeqWin();
    final Snap snap = new Snap();
    /** The last 16 proposal ids (+1) applied below the decisions window, so not counted (getCertDone: late). */
    final long[] late = new long[16];
    int lateAt;

    public CsUsdcToken() {
        super();
        for (int i = 0; i < ends.length; i++) {
            ends[i] = new Chan(CHANNELS[i]);
        }
    }

    private static byte[] bridge() {
        if (REGISTRY_KEY.isEmpty()) {
            throw Err.err("state", "registry");
        }
        return Enc.credits(REGISTRY_KEY);
    }

    private boolean linked() {
        return core.state == Core.ST_NORMAL;
    }

    /**
     * Token's rows of the state matrix (spec §5.12): Unlinked before the genesis, then Normal, with the block on top
     * (the two pause levels come with Task 19). OPEN: open before the genesis (relay, which accepts only Genesis
     * there); NOT_BLOCKED: closed by the block (toExchange). Every other method needs the genesis (`state`).
     */
    static final int OPEN = 1;
    static final int NOT_BLOCKED = 2;

    /**
     * The lazy work (§5.2), each update charged before its change: the hourly snapshot (due, charged, taken), the
     * buyback slot of the hour (charged, then Ledger.slot: one slice of kind 2 to EXCHANGE, D1, also while blocked,
     * §5.5.5) and the decisions that are due. Then the gate (§5.12; row: OPEN, NOT_BLOCKED). The pause (Task 19) will
     * skip the slice.
     */
    private long begin(int row) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {ledger.supply, Math.max(0, ledger.of(Ledger.EXCHANGE)), ledger.dust, ledger.fund,
                ledger.residuals, ledger.nextCredit, linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            long s = (now - core.genesis.t0) / Ledger.HOUR;
            if (s > ledger.slot && b.take()) {
                long u = ledger.slot(s);
                if (u > 0) {
                    ledger.fund -= u;
                    ledger.settle(Ledger.EXCHANGE, u);
                    record(2, Ledger.EXCHANGE, u, 0, now);
                }
            }
            decisions.runDue(now, false, ledger, b);
        } else if ((row & OPEN) == 0) {
            throw Err.err("state", "closed");
        }
        if (ledger.blocked && (row & NOT_BLOCKED) != 0) {
            throw Err.err("blocked", "closed");
        }
        return now;
    }

    /** A recipient: a canonical Credits key, not EXCHANGE, not one of the nine bridge contracts (`address`). */
    private byte[] to(String s) {
        byte[] k = Enc.key(s);
        GenesisData g = core.genesis;
        for (byte[] x : new byte[][] {g.bridge, g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds, g.mint,
            Enc.key(contractAddress)}) {
            if (Arrays.equals(k, x)) {
                throw Err.err("address", "bridge");
            }
        }
        return k;
    }

    /** The `|`-join of parts: Token's text getters and record fields (lever 3). */
    static String bar(Object... a) {
        StringBuilder b = new StringBuilder();
        for (Object x : a) {
            b.append('|').append(x);
        }
        return b.substring(1);
    }

    /** The `|`-join of amounts in 10^-6 units as decimals. */
    static String decs(long... v) {
        Object[] a = new Object[v.length];
        for (int i = 0; i < v.length; i++) {
            a[i] = Amt.dec(v[i]);
        }
        return bar(a);
    }

    /** A rule of Tasks 16-19 not built yet (B3). */
    private static IllegalStateException todo() {
        return Err.err("state", "todo");
    }

    // ---- token standard (§5.5.2) ---------------------------------------------------------------

    @Override
    @Getter
    public String getName() {
        return "Credits Bridged USDC";
    }

    @Override
    @Getter
    public String getSymbol() {
        return "csUSDC";
    }

    @Override
    @Getter
    public int getDecimal() {
        return 6;
    }

    @Override
    @Getter
    public BigDecimal totalSupply() {
        return BigDecimal.valueOf(ledger.supply, 6);
    }

    @Override
    @Getter
    public BigDecimal balanceOf(String owner) {
        byte[] k = Enc.keyOrNull(owner);
        return BigDecimal.valueOf(k == null ? 0 : ledger.balance(k), 6);
    }

    @Override
    @Getter
    public BigDecimal allowance(String owner, String spender) {
        byte[] o = Enc.keyOrNull(owner);
        byte[] s = Enc.keyOrNull(spender);
        return new BigDecimal(o == null || s == null ? BigInteger.ZERO : ledger.allowance(o, s), 6);
    }

    @Override
    public boolean transfer(String to, BigDecimal amount) {
        begin(0);
        ledger.transfer(Enc.key(initiator), to(to), Ledger.units(amount));
        return true;
    }

    @Override
    public boolean transferFrom(String from, String to, BigDecimal amount) {
        begin(0);
        ledger.transferFrom(Enc.key(initiator), Enc.key(from), to(to), Ledger.units(amount));
        return true;
    }

    @Override
    public void approve(String spender, BigDecimal amount) {
        begin(0);
        ledger.approve(Enc.key(initiator), Enc.key(spender), Amt.usdcOrZero(amount).unscaledValue());
    }

    /** Always refused: csUSDC is burnt only by burnForEvm, which records the withdrawal. */
    @Override
    public boolean burn(BigDecimal amount) {
        throw Err.err("use burnForEvm", "burn");
    }

    /** Always refused: there is no admin. */
    @Override
    public boolean setFrozen(boolean frozen) {
        throw Err.err("state", "admin");
    }

    @Override
    public void register() {
    }

    /** Token holds no CS: every payment throws, so the node returns it (§5.2). */
    @Override
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    // ---- methods of Tasks 16-19 (B3) -----------------------------------------------------------

    /**
     * burnForEvm(amount, evmAddress) (U; spec §5.5.4, revision 8's checks): the caller first (its key); amount ≥
     * minWithdrawal and above the fee (`amount`); net = amount − bridgeFee (no fee while blocked) ≤ vaultView.dailyCap
     * (`cap`: a larger withdrawal is split); evmAddress lowercase 0x + 40 hex, not zero, not the vault, not USDC_TOKEN
     * (`address`); a balance of amount (`amount`). Every check before any change. The fee to buybackFund, the net
     * burnt; burn request w of kind 0 (from = the caller, creditsTo and fallback zero) recorded and added to the
     * `burns` source end, its leaf hashStruct(Burn) computed here from the stored record (R3). Never refused for the
     * relayers' sake (N2). The pause rows come with Task 19. Returns w, the withdrawal id.
     */
    public long burnForEvm(BigDecimal amount, String evmAddress) {
        long now = begin(0);
        byte[] from = Enc.key(initiator);
        long a = Ledger.units(amount);
        long fee = ledger.blocked ? 0 : ledger.bridgeFee;
        if (a < ledger.minWithdrawal || a <= fee) {
            throw Err.err("amount", "minimum");
        }
        if (a - fee > view.dailyCap) {
            throw Err.err("cap", "daily cap");
        }
        byte[] to = Enc.evm20(evmAddress);
        if (evmAddress.equals(core.genesis.vault) || evmAddress.equals(USDC_TOKEN)) {
            throw Err.err("address", "vault");
        }
        ledger.burn(from, a, fee);
        return burn(0, from, to, a - fee, new byte[32], new byte[20], now);
    }

    /** Records burn request w (burnForEvm; migrate in Task 18) and adds it to the `burns` source end (R3 leaf). */
    private long burn(int kind, byte[] from, byte[] to, long net, byte[] creditsTo, byte[] fallback, long now) {
        long w = ledger.addBurn(kind, from, to, net, creditsTo, fallback, now);
        String t = ledger.burnText(w);
        ends[BURNS].add(Long.toString(w), Cert.hashStruct(Cert.parse("Burn", t.substring(0, t.lastIndexOf('|')), "", bridge())));
        return w;
    }

    public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress) {
        begin(0);
        throw todo();
    }

    /**
     * toExchange(amount, maxPrice) (U; spec §5.5.2, R1, P2, P3; Normal, not blocked, the pause with Task 19): 1 ≤ amount ≤
     * vaultView.dailyCap and maxPrice 0-10^6 (0 = any), at most 6 decimals (`amount`); the R1 room (`limit`, Decision
     * 11); a balance of amount (`amount`). Every check before any change. The swap fee max(swapFee × amount, 0.05) on
     * the whole amount to buybackFund, the rest from the caller to EXCHANGE (I5: once), recorded as credit k of kind 0
     * (the caller, the rest, maxPrice) on the `credits` source end. Returns k.
     */
    public long toExchange(BigDecimal amount, BigDecimal maxPrice) {
        long now = begin(NOT_BLOCKED);
        byte[] w = Enc.key(initiator);
        long a = Ledger.units(amount);
        if (a < Ledger.ONE || a > view.dailyCap) {
            throw Err.err("amount", "bounds");
        }
        long p = Amt.price(maxPrice).unscaledValue().longValue();
        ledger.room(w);
        long fee = ledger.swapFee(a);
        ledger.burn(w, a, fee);
        ledger.credit(Ledger.EXCHANGE, a - fee);
        return record(0, w, a - fee, p, now);
    }

    /** Opens credit k (kind, wallet, units, price) and adds it to the `credits` source end: hashStruct(ExchangeCredit) of the record as created (R3). */
    private long record(int kind, byte[] w, long u, long price, long now) {
        long k = ledger.open(kind, w, u, price, now);
        ends[CREDITS].add(Long.toString(k), Cert.hashStruct(Cert.parse("ExchangeCredit", ledger.creditFields(k), "", bridge())));
        return k;
    }

    public String pause(String reason) {
        begin(0);
        throw todo();
    }

    public String approveUnpause(long nonce, boolean unfounded) {
        begin(0);
        throw todo();
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, then the cap rules: cap ≤ 20,000
     * while the founders reach T, as every set 0 does, dailyCap ≤ cap / 5, `cap`; the vault view starts from its cap
     * and daily cap, L7); then SignerSet (`sets` target end), VaultView (T, the held view), MintOrder (T, below) and
     * Decision (`decisions.token` target end; one applied below its proposalId window answers `late` in getCertDone).
     * ExchangeDebits answers `state: todo` until Task 18; Mint and every other type `state` (N15).
     *
     * MintOrder (spec §5.5.3): Ledger.order checks the window (`done`, `limit` beyond it, never recorded), the hard caps
     * (`cap`) and to (`address`). Then net to `to`, fee to buybackFund, conversion to EXCHANGE with a credit of kind 1
     * (to, conversion, maxCsPrice), or with the net while MAX_OPEN credits are open (N1); while blocked the whole
     * amount to `to` (review C-2). Never refused by a table (N1). `mintOrders` target end.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(OPEN);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            GenesisData g = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, SET0_HASH);
            if (g.cap > FOUNDER_CAP || g.dailyCap > g.cap / 5) {
                throw Err.err("cap", "genesis");
            }
            core.genesis = g;
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            core.state = Core.ST_NORMAL;
            view.cap = g.cap;
            view.dailyCap = g.dailyCap;
            view.at = now;
            return "applied";
        }
        if (!linked()) {
            throw Err.err("state", "genesis");
        }
        String key = Cert.key(c);
        if (c.type == Cert.C_SIGNER_SET) {
            String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c,
                    payload, sigs, now);
            ends[SETS].add(key, Cert.hashStruct(c));
            return r;
        }
        if (c.type == Cert.C_EXCHANGE_DEBITS) {
            throw todo();
        }
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        switch (c.type) {
            case Cert.C_VAULT_VIEW:
                Cert.need(mask, core.copy.t());
                if (!view.apply(c, core.copy.nonce, now)) {
                    throw Err.err("done", "hour");
                }
                return "applied";
            case Cert.C_MINT_ORDER:
                Cert.need(mask, core.copy.t());
                byte[] to = c.b32(1);
                long net = c.units(2);
                long fee = c.units(3);
                long conv = c.units(4);
                ledger.order(c.u64(0), to, net, fee, conv);
                if (ledger.blocked) {
                    net += fee + conv;
                    fee = 0;
                    conv = 0;
                } else if (ledger.full()) {
                    net += conv;
                    conv = 0;
                }
                ledger.credit(to, net);
                ledger.toFund(fee);
                if (conv > 0) {
                    ledger.credit(Ledger.EXCHANGE, conv);
                    record(1, to, conv, c.u64(5), now);
                }
                ends[MINT_ORDERS].add(key, Cert.hashStruct(c));
                return "applied";
            case Cert.C_DECISION:
                String r = decisions.receive(c, payload, mask, m.signers.length, now, false, ledger);
                if (decisionWin.first(c.u64(0))) {
                    ends[DECISIONS].add(key, Cert.hashStruct(c));
                } else {
                    late[lateAt++ & 15] = c.u64(0) + 1;
                }
                return r;
            default:
                throw Err.err("state", "type");
        }
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|blocked|blockedAt|copyNonce|holders|t0. */
    @Getter
    public String getState() {
        boolean l = linked();
        return bar(core.state, ledger.blocked ? 1 : 0, ledger.blockedAt, l ? core.copy.nonce : -1, ledger.holders(),
                l ? core.genesis.t0 : -1);
    }

    /** holders|allowances|openCredits|keptCredits|pending|subjects, each n/bound. */
    @Getter
    public String getBounds() {
        return ledger.holders() + "/" + Ledger.MAX_HOLDERS + "|" + ledger.allow.length / Ledger.ALW + "/"
                + Ledger.MAX_ALLOWANCES + "|" + ledger.open + "/" + Ledger.MAX_OPEN + "|" + ledger.recs.size() + "/"
                + (Ledger.MAX_OPEN + Ledger.KEPT) + "|" + decisions.pending.size() + "/" + Decisions.MAX_PENDING + "|"
                + decisions.seqs.last.size() + "/" + Decisions.MAX_SUBJECTS;
    }

    /** Token's ledgers: supply|exchange|dust|fund|residuals (I5: supply = Σ balances + dust + fund). */
    @Getter
    public String getAccounts() {
        return bar(ledger.text(), Amt.dec(ledger.residuals));
    }

    /** bridgeFee|minWithdrawal|swapFee|delayThreshold. */
    @Getter
    public String getParams() {
        return ledger.paramsText();
    }

    @Getter
    public String getSignerSet(long nonce) {
        return core.signerSet(nonce);
    }

    @Getter
    public String getGenesis() {
        return core.genesisHash();
    }

    @Getter
    public String getSnapshot() {
        return snap.text();
    }

    @Getter
    public String getChannels() {
        return Chan.text(CHANNELS, ROLES, ends);
    }

    @Getter
    public long getTime() {
        return Math.max(getBlockchainTimeMills(), core.lastTime);
    }

    /**
     * By Decision 7 keys: Genesis, SignerSet none|applied; VaultView (hour) applied up to the held hour; MintOrder
     * (depositId) applied or none (also beyond the window: relayed again, H-3); Decision (proposalId) pending <ms>,
     * applied (received in the window), late (applied below the window, one of the last 16) or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        long n = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "SignerSet":
                return linked() && n >= 0 && n <= core.copy.nonce ? "applied" : "none";
            case "VaultView":
                return n >= 0 && n <= view.hour ? "applied" : "none";
            case "MintOrder":
                return n >= 0 && ledger.done.has(n) ? "applied" : "none";
            case "Decision":
                for (Decisions.Pending p : decisions.pending) {
                    if (p.proposalId == n) {
                        return "pending " + p.due;
                    }
                }
                if (n >= 0 && n < decisionWin.below) {
                    for (long x : late) {
                        if (x == n + 1) {
                            return "late";
                        }
                    }
                    return "none";
                }
                return decisionWin.receipt(n, true, true);
            default:
                throw Err.err("state", "type");
        }
    }

    /** mintedBelow|mintedAbove. */
    @Getter
    public String getOrdersApplied() {
        return ledger.ordersText();
    }

    /** The held vault view: hour|userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId|at. */
    @Getter
    public String getVaultView() {
        return view.text();
    }

    /**
     * Burn request id (spec §5.5.2): its Burn relay fields withdrawalId|kind|from|to|amount|creditsTo|fallback (0x hex,
     * amount in 10^-6 units), then |time; "" when not among the last 512 (no roots: the archives and replay, C1).
     */
    @Getter
    public String getBurn(long id) {
        return ledger.burnText(id);
    }

    /** The kept burn requests from id, at most n (≤ 100), one getBurn line each, joined by \n. */
    @Getter
    public String getBurnsFrom(long id, int n) {
        return from(false, id, n);
    }

    /** The kept records (credits or burn requests) among the ids id to id + min(n, 100), one line each, joined by \n. */
    private String from(boolean credits, long id, int n) {
        StringBuilder b = new StringBuilder();
        for (long k = Math.max(0, id); k < Math.max(0, id) + Math.min(n, 100) && k < (credits ? ledger.nextCredit
                : ledger.nextBurn); k++) {
            String t = credits ? ledger.creditText(k) : ledger.burnText(k);
            if (!t.isEmpty()) {
                b.append(b.length() == 0 ? "" : "\n").append(t);
            }
        }
        return b.toString();
    }

    @Getter
    public long getNextWithdrawalId() {
        return ledger.nextBurn;
    }

    /**
     * Credit id (spec §5.5.2): its ExchangeCredit relay fields creditId|kind|wallet|amount|price (wallet 0x hex, amount
     * and price in 10^-6 units, as a relayer signs them), then |time|residual; "" when not kept (open, or among the
     * last 512; older ones: the archives and replay, C1).
     */
    @Getter
    public String getCredit(long id) {
        return ledger.creditText(id);
    }

    /** The kept credits from id, at most n (≤ 100), one getCredit line each, joined by \n. */
    @Getter
    public String getCreditsFrom(long id, int n) {
        return from(true, id, n);
    }

    /** open|reservedFree|perWallet: the open credits, the free slots of the last 256, the per-wallet bound (R1). */
    @Getter
    public String getOpenCredits() {
        int o = ledger.openCount();
        return bar(o, Math.min(Ledger.RESERVED, Ledger.MAX_OPEN - o), Ledger.PER_WALLET);
    }

    /** epoch|slot|sliceBudget|fund: the buyback epoch and last slot consumed (-1: none), as of the last call. */
    @Getter
    public String getEpoch() {
        return bar(ledger.epoch, ledger.slot, Amt.dec(ledger.slice), Amt.dec(ledger.fund));
    }

    //@MODULES
}
