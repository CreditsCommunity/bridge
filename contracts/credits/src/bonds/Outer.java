import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.Arrays;

/**
 * CsUsdcBonds (spec §5.6.3-§5.6.5, §5.14; plan Tasks 12-14): relayer CS bonds, wave 1 with Registry. Bond deposits
 * (`payable bond`), binding by the relayer's own Bind signatures in any order (bindBond, bindUpdate), the signer
 * keys (M1, P1), the lock by the owner or by its signature on the genesis (revisions 9.7 and 9.8: every other bond
 * is inert), the RelayerStatus mirror and the releases of applicants, the signer-set copy, the slash reserve and
 * the end of life. No pause; getters answer `|` text (no Json). Task 12 builds deposits, binding, keys, statuses,
 * the lock, the copy, the genesis and the block; the rules of Tasks 13-14 throw `state: todo`.
 */
public class CsUsdcBonds extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String USDC_TOKEN = "";
    /** Bond constants in whole CS (legacy Decision 5; test variants change them). */
    static final long BOND_INITIAL = 100000L;
    static final long MIN_BOND = 50000L;
    static final long BOND_MIN_PAYMENT = 10000L;
    static final long DAY_MS = 86_400_000L;
    static final long APPLICANT_MS = 7L * DAY_MS;
    static final long REJECTED_EMIT_MS = 30L * DAY_MS;
    static final long VALVE_MS = 180L * DAY_MS;
    static final long EXIT_MS = 30L * DAY_MS;
    static final int MAX_FALSE_ID = 2048;
    /** RelayerStatus codes (plan Decision 5). */
    static final int RS_EXITING = 3;
    static final int RS_EXITED = 4;
    static final int RS_SLASHED = 5;
    static final int RS_REJECTED = 6;
    static final int RS_CANCELLED = 7;
    /** Decision kinds Bonds receives (plan Decision 5). */
    static final int K_PARAM = 1;
    static final int K_BOND = 8;
    static final int K_BLOCK = 9;
    static final int K_RESERVE = 12;
    static final int K_BOND_RELEASE = 14;
    /** Channel ends in table order (spec §7.11): sets t, falseClaims t, slashes s, statuses t, decisions.bonds t. */
    static final String[] CHANNELS = {"sets", "falseClaims", "slashes", "statuses", "decisions.bonds"};
    static final int[] ROLES = {Chan.TARGET, Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.TARGET};
    static final int SETS = 0;
    static final int FALSE_CLAIMS = 1;
    static final int SLASHES = 2;
    static final int STATUSES = 3;
    static final int DECISIONS = 4;

    final Core core = new Core();
    final Bonds bonds = new Bonds();
    final Reserve reserve = new Reserve();
    final Life life = new Life();
    final VaultView view = new VaultView();
    final Decisions decisions = new Decisions();
    final Chan[] ends = new Chan[CHANNELS.length];
    /** Received RelayerStatus seqs (counting only) and received Decision proposal ids (Decision 18). */
    final SeqWin statusWin = new SeqWin();
    final SeqWin decisionWin = new SeqWin();
    final Snap snap = new Snap();

    public CsUsdcBonds() {
        super();
        for (int i = 0; i < ends.length; i++) {
            ends[i] = new Chan(CHANNELS[i]);
        }
    }

    static IllegalStateException todo() {
        return Err.err("state", "todo");
    }

    private static byte[] bridge() {
        if (REGISTRY_KEY.isEmpty()) {
            throw Err.err("state", "REGISTRY_KEY is empty");
        }
        return Enc.credits(REGISTRY_KEY);
    }

    private boolean linked() {
        return core.state == Core.ST_NORMAL;
    }

    private Members members() {
        return core.copy.members();
    }

    /**
     * The lazy work (§5.2), each update charged before its change: the hourly snapshot (due, charged, taken), the
     * decisions that are due, and, in a method that emits nothing itself and is not relay (BondGate.LAZY), the
     * emission of one Rejected applicant's bond 30 days after its status (§5.6.3 item 3). Then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {bonds.bondTotal(), bonds.depositTotal(), reserve.total, reserve.nextId,
                linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            decisions.runDue(now, false, new Target(now), b);
            if (BondGate.lazy(method)) {
                for (Bond x : bonds.bonds.values()) {
                    if (x.locked && !x.everMember && x.status == RS_REJECTED && x.held()
                            && now >= x.statusAt + REJECTED_EMIT_MS) {
                        if (b.take()) {
                            bonds.bonds.remove(Enc.of(x.node));
                            emit(x.ret, x.cs);
                        }
                        break;
                    }
                }
            }
        }
        BondGate.check(method, linked(), life.blocked);
        return now;
    }

    /** The one emitted transfer of a call (Global "Moving CS"): units (10^-6 CS) to a Credits wallet. */
    private void emit(byte[] to, long units) {
        sendTransaction(contractAddress, Enc.encode(to), Emit.toDouble(Emit.emittable(BigDecimal.valueOf(units, 6))));
    }

    /**
     * A csReturn (plan Decision 12): a canonical Credits address, not zero, not Bonds' own address, and once linked
     * none of the nine genesis addresses (`address`).
     */
    private byte[] ret(String csReturn) {
        byte[] r = Enc.key(csReturn);
        boolean bad = Enc.isZero(r) || Arrays.equals(r, Enc.key(contractAddress));
        GenesisData g = core.genesis;
        if (g != null) {
            for (byte[] a : new byte[][] {g.bridge, g.token, g.custody, g.exchange, g.attest, g.tally, g.gov, g.bonds,
                g.mint}) {
                bad |= Arrays.equals(a, r);
            }
        }
        if (bad) {
            throw Err.err("address", "csReturn");
        }
        return r;
    }

    /**
     * Bonds' decisions (§5.4, §5.6; plan Decisions 5, 21 and 22: bond, reserve, bondRelease, block) and its genesis
     * hook (Genesis.Bonds), for one call at now. One class for both: the executor defines a contract's classes in
     * name order, so a class implementing Genesis$Bonds must sort after it (an anonymous CsUsdcBonds$1 does not
     * load: ClassNotFoundException, measured on official 1518, Task 12).
     */
    final class Target implements Decisions.Target, Genesis.Bonds {
        final long now;

        Target(long now) {
            this.now = now;
        }

        /** The genesis hook (spec 9.8 §5.14 step 6): every set-0 bond bound with its set-0 key; locks the signers'. */
        @Override
        public void lock(Members set0, long signed) {
            bonds.lockSet0(set0, signed, now);
        }

        @Override
        public int risk(int kind, String key, String value) {
            switch (kind) {
                case K_BLOCK:
                    return Decisions.RISK_NOW;
                case K_PARAM:
                    throw Err.err("state", "param");
                case K_BOND:
                case K_RESERVE:
                case K_BOND_RELEASE:
                    throw todo();
                default:
                    return -1;
            }
        }

        @Override
        public int threshold(int kind, String key, int n) {
            return kind == K_BOND || kind == K_RESERVE ? Cert.twoThirds(n) : Cert.majority(n);
        }

        @Override
        public void apply(int kind, String key, String value, long executedAt, long now) {
            if (kind == K_BLOCK) {
                life.block(executedAt, members());
            }
        }
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (Genesis.checkBonded: every set-0 bond bound
     * with its set-0 key; locks only the bonds of the set-0 members whose key signed, spec 9.8 N-1); then SignerSet
     * (applied as the vault does, no exclusion, M7; `sets` target end), RelayerStatus (majority; applied by the
     * wallet's statusSeq alone, N7; `statuses` target end with its SeqWin, also superseded or for a wallet with no
     * bond: answers `received`), Decision (`decisions.bonds` target end), FalseClaim, BondClear and VaultView
     * (Tasks 13-14).
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(BondGate.M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            core.genesis = Genesis.checkBonded(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, new Target(now));
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            core.state = Core.ST_NORMAL;
            bonds.members(c.members, 0, now);
            return "applied";
        }
        if (!linked()) {
            throw Err.err("state", "no genesis");
        }
        String key = Cert.key(c);
        if (c.type == Cert.C_SIGNER_SET) {
            String r = core.copy.applySignerSet(EVM_CHAIN_ID, Enc.domainVault(EVM_CHAIN_ID, core.genesis.vault), c,
                    payload, sigs, now);
            ends[SETS].add(key, Cert.hashStruct(c));
            bonds.members(c.members, core.copy.nonce, now);
            return r;
        }
        Members m = members();
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, m, bonds.excluded(m));
        switch (c.type) {
            case Cert.C_RELAYER_STATUS:
                Cert.need(mask, core.copy.majority());
                return status(c, key, now);
            case Cert.C_DECISION:
                String r = decisions.receive(c, payload, mask, m.signers.length, now, false, new Target(now));
                if (decisionWin.first(c.u64(0))) {
                    ends[DECISIONS].add(key, Cert.hashStruct(c));
                }
                return r;
            case Cert.C_FALSE_CLAIM:
                Cert.need(mask, core.copy.majority());
                if (c.u64(0) >= MAX_FALSE_ID) {
                    throw Err.err("cap", "falseId");
                }
                byte[] node = bonds.keyNode(c.addr(1));
                Bond b = node == null ? null : bonds.bond(node);
                if (b == null || !b.locked) {
                    throw Err.err("state", "inert");
                }
                throw todo();
            default:
                throw todo();
        }
    }

    /**
     * A RelayerStatus (fields seq|relayerId|nodeWallet|status|csReturn|voteStart|voteEnd; seqs from 1): applied when
     * its seq is above the wallet's statusSeq (also for a wallet with no bond, `limit` on a full wallet table);
     * a locked bond mirrors the status (an inert one updates only statusSeq, revision 9.7) and starts leaving on
     * Exiting, Exited, Rejected, Cancelled, or Slashed without a slash here (H5); Inactive keeps the bond. A seq
     * not newer is counted once (`received`), then `done`. The csReturn of the certificate is never taken.
     */
    private String status(Cert c, String key, long now) {
        long seq = c.u64(0);
        byte[] node = c.b32(2);
        int st = c.u8(3);
        if (st > RS_CANCELLED) {
            throw Cert.bad();
        }
        boolean first = statusWin.first(seq);
        if (seq > bonds.statusSeq(node)) {
            bonds.setStatusSeq(node, seq);
            Bond b = bonds.bond(node);
            if (b != null && b.locked && b.status != st) {
                b.status = st;
                b.statusAt = now;
                if (b.leftAt == 0 && (st == RS_EXITING || st == RS_EXITED || st == RS_REJECTED || st == RS_CANCELLED
                        || st == RS_SLASHED && b.slashId < 0)) {
                    b.leftAt = now;
                }
            }
            if (first) {
                ends[STATUSES].add(key, Cert.hashStruct(c));
            }
            return "applied";
        }
        if (!first) {
            throw Err.err("done", "status");
        }
        ends[STATUSES].add(key, Cert.hashStruct(c));
        return "received";
    }

    // ---- bonds (§5.6.3) ------------------------------------------------------------------------

    /**
     * payable: only `bond` (§5.6.3 item 1): at least BOND_MIN_PAYMENT CS a payment, the total at most bondAmount,
     * not while blocked; a full table evicts the stalest deposit at least 7 days old, emitted to its wallet in this
     * call. Returns "bond <deposit>".
     */
    public String payable(BigDecimal amount, byte[] userData) {
        if (userData == null || !"bond".equals(new String(userData, java.nio.charset.StandardCharsets.ISO_8859_1))) {
            throw Err.err("state", "payable");
        }
        long units = Amt.cs(amount).unscaledValue().longValueExact();
        long now = begin(BondGate.M_BOND);
        byte[] w = Enc.key(initiator);
        byte[] ev = bonds.pay(w, units, now);
        if (ev != null) {
            emit(Recs.slice(ev, 0, 32), Recs.getLong(ev, 32));
        }
        return "bond " + Amt.dec(bonds.deposit(w));
    }

    /** withdrawBondDeposit(): emits the caller's unbound deposit back, at any time (spec 9.7: no lock). */
    public void withdrawBondDeposit() {
        begin(BondGate.M_WITHDRAW_DEPOSIT);
        byte[] w = Enc.key(initiator);
        emit(w, bonds.take(w));
    }

    /**
     * bindBond (§5.6.3 item 2; security review of Task 12): called by nodeWallet itself (`state` otherwise: the CS
     * are its deposit, so the node wallet's call is its consent, as Registry's applyRelayer); the Bind signed by
     * evmWallet and evmSigner (creditsContract = REGISTRY_KEY, the Polygon-side consent), nonce above every nonce
     * Bonds saw for the wallet, a key never bound, a deposit of exactly bondAmount that becomes bondCs. Not while
     * blocked. The bond is inert until locked.
     */
    public String bindBond(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce,
                           String walletSig, String signerSig) {
        long now = begin(BondGate.M_BIND);
        byte[] node = owner(nodeWallet);
        byte[] r = ret(csReturn);
        Bind.verify(EVM_CHAIN_ID, bridge(), node, evmWallet, evmSigner, r, nonce, walletSig, signerSig);
        Bond b = bonds.bind(node, evmWallet, evmSigner, r, nonce, now);
        if (linked()) {
            Bonds.track(b, members(), core.copy.nonce, now);
        }
        return "bound";
    }

    /** The node wallet's key when the caller is that node wallet (`state` otherwise). */
    private byte[] owner(String nodeWallet) {
        byte[] node = Enc.key(nodeWallet);
        if (!Arrays.equals(node, Enc.key(initiator))) {
            throw Err.err("state", "not the node wallet");
        }
        return node;
    }

    /**
     * bindUpdate (§5.6.3 item 2): a later Bind of the bond's bound evmWallet, in any order. The node wallet itself
     * may bind a new key (both signatures) and/or change csReturn (signerSig "" only on the bound current key,
     * walletSig alone). Anyone else may only record a new key (H1, N5, M-1: relayers relay the keys' Binds), never a
     * csReturn: both signatures, and the Bind's csReturn must be the bound one or older than the last applied
     * (`state` otherwise); its csReturn is never taken.
     */
    public String bindUpdate(String nodeWallet, String evmSigner, String csReturn, long nonce, String walletSig,
                             String signerSig) {
        long now = begin(BondGate.M_BIND_UPDATE);
        byte[] node = Enc.key(nodeWallet);
        Bond b = bonds.bond(node);
        if (b == null) {
            throw Err.err("state", "no bond");
        }
        byte[] r = ret(csReturn);
        boolean own = Arrays.equals(node, Enc.key(initiator));
        boolean walletOnly = signerSig == null || signerSig.isEmpty();
        if (!own && (walletOnly || !Arrays.equals(r, b.ret) && nonce >= b.retNonce)) {
            throw Err.err("state", "not the node wallet");
        }
        if (walletOnly && !evmSigner.equals(b.signer)) {
            throw Err.err("signature", "signerSig");
        }
        Bind.verify(EVM_CHAIN_ID, bridge(), b.node, b.evm, evmSigner, r, nonce, walletSig, walletOnly ? null : signerSig);
        bonds.update(b, evmSigner, r, nonce, now, own);
        return "applied";
    }

    /** lockBond() (W, revision 9.7): the caller's held bond becomes reachable by certificates. */
    public void lockBond() {
        long now = begin(BondGate.M_LOCK);
        Bond b = bonds.bond(Enc.key(initiator));
        if (b == null || b.locked || !b.held()) {
            throw Err.err("state", "lock");
        }
        b.locked = true;
        b.lockedAt = now;
    }

    /**
     * leaveBond (A, §5.6.3 item 4): the relayer's Leave signature (creditsContract = REGISTRY_KEY) with a nonce
     * above every nonce Bonds saw for the wallet (M5); the bond starts leaving. Already leaving: `done`.
     */
    public String leaveBond(String nodeWallet, long nonce, String walletSig) {
        long now = begin(BondGate.M_LEAVE);
        byte[] node = Enc.key(nodeWallet);
        Bond b = bonds.bond(node);
        if (b == null) {
            throw Err.err("state", "no bond");
        }
        if (b.leftAt > 0) {
            throw Err.err("done", "leaving");
        }
        if (nonce < bonds.nextNonce(node)) {
            throw Err.err("state", "nonce");
        }
        Bind.verifyLeave(EVM_CHAIN_ID, bridge(), node, b.evm, nonce, walletSig);
        bonds.seen(node, nonce);
        b.leftAt = now;
        return "leaving";
    }

    /**
     * withdrawBond() (W, §5.6.3 items 3-4, §5.6.5): emits the caller's bond to csReturn and compacts the record.
     * Before the genesis and for an inert bond: at any time, and its keys are freed (Bonds.free). A locked bond, not
     * slashed, and not held by the end of life: a node wallet never in Bonds' copy 7 days after Cancelled or
     * Rejected, 180 days after its lock, or 30 days after it started leaving; a former member after leaving, out of
     * the copy since exitNonce for 30 days, the vault view showing it (removedFromVaultAt + 30 days) and its
     * BondClear (Task 14).
     */
    public void withdrawBond() {
        long now = begin(BondGate.M_WITHDRAW_BOND);
        byte[] node = Enc.key(initiator);
        Bond b = bonds.bond(node);
        if (b == null || !b.held()) {
            throw Err.err("state", "no bond");
        }
        if (linked() && b.locked) {
            if (life.holdsBond(Enc.of(node))) {
                throw Err.err("blocked", "end of life");
            }
            if (!b.everMember) {
                if (!((b.status == RS_REJECTED || b.status == RS_CANCELLED) && now >= b.statusAt + APPLICANT_MS
                        || now >= b.lockedAt + VALVE_MS || b.leftAt > 0 && now >= b.leftAt + EXIT_MS)) {
                    throw Err.err("time", "bond");
                }
            } else {
                if (b.leftAt == 0 || b.member) {
                    throw Err.err("state", "member");
                }
                if (now < b.exitAt + EXIT_MS || b.removedAt == 0 || now < b.removedAt + EXIT_MS) {
                    throw Err.err("time", "bond");
                }
                if (b.clearedExit != b.exitNonce) {
                    throw Err.err("state", "no BondClear");
                }
            }
        }
        bonds.bonds.remove(Enc.of(node));
        if (!b.locked) {
            bonds.free(b);
        }
        emit(b.ret, b.cs);
    }

    /** releaseExcessBond (A, §5.6.3 item 5; Task 14). */
    public BigDecimal releaseExcessBond(String nodeWallet) {
        begin(BondGate.M_RELEASE_EXCESS);
        throw todo();
    }

    // ---- slashing and reserve (§5.6.4; Tasks 13-14) --------------------------------------------

    /** slashUnbound (A, §5.6.3 item 2; Task 13): an inert or missing bond throws `state` (revision 9.7). */
    public long slashUnbound(String nodeWallet) {
        begin(BondGate.M_SLASH_UNBOUND);
        Bond b = bonds.bond(Enc.key(nodeWallet));
        if (b == null || !b.locked) {
            throw Err.err("state", "inert");
        }
        if (bonds.keys.length / Bonds.KEY >= Bonds.MAX_KEYS) {
            throw Err.err("limit", "keys");
        }
        throw todo();
    }

    /** appeal (the slashed node wallet, within 30 days; Task 14). */
    public void appeal(long slashId, String evidenceHash) {
        begin(BondGate.M_APPEAL);
        throw todo();
    }

    /** returnSlash (A, from appealAt + 60 days unless upheld; Task 14). */
    public BigDecimal returnSlash(long slashId) {
        begin(BondGate.M_RETURN_SLASH);
        throw todo();
    }

    /** payReserve (A, one entry of an executed reserve decision; Task 14). */
    public BigDecimal payReserve(long proposalId, int index) {
        begin(BondGate.M_PAY_RESERVE);
        throw todo();
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|blocked|copyNonce|bonds|deposits|unbonded|unboundKeys (the two lists: comma-joined node wallets). */
    @Getter
    public String getState() {
        boolean l = linked();
        return core.state + "|" + (life.blocked ? 1 : 0) + "|" + (l ? core.copy.nonce : -1) + "|" + bonds.bonds.size() + "|"
                + bonds.deps.length / Bonds.DEP + "|" + (l ? bonds.unbonded(members(), false) : "") + "|"
                + (l ? bonds.unbonded(members(), true) : "");
    }

    /** bonds|deposits|keys|wallets|slashes|payouts|pending|subjects|releases, each n/bound. */
    @Getter
    public String getBounds() {
        return bonds.bonds.size() + "/" + Bonds.MAX_BONDS + "|" + bonds.deps.length / Bonds.DEP + "/" + Bonds.MAX_DEPOSITS
                + "|" + bonds.keys.length / Bonds.KEY + "/" + Bonds.MAX_KEYS + "|" + bonds.wallets.length / Bonds.WAL + "/"
                + Bonds.MAX_WALLETS + "|" + reserve.slashes.size() + "/" + Reserve.MAX_SLASHES + "|"
                + reserve.payouts.size() + "/" + Reserve.MAX_LISTS + "|" + decisions.pending.size() + "/"
                + Decisions.MAX_PENDING + "|" + decisions.seqs.last.size() + "/" + Decisions.MAX_SUBJECTS + "|"
                + life.releases.size() + "/" + Life.MAX_RELEASES;
    }

    /** Bonds' CS: bonds|deposits|reserve (§10 I4: CS received − CS emitted). */
    @Getter
    public String getAccounts() {
        return Amt.dec(bonds.bondTotal()) + "|" + Amt.dec(bonds.depositTotal()) + "|" + Amt.dec(reserve.total);
    }

    /** bondAmount|MIN_BOND (no param key, Decision 21). */
    @Getter
    public String getParams() {
        return Amt.dec(bonds.bondAmount) + "|" + Amt.dec(MIN_BOND * Bonds.UNIT);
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
     * By Decision 7 keys: Genesis, SignerSet none|applied; RelayerStatus (nodeWallet:seq) the channel answers of
     * §7.11 by the wallet's statusSeq (applied, received, late, stale, none); Decision (proposalId) pending <ms>,
     * applied (received in the window) or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        long n = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "SignerSet":
                return linked() && n >= 0 && n <= core.copy.nonce ? "applied" : "none";
            case "RelayerStatus":
                int c = key.indexOf(':');
                byte[] node = c < 0 ? null : Enc.keyOrNull(key.substring(0, c));
                if (node == null || !key.substring(c + 1).matches("[0-9]{1,18}")) {
                    return "none";
                }
                long seq = Long.parseLong(key.substring(c + 1));
                long last = bonds.statusSeq(node);
                return statusWin.receipt(seq, seq == last, seq > last);
            case "Decision":
                for (Decisions.Pending p : decisions.pending) {
                    if (p.proposalId == n) {
                        return "pending " + p.due;
                    }
                }
                return n < decisionWin.below ? "none" : decisionWin.receipt(n, true, true);
            default:
                throw Err.err("state", "type");
        }
    }

    @Getter
    public String getBond(String nodeWallet) {
        byte[] k = Enc.keyOrNull(nodeWallet);
        return k == null ? "" : bonds.text(k);
    }

    @Getter
    public String getBondDeposit(String wallet) {
        byte[] k = Enc.keyOrNull(wallet);
        return k == null ? "" : bonds.depositText(k);
    }

    @Getter
    public String getKey(String evmSigner) {
        return bonds.keyText(evmSigner);
    }

    @Getter
    public String getSlash(long slashId) {
        return reserve.text(slashId);
    }

    @Getter
    public String getReserve() {
        return reserve.text();
    }

    //@MODULES
}
