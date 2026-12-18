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
 * Participation) and the decisions (versions, delegation parameters, block). Getters answer compact JSON.
 */
public class CsUsdcAttest extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    /** Channel ends in table order (spec §7.11): sets t, statuses t, flags.attest s, conditionsDays s, participation.attest s, decisions.attest t. */
    static final String[] CHANNELS = {"sets", "statuses", "flags.attest", "conditionsDays", "participation.attest",
        "decisions.attest"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.SOURCE, Chan.TARGET};
    static final int SETS = 0;
    static final int STATUSES = 1;

    final Core core = new Core();
    final Mirror mirror = new Mirror();
    final Attest attest = new Attest();
    final Trust trust = new Trust();
    /** Admitted versions: version -> the time it retires (Long.MAX_VALUE: none). The genesis versions; Task 28 adds the decisions. */
    final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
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
     * nonce, §7.6). Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {linked() ? core.copy.nonce : -1}, ends);
        }
        AttestGate.check(method, linked());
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
            throw Err.err("not relayer", "the caller is not a member of the signer set with a recorded status");
        }
        return s;
    }

    /** An admitted version that has not retired (`version`). */
    private void checkVersion(String v, long now) {
        Long r = v == null ? null : versions.get(v);
        if (r == null || now >= r) {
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
        long now = begin(AttestGate.M_ATTEST);
        if (!Attest.isKind(kind)) {
            throw Err.err("mismatch", "unknown attestation kind");
        }
        int me = member();
        checkVersion(version, now);
        boolean ok = payload != null && !payload.isEmpty() && payload.length() <= Cert.MAX_PAYLOAD;
        for (int i = 0; ok && i < payload.length(); i++) {
            ok = payload.charAt(i) > 0x20 && payload.charAt(i) < 0x7f;
        }
        if (!ok) {
            throw Err.err("mismatch", "a payload is 1-4096 printable characters without spaces");
        }
        long today = now / Attest.DAY_MS;
        return Attest.K_CONDITIONS.equals(kind)
                ? attest.conditions(mirror, me, period, payload, today, attesters(), core.copy.n())
                : attest.participation(trust, me, period, payload, today, attesters(), core.copy.n());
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
        long now = begin(AttestGate.M_RELAY);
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
                versions.put(v, Long.MAX_VALUE);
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
        if (c.type != Cert.C_RELAYER_STATUS) {
            throw Err.err("state", "type");
        }
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, core.copy.members(), 0L), core.copy.majority());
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

    // ---- getters -------------------------------------------------------------------------------

    private long today() {
        return Math.max(getBlockchainTimeMills(), core.lastTime) / Attest.DAY_MS;
    }

    /** {"state","copyNonce","n","t","relayers"}: state 0 Unlinked, 3 Normal; the copy's size and threshold; the records of the mirror. */
    @Getter
    public String getState() {
        int records = 0;
        for (Mirror.Rec r : mirror.recs) {
            records += r == null ? 0 : 1;
        }
        return Json.obj().put("state", core.state).put("copyNonce", linked() ? core.copy.nonce : -1L)
                .put("n", linked() ? core.copy.n() : 0).put("t", linked() ? core.copy.t() : 0)
                .put("relayers", records).end();
    }

    /**
     * A relayer's conditions (§5.3): {"id","okSince","failSince","acceptedDay","today","yesterday","conditionDivergences",
     * "slot","status","nodeWallet"}; today and yesterday are the decided values of D, T, F and B as `1`, `0` or `u`; slot is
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
        return Json.obj().put("id", id).put("okSince", attest.okSince[s]).put("failSince", attest.failSince[s])
                .put("acceptedDay", attest.acceptedDay[s]).put("today", attest.text(s, d))
                .put("yesterday", attest.text(s, d - 1)).put("conditionDivergences", attest.diverge[s])
                .put("slot", s).put("status", mirror.status(id)).put("nodeWallet", Enc.encode(mirror.node(id))).end();
    }

    /**
     * The pending submissions of an exact-payload key: {"kind","period","chunk","hashes":[{"hash","count","slots","state"}],
     * "evicted"}, or "" when nothing is pending. A relayer whose slot is in no hash's slots re-sends its payload.
     */
    @Getter
    public String getAttestation(String kind, long period, int chunk) {
        if (!Attest.isKind(kind)) {
            throw Err.err("mismatch", "unknown attestation kind");
        }
        return attest.tallies.json(kind, period, chunk, linked() ? attesters() : 0L);
    }

    /** {"wallet","trusted":1|0|-1,"trustedDays","reportDays"} over the 30 days before today (§5.9.1). */
    @Getter
    public String getTrust(String wallet) {
        byte[] k = Enc.key(wallet);
        long d = today();
        return Json.obj().put("wallet", wallet).put("trusted", trust.trusted(k, d)).put("trustedDays", trust.trustedDays(k, d))
                .put("reportDays", trust.reportDayCount(d)).end();
    }

    /** {"baseDay","days":[...]}: today and the accepted report days of the 30 days before it, ascending. */
    @Getter
    public String getReportDays() {
        long d = today();
        return Json.obj().put("baseDay", d).raw("days", trust.days(d)).end();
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
        return Math.max(getBlockchainTimeMills(), core.lastTime);
    }

    /**
     * By Decision 7 keys: Genesis, SignerSet (nonce) none|applied; RelayerStatus (nodeWallet:seq) applied when it is the
     * mirror's last for the wallet, else received, late, stale or none by the `statuses` window.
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
            default:
                throw Err.err("state", "type");
        }
    }

    //@MODULES
}
