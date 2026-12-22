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
 * the lock, the copy, the genesis and the block; Task 13 the slashing (FalseClaim, slashUnbound, the Slashed
 * source); Task 14 the releases (VaultView, BondClear), the appeal, the reserve and bond decisions and the end of life.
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
    static final long VALVE_MS = 180L * DAY_MS;
    static final long EXIT_MS = 30L * DAY_MS;
    static final long RETURN_MS = 60L * DAY_MS;
    /** From this long after max(slashedAt, appealAt) a slash is pooled: no `return` or `prover` (spec §5.9.3, review M-2). */
    static final long POOL_MS = 90L * 86_400_000L;
    static final int MAX_FALSE_ID = 2048;
    /**
     * Bonds' rows of the state matrix (spec §5.12; inlined from BondGate, lever 3): OPEN also before the genesis
     * (relay, bond, bindBond, bindUpdate, withdrawBondDeposit, withdrawBond), NOT_BLOCKED closed by the block (bond,
     * bindBond); every other method needs the genesis. A closed column throws `state`, the block `blocked`.
     */
    static final int OPEN = 1;
    static final int NOT_BLOCKED = 2;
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
    final VaultView view = new VaultView();
    final Decisions decisions = new Decisions();
    final Chan[] ends = new Chan[CHANNELS.length];
    /** Received RelayerStatus seqs (counting only) and received Decision proposal ids (Decision 18). */
    final SeqWin statusWin = new SeqWin();
    final SeqWin decisionWin = new SeqWin();
    final Snap snap = new Snap();
    /** The FalseClaim ids received: a done-set of 2,048 bits, no watermark, no window (spec 9.8 §5.6.1, review N-3). */
    final long[] falseIds = new long[MAX_FALSE_ID / 64];
    /** The FalseClaim ids that slashed (getCertDone: applied; the others received, Task 13 minor 2). */
    final long[] falseSlashed = new long[MAX_FALSE_ID / 64];
    /** The last 16 proposal ids (+1) applied below the decisions window, so not counted (getCertDone: late). */
    final long[] late = new long[16];
    int lateAt;

    public CsUsdcBonds() {
        super();
        for (int i = 0; i < ends.length; i++) {
            ends[i] = new Chan(CHANNELS[i]);
        }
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
     * The lazy work (§5.2), each update charged before its change: the hourly snapshot (due, charged, taken) and the
     * decisions that are due. Then the gate (§5.12; row: OPEN, NOT_BLOCKED). No lazy emission (coordinator ruling, Task 12): an emitted
     * transfer to a contract fails the whole call at the node, after the contract ran, so a lazy release of a
     * Rejected bond to a contract csReturn would fail other users' calls; a Rejected bond stays withdrawable by its
     * owner (withdrawBond, from 7 days after the status).
     */
    private long begin(int row) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {bonds.bondTotal(), bonds.depositTotal(), bonds.total, bonds.nextId,
                linked() ? core.copy.nonce : -1}, ends);
        }
        if (linked()) {
            decisions.runDue(now, false, new Target(now), b);
        }
        if (!linked() && (row & OPEN) == 0) {
            throw Err.err("state", "closed");
        }
        if (bonds.blocked && (row & NOT_BLOCKED) != 0) {
            throw Err.err("blocked", "closed");
        }
        return now;
    }

    /** The one emitted transfer of a call (Global "Moving CS"): units (10^-6 CS) to a Credits wallet; none for 0. */
    private BigDecimal emit(byte[] to, long units) {
        BigDecimal v = BigDecimal.valueOf(units, 6);
        if (units > 0) {
            sendTransaction(contractAddress, Enc.encode(to), Emit.toDouble(Emit.emittable(v)));
        }
        return v;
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
                g.mint, g.rewards}) {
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

        /**
         * The class of a decision at arrival (§5.4, §5.6.3 item 5, §5.6.4, §5.6.5; Decisions 21 and 24): block and
         * bond at once, a reserve `uphold` or `cancel` at once, the other reserve kinds and bondRelease 7 days after
         * arrival; param `state` (Decision 21). A decision failing its hard checks is refused here, before anything
         * is recorded.
         */
        @Override
        public int risk(int kind, String key, String value) {
            switch (kind) {
                case K_BLOCK:
                    return Decisions.RISK_NOW;
                case K_BOND:
                    amount(key, value);
                    return Decisions.RISK_NOW;
                case K_RESERVE:
                    if (!reserve(key, value, -1, 0, now)) {
                        throw Err.err("state", "reserve");
                    }
                    return "uphold".equals(value) || "cancel".equals(value) ? Decisions.RISK_NOW : Decisions.RISK_RAISE;
                case K_BOND_RELEASE:
                    if (!release(key)) {
                        throw Err.err("state", "bondRelease");
                    }
                    return Decisions.RISK_RAISE;
                case K_PARAM:
                    throw Err.err("state", "param");
                default:
                    return -1;
            }
        }

        /**
         * Two thirds for `bond` and `reserve`, a majority for the rest. C-2: the two thirds are of the copy's N plus the
         * ex-members whose bond Bonds still holds at stake (Bonds.atStake, from its own records; it drains by BondClear (two thirds of the plain N), returnSlash or the end of the appeal
         * window, never by this bar, so it cannot deadlock itself), so a slash that
         * shrinks the copy cannot lower the bar for its own appeal; signatures still come only from current members.
         */
        @Override
        public int threshold(int kind, String key, int n) {
            return kind == K_BOND || kind == K_RESERVE ? Cert.twoThirds(n + bonds.atStake(now)) : Cert.majority(n);
        }

        /** Applies a decision; a reserve or bondRelease whose hard checks fail now is skipped. */
        @Override
        public void apply(int kind, String key, String value, long proposalId, long executedAt, long now) {
            if (kind == K_BLOCK) {
                bonds.block(executedAt, members());
            } else if (kind == K_BOND) {
                long u = amount(key, value);
                for (Bond b : bonds.bonds.values()) {
                    if (u < bonds.bondAmount && b.held() && b.cs > u && b.excessAt == 0) {
                        b.excessAt = now + EXIT_MS;
                    }
                }
                bonds.bondAmount = u;
            } else if (kind == K_RESERVE) {
                reserve(key, value, proposalId, executedAt, now);
            } else if (kind == K_BOND_RELEASE && release(key)) {
                bonds.release(node(key));
            }
        }

        /** bondRelease's key: null for `final`, else the node wallet. */
        private byte[] node(String key) {
            return "final".equals(key) ? null : Enc.key(key);
        }

        private boolean release(String key) {
            return bonds.holds(node(key), members(), view, now);
        }
    }

    /**
     * A reserve decision (§5.6.4, Decision 24): checked at arrival (pid -1: a failed check answers false, a bad
     * list throws) and again at application (pid: its payout list is made, or false skips it). `uphold` (key a
     * slashId): the slash is under appeal, something left, before appealAt + 60 days; applied at once. `cancel` (key
     * the proposalId of an executed payout list; Task 14 review Important 1: a list paying a contract can never be
     * paid and would keep its slot): its unpaid entries are dropped, their CS stay in the reserve; at once. Key
     * `<slashId>:r` or `<slashId>:p` (one subject each, so a return and a prover of one slash never replace each other) or
     * `pool`: `return` (to the slash's csReturn, paid at payment time), `prover` (its unpaid share, not under appeal; both
     * refused when the decision's executedAt is 90 days past max(slashedAt, appealAt), the appealAt slot holding the
     * executedAt of an applied `uphold`: Gov pools the slash from there), `reimburse|0x<keccak of list>|<list>` (wallet:CS, sorted by
     * key, 1-16 entries of at least 0.001 CS, Σ at most the total less the unpaid shares, `cap`). At most 4
     * lists paid or pending (`limit`).
     */
    private boolean reserve(String key, String value, long pid, long executedAt, long now) {
        Bonds s = bonds;
        boolean rp = "return".equals(value) || "prover".equals(value);
        long n = key.matches(rp ? "[0-9]{1,18}:[rp]" : "[0-9]{1,18}") ? Long.parseLong(key.replaceAll(":.", "")) : -1;
        if ("cancel".equals(value)) {
            return pid < 0 ? s.payouts.containsKey(n) : s.payouts.remove(n) != null;
        }
        if ("uphold".equals(value)) {
            int o = s.slashAt(n);
            boolean ok = o >= 0 && s.appealed(o) && s.left(o) > 0 && now < s.appealAt(o) + RETURN_MS;
            if (ok && pid >= 0) {
                s.slashes[o + Bonds.FLAGS] |= Bonds.UPHELD;
                Recs.putLong(s.slashes, o + 120, Math.max(s.appealAt(o), executedAt));      // the pooling date counts from here
            }
            return ok;
        }
        int o = rp ? s.slashAt(n) : -1;
        if (rp ? o < 0 || key.charAt(key.length() - 1) != value.charAt(0) : !"pool".equals(key) && Enc.key(key).length != 32) {
            return false;
        }
        int lists = s.payouts.size();
        for (Decisions.Pending p : decisions.pending) {
            lists += p.kind == K_RESERVE ? 1 : 0;
        }
        if (pid < 0 && lists >= Bonds.MAX_LISTS) {
            throw Err.err("limit", "payouts");
        }
        byte[] l;
        if ("return".equals(value) || "prover".equals(value)) {
            boolean ret = value.charAt(0) == 'r';
            if (!ret && (s.unpaid(o) == 0 || s.appealed(o))
                    || pid >= 0 && Long.compareUnsigned(executedAt, Math.max(Recs.getLong(s.slashes, o + 60), s.appealAt(o)) + POOL_MS) >= 0) {
                return false;                       // Gov pools the slash from its executedAt: what is left is spent only by a `reimburse`
            }
            l = new byte[Bonds.HEAD + Bonds.PAY];
            l[0] = (byte) (ret ? Bonds.P_RETURN : Bonds.P_PROVER);
            System.arraycopy(s.slashes, o, l, 1, 8);
            System.arraycopy(s.slashes, o + (ret ? 8 : 68), l, Bonds.HEAD, 32);
        } else {
            if (!value.startsWith("reimburse|") || value.length() < 78 || value.charAt(76) != '|') {
                throw Cert.bad();
            }
            String list = value.substring(77);
            if (!Arrays.equals(Enc.bytes(value.substring(10, 76), 32, "mismatch"), Enc.text(list))) {
                throw Cert.bad();
            }
            String[] es = list.split(",");
            if (es.length > Bonds.MAX_ENTRIES) {
                throw Err.err("limit", "list");
            }
            l = new byte[Bonds.HEAD + es.length * Bonds.PAY];
            l[0] = Bonds.P_REIMBURSE;
            long sum = 0;
            for (int i = 0; i < es.length; i++) {
                int c = es[i].indexOf(':');
                String amt = es[i].substring(c + 1);
                if (c < 0 || !amt.matches("[0-9]{1,9}\\.[0-9]{6}")) {
                    throw Cert.bad();
                }
                int e = Bonds.HEAD + i * Bonds.PAY;
                byte[] w = ret(es[i].substring(0, c));
                long u = Long.parseLong(amt.replace(".", ""));
                if (u < 1000) {
                    throw Err.err("amount", "entry");
                }
                if (i > 0 && Recs.cmp(l, e - Bonds.PAY, w, 32) >= 0) {
                    throw Cert.bad();
                }
                System.arraycopy(w, 0, l, e, 32);
                Recs.putLong(l, e + 32, u);
                sum += u;
            }
            if (sum > s.total - s.unpaidShares()) {
                if (pid < 0) {
                    throw Err.err("cap", "reserve");
                }
                return false;
            }
        }
        if (pid >= 0) {
            s.payouts.put(pid, l);
        }
        return true;
    }

    /** A `bond` decision's value (key ""): CS with 6 decimals (`mismatch`), at least MIN_BOND (`cap`). */
    private static long amount(String key, String value) {
        if (!key.isEmpty() || !value.matches("[0-9]{1,9}\\.[0-9]{6}")) {
            throw Cert.bad();
        }
        long u = Long.parseLong(value.replace(".", ""));
        if (u < MIN_BOND * Bonds.UNIT) {
            throw Err.err("cap", "bond");
        }
        return u;
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal (Genesis.checkBonded: every set-0 bond bound
     * with its set-0 key; locks only the bonds of the set-0 members whose key signed, spec 9.8 N-1); then SignerSet
     * (applied as the vault does, no exclusion, M7; `sets` target end), RelayerStatus (majority; applied by the
     * wallet's statusSeq alone, N7; `statuses` target end with its SeqWin, also superseded or for a wallet with no
     * bond: answers `received`), Decision (`decisions.bonds` target end; one applied below its proposalId window is
     * not counted and answers `late` in getCertDone), FalseClaim (majority, Task 13: below), VaultView (T: the held
     * view; every former member the view shows out of the vault gets removedFromVaultAt) and BondClear (two thirds,
     * §5.6.3 item 4: the bond's own last exitNonce, out of the copy, max(exitAt, removedFromVaultAt) + 30 days ≤ at ≤
     * now, the view showing signerNonce ≥ exitNonce, locked and not slashed, else `state`; once `done`).
     *
     * FalseClaim (spec 9.8 §5.6.4, §5.4): falseId ≥ 2,048 `cap`; an id in the done-set `done`; a key Bonds never
     * bound, or the bond of its node wallet inert (never locked), `state`, not recorded (review M-1: relayed again
     * after the Bind or the lock), so it holds back no other id (N-3). Otherwise the id is recorded and counted
     * (`falseClaims` target end): the locked held bond of the key's current life is slashed (`applied`); a released
     * or slashed bond, or a key of an earlier life, answers `received`.
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(OPEN);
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
                } else {
                    late[lateAt++ & 15] = c.u64(0) + 1;
                }
                return r;
            case Cert.C_VAULT_VIEW:
                Cert.need(mask, core.copy.t());
                if (!view.apply(c, core.copy.nonce, now)) {
                    throw Err.err("done", "hour");
                }
                for (Bond x : bonds.bonds.values()) {
                    if (x.exitNonce >= 0 && x.removedAt == 0 && view.signerNonce >= x.exitNonce) {
                        x.removedAt = now;
                    }
                }
                return "applied";
            case Cert.C_BOND_CLEAR:
                Cert.need(mask, core.copy.twoThirds());
                Bond x = bonds.bond(c.b32(0));
                long en = c.u64(1);
                long at = c.u64(2);
                if (x != null && x.clearedExit == en) {
                    throw Err.err("done", "BondClear");
                }
                if (x == null || !x.locked || !x.held() || x.member || en != x.exitNonce || x.removedAt == 0
                        || view.signerNonce < en || at < Math.max(x.exitAt, x.removedAt) + EXIT_MS || at > now) {
                    throw Err.err("state", "BondClear");
                }
                x.clearedExit = en;
                return "applied";
            case Cert.C_FALSE_CLAIM:
                Cert.need(mask, core.copy.majority());
                long id = c.u64(0);
                if (id >= MAX_FALSE_ID) {
                    throw Err.err("cap", "falseId");
                }
                if (falseDone(id)) {
                    throw Err.err("done", "falseId");
                }
                String signer = c.addr(1);
                byte[] node = bonds.keyNode(signer);
                Bond b = node == null ? null : bonds.bond(node);
                if (node == null || b != null && !b.locked) {
                    throw Err.err("state", node == null ? "unbound" : "inert");
                }
                falseIds[(int) (id >>> 6)] |= 1L << id;
                ends[FALSE_CLAIMS].add(key, Cert.hashStruct(c));
                if (b == null || !b.held() || bonds.current(signer) != b) {
                    return "received";
                }
                falseSlashed[(int) (id >>> 6)] |= 1L << id;
                slash(b, signer, c.b32(4), id, now);
                return "applied";
            default:
                throw Err.err("state", "type");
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
        if (seq > bonds.statusSeq(node)) {
            bonds.walletRoom(node);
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
        long now = begin(OPEN | NOT_BLOCKED);
        byte[] w = Enc.key(initiator);
        byte[] ev = bonds.pay(w, units, now);
        if (ev != null) {
            emit(Recs.slice(ev, 0, 32), Recs.getLong(ev, 32));
        }
        return "bond " + Amt.dec(bonds.deposit(w));
    }

    /** withdrawBondDeposit(): emits the caller's unbound deposit back, at any time (spec 9.7: no lock). */
    public void withdrawBondDeposit() {
        begin(OPEN);
        byte[] w = Enc.key(initiator);
        emit(w, bonds.take(w));
    }

    /**
     * bindBond (§5.6.3 item 2; security review of Task 12): called by nodeWallet itself (`state` otherwise: the CS
     * are its deposit, so the node wallet's call is its consent, as Registry's applyRelayer); the Bind signed by
     * evmWallet and evmSigner (creditsContract = REGISTRY_KEY, the Polygon-side consent), nonce above every nonce
     * Bonds saw for the wallet, a key never bound, a deposit of exactly bondAmount that becomes bondCs. Not while
     * blocked. The bond is inert until locked. On a full bond table the idle bond bound earliest (Bonds.idle: never
     * listed, not slashed; inert for 7 days, or locked and withdrawable as an applicant's) is evicted in this call, its
     * CS emitted to its node wallet (never to csReturn, which may be a contract; owner ruling 2026-12-13, SPEC-AMEND
     * §5.6.3); none: `limit`, nothing changed.
     */
    public String bindBond(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce,
                           String walletSig, String signerSig) {
        long now = begin(OPEN | NOT_BLOCKED);
        byte[] node = owner(nodeWallet);
        byte[] r = ret(csReturn);
        Bind.verify(EVM_CHAIN_ID, bridge(), node, evmWallet, evmSigner, r, nonce, walletSig, signerSig);
        Bond ev = bonds.bonds.size() >= Bonds.MAX_BONDS ? bonds.idle(now) : null;
        bonds.bind(node, evmWallet, evmSigner, r, nonce, now, ev);
        if (linked()) {
            bonds.members(members(), core.copy.nonce, now);
        }
        if (ev != null) {
            emit(ev.node, ev.cs);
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
     * csReturn: both signatures, whatever csReturn the Bind carries (the key of a rotated
     * csReturn must be recordable by anyone, or slashUnbound would slash an honest member); its csReturn is never taken.
     */
    public String bindUpdate(String nodeWallet, String evmSigner, String csReturn, long nonce, String walletSig,
                             String signerSig) {
        long now = begin(OPEN);
        byte[] node = Enc.key(nodeWallet);
        Bond b = bonds.bond(node);
        if (b == null) {
            throw Err.err("state", "no bond");
        }
        byte[] r = ret(csReturn);
        boolean own = Arrays.equals(node, Enc.key(initiator));
        boolean walletOnly = signerSig == null || signerSig.isEmpty();
        if (!own && walletOnly) {
            throw Err.err("state", "not the node wallet");
        }
        if (walletOnly && !evmSigner.equals(b.signer)) {
            throw Err.err("signature", "signerSig");
        }
        Bind.verify(EVM_CHAIN_ID, bridge(), b.node, b.evm, evmSigner, r, nonce, walletSig, walletOnly ? null : signerSig);
        bonds.update(b, evmSigner, r, nonce, now, own);
        if (linked()) {
            bonds.members(members(), core.copy.nonce, now);
        }
        return "applied";
    }

    /** lockBond() (W, revision 9.7): the caller's held bond becomes reachable by certificates. */
    public void lockBond() {
        long now = begin(0);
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
        long now = begin(0);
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
     * Before the genesis and for an inert bond: at any time, and its keys are freed when it was never listed in an applied copy (Bonds.free). A locked bond, not
     * slashed, and not held by the end of life: a node wallet never in Bonds' copy 7 days after Cancelled or
     * Rejected, 180 days after its lock, or 30 days after it started leaving; a former member after leaving, out of
     * the copy since exitNonce for 30 days, the vault view showing it (removedFromVaultAt + 30 days) and its
     * BondClear. While blocked, a member at the block is held until a bondRelease: an early one keeps these rules,
     * the final one releases by time alone every held, locked bond (§5.6.5; coordinator ruling 2026-12-13: also a
     * member since the block, in the copy or dropped from it, as BondClear may be unreachable at the end of life).
     */
    public void withdrawBond() {
        long now = begin(OPEN);
        byte[] node = Enc.key(initiator);
        Bond b = bonds.bond(node);
        if (b == null || !b.held()) {
            throw Err.err("state", "no bond");
        }
        if (linked() && b.locked && !bonds.released) {
            if (bonds.holdsBond(node)) {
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
        bonds.drop(b);
        emit(b.ret, b.cs);
    }

    /**
     * releaseExcessBond (A, §5.6.3 item 5): from excessReleaseAt (set by a lowering `bond` decision), what a held bond
     * has above bondAmount goes to its csReturn (`state` none, `time` before, `blocked` while the end of life holds it).
     * No BondClear.
     */
    public BigDecimal releaseExcessBond(String nodeWallet) {
        long now = begin(0);
        Bond b = bonds.bond(Enc.key(nodeWallet));
        if (b == null || !b.held() || b.excessAt == 0 || b.cs <= bonds.bondAmount) {
            throw Err.err("state", "excess");
        }
        if (now < b.excessAt) {
            throw Err.err("time", "excess");
        }
        if (bonds.holdsBond(b.node)) {
            throw Err.err("blocked", "end of life");
        }
        long u = b.cs - bonds.bondAmount;
        b.cs = bonds.bondAmount;
        b.excessAt = 0;
        return emit(b.ret, u);
    }

    // ---- slashing and reserve (§5.6.4; Tasks 13-14) --------------------------------------------

    /** Whether FalseClaim id (0 ≤ id < 2,048) was received. */
    private boolean falseDone(long id) {
        return (falseIds[(int) (id >>> 6)] >>> id & 1) != 0;
    }

    /**
     * Slashes b at once (spec §5.6.4): bondCs to the reserve, its 10 % earmarked for the prover unless the prover is
     * the node wallet or its csReturn (a self-proof still slashes, no share); every key of the node wallet stops
     * counting (M7); the slash record (falseId, -1 for slashUnbound) is the source of Slashed (`slashes` source end,
     * key slashId, recordHash = hashStruct(Slashed) with bridge = Registry's key). Returns the slashId.
     */
    private long slash(Bond b, String signer, byte[] prover, long falseId, long now) {
        byte[] s20 = Enc.evm20(signer);
        long cs = b.cs;
        long id = bonds.addSlash(b.node, s20, now, prover, cs, Arrays.equals(prover, b.node) || Arrays.equals(prover, b.ret),
                falseId);
        ends[SLASHES].add(Long.toString(id), Enc.hash(Enc.text(Cert.type(Cert.C_SLASHED)), bridge(), Enc.u64(id), b.node,
                Enc.addr(s20), Enc.u64(now), prover, Enc.u64(cs)));
        b.slashId = id;
        b.cs = 0;
        bonds.markSlashed(b.node);
        return id;
    }

    /**
     * slashUnbound (A, §5.6.3 item 2, N5): slashes, with the caller as prover, the locked held bond of a member of
     * Bonds' copy whose current key in the copy is not bound to its current life 7 days after the set that made it
     * current applied (or after the bond was bound, if later). An inert or missing bond throws `state` (revision
     * 9.7); a full signerKeys table `limit` (P1: nothing could be bound); a bound key or a non-member `state`;
     * before the 7 days `time`. Returns the slashId.
     */
    public long slashUnbound(String nodeWallet) {
        long now = begin(0);
        Bond b = bonds.bond(Enc.key(nodeWallet));
        if (b == null || !b.locked) {
            throw Err.err("state", "inert");
        }
        if (bonds.keys.length / Bonds.KEY >= Bonds.MAX_KEYS) {
            throw Err.err("limit", "keys");
        }
        if (!b.held() || !b.member || bonds.current(b.setKey) == b) {
            throw Err.err("state", "bound");
        }
        if (now < b.setKeyAt + APPLICANT_MS) {
            throw Err.err("time", "unbound");
        }
        return slash(b, b.setKey, Enc.key(initiator), -1, now);
    }

    /**
     * appeal (§5.6.4, review H-1): the slashed node wallet itself, within 30 days of slashedAt, once; evidenceHash
     * 0x + 64 hex, not zero (`mismatch`). The slash is then under appeal.
     */
    public void appeal(long slashId, String evidenceHash) {
        long now = begin(0);
        byte[] h = Enc.bytes(evidenceHash, 32, "mismatch");
        if (Enc.isZero(h)) {
            throw Cert.bad();
        }
        bonds.appeal(slashId, Enc.key(initiator), h, now);
    }

    /**
     * returnSlash (A, §5.6.4): from appealAt + 60 days (`time`), unless an `uphold` applied (`state`), all that is left
     * of the slash, its prover share included, to the slashed bond's csReturn; the slash settles and its bond record
     * is compacted. No BondClear.
     */
    public BigDecimal returnSlash(long slashId) {
        long now = begin(0);
        Bonds s = bonds;
        int o = s.slashAt(slashId);
        if (o < 0 || !s.appealed(o) || s.left(o) == 0) {
            throw Err.err("state", "return");
        }
        if (now < s.appealAt(o) + RETURN_MS) {
            throw Err.err("time", "return");
        }
        byte[] to = s.bond(Recs.slice(s.slashes, o + 8, 32)).ret;
        long u = s.left(o);
        s.slashes[o + Bonds.FLAGS] |= Bonds.RETURNED;
        s.lower(o, u);
        return emit(to, u);
    }

    /**
     * payReserve (A, §5.6.4, review M-6): entry index of executed reserve list proposalId (`state` none or paid), its
     * amount re-checked now: a `return` what is left of its slash less the unpaid prover share, to the bond's current
     * csReturn; a `prover` the unpaid share, not while under appeal (`state`, the entry stays); a `reimburse` its
     * amount, only when the free reserve covers it (`state`, the entry stays; a `cancel` drops a list that cannot be
     * paid), taken from the slashes oldest first. Settled slashes compact their bonds.
     */
    public BigDecimal payReserve(long proposalId, int index) {
        begin(0);
        Bonds s = bonds;
        byte[] l = s.payouts.get(proposalId);
        int e = Bonds.HEAD + index * Bonds.PAY;
        if (l == null || index < 0 || e >= l.length || l[e + 40] != 0) {
            throw Err.err("state", "payout");
        }
        int o = s.slashAt(Recs.getLong(l, 1));
        byte[] to = Recs.slice(l, e, 32);
        long u;
        if (l[0] == Bonds.P_REIMBURSE) {
            u = Recs.getLong(l, e + 32);
            if (u > s.free()) {
                throw Err.err("state", "reserve");               // I-3: paid in full or not at all
            }
            s.spend(u);
        } else if (o < 0) {
            u = 0;
        } else if (l[0] == Bonds.P_RETURN) {
            u = s.left(o) - s.unpaid(o);
            to = u > 0 ? s.bond(to).ret : to;
            s.lower(o, u);
        } else {
            if (s.appealed(o)) {
                throw Err.err("state", "appeal");
            }
            u = s.unpaid(o);
            s.slashes[o + Bonds.FLAGS] |= Bonds.PAID;
            s.lower(o, u);
        }
        l[e + 40] = 1;
        boolean all = true;
        for (int i = Bonds.HEAD + 40; i < l.length; i += Bonds.PAY) {
            all &= l[i] != 0;
        }
        if (all) {
            s.payouts.remove(proposalId);
        }
        return emit(to, u);
    }

    // ---- getters -------------------------------------------------------------------------------

    /** state|blocked|copyNonce|bonds|deposits|unbonded|unboundKeys (the two lists: comma-joined node wallets). */
    @Getter
    public String getState() {
        boolean l = linked();
        return core.state + "|" + (bonds.blocked ? 1 : 0) + "|" + (l ? core.copy.nonce : -1) + "|" + bonds.bonds.size() + "|"
                + bonds.deps.length / Bonds.DEP + "|" + (l ? bonds.unbonded(members(), false) : "") + "|"
                + (l ? bonds.unbonded(members(), true) : "");
    }

    /** bonds|deposits|keys|wallets|slashes|payouts|pending|subjects|releases, each n/bound. */
    @Getter
    public String getBounds() {
        return bonds.bonds.size() + "/" + Bonds.MAX_BONDS + "|" + bonds.deps.length / Bonds.DEP + "/" + Bonds.MAX_DEPOSITS
                + "|" + bonds.keys.length / Bonds.KEY + "/" + Bonds.MAX_KEYS + "|" + bonds.wallets.length / Bonds.WAL + "/"
                + Bonds.MAX_WALLETS + "|" + bonds.slashes.length / Bonds.SL + "/" + Bonds.MAX_SLASHES + "|"
                + bonds.payouts.size() + "/" + Bonds.MAX_LISTS + "|" + decisions.pending.size() + "/"
                + Decisions.MAX_PENDING + "|" + decisions.seqs.last.size() + "/" + Decisions.MAX_SUBJECTS + "|"
                + bonds.releases.length / 32 + "/" + Bonds.MAX_RELEASES;
    }

    /** Bonds' CS: bonds|deposits|reserve (§10 I4: CS received − CS emitted). */
    @Getter
    public String getAccounts() {
        return Amt.dec(bonds.bondTotal()) + "|" + Amt.dec(bonds.depositTotal()) + "|" + Amt.dec(bonds.total);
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
     * By Decision 7 keys: Genesis, SignerSet none|applied; FalseClaim (falseId) applied (it slashed), received
     * (counted only) or none; VaultView (hour) applied up to the held hour; BondClear (nodeWallet:exitNonce) applied
     * while its bond holds it; RelayerStatus (nodeWallet:seq) the channel answers of §7.11 by the wallet's statusSeq
     * (applied, received, late, stale, none); Decision (proposalId) pending <ms>, applied (received in the window),
     * late (applied below the window, one of the last 16) or none.
     */
    @Getter
    public String getCertDone(String type, String key) {
        long n = key.matches("[0-9]{1,18}") ? Long.parseLong(key) : -1;
        switch (type) {
            case "Genesis":
                return core.genesis != null ? "applied" : "none";
            case "SignerSet":
                return linked() && n >= 0 && n <= core.copy.nonce ? "applied" : "none";
            case "FalseClaim":
                return n < 0 || n >= MAX_FALSE_ID || !falseDone(n) ? "none"
                        : (falseSlashed[(int) (n >>> 6)] >>> n & 1) != 0 ? "applied" : "received";
            case "VaultView":
                return n >= 0 && n <= view.hour ? "applied" : "none";
            case "BondClear":
                int k = key.indexOf(':');
                byte[] nk = k < 0 ? null : Enc.keyOrNull(key.substring(0, k));
                Bond b = nk == null ? null : bonds.bond(nk);
                return b != null && Long.toString(b.clearedExit).equals(key.substring(k + 1)) ? "applied" : "none";
            case "RelayerStatus":
                int c = key.indexOf(':');
                byte[] node = c < 0 ? null : Enc.keyOrNull(key.substring(0, c));
                if (node == null || !key.substring(c + 1).matches("[0-9]{1,18}")) {
                    return "none";
                }
                long seq = Long.parseLong(key.substring(c + 1));
                long last = bonds.statusSeq(node);
                return statusWin.receipt(seq, seq == last && bonds.wallet(node, false) >= 0, seq > last);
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
        return bonds.slashText(slashId);
    }

    @Getter
    public String getReserve() {
        return bonds.reserveText();
    }

    /** The held vault view: hour|userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId|at. */
    @Getter
    public String getVaultView() {
        return view.text();
    }

    /**
     * The end of life for key (a node wallet, or `final`): blocked|blockedAt|atBlock|released, atBlock 1 for a member at
     * the block (for `final`: how many), released 1 once its bondRelease (or the final one) applied.
     */
    @Getter
    public String getRelease(String key) {
        Bonds s = bonds;
        boolean f = "final".equals(key);
        byte[] n = f ? null : Enc.keyOrNull(key);
        if (!f && n == null) {
            return "";
        }
        return (s.blocked ? 1 : 0) + "|" + s.blockedAt + "|" + (f ? s.atBlock.length / 32 : Bonds.has(s.atBlock, n) ? 1 : 0)
                + "|" + (s.released || !f && Bonds.has(s.releases, n) ? 1 : 0);
    }

    //@MODULES
}
