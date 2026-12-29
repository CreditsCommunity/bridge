import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * CsUsdcExchange (spec §5.7; plan Tasks 9-11): the asks and their CS escrow, the held band with the
 * accumulator of qualifying fills, the credits from Token and the debit records back to it (the last 512, no
 * roots), the band by BandDay certificate, the reward pots with their Payout parts, and CS claims. No Decision, no
 * pause, no block; getters answer `|` text.
 */
public class CsUsdcExchange extends SmartContract {

    static final long EVM_CHAIN_ID = 137L;
    static final String REGISTRY_KEY = "";
    static final String SET0_HASH = "";
    static final String USDC_TOKEN = "";
    /** Hard caps (spec §5.7.2, §11): 10^-6 csUSDC units; the band ratchet in percent. */
    static final long MAX_CREDIT = 200_000_000_000L;
    /** Buys (kind 0) spend only while the rolling window holds less than this; the rest of MAX_CREDIT is for conversions (F1-3). */
    static final long BUY_WINDOW = MAX_CREDIT / 4 * 3;
    static final long SLICE_MAX = 1_000_000_000L;
    static final long CONVERSION_MAX_HARD = 100_000_000L;
    static final int BAND_DOWN_MAX = 20;
    static final int BAND_UP_MAX = 100;
    static final int MAX_FILLS = 50;
    static final int SLICE_FILLS = 25;
    static final int MAX_DEBITS = 512;
    static final int MAX_PAYABLE = 128;
    static final long HOUR_MS = 3_600_000L;
    static final long EPOCH_MS = 7L * 86_400_000L;
    static final byte[] ZERO = new byte[32];
    /** Channel ends in table order (Decision 18, spec §7.11): credits t, debits s, sets t, payouts t. */
    static final String CH_CREDITS = "credits";
    static final String CH_DEBITS = "debits";
    static final String CH_SETS = "sets";
    static final String CH_PAYOUTS = "payouts";
    static final String[] CHANNELS = {CH_CREDITS, CH_DEBITS, CH_SETS, CH_PAYOUTS};
    static final int[] ROLES = {Chan.TARGET, Chan.SOURCE, Chan.TARGET, Chan.TARGET};
    static final int CREDITS = 0, DEBITS = 1, SETS = 2, PAYOUTS = 3;

    final Core core = new Core();
    final Book book = new Book();
    final Band band = new Band();
    final CsClaims claims = new CsClaims();
    final Done credits = new Done();
    /** The record hash of the applied credit at 32 × (creditId mod 256); grown to the highest slot written. */
    byte[] hashes = Recs.EMPTY;
    /** Applied kind-0 and kind-1 volume per hour of the last 24 (H2); win[0] is hour winHour. */
    final long[] win = new long[24];
    long winHour;
    /** Debit records id ‖ creditId ‖ kind ‖ wallet32 ‖ units ‖ time, the last MAX_DEBITS. */
    final ArrayList<byte[]> debits = new ArrayList<>();
    /** Debit ids from 0, as credit ids (Done's watermark starts at 0) and Token's strict ExchangeDebits fromId. */
    long nextDebitId;
    /** Per applied credit of the window: creditId → {amount, spent, fromDebit, toDebit}. */
    final java.util.TreeMap<Long, long[]> applied = new java.util.TreeMap<>();
    /** CS bought by the buyback per epoch and their Payout parts (spec §5.7.4). */
    final Pots pots = new Pots();
    final Chan[] ends = new Chan[CHANNELS.length];
    final Snap snap = new Snap();

