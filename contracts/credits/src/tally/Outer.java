import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcTally (spec §5.9.2; plan Tasks 29-31): the community voters and the community vote, digests and reward
 * accounting. Task 29 builds the genesis, the copy, the mirror of Registry's relayer records (RelayerStatus, majority,
 * `statuses` target end: the applications and their vote window), `registerVoter`, `submitVoters` (the `voters`
 * attestation of the members, positive at T, negative at a majority), `voteApplication` and the VoteOutcome records on
 * the `voteOutcomes` source end; digests, participation and payouts follow in Tasks 30-31. No CS, no bond, no pause:
 * `payable` throws. Getters answer compact JSON.
 *
 * `registerVoter` and `relay` (Genesis) are open before the genesis; `voteApplication` needs Normal and is closed by a
 * block (Task 31 sets the flag). The vote runs in block time.
 */
public class CsUsdcTally extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    /** Channel ends in table order (spec §7.11); the ends of Tasks 30-31 are there from the start (count 0 until then). */
    static final String[] CHANNELS = {"sets", "statuses", "flags.tally", "voteOutcomes", "participation.attest",
        "participation.mint", "payouts", "decisions.tally"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.SOURCE, Chan.TARGET, Chan.TARGET, Chan.SOURCE,
        Chan.TARGET};
    static final int SETS = 0;
    static final int STATUSES = 1;
    static final int FLAGS = 2;
    /** RelayerStatus code Active (Mirror names Applied and Inactive). */
    static final int ACTIVE = 1;
    static final int OUTCOMES = 3;

    final Core core = new Core();
    final Mirror mirror = new Mirror();
    final Voters voters = new Voters();
    final Votes votes = new Votes();
    final Digests digests = new Digests();
    /** The relayer flags Tally raises (source 6): divergence (reason 4); Task 31 adds participation (reason 1). */
    final Flags flags = new Flags(Digests.SOURCE);
    /** The admitted versions (the genesis ones; retiresAt Long.MAX_VALUE = not retiring). */
    final java.util.TreeMap<String, Long> versions = new java.util.TreeMap<>();
    /** The block flag (Task 31 sets it): closes `voteApplication`. */
    boolean blocked;
    /** Received RelayerStatus seqs (counting only, Decision 18). */
    final SeqWin statusWin = new SeqWin();
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();

    public CsUsdcTally() {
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
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot, the
     * pending voters periods older than yesterday, the stale voters, then (in Normal) the applications: retired, passed,
     * rejected at voteEnd, and the divergence flags. Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {linked() ? core.copy.nonce : -1}, ends);
        }
        voters.prune(now / Voters.DAY_MS, b);
        voters.evictStale(now, votes.held(), b);
        if (linked()) {
            votes.settle(mirror, voters, core.copy.members(), now, b, ends[OUTCOMES], bridge());
            digests.flagWork(flags, ends[FLAGS], bridge(), mirror, now, b);
        }
        TallyGate.check(method, linked(), blocked);
        return now;
    }

    /** Tally holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    /** The slots of the copy's members that the mirror knows: the submitters whose values count. */
    private long attesters() {
        long m = 0L;
        for (byte[] node : core.copy.members().nodes) {
            int s = mirror.slot(node);
            m |= s < 0 ? 0L : 1L << s;
        }
        return m;
    }

    // ---- voters and the vote -------------------------------------------------------------------

    /**
     * registerVoter() (§5.4, every state): the caller becomes a community voter with eligibility unknown until a
     * `voters` value is accepted (D19); with all 1,024 slots taken the oldest evictable voter goes (stale, or accepted
     * false; never one with a vote on an open application or a pending attestation), none `limit`. A wallet registers
     * once (`state`). Returns the voter slot.
     */
    public long registerVoter() {
        long now = begin(TallyGate.M_REGISTER);
        return voters.register(Enc.key(initiator), now, votes.held());
    }

    /**
     * submitVoters(day, chunk, payload, version) (a member of the copy with a recorded status; an admitted version):
     * payload `chunkIndex|chunkCount|wallet:E,...` for day today or yesterday, see Voters.submit. Returns "pending k" or
     * "accepted".
     */
    public String submitVoters(long day, int chunk, String payload, String version) {
        long now = begin(TallyGate.M_SUBMIT_VOTERS);
        byte[] node = Enc.key(initiator);
        int me = mirror.slot(node);
        if (core.copy.members().indexOfNode(node) < 0 || me < 0) {
            throw Err.err("not relayer", "caller");
        }
        Long retires = versions.get(version);
        if (retires == null || now >= retires) {
            throw Err.err("version", "not admitted");
        }
        if (payload == null || payload.isEmpty() || payload.length() > Cert.MAX_PAYLOAD) {
            throw Err.err("mismatch", "payload");
        }
        for (int i = 0; i < payload.length(); i++) {
            if (payload.charAt(i) <= 0x20 || payload.charAt(i) >= 0x7f) {
                throw Err.err("mismatch", "payload");
            }
        }
        return voters.submit(me, day, chunk, payload, now / Voters.DAY_MS, attesters(), core.copy.n());
    }

    /**
     * voteApplication(relayerId, yes) (§5.9.2; Normal, not blocked): by a member of the copy (as a relayer) or by a
     * registered voter that was registered strictly before the application's voteStart and is eligible now; never the
     * applicant; one vote per wallet, final; until voteEnd (`time`). The vote that makes the rule hold decides the
     * application at once (one VoteOutcome record, the method body's one emission).
     */
    public void voteApplication(long relayerId, boolean yes) {
        long now = begin(TallyGate.M_VOTE);
        Votes.App a = votes.vote(mirror, mirror.slotOfId(relayerId), voters, core.copy.members(), Enc.key(initiator), yes, now);
        if (a.passedAt != 0L && a.out == 0) {
            votes.decide(a, true, ends[OUTCOMES], bridge());
        }
    }

    // ---- digests --------------------------------------------------------------------------------

    /**
     * submitDigest(period, digestHash, version) (§7.6; Normal): by a member of the copy whose status the mirror holds as
     * Active or Inactive, an admitted version, `digestHash` 0x + 64 hex, for the current or the previous hour (`time`), one
     * digest per member and period (see Digests). The first hash to reach T (of the copy now) counted submitters, the
     * Active members of the copy, is the period's digest and every other hash gets a divergence mark: 3 marks in 24 periods
     * raise the flag (reason 4) at the next call. An Inactive member's digest is compared, not counted. Returns "pending k",
     * "accepted" or "divergent".
     */
    public String submitDigest(long period, String digestHash, String version) {
        long now = begin(TallyGate.M_DIGEST);
        byte[] node = Enc.key(initiator);
        int me = mirror.slot(node);
        if (core.copy.members().indexOfNode(node) < 0 || me < 0 || mirror.recs[me].status != ACTIVE
                && mirror.recs[me].status != Mirror.INACTIVE) {
            throw Err.err("not relayer", "caller");
        }
        Long retires = versions.get(version);
        if (retires == null || now >= retires) {
            throw Err.err("version", "not admitted");
        }
        byte[] hash = Enc.bytes(digestHash, 32, "mismatch");
        return digests.submit(period, hash, me, now / Snap.HOUR_MS, counted(), core.copy.t());
    }

    /** The slots that count towards T: the Active records of the copy's members. */
    private long counted() {
        long m = attesters();
        for (int s = 0; s < Mirror.MAX; s++) {
            if (mirror.recs[s] != null && mirror.recs[s].status != ACTIVE) {
                m &= ~(1L << s);
            }
        }
        return m;
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, more than half of set 0; the versions of
     * the genesis are the admitted ones); then SignerSet (applied as the vault does; `sets` target end) and RelayerStatus
     * (a majority of the copy; `statuses` target end). Any other type is `state`. A RelayerStatus is applied by the
     * wallet's seq alone (Mirror); one that does not apply (an older seq, or a wallet evicted at or above it) is counted on
     * its first receipt and answers `received`, then `done`; a full mirror with no record to evict is `limit` (not
     * counted: relayed again after the older statuses). Answers `applied`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(TallyGate.M_RELAY);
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
                voters.freeSubmitter(s);
                digests.free(s);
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

    private long now() {
        return Math.max(getBlockchainTimeMills(), core.lastTime);
    }

    /** {"state","copyNonce","n","t","relayers","voters","blocked"}: state 0 Unlinked, 3 Normal; the copy's size and threshold; counts. */
    @Getter
    public String getState() {
        int records = 0;
        for (Mirror.Rec r : mirror.recs) {
            records += r == null ? 0 : 1;
        }
        return Json.obj().put("state", core.state).put("copyNonce", linked() ? core.copy.nonce : -1L)
                .put("n", linked() ? core.copy.n() : 0).put("t", linked() ? core.copy.t() : 0).put("relayers", records)
                .put("voters", voters.count()).put("blocked", blocked).end();
    }

    /** getVoter(wallet): {"slot","wallet","registeredAt","eligible","lastPositiveDay"}, "" when not registered. */
    @Getter
    public String getVoter(String wallet) {
        return voters.json(voters.findKey(Enc.key(wallet)), true);
    }

    /** getVoters(from, count): [{"slot","wallet","registeredAt","eligible"}] of the registered voters with slot >= from, by slot, at most count (<= 100). */
    @Getter
    public String getVoters(int from, int count) {
        return voters.list(from, count);
    }

    /**
     * getApplication(relayerId): {"id","status","voteStart","voteEnd","passedAt","decided"(0 open, 1 passed, 2 rejected),
     * "votesYesVoters","votesNo","yesRelayers","n","yesTotal","e","needRelayers","needTotal","passes"} evaluated now (a
     * decided application has dropped its relayer votes); "" for an id the mirror does not hold.
     */
    @Getter
    public String getApplication(long relayerId) {
        return votes.json(mirror, relayerId, voters, linked() ? core.copy.members() : null, now());
    }

    /** getVoteOutcome(relayerId): {"relayerId","voteStart","passed","passedAt"} of its latest decided vote (the VoteOutcome record), "" while none. */
    @Getter
    public String getVoteOutcome(long relayerId) {
        return votes.outcome(mirror, relayerId);
    }

    /** getDigests(): [{"period","accepted","hashes":[{"hash","count","slots"}],"marked":[slots]}] of the kept periods (2), oldest first. */
    @Getter
    public String getDigests() {
        return digests.json(linked() ? counted() : 0L);
    }

    /** getFlag(nodeWallet, reason) on flags.tally: seq|on|at, all 0 for a flag never set (reason 4: divergence). */
    @Getter
    public String getFlag(String nodeWallet, int reason) {
        return flags.text(Enc.key(nodeWallet), reason);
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
