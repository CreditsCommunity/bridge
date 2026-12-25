import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcRegistry (spec §5.8; plan Tasks 24-26): wave 1 with Bonds. The relayer records with the latest `Bind` of every
 * key they have had (getBind), the signer sets (the source of the `sets` channel: every set from nonce 1 to the eight
 * copies), the global status counter (the source of `statuses`: every status change of a record, its csReturn and its
 * vote window to Bonds, Attest and Tally) and the admitted versions. No bond, no digest, no pause, no CS: `payable`
 * throws. The `Bind` signatures are checked here with Registry's own address as `creditsContract` (N3); Bonds checks the
 * same ones with REGISTRY_KEY. Task 24 builds the records and the sets; Task 25 the bootstrap, genesis and `activate`;
 * Task 26 the inputs (flags, slashes, decisions). Getters answer compact JSON with keys in a fixed order.
 */
public class CsUsdcRegistry extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    /** Channel ends in table order (spec §7.11): sets s, slashes t, statuses s, flags.<source> t (token, attest, tally, mint, rewards), conditionsDays t, voteOutcomes t, decisions.registry t. */
    static final String[] CHANNELS = {"sets", "slashes", "statuses", "flags.token", "flags.attest", "flags.tally",
        "flags.mint", "flags.rewards", "conditionsDays", "voteOutcomes", "decisions.registry"};
    static final int[] ROLES = {Chan.SOURCE, Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.TARGET, Chan.TARGET,
        Chan.TARGET, Chan.TARGET, Chan.TARGET, Chan.TARGET, Chan.TARGET};
    static final int SETS = 0;
    static final int SLASHES = 1;
    static final int STATUSES = 2;
    static final int FLAGS = 3;
    static final int CONDITIONS = 8;
    static final int OUTCOMES = 9;
    static final int DECISIONS = 10;
    static final int K_ADMIT = 2;
    static final int K_RETIRE = 3;
    static final int K_BLOCK = 9;
    static final long RETIRE_MS = 14L * 86_400_000L;
    /** Block-time skew: an executedAt later than now by more is `time`; a version subject is dropped this long after its 14 days. */
    static final long SKEW_MS = 3_600_000L;

    final Core core = new Core();
    final Registry registry = new Registry();
    final Versions versions = new Versions();
    final Boot boot = new Boot();
    /** Received ConditionsDay days (counting only: one first receipt per day, Decision 18). */
    final SeqWin dayWin = new SeqWin();
    /** Received Decision proposal ids and Slashed ids (counting only). */
    final SeqWin decisionWin = new SeqWin();
    /** "kind:key" -> {the last decision seq applied} (at most MAX_SUBJECTS, `limit`: nothing is ever evicted). */
    final java.util.TreeMap<String, long[]> decSeqs = new java.util.TreeMap<>();
    static final int MAX_SUBJECTS = 256;
    final SeqWin slashWin = new SeqWin();
    /** Received-seq windows of the five flag channels (Token, Attest, Tally, Mint, Rewards; counting only, Decision 18). */
    final SeqWin[] flagWins = new SeqWin[5];
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();
    boolean blocked;

    public CsUsdcRegistry() {
        super();
        core.state = Core.ST_BOOTSTRAP;
        for (int i = 0; i < ends.length; i++) {
            ends[i] = new Chan(CHANNELS[i]);
        }
        for (int i = 0; i < flagWins.length; i++) {
            flagWins[i] = new SeqWin();
        }
    }

    /** Registry's own key: the `bridge` of every certificate and the creditsContract of every Bind (N3). */
    private byte[] bridge() {
        return Enc.key(contractAddress);
    }

    /**
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot
     * (signer-set nonce, Active count, §7.6) the Exiting records 30 days past their exit (Exited) and the Applied records past their lifetime (Rejected). Then the gate
     * (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {registry.sets.nonce(), registry.activeCount()}, ends);
        }
        for (Relayer r = registry.dueExit(now); r != null && b.take(); r = registry.dueExit(now)) {
            registry.setStatus(r, Registry.EXITED, now);
        }
        for (Relayer r = registry.dueLapse(now); r != null && b.take(); r = registry.dueLapse(now)) {
            registry.setStatus(r, Registry.REJECTED, now);
        }
        boot.prune(now / Registry.DAY_MS);
        pruneVersions(now);
        RegistryGate.check(method, core.state, blocked);
        return now;
    }

    /**
     * Drops the versions whose 14 days after a `retireVersion` have passed, with their admit and retire subjects (so
     * neither the 16 versions nor the 256 subjects fill up for good). A version decision of an absent
     * subject whose executedAt is 14 days old or older is `done` (decision()): a subject is dropped only 14 days after its
     * last apply, and every certificate it applied was executed before that.
     */
    private void pruneVersions(long now) {
        for (java.util.Iterator<java.util.Map.Entry<String, Long>> it = versions.m.entrySet().iterator(); it.hasNext();) {
            java.util.Map.Entry<String, Long> e = it.next();
            if (e.getValue() != Long.MAX_VALUE && now >= e.getValue() + SKEW_MS) {
                for (int k = K_ADMIT; k <= K_RETIRE; k++) {
                    decSeqs.remove(k + ":" + e.getKey());
                }
                it.remove();
            }
        }
    }

    /**
     * The end of every state-changing call: in Normal one new signer set when the membership of now differs from the
     * latest (or force: a member's key rotated), added to the `sets` source end from nonce 1; then every changed record
     * is published as a RelayerStatus (`statuses` source end), and the Cancelled and Exited records leave the table.
     */
    private void fin(long now, boolean force) {
        if (core.state == Core.ST_NORMAL) {
            Sets.SetRec s = registry.sync(now, force);
            if (s != null && s.nonce != 0) {
                ends[SETS].add(Long.toString(s.nonce), s.hash);
            }
        }
        registry.flush(bridge(), ends[STATUSES]);
        registry.compactDone();
    }

    /** Registry holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    private Relayer caller() {
        Relayer r = registry.byNode(Enc.key(initiator));
        if (r == null) {
            throw Err.err("not relayer", "no record");
        }
        return r;
    }

    /** Printable ASCII without spaces, 1 to max characters (`address` otherwise). */
    private static String text(String s, int max, String what) {
        boolean ok = s != null && !s.isEmpty() && s.length() <= max;
        for (int i = 0; ok && i < s.length(); i++) {
            ok = s.charAt(i) > 0x20 && s.charAt(i) < 0x7f;
        }
        if (!ok) {
            throw Err.err("address", what);
        }
        return s;
    }

    private static String url(String u) {
        text(u, Registry.MAX_URL, "signatureUrl");
        if (!u.startsWith("https://") || u.length() == 8) {
            throw Err.err("address", "signatureUrl");
        }
        return u;
    }

    /**
     * A csReturn (plan Decision 12): a canonical Credits address, not zero, not Registry's own, and once linked none of
     * the nine genesis addresses (`address`).
     */
    private byte[] ret(String csReturn) {
        byte[] r = Enc.key(csReturn);
        if (Registry.reserved(r, bridge(), core.genesis)) {
            throw Err.err("address", "csReturn");
        }
        return r;
    }

    /** Bootstrap: any version of 1-80 characters (Decision 15); from then on an admitted version not retired. */
    private void checkVersion(String v, long now) {
        Versions.check(v);
        if (core.state != Core.ST_BOOTSTRAP && !versions.admitted(v, now)) {
            throw Err.err("version", "not admitted");
        }
    }

    // ---- the relayer's own calls ------------------------------------------------------------------------

    /**
     * Applies as a relayer (§5.8): evmWallet and evmSigner both sign Bind with the node wallet's nonce (0, or the floor
     * its compacted records left); no bond is checked here (the bond is Attest's `B`, read from Bonds). With 64 records
     * taken the oldest Rejected record kept 7 days is evicted, else `limit`. With 8 applications the new one cancels the
     * oldest displaceable one (I-4, see Registry.displaceable), else `limit`. Status Applied; in Normal the 14-day vote
     * window opens. Returns the relayer id.
     */
    public long applyRelayer(String evmWallet, String evmSigner, String csReturn, String signatureUrl, String nodeApi,
            String version, String walletSig, String signerSig) {
        long now = begin(RegistryGate.M_APPLY);
        checkVersion(version, now);
        byte[] wallet = Enc.evm20(evmWallet);
        byte[] signer = Enc.evm20(evmSigner);
        byte[] cs = ret(csReturn);
        url(signatureUrl);
        text(nodeApi, Registry.MAX_API, "nodeApi");
        byte[] node = Enc.key(initiator);
        Relayer own = registry.byNode(node);
        if (own != null && own.status == Registry.REJECTED && now >= own.rejectedAt + Registry.REJECT_KEEP_MS) {
            registry.compact(own);              // reapplying: its nonce floor is kept, so no signature of the old record passes
        }
        if (registry.relayers.size() >= Registry.MAX) {
            registry.flush(bridge(), ends[STATUSES]);      // the records `begin` just made Exited leave the table first
            registry.compactDone();
        }
        if (registry.relayers.size() >= Registry.MAX) {
            registry.makeRoom(now, node);               // `limit` (checkNew) only when no victim can be compacted
        }
        Relayer out = registry.checkNew(node, wallet, signer, now);
        Bind.verify(EVM_CHAIN_ID, bridge(), node, evmWallet, evmSigner, cs, registry.applyNonce(node), walletSig,
                signerSig);
        Relayer r = registry.add(node, wallet, signer, cs, signatureUrl, nodeApi, version, walletSig, signerSig, now);
        if (core.state == Core.ST_NORMAL) {
            r.voteStart = now;
            r.voteEnd = now + Registry.VOTE_MS;
        }
        if (out != null) {
            registry.setStatus(out, Registry.CANCELLED, now);        // the path of cancelApplication
        }
        fin(now, false);
        if (registry.relayers.size() > Registry.MAX) {
            throw Err.err("limit", "records");       // the displaced record could not be compacted (floors all raised)
        }
        return r.id;
    }

    /** Withdraws an application 7 days after applying: Cancelled and compacted (the nonce floor kept). */
    public void cancelApplication() {
        long now = begin(RegistryGate.M_CANCEL);
        Relayer r = caller();
        if (r.status != Registry.APPLIED) {
            throw Err.err("state", "status " + Registry.NAMES[r.status]);
        }
        if (now < r.appliedAt + Registry.APPLY_LOCK_MS) {
            throw Err.err("time", "7 days");
        }
        registry.setStatus(r, Registry.CANCELLED, now);
        fin(now, false);
    }

    /** The https base URL where the caller's relayer publishes signatures and digests. */
    public void setSignatureUrl(String url) {
        long now = begin(RegistryGate.M_URL);
        caller().url = url(url);
        fin(now, false);
    }

    /** A new csReturn, signed by the registered evmWallet as Bind over the current signer and nonce (D15); published. */
    public void setRelayerReturn(String csReturn, String walletSig) {
        long now = begin(RegistryGate.M_RETURN);
        Relayer r = caller();
        byte[] cs = ret(csReturn);
        Bind.verify(EVM_CHAIN_ID, bridge(), r.node, Enc.of(r.wallet), Enc.of(r.signer()), cs, r.nonce, walletSig, null);
        registry.setReturn(r, cs, walletSig);
        fin(now, false);
    }

    /**
     * A new signer key (§5.8): Bind by the registered evmWallet and the new key over the unchanged csReturn and nonce;
     * the key was never registered (M1); Active or Inactive; at most 16 keys per record. A member of the latest set gets
     * a new set carrying the key, or the rotation is refused (`state`) when none of 2 members can be recorded.
     */
    public void rotateSigner(String evmSigner, String walletSig, String signerSig) {
        long now = begin(RegistryGate.M_ROTATE);
        Relayer r = caller();
        byte[] signer = Enc.evm20(evmSigner);
        registry.checkRotate(r, signer, now);
        Bind.verify(EVM_CHAIN_ID, bridge(), r.node, Enc.of(r.wallet), evmSigner, r.cs, r.nonce, walletSig, signerSig);
        boolean member = registry.sets.inLast(r.node);
        registry.rotate(r, signer, walletSig, signerSig);
        fin(now, member);
    }

    /**
     * leave(walletSig) (§5.8): the Leave signature of the registered evmWallet with the record's nonce (empty after 180
     * days Inactive, finding 12); Active or Inactive; refused (`state`) when the set would fall below 2 members; the
     * record becomes Exiting, exitAt = now, and the new set's nonce is its exitNonce. No pause check: Bonds keeps C1.
     */
    public void leave(String walletSig) {
        long now = begin(RegistryGate.M_LEAVE);
        Relayer r = caller();
        if (core.state == Core.ST_AWAITING) {
            leaveAwaiting(r, walletSig, now);
            return;
        }
        registry.checkLeave(r, now);
        if (!((walletSig == null || walletSig.isEmpty()) && Registry.lostKey(r, now))) {
            Bind.verifyLeave(EVM_CHAIN_ID, bridge(), r.node, Enc.of(r.wallet), r.nonce, walletSig);
        }
        r.nonce++;
        r.exitAt = now;
        registry.setStatus(r, Registry.EXITING, now);
        fin(now, false);
    }

    /** leave in AwaitingVault (N7): an Active founder; set 0 is re-recorded, or below 3 founders the state returns to Bootstrap. */
    private void leaveAwaiting(Relayer r, String walletSig, long now) {
        if (r.status != Registry.ACTIVE) {
            throw Err.err("state", "status " + Registry.NAMES[r.status]);
        }
        Bind.verifyLeave(EVM_CHAIN_ID, bridge(), r.node, Enc.of(r.wallet), r.nonce, walletSig);
        r.nonce++;
        if (registry.leaveAwaiting(r, now)) {
            core.state = Core.ST_BOOTSTRAP;
            versions.m.clear();
            boot.clear();
        }
        fin(now, false);
    }

    // ---- bootstrap, genesis, activation ---------------------------------------------------------------------

    /** The applicants as the members a BootstrapConditions is counted against (sorted by signer, their current keys). */
    private Members applicants() {
        java.util.TreeMap<String, Relayer> m = new java.util.TreeMap<>();
        for (Relayer r : registry.relayers.values()) {
            if (r.status == Registry.APPLIED) {
                m.put(Enc.of(r.signer()), r);
            }
        }
        if (m.size() < 2) {
            throw Err.err("state", "applicants");
        }
        Members ms = new Members(new String[m.size()], new byte[m.size()][], new String[m.size()]);
        int i = 0;
        for (java.util.Map.Entry<String, Relayer> e : m.entrySet()) {
            ms.signers[i] = e.getKey();
            ms.nodes[i] = e.getValue().node;
            ms.evms[i++] = Enc.of(e.getValue().wallet);
        }
        return ms;
    }

    /** The members of the latest recorded signer set (the copy Registry counts certificates against). */
    private Members latest() {
        Sets.SetRec s = registry.sets.last();
        if (s == null) {
            throw Err.err("state", "no signer set");
        }
        return registry.sets.members(s);
    }

    /**
     * relay(type, fields, payload, sigs) (§5.4), open in every state; what it takes follows the state (§5.12). Bootstrap:
     * BootstrapConditions (signed by Applied applicants; the first row of a signer for a day stays; today or yesterday,
     * `time`). AwaitingVault: Genesis (set 0 and the versions equal Registry's own, more than half of set 0, once: `done`).
     * Normal: RelayerFlag, Slashed and Decision (below), ConditionsDay (`T` of the latest set, `day` once, `conditionsDays` target end) and VoteOutcome (a majority,
     * once per (relayerId, voteStart); `voteOutcomes` target end; a failed outcome rejects the application at once).
     * Any other type is `state`. Answers `applied`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(RegistryGate.M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        long today = now / Registry.DAY_MS;
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            if (core.state != Core.ST_AWAITING) {
                throw Err.err("state", "genesis");
            }
            genesis(c, payload, sigs, now);
            fin(now, false);
            return "applied";
        }
        if (c.type == Cert.C_BOOTSTRAP_CONDITIONS) {
            if (core.state != Core.ST_BOOTSTRAP) {
                throw Err.err("state", "type");
            }
            bootstrapConditions(c, payload, sigs, today);
            fin(now, false);
            return "applied";
        }
        if (core.state != Core.ST_NORMAL) {
            throw Err.err("state", "genesis");
        }
        if (c.type == Cert.C_CONDITIONS_DAY) {
            Members m = latest();
            Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.threshold(m.signers.length));
            long day = c.u64(0);
            if (day > today) {
                throw Err.err("time", "day");
            }
            long[] ids = Boot.ids(payload);
            if (!dayWin.first(day)) {
                throw Err.err("done", "day");
            }
            ends[CONDITIONS].add(Cert.key(c), Cert.hashStruct(c));
            registry.markListed(ids);
            if (day >= today - 1) {
                boot.days.put(day, ids);
            }
            fin(now, false);
            return "applied";
        }
        if (c.type == Cert.C_VOTE_OUTCOME) {
            voteOutcome(c, sigs, now);
            fin(now, false);
            return "applied";
        }
        if (core.state != Core.ST_NORMAL) {
            throw Err.err("state", "type");
        }
        String r;
        if (c.type == Cert.C_RELAYER_FLAG) {
            r = flag(c, sigs, now);
        } else if (c.type == Cert.C_SLASHED) {
            r = slashed(c, sigs, now);
        } else if (c.type == Cert.C_DECISION) {
            r = decision(c, payload, sigs, now);
        } else {
            throw Err.err("state", "type");
        }
        fin(now, false);
        return r;
    }

    /**
     * RelayerFlag (§5.4, majority, `on` and `off`): only the pairs of revision 9.6 (`state` otherwise); per (source,
     * nodeWallet, reason) a seq greater than the last applied applies, an older or unusable one is counted on its first
     * receipt (`received`) and `done` on a repeat. A flag is never refused for the status rules (it waits, see refresh).
     */
    private String flag(Cert c, String sigs, long now) {
        int source = c.u8(0);
        int reason = c.u8(3);
        int p = Registry.pair(source, reason);
        if (p < 0) {
            throw Err.err("state", "flag pair");
        }
        Members m = latest();
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.majority(m.signers.length));
        long seq = c.u64(1);
        Relayer r = registry.byNode(c.b32(2));
        boolean first = flagWins[Registry.window(source)].first(seq);
        if (first) {
            ends[FLAGS + Registry.window(source)].add(Cert.key(c), Cert.hashStruct(c));
        }
        boolean on = c.bool(4);
        if (r != null && r.status != Registry.SLASHED) {
            if (seq > r.fseq[p]) {
                r.fseq[p] = seq;
                registry.setFlag(r, reason, on, now);
                return "applied";
            }
        } else if (r == null && registry.rowFlag(c.b32(2), p, reason, seq, on)) {
            return "applied";
        }
        if (!first) {
            throw Err.err("done", "flag");
        }
        return "received";
    }

    /**
     * Slashed (majority, from Bonds, once per slashId): the record of the node wallet that holds the signer key becomes
     * Slashed, terminal, with its slashId, out of the next set, also when it is Exited by then; an application of that
     * wallet (Applied, Rejected, Cancelled: a new life) becomes Slashed whatever its keys. A slash of a wallet unknown, or
     * of a member for a key it never held, is counted, not applied (`received`).
     */
    private String slashed(Cert c, String sigs, long now) {
        Members m = latest();
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.majority(m.signers.length));
        long id = c.u64(0);
        if (!slashWin.first(id)) {
            throw Err.err("done", "slash");
        }
        Relayer r = registry.byNode(c.b32(1));
        boolean hit = r != null ? registry.slash(r, Enc.bytes(c.addr(2), 20, "mismatch"), id, now)
                : registry.rowSlash(c.b32(1));      // a compacted record: its floors row keeps SLASHED
        ends[SLASHES].add(Cert.key(c), Cert.hashStruct(c));
        return hit ? "applied" : "received";
    }

    /**
     * Registry's decisions (§5.9.3, plan Decision 5), a majority of the latest set: `admitVersion` and `retireVersion` (key
     * = the version, empty value; both apply at once, a retired version stays valid 14 days) and `block` (sets the flag
     * that closes `applyRelayer` and `activate`); any other kind is `state`. Per "kind:key" only a newer seq applies (`done`),
     * at most 256 subjects (`limit`). Checks in the order of the other targets: payload and hashes (`mismatch`), signatures,
     * seq, kind, version rules, then the change.
     */
    private String decision(Cert c, String payload, String sigs, long now) {
        if (Long.compareUnsigned(c.u64(5), now + SKEW_MS) > 0) {
            throw Err.err("time", "executedAt");
        }
        int bar = payload.indexOf('|');
        if (!c.payload.equals(payload) || bar < 0) {
            throw Cert.bad();
        }
        String key = payload.substring(0, bar);
        String value = payload.substring(bar + 1);
        if (key.length() > 80 || !Arrays.equals(c.b32(3), Enc.text(key))
                || !Arrays.equals(c.b32(4), Enc.text(value))) {
            throw Cert.bad();
        }
        Members m = latest();
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.majority(m.signers.length));
        int kind = c.u8(1);
        String sk = kind + ":" + key;
        long[] last = decSeqs.get(sk);
        if (last != null && c.u64(2) <= last[0] || last == null && kind != K_BLOCK
                && Long.compareUnsigned(c.u64(5), now - RETIRE_MS) <= 0) {
            throw Err.err("done", "decision seq not newer");
        }
        Long r = versions.m.get(key);
        if (kind != K_BLOCK) {
            Versions.check(key);
            if (kind != K_ADMIT && kind != K_RETIRE) {
                throw Err.err("state", "decision kind");
            }
            if (!value.isEmpty()) {
                throw Cert.bad();
            }
            if (kind == K_ADMIT ? r != null && r == Long.MAX_VALUE : r == null || r != Long.MAX_VALUE) {
                throw Err.err("state", "version");
            }
            if (kind == K_ADMIT && r == null && versions.m.size() >= Versions.MAX) {
                throw Err.err("limit", "versions");
            }
        }
        if (last == null && decSeqs.size() >= MAX_SUBJECTS) {
            throw Err.err("limit", "decision subjects");
        }
        if (decisionWin.first(c.u64(0))) {                  // counts only: a newer seq of a known id still applies
            ends[DECISIONS].add(Cert.key(c), Cert.hashStruct(c));
        }
        decSeqs.put(sk, new long[] {c.u64(2)});
        if (kind == K_BLOCK) {
            blocked = true;
        } else {
            versions.m.put(key, kind == K_ADMIT ? Long.MAX_VALUE : now + RETIRE_MS);
        }
        return "applied";
    }

    /** A Genesis (§5.14 step 6): set 0 and the versions are Registry's own; the vault is stored; Normal; the applicants left Applied start their vote now. */
    private void genesis(Cert c, String payload, String sigs, long now) {
        Sets.SetRec s0 = registry.sets.get(0);
        if (s0 == null) {
            throw Err.err("state", "no set 0");
        }
        GenesisData g = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, contractAddress, Enc.of(s0.hash));
        if (g.versions.length != versions.m.size()) {
            throw Cert.bad();
        }
        for (String v : g.versions) {
            if (!versions.m.containsKey(v)) {
                throw Cert.bad();
            }
        }
        core.genesis = g;
        core.state = Core.ST_NORMAL;
        for (Relayer r : registry.relayers.values()) {
            if (r.status == Registry.APPLIED && r.voteEnd == 0L) {
                r.voteStart = now;
                r.voteEnd = now + Registry.VOTE_MS;
                r.dirty = true;
            }
        }
    }

    /** BootstrapConditions: the signers are Applied applicants of now; each signer's first row for the day is recorded. */
    private void bootstrapConditions(Cert c, String payload, String sigs, long today) {
        long day = c.u64(0);
        if (day != today && day != today - 1) {
            throw Err.err("time", "day");
        }
        Members m = applicants();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        Cert.need(mask, 1);
        java.util.TreeMap<Long, String> rows = Boot.parse(payload);
        for (int i = 0; i < m.signers.length; i++) {
            if ((mask >>> i & 1) != 0) {
                Relayer s = registry.byNode(m.nodes[i]);
                java.util.TreeMap<Long, String> row = new java.util.TreeMap<>();
                for (java.util.Map.Entry<Long, String> e : rows.entrySet()) {
                    Relayer o = registry.byId(e.getKey());
                    if (o != null && o.status == Registry.APPLIED && o.id != s.id) {
                        row.put(e.getKey(), e.getValue());
                    }
                }
                int v = boot.vote(day, s.id, row);
                if (v == 0 && Long.bitCount(mask) == 1) {
                    throw Err.err("done", "day");
                }
            }
        }
    }

    /** VoteOutcome (H4): a majority of the latest set; for an Applied record with this very voteStart, once. */
    private void voteOutcome(Cert c, String sigs, long now) {
        Members m = latest();
        Cert.need(Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L), Cert.majority(m.signers.length));
        Relayer r = registry.byId(c.u64(0));
        if (r == null || r.status != Registry.APPLIED) {
            throw Err.err("state", "no application");
        }
        if (r.voteStart != c.u64(1)) {
            throw Err.err("mismatch", "voteStart");
        }
        if (r.outStart == r.voteStart) {
            throw Err.err("done", "outcome");
        }
        boolean passed = c.bool(2);
        long at = c.u64(3);
        if (passed && (at < r.voteStart || at > now)) {
            throw Err.err("time", "passedAt");
        }
        r.outStart = r.voteStart;
        ends[OUTCOMES].add(Cert.key(c), Cert.hashStruct(c));
        if (passed) {
            r.passedAt = at;
        } else {
            registry.setStatus(r, Registry.REJECTED, now);
        }
    }

    /**
     * activateBootstrap() (§5.14 steps 3-4): by an applicant, in Bootstrap, with at least 3 applicants whose four
     * conditions are accepted true on today or yesterday. They become Active founders with their current key, set 0 is
     * recorded, the versions they declared become the admitted ones, AwaitingVault.
     */
    public void activateBootstrap() {
        long now = begin(RegistryGate.M_ACTIVATE_BOOT);
        Relayer c = registry.byNode(Enc.key(initiator));
        if (c == null || c.status != Registry.APPLIED) {
            throw Err.err("not relayer", "only an applicant activates");
        }
        java.util.List<Relayer> founders = registry.unflagged(boot.qualified(registry, now / Registry.DAY_MS));
        if (founders.size() < 3) {
            throw Err.err("state", founders.size() + " qualified");
        }
        java.util.TreeSet<String> declared = new java.util.TreeSet<>();
        for (Relayer r : founders) {
            declared.add(r.version);
        }
        versions.reset(declared);
        registry.activateFounders(founders, now);
        boot.clear();
        core.state = Core.ST_AWAITING;
        fin(now, false);
    }

    /**
     * activate(relayerId) (§5.8), by anyone, in Normal and not blocked: a passed VoteOutcome (passedAt recorded), a
     * ConditionsDay of today or yesterday that lists the application, and fewer than 64 members make it Active (a new
     * set; the key enters the history, `limit` at the cap, the application stays). Otherwise it answers `voting` (no outcome),
     * `passed` (waiting for the conditions or room), or `Rejected` (the lapse of begin: passedAt or voteEnd plus 90 days).
     * A failed outcome rejected it when it was relayed.
     */
    public String activate(long relayerId) {
        long now = begin(RegistryGate.M_ACTIVATE);
        Relayer r = registry.byId(relayerId);
        if (r == null) {
            throw Err.err("not relayer", "no record");
        }
        if (r.status == Registry.REJECTED) {
            fin(now, false);
            return "Rejected";
        }
        if (r.status != Registry.APPLIED) {
            throw Err.err("state", "status " + Registry.NAMES[r.status]);
        }
        if (r.passedAt == 0L) {
            fin(now, false);
            return "voting";
        }
        if (!boot.listed(r.id, now / Registry.DAY_MS) || registry.memberCount(now) >= Registry.MAX) {
            fin(now, false);
            return "passed";
        }
        registry.enter(r.signer());
        registry.setStatus(r, Registry.ACTIVE, now);
        registry.refresh(r, now);               // a flag still raised from an earlier record makes it Inactive at once
        fin(now, false);
        return "Active";
    }

    /** updateStatus(relayerId) (§5.8 status rules): an Active or Inactive relayer is Inactive while it has a reason, Active again once none is left. */
    public String updateStatus(long relayerId) {
        long now = begin(RegistryGate.M_UPDATE);
        Relayer r = registry.byId(relayerId);
        if (r == null) {
            throw Err.err("not relayer", "no record");
        }
        if (r.status != Registry.ACTIVE && r.status != Registry.INACTIVE) {
            throw Err.err("state", "status " + Registry.NAMES[r.status]);
        }
        registry.refreshAll(r, now);
        fin(now, false);
        return Registry.NAMES[r.status];
    }

    /**
     * post(type, key, sigHex) (§5.8, §7.10): records nothing; the call, read from the chain's transaction history,
     * carries one certificate signature. It serves every certificate, also those this contract does not carry, so the
     * type is any name of 1-32 ASCII letters (`state`): readers skip one that names no certificate. The key is 1-128
     * printable characters and the signature 0x + 130 hex (`signature`).
     */
    public void post(String type, String key, String sigHex) {
        boolean name = type != null && !type.isEmpty() && type.length() <= 32;
        for (int i = 0; name && i < type.length(); i++) {
            char c = type.charAt(i);
            name = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z';
        }
        if (!name) {
            throw Err.err("state", "type");
        }
        text(key, 128, "key");
        Enc.bytes(sigHex, 65, "signature");
    }

    // ---- getters -----------------------------------------------------------------------------------------

    /** {"state","blocked","statusSeq","setNonce","relayers","active","signerKeys"}: state 1 Bootstrap, 2 AwaitingVault, 3 Normal. */
    @Getter
    public String getState() {
        return Json.obj().put("state", core.state).put("blocked", blocked).put("statusSeq", registry.statusSeq)
                .put("setNonce", registry.sets.nonce()).put("relayers", registry.relayers.size())
                .put("active", registry.activeCount()).put("signerKeys", registry.signerCount()).end();
    }

    /** The relayer records by id, at most 100 (the legacy keys that remain, with inactiveSince). */
    @Getter
    public String getRelayers() {
        return registry.jsonAll();
    }

    /** One relayer record, or "". */
    @Getter
    public String getRelayer(long id) {
        Relayer r = registry.byId(id);
        return r == null ? "" : registry.json(r);
    }

    /** The latest Bind of key keyIndex (0 = the first) of relayer id, or "". */
    @Getter
    public String getBind(long id, int keyIndex) {
        return registry.bindJson(registry.byId(id), keyIndex);
    }

    /** The last RelayerStatus published for a node wallet (seq, relayerId, nodeWallet, status, csReturn, voteStart, voteEnd), or "". */
    @Getter
    public String getRelayerStatus(String nodeWallet) {
        byte[] n = Enc.keyOrNull(nodeWallet);
        return n == null ? "" : registry.statusJson(n);
    }

    /** A signer set kept in full (-1 = the latest), or an older one's hash, or "". */
    @Getter
    public String getSignerSet(long nonce) {
        return registry.sets.json(nonce);
    }

    /** The Bind nonce a node wallet signs now: its record's, else the floor its compacted record left, else 0. */
    @Getter
    public long getApplyNonce(String nodeWallet) {
        byte[] n = Enc.key(nodeWallet);
        Relayer r = registry.byNode(n);
        return r != null ? r.nonce : registry.applyNonce(n);
    }

    /** The admitted versions: [{"version","retiresAt"}] (-1 = not retiring). */
    @Getter
    public String getVersions() {
        return versions.json();
    }

    /** getBootstrap(day): [{"id","D","T","F","B"}] of every applicant: "1" accepted true, "0" accepted false, "u" unknown. */
    @Getter
    public String getBootstrap(long day) {
        return boot.json(registry, day);
    }

    @Getter
    public String getGenesis() {
        return core.genesisHash();
    }

    /**
     * By Decision 7 keys: Genesis none|applied; BootstrapConditions (day) applied when any applicant signed one for the
     * day, else none; ConditionsDay (day) applied, received-late (below the window) or none; VoteOutcome (relayerId:voteStart)
     * applied or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        if (type == null || key == null) {
            throw Err.err("mismatch", "null");
        }
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "BootstrapConditions":
                return key.matches("[0-9]{1,18}") && boot.has(Long.parseLong(key)) ? "applied" : "none";
            case "ConditionsDay":
                return key.matches("[0-9]{1,18}") ? dayWin.receipt(Long.parseLong(key), true, true) : "none";
            case "VoteOutcome":
                String[] k = key.split(":");
                Relayer r = k.length == 2 && key.matches("[0-9]{1,18}:[0-9]{1,18}") ? registry.byId(Long.parseLong(k[0])) : null;
                return r != null && r.outStart != 0L && r.outStart == Long.parseLong(k[1]) ? "applied" : "none";
            case "RelayerFlag":
                return flagDone(key);
            case "Slashed":
                return key.matches("[0-9]{1,18}") && slashWin.receipt(Long.parseLong(key), true, true).equals("none") ? "none" : "applied";
            case "Decision":
                return key.matches("[0-9]{1,18}") ? decisionWin.receipt(Long.parseLong(key), true, true) : "none";
            default:
                throw Err.err("state", "type");
        }
    }

    /** getCertDone of a RelayerFlag, key source:nodeWallet:reason:seq: applied, received, late, stale or none. */
    private String flagDone(String key) {
        String[] k = key.split(":");
        if (k.length != 4 || !k[0].matches("[0-9]{1,3}") || !k[2].matches("[0-9]{1,3}") || !k[3].matches("[0-9]{1,18}")) {
            return "none";
        }
        int p = Registry.pair(Integer.parseInt(k[0]), Integer.parseInt(k[2]));
        byte[] n = Enc.keyOrNull(k[1]);
        if (p < 0 || n == null) {
            return "none";
        }
        long seq = Long.parseLong(k[3]);
        Relayer r = registry.byNode(n);
        boolean done = r != null && r.fseq[p] >= seq;
        return flagWins[Registry.window(Integer.parseInt(k[0]))].receipt(seq, done, r != null && Registry.flaggable(r));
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

    //@MODULES
}