    public CsUsdcExchange() {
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

    /**
     * The lazy work (§5.2), each update charged before its change: the hourly snapshot (due, charged, taken),
     * then at an epoch roll the epochs below the four open ones close into the new epoch's pot and the CS dust
     * joins it (§5.7.3, §5.7.4, I4); then the gate (§5.12).
     */
    private long begin(int method) {
        long now = core.now(getBlockchainTimeMills());
        Budget b = core.budget();
        if (snap.due(now) && b.take()) {
            snap.take(now, new long[] {nextDebitId, book.escrow, claims.sum(), claims.dust, pots.held(), band.ref,
                core.copy == null ? -1 : core.copy.nonce}, ends);
        }
        long e = epoch(now);
        if (linked() && e > pots.rolled && b.take()) {
            pots.roll(e);
            pots.add(e, claims.dust);
            claims.dust = 0;
        }
        Gate.check(method, linked());
        return now;
    }

    private long epoch(long now) {
        return core.genesis == null || now < core.genesis.t0 ? 0 : (now - core.genesis.t0) / EPOCH_MS;
    }

    /** The one emitted transfer of a call (Global "Moving CS"): e to a Credits wallet. */
    private void emit(byte[] to, BigDecimal e) {
        sendTransaction(contractAddress, Enc.encode(to), Emit.toDouble(e));
    }

    /**
     * CS returned to owner emitted at once (§5.7.3): at least 0.001 CS can be emitted (the rest to the dust), else
     * all to the dust.
     */
    private void payOut(byte[] owner, long units) {
        BigDecimal e = Emit.emittable(BigDecimal.valueOf(units, 6));
        long u = e.unscaledValue().longValue();
        if (u < CsClaims.MIN_DELIVERY) {
            claims.dust += units;
            return;
        }
        claims.dust += units - u;
        emit(owner, e);
    }

    /**
     * CS an eviction by another maker's ask returns to owner (§5.7.3, Task 15): below 1 CS for a wallet without a
     * claim, emitted (payOut); otherwise credited to its claim (`limit` without room: the call fails and nothing
     * changes). A cancel pays its caller directly (cancelAsk, final review I-2).
     */
    private void returnCs(byte[] owner, long units, long now) {
        if (units < CsClaims.ONE_CS && claims.of(owner) == 0) {
            payOut(owner, units);
        } else if (!claims.credit(owner, BigDecimal.valueOf(units, 6), now, true)) {
            throw Err.err("limit", "claims");
        }
    }

    // ---- relay ---------------------------------------------------------------------------------

    /**
     * relay(type, fields, payload, sigs) (§5.4): Genesis before Normal; then SignerSet (`sets` target end),
     * ExchangeCredit (majority, window 256, `credits` target end), BandDay (majority, the ratchet, no channel) and
     * Payout (T, `pending` until its part is paid, `payouts` target end on first acceptance).
     */
    public String relay(String type, String fields, String payload, String sigs) {
        long now = begin(Gate.M_RELAY);
        Cert c = Cert.parse(type, fields, payload, bridge());
        if (c.type == Cert.C_GENESIS) {
            if (core.genesis != null) {
                throw Err.err("done", "genesis");
            }
            core.genesis = Genesis.check(EVM_CHAIN_ID, c, payload, sigs, REGISTRY_KEY, SET0_HASH);
            core.copy = new Copy();
            core.copy.genesis(c.members, now);
            core.state = Core.ST_NORMAL;
            band.open(now / Band.DAY_MS, core.genesis.conservativePrice);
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
            return r;
        }
        long mask = Cert.signers(Cert.digest(EVM_CHAIN_ID, c), sigs, core.copy.members(), 0L);
        switch (c.type) {
            case Cert.C_EXCHANGE_CREDIT:
                Cert.need(mask, core.copy.majority());
                long id = c.u64(0);
                if (credits.has(id)) {
                    throw Err.err("done", "credit");
                }
                if (c.u8(1) > 2) {
                    throw Cert.bad();
                }
                exchangeCredit(c, now);
                return "applied";
            case Cert.C_BAND_DAY:
                Cert.need(mask, core.copy.majority());
                band.certify(c.u64(0), now / Band.DAY_MS, c.u64(1), c.u64(2), c.u64(3), BAND_DOWN_MAX, BAND_UP_MAX);
                return "applied";
            case Cert.C_PAYOUT:
                Cert.need(mask, core.copy.t());
                long ep = c.u64(0);
                int part = (int) Math.min(c.u64(1), Pots.MAX_PARTS);
                boolean first = !pots.received(ep, part);
                String r = pots.payout(now, epoch(now), ep, part, c.payload, claims);
                if (first) {
                    ends[PAYOUTS].add(key, Cert.hashStruct(c));
                }
                return r;
            default:
                throw Err.err("state", "type");
        }
    }

    /**
     * Applies an ExchangeCredit certificate and its `credits` target end: the one way to apply it (relay, relayMany).
     * Returns the fills it made.
     */
    private int exchangeCredit(Cert c, long now) {
        long id = c.u64(0);
        credits.add(id);
        int fills = credit(id, c.u8(1), c.b32(2), c.units(3), c.u64(4), now);
        byte[] h = Cert.hashStruct(c);
        ends[CREDITS].add(Cert.key(c), h);
        keep(id, h);
        return fills;
    }

    /**
     * relayMany("ExchangeCredit", entries) (§5.4 "Several certificates in one call"): up to 16 certificates
     * (Cert.many), every one parsed first (a kind above 2 throws there), then taken in order, one line each: `later`
     * once 50 fills or more were made in this call (that entry and all after it), `done`, `limit` beyond the window
     * (both before any recovery; neither is recorded), `signature` below the majority, else `applied` as by relay.
     * Anything else refused throws and nothing of the call stays.
     */
    public String relayMany(String type, String entries) {
        long now = begin(Gate.M_RELAY);
        if (!linked() || !"ExchangeCredit".equals(type)) {
            throw Err.err("state", "type");
        }
        String[] sigs = new String[16];
        Cert[] c = Cert.many(type, entries, bridge(), sigs);
        for (Cert x : c) {
            if (x.u8(1) > 2) {
                throw Cert.bad();
            }
        }
        Members m = core.copy.members();
        String[] out = new String[c.length];
        int fills = 0;
        for (int i = 0; i < c.length; i++) {
            long id = c[i].u64(0);
            if (fills >= MAX_FILLS) {
                out[i] = "later";
            } else if (credits.has(id)) {
                out[i] = "done";
            } else if (id - credits.below >= Done.WINDOW) {
                out[i] = "limit";
            } else if (Long.bitCount(Cert.signers(Cert.digest(EVM_CHAIN_ID, c[i]), sigs[i], m, 0L))
                    < core.copy.majority()) {
                out[i] = "signature";
            } else {
                fills += exchangeCredit(c[i], now);
                out[i] = "applied";
            }
        }
        return String.join("\n", out);
    }

    /** Keeps the record hash of credit id, just applied: only a later id takes the slot (the window of 256). */
    void keep(long id, byte[] hash) {
        int o = (int) (id % Done.WINDOW) * 32;
        if (o >= hashes.length) {
            hashes = Arrays.copyOf(hashes, o + 32);
        }
        System.arraycopy(hash, 0, hashes, o, 32);
    }

    /** Room in the rolling 24 hours of applied kind-0 and kind-1 volume (H2) at now; rolls the window. */
    private long room(long now) {
        long h = now / HOUR_MS;
        long d = Math.min(24, h - winHour);
        if (d > 0) {
            System.arraycopy(win, 0, win, (int) d, 24 - (int) d);
            Arrays.fill(win, 0, (int) d, 0L);
            winHour = h;
        }
        return MAX_CREDIT - applied24h(h);
    }

    /** The applied volume of the hours h - 23 .. h (the buckets not yet rolled out at hour h). Changes nothing. */
    long applied24h(long h) {
        long s = 0;
        for (int i = 0; i < 24; i++) {
            s += i + h - winHour < 24 ? win[i] : 0;
        }
        return s;
    }

    /** getCreditWindow at hour h: applied24h|room. */
    String window(long h) {
        long s = applied24h(h);
        return Amt.dec(s) + "|" + Amt.dec(MAX_CREDIT - s);
    }

    /**
     * Applies credit id (§5.7.2): kind 0 buy, 1 conversion, 2 buyback slice. A credit above its per-credit cap,
     * or for a wallet with no claim room, buys nothing; kind 1 spends at most the window's room, kind 0 at most what
     * is left of it below BUY_WINDOW (self-trades cannot stop the conversions of new users, F1-3); a buy
     * that would open a claim below 1 CS is skipped. The asks are taken inside the band, at most price (kinds 0
     * and 1, 0 = none); the CS go to the wallet's claim, or to the epoch's pot for a slice (taker: the zero
     * wallet). One debit of kind 1 per maker; the rest one debit of kind 0 to the wallet, or of kind 2 for a slice
     * (Task 10 ruling: the fund's csUSDC goes back to the fund, never to a wallet). They sum to amount (L7). Returns the number of fills.
     */
    int credit(long id, int kind, byte[] wallet, long amount, long price, long now) {
        long cap = kind == 0 ? MAX_CREDIT : kind == 1 ? CONVERSION_MAX_HARD : SLICE_MAX;
        long budget = amount > cap || kind < 2 && !claims.room(wallet, now) ? 0 : amount;
        if (kind < 2) {
            budget = Math.min(budget, Math.max(0, room(now) - (kind == 0 ? MAX_CREDIT - BUY_WINDOW : 0)));
        }
        long[] fc = band.floorCeil();
        long hi = kind < 2 && price > 0 ? Math.min(fc[1], price) : fc[1];
        int max = kind == 2 ? SLICE_FILLS : MAX_FILLS;
        List<long[]> fills = new ArrayList<>();
        List<byte[]> makers = new ArrayList<>();
        if (kind == 0 && claims.of(wallet) == 0 && budget > 0) {
            book.take(budget, fc[0], hi, max, false, fills, makers);
            long cs = 0;
            for (long[] f : fills) {
                cs += f[2];
            }
            if (cs < CsClaims.ONE_CS) {
                budget = 0;
            }
            fills.clear();
            makers.clear();
        }
        long spent = book.take(budget, fc[0], hi, max, true, fills, makers);
        long day = now / Band.DAY_MS;
        byte[] taker = kind == 2 ? ZERO : wallet;
        long cs = 0;
        List<byte[]> payees = new ArrayList<>();
        List<long[]> sums = new ArrayList<>();
        for (int i = 0; i < fills.size(); i++) {
            long[] f = fills.get(i);
            band.addFill(day, taker, makers.get(i), f[2], f[3]);
            cs += f[2];
            int j = 0;
            while (j < payees.size() && !Arrays.equals(payees.get(j), makers.get(i))) {
                j++;
            }
            if (j == payees.size()) {
                payees.add(makers.get(i));
                sums.add(new long[1]);
            }
            sums.get(j)[0] += f[3];
        }
        if (kind == 2) {
            pots.add(epoch(now), cs);
        } else {
            if (!claims.credit(wallet, BigDecimal.valueOf(cs, 6), now, true)) {
                throw Err.err("state", "claim");          // never: room was checked before the matching
            }
            win[0] += spent;
        }
        long from = nextDebitId;
        for (int j = 0; j < payees.size(); j++) {
            debit(id, 1, payees.get(j), sums.get(j)[0], now);
        }
        if (amount > spent) {
            debit(id, kind == 2 ? 2 : 0, wallet, amount - spent, now);
        }
        applied.put(id, new long[] {amount, spent, from, nextDebitId - 1});
        while (applied.size() > Done.WINDOW) {
            applied.pollFirstEntry();
        }
        return fills.size();
    }

    /** Records debit nextDebitId (spec §5.7.2) and adds its leaf to the source end of `debits`. */
    void debit(long creditId, int kind, byte[] wallet, long units, long now) {
        long id = nextDebitId++;
        byte[] r = new byte[72];
        Recs.putLong(r, 0, id);
        Recs.putLong(r, 8, creditId);
        Recs.putLong(r, 16, kind);
        System.arraycopy(wallet, 0, r, 24, 32);
        Recs.putLong(r, 56, units);
        Recs.putLong(r, 64, now);
        debits.add(r);
        if (debits.size() > MAX_DEBITS) {
            debits.remove(0);
        }
        ends[DEBITS].add(Long.toString(id), leaf(r));
    }

    /** keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖ wallet32 ‖ pad32(units)) (R3). */
    static byte[] leaf(byte[] r) {
        return Enc.hash(Enc.u64(Recs.getLong(r, 0)), Enc.u64(Recs.getLong(r, 8)), Enc.u64(Recs.getLong(r, 16)),
                Recs.slice(r, 24, 32), Enc.u64(Recs.getLong(r, 56)));
    }

    // ---- asks and claims (§5.7.3) --------------------------------------------------------------

    /** The price of `ask|<price>`: printable ASCII ≤ 128 B, digits with at most 6 decimals, > 0, ≤ 10^6. */
    static long askPrice(byte[] data) {
        String t = data == null ? "" : new String(data, java.nio.charset.StandardCharsets.ISO_8859_1);
        if (t.length() > MAX_PAYABLE || !t.startsWith("ask|")) {
            throw Err.err("state", "payable");
        }
        String p = t.substring(4);
        if (!p.matches("[0-9]{1,7}(\\.[0-9]{1,6})?")) {
            throw Err.err("amount", "price");
        }
        long u = new BigDecimal(p).movePointRight(6).longValueExact();
        if (u <= 0 || u > Book.MAX_PRICE) {
            throw Err.err("amount", "price");
        }
        return u;
    }

    /**
     * payable: only `ask|<price>` (§5.7.3): at least 10 CS, the price inside the held band (`limit`
     * otherwise), open while Token is blocked. A full book evicts its worst ask for a strictly better one;
     * the evicted CS return to their owner (returnCs). Returns "ask <id>".
     */
    public String payable(BigDecimal amount, byte[] userData) {
        long pu = askPrice(userData);
        long units = Amt.cs(amount).unscaledValue().longValueExact();
        long now = begin(Gate.M_ASK);
        if (pu < band.floor || pu > band.ceil) {
            throw Err.err("limit", "price outside the band");
        }
        byte[] w = Enc.key(initiator);
        int ev = book.check(w, units, pu);
        if (ev >= 0) {
            byte[] r = book.remove(ev);
            returnCs(Recs.slice(r, Book.OWNER, 32), Recs.getLong(r, Book.REM), now);
        }
        return "ask " + book.add(w, units, pu, now);
    }

    /**
     * cancelAsk(id) by its owner, in every state of Normal: its CS are emitted to the caller at once (payOut), never
     * through a claim, so a full claim table cannot keep a maker from cancelling (final review I-2).
     */
    public void cancelAsk(long id) {
        begin(Gate.M_CANCEL);
        int i = book.indexOf(id);
        byte[] w = Enc.key(initiator);
        if (i < 0 || Recs.cmp(book.asks, i * Book.ASK + Book.OWNER, w, 32) != 0) {
            throw Err.err("state", "not your ask");
        }
        payOut(w, Recs.getLong(book.remove(i), Book.REM));
    }

    /** deliverCs(wallet), by anyone: the wallet's claim in one emitted transfer to the wallet itself. */
    public void deliverCs(String wallet) {
        long now = begin(Gate.M_DELIVER);
        byte[] w = Enc.key(wallet);
        emit(w, claims.take(w, now));
    }

    /**
     * register(), by anyone, in every state: the lazy work and nothing else (the hourly snapshot, the epoch roll), as
     * Token's. A relayer calls it when a replay of the debits waits for a snapshot of a later hour and nobody calls.
     */
    public void register() {
        begin(Gate.M_DELIVER);
    }

    /** claimCs(): deliverCs for the caller. */
    public void claimCs() {
        long now = begin(Gate.M_CLAIM);
        byte[] w = Enc.key(initiator);
        emit(w, claims.take(w, now));
    }

    // ---- getters -------------------------------------------------------------------------------

    private long today() {
        return Math.max(getBlockchainTimeMills(), core.lastTime) / Band.DAY_MS;
    }

    /** state|copyNonce|asks|claims|nextDebitId|bandDay. */
    @Getter
    public String getState() {
        return core.state + "|" + (linked() ? core.copy.nonce : -1) + "|" + book.count() + "|" + claims.count() + "|"
                + nextDebitId + "|" + band.day;
    }

    /** asks|claims|debits|credits (applied kept)|pots (open epochs)|pending payout entries, each n/bound. */
    @Getter
    public String getBounds() {
        return book.count() + "/" + Book.MAX_ASKS + "|" + claims.count() + "/" + CsClaims.MAX + "|" + debits.size() + "/"
                + MAX_DEBITS + "|" + applied.size() + "/" + Done.WINDOW + "|" + pots.ep.size() + "/" + Pots.OPEN + "|"
                + pots.pending() + "/" + Pots.MAX_PENDING;
    }

    /** Exchange's CS: asksEscrow|claims|dust|pots (§10 I4). */
    @Getter
    public String getAccounts() {
        return Amt.dec(book.escrow) + "|" + Amt.dec(claims.sum()) + "|" + Amt.dec(claims.dust) + "|" + Amt.dec(pots.held());
    }

    /** No parameters (no Decision): the hard caps MAX_CREDIT|SLICE_MAX|CONVERSION_MAX_HARD|BAND_DOWN_MAX|BAND_UP_MAX. */
    @Getter
    public String getParams() {
        return Amt.dec(MAX_CREDIT) + "|" + Amt.dec(SLICE_MAX) + "|" + Amt.dec(CONVERSION_MAX_HARD) + "|" + BAND_DOWN_MAX
                + "|" + BAND_UP_MAX;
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
     * By Decision 7 keys: none | applied; BandDay (day) also stale (a day at or below the held one never applied,
     * or older than yesterday); Payout (epoch:part) also pending (an entry waits for a claim slot) and stale (a
     * closed epoch).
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
            case "ExchangeCredit":
                done = n >= 0 && credits.has(n);
                break;
            case "BandDay":
                return n < 0 ? "none" : band.done(n, today());
            case "Payout":
                if (!key.matches("[0-9]{1,18}:[0-9]{1,2}")) {
                    return "none";
                }
                int c = key.indexOf(':');
                int part = Integer.parseInt(key.substring(c + 1));
                return part >= Pots.MAX_PARTS ? "none" : pots.done(Long.parseLong(key.substring(0, c)), part);
            default:
                throw Err.err("state", "type");
        }
        return done ? "applied" : "none";
    }

