import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcMint (spec §5.5b; plan Tasks 20-21): the mint path. `mint` applies a Mint certificate (T of Mint's copy) to a
 * deposit once, records it (the last 256 records) and its mint order (the last 1,024), the source of the MintOrder that
 * Token applies. Mint holds no CS and no csUSDC. Task 20 builds the genesis, the signer-set copy, the vault view with
 * the block limit, `mint`, the records and the orders; Task 21 the witness (reportMintSigs, orphans, participation,
 * mismatch), the decisions (param, minDeposit, conflict, block) and the flags. Getters answer `|` text (no Json).
 */
public class CsUsdcMint extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    static final String USDC_TOKEN = "";
    /** The genesis cap while the founders reach T (spec §5.14 step 6). */
    static final long FOUNDER_CAP = 20_000_000_000L;
    /** Channel ends in table order (spec §7.11): mints t, mintOrders s, sets t, flags.mint s, participation.mint s, decisions.mint t. */
    static final String[] CHANNELS = {"mints", "mintOrders", "sets", "flags.mint", "participation.mint", "decisions.mint"};
    static final int[] ROLES = {Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.TARGET};
    static final int MINTS = 0;
    static final int MINT_ORDERS = 1;
    static final int SETS = 2;
    static final int FLAGS = 3;
    static final int PARTICIPATION = 4;
    static final int DECISIONS = 5;

    final Core core = new Core();
    final VaultView view = new VaultView();
    final Mints mints = new Mints();
    final Orders orders = new Orders();
    final MintParams params = new MintParams();
    final Decisions decisions = new Decisions();
    final Witness witness = new Witness();
    final Flags flags = new Flags(Witness.SOURCE);
    /** Received Decision proposal ids (counting only, Decision 18) and the last 16 applied below that window (getCertDone: late). */
    final SeqWin decisionWin = new SeqWin();
    final long[] late = new long[16];
    int lateAt;
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();

    public CsUsdcMint() {
        super();
        params.mints = mints;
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
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot
     * (mintedBelow, nextOrderId, mismatch 1/0, copy nonce, §7.6), the epochs ended 10 minutes ago (participation), the
     * decisions that are due and the orphan flags. Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {mints.done.below, mints.above, mints.mismatch >= 0 ? 1 : 0,
                linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            witness.close(now, core.genesis.t0, core.copy.members(), ends[PARTICIPATION], bridge(), b);
            decisions.runDue(now, false, params, b);
            witness.flagWork(flags, ends[FLAGS], bridge(), now, b);
        }
        MintGate.check(method, linked());
        return now;
    }

    /** Mint holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    // ---- mint ----------------------------------------------------------------------------------

    /**
     * mint(depositId, to, amount, maxCsPrice, evmTxHash, sigs) (A; spec §5.5b): applies the Mint certificate of the
     * deposit at T members of Mint's copy (`signature`), once, in any order. Before any change: the window (`limit`),
     * minted (`done`), while blocked with a limit set, ids below it (`blocked`); `mismatch` refuses (`paused`); the
     * amount at most MAX_DEPOSIT (`cap`). The order (net, fee, conversion) by MintParams.split: no fee and no conversion
     * while blocked, no conversion to one of the nine bridge addresses (N8). Never refused by a table (N1). Records the
     * mint and the order, the `mints` target end and the `mintOrders` source end. Returns `applied`.
     */
    public String mint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash, String sigs) {
        long now = begin(MintGate.M_MINT);
        Cert c = deposit(depositId, to, amount, maxCsPrice, evmTxHash);
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        Cert.need(mask, core.copy.t());
        if (mints.mismatch >= 0) {
            throw Err.err("paused", "mismatch");
        }
        mints.check(depositId, view.nextDepositId);
        byte[] k = c.b32(1);
        long a = c.units(2);
        GenesisData g = core.genesis;
        boolean own = false;
        for (byte[] x : new byte[][] {g.bridge, g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds, g.mint, g.rewards}) {
            own |= Arrays.equals(k, x);
        }
        long[] o = params.split(a, mints.blocked, own);
        mints.add(depositId, Cert.hashStruct(c), mask, now, core.copy.nonce);
        orders.add(depositId, k, o[0], o[1], o[2], c.u64(3));
        long e = Witness.epoch(now, g.t0);
        witness.mint(e);
        for (int i = 0; i < m.nodes.length; i++) {
            if ((mask >>> i & 1) != 0) {
                witness.count(e, m.nodes[i]);
            }
        }
        String key = Long.toString(depositId);
        ends[MINTS].add(key, Cert.hashStruct(c));
        ends[MINT_ORDERS].add(key, Cert.hashStruct(Cert.parse("MintOrder", orders.fields(depositId), "", bridge())));
        return "applied";
    }

    /** The Mint certificate of a deposit's arguments: the amount at most MAX_DEPOSIT (`cap`), canonical text (`mismatch`). */
    private static Cert deposit(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash) {
        BigInteger u = Amt.usdc(amount).unscaledValue();
        if (u.compareTo(BigInteger.valueOf(MintParams.MAX_DEPOSIT)) > 0) {
            throw Err.err("cap", "amount");
        }
        long price = Amt.price(maxCsPrice).unscaledValue().longValue();
        return Cert.parse("Mint", depositId + "|" + Enc.of(Enc.key(to)) + "|" + u + "|" + price + "|" + evmTxHash, "",
                bridge());
    }

    /**
     * reportMintSigs(depositId, to, amount, maxCsPrice, evmTxHash, sigs) (A; every state once linked, also blocked and
     * in `mismatch`; spec §5.5b): members' signatures (at least one, `signature`) on Mint data for a minted id whose
     * record is kept (`state` not minted, `done` record gone). On the minted data new signers join the record's mask and,
     * within 10 minutes of the mint, count for participation; on other data each signer gets an orphan mark once per id
     * and the first other hash is kept with its mask: at T members Mint enters `mismatch` (answer `mismatch`; `mint` is
     * then `paused` until `conflict`). Otherwise `ok <joined> <orphans>`. Never blocks a mint (H1).
     */
    public String reportMintSigs(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash,
            String sigs) {
        long now = begin(MintGate.M_REPORT);
        Cert c = deposit(depositId, to, amount, maxCsPrice, evmTxHash);
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        Cert.need(mask, 1);
        Mints.Rec r = mints.recs.get(depositId);
        long[] w = witness.report(mints, depositId, Cert.hashStruct(c), mask, m, core.copy.t(), now,
                Witness.epoch(r == null ? now : r.time, core.genesis.t0), core.copy.nonce);
        return w[2] != 0 ? "mismatch" : "ok " + w[0] + " " + w[1];
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, then the cap rules: cap ≤ 20,000
     * while the founders reach T, dailyCap ≤ cap / 5, `cap`; the vault view starts from them, L7); then SignerSet
     * (`sets` target end), VaultView (T, the held view; the first one with withdrawOnly while blocked sets
     * blockDepositLimit = blockedDepositId) and Decision (`decisions.mint` target end; MintParams is the target: param,
     * minDeposit, conflict, block; one applied below its proposalId window answers `late` in getCertDone). Mint and every
     * other type `state` (it comes through `mint`).
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(MintGate.M_RELAY);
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
        if (c.type == Cert.C_SIGNER_SET) {
            String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c,
                    payload, sigs, now);
            ends[SETS].add(Cert.key(c), Cert.hashStruct(c));
            return r;
        }
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        if (c.type == Cert.C_DECISION) {
            String r = decisions.receive(c, payload, mask, m.signers.length, now, false, params);
            if (decisionWin.first(c.u64(0))) {
                ends[DECISIONS].add(Cert.key(c), Cert.hashStruct(c));
            } else {
                late[lateAt++ & 15] = c.u64(0) + 1;
            }
            blockLimit();
            return r;
        }
        if (c.type != Cert.C_VAULT_VIEW) {
            throw Err.err("state", "type");
        }
        Cert.need(mask, core.copy.t());
        if (!view.apply(c, core.copy.nonce, now)) {
            throw Err.err("done", "hour");
        }
        blockLimit();
        return "applied";
    }

    /** The first withdrawOnly view held while blocked sets blockDepositLimit = its blockedDepositId. */
    private void blockLimit() {
        if (mints.blocked && view.withdrawOnly && mints.blockLimit < 0) {
            mints.blockLimit = view.blockedDepositId;
        }
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|blocked|blockedAt|copyNonce|blockDepositLimit (-1 none)|mismatch 1/0|t0. */
    @Getter
    public String getState() {
        boolean l = linked();
        return core.state + "|" + (mints.blocked ? 1 : 0) + "|" + mints.blockedAt + "|" + (l ? core.copy.nonce : -1) + "|"
                + mints.blockLimit + "|" + (mints.mismatch >= 0 ? 1 : 0) + "|" + (l ? core.genesis.t0 : -1);
    }

    /** bridgeFee|minDeposit|conversionRate|conversionMin|conversionMax|swapFee|bridgeFeeRate (6-decimal fractions and amounts). */
    @Getter
    public String getParams() {
        return params.text();
    }

    /** id|status|hash|mask|time|other|otherMask (status 0 not minted, 1 minted, record kept, 2 minted, record evicted). */
    @Getter
    public String getMint(long id) {
        return mints.text(id);
    }

    /** mintedBelow|nextOrderId: the watermark of the minted ids and the highest minted id + 1. */
    @Getter
    public String getMintedBelow() {
        return mints.done.below + "|" + mints.above;
    }

    /** The MintOrder fields in catalogue order, as a relayer signs them: depositId|to|net|fee|conversion|maxCsPrice (to 0x hex, amounts in 10^-6 units); "" when not among the last 1,024. */
    @Getter
    public String getOrder(long id) {
        return orders.fields(id);
    }

    /** The kept orders among the ids id to id + min(n, 100), one getOrder line each, joined by \n. */
    @Getter
    public String getOrdersFrom(long id, int n) {
        return orders.from(id, n);
    }

    /** depositId|hashA|hashB|since of the open conflict, "" when there is none. */
    @Getter
    public String getMismatch() {
        return mints.mismatchText();
    }

    /** getFlag(nodeWallet, reason) on flags.mint: seq|on|at, 0|0|0 for a flag never set (reason 8: orphans). */
    @Getter
    public String getFlag(String nodeWallet, int reason) {
        return flags.text(Enc.key(nodeWallet), reason);
    }

    /** The Participation of a closed epoch as epoch|source|payloadHash|payload (payload nodeWallet:done:expected,...), "" before it closes (or once 4 later ones closed). */
    @Getter
    public String getParticipation(long epoch) {
        String t = witness.closed.get(epoch);
        return t == null ? "" : t;
    }

    /** The held vault view: hour|userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId|at. */
    @Getter
    public String getVaultView() {
        return view.text();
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
     * By Decision 7 keys: Genesis, SignerSet none|applied; VaultView (hour) applied up to the held hour; Mint (depositId)
     * applied or none; Decision (proposalId) pending <ms>, applied (received in the window), late (applied below the
     * window, one of the last 16) or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        long n = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
        boolean done;
        switch (type) {
            case "Genesis":
                done = core.genesis != null;
                break;
            case "SignerSet":
                done = linked() && n >= 0 && n <= core.copy.nonce;
                break;
            case "VaultView":
                done = n >= 0 && n <= view.hour;
                break;
            case "Mint":
                done = n >= 0 && mints.done.has(n);
                break;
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
        return done ? "applied" : "none";
    }

    //@MODULES
}
