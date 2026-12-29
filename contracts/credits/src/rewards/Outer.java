import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcRewards (spec §5.9.2, §5.7.4; plan Task 31a): the relayers' reward accounting, split from Tally by the owner's
 * decision (revision 9.9). It receives the Participation certificates of Attest (source 5), Tally's digests (6) and Mint
 * (9) (a majority of the copy, once per (epoch, source)), the Payees of each member (T), the RelayerStatus records
 * (its own mirror: Active, csReturn) and the Decision certificates (ownerShare, versions, block); `closeAccounting`
 * splits the last ended epoch's pot among the eligible relayers into Payout parts (`payouts` source end, received by
 * Exchange). It raises the participation flag (source 10, reason 1, `flags.rewards`). No CS, no bond, no pause:
 * `payable` throws. A block closes nothing here (the accounting must be able to finish); it only counts as a decision.
 */
public class CsUsdcRewards extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    /** Channel ends in table order (spec §7.11). */
    static final String[] CHANNELS = {"sets", "statuses", "flags.rewards", "participation.attest", "participation.mint",
        "participation.tally", "payouts", "decisions.rewards"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.TARGET, Chan.TARGET, Chan.SOURCE,
        Chan.TARGET};
    static final int SETS = 0;
    static final int STATUSES = 1;
    static final int FLAGS = 2;
    static final int PART_ATTEST = 3;
    static final int PART_MINT = 4;
    static final int PART_TALLY = 5;
    static final int PAYOUTS = 6;
    static final int DECISIONS = 7;
    static final int M_RELAY = 0;
    static final int M_CLOSE = 1;

    final Core core = new Core();
    final Mirror mirror = new Mirror();
    final Accounting acct = new Accounting();
    final Decisions decisions = new Decisions();
    /** The admitted versions, the owner's share and the block flag. */
    final RewardsPolicy params = new RewardsPolicy();
    final Flags flags = new Flags(Accounting.SOURCE);
    /** Received Decision proposal ids (counting only, Decision 18) and the last 16 applied below that window (getCertDone: late). */
    final SeqWin decisionWin = new SeqWin();
    final long[] late = new long[16];
    int lateAt;
    /** Received RelayerStatus seqs (counting only, Decision 18). */
    final SeqWin statusWin = new SeqWin();
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();

    public CsUsdcRewards() {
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
     * expired versions, the decisions that are due, the epochs out of the window and the participation flags. Then the gate
     * (§5.12: before the genesis only `relay` is open). What is left of the budget is `closeAccounting`'s.
     */
    private long begin(int method, Budget b) {
        long now = core.now(getBlockchainTimeMills());
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            params.prune(now);
            long old = params.ownerPpm;
            long at = now;
            for (Decisions.Pending p : decisions.pending) {
                at = p.kind == RewardsPolicy.K_PARAM && p.due <= now ? p.due : at;     // a raise is in force from its due time
            }
            decisions.runDue(now, false, params, b);
            share(old, at);
            acct.prune(Accounting.epoch(now, core.genesis.t0));
            acct.flagWork(flags, ends[FLAGS], bridge(), mirror, now, b);
        } else if (method != M_RELAY) {
            throw Err.err("state", "closed");
        }
        return now;
    }

    /** Rewards holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (SET0_HASH, more than half of set 0); then SignerSet
     * (as the vault applies it), RelayerStatus (a majority; applied by the wallet's seq alone, one that does not apply is
     * counted on its first receipt and answers `received`, then `done`), Participation (a majority, sources 5, 6 and 9,
     * once per (epoch, source), the last ended epoch), Payees (T, once per (epoch, member)) and Decision (a majority).
     * Any other type is `state`. Answers `applied`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(M_RELAY, core.budget());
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
            acct.members(c.members, now, true);
            return "applied";
        }
        if (!linked()) {
            throw Err.err("state", "genesis");
        }
        if (c.type == Cert.C_SIGNER_SET) {
            String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c,
                    payload, sigs, now);
            acct.members(core.copy.members(), now, false);
            ends[SETS].add(Cert.key(c), Cert.hashStruct(c));
            return r;
        }
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        if (c.type == Cert.C_DECISION) {
            return decision(c, payload, mask, m.signers.length, now);
        }
        if (c.type == Cert.C_PARTICIPATION || c.type == Cert.C_PAYEES) {
            long cur = Accounting.epoch(now, core.genesis.t0);
            if (c.type == Cert.C_PAYEES) {
                Cert.need(mask, core.copy.t());
                return acct.payees(c, cur, m);
            }
            Cert.need(mask, core.copy.majority());
            String r = acct.participate(c, cur, m);
            int src = c.u8(1);
            ends[src == Accounting.SRC_ATTEST ? PART_ATTEST : src == Accounting.SRC_MINT ? PART_MINT : PART_TALLY]
                    .add(Cert.key(c), Cert.hashStruct(c));
            return r;
        }
        if (c.type != Cert.C_RELAYER_STATUS) {
            throw Err.err("state", "type");
        }
        Cert.need(mask, core.copy.majority());
        long[] r = mirror.apply(c, now);
        boolean first = statusWin.first(c.u64(0));
        for (int s = 0; s < Mirror.MAX; s++) {
            if (((r[1] | r[2]) >>> s & 1) != 0) {              // the record left the mirror, or it is a new life of its wallet
                acct.free(s);
            }
        }
        if (first) {
            ends[STATUSES].add(Cert.key(c), Cert.hashStruct(c));
        } else if (r[0] == 0) {
            throw Err.err("done", "status");
        }
        return r[0] == 0 ? "received" : "applied";
    }

    /** ownerShare was `old` until `at`: Accounting keeps what the epochs ended before `at` are split with. */
    private void share(long old, long at) {
        if (params.ownerPpm != old) {
            acct.shareChanged(old, at, core.genesis.t0);
        }
    }

    /**
     * A Decision (§5.9.2): admitVersion, retireVersion, param (`ownerShare`) and block, a majority of the copy, on the
     * `decisions.rewards` target end (each proposal id once; Decisions checks the seq per (kind, key), 256 subjects at most).
     * An idle applied subject makes room for a new one; a replay of an evicted subject is `done` by its age and an executedAt more
     * than an hour ahead is `time` (both in Decisions).
     */
    private String decision(Cert c, String payload, long mask, int n, long now) {
        long old = params.ownerPpm;
        String r = decisions.receive(c, payload, mask, n, now, false, params);
        share(old, now);
        if (decisionWin.first(c.u64(0))) {
            ends[DECISIONS].add(Cert.key(c), Cert.hashStruct(c));
        } else {
            late[lateAt++ & 15] = c.u64(0) + 1;
        }
        return r;
    }

    /**
     * closeAccounting(epoch) (§5.9.2; Normal; anyone): decides the last ended epoch once the three sources (Attest, Tally's
     * digests, Mint) have sent their Participation, or 2 days after its end with what arrived (at least one): `time` before;
     * `done` for a closed epoch; `state` while another epoch is closing. The work is bounded by the call's lazy budget: it
     * answers `more` when the budget ran out (call again, it resumes) and `done` once the Payout parts are on the
     * `payouts` end.
     */
    public String closeAccounting(long epoch) {
        Budget b = core.budget();
        long now = begin(M_CLOSE, b);
        return acct.close(epoch, now, core.genesis.t0, mirror, core.copy.members(), b, ends[PAYOUTS], bridge(),
                params.ownerPpm) ? "done" : "more";
    }

    // ---- getters -------------------------------------------------------------------------------

    private long now() {
        return Math.max(getBlockchainTimeMills(), core.lastTime);
    }

    /** {"state","copyNonce","n","t","relayers","blocked"}: state 0 Unlinked, 3 Normal; the copy's size and threshold; the mirror's records. */
    @Getter
    public String getState() {
        int records = 0;
        for (Mirror.Rec r : mirror.recs) {
            records += r == null ? 0 : 1;
        }
        return Json.obj().put("state", core.state).put("copyNonce", linked() ? core.copy.nonce : -1L)
                .put("n", linked() ? core.copy.n() : 0).put("t", linked() ? core.copy.t() : 0).put("relayers", records)
                .put("blocked", params.blocked).end();
    }

    /** getAccounting(epoch): {"epoch","sources","closed","parts","eligible"}: sources 1 Attest + 2 Mint + 4 Tally arrived, closed 0|1, the Payout parts recorded and the eligible relayers of the epoch closed (or closing) last. */
    @Getter
    public String getAccounting(long epoch) {
        return acct.json(epoch);
    }

    /** getPayout(epoch, part): {"epoch","part","payloadHash","payload"} of a Payout part (payload `wallet:ppb,...`, at most 64 wallets by key) of the epoch closed last, "" otherwise. */
    @Getter
    public String getPayout(long epoch, int part) {
        return acct.payout(epoch, part, null);
    }

    /** getParams(): {"ownerShare","blocked","versions":[...],"pending"}: the owner's share as a decimal (6 decimals), the admitted versions, the decisions held. */
    @Getter
    public String getParams() {
        return Json.obj().put("ownerShare", BigDecimal.valueOf(params.ownerPpm, 6).toPlainString()).put("blocked", params.blocked)
                .raw("versions", Json.strings(params.versions.keySet().toArray(new String[0]))).put("pending", decisions.pending.size()).end();
    }

    /** getFlag(nodeWallet, reason) on flags.rewards: seq|on|at, all 0 for a flag never set (reason 1: participation). */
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
     * mirror's last for the wallet, else received, late, stale or none by the `statuses` window; Decision (proposal id)
     * pending, applied, late or none; Participation (epoch:source) and Payees (epoch:nodeWallet) applied while held,
     * late once the epoch is closed, else none.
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
                long d = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
                for (Decisions.Pending p : decisions.pending) {
                    if (p.proposalId == d) {
                        return "pending " + p.due;
                    }
                }
                if (d >= 0 && d < decisionWin.below) {
                    for (long x : late) {
                        if (x == d + 1) {
                            return "late";
                        }
                    }
                    return "none";
                }
                return decisionWin.receipt(d, true, true);
            case "Participation":
            case "Payees":
                return acct.done(type.equals("Payees"), key);
            default:
                throw Err.err("state", "type");
        }
    }

    //@MODULES
}
