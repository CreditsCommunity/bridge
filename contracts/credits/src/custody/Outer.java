import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;
import java.util.List;

/**
 * CsUsdcCustody (spec §5.6.1, §5.6.2; plan Tasks 22-23): the withdrawal records and their roots. `relay` of a Burn
 * certificate (a majority of Custody's copy, strictly in id order) creates the record of the withdrawal the vault will
 * pay; the claim hash is recomputed from the record, never taken from a caller. Records are kept 256-511 in full, then
 * folded into bucket roots and fold roots (Roots). `creditsConfirmations` is Custody's only `param` key (it sets
 * `proofDepth`). Custody has no pause, no bonds and no `block`; it holds no CS. Task 22 builds the genesis, the signer-set
 * copy, `Burn` and the decisions; Task 23 the proof of a false signature, the signer history and the false-claim
 * records. Getters answer `|` text (no Json).
 */
public class CsUsdcCustody extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    static final String USDC_TOKEN = "";
    /** Withdrawals per bucket root (a power of two; the vault proof's depth is log2 of it plus 10 for a folded one). */
    static final long WITHDRAWAL_BUCKET = 256L;
    static final int K_PARAM = 1;
    /** Channel ends in table order (spec §7.11): burns t, sets t, falseClaims s, decisions.custody t. */
    static final String[] CHANNELS = {"burns", "sets", "falseClaims", "decisions.custody"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.TARGET};
    static final int BURNS = 0;
    static final int SETS = 1;
    static final int FALSE_CLAIMS = 2;
    static final int DECISIONS = 3;
    /** creditsConfirmations: the initial value and the range of a decision (spec §11; legacy Params). */
    static final long CONFIRMATIONS_MIN = 10L;
    static final long CONFIRMATIONS_MAX = 10_000L;

    final Core core = new Core();
    final Withdrawals withdrawals = new Withdrawals();
    final History history = new History();
    final FalseClaims falseClaims = new FalseClaims();
    final Decisions decisions = new Decisions();
    /** Received Decision proposal ids (counting only, Decision 18) and the last 16 applied below that window (getCertDone: late). */
    final SeqWin decisionWin = new SeqWin();
    final long[] late = new long[16];
    int lateAt;
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();
    long creditsConfirmations = CONFIRMATIONS_MIN;

    public CsUsdcCustody() {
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
     * The lazy work (§5.2), one budget of 50 per call, each update charged before its change: the hourly snapshot
     * (nextWithdrawalId, folds, copy nonce, §7.6) and the decisions that are due. Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {withdrawals.next(), withdrawals.roots.folds(), falseClaims.next, linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            decisions.runDue(now, false, new Target(), b);
        }
        CustodyGate.check(method, linked());
        return now;
    }

    /** Custody holds no CS: every payment throws, so the node returns it. */
    public String payable(BigDecimal amount, byte[] userData) {
        throw Err.err("state", "payable");
    }

    /**
     * Custody's decisions (§5.4, §5.6.1): `param` with the key `creditsConfirmations` only (a whole number of blocks,
     * 10 to 10,000, `cap`; any other key or kind, `block` included, is `state`). A lower depth raises the risk (relayers
     * sign sooner), so it waits 7 days; an equal or higher one applies at once. Majority.
     */
    final class Target implements Decisions.Target {
        @Override
        public int risk(int kind, String key, String value) {
            if (kind != K_PARAM || !"creditsConfirmations".equals(key)) {
                return -1;
            }
            long v = depth(value);
            // a lower depth raises the risk (relayers sign sooner), so it waits 7 days
            return v < creditsConfirmations ? Decisions.RISK_RAISE : Decisions.RISK_LOWER;
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            creditsConfirmations = depth(value);
        }
    }

    /** A creditsConfirmations value: 1 to 5 digits (`mismatch`), within the range (`cap`). */
    private static long depth(String value) {
        if (!value.matches("0|[1-9][0-9]{0,4}")) {                 // canonical: no sign, no leading zero
            throw Cert.bad();
        }
        long v = Long.parseLong(value);
        if (v < CONFIRMATIONS_MIN || v > CONFIRMATIONS_MAX) {
            throw Err.err("cap", "creditsConfirmations");
        }
        return v;
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4), open in every state: Genesis before Normal (SET0_HASH, then the copy
     * and Normal); then SignerSet (`sets` target end), Burn (a majority, `withdrawalId` = nextWithdrawalId: a lower id
     * is `done`, a higher one `state`; creates the record; `burns` target end) and Decision (`decisions.custody` target
     * end; `param` creditsConfirmations; one applied below its proposalId window answers `late` in getCertDone). Every
     * other type is `state`. Answers `applied`, or `pending <ms>` for a decision that waits.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(CustodyGate.M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            core.genesis = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, SET0_HASH);
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            history.add(core.copy.members());
            core.state = Core.ST_NORMAL;
            return "applied";
        }
        if (!linked()) {
            throw Err.err("state", "genesis");
        }
        if (c.type == Cert.C_SIGNER_SET) {
            String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c,
                    payload, sigs, now);
            history.add(core.copy.members());
            ends[SETS].add(Cert.key(c), Cert.hashStruct(c));
            return r;
        }
        Members m = core.copy.members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, 0L);
        if (c.type == Cert.C_BURN) {
            Cert.need(mask, core.copy.majority());
            if (c.u64(0) < withdrawals.next()) {
                throw Err.err("done", "burn");
            }
            burn(c, now);
            return "applied";
        }
        if (c.type != Cert.C_DECISION) {
            throw Err.err("state", "type");
        }
        String r = decisions.receive(c, payload, mask, m.signers.length, now, false, new Target());
        if (decisionWin.first(c.u64(0))) {
            ends[DECISIONS].add(Cert.key(c), Cert.hashStruct(c));
        } else {
            late[lateAt++ & 15] = c.u64(0) + 1;
        }
        return r;
    }

    /** The record of a Burn certificate and its `burns` target end: the one way to apply it (relay, relayMany). */
    private void burn(Cert c, long now) {
        withdrawals.add(c.u64(0), c.u8(1), c.b32(2), Enc.bytes(c.addr(3), 20, "mismatch"), c.units(4), c.b32(5),
                Enc.bytes(c.addr(6), 20, "mismatch"), now);
        ends[BURNS].add(Cert.key(c), Cert.hashStruct(c));
    }

    /**
     * relayMany("Burn", entries) (§5.4 "Several certificates in one call"): up to 16 Burn certificates (Cert.many),
     * every one parsed first, then taken in order, one line each: `done` below nextWithdrawalId, `order` above it (both
     * before any recovery), `signature` below the majority, else `applied` as by relay. Strict: after an entry that is
     * not applied the later ids answer `order`. Anything else refused throws and nothing of the call stays.
     */
    public String relayMany(String type, String entries) {
        long now = begin(CustodyGate.M_RELAY);
        if (!linked() || !"Burn".equals(type)) {
            throw Err.err("state", "type");
        }
        String[] sigs = new String[16];
        Cert[] c = Cert.many(type, entries, bridge(), sigs);
        Members m = core.copy.members();
        String[] out = new String[c.length];
        for (int i = 0; i < c.length; i++) {
            long id = c[i].u64(0);
            if (id != withdrawals.next()) {
                out[i] = id < withdrawals.next() ? "done" : "order";
            } else if (Long.bitCount(Cert.signers(Cert.digest(EVM_CHAIN_ID, c[i]), sigs[i], m, 0L))
                    < core.copy.majority()) {
                out[i] = "signature";
            } else {
                burn(c[i], now);
                out[i] = "applied";
            }
        }
        return String.join("\n", out);
    }

    // ---- proveFalseSignature -------------------------------------------------------------------

    /**
     * proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sigHex, merklePath) (A; spec §5.6.4), open in every
     * state once linked (C1), with no certificate. The Claim is hashed in the vault's domain (kind 0 or 1: `proof` /
     * `address` / `amount` from claimHash); the signer recovered from sigHex must be a key of the signer history (`proof`)
     * with no false claim yet (`done`); the caller is not that key's node wallet (`proof`); the claim must be false
     * (Proof.isFalse, else `proof`). Then, at once: the false claim record (the last 256 kept), the key's mark, the
     * `falseClaims` source end (hashStruct(FalseClaim)). Returns the falseId.
     */
    public long proveFalseSignature(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback,
            String sigHex, String merklePath) {
        long now = begin(CustodyGate.M_PROVE);
        byte[] h = Withdrawals.claimHash(id, kind, to, amount, creditsTo, fallback);
        String signer = Proof.signer(Enc.digest(Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), h), sigHex);
        int i = history.find(Enc.bytes(signer, 20, "proof"));
        if (i < 0) {
            throw Err.err("proof", "signer");
        }
        if (history.claim(i) >= 0) {
            throw Err.err("done", "false claim");
        }
        byte[] prover = Enc.key(initiator);
        if (Arrays.equals(prover, history.node(i))) {
            throw Err.err("proof", "prover");
        }
        if (!Proof.isFalse(id, h, withdrawals, now, Proof.depthMs(creditsConfirmations), merklePath)) {
            throw Err.err("proof", "not false");
        }
        long f = falseClaims.add(i, id, h, prover, now);
        history.mark(i, f);
        ends[FALSE_CLAIMS].add(Long.toString(f), Cert.hashStruct(Cert.parse("FalseClaim", falseClaims.text(f, history), "", bridge())));
        return f;
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|copyNonce|t0|nextWithdrawalId (copyNonce and t0 -1 before the genesis). */
    @Getter
    public String getState() {
        boolean l = linked();
        return core.state + "|" + (l ? core.copy.nonce : -1) + "|" + (l ? core.genesis.t0 : -1) + "|" + withdrawals.next();
    }

    /** creditsConfirmations|proofDepthMs (proofDepth = max(100, 10 x creditsConfirmations) blocks of 2,000 ms). */
    @Getter
    public String getParams() {
        return creditsConfirmations + "|" + Proof.depthMs(creditsConfirmations);
    }

    /** id|kind|from|to|creditsTo|fallback|amount|time|hash of a kept record, "" when not kept (kind 0: creditsTo and fallback empty). */
    @Getter
    public String getWithdrawal(long id) {
        return withdrawals.text(id);
    }

    /** The kept records from id on, at most min(n, 100), one getWithdrawal line each, joined by \n. */
    @Getter
    public String getWithdrawalsFrom(long id, int n) {
        return withdrawals.from(id, n);
    }

    /** The root (0x hex) of complete bucket b while its fold is open, "" otherwise. */
    @Getter
    public String getWithdrawalRoot(long bucket) {
        byte[] r = withdrawals.roots.root(bucket);
        return r == null ? "" : Enc.of(r);
    }

    /** The root (0x hex) of fold f, "" when there is none. */
    @Getter
    public String getWithdrawalFoldRoot(long fold) {
        byte[] r = withdrawals.roots.fold(fold);
        return r == null ? "" : Enc.of(r);
    }

    @Getter
    public long getNextWithdrawalId() {
        return withdrawals.next();
    }

    /** hashStruct(Claim) (0x hex) of the arguments, as the vault computes it; kind 0 takes empty creditsTo and fallback. */
    @Getter
    public String claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback) {
        return Enc.of(Withdrawals.claimHash(id, kind, to, amount, creditsTo, fallback));
    }

    /** The FalseClaim fields in catalogue order, falseId|signer|withdrawalId|claimHash|prover|provedAt; "" when evicted (only the last 256 are kept) or not made. */
    @Getter
    public String getFalseClaim(long falseId) {
        return falseClaims.text(falseId, history);
    }

    /** The falseId of the false claim recorded for signer (0x + 40 hex), "" when none (or the signer is not in the history). */
    @Getter
    public String getFalseClaimOf(String signer) {
        byte[] s = signer.matches("0x[0-9a-f]{40}") ? Enc.bytes(signer, 20, "address") : null;
        int i = s == null ? -1 : history.find(s);
        return i < 0 || history.claim(i) < 0 ? "" : Long.toString(history.claim(i));
    }

    /** signer|nodeWallet|marked lines of the history from index `from`, at most min(count, 100). */
    @Getter
    public String getSignerHistory(int from, int count) {
        return history.text(from, count);
    }

    /** size|unrecorded: the keys held (at most 2,048) and the keys of applied sets that did not fit (0 unless Registry's bound was exceeded). */
    @Getter
    public String getHistoryInfo() {
        return history.size() + "|" + history.unrecorded;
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
     * By Decision 7 keys: Genesis, SignerSet none|applied; Burn (withdrawalId) applied below nextWithdrawalId, else none;
     * Decision (proposalId) pending <ms>, applied (received in the window), late (applied below the window, one of the
     * last 16) or none.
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
            case "Burn":
                done = n >= 0 && n < withdrawals.next();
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

    /** getCertDone for each of 1 to 100 keys joined by `,` (`limit`), in their order, joined by \n (§5.2). */
    @Getter
    public String getCertsDone(String type, String keys) {
        String[] k = keys.split(",", -1);
        if (keys.isEmpty() || k.length > 100) {
            throw Err.err("limit", "1 to 100 keys");
        }
        for (int i = 0; i < k.length; i++) {
            k[i] = getCertDone(type, k[i]);
        }
        return String.join("\n", k);
    }

    //@MODULES
}
