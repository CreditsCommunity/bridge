import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcAttest (spec §5.9.1; plan Tasks 27-28): the relayers' attestations of the facts a contract cannot read: the
 * conditions of every relayer (delegations D, trusted T, full node F and the bond B, which the relayers read from
 * Bonds) and the participation reports behind `recentTrusted`. A member of the copy attests (`attest`); a value counts
 * at `T` members of the copy, a negative one at a majority. The mirror of Registry's relayer records (RelayerStatus,
 * majority, `statuses` target end) says who the subjects are. No bond, no CS, no pause: `payable` throws. Task 27 builds
 * the genesis, the copy, the mirror, `attest` and the getters; Task 28 the outputs (ConditionsDay, the conditions flag,
 * Participation: Outputs) and the decisions (versions, delegation parameters, block: Policy). Getters answer
 * compact JSON; the certified outputs are `|` texts like Mint's.
 */
public class CsUsdcAttest extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    /** Channel ends in table order (spec §7.11): sets t, statuses t, flags.attest s, conditionsDays s, participation.attest s, decisions.attest t. */
    static final String[] CHANNELS = {"sets", "statuses", "flags.attest", "conditionsDays", "participation.attest",
        "decisions.attest"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.SOURCE, Chan.TARGET};
    static final int M_RELAY = 0;
    static final int M_ATTEST = 1;
    static final int SETS = 0;
    static final int STATUSES = 1;
    static final int FLAGS = 2;
    static final int CONDITIONS_DAYS = 3;
    static final int PARTICIPATION = 4;
    static final int DECISIONS = 5;

    final Core core = new Core();
    final Mirror mirror = new Mirror();
    final Attest attest = new Attest();
    final Trust trust = new Trust();
    final Decisions decisions = new Decisions();
    /** The admitted versions (the genesis ones, then the decisions), the parameters and the block flag. */
    final Policy params = new Policy();
    final Flags flags = new Flags(Outputs.SOURCE);
    final Outputs out = new Outputs();
    /** Received Decision proposal ids (counting only, Decision 18) and the last 16 applied below that window (getCertDone: late). */
    final SeqWin decisionWin = new SeqWin();
    final long[] late = new long[16];
    int lateAt;
    /** Received RelayerStatus seqs (counting only, Decision 18). */
    final SeqWin statusWin = new SeqWin();
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();

    public CsUsdcAttest() {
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
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot (copy
     * nonce, §7.6), the expired versions (dropped, uncharged: at most 16), the decisions that are due, the participation
     * expected of a new UTC day, the ConditionsDay of each ended day, the epochs ended 10 minutes ago and the conditions
     * flags. Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            byte[] bridge = bridge();
            long today = now / Attest.DAY_MS;
            byte[][] nodes = core.copy.members().nodes;
            params.prune(now, decisions.seqs.last);
            decisions.runDue(now, false, params, b);
            out.expectDay(today, now, core.genesis.t0, nodes, b);
            out.conditionsDay(attest, mirror, today, ends[CONDITIONS_DAYS], bridge, b);
            out.close(now, core.genesis.t0, nodes, ends[PARTICIPATION], bridge, b);
            out.flagWork(flags, ends[FLAGS], bridge, attest, mirror, now, b);
        }
        if (!linked() && method != M_RELAY) {                  // §5.12: relay is open (Genesis only before Normal); `attest` needs Normal
            throw Err.err("state", "closed");
        }
        return now;
    }

    /** Attest holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    /** The slots of the copy's members that the mirror knows: the submitters whose votes count. */
    private long attesters() {
        long m = 0L;
        for (byte[] node : core.copy.members().nodes) {
            int s = mirror.slot(node);
            m |= s < 0 ? 0L : 1L << s;
        }
        return m;
    }

    /** The caller's mirror slot: a member of the copy (`not relayer` otherwise) whose status the mirror holds. */
    private int member() {
        byte[] node = Enc.key(initiator);
        int s = mirror.slot(node);
        if (core.copy.members().indexOfNode(node) < 0 || s < 0) {
            throw Err.err("not relayer", "caller");
        }
        return s;
    }

    /** An admitted version that has not retired (`version`). */
    private void checkVersion(String v, long now) {
        if (!params.admitted(v, now)) {
            throw Err.err("version", "not admitted");
        }
    }

    // ---- attest --------------------------------------------------------------------------------

    /**
     * attest(period, kind, payload, version) (a member of the copy with a recorded status; an admitted version; spec
     * §5.9.1): kind `conditions` (period today or yesterday, payload `relayerId:DTFB,...`) or `participation` (period one
     * of the 30 days before today, payload `day|chunkIndex|chunkCount|listHash|wallets`); any other kind `mismatch`, a
     * payload of 1-4,096 printable characters without spaces. One submission per relayer per (kind, period, chunk); the
     * same payload again records nothing and is evaluated against the T of now; another payload is `limit`. Returns
     * "pending k", "accepted" or "evicted" (an exact payload whose key evicted the caller earlier and whose hash is
     * absent: nothing recorded; re-send while getAttestation does not count the slot).
     */
    public String attest(long period, String kind, String payload, String version) {
        long now = begin(M_ATTEST);
        if (!Attest.isKind(kind)) {
            throw Err.err("mismatch", "kind");
        }
        int me = member();
        checkVersion(version, now);
        boolean ok = payload != null && !payload.isEmpty() && payload.length() <= Cert.MAX_PAYLOAD;
        for (int i = 0; ok && i < payload.length(); i++) {
            ok = payload.charAt(i) > 0x20 && payload.charAt(i) < 0x7f;
        }
        if (!ok) {
            throw Err.err("mismatch", "payload");
        }
        long today = now / Attest.DAY_MS;
        boolean conditions = Attest.K_CONDITIONS.equals(kind);
        String r = conditions ? attest.conditions(mirror, me, period, payload, today, attesters(), core.copy.n())
                : attest.participation(trust, me, period, payload, today, attesters(), core.copy.n());
        // participation of the epoch: today's conditions and yesterday's report count once per day; divergences cost one
        if (!"evicted".equals(r) && period == (conditions ? today : today - 1)) {
            out.credit(attest, mirror, me, conditions, period, now, core.genesis.t0);
        }
        out.penalize(attest, mirror, now, core.genesis.t0);
        return r;
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, more than half of set 0; the versions
     * of the genesis are the admitted ones); then SignerSet (applied as the vault does; `sets` target end) and
     * RelayerStatus (a majority of the copy; `statuses` target end). Any other type is `state`. A RelayerStatus is applied
     * by the wallet's seq alone (Mirror); one that does not apply (an older seq, or a wallet evicted at or above it) is
     * counted on its first receipt and answers `received`, then `done`; a full mirror with no record to evict is
     * `limit` (not counted: relayed again after the older statuses). Answers `applied`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            core.genesis = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, SET0_HASH);
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            core.state = Core.ST_NORMAL;
            for (String v : core.genesis.versions) {
                params.versions.put(v, Long.MAX_VALUE);
            }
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
        if (c.type == Cert.C_DECISION) {
            return decision(c, payload, Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), m.signers.length, now);
        }
        if (c.type != Cert.C_RELAYER_STATUS) {
            throw Err.err("state", "type");
        }
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), core.copy.majority());
        long[] r = mirror.apply(c, now);
        boolean first = statusWin.first(c.u64(0));
        for (int s = 0; s < Mirror.MAX; s++) {
            if ((r[1] >>> s & 1) != 0) {
                attest.free(s);
            } else if ((r[2] >>> s & 1) != 0) {
                attest.reset(s);
            }
        }
        if (first) {
            ends[STATUSES].add(Cert.key(c), Cert.hashStruct(c));
        } else if (r[0] == 0) {
            throw Err.err("done", "status");
        }
        return r[0] == 0 ? "received" : "applied";
    }

    /**
     * A Decision (§5.9.3): admitVersion, retireVersion (key the version, empty value), param (delegationMin, minDonors,
     * maxDonorShare) and block, a majority of the copy, on the `decisions.attest` target end (each proposal id once; Decisions
     * checks the seq per (kind, key), 256 subjects at most). A version decision whose subject is absent from the seq table
     * and whose executedAt is 14 days old or older is `done` (an executedAt more than an hour ahead of now is `time`): a subject is dropped only 14 days after its last apply, and
     * every certificate it ever applied was executed before that, so a replay of one is always that old (never judged by
     * its proposal id, which Gov does not execute in order).
     */
    private String decision(Cert c, String payload, long mask, int n, long now) {
        if (Long.compareUnsigned(c.u64(5), now + Policy.SKEW_MS) > 0) {
            throw Err.err("time", "executedAt");
        }
        int kind = c.u8(1);
        int bar = payload.indexOf('|');
        if ((kind == Policy.K_ADMIT || kind == Policy.K_RETIRE) && bar > 0
                && !decisions.seqs.last.containsKey(kind + ":" + payload.substring(0, bar))
                && Long.compareUnsigned(c.u64(5), now - Policy.RETIRE_MS) <= 0) {
            throw Err.err("done", "seq");
        }
        String r = decisions.receive(c, payload, mask, n, now, false, params);
        if (decisionWin.first(c.u64(0))) {
            ends[DECISIONS].add(Cert.key(c), Cert.hashStruct(c));
        } else {
            late[lateAt++ & 15] = c.u64(0) + 1;
        }
        return r;
    }

    // ---- getters -------------------------------------------------------------------------------

    private long today() {
        return Math.max(getBlockchainTimeMills(), core.lastTime) / Attest.DAY_MS;
    }

    /** state|copyNonce|n|t|relayers|blocked: state 0 Unlinked, 3 Normal; the copy's size and threshold; the records of the mirror; blocked 0|1. */
    @Getter
    public String getState() {
        int records = 0;
        for (Mirror.Rec r : mirror.recs) {
            records += r == null ? 0 : 1;
        }
        return core.state + "|" + (linked() ? core.copy.nonce : -1L) + "|" + (linked() ? core.copy.n() : 0) + "|"
                + (linked() ? core.copy.t() : 0) + "|" + records + "|" + (params.blocked ? 1 : 0);
    }

    /**
     * A relayer's conditions (§5.3): id|okSince|failSince|acceptedDay|today|yesterday|conditionDivergences|slot|status|nodeWallet;
     * today and yesterday are the decided values of D, T, F and B as `1`, `0` or `u`; slot is
     * the mirror slot the pending tallies show (getAttestation); status is Registry's code of the record. "" for an id
     * the mirror does not hold.
     */
    @Getter
    public String getConditions(long id) {
        int s = mirror.slotOfId(id);
        if (s < 0) {
            return "";
        }
        long d = today();
        return id + "|" + attest.okSince[s] + "|" + attest.failSince[s] + "|" + attest.acceptedDay[s] + "|" + attest.text(s, d)
                + "|" + attest.text(s, d - 1) + "|" + attest.diverge[s] + "|" + s + "|" + mirror.status(id) + "|"
                + Enc.encode(mirror.node(id));
    }

    /**
     * The pending submissions of an exact-payload key, as Tallies.text (kind|period|chunk|evicted, then one hash|count|slots|state
     * line per hash), or "" when nothing is pending. A relayer whose slot is in no hash's slots re-sends its payload.
     */
    @Getter
    public String getAttestation(String kind, long period, int chunk) {
        if (!Attest.isKind(kind)) {
            throw Err.err("mismatch", "kind");
        }
        return attest.tallies.text(kind, period, chunk, linked() ? attesters() : 0L);
    }

    /** wallet|trusted(1|0|-1)|trustedDays|reportDays over the 30 days before today (§5.9.1). */
    @Getter
    public String getTrust(String wallet) {
        byte[] k = Enc.key(wallet);
        long d = today();
        return wallet + "|" + trust.trusted(k, d) + "|" + trust.trustedDays(k, d) + "|" + trust.reportDayCount(d);
    }

    /** baseDay|days (`,`-joined, ascending): today and the accepted report days of the 30 days before it, ascending. */
    @Getter
    public String getReportDays() {
        long d = today();
        return d + "|" + trust.days(d);
    }

    /** getFlag(nodeWallet, reason) on flags.attest: seq|on|at, all 0 for a flag never set (reason 2: conditions). */
    @Getter
    public String getFlag(String nodeWallet, int reason) {
        return flags.text(Enc.key(nodeWallet), reason);
    }

    /** The ConditionsDay of an ended day as day|payloadHash|payload (payload the ids sorted, `,`-joined), "" when none (or once 4 later ones exist). */
    @Getter
    public String getConditionsDay(long day) {
        String t = out.days.get(day);
        return t == null ? "" : t;
    }

    /** The Participation of a closed epoch as epoch|source|payloadHash|payload (payload nodeWallet:done:expected,...), "" before it closes (or once 4 later ones closed). */
    @Getter
    public String getParticipation(long epoch) {
        String t = out.closed.get(epoch);
        return t == null ? "" : t;
    }

    /** delegationMin|minDonors|maxDonorShare|blocked(0|1)|pending: what the relayers read for the D condition; pending decisions. */
    @Getter
    public String getParams() {
        return BigDecimal.valueOf(params.delegationMin, 6).toPlainString() + "|" + params.minDonors + "|"
                + BigDecimal.valueOf(params.maxShare, 6).toPlainString() + "|" + (params.blocked ? 1 : 0) + "|"
                + decisions.pending.size();
    }

    /** The admitted versions: one version|retiresAt line each, `\n`-joined (retiresAt -1 = not retiring). */
    @Getter
    public String getVersions() {
        StringBuilder b = new StringBuilder();
        for (java.util.Map.Entry<String, Long> e : params.versions.entrySet()) {
            b.append(b.length() == 0 ? "" : "\n").append(e.getKey()).append('|')
                    .append(e.getValue() == Long.MAX_VALUE ? -1L : e.getValue());
        }
        return b.toString();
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
     * By Decision 7 keys: Genesis, SignerSet (nonce) none|applied; RelayerStatus (nodeWallet:seq) applied when it is the
     * mirror's last for the wallet, else received, late, stale or none by the `statuses` window; Decision (proposalId)
     * pending <ms>, applied (received in the window), late (applied below the window, one of the last 16) or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "SignerSet":
                return linked() && key.matches("[0-9]{1,18}") && Long.parseLong(key) <= core.copy.nonce ? "applied" : "none";
            case "RelayerStatus":
                int c = key.indexOf(':');
                byte[] node = c < 0 ? null : Enc.keyOrNull(key.substring(0, c));
                if (node == null || !key.substring(c + 1).matches("[0-9]{1,18}")) {
                    return "none";
                }
                long seq = Long.parseLong(key.substring(c + 1));
                return statusWin.receipt(seq, seq == mirror.seq(node), mirror.appliable(node, seq));
            case "Decision":
                long n = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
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

    //@MODULES
}
