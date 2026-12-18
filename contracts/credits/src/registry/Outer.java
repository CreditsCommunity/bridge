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
    /** Channel ends in table order (spec §7.11): sets s, slashes t, statuses s, flags.<source> t, conditionsDays t, voteOutcomes t, decisions.registry t. */
    static final String[] CHANNELS = {"sets", "slashes", "statuses", "flags.token", "flags.attest", "flags.tally",
        "flags.mint", "conditionsDays", "voteOutcomes", "decisions.registry"};
    static final int[] ROLES = {Chan.SOURCE, Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.TARGET, Chan.TARGET,
        Chan.TARGET, Chan.TARGET, Chan.TARGET, Chan.TARGET};
    static final int SETS = 0;
    static final int SLASHES = 1;
    static final int STATUSES = 2;
    static final int FLAGS = 3;

    final Core core = new Core();
    final Registry registry = new Registry();
    final Versions versions = new Versions();
    /** Received-seq windows of the four flag channels (Token, Attest, Tally, Mint; counting only, Decision 18). */
    final SeqWin[] flagWins = new SeqWin[4];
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
     * (signer-set nonce, Active count, §7.6) the Exiting records 30 days past their exit (Exited) and the Applied records past their lifetime (Cancelled). Then the gate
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
            registry.setStatus(r, Registry.CANCELLED, now);
        }
        RegistryGate.check(method, core.state, blocked);
        return now;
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
     * taken the oldest Rejected record kept 7 days is evicted, else `limit`. Status Applied; in Normal the 14-day vote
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
        if (registry.relayers.size() >= Registry.MAX) {
            Relayer v = registry.victim(now);
            if (v != null && !Arrays.equals(v.node, node)) {
                registry.compact(v);
            }
        }
        registry.checkNew(node, wallet, signer);
        Bind.verify(EVM_CHAIN_ID, bridge(), node, evmWallet, evmSigner, cs, registry.applyNonce(node), walletSig,
                signerSig);
        Relayer r = registry.add(node, wallet, signer, cs, signatureUrl, nodeApi, version, walletSig, signerSig, now);
        if (core.state == Core.ST_NORMAL) {
            r.voteStart = now;
            r.voteEnd = now + Registry.VOTE_MS;
        }
        fin(now, false);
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
        if (core.state != Core.ST_NORMAL) {
            throw Err.err("state", "awaiting");
        }
        Relayer r = caller();
        registry.checkLeave(r, now);
        if (!((walletSig == null || walletSig.isEmpty()) && Registry.lostKey(r, now))) {
            Bind.verifyLeave(EVM_CHAIN_ID, bridge(), r.node, Enc.of(r.wallet), r.nonce, walletSig);
        }
        r.nonce++;
        r.exitAt = now;
        registry.setStatus(r, Registry.EXITING, now);
        fin(now, false);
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
