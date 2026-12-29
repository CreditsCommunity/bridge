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
 * Task 18 ExchangeDebits, the shortfall counter, the param, migration and voidShortfall decisions and migrate; Task 19
 * the two-level pause with the unfounded flag, getPause and getFlag.
 */
public class CsUsdcToken extends SmartContract implements ExtensionTokenStandard {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    static final String USDC_TOKEN = "";
    static final long HOLDER_CAP = 22000L;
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
    static final int DEBITS = 3;
    static final int SETS = 4;
    static final int FLAGS = 5;
    static final int DECISIONS = 6;
    /** Token's RelayerFlag source id (plan Decision 5: 1 Token) and its one reason, the unfounded pause. */
    static final int SOURCE = 1;

    final Core core = new Core();
    final Ledger ledger = new Ledger();
    final VaultView view = new VaultView();
    final Decisions decisions = new Decisions();
    final Pause pause = new Pause();
    final Flags flags = new Flags(SOURCE);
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
     * (single and full pause as rows of the gate, burnForEvm, MintOrder and ExchangeDebits). OPEN: open before the genesis (relay, which accepts only Genesis
     * there); NOT_BLOCKED: closed by the block (toExchange). Every other method needs the genesis (`state`).
     */
    static final int OPEN = 1;
    static final int NOT_BLOCKED = 2;
    /** NOT_PAUSED: closed at either level (`paused`): toExchange, migrate. */
    static final int NOT_PAUSED = 4;

    /**
     * The lazy work (§5.2), each update charged before its change: the hourly snapshot (due, charged, taken; the values
     * of §7.6: totalSupply, nextWithdrawalId, mintedBelow, nextCreditId, next debit, EXCHANGE, copy nonce), the buyback
     * slot of the hour (floorDiv from t0, charged, then Ledger.slot: one slice of kind 2 to EXCHANGE, D1, also while
     * blocked, §5.5.5) and the decisions that are due. Then the gate (§5.12; row: OPEN, NOT_BLOCKED). The pause (Task 19) will
     * skip the slice.
     */
    private long begin(int row) {
        return begin(row, core.budget());
    }

    /**
     * begin, then one parking (§5.5.2 "Parking"), once linked, charged as one lazy update. For relay, relayMany,
     * register and unpark, which open rows past the cap. No other call parks, so a user's own call never fails because
     * its balance was just parked (unpark pays into a row whether one is there or not).
     */
    private long beginParking(int row) {
        Budget b = core.budget();
        long now = begin(row, b);
        if (linked() && b.take()) {
            ledger.park();
        }
        return now;
    }