    /** The open asks, lowest price then oldest: id|owner|price|remaining|at lines, at most count (≤ 100). */
    @Getter
    public String getAsks(int count) {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < Math.min(book.count(), Math.min(count, 100)); i++) {
            b.append(i == 0 ? "" : "\n").append(Book.text(book.rec(i)));
        }
        return b.toString();
    }

    /**
     * The open asks from index `from` of the book's order (lowest price, then oldest), lines as getAsks, `count` at
     * most 100. "" beyond the end, and for a negative `from` or `count`. Offers below the band's floor are in the book.
     */
    @Getter
    public String getAsksFrom(int from, int count) {
        StringBuilder b = new StringBuilder();
        if (from >= 0) {
            for (int i = from, n = 0; i < book.count() && n < Math.min(count, 100); i++, n++) {
                b.append(n == 0 ? "" : "\n").append(Book.text(book.rec(i)));
            }
        }
        return b.toString();
    }

    @Getter
    public String getAsk(long id) {
        int i = book.indexOf(id);
        return i < 0 ? "" : Book.text(book.rec(i));
    }

    /**
     * ref|floor|ceil|day|lastPrice|vwap7, without the block time: a free getter on a real node (spec §5.7.3, revision
     * 9.30). vwap7 is that of the 7 days before the day of the contract's last recorded call.
     */
    @Getter
    public String getMarket() {
        return band.text(core.lastTime / Band.DAY_MS);
    }

    /**
     * day|ref|floor|ceil of the held band, in getMarket's units and formats, without the block time: a free getter
     * on a real node (spec §5.7.3, revision 9.25). day is the UTC day (ms / 86,400,000) of the last applied
     * BandDay, or of the genesis. Nothing in the contract rolls, widens or expires a band when a day passes (a
     * trade only moves the accumulators): floor and ceil are the range of a new ask and of the matching now, also
     * when day is before the caller's today, until a newer BandDay is applied. An earlier day therefore does not
     * say the range is out of force, nor whether a BandDay is about to change it. Before the genesis the values
     * held are -1 and zeros, and no ask is accepted.
     */
    @Getter
    public String getBand() {
        return band.held();
    }

    @Getter
    public String getBandDay(long day) {
        return band.dayText(day, today());
    }

    @Getter
    public BigDecimal getCsClaimable(String wallet) {
        byte[] k = Enc.keyOrNull(wallet);
        return BigDecimal.valueOf(k == null ? 0 : claims.of(k), 6);
    }

    @Getter
    public String getClaims(int from, int count) {
        return claims.text(from, count);
    }

    /** id|creditId|kind|wallet|units|time of a kept debit, or "". */
    @Getter
    public String getDebit(long id) {
        for (byte[] r : debits) {
            if (Recs.getLong(r, 0) == id) {
                return id + "|" + Recs.getLong(r, 8) + "|" + Recs.getLong(r, 16) + "|" + Enc.encode(Recs.slice(r, 24, 32))
                        + "|" + Amt.dec(Recs.getLong(r, 56)) + "|" + Recs.getLong(r, 64);
            }
        }
        return "";
    }

    /** The kept debits among the ids id to id + min(n, 100) - 1 (not the next n kept ones), one getDebit line each; getNextDebitId says where the ids end. */
    @Getter
    public String getDebitsFrom(long id, int n) {
        StringBuilder b = new StringBuilder();
        for (long k = Math.max(0, id); k < Math.max(0, id) + Math.min(n, 100) && k < nextDebitId; k++) {
            String t = getDebit(k);
            if (!t.isEmpty()) {
                b.append(b.length() == 0 ? "" : "\n").append(t);
            }
        }
        return b.toString();
    }

    @Getter
    public long getNextDebitId() {
        return nextDebitId;
    }

    /** amount|spent|fromDebit|toDebit of an applied credit still kept, or "". */
    @Getter
    public String getCreditApplied(long creditId) {
        long[] a = applied.get(creditId);
        return a == null ? "" : Amt.dec(a[0]) + "|" + Amt.dec(a[1]) + "|" + a[2] + "|" + a[3];
    }

    /**
     * For each of the ids id to id + min(n, 256) - 1, joined by \n: the record hash (0x hex) of the applied credit, the
     * one its `credits` target end took, or "-" when its slot does not hold that id (never applied, or taken by
     * id + 256: the last 256 are kept).
     */
    @Getter
    public String getApplied(long id, int n) {
        StringBuilder b = new StringBuilder();
        for (long k = id; k < id + Math.min(n, 256); k++) {
            b.append(k == id ? "" : "\n").append(k >= 0 && credits.has(k) && !credits.has(k + 256)
                    ? Enc.of(Recs.slice(hashes, (int) (k % 256) * 32, 32)) : "-");
        }
        return b.toString();
    }

    /**
     * applied24h|room of the kind-0 and kind-1 window (H2) at the hour of this contract's last recorded call. A free
     * getter (it reads no block time): hours that passed since then are not rolled out, so the volume answered is the
     * real one or more and the room the real one or less. A call, any one, brings it up to date.
     */
    @Getter
    public String getCreditWindow() {
        return window(core.lastTime / HOUR_MS);
    }

    /** epoch|pot|paid|parts|closed. */
    @Getter
    public String getPot(long epoch) {
        return pots.text(epoch);
    }

    @Getter
    public long getEpoch() {
        return epoch(getTime());
    }

    /** getCertDone for each of 1 to 100 keys joined by `,` (`limit`), in their order, joined by \n (§5.2). */
    @Getter
    public String getCertsDone(String type, String keys) {
        if ("BandDay".equals(type)) {          // getCertDone reads the block time for it: not in a plain getter
            throw Err.err("state", "type");
        }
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
