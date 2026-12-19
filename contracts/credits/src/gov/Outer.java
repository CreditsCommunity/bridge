import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcGov (spec §5.9.3; plan Task 32): the relayers' governance, the tenth and last contract. A member of Gov's copy proposes
 * and votes; anyone executes a passed proposal, which Gov turns into a `Decision` for the contracts its kind names (Token,
 * Custody, Registry, Attest, Tally, Bonds, Mint, Rewards: one source end `decisions.<target>` each) and into its own effect (the
 * block flag, the versions, the band parameters and the price). It is a decision SOURCE only: it receives no `Decision`. The
 * relayers read the executed decision from `getDecision`, sign it and relay it to each target. No CS, no bond, no pause:
 * `payable` throws. Task 32 builds the proposals, the votes, the execution and the decisions; Task 33 adds `Slashed`, the
 * per-slash reserve rules, `getSlash` and `getApproved`. Getters answer compact JSON.
 */
public class CsUsdcGov extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    /** Channel ends in table order (spec §7.11): sets t, slashes t (Task 33), then decisions.<target> s for the eight targets. */
    static final String[] CHANNELS = {"sets", "slashes", "decisions.token", "decisions.custody", "decisions.registry",
        "decisions.attest", "decisions.tally", "decisions.bonds", "decisions.mint", "decisions.rewards"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.SOURCE, Chan.SOURCE, Chan.SOURCE,
        Chan.SOURCE, Chan.SOURCE, Chan.SOURCE};
    static final int SETS = 0;
    static final int SLASHES = 1;
    /** The first decisions.<target> end; target i of GovParams.TARGETS is end DECISIONS + i. */
    static final int DECISIONS = 2;

    final Core core = new Core();
    final Gov gov = new Gov();
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();
    /** The slashIds of the Slashed received (counted once; the window of the superseding end). */
    final SeqWin slashWin = new SeqWin();

    public CsUsdcGov() {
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
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot (copy nonce,
     * §7.6). The retired versions are dropped without charge (at most 16). Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            gov.prune(now);
            gov.lazy(now, b);
        }
        GovGate.check(method, linked());
        return now;
    }

    /** Gov holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    /** The caller's node wallet, a member of the copy (`not relayer` otherwise). */
    private byte[] member() {
        byte[] node = Enc.key(initiator);
        if (core.copy.members().indexOfNode(node) < 0) {
            throw Err.err("not relayer", "caller");
        }
        return node;
    }

    // ---- governance ----------------------------------------------------------------------------

    /**
     * propose(kind, key, value) (a member of the copy; spec §5.9.3): kind one of param, admitVersion, retireVersion, price, cap,
     * gasParams, minDeposit, bond, block, migration, conflict, reserve, voidShortfall, bondRelease; key at most 80 and value at
     * most 120 printable characters (a voidShortfall value 1,279); the format of each kind, and its state rules (a version admitted
     * already, the block, a migration or a bondRelease only while blocked). At most 32 open proposals, 3 per creator, the last 4
     * for risk-lowering kinds, `block` and `conflict`, 48 records. Returns the id.
     */
    public long propose(String kind, String key, String value) {
        long now = begin(GovGate.M_PROPOSE);
        return gov.propose(kind, key == null ? "" : key, value == null ? "" : value, member(), now);
    }

    /**
     * vote(proposalId, yes) (a member of the copy): changeable until votingEnd (`time` from then on), one vote per node wallet; a
     * reimburse proposal takes none until its list is attached (`state`). "passed" once passedAt is set, else "pending k".
     */
    public String vote(long proposalId, boolean yes) {
        long now = begin(GovGate.M_VOTE);
        return gov.vote(proposalId, yes, member(), now, core.copy.members());
    }

    /**
     * execute(proposalId) (anyone): the yes votes pass among the members of now (`vote`), inside the window (`time`), the proposal's
     * rules again; then its effect and the decision on the source end of each target. Answers "executed".
     */
    public String execute(long proposalId) {
        long now = begin(GovGate.M_EXECUTE);
        return gov.execute(proposalId, now, core.copy.members(), ends, DECISIONS, bridge());
    }

    /** attachReserveList(proposalId, payload) (anyone): the list of a reimburse proposal, bound by the hash it carries; at most 4 open lists. */
    public void attachReserveList(long proposalId, String payload) {
        long now = begin(GovGate.M_ATTACH);
        gov.attach(proposalId, payload, now);
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, more than half of set 0; the versions of the
     * genesis are the admitted ones), then SignerSet (applied as the vault does; `sets` target end). Gov receives no Decision:
     * any other type is `state`. Answers `applied`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(GovGate.M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            core.genesis = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, SET0_HASH);
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            core.state = Core.ST_NORMAL;
            gov.init(core.genesis.versions, core.genesis.conservativePrice, core.genesis.cap, core.genesis.dailyCap);
            return "applied";
        }
        if (!linked()) {
            throw Err.err("state", "genesis");
        }
        if (c.type == Cert.C_SLASHED) {
            return slashed(c, sigs, now);
        }
        if (c.type != Cert.C_SIGNER_SET) {
            throw Err.err("state", "type");
        }
        String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c, payload, sigs, now);
        ends[SETS].add(Cert.key(c), Cert.hashStruct(c));
        return r;
    }

    /**
     * Slashed (a majority of the copy, from Bonds, once per slashId: `done`): the slash record of the per-slash reserve rules, at
     * most 64 (the oldest pooled one goes; none pooled `limit`), and one record on the `slashes` target end.
     */
    private String slashed(Cert c, String sigs, long now) {
        Members m = core.copy.members();
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.majority(m.signers.length));
        long id = c.u64(0);
        if (!slashWin.first(id)) {
            throw Err.err("done", "slash");
        }
        gov.slashed(id, c.b32(1), c.addr(2), c.u64(3), c.b32(4), c.u64(5), now);
        ends[SLASHES].add(Cert.key(c), Cert.hashStruct(c));
        return "applied";
    }

    // ---- getters -------------------------------------------------------------------------------

    private long now() {
        return Math.max(getBlockchainTimeMills(), core.lastTime);
    }

    /** {"state","copyNonce","n","t","blocked","records","nextId"}: state 0 Unlinked, 3 Normal; the copy's size and threshold; Gov's block flag. */
    @Getter
    public String getState() {
        return Json.obj().put("state", core.state).put("copyNonce", linked() ? core.copy.nonce : -1L)
                .put("n", linked() ? core.copy.n() : 0).put("t", linked() ? core.copy.t() : 0)
                .put("blocked", gov.blocked).put("records", gov.props.size()).put("nextId", gov.nextId).end();
    }

    /**
     * getProposal(id): {"id","kind","key","value","creator","created","votingEnd","passedAt","executedAt","status","yes","no",
     * "twoThirds","lowering","list","seq","start","end"}; status open, passed, executed, failed or expired at now; yes and no
     * count the members of the copy now; start and end the execution window (-1 before passedAt). "" for an id not kept.
     */
    @Getter
    public String getProposal(long id) {
        return linked() ? gov.json(id, now(), core.copy.members()) : "";
    }

    /**
     * getDecision(proposalId): {"proposalId","kind","seq","key","value","executedAt","targets"} of an executed proposal that
     * targets a contract (value with the reimburse list after a `|`; targets among Token, Custody, Registry, Attest, Tally,
     * Bonds, Mint, Rewards, never Exchange or Gov): the fields of the Decision the relayers sign. "" otherwise.
     */
    @Getter
    public String getDecision(long proposalId) {
        return gov.decisionJson(proposalId);
    }

    /** getSlash(slashId): {"slashId","nodeWallet","signer","slashedAt","prover","reserveCs","arrivedAt","pooled"} of a Slashed Gov holds, "" otherwise. */
    @Getter
    public String getSlash(long slashId) {
        return gov.slashJson(slashId, now());
    }

    /**
     * getApproved(): [{"proposalId","kind","seq","cap","dailyCap","target","gasFee","gasPoolTarget","maxRefundPerTx",
     * "maxRefundGasPrice","maxRefundPerHour","minDeposit","executedAt"}] the executed vault actions (cap, gasParams, minDeposit, block,
     * migration) ordered by executedAt then id; `seq` the action's number among the executed ones of its kind (the relayers map it to
     * the vault nonce of that kind); unused keys "".
     */
    @Getter
    public String getApproved() {
        return gov.approvedJson();
    }

    /** {"bandDown","bandUp","bandMinTrade","bandIdleDays","price"}, each {"value","executedAt"}: the executed band parameters and price for the relayers' BandDay (executedAt 0: the initial value). */
    @Getter
    public String getBandParams() {
        return gov.bandJson();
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
        return snap.json();
    }

    @Getter
    public String getChannels() {
        return Chan.json(CHANNELS, ROLES, ends);
    }

    @Getter
    public long getTime() {
        return now();
    }

    /** By Decision 7 keys: Genesis, SignerSet (nonce), Slashed (slashId) none|applied. Gov receives no other certificate. */
    @Getter
    public String getCertDone(String type, String key) {
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "SignerSet":
                return linked() && key.matches("[0-9]{1,18}") && Long.parseLong(key) <= core.copy.nonce ? "applied" : "none";
            case "Slashed":
                return key.matches("[0-9]{1,18}") && slashWin.receipt(Long.parseLong(key), true, true).equals("none") ? "none" : "applied";
            default:
                throw Err.err("state", "type");
        }
    }

    //@MODULES
}