    private long begin(int row, Budget b) {
        long now = core.now(getBlockchainTimeMills());
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {ledger.supply, ledger.nextBurn, ledger.done.below, ledger.nextCredit,
                ledger.nextDebit, Math.max(0, ledger.of(Ledger.EXCHANGE)), linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            long s = Math.floorDiv(now - core.genesis.t0, Ledger.HOUR);
            if (s > ledger.slot && !pause.on && b.take()) {
                long u = ledger.slot(s);
                if (u > 0) {
                    ledger.fund -= u;
                    ledger.pay(Ledger.EXCHANGE, u);
                    record(2, Ledger.EXCHANGE, u, 0, now);
                }
            }
            decisions.runDue(now, pause.on, ledger, b);
            if (!pause.flagged.isEmpty()) {
                pause.flagWork(flags, ends[FLAGS], bridge(), now, b);
            }
        } else if ((row & OPEN) == 0) {
            throw Err.err("state", "closed");
        }
        if (pause.on && (row & NOT_PAUSED) != 0) {
            throw Err.err("paused", "closed");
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
        for (byte[] x : new byte[][] {g.bridge, g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds, g.mint, g.rewards,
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

    /** Runs the lazy work (the hourly snapshot, the buyback slot, the due decisions, a parking) and nothing else: open in every state. */
    @Override
    public void register() {
        beginParking(OPEN);
    }

    /** Token holds no CS: every payment throws, so the node returns it (§5.2). */
    @Override
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    // ---- methods of Tasks 16-19 (B3) -----------------------------------------------------------

    /**
     * burnForEvm(amount, evmAddress) (U; spec §5.5.4, revision 8's checks): the caller first (its key); amount ≥
     * minWithdrawal and above the fee (`amount`); net = amount − max(bridgeFee, floor(amount × bridgeFeeRate)) (no fee
     * while blocked) ≤ vaultView.dailyCap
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
        long fee = ledger.blocked ? 0 : Amt.bridgeFee(a, ledger.bridgeFee, ledger.bridgeFeeRate);
        if (a < ledger.minWithdrawal || a <= fee) {
            throw Err.err("amount", "minimum");
        }
        if (pause.on && (pause.full(now) || a - fee >= Ledger.DELAY_THRESHOLD)) {
            throw Err.err("paused", "burn");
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

    /** Records burn request w (burnForEvm, migrate) and adds it to the `burns` source end (R3 leaf). */
    private long burn(int kind, byte[] from, byte[] to, long net, byte[] creditsTo, byte[] fallback, long now) {
        long w = ledger.addBurn(kind, from, to, net, creditsTo, fallback, now);
        String t = ledger.burnText(w);
        ends[BURNS].add(Long.toString(w), Cert.hashStruct(Cert.parse("Burn", t.substring(0, t.lastIndexOf('|')), "", bridge())));
        return w;
    }

    /**
     * migrate(amount, newCreditsAddress, fallbackEvmAddress) (U; spec §5.5.4, §8.10): only while blocked with a migration
     * target (`state`), from 7 days after the migration decision arrived (`time`); the caller first (its key);
     * newCreditsAddress canonical, not all zero, not a contract of this bridge, not the new bridge's Token, and
     * fallbackEvmAddress valid, not zero, not the vault, not USDC_TOKEN, not the new vault (`address`); minWithdrawal ≤
     * amount (`amount`) ≤ vaultView.dailyCap (`cap`); a balance of amount (`amount`). Every check before any change.
     * No bridge fee: the whole amount burnt, burn request of kind 1 (to = the new vault, creditsTo, fallback) on the
     * `burns` source end. The pause row comes with Task 19. Returns w.
     */
    public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress) {
        long now = begin(NOT_PAUSED);
        if (!ledger.blocked || ledger.migrationAt == 0) {
            throw Err.err("state", "migration");
        }
        if (now < ledger.migrationAt + Decisions.DELAY_MS) {
            throw Err.err("time", "migrate");
        }
        byte[] from = Enc.key(initiator);
        byte[] ct = to(newCreditsAddress);
        byte[] fb = Enc.evm20(fallbackEvmAddress);
        if (Enc.isZero(ct) || Arrays.equals(ct, ledger.migrationToken) || fallbackEvmAddress.equals(core.genesis.vault)
                || fallbackEvmAddress.equals(USDC_TOKEN) || Arrays.equals(fb, ledger.migrationVault)) {
            throw Err.err("address", "migrate");
        }
        long a = Ledger.units(amount);
        if (a < ledger.minWithdrawal) {
            throw Err.err("amount", "minimum");
        }
        if (a > view.dailyCap) {
            throw Err.err("cap", "daily cap");
        }
        ledger.burn(from, a, 0);
        return burn(1, from, ledger.migrationVault, a, ct, fb, now);
    }

    /**
     * toExchange(amount, maxPrice) (U; spec §5.5.2, R1, P2, P3; Normal, not blocked, the pause with Task 19): 1 ≤ amount ≤
     * vaultView.dailyCap and maxPrice 0-10^6 (0 = any), at most 6 decimals (`amount`); the R1 room (`limit`, Decision
     * 11); a balance of amount (`amount`). Every check before any change. The swap fee max(swapFee × amount, 0.05) on
     * the whole amount to buybackFund, the rest from the caller to EXCHANGE (I5: once), recorded as credit k of kind 0
     * (the caller, the rest, maxPrice) on the `credits` source end. Returns k.
     */
    public long toExchange(BigDecimal amount, BigDecimal maxPrice) {
        long now = begin(NOT_BLOCKED | NOT_PAUSED);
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

    /** The caller's node wallet (0x hex), which must be a member of Token's copy (`not relayer`). */
    private String member() {
        byte[] k = Enc.key(initiator);
        for (byte[] n : core.copy.members().nodes) {
            if (Arrays.equals(n, k)) {
                return Enc.of(k);
            }
        }
        throw Err.err("not relayer", "member");
    }

    /**
     * pause(reason) (a member of the copy; spec §5.10, §8.9, D2, D9, D16): the first pauser opens the single level
     * (answer `paused`), which stops mint orders, toExchange, migrate, the buyback slices and burns of net
     * delayThreshold or more; a further distinct pauser makes the full level for 72 hours (also stopping small burns
     * and debits), another renews it (answer `full`). One pause per episode, not within 7 days of its last or 30
     * days of an unfounded one (`time`, `state`); the reason at most 80 printable ASCII characters. Open in every state.
     */
    public String pause(String reason) {
        long now = begin(0);
        return pause.pause(member(), reason, now) ? "full" : "paused";
    }

    /**
     * approveUnpause(nonce, unfounded) (a member; §5.10): the episode `nonce` (`mismatch` otherwise; `done` for the
     * one just ended). Each member counts once; at U approvals of current members the pause ends: `unpaused`, or
     * `unfounded` when at least U declared it so (its pausers cannot pause for 30 days and get the flag, reason 16,
     * on `flags.token` for 30 days, raised by the lazy step of the next calls when the flag table has room: this call makes no flag change, so a call
     * never exceeds its one budget of 50 lazy updates, §5.11).
     * Otherwise `pending <approvals>`.
     */
    public String approveUnpause(long nonce, boolean unfounded) {
        long now = begin(0);
        String who = member();
        if (nonce != pause.nonce) {
            throw Err.err("mismatch", "nonce");
        }
        if (!pause.on) {
            return "done";
        }
        int n = pause.approve(who, unfounded, core.copy.members());
        if (n < Cert.unpause(core.copy.members().signers.length)) {
            return "pending " + n;
        }
        boolean unf = pause.unfounded(core.copy.members());
        pause.end(now, unf);
        return unf ? "unfounded" : "unpaused";
    }

    /**
     * unpark(owner, bucket, index, amount, path, to) (A; spec §5.5.2: every state once linked): gives back the balance
     * parked as leaf `index` of `bucket`, proved by path (0x + 512 hex, the 8 siblings, bottom first; `proof`). to
     * empty means the owner; the owner alone may name another recipient, under the rules of transfer (`address`). It
     * opens rows, so it parks first; old roots do not change, so the caller's proof stays good.
     */
    public void unpark(String owner, long bucket, int index, BigDecimal amount, String path, String to) {
        beginParking(0);
        long u = Ledger.units(amount);
        byte[] k = Enc.key(owner);
        byte[] t = k;
        if (!to.isEmpty()) {
            t = to(to);
            if (!Arrays.equals(t, k) && !Arrays.equals(Enc.key(initiator), k)) {
                throw Err.err("address", "to");
            }
        }
        ledger.unpark(k, t, bucket, index, u, Enc.bytes(path, 256, "proof"));
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, then the cap rules: cap ≤ 20,000
     * while the founders reach T, as every set 0 does, dailyCap ≤ cap / 5, `cap`; the vault view starts from its cap
     * and daily cap, L7); then SignerSet (`sets` target end), VaultView (T, the held view), MintOrder (T, below),
     * ExchangeDebits (T, debits below) and Decision (`decisions.token` target end; one applied below its proposalId
     * window answers `late` in getCertDone; a migration needs the held vault view's withdrawOnly, `state`, defence in
     * depth, Task 18 fix round 1; its new Token must not be a contract of this bridge and its new vault neither this
     * vault nor USDC_TOKEN, `address`). Mint and every other type `state` (N15).
     *
     * MintOrder (spec §5.5.3): Ledger.order checks the window (`done`, `limit` beyond it, never recorded), the hard caps
     * (`cap`) and to (`address`). Then net to `to`, fee to buybackFund, conversion to EXCHANGE with a credit of kind 1
     * (to, conversion, maxCsPrice), or with the net while MAX_OPEN credits are open (N1); while blocked the whole
     * amount to `to` (review C-2). Never refused by a table (N1). `mintOrders` target end.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = beginParking(OPEN);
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
                if (pause.on) {
                    throw Err.err("paused", "mint order");
                }
                mintOrder(c, now);
                return "applied";
            case Cert.C_EXCHANGE_DEBITS:
                Cert.need(mask, core.copy.t());
                if (pause.full(now)) {
                    throw Err.err("paused", "debits");
                }
                return debits(c);
            case Cert.C_DECISION:
                if (c.u8(1) == K_MIGRATION) {
                    if (!view.withdrawOnly) {
                        throw Err.err("state", "withdrawOnly");
                    }
                    int bar = Math.max(0, payload.indexOf('|'));
                    to(payload.substring(0, bar));
                    String v = payload.substring(bar + 1);
                    if (v.equals(core.genesis.vault) || v.equals(USDC_TOKEN)) {
                        throw Err.err("address", "vault");
                    }
                }
                String r = decisions.receive(c, payload, mask, m.signers.length, now, pause.on, ledger);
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

    /**
     * Applies MintOrder c, certified at T, at now (relay and relayMany; see relay). Ledger.order refuses it before any
     * change.
     */
    private void mintOrder(Cert c, long now) {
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
        byte[] h = Cert.hashStruct(c);
        ends[MINT_ORDERS].add(Cert.key(c), h);
        ledger.keep(c.u64(0), h);
    }

    /**
     * relayMany(type, entries) (§5.4 "Several certificates in one call"): 1 to 16 MintOrder certificates, any other type
     * `state`. First every entry is parsed (Cert.many: `limit`, `signature`, `mismatch`; `paused` as in relay); then each
     * is taken in order, answering `done`, `limit` (beyond the window) or `signature` before any change, else applied as
     * by relay: `applied`. Whatever else is refused (`cap`, `address`, unsorted signatures) throws and nothing is applied.
     */
    public String relayMany(String type, String entries) {
        long now = beginParking(0);
        if (!type.equals("MintOrder")) {
            throw Err.err("state", "type");
        }
        String[] sigs = new String[16];
        Cert[] c = Cert.many(type, entries, bridge(), sigs);
        if (pause.on) {
            throw Err.err("paused", "mint order");
        }
        Members m = core.copy.members();
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < c.length; i++) {
            long id = c[i].u64(0);
            String a = "applied";
            if (ledger.done.has(id)) {
                a = "done";
            } else if (id - ledger.done.below >= Done.WINDOW) {
                a = "limit";
            } else if (Long.bitCount(Cert.signers(Cert.digest(EVM_CHAIN_ID, c[i]), sigs[i], m, 0L)) < core.copy.t()) {
                a = "signature";
            } else {
                mintOrder(c[i], now);
            }
            b.append(i == 0 ? "" : "\n").append(a);
        }
        return b.toString();
    }

    /**
     * ExchangeDebits(fromId, toId) + payload debitId:creditId:kind:wallet:amount,... (spec §5.4, §5.5.2, N7): fromId =
     * the next debit id (`done` below, `state` above), at most RANGE ids (`limit`); the payload exactly the ids fromId..
     * toId in order, kinds 0-2, canonical base58 wallets, amounts with exactly 6 decimals (`mismatch`). A valid debit
     * its credit's backing does not cover (a bug, P3) refuses the range: the answer `limit: shortfall <debitId>`, the
     * shortfall counted, nothing else changed (a thrown error would undo the count). Otherwise Ledger.debits pays and
     * voids, and each debit, void ones included, is added on the `debits` target end with the leaf of §5.7.2.
     */
    private String debits(Cert c) {
        long from = c.u64(0);
        long n = c.u64(1) - from + 1;
        if (from != ledger.nextDebit) {
            throw Err.err(from < ledger.nextDebit ? "done" : "state", "fromId");
        }
        if (n > Ledger.RANGE) {
            throw Err.err("limit", "range");
        }
        String[] p = c.payload.split(",", -1);
        if (n < 1 || p.length != n) {
            throw Cert.bad();
        }
        long[][] d = new long[p.length][];
        byte[][] w = new byte[p.length][];
        for (int i = 0; i < p.length; i++) {
            String[] e = p[i].split(":", -1);
            if (e.length != 5 || !e[4].matches("(0|[1-9][0-9]{0,11})\\.[0-9]{6}") || (w[i] = Enc.keyOrNull(e[3])) == null) {
                throw Cert.bad();
            }
            d[i] = new long[] {Cert.uint(e[0], "uint64"), Cert.uint(e[1], "uint64"), Cert.uint(e[2], "uint8"),
                Long.parseLong(e[4].replace(".", ""))};
            if (d[i][0] != from + i || d[i][2] > 2) {
                throw Cert.bad();
            }
        }
        long s = ledger.debits(d, w, false);
        if (s >= 0) {
            ledger.shortfall(from, s);
            return "limit: shortfall " + s;
        }
        ledger.debits(d, w, true);
        for (int i = 0; i < d.length; i++) {
            ends[DEBITS].add(Long.toString(d[i][0]), Enc.hash(Enc.u64(d[i][0]), Enc.u64(d[i][1]), Enc.u64(d[i][2]), w[i],
                    Enc.u64(d[i][3])));
        }
        return "applied";
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|blocked|blockedAt|copyNonce|holders|t0|migrationAt (0: no migration target; migrate opens 7 days later). */
    @Getter
    public String getState() {
        boolean l = linked();
        return bar(core.state, ledger.blocked ? 1 : 0, ledger.blockedAt, l ? core.copy.nonce : -1, ledger.holders(),
                l ? core.genesis.t0 : -1, ledger.migrationAt);
    }

    /** next|void|paid: the next debit id to apply (ExchangeDebits fromId), the void and the paid debits counted. */
    @Getter
    public String getDebits() {
        return bar(ledger.nextDebit, ledger.voids, ledger.paid);
    }

    /**
     * count|fromId|debitId|voided|writtenOff (spec §5.5.2): the ranges refused for a shortfall (counted once per
     * (fromId, debitId) in a row), the last one's fromId and debit id (-1: none), the debit ids of the refused range a
     * voidShortfall named still at or above the next debit id (comma-joined), the total written off from residuals,
     * the part of the named short debits their backing could not pay (csUSDC).
     */
    @Getter
    public String getShortfalls() {
        return ledger.shortfallsText();
    }

    /** holders|allowances|openCredits|keptCredits|pending|subjects, each n/bound. */
    @Getter
    public String getBounds() {
        return ledger.holders() + "/" + Ledger.MAX_HOLDERS + "|" + ledger.allow.length / Ledger.ALW + "/"
                + Ledger.MAX_ALLOWANCES + "|" + ledger.open + "/" + Ledger.MAX_OPEN + "|" + ledger.recs.size() + "/"
                + (Ledger.MAX_OPEN + Ledger.KEPT) + "|" + decisions.pending.size() + "/" + Decisions.MAX_PENDING + "|"
                + decisions.seqs.last.size() + "/" + Decisions.MAX_SUBJECTS;
    }

    /** Token's ledgers: supply|exchange|dust|fund|residuals|parked (I5: supply = Σ balances + dust + fund + parked). */
    @Getter
    public String getAccounts() {
        return bar(ledger.text(), Amt.dec(ledger.residuals), Amt.dec(ledger.parked));
    }

    /** buckets|8192|firstKept|parked (§5.5.2): firstKept the lowest bucket whose rows are still shown. */
    @Getter
    public String getParkedInfo() {
        return ledger.parkedInfo();
    }

    /** The root of bucket; for the last 4 buckets then 256 lines wallet|amount, "-" for a leaf taken; "" for none. */
    @Getter
    public String getParked(long bucket) {
        return ledger.parkedText(bucket);
    }

    /** bridgeFee|minWithdrawal|swapFee|delayThreshold|bridgeFeeRate. */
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
     * (depositId) applied or none (also beyond the window: relayed again, H-3); ExchangeDebits (fromId) applied below
     * the next debit id, else none (re-sent as the archived ranges, §7.11); Decision (proposalId) pending <ms>,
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
            case "ExchangeDebits":
                return n >= 0 && n < ledger.nextDebit ? "applied" : "none";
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

    /** getCertDone of each of 1 to 100 keys joined by `,` (`limit`), in order, joined by \n (§5.2). */
    @Getter
    public String getCertsDone(String type, String keys) {
        String[] k = keys.split(",", 101);
        if (keys.isEmpty() || k.length > 100) {
            throw Err.err("limit", "keys");
        }
        StringBuilder b = new StringBuilder(getCertDone(type, k[0]));
        for (int i = 1; i < k.length; i++) {
            b.append('\n').append(getCertDone(type, k[i]));
        }
        return b.toString();
    }

    /**
     * getPause: kind|nonce|by|second|since|fullUntil (kind 0 none, 1 single, 2 full; by, second, node wallets 0x hex;
     * -1 for none), without the block time: a free getter on a real node (spec §5.10, revision 9.30). The kind is that
     * at the contract's last recorded call: it can still say 2 after fullUntil when no call came since, so the reader
     * compares fullUntil with the time of the node's last block. The other fields are exact.
     */
    @Getter
    public String getPause() {
        return pause.text(core.lastTime);
    }

    /** getFlag(nodeWallet, reason) on flags.token: seq|on|at, 0|0|0 for a flag never set (reason 16: unfounded pause). */
    @Getter
    public String getFlag(String nodeWallet, int reason) {
        return flags.text(Enc.key(nodeWallet), reason);
    }

    /** mintedBelow|mintedAbove. */
    @Getter
    public String getOrdersApplied() {
        return ledger.ordersText();
    }

    /**
     * For each of the ids id to id + min(n, 256) - 1, joined by \n: the record hash (0x hex) of the applied mint order, the
     * one its `mintOrders` target end took, or "-" when its slot does not hold that id (never applied, or taken by
     * id + 256: the last 256 are kept).
     */
    @Getter
    public String getApplied(long id, int n) {
        StringBuilder b = new StringBuilder();
        for (long k = id; k < id + Math.min(n, 256); k++) {
            b.append(k == id ? "" : "\n").append(k >= 0 && ledger.done.has(k) && !ledger.done.has(k + 256)
                    ? Enc.of(Recs.slice(ledger.hashes, (int) (k % 256) * 32, 32)) : "-");
        }
        return b.toString();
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

    /** The kept burn requests among the ids id to id + min(n, 100) - 1 (not the next n kept ones), one getBurn line each, joined by \n. */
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

    /** The id the next credit takes: getCreditsFrom shows only the kept ones below it. */
    @Getter
    public long getNextCreditId() {
        return ledger.nextCredit;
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

    /** The kept credits among the ids id to id + min(n, 100) - 1 (not the next n kept ones), one getCredit line each, joined by \n; getNextCreditId says where the ids end. */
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
