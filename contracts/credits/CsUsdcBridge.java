import com.credits.scapi.annotations.Getter;
import com.credits.scapi.v1.ExtensionTokenStandard;
import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.TreeSet;

/**
 * CsUsdcBridge: csUSDC on Credits, issued against the USDC held by the UsdcVault on Polygon PoS.
 * Specification: docs/spec.md §5 (revision 8). Plan: docs/superpowers/plans/2026-12-08-credits-contract.md.
 *
 * Layout (plan Decision 1): constants, helpers, ledgers, bridge, registry, attestations, voting,
 * proofs, book, band, rewards, governance, pause, lifecycle, gate, outer methods. Every nested
 * class is static and never touches the SmartContract API: it takes the time, the caller and
 * every input as parameters, so the unit tests in tests/unit drive it without an executor.
 *
 * Determinism (byte-identical results on executor 1518 and the community executor): only
 * TreeMap/TreeSet/ArrayList/arrays in state, int constants instead of enums, no lambdas or streams
 * in state paths, no floating point except the one double given to sendTransaction.
 */
public class CsUsdcBridge extends SmartContract implements ExtensionTokenStandard {

    private static final long serialVersionUID = 1L;

    // =============================================================================================
    // Constants
    // =============================================================================================

    // Tunable compile-time constants: one line each, rewritten by tests/variants.py (Decision 5).
    static final long EVM_CHAIN_ID = 137L;
    static final long BOND_INITIAL = 100000L;
    static final long MIN_BOND = 50000L;
    static final long BOND_MIN_PAYMENT = 10000L;
    static final long MAX_BOND_DEPOSITS = 64L;     // wallets with a bond paid before applyRelayer (Decision 7)
    static final long WITHDRAWAL_BUCKET = 256L;
    static final int ROOT_FOLD = 1024;             // bucket roots folded into one fold root (D24)
    static final int MAX_ROOT_FOLDS = 256;         // fold roots kept: 256 x 1,024 x 256 ≈ 67 M withdrawals
    static final String USDC_TOKEN = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359";

    static final String NAME = "Credits Bridged USDC";
    static final String SYMBOL = "csUSDC";
    static final int DECIMALS = 6;

    // lifecycle states (§5.14)
    static final int ST_BOOTSTRAP = 0, ST_AWAITING = 1, ST_NORMAL = 2;

    // relayer statuses (§5.3)
    static final int RS_APPLIED = 0, RS_ACTIVE = 1, RS_INACTIVE = 2, RS_EXITING = 3, RS_EXITED = 4,
            RS_SLASHED = 5, RS_REJECTED = 6, RS_CANCELLED = 7;

    // one id per public state-changing method, for the state matrix (Gate)
    static final int M_TRANSFER = 0, M_TRANSFER_FROM = 1, M_APPROVE = 2,
            M_PAYABLE_BOND = 3, M_PAYABLE_ORDER = 4, M_DELIVER_CS = 5, M_CLAIM_CS = 6,
            M_SET_RETURN = 7, M_WITHDRAW_BOND_DEPOSIT = 8, M_APPROVE_MINT = 9, M_BURN_FOR_EVM = 10,
            M_APPLY_RELAYER = 11, M_CANCEL_APPLICATION = 12, M_SET_SIGNATURE_URL = 13, M_SET_RELAYER_RETURN = 14,
            M_ROTATE_SIGNER = 15, M_ATTEST = 16, M_ACTIVATE_BOOTSTRAP = 17, M_LEAVE = 18, M_WITHDRAW_BOND = 19,
            M_PROVE_FALSE = 20, M_SUBMIT_DIGEST = 21, M_UPDATE_STATUS = 22, M_REGISTER_VOTER = 23,
            M_VOTE_APPLICATION = 24, M_ACTIVATE = 25, M_APPEAL = 26, M_PLACE_BID = 27, M_BUY = 28,
            M_CANCEL_ORDER = 29, M_CLAIM_ORDER = 30, M_PAUSE = 31, M_APPROVE_UNPAUSE = 32,
            M_BUYBACK_TICK = 33, M_CLOSE_EPOCH = 34, M_PROPOSE = 35, M_VOTE = 36, M_EXECUTE = 37,
            M_RELEASE_EXCESS = 38, M_MIGRATE = 39;

    // attestation kinds (§5.8): the kind argument of attest, as given
    static final String K_CONDITIONS = "conditions", K_PARTICIPATION = "participation", K_VAULT = "vault",
            K_LINK = "link", K_VOTERS = "voters", K_PAYEES = "payees", K_RESERVE_PAYEES = "reservePayees";

    // why a relayer is Inactive (Relayer.inactiveReasons, §8.6)
    static final int IR_PARTICIPATION = 1, IR_CONDITIONS = 2, IR_DIVERGENCE = 4, IR_ORPHANS = 8, IR_UNFOUNDED = 16;

    // bounds
    static final int MAX_ALLOWANCES = 20;          // non-zero spenders per owner (Decision 20)
    static final int MAX_ALLOWANCE_ENTRIES = 512;  // non-zero (owner, spender) allowances in all (D24)
    static final long MAX_CLAIMABLE = 1024L;       // wallets with CS claimable (D24; full: limit before any change)
    static final int MAX_RETURN_ADDRESSES = 512;   // wallets with a return address other than themselves (D24)
    // the next three are longs so tests/variants.py can lower them (harness tests at the bounds); used as ints
    static final long HOLDER_CAP = 14000L;         // csUSDC balance entries (D24: fits 1,600 KB with the book and 16 payees; mints exempt, see Ledger)
    static final long ORDER_CAP = 2000L;           // open orders: asks + bids with csUSDC left (§5.1, §11); closed bids not counted
    static final long BOOK_RECORD_CAP = 2100L;     // all book records: open orders + closed bids awaiting collection
    static final int MAX_HOLDERS = (int) HOLDER_CAP;
    static final int MAX_ORDERS = (int) ORDER_CAP;
    static final int MAX_BOOK_RECORDS = (int) BOOK_RECORD_CAP;
    static final int MAX_SIDE_ORDERS = MAX_ORDERS / 2;     // open asks ≤ 1,000 and open bids ≤ 1,000: a full side never blocks the other
    static final int MAX_ORDERS_PER_WALLET = 20;   // orders per wallet (§5.1, §11)
    static final int MAX_FILLS = 50;               // fills per call (§5.9, §5.11)
    static final int MAX_RECOVER_MANY = 16;        // signatures per recoverMany call (above T = 7)
    static final int MAX_PAYABLE_DATA = 128;       // bytes of the payable text (§5.5)
    static final long BOND_DEPOSIT_LOCK_MS = 7L * 24 * 3600 * 1000;
    static final BigDecimal MIN_DELIVERY = new BigDecimal("0.001");
    static final int MAX_LAZY = 50;                // lazy updates per call (§5.11; Lazy.run, Decision 30)
    static final int MAX_STATUS_UPDATES = 16;      // relayer status refreshes per call: the roll's (≤ 15, lazy) and the method's
    static final long MINT_AHEAD = 256L;           // approvals for ids < attested nextDepositId + 256 (§5.4)
    static final long MINT_WINDOW = 256L;          // ids < mintedBelow + 256: mintedAbove and pending bounded (C3, D24)
    static final int MAX_MINT_HASHES = 3;          // distinct data hashes kept per id (Mints: eviction rule)
    static final int MAX_MINT_RECORDS = 256;       // mint records kept for mint-mismatch (Decision 12, D24)
    static final int MAX_CONFLICTS = 16;           // mint-mismatch conflict records
    static final long MINT_EXPIRY_MS = 30L * 24 * 3600 * 1000;      // pending entries dropped after (§5.7 step 6)
    static final long MINT_PARTICIPATION_MS = 10L * 60 * 1000;      // a late approval still counts (§5.7 step 1)
    static final BigDecimal DELAY_THRESHOLD = new BigDecimal("1000.000000");  // §11: paused burns only below (D2)
    static final int MAX_LIST = 100;               // list getters cap their count (Decision 21)
    static final int MAX_RELAYERS = 64;            // records not Exited, Cancelled or Rejected (§5.1); one slot each
    static final int MAX_APPLIED = 8;              // Applied at a time (§5.1)
    static final int MAX_SIGNER_SETS = 64;         // signer sets kept in full (§5.1); older ones as hashes
    static final int MAX_OLD_SET_HASHES = 256;     // hashes of older sets kept (the oldest dropped; D24)
    static final int MAX_KEYS_PER_RELAYER = 16;    // signer keys one relayer record may register (rotations bounded)
    static final int MAX_SIGNER_HISTORY = 2048;    // signer keys ever registered (M1: never reused; D24)
    static final int MAX_URL = 200;                // signatureUrl length
    static final int MAX_NODE_API = 128;           // nodeApi length
    static final long APPLICATION_LOCK_MS = 7L * 24 * 3600 * 1000;   // cancelApplication 7 days after applying
    static final long VOTE_MS = 14L * 24 * 3600 * 1000;              // community vote window (D18)
    static final long PASSED_RETRY_MS = 90L * 24 * 3600 * 1000;      // activate retries after a passed vote (§5.4)
    static final long DIVERGENT_MEMBER_MS = 7L * 24 * 3600 * 1000;   // Inactive for divergence: a member 7 days (§7.7)
    static final long DAY_MS = 24L * 3600 * 1000;  // attestation periods of conditions and reports: UTC days
    static final int MAX_PAYLOAD = 4096;           // characters (printable ASCII) of an attestation payload (§5.8)
    static final int MAX_ATTEST_HASHES = 4;        // distinct payload hashes per (kind, period, chunk) (Decision 9)
    static final int MAX_ATTEST_PERIODS = 2;       // periods pending per kind (§5.1 pendingAttestations)
    static final int MAX_REPORT_WALLETS = 128;     // wallets of one participation report (§5.8)
    static final int REPORT_CHUNK = 64;            // wallets per chunk (Decision 10)
    static final int MAX_VOTERS = 1024;            // voter slots (§5.1), subjects of the voters attestation
    static final int TRUST_WINDOW = 30;            // days of recentTrusted and reportDays (§5.1)
    static final int TRUST_MIN_DAYS = 20;          // report days for "not trusted" (§5.8)
    static final int MAX_RECENT_TRUSTED = 1024;    // recentTrusted entries (§5.11)
    static final int MAX_REPORT_BODIES = 8;        // participation chunks accepted and waiting for their other chunk
    static final int BOOTSTRAP_QUORUM = 3;         // applicants needed before anything is accepted in Bootstrap
    static final int MIN_FOUNDERS = 3;             // activateBootstrap needs 3; below 3 AwaitingVault returns to Bootstrap
    static final long HOUR_MS = 3600L * 1000;      // vault attestation periods: hour index (§5.8)
    static final long AWAITING_EXIT_MS = 7L * 24 * 3600 * 1000;      // bond of a founder that left in AwaitingVault (N7)
    static final long REJECTED_EXIT_MS = 7L * 24 * 3600 * 1000;      // bond of a Rejected applicant (§5.4 withdrawBond)
    static final int MAX_VERSIONS = 16;            // admitted versions (§5.1 admittedVersions)
    static final int MAX_VERSION_LENGTH = 80;      // any version of 1-80 characters before activation (Decision 15)
    static final BigDecimal MAX_CAP = new BigDecimal("1000000.000000");     // §11 MAX_CAP, the vault's too
    static final BigDecimal FOUNDER_CAP = new BigDecimal("20000.000000");   // cap while founders reach T (H4)
    static final long CREDITS_CONFIRMATIONS = 10L; // §11 initial creditsConfirmations (Task 16 makes it governable)
    static final long PROOF_MARGIN = 64L;          // ids ≥ nextWithdrawalId + 64 are false at once (§8.8, M2)
    static final long PROOF_BLOCK_MS = 2000L;      // proofDepth blocks counted as 2,000 ms each (Decision 11)
    static final long APPEAL_MS = 30L * 24 * 3600 * 1000;           // appeal window after a slash (D4)
    static final long MIGRATE_DELAY_MS = 7L * DAY_MS;              // migrate opens 7 days after the proposal executed (Decision 27)
    static final long END_OF_LIFE_MIN_MS = 365L * DAY_MS;          // bonds after a block: 12 months (§8.10 step 5, Decision 19)
    static final long END_OF_LIFE_MAX_MS = 730L * DAY_MS;          // ... at most 24 months
    static final BigDecimal PROVER_SHARE = new BigDecimal("0.10");  // of the slashed bond, earmarked (§8.8)
    static final String BAND_DOWN = "0.05";        // initial bandDown (D11, §11); a String for tests/variants.py
    static final String BAND_UP = "0.20";          // initial bandUp (D11, §11); a String for tests/variants.py

    static IllegalStateException err(String prefix, String detail) {
        return new IllegalStateException(prefix + ": " + detail);
    }

    // =============================================================================================
    // Helpers
    // =============================================================================================

    /** Amounts and prices (§4.2): csUSDC, CS and prices at scale 6; units of 10^-6. */
    static final class Amt {
        static final BigDecimal ZERO = BigDecimal.ZERO.setScale(6);
        static final BigDecimal UNIT = new BigDecimal("0.000001");
        /** Largest csUSDC amount accepted anywhere: far above any USDC supply, below absurd values. */
        static final BigDecimal MAX_USDC = new BigDecimal("1000000000000000");
        /** Largest CS amount in one payment or one emitted transfer (L1: a double holds 15 digits). */
        static final BigDecimal MAX_CS = new BigDecimal("100000000");
        /** Largest price (csUSDC per CS): a price times MAX_CS stays below MAX_USDC. */
        static final BigDecimal MAX_PRICE = new BigDecimal("1000000");

        private Amt() {
        }

        /**
         * The magnitude rules every argument passes before any rescaling (fix round 1: a setScale or
         * a stripTrailingZeros of a value like 1E+5000000 or 1E-5000000 costs seconds and memory on
         * the executor shared by every contract): a non-zero v with more than maxDigits integer
         * digits, or with more than 6 decimals, is refused (`amount`) from its precision and scale
         * alone (long arithmetic: the scale may be ±2^31). stripTrailingZeros runs only when the
         * scale exceeds 6 by less than the precision, so its work is bounded by the digits given.
         * Zero passes (its rescaling costs nothing; callers normalise it to ZERO).
         */
        static void sane(BigDecimal v, int maxDigits, String what) {
            if (v.signum() == 0) {
                return;
            }
            long precision = v.precision();
            if (precision - v.scale() > maxDigits) {
                throw err("amount", what + " too large");
            }
            if (v.scale() > 6 && ((long) v.scale() - precision >= 6 || v.stripTrailingZeros().scale() > 6)) {
                throw err("amount", what + " has more than 6 decimals");
            }
        }

        /** v at scale 6 if 0 ≤ v ≤ max with at most 6 decimals (positive when positive is set). */
        private static BigDecimal checked(BigDecimal v, BigDecimal max, boolean positive, String what) {
            if (v == null) {
                throw err("amount", what + " missing");
            }
            if (positive ? v.signum() <= 0 : v.signum() < 0) {
                throw err("amount", what + (positive ? " must be positive" : " must not be negative"));
            }
            if (v.signum() == 0) {
                return ZERO;
            }
            sane(v, 20, what);              // every max here is below 10^20
            if (v.compareTo(max) > 0) {
                throw err("amount", what + " above " + max.toPlainString());
            }
            return v.setScale(6, RoundingMode.UNNECESSARY);
        }

        /** A csUSDC amount: positive, at most 6 decimals, at most 10^15. */
        static BigDecimal usdc(BigDecimal v) {
            return checked(v, MAX_USDC, true, "csUSDC amount");
        }

        /** A csUSDC amount that may be zero (allowances). */
        static BigDecimal usdcOrZero(BigDecimal v) {
            return checked(v, MAX_USDC, false, "csUSDC amount");
        }

        /** A CS amount: positive, at most 6 decimals, at most 10^8. */
        static BigDecimal cs(BigDecimal v) {
            return checked(v, MAX_CS, true, "CS amount");
        }

        /** A price in csUSDC per CS: at least 0 (0 = no limit where allowed), at most 6 decimals. */
        static BigDecimal price(BigDecimal v) {
            return checked(v, MAX_PRICE, false, "price");
        }

        /** csUSDC (or a price) in 10^-6 units: the EVM amount, no rescaling (D23). */
        static BigInteger units(BigDecimal v) {
            return checked(v, MAX_USDC, false, "amount").unscaledValue();
        }

        /**
         * What one emitted transfer may carry of owed CS (L1): at most 10^8, rounded down to 6
         * decimals, lowered by 10^-6 while the double would carry more than intended.
         */
        static BigDecimal emittable(BigDecimal owed) {
            if (owed == null || owed.signum() <= 0) {
                return ZERO;
            }
            BigDecimal e = owed.min(MAX_CS).setScale(6, RoundingMode.DOWN);
            for (int i = 0; i < 3 && e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0; i++) {
                e = e.subtract(UNIT);
            }
            if (e.signum() > 0 && BigDecimal.valueOf(e.doubleValue()).compareTo(e) > 0) {
                throw err("amount", "not representable as a double: " + e.toPlainString());
            }
            return e.signum() > 0 ? e : ZERO;
        }
    }

    /** Lowercase hex with 0x (§4.2, Decision 10). */
    static final class Hex {
        private static final String DIGITS = "0123456789abcdef";

        private Hex() {
        }

        /** "0x" + lowercase hex of b. */
        static String of(byte[] b) {
            char[] c = new char[2 + 2 * b.length];
            c[0] = '0';
            c[1] = 'x';
            for (int i = 0; i < b.length; i++) {
                c[2 + 2 * i] = DIGITS.charAt((b[i] >> 4) & 0xf);
                c[3 + 2 * i] = DIGITS.charAt(b[i] & 0xf);
            }
            return new String(c);
        }

        /** The n bytes of "0x" + 2n lowercase hex digits; anything else throws "prefix: ...". */
        static byte[] bytes(String s, int n, String prefix) {
            if (s == null || s.length() != 2 + 2 * n || s.charAt(0) != '0' || s.charAt(1) != 'x') {
                throw err(prefix, "expected 0x and " + (2 * n) + " lowercase hex digits");
            }
            byte[] out = new byte[n];
            for (int i = 0; i < n; i++) {
                int hi = DIGITS.indexOf(s.charAt(2 + 2 * i));
                int lo = DIGITS.indexOf(s.charAt(3 + 2 * i));
                if (hi < 0 || lo < 0) {
                    throw err(prefix, "expected 0x and " + (2 * n) + " lowercase hex digits");
                }
                out[i] = (byte) ((hi << 4) | lo);
            }
            return out;
        }
    }

    /** Base58 (Bitcoin alphabet) of Credits addresses. */
    static final class Base58 {
        static final String ALPHABET = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz";
        private static final BigInteger RADIX = BigInteger.valueOf(58);

        private Base58() {
        }

        /** The bytes of s, or null when s is not base58. */
        static byte[] decode(String s) {
            if (s == null || s.isEmpty() || s.length() > 64) {
                return null;
            }
            BigInteger n = BigInteger.ZERO;
            int zeros = 0;
            boolean leading = true;
            for (int i = 0; i < s.length(); i++) {
                int d = ALPHABET.indexOf(s.charAt(i));
                if (d < 0) {
                    return null;
                }
                if (leading && d == 0) {
                    zeros++;
                } else {
                    leading = false;
                }
                n = n.multiply(RADIX).add(BigInteger.valueOf(d));
            }
            byte[] body = n.signum() == 0 ? new byte[0] : n.toByteArray();
            int skip = body.length > 1 && body[0] == 0 ? 1 : 0;     // BigInteger sign byte
            byte[] out = new byte[zeros + body.length - skip];
            System.arraycopy(body, skip, out, zeros, body.length - skip);
            return out;
        }

        /** base58 of b: one '1' per leading zero byte, then the digits of the unsigned rest. */
        static String encode(byte[] b) {
            int zeros = 0;
            while (zeros < b.length && b[zeros] == 0) {
                zeros++;
            }
            StringBuilder sb = new StringBuilder();
            BigInteger n = new BigInteger(1, b);
            while (n.signum() > 0) {
                BigInteger[] qr = n.divideAndRemainder(RADIX);
                sb.append(ALPHABET.charAt(qr[1].intValue()));
                n = qr[0];
            }
            for (int i = 0; i < zeros; i++) {
                sb.append('1');
            }
            return sb.reverse().toString();
        }
    }

    /** Address checks (§4.2): Credits base58 of 32 bytes, Polygon lowercase 0x + 40 hex, non-zero. */
    static final class Addr {
        private Addr() {
        }

        /** The 32-byte key of a Credits address (base58 of exactly 32 bytes). */
        static byte[] credits(String s) {
            byte[] b = Base58.decode(s);
            if (b == null || b.length != 32) {
                throw err("address", "not a Credits address");
            }
            return b;
        }

        /** A Polygon address: lowercase 0x + 40 hex, not zero; returned unchanged. */
        static String evm(String s) {
            evm20(s);
            return s;
        }

        /** The 20 bytes of a Polygon address checked by evm. */
        static byte[] evm20(String s) {
            byte[] b = Hex.bytes(s, 20, "address");
            if (isZero(b)) {
                throw err("address", "zero Polygon address");
            }
            return b;
        }

        static boolean isZero(byte[] b) {
            for (byte x : b) {
                if (x != 0) {
                    return false;
                }
            }
            return true;
        }

        /** The 32-byte key of a canonical Credits address (the base58 of the key is s): the storage key (D24). */
        static byte[] key(String s) {
            byte[] k = keyOrNull(s);
            if (k == null) {
                throw err("address", "not a canonical Credits address");
            }
            return k;
        }

        /** key(s), or null when s is not a canonical Credits address (getters answer zero). */
        static byte[] keyOrNull(String s) {
            byte[] k = Base58.decode(s);
            return k != null && k.length == 32 && Base58.encode(k).equals(s) ? k : null;
        }
    }

    /**
     * Sorted fixed-length records in one byte[] (D24 compact state). Record i is the bytes
     * [i * len, (i + 1) * len); records are ordered by their first klen bytes compared unsigned, keys
     * unique, and the array holds exactly the records (length = n * len), so the serialized size is
     * n * len plus one array header. An insert or a removal copies the array once: 40 bytes per
     * balance, well below a millisecond at MAX_HOLDERS (LedgerTest measures it).
     */
    static final class Recs {
        static final byte[] EMPTY = new byte[0];

        private Recs() {
        }

        static int count(byte[] a, int len) {
            return a.length / len;
        }

        /** Unsigned comparison of record bytes a[off..off+klen) with key[0..klen). */
        static int cmp(byte[] a, int off, byte[] key, int klen) {
            for (int i = 0; i < klen; i++) {
                int x = a[off + i] & 0xff;
                int y = key[i] & 0xff;
                if (x != y) {
                    return x < y ? -1 : 1;
                }
            }
            return 0;
        }

        /** The first record whose key (first klen bytes) is ≥ key; count when none. */
        static int lower(byte[] a, int len, byte[] key, int klen) {
            int lo = 0;
            int hi = a.length / len;
            while (lo < hi) {
                int mid = (lo + hi) >>> 1;
                if (cmp(a, mid * len, key, klen) < 0) {
                    lo = mid + 1;
                } else {
                    hi = mid;
                }
            }
            return lo;
        }

        /** The index of the record with this key, or -(insertion point) - 1. */
        static int find(byte[] a, int len, byte[] key, int klen) {
            int i = lower(a, len, key, klen);
            return i < a.length / len && cmp(a, i * len, key, klen) == 0 ? i : -i - 1;
        }

        /** a with rec (len bytes) inserted as record at. */
        static byte[] insert(byte[] a, int len, int at, byte[] rec) {
            byte[] x = new byte[a.length + len];
            System.arraycopy(a, 0, x, 0, at * len);
            System.arraycopy(rec, 0, x, at * len, len);
            System.arraycopy(a, at * len, x, at * len + len, a.length - at * len);
            return x;
        }

        /** a without record at. */
        static byte[] remove(byte[] a, int len, int at) {
            byte[] x = new byte[a.length - len];
            System.arraycopy(a, 0, x, 0, at * len);
            System.arraycopy(a, at * len + len, x, at * len, a.length - at * len - len);
            return x;
        }

        static byte[] slice(byte[] a, int off, int n) {
            return Arrays.copyOfRange(a, off, off + n);
        }

        static long getLong(byte[] a, int off) {
            long v = 0L;
            for (int i = 0; i < 8; i++) {
                v = (v << 8) | (a[off + i] & 0xffL);
            }
            return v;
        }

        static void putLong(byte[] a, int off, long v) {
            for (int i = 0; i < 8; i++) {
                a[off + i] = (byte) (v >>> (56 - 8 * i));
            }
        }

        static int getInt(byte[] a, int off) {
            int v = 0;
            for (int i = 0; i < 4; i++) {
                v = (v << 8) | (a[off + i] & 0xff);
            }
            return v;
        }

        static void putInt(byte[] a, int off, int v) {
            for (int i = 0; i < 4; i++) {
                a[off + i] = (byte) (v >>> (24 - 8 * i));
            }
        }

        /** Unsigned big-endian n bytes at off. */
        static BigInteger getUnsigned(byte[] a, int off, int n) {
            return new BigInteger(1, slice(a, off, n));
        }

        /** v (0 ≤ v < 2^(8n)) as n unsigned big-endian bytes at off. */
        static void putUnsigned(byte[] a, int off, int n, BigInteger v) {
            if (v.signum() < 0 || v.bitLength() > 8 * n) {
                throw err("amount", "not representable in " + n + " bytes");
            }
            byte[] b = v.toByteArray();
            int skip = b.length > n ? b.length - n : 0;     // the sign byte
            Arrays.fill(a, off, off + n, (byte) 0);
            System.arraycopy(b, skip, a, off + n - (b.length - skip), b.length - skip);
        }

        /** A new record of len bytes starting with key. */
        static byte[] rec(int len, byte[] key) {
            byte[] r = new byte[len];
            System.arraycopy(key, 0, r, 0, key.length);
            return r;
        }
    }

    /** Keccak-256 (Ethereum's, padding 0x01), pure Java; copied from probes/executor/SigProbe.java. */
    static final class Keccak {
        private static final long[] RC = {
            0x0000000000000001L, 0x0000000000008082L, 0x800000000000808aL, 0x8000000080008000L,
            0x000000000000808bL, 0x0000000080000001L, 0x8000000080008081L, 0x8000000000008009L,
            0x000000000000008aL, 0x0000000000000088L, 0x0000000080008009L, 0x000000008000000aL,
            0x000000008000808bL, 0x800000000000008bL, 0x8000000000008089L, 0x8000000000008003L,
            0x8000000000008002L, 0x8000000000000080L, 0x000000000000800aL, 0x800000008000000aL,
            0x8000000080008081L, 0x8000000000008080L, 0x0000000080000001L, 0x8000000080008008L};
        private static final int[] ROT = {0, 1, 62, 28, 27, 36, 44, 6, 55, 20, 3, 10, 43, 25, 39, 41, 45, 15, 21, 8,
            18, 2, 61, 56, 14};

        private Keccak() {
        }

        static byte[] hash(byte[] in) {
            int rate = 136;
            int padded = (in.length / rate + 1) * rate;
            byte[] m = new byte[padded];
            System.arraycopy(in, 0, m, 0, in.length);
            m[in.length] ^= 0x01;
            m[padded - 1] ^= (byte) 0x80;
            long[] a = new long[25];
            for (int off = 0; off < padded; off += rate) {
                for (int i = 0; i < rate / 8; i++) {
                    long v = 0;
                    for (int j = 0; j < 8; j++) {
                        v |= (m[off + 8 * i + j] & 0xffL) << (8 * j);
                    }
                    a[i] ^= v;
                }
                f(a);
            }
            byte[] out = new byte[32];
            for (int i = 0; i < 32; i++) {
                out[i] = (byte) (a[i / 8] >>> (8 * (i % 8)));
            }
            return out;
        }

        /** a ‖ b. */
        static byte[] concat(byte[] a, byte[] b) {
            byte[] out = Arrays.copyOf(a, a.length + b.length);
            System.arraycopy(b, 0, out, a.length, b.length);
            return out;
        }

        /** keccak of the concatenation of the parts. */
        static byte[] hash(byte[]... parts) {
            int n = 0;
            for (byte[] p : parts) {
                n += p.length;
            }
            byte[] all = new byte[n];
            int off = 0;
            for (byte[] p : parts) {
                System.arraycopy(p, 0, all, off, p.length);
                off += p.length;
            }
            return hash(all);
        }

        private static void f(long[] a) {
            long[] c = new long[5];
            long[] b = new long[25];
            for (int round = 0; round < 24; round++) {
                for (int x = 0; x < 5; x++) {
                    c[x] = a[x] ^ a[x + 5] ^ a[x + 10] ^ a[x + 15] ^ a[x + 20];
                }
                for (int x = 0; x < 5; x++) {
                    long d = c[(x + 4) % 5] ^ Long.rotateLeft(c[(x + 1) % 5], 1);
                    for (int y = 0; y < 25; y += 5) {
                        a[y + x] ^= d;
                    }
                }
                for (int x = 0; x < 5; x++) {
                    for (int y = 0; y < 5; y++) {
                        b[y + 5 * ((2 * x + 3 * y) % 5)] = Long.rotateLeft(a[x + 5 * y], ROT[x + 5 * y]);
                    }
                }
                for (int x = 0; x < 5; x++) {
                    for (int y = 0; y < 25; y += 5) {
                        a[y + x] = b[y + x] ^ (~b[y + (x + 1) % 5] & b[y + (x + 2) % 5]);
                    }
                }
                a[0] ^= RC[round];
            }
        }
    }

    /**
     * secp256k1 public key recovery (Ethereum ecrecover), pure Java; copied from
     * probes/executor/SigProbe.java. Low-s only: a high-s signature recovers nothing.
     */
    static final class Secp {
        static final BigInteger P = new BigInteger("fffffffffffffffffffffffffffffffffffffffffffffffffffffffefffffc2f", 16);
        static final BigInteger N = new BigInteger("fffffffffffffffffffffffffffffffebaaedce6af48a03bbfd25e8cd0364141", 16);
        static final BigInteger GX = new BigInteger("79be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798", 16);
        static final BigInteger GY = new BigInteger("483ada7726a3c4655da4fbfc0e1108a8fd17b448a68554199c47d08ffb10d4b8", 16);
        static final BigInteger HALF_N = N.shiftRight(1);

        private Secp() {
        }

        /** The signer's address (0x + 40 lowercase hex) of r(32) s(32) v(1: 27 or 28), or "". */
        static String recoverAddress(byte[] digest, byte[] sig) {
            if (digest == null || sig == null || digest.length != 32 || sig.length != 65) {
                return "";
            }
            BigInteger r = new BigInteger(1, Arrays.copyOfRange(sig, 0, 32));
            BigInteger s = new BigInteger(1, Arrays.copyOfRange(sig, 32, 64));
            int v = (sig[64] & 0xff) - 27;            // only 27 or 28, like the vault's ecrecover
            if (v < 0 || v > 1 || r.signum() == 0 || s.signum() == 0 || r.compareTo(N) >= 0 || s.compareTo(HALF_N) > 0) {
                return "";
            }
            BigInteger x = r;
            BigInteger alpha = x.pow(3).add(BigInteger.valueOf(7)).mod(P);
            BigInteger y = alpha.modPow(P.add(BigInteger.ONE).shiftRight(2), P);
            if (!y.multiply(y).mod(P).equals(alpha)) {
                return "";
            }
            if (y.testBit(0) != (v == 1)) {
                y = P.subtract(y);
            }
            BigInteger e = new BigInteger(1, digest);
            BigInteger rInv = r.modInverse(N);
            BigInteger u1 = e.negate().mod(N).multiply(rInv).mod(N);
            BigInteger u2 = s.multiply(rInv).mod(N);
            BigInteger[] q = mul2(new BigInteger[]{GX, GY, BigInteger.ONE}, u1, new BigInteger[]{x, y, BigInteger.ONE}, u2);
            if (q[2].signum() == 0) {
                return "";
            }
            BigInteger zInv = q[2].modInverse(P);
            BigInteger z2 = zInv.multiply(zInv).mod(P);
            BigInteger ax = q[0].multiply(z2).mod(P);
            BigInteger ay = q[1].multiply(z2).multiply(zInv).mod(P);
            byte[] pub = new byte[64];
            Eip712.put32(pub, 0, ax);
            Eip712.put32(pub, 32, ay);
            byte[] h = Keccak.hash(pub);
            return Hex.of(Arrays.copyOfRange(h, 12, 32));
        }

        // Jacobian coordinates (X, Y, Z); Z = 0 is the point at infinity
        private static BigInteger[] dbl(BigInteger[] p) {
            if (p[2].signum() == 0 || p[1].signum() == 0) {
                return new BigInteger[]{BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
            }
            BigInteger ysq = p[1].multiply(p[1]).mod(P);
            BigInteger s = p[0].multiply(ysq).shiftLeft(2).mod(P);
            BigInteger m = p[0].multiply(p[0]).multiply(BigInteger.valueOf(3)).mod(P);
            BigInteger nx = m.multiply(m).subtract(s.shiftLeft(1)).mod(P);
            BigInteger ny = m.multiply(s.subtract(nx)).subtract(ysq.multiply(ysq).shiftLeft(3)).mod(P);
            BigInteger nz = p[1].multiply(p[2]).shiftLeft(1).mod(P);
            return new BigInteger[]{nx, ny, nz};
        }

        private static BigInteger[] add(BigInteger[] p, BigInteger[] q) {
            if (p[2].signum() == 0) {
                return q;
            }
            if (q[2].signum() == 0) {
                return p;
            }
            BigInteger pz2 = p[2].multiply(p[2]).mod(P);
            BigInteger qz2 = q[2].multiply(q[2]).mod(P);
            BigInteger u1 = p[0].multiply(qz2).mod(P);
            BigInteger u2 = q[0].multiply(pz2).mod(P);
            BigInteger s1 = p[1].multiply(qz2).multiply(q[2]).mod(P);
            BigInteger s2 = q[1].multiply(pz2).multiply(p[2]).mod(P);
            if (u1.equals(u2)) {
                if (!s1.equals(s2)) {
                    return new BigInteger[]{BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
                }
                return dbl(p);
            }
            BigInteger h = u2.subtract(u1).mod(P);
            BigInteger r = s2.subtract(s1).mod(P);
            BigInteger h2 = h.multiply(h).mod(P);
            BigInteger h3 = h2.multiply(h).mod(P);
            BigInteger u1h2 = u1.multiply(h2).mod(P);
            BigInteger nx = r.multiply(r).subtract(h3).subtract(u1h2.shiftLeft(1)).mod(P);
            BigInteger ny = r.multiply(u1h2.subtract(nx)).subtract(s1.multiply(h3)).mod(P);
            BigInteger nz = h.multiply(p[2]).multiply(q[2]).mod(P);
            return new BigInteger[]{nx, ny, nz};
        }

        /**
         * a·p + b·q in one pass (Straus/Shamir): one doubling per bit of the longer scalar and at most
         * one addition of p, q or p + q, instead of two separate multiplications.
         */
        private static BigInteger[] mul2(BigInteger[] p, BigInteger a, BigInteger[] q, BigInteger b) {
            BigInteger[] pq = add(p, q);
            BigInteger[] r = {BigInteger.ONE, BigInteger.ONE, BigInteger.ZERO};
            for (int i = Math.max(a.bitLength(), b.bitLength()) - 1; i >= 0; i--) {
                r = dbl(r);
                boolean ba = a.testBit(i);
                boolean bb = b.testBit(i);
                if (ba && bb) {
                    r = add(r, pq);
                } else if (ba) {
                    r = add(r, p);
                } else if (bb) {
                    r = add(r, q);
                }
            }
            return r;
        }
    }

    /**
     * EIP-712 hashes (§4.1, §6.2): the vault messages the contract stores or proves, and Bind/Leave.
     * Type strings verbatim. Every uint is a big-endian 32-byte word; ids, nonces, deadlines and
     * chain ids given as long are unsigned 64-bit, so -1 encodes 2^64-1 (Decision 29).
     */
    static final class Eip712 {
        static final String DOMAIN_VAULT_TYPE =
                "EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)";
        static final String DOMAIN_BIND_TYPE = "EIP712Domain(string name,string version,uint256 chainId)";
        static final String VAULT_NAME = "CreditsUsdcVault";
        static final String BIND_NAME = "CreditsUsdcBridgeBind";
        static final String VERSION = "1";
        static final String CLAIM_TYPE =
                "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)";
        static final String SIGNER_SET_TYPE = "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,"
                + "address[] evmWallets,address[] foundersToAdd,bool freezeFounders)";
        static final String BIND_TYPE = "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,"
                + "uint256 chainId,bytes32 creditsContract,uint64 nonce)";
        static final String LEAVE_TYPE = "Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)";
        static final String PAUSE_TYPE = "Pause(uint64 nonce,uint64 deadline)";

        static final int KIND_EVM = 0, KIND_MIGRATION = 1;

        private Eip712() {
        }

        /** keccak of an ASCII string (type strings, names, versions). */
        static byte[] text(String s) {
            byte[] b = new byte[s.length()];
            for (int i = 0; i < b.length; i++) {
                b[i] = (byte) s.charAt(i);
            }
            return Keccak.hash(b);
        }

        /** v as an unsigned 64-bit big-endian word. */
        static byte[] u64(long v) {
            byte[] w = new byte[32];
            for (int i = 0; i < 8; i++) {
                w[31 - i] = (byte) (v >>> (8 * i));
            }
            return w;
        }

        /** A non-negative integer below 2^256 as a word. */
        static byte[] uint(BigInteger v) {
            if (v.signum() < 0 || v.bitLength() > 256) {
                throw err("amount", "not a uint256");
            }
            byte[] w = new byte[32];
            put32(w, 0, v);
            return w;
        }

        /** Writes the low 32 bytes of a non-negative v big-endian at out[off..off+32). */
        static void put32(byte[] out, int off, BigInteger v) {
            byte[] b = v.toByteArray();                 // may carry a leading sign byte 0
            int n = Math.min(b.length, 32);
            System.arraycopy(b, b.length - n, out, off + 32 - n, n);
        }

        /** 20 bytes left-padded to a word. */
        static byte[] addr(byte[] a20) {
            byte[] w = new byte[32];
            System.arraycopy(a20, 0, w, 12, 20);
            return w;
        }

        static byte[] bool(boolean b) {
            byte[] w = new byte[32];
            w[31] = (byte) (b ? 1 : 0);
            return w;
        }

        /** A 32-byte value (bytes32); anything else throws "address". */
        static byte[] b32(byte[] b, String what) {
            if (b == null || b.length != 32) {
                throw err("address", what + " must be 32 bytes");
            }
            return b.clone();
        }

        /** keccak(concat(pad32(address_i))) of an address[] (EIP-712 arrays). */
        static byte[] addrArray(String[] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = addr(Addr.evm20(a[i]));
            }
            return Keccak.hash(w);
        }

        static byte[] bytes32Array(byte[][] a) {
            byte[][] w = new byte[a.length][];
            for (int i = 0; i < a.length; i++) {
                w[i] = b32(a[i], "node wallet");
            }
            return Keccak.hash(w);
        }

        /** The vault's domain separator (§6.2). */
        static byte[] domainVault(long chainId, String vault) {
            return Keccak.hash(text(DOMAIN_VAULT_TYPE), text(VAULT_NAME), text(VERSION), u64(chainId),
                    addr(Addr.evm20(vault)));
        }

        /** The Bind/Leave domain separator (§4.1): no verifyingContract. */
        static byte[] domainBind(long chainId) {
            return Keccak.hash(text(DOMAIN_BIND_TYPE), text(BIND_NAME), text(VERSION), u64(chainId));
        }

        /** keccak(0x19 0x01 ‖ domain ‖ struct). */
        static byte[] digest(byte[] domain, byte[] struct) {
            return Keccak.hash(new byte[]{0x19, 0x01}, b32(domain, "domain"), b32(struct, "struct hash"));
        }

        /**
         * hashStruct(Claim) (§6.2). Kind 0: creditsTo and fallback are encoded as zero whatever is
         * given. Kind 1: creditsTo 32 non-zero bytes, fallback a checked Polygon address.
         */
        static byte[] hashClaim(long id, int kind, String to, BigDecimal amount, byte[] creditsTo32, String fallback) {
            return hashClaimUnits(id, kind, to, Amt.units(amount), creditsTo32, fallback);
        }

        /** hashClaim with the amount as a uint256 of 10^-6 units (Proof: any amount the vault accepts). */
        static byte[] hashClaimUnits(long id, int kind, String to, BigInteger units, byte[] creditsTo32,
                                     String fallback) {
            if (kind != KIND_EVM && kind != KIND_MIGRATION) {
                throw err("amount", "claim kind " + kind);
            }
            byte[] toW = addr(Addr.evm20(to));
            byte[] amountW = uint(units);
            byte[] credW = new byte[32];
            byte[] fbW = new byte[32];
            if (kind == KIND_MIGRATION) {
                credW = b32(creditsTo32, "creditsTo");
                if (Addr.isZero(credW)) {
                    throw err("address", "zero creditsTo");
                }
                fbW = addr(Addr.evm20(fallback));
            }
            return Keccak.hash(text(CLAIM_TYPE), u64(id), u64(kind), toW, amountW, credW, fbW);
        }

        /** hashStruct(SignerSet) (§6.2); arrays as keccak(concat(pad32(e_i))). */
        static byte[] hashSignerSet(long nonce, String[] signers, byte[][] nodeWallets, String[] evmWallets,
                                    String[] foundersToAdd, boolean freeze) {
            return Keccak.hash(text(SIGNER_SET_TYPE), u64(nonce), addrArray(signers), bytes32Array(nodeWallets),
                    addrArray(evmWallets), addrArray(foundersToAdd), bool(freeze));
        }

        /** hashStruct(Bind) (§4.1). */
        static byte[] hashBind(byte[] node32, String evmWallet, String evmSigner, byte[] csReturn32, long chainId,
                               byte[] contract32, long nonce) {
            return Keccak.hash(text(BIND_TYPE), b32(node32, "nodeWallet"), addr(Addr.evm20(evmWallet)),
                    addr(Addr.evm20(evmSigner)), b32(csReturn32, "csReturn"), u64(chainId),
                    b32(contract32, "creditsContract"), u64(nonce));
        }

        /** hashStruct(Leave) (§4.1). */
        static byte[] hashLeave(byte[] node32, long chainId, byte[] contract32, long nonce) {
            return Keccak.hash(text(LEAVE_TYPE), b32(node32, "nodeWallet"), u64(chainId),
                    b32(contract32, "creditsContract"), u64(nonce));
        }

        /** hashStruct(Pause) (§6.2). */
        static byte[] hashPause(long nonce, long deadline) {
            return Keccak.hash(text(PAUSE_TYPE), u64(nonce), u64(deadline));
        }

        /**
         * The mint data hash (Decision 12): keccak(pad32(depositId) ‖ to32 ‖ pad32(units(amount)) ‖
         * pad32(units(maxCsPrice)) ‖ evmTxHash32), units of 10^-6.
         */
        static byte[] mintDataHash(long id, byte[] to32, BigDecimal amount, BigDecimal maxCsPrice, byte[] txHash32) {
            return Keccak.hash(u64(id), b32(to32, "to"), uint(Amt.units(amount)),
                    uint(Amt.price(maxCsPrice).unscaledValue()), b32(txHash32, "tx hash"));
        }
    }

    /**
     * Bind and Leave signatures (§4.1, D14, D15) in the domain CreditsUsdcBridgeBind/1 on chainId,
     * creditsContract = contract. Every failure throws "signature" (a missing or malformed
     * signature too).
     */
    static final class Bind {
        private Bind() {
        }

        static byte[] bindDigest(long chainId, String contract, String node, String evmWallet, String evmSigner,
                                 String csReturn, long nonce) {
            byte[] s = Eip712.hashBind(Addr.credits(node), evmWallet, evmSigner, Addr.credits(csReturn), chainId,
                    Addr.credits(contract), nonce);
            return Eip712.digest(Eip712.domainBind(chainId), s);
        }

        static byte[] leaveDigest(long chainId, String contract, String node, long nonce) {
            byte[] s = Eip712.hashLeave(Addr.credits(node), chainId, Addr.credits(contract), nonce);
            return Eip712.digest(Eip712.domainBind(chainId), s);
        }

        private static boolean signedBy(byte[] digest, String sigHex, String who) {
            return who.equals(Secp.recoverAddress(digest, Hex.bytes(sigHex, 65, "signature")));
        }

        /**
         * Both keys signed the Bind (applyRelayer, rotateSigner): walletSig by evmWallet and signerSig
         * by evmSigner, each mandatory, so a relayer proves it holds the signer key it registers.
         */
        static void verify(long chainId, String contract, String node, String evmWallet, String evmSigner,
                           String csReturn, long nonce, String walletSig, String signerSig) {
            byte[] d = bindDigest(chainId, contract, node, evmWallet, evmSigner, csReturn, nonce);
            if (!signedBy(d, walletSig, evmWallet)) {
                throw err("signature", "walletSig is not evmWallet's Bind signature with nonce " + nonce);
            }
            if (!signedBy(d, signerSig, evmSigner)) {
                throw err("signature", "signerSig is not evmSigner's Bind signature with nonce " + nonce);
            }
        }

        /** Only evmWallet signed the Bind (setRelayerReturn: the signer key is the registered one). */
        static void verifyWallet(long chainId, String contract, String node, String evmWallet, String evmSigner,
                                 String csReturn, long nonce, String walletSig) {
            if (!signedBy(bindDigest(chainId, contract, node, evmWallet, evmSigner, csReturn, nonce), walletSig,
                    evmWallet)) {
                throw err("signature", "walletSig is not evmWallet's Bind signature with nonce " + nonce);
            }
        }

        /** evmWallet signed Leave with this nonce. */
        static void verifyLeave(long chainId, String contract, String node, String evmWallet, long nonce,
                                String walletSig) {
            if (!signedBy(leaveDigest(chainId, contract, node, nonce), walletSig, evmWallet)) {
                throw err("signature", "walletSig is not evmWallet's Leave signature with nonce " + nonce);
            }
        }
    }

    /** Merkle trees of keccak(left ‖ right) over 32-byte leaves (Decision 13). */
    static final class Merkle {
        private Merkle() {
        }

        /** The root; an odd last node is promoted to the next level unchanged. */
        static byte[] root(List<byte[]> leaves) {
            if (leaves == null || leaves.isEmpty()) {
                throw err("proof", "no leaves");
            }
            byte[][] level = new byte[leaves.size()][];
            for (int i = 0; i < level.length; i++) {
                level[i] = Eip712.b32(leaves.get(i), "leaf");
            }
            while (level.length > 1) {
                byte[][] up = new byte[(level.length + 1) / 2][];
                for (int i = 0; i < up.length; i++) {
                    up[i] = 2 * i + 1 < level.length ? Keccak.hash(level[2 * i], level[2 * i + 1]) : level[2 * i];
                }
                level = up;
            }
            return level[0];
        }

        /** True when leaf at index, hashed up with the siblings (bottom first), gives root. */
        static boolean verify(byte[] leaf, int index, byte[][] siblings, byte[] root) {
            if (leaf == null || leaf.length != 32 || root == null || root.length != 32 || siblings == null
                    || siblings.length > 30 || index < 0 || index >= (1 << siblings.length)) {
                return false;
            }
            byte[] node = leaf;
            for (int d = 0; d < siblings.length; d++) {
                byte[] s = siblings[d];
                if (s == null || s.length != 32) {
                    return false;
                }
                node = ((index >> d) & 1) == 0 ? Keccak.hash(node, s) : Keccak.hash(s, node);
            }
            return Arrays.equals(node, root);
        }
    }

    /** Compact JSON with keys in the order they are put (Decision 21). Not stored in state. */
    static final class Json {
        private final StringBuilder sb = new StringBuilder("{");

        static Json obj() {
            return new Json();
        }

        private Json key(String k) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            quote(sb, k);
            sb.append(':');
            return this;
        }

        Json put(String k, String v) {
            key(k);
            if (v == null) {
                sb.append("null");
            } else {
                quote(sb, v);
            }
            return this;
        }

        Json put(String k, long v) {
            key(k);
            sb.append(v);
            return this;
        }

        Json put(String k, boolean v) {
            key(k);
            sb.append(v);
            return this;
        }

        /** A JSON array of strings. */
        static String strings(String[] a) {
            StringBuilder out = new StringBuilder("[");
            for (int i = 0; i < a.length; i++) {
                if (i > 0) {
                    out.append(',');
                }
                quote(out, a[i]);
            }
            return out.append(']').toString();
        }

        /** An amount as a string of its plain decimal form. */
        Json put(String k, BigDecimal v) {
            return put(k, v == null ? null : v.toPlainString());
        }

        /** An already encoded JSON value. */
        Json raw(String k, String json) {
            key(k);
            sb.append(json);
            return this;
        }

        String end() {
            return sb.toString() + "}";
        }

        static void quote(StringBuilder out, String s) {
            out.append('"');
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if (c == '"' || c == '\\') {
                    out.append('\\').append(c);
                } else if (c < 0x20) {
                    String h = Integer.toHexString(c);
                    out.append("\\u");
                    for (int p = h.length(); p < 4; p++) {
                        out.append('0');
                    }
                    out.append(h);
                } else {
                    out.append(c);
                }
            }
            out.append('"');
        }
    }

    // =============================================================================================
    // Ledgers
    // =============================================================================================

    /**
     * csUSDC balances and allowances (§5.1, §5.4 Token). The caller validates addresses; amounts are
     * validated here, before anything changes, so a refused call changes nothing.
     *
     * Storage (D24, compact): balances are one sorted byte[] of BAL-byte records, key32 (the
     * Base58-decoded address) ‖ balance in 10^-6 units as a long; allowances one sorted byte[] of
     * ALW-byte records, owner32 ‖ spender32 ‖ allowance in 10^-6 units as 9 unsigned bytes (an
     * allowance may be as large as Amt.MAX_USDC = 10^21 units). A balance always fits a long: the
     * supply is bounded by the vault cap (MAX_CAP = 10^12 units); a credit that would take a balance
     * above BALANCE_BITS bits is refused (`amount`). Addresses must be canonical base58.
     *
     * Holder policy (D24), for every path that credits csUSDC to an address:
     * - a NEW holder entry (an address with no balance) is created only if its resulting balance is
     *   at least MIN_NEW_HOLDER (1 csUSDC), else `amount: new holder needs at least 1 csUSDC`; and
     *   only while fewer than MAX_HOLDERS entries exist (counting the entry the same operation
     *   removes), else `limit`. An existing holder may receive any amount.
     * - when an operation leaves a balance below DUST_BELOW (0.01 csUSDC), the remainder goes to the
     *   csUSDC dust account (`dust`) and the entry is removed. The supply is unchanged, so §10 I5
     *   reads Σ balances + Σ bid escrow + buybackFund + dust = totalSupply, exactly (getAccounts
     *   reports it as usdcDust). Every balance entry is therefore ≥ 0.01 csUSDC.
     * - Only transfer and transferFrom (the user's own moves) apply the 1-csUSDC rule and the cap.
     *   mint (the bridge mint, §5.7.1) and settle (escrow returns and order-book fills of Tasks
     *   12-13: they must use settle, never setUnits directly) are exempt: a refused mint would
     *   refuse every approval of that deposit id for ever and stop the mint watermark, and a
     *   refused settlement would trap an escrow or a fill. A new entry from them below 0.01
     *   csUSDC goes to dust. Their holders count toward the cap, so transfers to new holders stop
     *   there.
     * - transferFrom never sweeps the owner: it is refused (`amount`) when it would leave the owner
     *   0 < rest < 0.01 csUSDC (the owner did not consent to losing the rest).
     * - A NEW allowance needs an owner with a balance entry (`state`), and the owner's allowances
     *   are dropped when its balance entry is removed (emptied or swept), so the global allowance
     *   bound cannot be filled by wallets that hold nothing.
     */
    static final class Ledger implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int BAL = 40, ALW = 73;
        static final long MIN_NEW_HOLDER = 1_000_000L;      // 1 csUSDC in 10^-6 units
        static final long DUST_BELOW = 10_000L;             // 0.01 csUSDC
        static final int BALANCE_BITS = 62;                 // a balance or the sum of all stays a long

        byte[] bal = Recs.EMPTY;
        byte[] allow = Recs.EMPTY;
        BigDecimal totalSupply = Amt.ZERO;
        /** csUSDC swept from balances left below DUST_BELOW (§10 I5 counts it). */
        BigDecimal dust = Amt.ZERO;

        int holders() {
            return bal.length / BAL;
        }

        /** v (scale 6, ≥ 0) in 10^-6 units, refused above BALANCE_BITS bits. */
        static long units(BigDecimal v) {
            BigInteger u = v.setScale(6, RoundingMode.UNNECESSARY).unscaledValue();
            if (u.signum() < 0 || u.bitLength() > BALANCE_BITS) {
                throw err("amount", "above the ledger bound");
            }
            return u.longValue();
        }

        static BigDecimal amount(long units) {
            return BigDecimal.valueOf(units, 6);
        }

        private static long add(long a, long b) {
            long r = a + b;
            if (r < 0 || r >= (1L << BALANCE_BITS)) {
                throw err("amount", "above the ledger bound");
            }
            return r;
        }

        /** The balance in units of a key, or -1 when it has no entry. */
        private long unitsOf(byte[] k) {
            int i = Recs.find(bal, BAL, k, 32);
            return i < 0 ? -1L : Recs.getLong(bal, i * BAL + 32);
        }

        BigDecimal balance(String who) {
            byte[] k = Addr.keyOrNull(who);
            long u = k == null ? -1L : unitsOf(k);
            return u < 0 ? Amt.ZERO : amount(u);
        }

        BigDecimal allowance(String owner, String spender) {
            byte[] o = Addr.keyOrNull(owner);
            byte[] sp = Addr.keyOrNull(spender);
            if (o == null || sp == null) {
                return Amt.ZERO;
            }
            int i = Recs.find(allow, ALW, pair(o, sp), 64);
            return i < 0 ? Amt.ZERO : new BigDecimal(Recs.getUnsigned(allow, i * ALW + 64, 9), 6);
        }

        /** Owners' allowance count (≤ MAX_ALLOWANCES). */
        int spenders(String owner) {
            byte[] o = Addr.keyOrNull(owner);
            if (o == null) {
                return 0;
            }
            int n = 0;
            for (int i = Recs.lower(allow, ALW, o, 32); i < allow.length / ALW && Recs.cmp(allow, i * ALW, o, 32) == 0;
                 i++) {
                n++;
            }
            return n;
        }

        int allowanceCount() {
            return allow.length / ALW;
        }

        private static byte[] pair(byte[] o, byte[] sp) {
            byte[] p = new byte[64];
            System.arraycopy(o, 0, p, 0, 32);
            System.arraycopy(sp, 0, p, 32, 32);
            return p;
        }

        /** True when the key has a balance entry. */
        boolean hasEntry(byte[] k) {
            return Recs.find(bal, BAL, k, 32) >= 0;
        }

        /**
         * The new-holder rule for crediting u units to key k (no entry yet), when the same
         * operation removes `freed` entries: at least 1 csUSDC and below the cap, where the cap also
         * counts the holder slots the order book reserves (`reserved`: wallets with open orders and
         * no entry, which fills and refunds will settle to; Book.reservedHolders). Changes nothing.
         */
        private void admitNew(long u, int freed, int reserved) {
            if (u < MIN_NEW_HOLDER) {
                throw err("amount", "new holder needs at least 1 csUSDC");
            }
            if (holders() - freed + reserved >= MAX_HOLDERS) {
                throw err("limit", "at most " + MAX_HOLDERS + " csUSDC holders"
                        + (reserved > 0 ? " (" + reserved + " reserved by open orders)" : ""));
            }
        }

        /** Writes u units for k: no entry at 0; below DUST_BELOW the remainder goes to dust. */
        private void setUnits(byte[] k, long u) {
            int i = Recs.find(bal, BAL, k, 32);
            if (u < DUST_BELOW) {
                if (u > 0) {
                    dust = dust.add(amount(u));
                }
                if (i >= 0) {
                    bal = Recs.remove(bal, BAL, i);
                    dropAllowances(k);
                }
                return;
            }
            if (i >= 0) {
                Recs.putLong(bal, i * BAL + 32, u);
                return;
            }
            byte[] r = Recs.rec(BAL, k);
            Recs.putLong(r, 32, u);
            bal = Recs.insert(bal, BAL, -i - 1, r);
        }

        /** Removes every allowance of an owner (its balance entry is gone). */
        private void dropAllowances(byte[] o) {
            int from = Recs.lower(allow, ALW, o, 32);
            int to = from;
            while (to < allow.length / ALW && Recs.cmp(allow, to * ALW, o, 32) == 0) {
                to++;
            }
            if (to > from) {
                byte[] x = new byte[allow.length - (to - from) * ALW];
                System.arraycopy(allow, 0, x, 0, from * ALW);
                System.arraycopy(allow, to * ALW, x, from * ALW, allow.length - to * ALW);
                allow = x;
            }
        }

        /** The checked balance of from: at least v; returns it in units. */
        private long debitable(byte[] fk, BigDecimal v) {
            long b = Math.max(0L, unitsOf(fk));
            if (amount(b).compareTo(v) < 0) {
                throw err("amount", "balance " + amount(b).toPlainString() + " below " + v.toPlainString());
            }
            return b;
        }

        void transfer(String from, String to, BigDecimal v) {
            transfer(from, to, v, null);
        }

        /**
         * Moves v from one holder to another; supply unchanged. A self-transfer changes nothing. A new
         * holder also needs a slot not reserved by the book (book null: none reserved).
         */
        void transfer(String from, String to, BigDecimal v, Book book) {
            v = Amt.usdc(v);
            byte[] fk = Addr.key(from);
            long b = debitable(fk, v);
            if (from.equals(to)) {
                return;
            }
            byte[] tk = Addr.key(to);
            long u = units(v);
            long rest = b - u;
            long t = unitsOf(tk);
            if (t < 0) {
                boolean freed = rest < DUST_BELOW;
                admitNew(u, freed ? 1 : 0, book == null ? 0 : book.reservedHolders(this, tk, freed ? fk : null));
            }
            long nt = add(Math.max(0L, t), u);
            setUnits(fk, rest);
            setUnits(tk, nt);
        }

        /** transfer within the allowance the owner gave the spender; the allowance decreases by v. */
        void transferFrom(String spender, String from, String to, BigDecimal v) {
            transferFrom(spender, from, to, v, null);
        }

        void transferFrom(String spender, String from, String to, BigDecimal v, Book book) {
            v = Amt.usdc(v);
            BigDecimal a = allowance(from, spender);
            if (a.compareTo(v) < 0) {
                throw err("amount", "allowance " + a.toPlainString() + " below " + v.toPlainString());
            }
            byte[] fk = Addr.key(from);
            long rest = debitable(fk, v) - units(v);
            if (rest > 0 && rest < DUST_BELOW) {
                throw err("amount", "would leave the owner " + amount(rest).toPlainString()
                        + " csUSDC, below 0.01: transferFrom never sweeps the owner");
            }
            transfer(from, to, v, book);
            if (unitsOf(fk) >= 0) {                 // an emptied owner's allowances are gone with its balance
                putAllowance(fk, Addr.key(spender), a.subtract(v));
            }
        }

        /**
         * Sets (not adds) the allowance; zero removes it; at most MAX_ALLOWANCES spenders per owner
         * and MAX_ALLOWANCE_ENTRIES non-zero allowances in all (`limit`; D24); a new one only from
         * an owner with a balance (`state`).
         */
        void approve(String owner, String spender, BigDecimal v) {
            v = Amt.usdcOrZero(v);
            byte[] o = Addr.key(owner);
            byte[] sp = Addr.key(spender);
            boolean fresh = v.signum() != 0 && Recs.find(allow, ALW, pair(o, sp), 64) < 0;
            if (fresh && unitsOf(o) < 0) {
                throw err("state", "a new allowance needs a csUSDC balance");
            }
            if (fresh && spenders(owner) >= MAX_ALLOWANCES) {
                throw err("limit", "at most " + MAX_ALLOWANCES + " spenders per owner");
            }
            if (fresh && allowanceCount() >= MAX_ALLOWANCE_ENTRIES) {
                throw err("limit", "at most " + MAX_ALLOWANCE_ENTRIES + " allowances in all");
            }
            putAllowance(o, sp, v);
        }

        private void putAllowance(byte[] o, byte[] sp, BigDecimal v) {
            byte[] p = pair(o, sp);
            int i = Recs.find(allow, ALW, p, 64);
            if (v.signum() == 0) {
                if (i >= 0) {
                    allow = Recs.remove(allow, ALW, i);
                }
                return;
            }
            if (i < 0) {
                allow = Recs.insert(allow, ALW, -i - 1, Recs.rec(ALW, p));
                i = -i - 1;
            }
            Recs.putUnsigned(allow, i * ALW + 64, 9, v.unscaledValue());
        }

        /** The bridge mint (§5.7.1): exempt from the new-holder rule and the cap (see the class comment). */
        void mint(String to, BigDecimal v) {
            v = Amt.usdc(v);
            BigDecimal supply = totalSupply.add(v);
            units(supply);
            settle(to, v);
            totalSupply = supply;
        }

        /** The supply grows by v held outside the balances (the fund, §10 I5). */
        void mintOutside(BigDecimal v) {
            BigDecimal supply = totalSupply.add(Amt.usdc(v));
            units(supply);
            totalSupply = supply;
        }

        void burn(String from, BigDecimal v) {
            v = Amt.usdc(v);
            debit(from, v);
            totalSupply = totalSupply.subtract(v);
        }

        /** Takes v from a balance without changing the supply (escrow, fund moves); a rest below 0.01 goes to dust. */
        void debit(String from, BigDecimal v) {
            v = Amt.usdc(v);
            byte[] k = Addr.key(from);
            long b = debitable(k, v);
            setUnits(k, b - units(v));
        }

        /**
         * Adds v to a balance without changing the supply: escrow returns and order-book fills
         * (Tasks 12-13). Never refused for the holder policy (no 1-csUSDC rule, no cap); a new
         * entry below 0.01 csUSDC goes to dust.
         */
        void settle(String to, BigDecimal v) {
            v = Amt.usdc(v);
            byte[] k = Addr.key(to);
            setUnits(k, add(Math.max(0L, unitsOf(k)), units(v)));
        }

        BigDecimal sumBalances() {
            long s = 0L;
            for (int off = 32; off < bal.length; off += BAL) {
                s = add(s, Recs.getLong(bal, off));
            }
            return amount(s);
        }
    }

    // =============================================================================================
    // Incoming and outgoing CS
    // =============================================================================================

    /**
     * CS owed to wallets (§5.6 M8): every credit only adds here; CS leave through one delivery at
     * a time. Also the return addresses and the bond deposits paid before applyRelayer (Decision 7).
     * Amounts are kept exact (a price times a quantity may have more than 6 decimals); a delivery
     * takes the part that rounds down to 6 decimals and leaves the rest.
     */
    static final class CsBook implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        /**
         * Storage (D24, compact), sorted byte[] records keyed by the 32-byte wallet key:
         * claim = key32 ‖ scale (1 signed byte) ‖ unscaled value (16 bytes, two's complement), so
         * a claim keeps its exact BigDecimal (any scale −128..127, |unscaled| < 2^127);
         * ret = key32 ‖ return address key32; bonds = key32 ‖ CS units (10^-6) ‖ last payment time.
         */
        static final int CLM = 49, RET = 64, BND = 48;

        byte[] claim = Recs.EMPTY;
        byte[] ret = Recs.EMPTY;
        BigDecimal dust = Amt.ZERO;
        byte[] bonds = Recs.EMPTY;

        private static BigDecimal claimAt(byte[] a, int i) {
            int off = i * CLM;
            return new BigDecimal(new BigInteger(Recs.slice(a, off + 33, 16)), a[off + 32]);
        }

        private static void putClaim(byte[] a, int i, BigDecimal v) {
            int off = i * CLM;
            BigInteger u = v.unscaledValue();
            if (v.scale() < Byte.MIN_VALUE || v.scale() > Byte.MAX_VALUE || u.bitLength() > 127) {
                throw err("amount", "CS claim not representable: " + v.toPlainString());
            }
            a[off + 32] = (byte) v.scale();
            byte[] b = u.toByteArray();
            Arrays.fill(a, off + 33, off + 49, (byte) (u.signum() < 0 ? -1 : 0));
            System.arraycopy(b, 0, a, off + 49 - b.length, b.length);
        }

        /**
         * Adds CS owed to a wallet. At most MAX_CLAIMABLE claims (D24). A claim of at least
         * MIN_DELIVERY is never dropped or displaced: with a full table and no entry for this
         * wallet, the smallest claim below MIN_DELIVERY (which can never be delivered; ties: lowest
         * key) goes to the CS dust and makes room; with none, the credit is refused (`limit`)
         * before any change. Callers check canCredit before they change anything, so the CS stay in
         * their source account (bond deposit, bond) and the call can be repeated once deliverCs
         * (open to anyone) has freed a slot. Paths that must never fail check canCredit first: the
         * mint conversion (Task 13) is skipped when `to` has no slot; the rewards (Task 15) keep
         * such a part as owed to its wallet, retried at every close (Rewards).
         */
        void credit(String wallet, BigDecimal cs) {
            credit(wallet, cs, Recs.EMPTY);
        }

        /**
         * credit whose displacement skips the wallets in exclude (sorted 32-byte keys): the rewards
         * close never displaces a wallet it credited in the same call (Task 15 fix round 2).
         */
        void credit(String wallet, BigDecimal cs, byte[] exclude) {
            if (cs == null || cs.signum() < 0) {
                throw err("amount", "CS credit must not be negative");
            }
            if (cs.signum() == 0) {
                return;
            }
            byte[] k = Addr.key(wallet);
            int i = Recs.find(claim, CLM, k, 32);
            if (i >= 0) {
                putClaim(claim, i, claimAt(claim, i).add(cs));      // checks before it writes
                return;
            }
            byte[] rec = Recs.rec(CLM, k);
            putClaim(rec, 0, cs);                                   // checks the encoding first
            if (claimableCount() >= MAX_CLAIMABLE) {
                int small = undeliverable(exclude);
                if (small < 0) {
                    throw err("limit", "at most " + MAX_CLAIMABLE + " CS claims: deliverCs frees one");
                }
                String gone = Base58.encode(Recs.slice(claim, small * CLM, 32));
                dust = dust.add(claimAt(claim, small));
                claim = Recs.remove(claim, CLM, small);
                dropReturnIfIdle(gone);
                i = Recs.find(claim, CLM, k, 32);
            }
            claim = Recs.insert(claim, CLM, -i - 1, rec);
        }

        /** True when credit(wallet, any amount) would not be refused for the table size. */
        boolean canCredit(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            return k != null && (Recs.find(claim, CLM, k, 32) >= 0 || anySlot());
        }

        /** True when any wallet can get a new claim entry (a free slot or an undeliverable claim to displace). */
        boolean anySlot() {
            return claimableCount() < MAX_CLAIMABLE || undeliverable() >= 0;
        }

        /** True when the 32-byte key at off in a already has a claim entry. */
        boolean hasClaim(byte[] a, int off) {
            return Recs.find(claim, CLM, Recs.slice(a, off, 32), 32) >= 0;
        }

        /** credit's precondition for callers that change state first: `limit` before any change. */
        void checkCredit(String wallet) {
            if (!canCredit(wallet)) {
                throw err("limit", "at most " + MAX_CLAIMABLE + " CS claims: deliverCs frees one");
            }
        }

        /** The smallest claim below MIN_DELIVERY (ties: the lowest key), or -1. */
        private int undeliverable() {
            return undeliverable(Recs.EMPTY);
        }

        /** Claims below MIN_DELIVERY (displaceable by credit); keys compared raw, no encoding. */
        int undeliverableCount() {
            int n = 0;
            for (int j = 0; j < claimableCount(); j++) {
                if (claimAt(claim, j).compareTo(MIN_DELIVERY) < 0) {
                    n++;
                }
            }
            return n;
        }

        /** undeliverable among the wallets not in exclude (sorted 32-byte keys). */
        private int undeliverable(byte[] exclude) {
            int best = -1;
            BigDecimal min = MIN_DELIVERY;
            for (int j = 0; j < claimableCount(); j++) {
                BigDecimal v = claimAt(claim, j);
                if (v.compareTo(min) < 0
                        && (exclude.length == 0 || Recs.find(exclude, 32, Recs.slice(claim, j * CLM, 32), 32) < 0)) {
                    best = j;
                    min = v;
                }
            }
            return best;
        }

        /** A wallet with neither a claim nor a bond deposit keeps no return address (D24). */
        private void dropReturnIfIdle(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            if (k == null || Recs.find(claim, CLM, k, 32) >= 0 || Recs.find(bonds, BND, k, 32) >= 0) {
                return;
            }
            int i = Recs.find(ret, RET, k, 32);
            if (i >= 0) {
                ret = Recs.remove(ret, RET, i);
            }
        }

        BigDecimal claimableOf(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            int i = k == null ? -1 : Recs.find(claim, CLM, k, 32);
            return i < 0 ? Amt.ZERO : claimAt(claim, i);
        }

        int claimableCount() {
            return claim.length / CLM;
        }

        /** Where the CS of this wallet are delivered: its return address, by default itself. */
        String returnOf(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            int i = k == null ? -1 : Recs.find(ret, RET, k, 32);
            return i < 0 ? wallet : Base58.encode(Recs.slice(ret, i * RET + 32, 32));
        }

        boolean hasReturn(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            return k != null && Recs.find(ret, RET, k, 32) >= 0;
        }

        void setReturn(String wallet, String addr) {
            byte[] k = Addr.key(wallet);
            int i = Recs.find(ret, RET, k, 32);
            if (addr.equals(wallet)) {
                if (i >= 0) {
                    ret = Recs.remove(ret, RET, i);
                }
                return;
            }
            byte[] a = Addr.key(addr);
            if (i < 0) {
                if (Recs.find(claim, CLM, k, 32) < 0 && Recs.find(bonds, BND, k, 32) < 0) {
                    throw err("state", "a return address is set by a wallet with CS claimable or a bond deposit");
                }
                if (ret.length / RET >= MAX_RETURN_ADDRESSES) {
                    throw err("limit", "at most " + MAX_RETURN_ADDRESSES + " return addresses");
                }
                i = -i - 1;
                ret = Recs.insert(ret, RET, i, Recs.rec(RET, k));
            }
            System.arraycopy(a, 0, ret, i * RET + 32, 32);
        }

        /**
         * Takes what one emitted transfer carries (Amt.emittable: at most 10^8, 6 decimals, L1)
         * out of the wallet's claim and returns it; the rest stays claimable. Below 0.001 CS
         * nothing is delivered (the emitted transfer would cost more than it moves).
         */
        BigDecimal takeForDelivery(String wallet) {
            BigDecimal owed = claimableOf(wallet);
            BigDecimal e = Amt.emittable(owed);
            if (e.compareTo(MIN_DELIVERY) < 0) {
                throw err("amount", "claimable " + owed.toPlainString() + " CS is below 0.001");
            }
            BigDecimal rest = owed.subtract(e);
            int i = Recs.find(claim, CLM, Addr.key(wallet), 32);
            if (rest.signum() == 0) {
                claim = Recs.remove(claim, CLM, i);
                dropReturnIfIdle(wallet);
            } else {
                putClaim(claim, i, rest);
            }
            return e;
        }

        /** Tells whether a wallet has a pending or accepted relayer application (Task 6/10). */
        interface Applied {
            boolean has(String wallet);
        }

        /** The bond deposit of a wallet, or null. */
        BigDecimal bondDeposit(String w) {
            byte[] k = Addr.keyOrNull(w);
            int i = k == null ? -1 : Recs.find(bonds, BND, k, 32);
            return i < 0 ? null : Ledger.amount(Recs.getLong(bonds, i * BND + 32));
        }

        /** The time of the last bond payment of a wallet, or null. */
        Long bondDepositAt(String w) {
            byte[] k = Addr.keyOrNull(w);
            int i = k == null ? -1 : Recs.find(bonds, BND, k, 32);
            return i < 0 ? null : Recs.getLong(bonds, i * BND + 40);
        }

        int bondDepositCount() {
            return bonds.length / BND;
        }

        /** Writes a wallet's deposit (CS, scale 6) and last payment time, adding the entry if needed. */
        void putBondDeposit(String w, BigDecimal v, long at) {
            byte[] k = Addr.key(w);
            long u = Ledger.units(v);
            int i = Recs.find(bonds, BND, k, 32);
            if (i < 0) {
                i = -i - 1;
                bonds = Recs.insert(bonds, BND, i, Recs.rec(BND, k));
            }
            Recs.putLong(bonds, i * BND + 32, u);
            Recs.putLong(bonds, i * BND + 40, at);
        }

        /** addBondDeposit for callers with no relayer applications (the unit tests). */
        BigDecimal addBondDeposit(String w, BigDecimal v, BigDecimal bondAmount, long now) {
            return payBond(w, v, bondAmount, now, null).total;
        }

        BigDecimal addBondDeposit(String w, BigDecimal v, BigDecimal bondAmount, long now, Applied applied) {
            return payBond(w, v, bondAmount, now, applied).total;
        }

        /**
         * Adds a bond payment: each at least BOND_MIN_PAYMENT, the total never above bondAmount.
         * When the table is full, a new depositor evicts the stalest deposit of a wallet without an
         * application whose last payment is 7 days old: the amount goes to that wallet's claimable
         * (reported in the result, Task 18: no transient field); with none to evict the call throws limit.
         */
        BondPaid payBond(String w, BigDecimal v, BigDecimal bondAmount, long now, Applied applied) {
            BondPaid out = new BondPaid();
            BigDecimal old = bondDeposit(w);
            if (v.compareTo(BigDecimal.valueOf(BOND_MIN_PAYMENT)) < 0) {
                throw err("bond", "a bond payment is at least " + BOND_MIN_PAYMENT + " CS");
            }
            BigDecimal total = (old == null ? Amt.ZERO : old).add(v);
            if (total.compareTo(bondAmount) > 0) {
                throw err("bond", "total " + total.toPlainString() + " above the bond " + bondAmount.toPlainString());
            }
            Ledger.units(total);
            Addr.key(w);
            if (old == null && bondDepositCount() >= MAX_BOND_DEPOSITS) {
                evictStalest(now, applied, out);
            }
            putBondDeposit(w, total, now);
            out.total = total;
            return out;
        }

        /** Oldest last payment first, then wallet order (base58 text order, as the former TreeMap). */
        private void evictStalest(long now, Applied applied, BondPaid out) {
            String pick = null;
            long pickAt = 0;
            for (int i = 0; i < bondDepositCount(); i++) {
                long at = Recs.getLong(bonds, i * BND + 40);
                if (now < at + BOND_DEPOSIT_LOCK_MS) {
                    continue;
                }
                String w = Base58.encode(Recs.slice(bonds, i * BND, 32));
                if ((applied != null && applied.has(w)) || !canCredit(w)) {
                    continue;                       // canCredit: the evicted deposit must find a claim slot
                }
                if (pick == null || at < pickAt || (at == pickAt && w.compareTo(pick) < 0)) {
                    pick = w;
                    pickAt = at;
                }
            }
            if (pick == null) {
                throw err("limit", "at most " + MAX_BOND_DEPOSITS + " bond deposits and none can be evicted");
            }
            out.evictedWallet = pick;
            out.evictedAmount = bondToClaim(pick);
        }

        /**
         * Moves a wallet's whole bond deposit to its claim and returns the amount; `limit` before
         * any change when the claim table has no slot (checkCredit).
         */
        BigDecimal bondToClaim(String w) {
            BigDecimal v = bondDeposit(w);
            if (v == null) {
                throw err("bond", "no bond deposit");
            }
            checkCredit(w);
            credit(w, v);
            removeBondDeposit(w);
            return v;
        }

        /** Takes the whole deposit of a wallet out and returns it. */
        BigDecimal removeBondDeposit(String w) {
            byte[] k = Addr.keyOrNull(w);
            int i = k == null ? -1 : Recs.find(bonds, BND, k, 32);
            if (i < 0) {
                throw err("bond", "no bond deposit");
            }
            BigDecimal v = Ledger.amount(Recs.getLong(bonds, i * BND + 32));
            bonds = Recs.remove(bonds, BND, i);
            dropReturnIfIdle(w);
            return v;
        }

        BigDecimal sumClaimable() {
            BigDecimal s = Amt.ZERO;
            for (int i = 0; i < claimableCount(); i++) {
                s = s.add(claimAt(claim, i));
            }
            return s;
        }

        BigDecimal sumBondDeposits() {
            long s = 0L;
            for (int i = 0; i < bondDepositCount(); i++) {
                s += Recs.getLong(bonds, i * BND + 32);
            }
            return Ledger.amount(s);
        }
    }

    /** What a bond payment did (CsBook.payBond): the deposit's total and the deposit it evicted, if any. Not state. */
    static final class BondPaid {
        BigDecimal total;
        String evictedWallet;           // null = none evicted
        BigDecimal evictedAmount;
    }

    /** The text of a payable (§5.5): ASCII, at most 128 bytes, fields separated by '|'. */
    static final class Payable {
        static final int BOND = 0, ASK = 1, SELL = 2;

        private Payable() {
        }

        static final class Cmd {
            final int kind;
            final BigDecimal price;     // csUSDC per CS at scale 6; null for bond

            Cmd(int kind, BigDecimal price) {
                this.kind = kind;
                this.price = price;
            }
        }

        static Cmd parse(byte[] data) {
            if (data == null || data.length == 0) {
                throw err("state", "empty payable text");
            }
            if (data.length > MAX_PAYABLE_DATA) {
                throw err("state", "payable text above " + MAX_PAYABLE_DATA + " bytes");
            }
            StringBuilder sb = new StringBuilder();
            for (byte b : data) {
                if (b < 0x20 || b > 0x7e) {
                    throw err("state", "payable text is not printable ASCII");
                }
                sb.append((char) b);
            }
            String text = sb.toString();
            int bar = text.indexOf('|');
            String cmd = bar < 0 ? text : text.substring(0, bar);
            if (cmd.equals("bond")) {
                if (bar >= 0) {
                    throw err("state", "bond takes no fields");
                }
                return new Cmd(BOND, null);
            }
            boolean ask = cmd.equals("ask");
            if (!ask && !cmd.equals("sell")) {
                throw err("state", "unknown command");
            }
            if (bar < 0) {
                throw err("amount", "price missing");
            }
            BigDecimal price = decimal(text.substring(bar + 1));
            if (ask && price.signum() == 0) {
                throw err("amount", "an ask needs a positive price");
            }
            return new Cmd(ask ? ASK : SELL, price);
        }

        /** digits, optionally '.' and 1 to 6 digits: no sign, exponent, space or second field. */
        private static BigDecimal decimal(String s) {
            int dot = s.indexOf('.');
            String whole = dot < 0 ? s : s.substring(0, dot);
            String frac = dot < 0 ? "" : s.substring(dot + 1);
            if (whole.isEmpty() || (dot >= 0 && (frac.isEmpty() || frac.length() > 6))) {
                throw err("amount", "price is not a decimal of at most 6 places");
            }
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if ((c < '0' || c > '9') && !(c == '.' && i == dot)) {
                    throw err("amount", "price is not a decimal of at most 6 places");
                }
            }
            return Amt.price(new BigDecimal(s));
        }
    }


    // =============================================================================================
    // Bridge: mint approvals (§5.7)
    // =============================================================================================

    /** One deposit as a relayer approves it (§5.1 PendingMint data), checked, with its hash (Decision 12). */
    static final class MintData {
        final long id;
        final String to;
        final BigDecimal amount;
        final BigDecimal maxCsPrice;
        final String txHash;
        final String hashHex;
        final long[] words;         // the hash as four big-endian 64-bit words (Mints storage)

        private MintData(long id, String to, BigDecimal amount, BigDecimal maxCsPrice, String txHash, byte[] hash) {
            this.id = id;
            this.to = to;
            this.amount = amount;
            this.maxCsPrice = maxCsPrice;
            this.txHash = txHash;
            this.hashHex = Hex.of(hash);
            this.words = Mints.words(hash);
        }

        /** Checks every field (amount, price: amount; to, tx hash: address) and computes the data hash. */
        static MintData of(long id, String to, BigDecimal amount, BigDecimal maxCsPrice, String txHash) {
            if (id < 0) {
                throw err("limit", "negative deposit id");
            }
            BigDecimal a = Amt.usdc(amount);
            BigDecimal p = Amt.price(maxCsPrice);
            byte[] to32 = Addr.credits(to);
            byte[] tx = Hex.bytes(txHash, 32, "address");
            return new MintData(id, to, a, p, txHash, Eip712.mintDataHash(id, to32, a, p, tx));
        }
    }

    /**
     * What one approval did: code pending|minted|done|mismatch, the count of its hash, the orphan
     * marks it gave (new ones only), the data to mint, and whether it created the conflict (the
     * mint-mismatch pause starts only then).
     */
    static final class MintResult {
        final String code;
        final int count;
        final long orphanMask;
        final MintData minted;
        final boolean newConflict;

        MintResult(String code, int count, long orphanMask, MintData minted, boolean newConflict) {
            this.code = code;
            this.count = count;
            this.orphanMask = orphanMask;
            this.minted = minted;
            this.newConflict = newConflict;
        }
    }

    /**
     * Mint approval counting (§5.7, Decision 12). Approvals are slot masks; counts use the active
     * mask of the call. Pending ids lie in [mintedBelow, min(attestedNext + MINT_AHEAD, mintedBelow +
     * MINT_WINDOW)), so pending entries and mintedAbove hold at most MINT_WINDOW ids each.
     *
     * One entry per id is a long[] (compact, for the state bound, D24): time (first approval while
     * pending, mint time once minted), orphans (slots already marked for this id), evicted (slots
     * whose approval was evicted), meta (hash count, minted flag, conflict flag), then per hash
     * four 64-bit words of the data hash and the approver mask, in insertion order; once minted the
     * minted hash is first. A slot's first approval is the only one that counts (seen = the union
     * of the masks).
     *
     * At most MAX_MINT_HASHES hashes per id. A new hash evicts the one with the fewest active
     * approvers (ties: the newest), never the minted one; the evicted approvers may rejoin an
     * existing hash but never add a new one (approve returns "evicted"), so every slot adds at
     * most one hash per id before the mint. Liveness needs the relayer rule of the README: a
     * relayer re-sends its approval while getMint shows its slot evicted or absent. Then a
     * minority (a < T ≤ 7) cannot keep out a hash that T honest active slots approve: each
     * eviction of it costs the attackers a slot that never added a hash, so at most a − 2
     * evictions happen, the i-th removing at most floor((2 + i) / 2) honest approvals; in total
     * fewer than T, so an honest approver is always left in the hash, and once the attackers'
     * fresh slots are spent the evicted honest slots rejoin it (MintsTest liveness tests). The
     * evicted mask is cleared at the mint, so any slot may then record a dissenting hash.
     */
    static final class Mints implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int E_TIME = 0, E_ORPHANS = 1, E_EVICTED = 2, E_META = 3, E_HASHES = 4, H_LEN = 5;
        static final long META_COUNT = 0xffL, META_MINTED = 1L << 8, META_CONFLICT = 1L << 9;

        long mintedBelow;
        final TreeSet<Long> mintedAbove = new TreeSet<>();
        final TreeMap<Long, long[]> pending = new TreeMap<>();
        /** Records of the last MAX_MINT_RECORDS minted ids, for mint-mismatch. */
        final TreeMap<Long, long[]> records = new TreeMap<>();
        /** Mint time of the ids minted in the last 10 minutes (≤ MAX_MINT_RECORDS): sorted id8 ‖ time8 records. */
        static final int RM = 16;
        byte[] recentMintAt = Recs.EMPTY;
        /** id -> {minted hash, conflicting hash} (≤ MAX_CONFLICTS). */
        final TreeMap<Long, String[]> conflicts = new TreeMap<>();

        // ---- entry layout ----------------------------------------------------------------------

        static int hashes(long[] e) {
            return (int) (e[E_META] & META_COUNT);
        }

        static boolean minted(long[] e) {
            return (e[E_META] & META_MINTED) != 0;
        }

        private static int maskAt(int i) {
            return E_HASHES + H_LEN * i + 4;
        }

        static long mask(long[] e, int i) {
            return e[maskAt(i)];
        }

        static long seen(long[] e) {
            long s = 0L;
            for (int i = 0; i < hashes(e); i++) {
                s |= mask(e, i);
            }
            return s;
        }

        static int find(long[] e, long[] w) {
            for (int i = 0; i < hashes(e); i++) {
                int o = E_HASHES + H_LEN * i;
                if (e[o] == w[0] && e[o + 1] == w[1] && e[o + 2] == w[2] && e[o + 3] == w[3]) {
                    return i;
                }
            }
            return -1;
        }

        static String hashHex(long[] e, int i) {
            byte[] b = new byte[32];
            int o = E_HASHES + H_LEN * i;
            for (int k = 0; k < 32; k++) {
                b[k] = (byte) (e[o + k / 8] >>> (56 - 8 * (k % 8)));
            }
            return Hex.of(b);
        }

        /** The four big-endian 64-bit words of a 32-byte hash. */
        static long[] words(byte[] h) {
            long[] w = new long[4];
            for (int k = 0; k < 32; k++) {
                w[k / 8] = (w[k / 8] << 8) | (h[k] & 0xffL);
            }
            return w;
        }

        private static long[] append(long[] e, long[] w, long mask) {
            int n = hashes(e);
            long[] x = Arrays.copyOf(e, e.length + H_LEN);
            int o = E_HASHES + H_LEN * n;
            System.arraycopy(w, 0, x, o, 4);
            x[o + 4] = mask;
            x[E_META] = (x[E_META] & ~META_COUNT) | (n + 1);
            return x;
        }

        private static long[] removeAt(long[] e, int i) {
            int n = hashes(e);
            long[] x = new long[e.length - H_LEN];
            int o = E_HASHES + H_LEN * i;
            System.arraycopy(e, 0, x, 0, o);
            System.arraycopy(e, o + H_LEN, x, o, e.length - o - H_LEN);
            x[E_META] = (x[E_META] & ~META_COUNT) | (n - 1);
            return x;
        }

        /** Moves hash i first, the others keep their order. */
        private static long[] toFront(long[] e, int i) {
            long[] x = e.clone();
            int o = E_HASHES + H_LEN * i;
            System.arraycopy(e, o, x, E_HASHES, H_LEN);
            System.arraycopy(e, E_HASHES, x, E_HASHES + H_LEN, H_LEN * i);
            return x;
        }

        // ---- counting --------------------------------------------------------------------------

        boolean isMinted(long id) {
            return id < mintedBelow || mintedAbove.contains(id);
        }

        /** An approval of a minted id counts for participation within 10 minutes of the mint (§5.7 step 1). */
        boolean recentlyMinted(long id, long now) {
            Long at = mintAt(id);
            return at != null && now - at <= MINT_PARTICIPATION_MS;
        }

        /** The approver slots of the minted hash of a minted id whose record is kept, else 0. */
        long mintedApprovers(long id) {
            long[] e = records.get(id);
            return e != null && minted(e) ? mask(e, 0) : 0L;
        }

        /** The mint time of a recently minted id, or null. */
        Long mintAt(long id) {
            int i = id < 0 ? -1 : Recs.find(recentMintAt, RM, u64(id), 8);
            return i < 0 ? null : Recs.getLong(recentMintAt, i * RM + 8);
        }

        int recentMintCount() {
            return recentMintAt.length / RM;
        }

        private static byte[] u64(long v) {
            byte[] b = new byte[8];
            Recs.putLong(b, 0, v);
            return b;
        }

        /**
         * Records slot's approval of d and counts it (§5.7). blockLimit is the attested
         * blockDepositLimit while blocked, -1 otherwise. Throws before any change.
         */
        MintResult approve(MintData d, int slot, long activeMask, int threshold, long now, long attestedNext,
                           long blockLimit) {
            long id = d.id;
            if (slot < 0 || slot > 63) {
                throw err("not relayer", "no relayer slot");
            }
            if (blockLimit >= 0 && id >= blockLimit) {
                throw err("blocked", "deposit id at or above the block limit " + blockLimit);
            }
            TreeMap<Long, long[]> where;
            long[] e;
            if (isMinted(id)) {
                where = records;
                e = records.get(id);
                if (e == null) {
                    return new MintResult("done", 0, 0L, null, false);
                }
            } else {
                if (id >= attestedNext + MINT_AHEAD) {
                    throw err("limit", "deposit id beyond the attested next id + " + MINT_AHEAD);
                }
                if (id >= mintedBelow + MINT_WINDOW) {
                    throw err("limit", "deposit id beyond the minted watermark + " + MINT_WINDOW);
                }
                where = pending;
                e = pending.get(id);
                if (e == null) {
                    e = new long[E_HASHES];
                    e[E_TIME] = now;
                }
            }
            long bit = 1L << slot;
            long marks = 0L;
            int i = find(e, d.words);
            if ((seen(e) & bit) == 0) {
                if (i >= 0) {
                    e[maskAt(i)] |= bit;
                } else if ((e[E_EVICTED] & bit) == 0) {
                    if (hashes(e) >= MAX_MINT_HASHES) {
                        e = evict(e, activeMask);
                    }
                    e = append(e, d.words, bit);
                    i = hashes(e) - 1;
                } else {
                    // an evicted approver only rejoins an existing hash: not recorded, no mark; it
                    // re-sends while getMint shows it evicted (README, relayer rule)
                    where.put(id, e);
                    return new MintResult("evicted", 0, 0L, null, false);
                }
                if (i > 0 && minted(e)) {
                    marks |= bit;                   // disagrees with the minted data
                }
            } else if (i < 0 || (mask(e, i) & bit) == 0) {
                marks |= bit;                       // a second hash: only the first counts (§5.7 step 2)
            }
            where.put(id, e);
            int count = i < 0 ? 0 : Long.bitCount(mask(e, i) & activeMask);
            if (minted(e)) {
                if (i == 0) {
                    return result("done", count, e, marks, null, false);
                }
                if (i > 0 && count >= threshold) {
                    boolean fresh = (e[E_META] & META_CONFLICT) == 0;
                    if (fresh) {
                        e[E_META] |= META_CONFLICT;
                        if (conflicts.size() >= MAX_CONFLICTS) {
                            conflicts.remove(conflicts.firstKey());
                        }
                        conflicts.put(id, new String[]{hashHex(e, 0), hashHex(e, i)});
                    }
                    return result("mismatch", count, e, marks, null, fresh);
                }
                return result("pending", count, e, marks, null, false);
            }
            if (count < threshold) {
                return result("pending", count, e, marks, null, false);
            }
            for (int j = 0; j < hashes(e); j++) {
                if (j != i) {
                    marks |= mask(e, j);            // approvers of other hashes (§5.7 step 4)
                }
            }
            e = toFront(e, i);
            e[E_META] |= META_MINTED;
            e[E_TIME] = now;
            e[E_EVICTED] = 0L;                      // after the mint any slot may record a dissenting hash
            pending.remove(id);
            records.put(id, e);
            if (records.size() > MAX_MINT_RECORDS) {
                records.remove(records.firstKey());
            }
            markMinted(id);
            byte[] k = u64(id);                     // ids ≥ 0: unsigned byte order = numeric order
            int at = Recs.find(recentMintAt, RM, k, 8);
            if (at < 0) {
                at = -at - 1;
                recentMintAt = Recs.insert(recentMintAt, RM, at, Recs.rec(RM, k));
            }
            Recs.putLong(recentMintAt, at * RM + 8, now);
            if (recentMintCount() > MAX_MINT_RECORDS) {
                recentMintAt = Recs.remove(recentMintAt, RM, 0);
            }
            return result("minted", count, e, marks, d, false);
        }

        private static MintResult result(String code, int count, long[] e, long marks, MintData minted,
                                         boolean newConflict) {
            long fresh = marks & ~e[E_ORPHANS];
            e[E_ORPHANS] |= fresh;
            return new MintResult(code, count, fresh, minted, newConflict);
        }

        /** Drops the hash with the fewest active approvers (ties: the newest), never the minted one. */
        private static long[] evict(long[] e, long activeMask) {
            int victim = -1;
            int fewest = Integer.MAX_VALUE;
            for (int j = minted(e) ? 1 : 0; j < hashes(e); j++) {
                int c = Long.bitCount(mask(e, j) & activeMask);
                if (c <= fewest) {
                    victim = j;
                    fewest = c;
                }
            }
            e[E_EVICTED] |= mask(e, victim);
            return removeAt(e, victim);
        }

        private void markMinted(long id) {
            if (id != mintedBelow) {
                mintedAbove.add(id);
                return;
            }
            mintedBelow++;
            while (mintedAbove.remove(mintedBelow)) {
                mintedBelow++;
            }
        }

        /**
         * Forgets everything a relayer slot did, before the slot is given to another relayer
         * (Decision 8; called by applyRelayer when it assigns the slot): its bit leaves every mask, the
         * evicted and orphan masks; a pending hash left without approvers is dropped, and a pending
         * entry left without hashes too.
         */
        void clearSlot(int slot) {
            long keep = ~(1L << slot);
            clearSlot(pending, keep, true);
            clearSlot(records, keep, false);
        }

        private static void clearSlot(TreeMap<Long, long[]> m, long keep, boolean dropEmpty) {
            Iterator<Map.Entry<Long, long[]>> it = m.entrySet().iterator();
            while (it.hasNext()) {
                Map.Entry<Long, long[]> me = it.next();
                long[] e = me.getValue();
                e[E_ORPHANS] &= keep;
                e[E_EVICTED] &= keep;
                for (int j = hashes(e) - 1; j >= 0; j--) {
                    e[maskAt(j)] &= keep;
                    if (dropEmpty && e[maskAt(j)] == 0) {
                        e = removeAt(e, j);
                    }
                }
                if (dropEmpty && hashes(e) == 0) {
                    it.remove();
                } else {
                    me.setValue(e);
                }
            }
        }

        /**
         * Lazy work: forgets mint times older than 10 minutes and drops pending entries whose
         * first approval is more than 30 days old (their approvers get no mark). At most budget
         * removals; returns how many were done.
         */
        int expire(long now, int budget) {
            int used = 0;
            int keep = 0;
            int n = recentMintCount();
            byte[] kept = new byte[recentMintAt.length];
            for (int i = 0; i < n; i++) {
                if (used < budget && now - Recs.getLong(recentMintAt, i * RM + 8) > MINT_PARTICIPATION_MS) {
                    used++;
                } else {
                    System.arraycopy(recentMintAt, i * RM, kept, keep * RM, RM);
                    keep++;
                }
            }
            if (keep < n) {
                recentMintAt = Arrays.copyOf(kept, keep * RM);
            }
            Iterator<Map.Entry<Long, long[]>> p = pending.entrySet().iterator();
            while (used < budget && p.hasNext()) {
                if (now - p.next().getValue()[E_TIME] > MINT_EXPIRY_MS) {
                    p.remove();
                    used++;
                }
            }
            return used;
        }

        /**
         * Where a slot's approval of an id stands: the index of the hash it is counted for (≥ 0),
         * SLOT_EVICTED (its approval was evicted: re-send), or SLOT_NONE (no approval recorded).
         */
        int slotState(long id, int slot) {
            long[] e = isMinted(id) ? records.get(id) : pending.get(id);
            if (e == null) {
                return SLOT_NONE;
            }
            long bit = 1L << slot;
            for (int j = 0; j < hashes(e); j++) {
                if ((mask(e, j) & bit) != 0) {
                    return j;
                }
            }
            return (e[E_EVICTED] & bit) != 0 ? SLOT_EVICTED : SLOT_NONE;
        }

        static final int SLOT_NONE = -2, SLOT_EVICTED = -1;

        static String slots(long mask) {
            StringBuilder b = new StringBuilder("[");
            for (int s = 0; s < 64; s++) {
                if ((mask & (1L << s)) != 0) {
                    if (b.length() > 1) {
                        b.append(',');
                    }
                    b.append(s);
                }
            }
            return b.append(']').toString();
        }

        /**
         * getMint (Decision 26, with the slots added for the relayer rule of the README):
         * {"id","status":"none|pending|minted|mismatch","hashes":[{"hash","count","slots"}],"evicted"}.
         * slots: the slots counted for that hash; evicted: the slots whose approval was evicted and
         * that are not counted for any hash now.
         */
        String json(long id, long activeMask) {
            boolean isMinted = isMinted(id);
            long[] e = isMinted ? records.get(id) : pending.get(id);
            boolean conflict = conflicts.containsKey(id) || (e != null && (e[E_META] & META_CONFLICT) != 0);
            String status = conflict ? "mismatch" : isMinted ? "minted" : e != null ? "pending" : "none";
            StringBuilder list = new StringBuilder("[");
            for (int j = 0; e != null && j < hashes(e); j++) {
                if (j > 0) {
                    list.append(',');
                }
                list.append(Json.obj().put("hash", hashHex(e, j))
                        .put("count", Long.bitCount(mask(e, j) & activeMask)).raw("slots", slots(mask(e, j))).end());
            }
            return Json.obj().put("id", id).put("status", status).raw("hashes", list.append(']').toString())
                    .raw("evicted", slots(e == null ? 0L : e[E_EVICTED] & ~seen(e))).end();
        }
    }

    // =============================================================================================
    // Withdrawals (§5.1, §5.2, §5.4 burnForEvm, §5.11 compaction)
    // =============================================================================================

    /** One withdrawal record: what relayers sign as Claim (§6.2) and what the getters show. */
    static final class WRecord implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        long id;
        int kind;                   // Eip712.KIND_EVM or KIND_MIGRATION
        String from;                // the Credits wallet that burnt
        String to;                  // Polygon recipient (kind 1: the new vault)
        String creditsTo;           // "" for kind 0
        String fallback;            // "" for kind 0
        BigDecimal amount;          // net csUSDC, scale 6 (the EVM amount in 10^-6 units)
        long time;
        byte[] hash;                // hashStruct(Claim)

        /** Decision 26: {"id","kind","from","to","creditsTo","fallback","amount","time","hash"}. */
        String json() {
            return Json.obj().put("id", id).put("kind", kind).put("from", from).put("to", to)
                    .put("creditsTo", creditsTo).put("fallback", fallback).put("amount", amount).put("time", time)
                    .put("hash", Hex.of(hash)).end();
        }
    }

    /**
     * Withdrawal records by sequential id. When KEEP = 2 x WITHDRAWAL_BUCKET records are kept, the
     * oldest WITHDRAWAL_BUCKET become one Merkle root (leaves = the claim hashes in id order;
     * buckets are always full, so the tree has depth DEPTH and no promoted leaf, Decision 13). So
     * between BUCKET and KEEP - 1 records are kept in full. Sizes derive from the constant (F12).
     * Every ROOT_FOLD bucket roots are folded into one fold root (Merkle over the bucket roots in
     * bucket order, depth FOLD_DEPTH, D24); at most MAX_ROOT_FOLDS folds, so at most
     * MAX_WITHDRAWALS withdrawals ever (`limit` beyond). Proof of withdrawal id: leaf (its claim
     * hash) → bucket root (DEPTH siblings, index id mod BUCKET) → fold root (FOLD_DEPTH siblings,
     * index bucket mod ROOT_FOLD) for a folded bucket; relayers keep the records and bucket roots.
     *
     * Records are stored packed (one byte[] per id, ids firstKept.. in order; D24 state budget):
     * kind(1) ‖ from32 ‖ to20 ‖ time(8) ‖ units(amount)(8), and for kind 1 ‖ creditsTo32 ‖
     * fallback20. The claim hash is not stored: it is hashClaim of the record's own fields, so get()
     * and compact() recompute it (add() checks that the caller's hash is that one). get() rebuilds a
     * WRecord. Bucket roots of the open fold and fold roots: one byte[] each, 32 bytes per root.
     */
    static final class Withdrawals implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int BUCKET = (int) WITHDRAWAL_BUCKET;
        static final int KEEP = 2 * BUCKET;
        static final int DEPTH = Long.numberOfTrailingZeros(WITHDRAWAL_BUCKET);

        static {
            if (WITHDRAWAL_BUCKET < 2 || WITHDRAWAL_BUCKET > (1L << 20) || Long.bitCount(WITHDRAWAL_BUCKET) != 1) {
                throw new IllegalStateException("state: WITHDRAWAL_BUCKET must be a power of two");
            }
        }

        private static final int O_FROM = 1, O_TO = 33, O_TIME = 53, O_AMOUNT = 61, LEN0 = 69,
                O_CREDITS_TO = 69, O_FALLBACK = 101, LEN1 = 121;

        /** Withdrawals ever recorded: a burn above it is refused (`limit`; ≈ 367 years at 500 a day). */
        static final long MAX_WITHDRAWALS = (long) MAX_ROOT_FOLDS * ROOT_FOLD * WITHDRAWAL_BUCKET;
        static final int FOLD_DEPTH = Integer.numberOfTrailingZeros(ROOT_FOLD);

        static {
            if (ROOT_FOLD < 2 || Integer.bitCount(ROOT_FOLD) != 1) {
                throw new IllegalStateException("state: ROOT_FOLD must be a power of two");
            }
        }

        final java.util.ArrayList<byte[]> recent = new java.util.ArrayList<>();   // ids firstKept + i; < KEEP
        /** Bucket roots of the open fold: buckets folds() x ROOT_FOLD.., 32 bytes each, < ROOT_FOLD. */
        byte[] roots = Recs.EMPTY;
        /** Fold roots: Merkle root of ROOT_FOLD consecutive bucket roots, 32 bytes each, ≤ MAX_ROOT_FOLDS. */
        byte[] folds = Recs.EMPTY;
        private long next;
        private long firstKept;

        long next() {
            return next;
        }

        long firstKept() {
            return firstKept;
        }

        /** Buckets compacted so far (folded or not). */
        int buckets() {
            return folds() * ROOT_FOLD + roots.length / 32;
        }

        int folds() {
            return folds.length / 32;
        }

        /** The root of fold f (buckets [f x ROOT_FOLD, (f + 1) x ROOT_FOLD)), or null. */
        byte[] foldRoot(long f) {
            return f < 0 || f >= folds() ? null : Recs.slice(folds, 32 * (int) f, 32);
        }

        int kept() {
            return recent.size();
        }

        /** The record, or null if compacted or not yet used. */
        WRecord get(long id) {
            if (id < firstKept || id >= next) {
                return null;
            }
            byte[] p = recent.get((int) (id - firstKept));
            WRecord r = new WRecord();
            r.id = id;
            r.kind = p[0];
            r.from = Base58.encode(Arrays.copyOfRange(p, O_FROM, O_FROM + 32));
            r.to = Hex.of(Arrays.copyOfRange(p, O_TO, O_TO + 20));
            long t = 0;
            for (int i = 0; i < 8; i++) {
                t = (t << 8) | (p[O_TIME + i] & 0xffL);
            }
            r.time = t;
            r.amount = Ledger.amount(Recs.getLong(p, O_AMOUNT));
            if (r.kind == Eip712.KIND_MIGRATION) {
                r.creditsTo = Base58.encode(Arrays.copyOfRange(p, O_CREDITS_TO, O_CREDITS_TO + 32));
                r.fallback = Hex.of(Arrays.copyOfRange(p, O_FALLBACK, O_FALLBACK + 20));
            } else {
                r.creditsTo = "";
                r.fallback = "";
            }
            r.hash = claimHash(id, p);
            return r;
        }

        /** hashStruct(Claim) of the packed record of id (§6.2). */
        private static byte[] claimHash(long id, byte[] p) {
            String to = Hex.of(Arrays.copyOfRange(p, O_TO, O_TO + 20));
            BigDecimal amount = Ledger.amount(Recs.getLong(p, O_AMOUNT));
            if (p[0] == Eip712.KIND_MIGRATION) {
                return Eip712.hashClaim(id, p[0], to, amount, Arrays.copyOfRange(p, O_CREDITS_TO, O_CREDITS_TO + 32),
                        Hex.of(Arrays.copyOfRange(p, O_FALLBACK, O_FALLBACK + 20)));
            }
            return Eip712.hashClaim(id, p[0], to, amount, null, null);
        }

        /**
         * The root of a compacted bucket (ids [bucket x BUCKET, (bucket + 1) x BUCKET)) while its fold
         * is open, else null (the fold root covers it).
         */
        byte[] root(long bucket) {
            long i = bucket - (long) folds() * ROOT_FOLD;      // folded buckets: their fold root only
            return i < 0 || bucket >= buckets() ? null : Recs.slice(roots, 32 * (int) i, 32);
        }

        /**
         * The true leaf (claim hash) of a compacted id, proven by merklePath (Decision 13 adapted to
         * D24): 0x + hex of trueLeaf(32) ‖ DEPTH siblings (bottom first, index id mod BUCKET) for a
         * bucket whose fold is open, verified against its bucket root; for a folded bucket followed
         * by FOLD_DEPTH siblings (index bucket mod ROOT_FOLD), verified against the fold root, i.e.
         * one path of DEPTH + FOLD_DEPTH siblings at index id mod (BUCKET x ROOT_FOLD). The length
         * must be exactly the one of the bucket's case. Anything that does not verify: `proof`.
         */
        byte[] provenLeaf(long id, String merklePath) {
            if (id < 0 || id >= firstKept) {
                throw err("proof", "withdrawal " + id + " is not compacted");
            }
            long bucket = id / BUCKET;
            boolean folded = bucket < (long) folds() * ROOT_FOLD;
            int depth = DEPTH + (folded ? FOLD_DEPTH : 0);
            byte[] p = Hex.bytes(merklePath, 32 * (1 + depth), "proof");
            byte[][] siblings = new byte[depth][];
            for (int d = 0; d < depth; d++) {
                siblings[d] = Arrays.copyOfRange(p, 32 * (1 + d), 32 * (2 + d));
            }
            byte[] leaf = Arrays.copyOf(p, 32);
            byte[] top = folded ? foldRoot(bucket / ROOT_FOLD) : root(bucket);
            long index = folded ? id % ((long) BUCKET * ROOT_FOLD) : id % BUCKET;
            if (top == null || !Merkle.verify(leaf, (int) index, siblings, top)) {
                throw err("proof", "merklePath does not verify for withdrawal " + id);
            }
            return leaf;
        }

        /** Up to min(count, MAX_LIST) kept records from id on; compacted ids are skipped. */
        java.util.List<WRecord> from(long id, int count) {
            java.util.List<WRecord> out = new java.util.ArrayList<>();
            int n = Math.min(count, MAX_LIST);
            for (long i = Math.max(id, firstKept); out.size() < n && i < next; i++) {
                out.add(get(i));
            }
            return out;
        }

        /**
         * Records the next withdrawal and returns its id; the KEEP-th kept record compacts a bucket.
         * from and creditsTo are canonical Credits addresses (creditsTo not all zero, Decision 28), to
         * and fallback checked Polygon addresses (kind 0: creditsTo and fallback ""); net positive
         * (`amount`), at most 6 decimals and below 2^63 units. The claim hash is never taken from the
         * caller: it is hashClaim of the stored fields with the id (get, compact; Task 17 ruling a).
         * Callers: burnForEvm (kind 0) and migrate (kind 1).
         */
        long add(int kind, String from, String to, String creditsTo, String fallback, BigDecimal net, long now) {
            if (next >= MAX_WITHDRAWALS) {
                throw err("limit", "at most " + MAX_WITHDRAWALS + " withdrawals");
            }
            if (net == null || net.signum() <= 0) {
                throw err("amount", "a withdrawal of nothing");
            }
            byte[] p = new byte[kind == Eip712.KIND_MIGRATION ? LEN1 : LEN0];
            p[0] = (byte) kind;
            put(p, O_FROM, canonical(from));
            put(p, O_TO, Addr.evm20(to));
            for (int i = 0; i < 8; i++) {
                p[O_TIME + i] = (byte) (now >>> (8 * (7 - i)));
            }
            BigInteger u = Amt.units(net);
            if (u.bitLength() > 63) {
                throw err("amount", "too large");
            }
            Recs.putLong(p, O_AMOUNT, u.longValue());
            if (kind == Eip712.KIND_MIGRATION) {
                byte[] ct = canonical(creditsTo);
                if (Addr.isZero(ct)) {
                    throw err("address", "creditsTo is all zero (Decision 28)");
                }
                put(p, O_CREDITS_TO, ct);
                put(p, O_FALLBACK, Addr.evm20(fallback));
            } else if (kind != Eip712.KIND_EVM || !"".equals(creditsTo) || !"".equals(fallback)) {
                throw err("address", "a kind-0 withdrawal has no creditsTo or fallback");
            }
            recent.add(p);
            long id = next++;
            if (recent.size() >= KEEP) {
                compact();
            }
            return id;
        }

        private static void put(byte[] p, int off, byte[] v) {
            System.arraycopy(v, 0, p, off, v.length);
        }

        /** The 32-byte key of a Credits address that re-encodes to the same text. */
        private static byte[] canonical(String s) {
            Addr.credits(s);
            return Addr.key(s);
        }

        /** The oldest BUCKET records become one root (work: BUCKET claim hashes, BUCKET - 1 tree hashes). */
        private void compact() {
            java.util.List<byte[]> leaves = new java.util.ArrayList<>(BUCKET);
            for (int i = 0; i < BUCKET; i++) {
                leaves.add(claimHash(firstKept + i, recent.get(i)));
            }
            byte[] x = Arrays.copyOf(roots, roots.length + 32);
            System.arraycopy(Merkle.root(leaves), 0, x, roots.length, 32);
            roots = x;
            recent.subList(0, BUCKET).clear();
            firstKept += BUCKET;
            if (roots.length / 32 == ROOT_FOLD) {
                fold();
            }
        }

        /** The ROOT_FOLD bucket roots of the open fold become one fold root (ROOT_FOLD − 1 hashes). */
        private void fold() {
            java.util.List<byte[]> leaves = new java.util.ArrayList<>(ROOT_FOLD);
            for (int i = 0; i < ROOT_FOLD; i++) {
                leaves.add(Recs.slice(roots, 32 * i, 32));
            }
            byte[] x = Arrays.copyOf(folds, folds.length + 32);
            System.arraycopy(Merkle.root(leaves), 0, x, folds.length, 32);
            folds = x;
            roots = Recs.EMPTY;
        }

        /**
         * The bridge fee of a mint or a burn: none while blocked (fix round 1: nothing enters the fund
         * after the block, so the single fund distribution of closeEpoch leaves nothing stranded).
         */
        static BigDecimal fee(Params p, Life life) {
            return life.blocked ? Amt.ZERO : p.bridgeFee;
        }

        /**
         * The burnForEvm rules of §5.4 and §5.12 apart from the balance: returns the net amount.
         * amount ≥ minWithdrawal; net = amount − bridgeFee ≤ vaultView.dailyCap (a larger
         * withdrawal is split, so one claim never waits for the vault's queue); while paused only
         * net < DELAY_THRESHOLD and nothing in a full pause; evmAddress valid, not zero, not the
         * vault, not the USDC token (Decision 28: the vault refuses those claims for ever).
         */
        static BigDecimal burnNet(BigDecimal amount, String evmAddress, Params p, PauseState pause, Life life,
                                  long now) {
            if (life.link == null || life.vaultView == null || life.vaultView.dailyCap == null) {
                throw err("state", "the vault is not linked");
            }
            if (pause.full(now)) {
                throw err("paused", "no withdrawal during a full pause");
            }
            BigDecimal a = Amt.usdc(amount);
            if (a.compareTo(p.minWithdrawal) < 0) {
                throw err("amount", "below the minimum withdrawal " + p.minWithdrawal.toPlainString());
            }
            BigDecimal net = a.subtract(fee(p, life));
            if (net.signum() <= 0) {
                throw err("amount", "nothing left after the bridge fee");
            }
            if (net.compareTo(life.vaultView.dailyCap) > 0) {
                throw err("cap", "net " + net.toPlainString() + " above the daily cap "
                        + life.vaultView.dailyCap.toPlainString() + ": split the withdrawal");
            }
            if (pause.on && net.compareTo(DELAY_THRESHOLD) >= 0) {
                throw err("paused", "while paused only net amounts below " + DELAY_THRESHOLD.toPlainString());
            }
            String to = Addr.evm(evmAddress);
            if (to.equals(life.link.vault)) {
                throw err("address", "the vault itself");
            }
            if (to.equals(USDC_TOKEN)) {
                throw err("address", "the USDC token");
            }
            return net;
        }
    }

    // =============================================================================================
    // Registry: relayers, signer keys, signer sets (§5.1, §5.3, Decisions 8 and 14)
    // =============================================================================================

    /** A relayer record (§5.3), applicants included. Times in ms; 0 = not set. */
    static final class Relayer implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final String[] STATUS = {"Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected",
            "Cancelled"};

        long id;
        String nodeWallet;
        String evmWallet;
        String evmSigner;           // current key; every key stays in Registry.signerHistory (M1)
        String csReturn;
        long bindNonce;             // the nonce the next Bind or Leave signs; grows at each (§4.1)
        String signatureUrl;
        String nodeApi;
        int status;
        boolean founder;            // admitted in Bootstrap by activateBootstrap
        String founderKey;          // its signer key in set 0: a founder is one only while it holds it (Decision 14)
        BigDecimal bondCs;
        long appliedAt;
        long activatedAt;
        long activeSince;           // start of the current Active run (activation or return to Active; Task 15)
        long exitAt;
        long removedFromVaultAt;
        long exitNonce = -1L;       // nonce of the first set recorded without it (Decision 14); -1 = none
        long conditionsOkSince;
        long conditionsFailSince;
        long voteEnd;               // in Normal: appliedAt + 14 days (or the start of Normal), moved by paused time
        long passedAt;              // when the community vote passed (0 = not yet; D19, finding 6)
        long voteStart;             // start of the vote: appliedAt in Normal, the start of Normal for Bootstrap applicants
        byte[] voted;               // 1,024-bit bitmap of the voter slots that voted (finding 10); null = none yet
        long votedRelayerMask;      // relayer slots that voted: as Active relayers, or as voters holding a slot
        long yesRelayerMask;        // relayer slots that voted yes as Active relayers (count while Active, D19)
        int votesYesVoters;         // yes votes of voters: stay counted when the voter loses eligibility (D18)
        int votesYesRelayers;       // yes votes cast by Active relayers
        int votesNo;                // no votes (shown; the rule counts yes only, D19)
        String version;             // last version used
        String firstVersion;        // version declared in applyRelayer (Decision 15)
        long slashedAt;
        String appealHash;          // the appeal evidence hash, 0x + 64 hex (D4); null = none
        long appealAt;              // when it appealed (0 = none): the record is kept to appealAt + 90 days (Task 18)
        BigDecimal reserveCs;       // its slashed bond still in the slash reserve (null = never slashed; §8.8)
        BigDecimal proverShare;     // of reserveCs, earmarked for the prover (10 %, paid by a 2/3 vote)
        String prover;              // the wallet that proved the false signature
        boolean proverProposal;     // the automatic pay-prover proposal was created (N10; Gov, Task 16)
        int slot = -1;              // 0-63 while it holds one (Decision 8)
        long pausesMs;              // Σ of the pauses it started
        long lastPauseAt;
        long noPauseUntil;
        int inactiveReasons;        // IR_* bits
        long inactiveSince;
        long divergentSince;
        long excessReleaseAt;
        long[] orphanTimes = new long[0];     // the last MAX_ORPHANS + 1 orphan marks (times), oldest first
        int divergenceBits;         // bit i: a divergence mark in digest period divergencePeriod - i (24 bits)
        long divergencePeriod;      // the digest period of bit 0 of divergenceBits
        int condFailDays;           // days decided false in the current fail run (§8.6: 30 → Inactive)
        long unfoundedUntil;        // Inactive until then after an unfounded pause (§8.9; set by Task 14)
        long rejectedAt;
        boolean leftInAwaiting;
        int keys;                   // signer keys this record registered (≤ MAX_KEYS_PER_RELAYER)
        long condAcceptedDay = -1L; // last UTC day whose conditions were accepted all true or one false (§5.3)
        int conditionDivergences;   // pairs of consecutive days it differed on one condition value: rewards only (Task 15)
        boolean inSignerSet;        // a member of the last recorded signer set

        /** Orphan marks of the last 7 days at now (§7.7). */
        int orphans(long now) {
            int n = 0;
            for (long t : orphanTimes) {
                if (now - t < Status.ORPHAN_WINDOW_MS) {
                    n++;
                }
            }
            return n;
        }

        /** One orphan mark at now; only the last MAX_ORPHANS + 1 are kept (enough for the rule). */
        void addOrphan(long now) {
            int keep = Math.min(orphanTimes.length, Status.MAX_ORPHANS);
            long[] x = new long[keep + 1];
            System.arraycopy(orphanTimes, orphanTimes.length - keep, x, 0, keep);
            x[keep] = now;
            orphanTimes = x;
        }

        /**
         * Decision 14 and requirement d of Task 9: a founder is one only while it holds its set-0
         * signer key (the vault's rule) and is Active or Inactive (an Exiting or terminal record is
         * none).
         */
        boolean isFounder() {
            return founder && founderKey != null && founderKey.equals(evmSigner)
                    && (status == RS_ACTIVE || status == RS_INACTIVE);
        }

        /** Divergence marks of the last DIVERGENCE_PERIODS digest periods up to period (§7.7). */
        int divergences(long period) {
            long shift = period - divergencePeriod;
            if (shift >= Status.DIVERGENCE_PERIODS) {
                return 0;
            }
            int bits = shift <= 0 ? divergenceBits : divergenceBits << shift;
            return Integer.bitCount(bits & Status.DIVERGENCE_MASK);
        }

        /** A divergence mark for digest period; a period older than the window changes nothing. */
        void addDivergence(long period) {
            if (period > divergencePeriod) {
                long shift = period - divergencePeriod;
                divergenceBits = shift >= Status.DIVERGENCE_PERIODS ? 0
                        : (divergenceBits << shift) & Status.DIVERGENCE_MASK;
                divergencePeriod = period;
            }
            long back = divergencePeriod - period;
            if (back < Status.DIVERGENCE_PERIODS) {
                divergenceBits |= 1 << back;
            }
        }

        /** getRelayer (Decision 26); orphans and divergences in their windows at now. */
        String json(long now) {
            return Json.obj().put("id", id).put("nodeWallet", nodeWallet).put("evmWallet", evmWallet)
                    .put("evmSigner", evmSigner).put("csReturn", csReturn).put("signatureUrl", signatureUrl)
                    .put("nodeApi", nodeApi).put("status", STATUS[status]).put("founder", isFounder()).put("slot", slot)
                    .put("appliedAt", appliedAt).put("bondCs", bondCs).put("bindNonce", bindNonce)
                    .put("orphans", orphans(now)).put("divergences", divergences(now / HOUR_MS))
                    .put("inactiveReasons", inactiveReasons).put("version", version).end();
        }
    }

    /**
     * One signer key ever registered (M1): its relayer and when it was in use (until MAX_VALUE =
     * still). A view: Registry keeps the history packed (Registry.SH).
     */
    static final class SignerUse {
        final long relayerId;
        final long from;
        final long until;

        SignerUse(long relayerId, long from, long until) {
            this.relayerId = relayerId;
            this.from = from;
            this.until = until;
        }
    }

    /**
     * A vault signer set (§6.2 SignerSet) with the parallel node wallets (base58, F3) and its hash.
     * A view built by Registry.set/current from the packed SetRec and the member pool.
     */
    static final class SignerSetRecord {
        long nonce;
        String[] signers;           // ascending by (lowercase) address
        String[] nodeWallets;
        String[] evmWallets;
        String[] foundersToAdd;     // always empty (Decision 14)
        boolean freeze;             // false for set 0 only
        byte[] hash;                // hashStruct(SignerSet)
        long recordedAt;

        /** getSignerSet (Decision 26). */
        String json() {
            return Json.obj().put("nonce", nonce).raw("signers", Json.strings(signers))
                    .raw("nodeWallets", Json.strings(nodeWallets)).raw("evmWallets", Json.strings(evmWallets))
                    .raw("foundersToAdd", Json.strings(foundersToAdd)).put("freezeFounders", freeze)
                    .put("hash", Hex.of(hash)).put("recordedAt", recordedAt).end();
        }
    }

    /**
     * The slash reserve of one slashed relayer (§5.1 reserveByRelayer, D4): a view of its record.
     */
    static final class Reserve {
        long relayerId;
        BigDecimal amount;          // CS of its bond in the reserve
        BigDecimal proverShare;     // earmarked for the prover
        String prover;
        long slashedAt;
        String appealHash;          // null = no appeal
        boolean proverProposal;

        /** getReserve: {"relayerId","amount","proverShare","prover","slashedAt","appealHash","proverProposal"}. */
        String json() {
            return Json.obj().put("relayerId", relayerId).put("amount", amount).put("proverShare", proverShare)
                    .put("prover", prover).put("slashedAt", slashedAt).put("appealHash", appealHash == null ? "" : appealHash)
                    .put("proverProposal", proverProposal).end();
        }
    }

    /**
     * A recorded signer set as stored (D24): its members are 2-byte indexes into the Registry
     * member pool (signer ‖ node wallet ‖ Polygon wallet), in signer order.
     */
    static final class SetRec implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        long nonce;
        boolean freeze;
        byte[] hash;
        long recordedAt;
        byte[] members;             // 2 bytes per member: pool slot, big-endian

        int size() {
            return members.length / 2;
        }

        int slot(int i) {
            return ((members[2 * i] & 0xff) << 8) | (members[2 * i + 1] & 0xff);
        }
    }

    /**
     * The relayers by id with their indexes, the signer keys ever registered and the signer sets.
     * Records leave only by compact() (Cancelled and Exited at once, Rejected at withdrawBond or 30
     * days after the rejection, Slashed 30 days after the slash once no reserve proposal concerns
     * them: Lazy.compactRelayers, Task 18), which frees the node wallet, the Polygon wallet and the
     * slot but never the signer key (M1). At most MAX_RELAYERS records are kept (Rejected included).
     * Masks and counts are computed from the statuses on every call, so they cannot drift.
     */
    static final class Registry implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        final TreeMap<Long, Relayer> relayers = new TreeMap<>();
        final TreeMap<String, Long> byNode = new TreeMap<>();
        final TreeMap<String, Long> byEvmWallet = new TreeMap<>();
        /**
         * Signer keys ever registered (M1), sorted SH-byte records (D24): signer20 ‖ relayer id
         * (int: ids < MAX_SIGNER_HISTORY, every record registers a key) ‖ from ‖ until (MAX_VALUE =
         * still in use).
         */
        static final int SH = 40;
        byte[] signerHistory = Recs.EMPTY;
        /**
         * Node wallet of a compacted record → its bindNonce then: a reapplication signs from there,
         * so no Bind or Leave signed for the old record passes again (a Leave names no signer). At
         * most one entry per signer key in signerHistory (every compacted record registered one),
         * so it is bounded by MAX_SIGNER_HISTORY; the entry is dropped when the wallet reapplies.
         * Sorted NF-byte records: node32 ‖ nonce.
         */
        static final int NF = 40;
        byte[] nonceFloor = Recs.EMPTY;
        /** The last MAX_SIGNER_SETS sets; their members index the pool. */
        final java.util.ArrayList<SetRec> sets = new java.util.ArrayList<>();
        /** Member pool: PM-byte slots signer20 ‖ node32 ‖ evm20; poolRefs = kept sets using a slot (0 = free). */
        static final int PM = 72;
        byte[] pool = Recs.EMPTY;
        int[] poolRefs = new int[0];
        /** Hashes of older sets, 32 bytes each, nonces olderFirst.. (at most MAX_OLD_SET_HASHES). */
        byte[] olderSetHashes = Recs.EMPTY;
        long olderFirst;
        long nextId;
        /** Confiscated CS in all (§8.8, D4): used only by a two-thirds vote (Task 16). */
        BigDecimal slashReserveCs = Amt.ZERO;
        /**
         * Of slashReserveCs, the part left by compacted Slashed records (Task 18 fix round 1): no record
         * id; only a two-thirds `reserve` proposal with key `pool` (reimburse) spends it.
         */
        BigDecimal pooledReserveCs = Amt.ZERO;

        // ---- signer history and nonce floors (packed) ------------------------------------------

        private int signerIndex(String evmSigner) {
            return Recs.find(signerHistory, SH, Hex.bytes(evmSigner, 20, "address"), 20);
        }

        /** True when the key was ever registered (M1). */
        boolean hasSigner(String evmSigner) {
            return signerIndex(evmSigner) >= 0;
        }

        int signerCount() {
            return signerHistory.length / SH;
        }

        /** The use of a registered key, or null. */
        SignerUse signerUse(String evmSigner) {
            int i = signerIndex(evmSigner);
            if (i < 0) {
                return null;
            }
            int o = i * SH;
            return new SignerUse(Recs.getInt(signerHistory, o + 20), Recs.getLong(signerHistory, o + 24),
                    Recs.getLong(signerHistory, o + 32));
        }

        private void addSigner(String evmSigner, long relayerId, long now) {
            byte[] k = Hex.bytes(evmSigner, 20, "address");
            int i = Recs.find(signerHistory, SH, k, 20);
            if (i >= 0 || relayerId < 0 || relayerId > Integer.MAX_VALUE) {
                throw err("state", "signer history");
            }
            byte[] r = Recs.rec(SH, k);
            Recs.putInt(r, 20, (int) relayerId);
            Recs.putLong(r, 24, now);
            Recs.putLong(r, 32, Long.MAX_VALUE);
            signerHistory = Recs.insert(signerHistory, SH, -i - 1, r);
        }

        /** Ends the use of a key still in use. */
        private void endSigner(String evmSigner, long now) {
            int i = signerIndex(evmSigner);
            if (i >= 0 && Recs.getLong(signerHistory, i * SH + 32) == Long.MAX_VALUE) {
                Recs.putLong(signerHistory, i * SH + 32, now);
            }
        }

        /** The nonce floor a compacted record left for this node wallet, or null. */
        Long nonceFloor(String node) {
            byte[] k = Addr.keyOrNull(node);
            int i = k == null ? -1 : Recs.find(nonceFloor, NF, k, 32);
            return i < 0 ? null : Recs.getLong(nonceFloor, i * NF + 32);
        }

        private void putNonceFloor(String node, long nonce) {
            byte[] k = Addr.key(node);
            int i = Recs.find(nonceFloor, NF, k, 32);
            if (i < 0) {
                i = -i - 1;
                nonceFloor = Recs.insert(nonceFloor, NF, i, Recs.rec(NF, k));
            }
            Recs.putLong(nonceFloor, i * NF + 32, nonce);
        }

        private void removeNonceFloor(String node) {
            byte[] k = Addr.keyOrNull(node);
            int i = k == null ? -1 : Recs.find(nonceFloor, NF, k, 32);
            if (i >= 0) {
                nonceFloor = Recs.remove(nonceFloor, NF, i);
            }
        }

        int nonceFloorCount() {
            return nonceFloor.length / NF;
        }

        int olderSetHashCount() {
            return olderSetHashes.length / 32;
        }

        /** The hash of set olderFirst + i, as 0x hex. */
        String olderSetHash(int i) {
            return Hex.of(Recs.slice(olderSetHashes, 32 * i, 32));
        }

        /** T = max(2, min(floor(N/2) + 1, 7)). */
        static int threshold(int n) {
            return Math.max(2, Math.min(n / 2 + 1, 7));
        }

        /** U = max(T, ceil(2N/3)). */
        static int unpauseThreshold(int n) {
            return Math.max(threshold(n), twoThirds(n));
        }

        /** ceil(2N/3). */
        static int twoThirds(int n) {
            return (2 * n + 2) / 3;
        }

        /** Not Exited, Cancelled or Rejected: counts for the 64 records and holds a slot (§5.1). */
        static boolean nonTerminal(int status) {
            return status != RS_EXITED && status != RS_CANCELLED && status != RS_REJECTED;
        }

        int activeCount() {
            return Long.bitCount(activeMask());
        }

        long activeMask() {
            return mask(RS_ACTIVE);
        }

        /** Slots of the relayers Inactive for participation alone (Task 15 fix round 1). */
        long participationOnlyMask() {
            long m = 0L;
            for (Relayer r : relayers.values()) {
                if (r.status == RS_INACTIVE && r.inactiveReasons == IR_PARTICIPATION && r.slot >= 0) {
                    m |= 1L << r.slot;
                }
            }
            return m;
        }

        /** The slots of the relayers in a status. */
        long mask(int status) {
            long m = 0L;
            for (Relayer r : relayers.values()) {
                if (r.status == status && r.slot >= 0) {
                    m |= 1L << r.slot;
                }
            }
            return m;
        }

        int count(int status) {
            int n = 0;
            for (Relayer r : relayers.values()) {
                if (r.status == status) {
                    n++;
                }
            }
            return n;
        }

        Relayer byId(long id) {
            return relayers.get(id);
        }

        Relayer byNodeWallet(String w) {
            Long id = w == null ? null : byNode.get(w);
            return id == null ? null : relayers.get(id);
        }

        /** The records by slot (null where free), for loops over masks. */
        Relayer[] slotTable() {
            Relayer[] t = new Relayer[MAX_RELAYERS];
            for (Relayer r : relayers.values()) {
                if (r.slot >= 0) {
                    t[r.slot] = r;
                }
            }
            return t;
        }

        Relayer bySlot(int slot) {
            for (Relayer r : relayers.values()) {
                if (r.slot == slot) {
                    return r;
                }
            }
            return null;
        }

        /** The lowest slot no record holds. */
        int freeSlot() {
            long used = 0L;
            for (Relayer r : relayers.values()) {
                if (r.slot >= 0) {
                    used |= 1L << r.slot;
                }
            }
            if (used == -1L) {
                throw err("limit", "all " + MAX_RELAYERS + " relayer slots are taken");
            }
            return Long.numberOfTrailingZeros(~used);
        }

        /** A signer key that may be registered now for a relayer with this Polygon wallet. */
        private void checkSigner(String evmSigner, String evmWallet) {
            Addr.evm(evmSigner);
            if (evmSigner.equals(evmWallet)) {
                throw err("address", "evmSigner must differ from evmWallet");
            }
            if (hasSigner(evmSigner)) {
                throw err("address", "signer key registered before (M1)");
            }
            if (byEvmWallet.containsKey(evmSigner)) {
                throw err("address", "signer key is a relayer's evmWallet");
            }
            if (signerCount() >= MAX_SIGNER_HISTORY) {
                throw err("limit", "at most " + MAX_SIGNER_HISTORY + " signer keys");
            }
        }

        /** Every rule of add that does not need the signatures; changes nothing. */
        void checkNew(String node, String evmWallet, String evmSigner) {
            if (byNode.containsKey(node)) {
                throw err("state", "already a relayer");
            }
            Addr.evm(evmWallet);
            if (byEvmWallet.containsKey(evmWallet)) {
                throw err("address", "evmWallet bound to another relayer");
            }
            if (hasSigner(evmWallet)) {
                throw err("address", "evmWallet is a registered signer key");
            }
            checkSigner(evmSigner, evmWallet);
            if (count(RS_APPLIED) >= MAX_APPLIED) {
                throw err("limit", "at most " + MAX_APPLIED + " applications at a time");
            }
            // Task 18: every kept record counts, Rejected ones too (they hold a bond and no slot until
            // withdrawBond or the lazy compaction), so the map holds at most MAX_RELAYERS records
            if (relayers.size() >= MAX_RELAYERS) {
                throw err("limit", "at most " + MAX_RELAYERS + " relayer records (Rejected ones until compacted)");
            }
            freeSlot();
        }

        /** The Bind nonce an application of this node wallet signs: 0, or what its compacted records used. */
        long applyNonce(String node) {
            Long f = nonceFloor(node);
            return f == null ? 0L : f;
        }

        /** A new Applied record with the lowest free slot; it signed applyNonce(node), so bindNonce is one more. */
        Relayer add(String node, String evmWallet, String evmSigner, String csReturn, String url, String api,
                    String version, BigDecimal bond, long now) {
            checkNew(node, evmWallet, evmSigner);
            Relayer r = new Relayer();
            r.id = nextId++;
            r.nodeWallet = node;
            r.evmWallet = evmWallet;
            r.evmSigner = evmSigner;
            r.csReturn = csReturn;
            r.bindNonce = applyNonce(node) + 1;
            r.signatureUrl = url;
            r.nodeApi = api;
            r.status = RS_APPLIED;
            r.bondCs = bond;
            r.appliedAt = now;
            r.version = version;
            r.firstVersion = version;
            r.slot = freeSlot();
            r.keys = 1;
            relayers.put(r.id, r);
            byNode.put(node, r.id);
            removeNonceFloor(node);
            byEvmWallet.put(evmWallet, r.id);
            addSigner(evmSigner, r.id, now);
            return r;
        }

        /**
         * The rules of rotate; changes nothing. Active or Inactive only (an applicant is in no set and
         * may cancel and reapply). In the current set, the set carrying the new key must be
         * recordable: with fewer than 2 members the vault would keep the old key (F5).
         */
        void checkRotate(Relayer r, String evmSigner, long now) {
            if (r.status != RS_ACTIVE && r.status != RS_INACTIVE) {
                throw err("state", "status " + Relayer.STATUS[r.status]);
            }
            if (inCurrent(r) && memberCount(now) < 2) {
                throw err("state", "no signer set of 2 members can carry the new key");
            }
            checkSigner(evmSigner, r.evmWallet);
            if (r.keys >= MAX_KEYS_PER_RELAYER) {
                throw err("limit", "at most " + MAX_KEYS_PER_RELAYER + " signer keys per relayer");
            }
        }

        /** Replaces the signer key; the old one stays in signerHistory with its end time. */
        void rotate(Relayer r, String evmSigner, long now) {
            checkRotate(r, evmSigner, now);
            endSigner(r.evmSigner, now);
            addSigner(evmSigner, r.id, now);
            r.evmSigner = evmSigner;
            r.keys++;
        }

        /**
         * Removes a terminal record (Exited, Cancelled, Rejected) or a Slashed one (Task 18, N10: the
         * caller checks the 30 days and the reserve proposals), always without bond: node wallet,
         * Polygon wallet and slot become free; the key stays (M1) and the node wallet's bindNonce
         * stays as its nonce floor, so no Bind or Leave signed for the record passes again. The
         * reserve left by a Slashed record moves to pooledReserveCs, part of slashReserveCs (§10 I4
         * unchanged; fix round 1).
         */
        void compact(Relayer r, long now) {
            if ((nonTerminal(r.status) && r.status != RS_SLASHED) || r.bondCs.signum() != 0) {
                throw err("state", "only a terminal or slashed record without bond is compacted");
            }
            if (r.reserveCs != null && r.reserveCs.signum() > 0) {
                pooledReserveCs = pooledReserveCs.add(r.reserveCs);    // nothing stranded: the pool (fix round 1)
                r.reserveCs = Amt.ZERO;
                r.proverShare = Amt.ZERO;
            }
            putNonceFloor(r.nodeWallet, r.bindNonce);
            endSigner(r.evmSigner, now);
            byNode.remove(r.nodeWallet);
            byEvmWallet.remove(r.evmWallet);
            relayers.remove(r.id);
        }

        /** In the signer set: Active, or Inactive for divergence alone for less than 7 days (Decision 14). */
        boolean isMember(Relayer r, long now) {
            if (r.status == RS_ACTIVE) {
                return true;
            }
            return r.status == RS_INACTIVE && r.inactiveReasons == IR_DIVERGENCE
                    && now < r.divergentSince + DIVERGENT_MEMBER_MS;
        }

        int memberCount(long now) {
            int n = 0;
            for (Relayer r : relayers.values()) {
                if (isMember(r, now)) {
                    n++;
                }
            }
            return n;
        }

        /** F5: a voluntary leave that would take the signer set below 2 members is refused. */
        void checkVoluntaryLeave(Relayer r, long now) {
            if (isMember(r, now) && memberCount(now) - 1 < 2) {
                throw err("state", "the signer set would fall below 2 members");
            }
        }

        /** The latest set as a view, or null. */
        SignerSetRecord current() {
            return sets.isEmpty() ? null : view(sets.get(sets.size() - 1));
        }

        /** The nonce of the latest set, or -1. */
        long currentNonce() {
            return sets.isEmpty() ? -1L : sets.get(sets.size() - 1).nonce;
        }

        int setCount() {
            return sets.size();
        }

        /** The set with this nonce while kept in full (a view), else null. */
        SignerSetRecord set(long nonce) {
            if (sets.isEmpty()) {
                return null;
            }
            long i = nonce - sets.get(0).nonce;
            return i < 0 || i >= sets.size() ? null : view(sets.get((int) i));
        }

        private SignerSetRecord view(SetRec r) {
            int n = r.size();
            SignerSetRecord s = new SignerSetRecord();
            s.nonce = r.nonce;
            s.signers = new String[n];
            s.nodeWallets = new String[n];
            s.evmWallets = new String[n];
            for (int i = 0; i < n; i++) {
                int o = r.slot(i) * PM;
                s.signers[i] = Hex.of(Recs.slice(pool, o, 20));
                s.nodeWallets[i] = Base58.encode(Recs.slice(pool, o + 20, 32));
                s.evmWallets[i] = Hex.of(Recs.slice(pool, o + 52, 20));
            }
            s.foundersToAdd = new String[0];
            s.freeze = r.freeze;
            s.hash = r.hash.clone();
            s.recordedAt = r.recordedAt;
            return s;
        }

        long nextSetNonce() {
            return sets.isEmpty() ? olderFirst + olderSetHashCount() : sets.get(sets.size() - 1).nonce + 1;
        }

        /** True when the relayer's node wallet is in the current set. */
        boolean inCurrent(Relayer r) {
            if (sets.isEmpty()) {
                return false;
            }
            SetRec c = sets.get(sets.size() - 1);
            byte[] k = Addr.credits(r.nodeWallet);
            for (int i = 0; i < c.size(); i++) {
                if (Recs.cmp(pool, c.slot(i) * PM + 20, k, 32) == 0) {
                    return true;
                }
            }
            return false;
        }

        /** The pool slot of this member (signer ‖ node ‖ evm), reused or taken (lowest free slot, else appended). */
        private int poolSlot(byte[] m) {
            int free = -1;
            for (int i = 0; i < poolRefs.length; i++) {
                if (poolRefs[i] > 0 && Recs.cmp(pool, i * PM, m, PM) == 0) {
                    return i;
                }
                if (poolRefs[i] == 0 && free < 0) {
                    free = i;
                }
            }
            if (free >= 0) {
                System.arraycopy(m, 0, pool, free * PM, PM);
                return free;
            }
            if (poolRefs.length >= 0xffff) {
                throw err("limit", "signer set member pool");
            }
            pool = Recs.insert(pool, PM, poolRefs.length, m);
            poolRefs = Arrays.copyOf(poolRefs, poolRefs.length + 1);
            return poolRefs.length - 1;
        }

        /**
         * Records the next signer set from the members, sorted by signer address (Decision 14), and
         * returns it; with fewer than 2 members records nothing and returns null (F5), so the last
         * set stays current. A relayer of the previous recorded set that is no member gets this
         * nonce as exitNonce; a member's exitNonce is cleared.
         */
        SignerSetRecord recordSignerSet(long now) {
            TreeMap<String, Relayer> members = new TreeMap<>();
            for (Relayer r : relayers.values()) {
                if (isMember(r, now)) {
                    members.put(r.evmSigner, r);
                }
            }
            if (members.size() < 2) {
                return null;
            }
            int n = members.size();
            SignerSetRecord s = new SignerSetRecord();
            s.nonce = nextSetNonce();
            s.signers = new String[n];
            s.nodeWallets = new String[n];
            s.evmWallets = new String[n];
            s.foundersToAdd = new String[0];
            s.freeze = s.nonce != 0;
            s.recordedAt = now;
            byte[][] nw = new byte[n][];
            int i = 0;
            for (Relayer r : members.values()) {
                s.signers[i] = r.evmSigner;
                s.nodeWallets[i] = r.nodeWallet;
                s.evmWallets[i] = r.evmWallet;
                nw[i] = Addr.credits(r.nodeWallet);
                i++;
            }
            s.hash = Eip712.hashSignerSet(s.nonce, s.signers, nw, s.evmWallets, s.foundersToAdd, s.freeze);
            SetRec rec = new SetRec();
            rec.nonce = s.nonce;
            rec.freeze = s.freeze;
            rec.hash = s.hash.clone();
            rec.recordedAt = now;
            rec.members = new byte[2 * n];
            for (i = 0; i < n; i++) {
                byte[] m = new byte[PM];
                System.arraycopy(Hex.bytes(s.signers[i], 20, "address"), 0, m, 0, 20);
                System.arraycopy(nw[i], 0, m, 20, 32);
                System.arraycopy(Hex.bytes(s.evmWallets[i], 20, "address"), 0, m, 52, 20);
                int slot = poolSlot(m);
                poolRefs[slot]++;
                rec.members[2 * i] = (byte) (slot >>> 8);
                rec.members[2 * i + 1] = (byte) slot;
            }
            for (Relayer r : relayers.values()) {
                if (members.get(r.evmSigner) == r) {
                    r.inSignerSet = true;
                    r.exitNonce = -1L;
                    r.removedFromVaultAt = 0L;  // back in a set: a removal seen before is void (C2)
                } else if (r.inSignerSet) {
                    r.inSignerSet = false;
                    r.exitNonce = s.nonce;
                }
            }
            sets.add(rec);
            if (sets.size() > MAX_SIGNER_SETS) {
                SetRec old = sets.remove(0);
                for (i = 0; i < old.size(); i++) {
                    poolRefs[old.slot(i)]--;
                }
                byte[] x = Arrays.copyOf(olderSetHashes, olderSetHashes.length + 32);
                System.arraycopy(old.hash, 0, x, olderSetHashes.length, 32);
                olderSetHashes = x;
                if (olderSetHashCount() > MAX_OLD_SET_HASHES) {
                    olderSetHashes = Arrays.copyOfRange(olderSetHashes, 32, olderSetHashes.length);
                    olderFirst++;
                }
            }
            return s;
        }

        /**
         * Records a set when the membership of now (isMember) differs from the last recorded set
         * (inSignerSet), and returns it; null when nothing changed or the set would have fewer than
         * 2 members (Decision 14: the last set stays current; the relayers that left it get the
         * first later set as exitNonce). Membership also changes with time alone (a relayer
         * Inactive for divergence leaves 7 days after it began), so every call that touches a
         * relayer in Normal runs this once at its end.
         */
        SignerSetRecord syncSignerSet(long now) {
            // Once the members fall below 2 (the last members' final release at end of life) every
            // call finds a difference and recordSignerSet returns null: one pass over ≤ 64 relayers,
            // nothing recorded, cheap; inSignerSet keeps the last recorded set (Decision 14).
            for (Relayer r : relayers.values()) {
                if (r.inSignerSet != isMember(r, now)) {
                    return recordSignerSet(now);
                }
            }
            return null;
        }

        /** Forgets every signer set (AwaitingVault: set 0 is re-recorded; back in Bootstrap: no set). */
        void resetSets() {
            sets.clear();
            pool = Recs.EMPTY;
            poolRefs = new int[0];
            olderSetHashes = Recs.EMPTY;
            olderFirst = 0L;
            for (Relayer r : relayers.values()) {
                r.inSignerSet = false;
                r.exitNonce = -1L;
            }
        }

        /** Active relayers that are founders by Decision 14 (still holding their set-0 key). */
        int founderCount() {
            int n = 0;
            for (Relayer r : relayers.values()) {
                if (r.status == RS_ACTIVE && r.isFounder()) {
                    n++;
                }
            }
            return n;
        }

        /**
         * The H4 founder cap rule (≤ 20,000) as the vault counts it (Decision 14): the founders among
         * the signer-set members of now (isMember: Active, or Inactive for divergence alone for less
         * than 7 days) still holding their set-0 key, against T of the member count. The vault counts
         * the founder keys in its set against T of that set's size, and the members are what the next
         * recorded set holds. (N, T for mints and attestations count the Active relayers only.)
         */
        boolean foundersReachT(long now) {
            int members = 0;
            int founders = 0;
            for (Relayer r : relayers.values()) {
                if (isMember(r, now)) {
                    members++;
                    founders += r.isFounder() ? 1 : 0;
                }
            }
            return founders >= threshold(members);
        }

        /**
         * The slash of §8.8 step 4 on the record (the caller then syncs the signer set, Decision 14):
         * status Slashed (out of the set and of every mask; the slot stays held until the record is
         * compacted, so nothing is cleared), the whole bond to the slash reserve, 10 % of it
         * (rounded down) earmarked for the prover. An application's vote data is dropped. The
         * reserve part of the record (reserveByRelayer of §5.1) lives as long as the record.
         */
        void slash(Relayer r, String prover, long now) {
            if (r.bondCs == null || r.bondCs.signum() <= 0 || r.status == RS_SLASHED || r.status == RS_EXITED
                    || r.status == RS_CANCELLED) {
                throw err("proof", "relayer " + r.id + " holds no bond");
            }
            BigDecimal bond = r.bondCs;
            r.reserveCs = bond;
            r.proverShare = bond.multiply(PROVER_SHARE).setScale(6, RoundingMode.DOWN);
            r.prover = prover;
            r.slashedAt = now;
            r.bondCs = Amt.ZERO;
            r.excessReleaseAt = 0L;     // D21: an excess release is void once slashed
            if (r.status == RS_APPLIED) {
                Voters.dropVotes(r);
            }
            r.status = RS_SLASHED;
            slashReserveCs = slashReserveCs.add(bond);
        }

        /** The reserve of a slashed relayer whose record is kept, or null. */
        Reserve reserve(long relayerId) {
            if (relayerId == POOL) {
                Reserve v = new Reserve();
                v.relayerId = POOL;
                v.amount = pooledReserveCs;
                v.proverShare = Amt.ZERO;
                v.prover = "";
                return v;
            }
            Relayer r = relayers.get(relayerId);
            if (r == null || r.reserveCs == null) {
                return null;
            }
            Reserve v = new Reserve();
            v.relayerId = r.id;
            v.amount = r.reserveCs;
            v.proverShare = r.proverShare;
            v.prover = r.prover;
            v.slashedAt = r.slashedAt;
            v.appealHash = r.appealHash;
            v.proverProposal = r.proverProposal;
            return v;
        }

        /**
         * appeal (D4): the record is Slashed (`state`), evidenceHash is 0x + 64 hex, not zero
         * (`mismatch`), once (`state`), before slashedAt + 30 days (`time`).
         */
        void appeal(Relayer r, String evidenceHash, long now) {
            if (r.status != RS_SLASHED) {
                throw err("state", "status " + Relayer.STATUS[r.status] + ": only a slashed relayer appeals");
            }
            if (Addr.isZero(Hex.bytes(evidenceHash, 32, "mismatch"))) {
                throw err("mismatch", "a zero evidence hash");
            }
            if (r.appealHash != null) {
                throw err("state", "appealed already");
            }
            if (now >= r.slashedAt + APPEAL_MS) {
                throw err("time", "an appeal is made within 30 days of the slash");
            }
            r.appealHash = evidenceHash;
            r.appealAt = now;
        }

        /** The relayer id of the pooled reserve in reserve proposals and getReserve (key `pool`). */
        static final long POOL = -1L;

        /**
         * The oldest Rejected record (rejectedAt, then id) whose bond may leave now: 7 days after the
         * rejection (withdrawBond's rule, so proofs keep their target), not paused, and a claim slot
         * for csReturn (or no bond); null when none (Task 18 fix round 1: a new application on a full
         * table evicts it).
         */
        Relayer rejectedVictim(long now, boolean paused, CsBook cs) {
            if (paused) {
                return null;
            }
            Relayer best = null;
            for (Relayer r : relayers.values()) {
                if (r.status == RS_REJECTED && now >= r.rejectedAt + REJECTED_EXIT_MS
                        && (r.bondCs.signum() == 0 || cs.canCredit(r.csReturn))
                        && (best == null || r.rejectedAt < best.rejectedAt)) {
                    best = r;
                }
            }
            return best;
        }

        /** Credits a Rejected record's bond to csReturn and compacts it (the caller checked rejectedVictim). */
        void evictRejected(Relayer r, CsBook cs, long now) {
            if (r.bondCs.signum() > 0) {
                cs.checkCredit(r.csReturn);
                cs.credit(r.csReturn, r.bondCs);
                r.bondCs = Amt.ZERO;
            }
            compact(r, now);
        }

        /** True when the automatic pay-prover proposal is due (N10): 30 days after the slash, no appeal, once. */
        boolean dueProverProposal(Relayer r, long now) {
            return r.status == RS_SLASHED && r.reserveCs != null && r.appealHash == null && !r.proverProposal
                    && now >= r.slashedAt + APPEAL_MS;
        }

        BigDecimal sumBonds() {
            BigDecimal s = Amt.ZERO;
            for (Relayer r : relayers.values()) {
                if (r.bondCs != null) {
                    s = s.add(r.bondCs);
                }
            }
            return s;
        }
    }

    /**
     * The automatic status rules of a relayer in Normal (§7.7, §8.6, §8.9): pure functions of the
     * record and the time. Only Active and Inactive move between each other here; the reasons are
     * the IR_* bits:
     * <ul>
     * <li>IR_ORPHANS: more than MAX_ORPHANS orphan approvals in the last 7 days;</li>
     * <li>IR_DIVERGENCE: digest divergence marks in at least DIVERGENCE_LIMIT of the last
     * DIVERGENCE_PERIODS digest periods (only digests: condition attestations lower rewards only);</li>
     * <li>IR_CONDITIONS: CONDITION_FAIL_DAYS days decided false in the current fail run (fail days
     * are counted; unknown days extend neither run and never count, so a gap does not add days);</li>
     * <li>IR_UNFOUNDED: until unfoundedUntil (30 days after an unfounded pause, Task 14);</li>
     * <li>IR_PARTICIPATION: set and cleared by the epoch roll (Task 15), kept as it is here.</li>
     * </ul>
     * With no reason left the relayer is Active again, with the same bond and no vote (§8.6).
     */
    static final class Status {
        static final long ORPHAN_WINDOW_MS = 7L * 24 * 3600 * 1000;
        static final int MAX_ORPHANS = 3;               // more than 3 in 7 days → Inactive (§7.7)
        static final int DIVERGENCE_PERIODS = 24;       // the last 24 digest periods (§7.7)
        static final int DIVERGENCE_MASK = (1 << DIVERGENCE_PERIODS) - 1;
        static final int DIVERGENCE_LIMIT = 3;          // divergence in 3 of them → Inactive
        static final int CONDITION_FAIL_DAYS = 30;      // a condition false for 30 days → Inactive (§8.6)
        static final long UNFOUNDED_MS = 30L * 24 * 3600 * 1000;   // §8.9: Inactive 30 days
        static final long LOST_KEY_MS = 180L * 24 * 3600 * 1000;   // leave without signature (§5.4, finding 12)
        static final long EXIT_LOCK_MS = 30L * 24 * 3600 * 1000;   // withdrawBond after leave and vault removal (C2)

        private Status() {
        }

        /**
         * The reasons r is Inactive for at now (0 = none). p, T and activeMask are the inputs of the
         * rules of later tasks (participation, Task 15); the rules of this one do not read them.
         */
        static int evaluate(Relayer r, long now, Params p, int T, long activeMask) {
            int reasons = r.inactiveReasons & IR_PARTICIPATION;
            if (r.orphans(now) > MAX_ORPHANS) {
                reasons |= IR_ORPHANS;
            }
            if (r.divergences(now / HOUR_MS) >= DIVERGENCE_LIMIT) {
                reasons |= IR_DIVERGENCE;
            }
            if (r.condFailDays >= CONDITION_FAIL_DAYS) {
                reasons |= IR_CONDITIONS;
            }
            if (now < r.unfoundedUntil) {
                reasons |= IR_UNFOUNDED;
            }
            return reasons;
        }

        /**
         * Applies evaluate to an Active or Inactive relayer; returns true when its status changed.
         * inactiveSince is the start of the Inactive spell (kept while the reasons change).
         * divergentSince starts when an Active relayer becomes Inactive for divergence alone: it
         * stays a signer-set member for 7 days from then (Decision 14, Registry.isMember); any other
         * reason ends that membership for the rest of the spell (divergentSince = 0).
         */
        static boolean update(Relayer r, long now, Params p, int T, long activeMask) {
            if (r.status != RS_ACTIVE && r.status != RS_INACTIVE) {
                return false;
            }
            int reasons = evaluate(r, now, p, T, activeMask);
            int old = r.status;
            if (reasons == 0) {
                r.status = RS_ACTIVE;
                if (old != RS_ACTIVE) {
                    r.activeSince = now;        // a new Active run: rewards need a whole epoch of it (§8.4)
                }
                r.inactiveSince = 0L;
                r.divergentSince = 0L;
            } else {
                r.status = RS_INACTIVE;
                if (old == RS_ACTIVE) {
                    r.inactiveSince = now;
                    r.divergentSince = reasons == IR_DIVERGENCE ? now : 0L;
                } else if (reasons != IR_DIVERGENCE) {
                    r.divergentSince = 0L;
                }
            }
            r.inactiveReasons = reasons;
            return r.status != old;
        }

        /**
         * The runs of §5.3 after day was decided for r: allTrue (all three conditions accepted
         * true) continues or starts the ok run and ends the fail run; fail (one accepted false)
         * continues or starts the fail run, counting the day once in condFailDays, and ends the ok
         * run; neither (undecided values) changes nothing. A day before the last decided one changes
         * nothing.
         */
        static void conditionsRun(Relayer r, long day, boolean allTrue, boolean fail) {
            if ((!fail && !allTrue) || day < r.condAcceptedDay) {
                return;
            }
            if (fail) {
                if (r.conditionsFailSince == 0) {
                    r.conditionsFailSince = day * DAY_MS;
                    r.condFailDays = 1;
                } else if (day > r.condAcceptedDay) {
                    r.condFailDays++;
                }
                r.conditionsOkSince = 0;
            } else {
                if (r.conditionsOkSince == 0) {
                    r.conditionsOkSince = day * DAY_MS;
                }
                r.conditionsFailSince = 0;
                r.condFailDays = 0;
            }
            r.condAcceptedDay = day;
        }

        /**
         * withdrawBond of an Exiting relayer that left in Normal (C2): the vault view shows a set with
         * nonce ≥ exitNonce (`state` before), now ≥ exitAt + 30 days + the pauses it started and
         * now ≥ removedFromVaultAt + 30 days (`time`). A relayer that was never a vault signer (in no
         * recorded set and none left, so exitNonce < 0: it became Active only while no set of 2
         * could be recorded) has only the time rule (Task 9 fix 2); its bond is never locked for ever.
         */
        static void checkExitRelease(Relayer r, VaultView v, long now) {
            boolean neverSigner = !r.inSignerSet && r.exitNonce < 0;
            if (!neverSigner && (r.exitNonce < 0 || v == null || v.signerNonce < r.exitNonce)) {
                throw err("state", "the vault has not applied a signer set without this relayer (exitNonce "
                        + r.exitNonce + ")");
            }
            checkExitTime(r, now);
            if (!neverSigner && (r.removedFromVaultAt == 0L || now < r.removedFromVaultAt + EXIT_LOCK_MS)) {
                throw err("time", "the bond is withdrawn 30 days after the vault applied a set without the relayer");
            }
        }

        /** now ≥ exitAt + 30 days + the pauses the relayer started (`time`). */
        static void checkExitTime(Relayer r, long now) {
            if (now < r.exitAt + EXIT_LOCK_MS + r.pausesMs) {
                throw err("time", "the bond is withdrawn 30 days after leave, plus the pauses the relayer started");
            }
        }

        /** leave with an empty signature (§5.4, finding 12): Inactive for at least 180 days. */
        static boolean leaveWithoutSignature(Relayer r, long now) {
            return r.status == RS_INACTIVE && r.inactiveSince > 0 && now >= r.inactiveSince + LOST_KEY_MS;
        }
    }

    // =============================================================================================
    // Attestations (§5.8, plan Decisions 9 and 10)
    // =============================================================================================

    /**
     * The submissions of one exact-payload key (kind, period, chunk): at most MAX_ATTEST_HASHES
     * payload hashes in insertion order, each with the mask of its submitter slots and a state
     * (OPEN; ACCEPTED: a participation chunk waiting for the other chunk of its list; DONE). evicted:
     * the slots whose hash was evicted; they may rejoin a present hash, never add one (the Mints
     * rule, so fewer than T attackers cannot churn the honest hash out, AttestTest liveness tests).
     */
    static final class Tally implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final byte OPEN = 0, ACCEPTED = 1, DONE = 2;

        final String kind;
        final long period;
        final int chunk;
        long[] words = new long[0];     // 4 big-endian 64-bit words per hash
        long[] masks = new long[0];     // submitter slots per hash
        byte[] states = new byte[0];    // per hash: OPEN, ACCEPTED, DONE
        byte[][] info = new byte[0][];  // per hash, participation: listHash ‖ chunkCount, then the keys while ACCEPTED
        long evicted;

        Tally(String kind, long period, int chunk) {
            this.kind = kind;
            this.period = period;
            this.chunk = chunk;
        }

        int n() {
            return masks.length;
        }

        long seen() {
            long s = 0L;
            for (long m : masks) {
                s |= m;
            }
            return s;
        }

        int find(long[] w) {
            for (int i = 0; i < masks.length; i++) {
                int o = 4 * i;
                if (words[o] == w[0] && words[o + 1] == w[1] && words[o + 2] == w[2] && words[o + 3] == w[3]) {
                    return i;
                }
            }
            return -1;
        }

        void append(long[] w) {
            int n = masks.length;
            words = Arrays.copyOf(words, 4 * n + 4);
            System.arraycopy(w, 0, words, 4 * n, 4);
            masks = Arrays.copyOf(masks, n + 1);
            states = Arrays.copyOf(states, n + 1);
            info = Arrays.copyOf(info, n + 1);
        }

        void removeAt(int i) {
            int n = masks.length;
            long[] w = new long[4 * n - 4];
            System.arraycopy(words, 0, w, 0, 4 * i);
            System.arraycopy(words, 4 * i + 4, w, 4 * i, 4 * (n - i - 1));
            words = w;
            masks = cut(masks, i);
            byte[] s = new byte[n - 1];
            System.arraycopy(states, 0, s, 0, i);
            System.arraycopy(states, i + 1, s, i, n - i - 1);
            states = s;
            byte[][] f = new byte[n - 1][];
            System.arraycopy(info, 0, f, 0, i);
            System.arraycopy(info, i + 1, f, i, n - i - 1);
            info = f;
        }

        private static long[] cut(long[] a, int i) {
            long[] m = new long[a.length - 1];
            System.arraycopy(a, 0, m, 0, i);
            System.arraycopy(a, i + 1, m, i, a.length - i - 1);
            return m;
        }

        String hashHex(int i) {
            byte[] b = new byte[32];
            for (int k = 0; k < 32; k++) {
                b[k] = (byte) (words[4 * i + k / 8] >>> (56 - 8 * (k % 8)));
            }
            return Hex.of(b);
        }
    }

    /**
     * The per-element tally of a list kind for one period (Decision 9): subjects are dense indices
     * (conditions: the relayer's slot; voters: the voter slot), each with `indices` values; per
     * (subject, index) a yes-mask, a no-mask and the decided outcome. `u` sets neither mask.
     */
    static final class ElemTally implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        final String kind;
        final long period;
        final int subjects;
        final int indices;
        long submitted;                 // slots that submitted for this (kind, period)
        long[] chunkMasks;              // voters: per chunk the slots that submitted it (null for conditions)
        final long[] cells;             // [2 * (subject * indices + index)] yes, [+1] no
        final byte[] decided;           // [subject * indices + index]: 0 open, Attest.YES, Attest.NO

        ElemTally(String kind, long period, int subjects, int indices) {
            this.kind = kind;
            this.period = period;
            this.subjects = subjects;
            this.indices = indices;
            cells = new long[2 * subjects * indices];
            decided = new byte[subjects * indices];
        }
    }

    /**
     * Pending attestations (§5.1 pendingAttestations): exact-payload tallies by "kind|period|chunk"
     * and element tallies by "kind|period". Participation days stay pending while they are in the
     * 30-day window (no day evicts another; one submission per slot and (day, chunk)); every other
     * kind keeps at most MAX_ATTEST_PERIODS periods: a new period drops the oldest (a period older
     * than both is refused with `time`). Acceptance is the rule of accepted(); the participation
     * flow (report) applies it.
     */
    static final class Attest implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int YES = 1, NO = 2;
        static final int SLOT_COUNTED = 1, SLOT_EVICTED = -1, SLOT_NONE = -2;
        /**
         * Exact-payload keys kept (getBounds): participation 30 days x 2 chunks, payees 2 epochs x
         * 64 lists, vault, link and reservePayees 2 periods x 1 chunk; list keys: conditions and
         * voters, 2 periods each.
         */
        static final int MAX_TALLIES = TRUST_WINDOW * 2 + MAX_ATTEST_PERIODS * MAX_RELAYERS + 3 * MAX_ATTEST_PERIODS;
        static final int MAX_LIST_TALLIES = 2 * MAX_ATTEST_PERIODS;

        final TreeMap<String, Tally> exact = new TreeMap<>();
        final TreeMap<String, ElemTally> elems = new TreeMap<>();

        static boolean isKind(String kind) {
            return K_CONDITIONS.equals(kind) || K_PARTICIPATION.equals(kind) || K_VAULT.equals(kind)
                    || K_LINK.equals(kind) || K_VOTERS.equals(kind) || K_PAYEES.equals(kind)
                    || K_RESERVE_PAYEES.equals(kind);
        }

        /** Chunks per period: participation 2 (128 wallets, 64 per chunk), payees one per relayer, others 1. */
        static int maxChunks(String kind) {
            if (K_PARTICIPATION.equals(kind)) {
                return MAX_REPORT_WALLETS / REPORT_CHUNK;
            }
            return K_PAYEES.equals(kind) ? MAX_RELAYERS : 1;
        }

        static int subjects(String kind) {
            if (K_CONDITIONS.equals(kind)) {
                return MAX_RELAYERS;
            }
            if (K_VOTERS.equals(kind)) {
                return MAX_VOTERS;
            }
            throw err("state", "not a list kind: " + kind);
        }

        static int indices(String kind) {
            return K_CONDITIONS.equals(kind) ? 3 : 1;
        }

        static String exactKey(String kind, long period, int chunk) {
            return kind + "|" + period + "|" + chunk;
        }

        static String elemKey(String kind, long period) {
            return kind + "|" + period;
        }

        /** The entries of one kind: keys "kind|..." ('}' follows '|'). */
        private static <V> java.util.SortedMap<String, V> ofKind(TreeMap<String, V> m, String kind) {
            return m.subMap(kind + "|", kind + "}");
        }

        /**
         * The acceptance rule (§5.8, finding 1, finding 11). Normal: a positive value at
         * popcount(votes & attesters) ≥ T(N), a negative one at > N/2, N = popcount(attesters) (the
         * active relayers). Bootstrap (attesters = the applicants), for both: at least 3 applicants,
         * at least 2 votes, and more than half of the applicants other than the subject
         * (subjectSlot, -1 = none). Bootstrap outcomes are re-evaluated against the current
         * applicants; Normal outcomes are final.
         */
        static boolean accepted(long votes, long attesters, int subjectSlot, boolean bootstrap, boolean positive) {
            if (bootstrap) {
                if (Long.bitCount(attesters) < BOOTSTRAP_QUORUM) {
                    return false;
                }
                long others = subjectSlot >= 0 ? attesters & ~(1L << subjectSlot) : attesters;
                int c = Long.bitCount(votes & others);
                return c >= 2 && 2 * c > Long.bitCount(others);
            }
            int n = Long.bitCount(attesters);
            int c = Long.bitCount(votes & attesters);
            return positive ? c >= Registry.threshold(n) : 2 * c > n;
        }

        private static long bit(int slot) {
            if (slot < 0 || slot >= MAX_RELAYERS) {
                throw err("not relayer", "no relayer slot");
            }
            return 1L << slot;
        }

        /** submitExact with every submitter counted for eviction. */
        long submitExact(String kind, long period, int chunk, byte[] payloadHash, int slot) {
            return submitExact(kind, period, chunk, payloadHash, slot, -1L);
        }

        /**
         * Records slot's submission of payloadHash for (kind, period, chunk) and returns that hash's
         * submitter mask, or 0 when nothing was recorded because slot was evicted from this key and
         * the hash is absent (it may only rejoin a present hash: re-send while not counted). One
         * submission per slot and key: a slot that backs a hash may send the same hash again, which
         * records nothing and returns the mask, so the caller re-evaluates the tally against the T of
         * now (a threshold drop after a relayer became Inactive, Task 9 fix 1); another hash is
         * `limit`. A fifth distinct hash evicts the OPEN hash with the
         * fewest `counted` submitters (ties: the newest), whose submitters become evicted; with no
         * OPEN hash to evict, `limit` (Decision 9).
         */
        long submitExact(String kind, long period, int chunk, byte[] payloadHash, int slot, long counted) {
            long bit = bit(slot);
            boolean payees = K_PAYEES.equals(kind);     // chunk = relayer id: any id, ≤ 64 chunks per period
            if (chunk < 0 || (!payees && chunk >= maxChunks(kind))) {
                throw err("limit", "chunk " + chunk + " of " + kind);
            }
            String key = exactKey(kind, period, chunk);
            Tally t = exact.get(key);
            if (t == null && payees && chunksOf(kind, period) >= maxChunks(kind)) {
                throw err("limit", "at most " + maxChunks(kind) + " payee lists per epoch");
            }
            long[] w = Mints.words(payloadHash);
            int i = t == null ? -1 : t.find(w);
            if (t != null && (t.seen() & bit) != 0) {
                if (i >= 0 && (t.masks[i] & bit) != 0) {
                    return t.masks[i];              // the same hash again: nothing new, re-evaluated by the caller
                }
                throw err("limit", "one submission per relayer for " + kind + " " + period + " chunk " + chunk);
            }
            if (i < 0 && t != null && (t.evicted & bit) != 0) {
                return 0L;
            }
            int victim = -1;
            if (i < 0 && t != null && t.n() >= MAX_ATTEST_HASHES) {
                victim = weakest(t, counted);
                if (victim < 0) {
                    throw err("limit", "every payload of " + kind + " " + period + " chunk " + chunk + " is accepted");
                }
            }
            if (t == null) {
                makeRoom(kind, period);
                t = new Tally(kind, period, chunk);
                exact.put(key, t);
            }
            if (i < 0) {
                if (victim >= 0) {
                    t.evicted |= t.masks[victim];
                    t.removeAt(victim);
                }
                t.append(w);
                i = t.n() - 1;
            }
            t.masks[i] |= bit;
            return t.masks[i];
        }

        /** The keys of (kind, period). */
        int chunksOf(String kind, long period) {
            int n = 0;
            for (Tally t : ofKind(exact, kind).values()) {
                n += t.period == period ? 1 : 0;
            }
            return n;
        }

        /** The OPEN hash with the fewest counted submitters (ties: the newest), or -1. */
        private static int weakest(Tally t, long counted) {
            int best = -1;
            int min = Integer.MAX_VALUE;
            for (int i = 0; i < t.n(); i++) {
                int c = Long.bitCount(t.masks[i] & counted);
                if (t.states[i] == Tally.OPEN && c <= min) {
                    min = c;
                    best = i;
                }
            }
            return best;
        }

        /** Room for a new period of an exact kind (see the class comment); changes nothing when it throws. */
        private void makeRoom(String kind, long period) {
            TreeSet<Long> seen = new TreeSet<>();
            for (Tally t : ofKind(exact, kind).values()) {
                seen.add(t.period);
            }
            if (seen.contains(period)) {
                return;
            }
            if (K_PARTICIPATION.equals(kind)) {
                if (seen.size() >= TRUST_WINDOW) {
                    throw err("limit", "at most " + TRUST_WINDOW + " report days pending");
                }
                return;
            }
            if (seen.size() < MAX_ATTEST_PERIODS) {
                return;
            }
            if (period < seen.first()) {
                throw err("time", "period " + period + " is older than the pending ones");
            }
            removePeriod(kind, seen.first());
        }

        /**
         * A participation chunk (§5.8, Decision 10; the caller checked its format, the window and a
         * single chunk's listHash): "evicted" (nothing recorded), "pending k" or "accepted". A chunk
         * hash accepted (positive rule) applies at once when it is the whole list; otherwise it waits
         * (ACCEPTED, its keys kept, at most MAX_REPORT_BODIES in all) until a chunk of the same
         * (listHash, chunkCount) is accepted for the other index; the two must form one sorted list
         * whose keccak is listHash (`mismatch`). Every accepted list is OR-ed into the trusted days:
         * a wallet is trusted on a day if ANY accepted report contains it (§5.8). The day's tallies
         * stay pending until the day leaves the window.
         */
        String report(Trust trust, long day, int chunk, int count, byte[] listHash, byte[] keys, byte[] payloadHash,
                      int slot, long attesters, boolean bootstrap, long today) {
            removeBefore(K_PARTICIPATION, today - TRUST_WINDOW);
            long mask = submitExact(K_PARTICIPATION, day, chunk, payloadHash, slot, attesters);
            if (mask == 0L) {
                return "evicted";
            }
            Tally t = tally(K_PARTICIPATION, day, chunk);
            int i = t.find(Mints.words(payloadHash));
            if (t.states[i] != Tally.OPEN) {
                return "accepted";
            }
            if (!accepted(mask, attesters, -1, bootstrap, true)) {
                return "pending " + Long.bitCount(mask & attesters);
            }
            byte[] head = Arrays.copyOf(listHash, 33);
            head[32] = (byte) count;
            if (count == 1) {
                trust.acceptReport(day, walletList(keys), today);
                t.states[i] = Tally.DONE;
                t.info[i] = head;
                return "accepted";
            }
            Tally o = tally(K_PARTICIPATION, day, 1 - chunk);
            boolean candidate = false;
            for (int j = 0; o != null && j < o.n(); j++) {
                if (o.states[j] != Tally.ACCEPTED || !Arrays.equals(Arrays.copyOf(o.info[j], 33), head)) {
                    continue;
                }
                candidate = true;
                byte[] mine = keys;
                byte[] theirs = Arrays.copyOfRange(o.info[j], 33, o.info[j].length);
                byte[] all = chunk == 0 ? Keccak.concat(mine, theirs) : Keccak.concat(theirs, mine);
                if (sortedKeys(all) && Arrays.equals(Keccak.hash(all), listHash)) {
                    trust.acceptReport(day, walletList(all), today);
                    t.states[i] = Tally.DONE;
                    t.info[i] = head;
                    o.states[j] = Tally.DONE;
                    o.info[j] = head;
                    return "accepted";
                }
            }
            if (candidate) {
                throw err("mismatch", "the chunks of day " + day + " are not one list of keccak listHash");
            }
            if (waitingBodies() >= MAX_REPORT_BODIES) {
                throw err("limit", "at most " + MAX_REPORT_BODIES + " report chunks waiting for their other chunk");
            }
            t.states[i] = Tally.ACCEPTED;
            t.info[i] = Keccak.concat(head, keys);
            return "accepted";
        }

        int waitingBodies() {
            int n = 0;
            for (Tally t : ofKind(exact, K_PARTICIPATION).values()) {
                for (byte s : t.states) {
                    n += s == Tally.ACCEPTED ? 1 : 0;
                }
            }
            return n;
        }

        /** Raw 32-byte keys compared as unsigned bytes (the order of wallet lists, Decision 10). */
        static int compareKeys(byte[] a, int ao, byte[] b, int bo) {
            for (int i = 0; i < 32; i++) {
                int d = (a[ao + i] & 0xff) - (b[bo + i] & 0xff);
                if (d != 0) {
                    return d;
                }
            }
            return 0;
        }

        static boolean sortedKeys(byte[] keys) {
            for (int i = 32; i < keys.length; i += 32) {
                if (compareKeys(keys, i - 32, keys, i) >= 0) {
                    return false;
                }
            }
            return true;
        }

        static List<String> walletList(byte[] keys) {
            List<String> wallets = new java.util.ArrayList<>();
            for (int i = 0; i < keys.length; i += 32) {
                wallets.add(Base58.encode(Arrays.copyOfRange(keys, i, i + 32)));
            }
            return wallets;
        }

        Tally tally(String kind, long period, int chunk) {
            return exact.get(exactKey(kind, period, chunk));
        }

        /** The submitter mask of a hash, 0 when absent. */
        long maskOf(String kind, long period, int chunk, byte[] payloadHash) {
            Tally t = tally(kind, period, chunk);
            int i = t == null ? -1 : t.find(Mints.words(payloadHash));
            return i < 0 ? 0L : t.masks[i];
        }

        int hashes(String kind, long period, int chunk) {
            Tally t = tally(kind, period, chunk);
            return t == null ? 0 : t.n();
        }

        /** SLOT_COUNTED (in a hash), SLOT_EVICTED (re-send: it may rejoin a present hash) or SLOT_NONE. */
        int slotState(String kind, long period, int chunk, int slot) {
            Tally t = tally(kind, period, chunk);
            long bit = bit(slot);
            if (t != null && (t.seen() & bit) != 0) {
                return SLOT_COUNTED;
            }
            return t != null && (t.evicted & bit) != 0 ? SLOT_EVICTED : SLOT_NONE;
        }

        /** Distinct pending periods of a kind (exact and element tallies). */
        int periods(String kind) {
            TreeSet<Long> p = new TreeSet<>();
            for (Tally t : ofKind(exact, kind).values()) {
                p.add(t.period);
            }
            for (ElemTally e : ofKind(elems, kind).values()) {
                p.add(e.period);
            }
            return p.size();
        }

        /** Drops every tally of (kind, period). */
        void removePeriod(String kind, long period) {
            Iterator<Tally> it = ofKind(exact, kind).values().iterator();
            while (it.hasNext()) {
                if (it.next().period == period) {
                    it.remove();
                }
            }
            elems.remove(elemKey(kind, period));
        }

        /** Drops every tally of a kind whose period is below min. */
        void removeBefore(String kind, long min) {
            Iterator<Tally> it = ofKind(exact, kind).values().iterator();
            while (it.hasNext()) {
                if (it.next().period < min) {
                    it.remove();
                }
            }
            Iterator<ElemTally> ie = ofKind(elems, kind).values().iterator();
            while (ie.hasNext()) {
                if (ie.next().period < min) {
                    ie.remove();
                }
            }
        }

        /**
         * Records slot's list submission for (kind, period): values[i][index] is 1, 0 or -1 (`u`,
         * sets nothing) for subjects[i]. One submission per slot and (kind, period) (`limit`).
         */
        void submitElements(String kind, long period, int slot, long[] subjects, int[][] values) {
            long bit = bit(slot);
            ElemTally e = elems.get(elemKey(kind, period));
            if (e != null && (e.submitted & bit) != 0) {
                throw err("limit", "one submission per relayer for " + kind + " " + period);
            }
            checkElements(kind, subjects, values);
            e = elemFor(kind, period);
            e.submitted |= bit;
            for (int i = 0; i < subjects.length; i++) {
                for (int k = 0; k < e.indices; k++) {
                    int cell = (int) subjects[i] * e.indices + k;
                    if (values[i][k] == 1) {
                        e.cells[2 * cell] |= bit;
                    } else if (values[i][k] == 0) {
                        e.cells[2 * cell + 1] |= bit;
                    }
                }
            }
        }

        private static void checkElements(String kind, long[] subjects, int[][] values) {
            int ns = subjects(kind);
            int ni = indices(kind);
            if (subjects.length != values.length) {
                throw err("mismatch", "subjects and values differ in length");
            }
            for (int i = 0; i < subjects.length; i++) {
                if (subjects[i] < 0 || subjects[i] >= ns || values[i] == null || values[i].length != ni) {
                    throw err("mismatch", "element " + i);
                }
                for (int v : values[i]) {
                    if (v < -1 || v > 1) {
                        throw err("mismatch", "a value is 1, 0 or u");
                    }
                }
            }
        }

        /** The element tally of (kind, period), made when absent (a third period drops the oldest; `time` below both). */
        private ElemTally elemFor(String kind, long period) {
            ElemTally e = elems.get(elemKey(kind, period));
            if (e != null) {
                return e;
            }
            TreeSet<Long> p = new TreeSet<>();
            for (ElemTally x : ofKind(elems, kind).values()) {
                p.add(x.period);
            }
            if (p.size() >= MAX_ATTEST_PERIODS) {
                if (period < p.first()) {
                    throw err("time", "period " + period + " is older than the pending ones");
                }
                elems.remove(elemKey(kind, p.first()));
            }
            e = new ElemTally(kind, period, subjects(kind), indices(kind));
            elems.put(elemKey(kind, period), e);
            return e;
        }

        /** Chunks of a chunked list kind (voters: 1,024 voters, 64 per chunk). */
        static int listChunks(String kind) {
            return K_VOTERS.equals(kind) ? MAX_VOTERS / REPORT_CHUNK : 1;
        }

        /**
         * A chunk of a chunked list kind (voters, Decision 9): values[i] (1, 0 or -1 for `u`) for
         * subjects[i] (voter slots), one index each. One submission per slot and (kind, period,
         * chunk). The same chunk again is a repeat when every value agrees with what slot recorded
         * (1: its yes bit, 0: its no bit, u: neither): nothing is recorded and true is returned, so
         * the caller re-evaluates the elements against the T of now (the threshold-drop rule of the
         * exact kinds, Task 9 fix 1); any other payload is `limit`. A value opposite to the one slot
         * gave the same subject in another chunk is `mismatch` (a wallet sits in one chunk). Returns
         * false for a new submission. Changes nothing when it throws.
         */
        boolean submitChunk(String kind, long period, int chunk, int slot, long[] subjects, int[] values) {
            long bit = bit(slot);
            if (chunk < 0 || chunk >= listChunks(kind)) {
                throw err("limit", "chunk " + chunk + " of " + kind);
            }
            int[][] vs = new int[values.length][];
            for (int i = 0; i < values.length; i++) {
                vs[i] = new int[] {values[i]};
            }
            checkElements(kind, subjects, vs);
            if (indices(kind) != 1) {
                throw err("state", "not a chunked list kind: " + kind);
            }
            ElemTally e = elems.get(elemKey(kind, period));
            if (e != null && e.chunkMasks != null && (e.chunkMasks[chunk] & bit) != 0) {
                for (int i = 0; i < subjects.length; i++) {
                    int cell = (int) subjects[i];
                    boolean yes = (e.cells[2 * cell] & bit) != 0;
                    boolean no = (e.cells[2 * cell + 1] & bit) != 0;
                    if (values[i] == 1 ? !yes : values[i] == 0 ? !no : yes || no) {
                        throw err("limit", "one submission per relayer for " + kind + " " + period + " chunk " + chunk);
                    }
                }
                return true;
            }
            for (int i = 0; e != null && i < subjects.length; i++) {
                int cell = (int) subjects[i];
                if (values[i] == 1 && (e.cells[2 * cell + 1] & bit) != 0
                        || values[i] == 0 && (e.cells[2 * cell] & bit) != 0) {
                    throw err("mismatch", "element " + i + " has the opposite value in another chunk");
                }
            }
            e = elemFor(kind, period);
            if (e.chunkMasks == null) {
                e.chunkMasks = new long[listChunks(kind)];
            }
            e.chunkMasks[chunk] |= bit;
            e.submitted |= bit;
            for (int i = 0; i < subjects.length; i++) {
                int cell = (int) subjects[i];
                if (values[i] == 1) {
                    e.cells[2 * cell] |= bit;
                } else if (values[i] == 0) {
                    e.cells[2 * cell + 1] |= bit;
                }
            }
            return false;
        }

        /** The slots that submitted chunk of (kind, period), 0 when none. */
        long chunkSubmitted(String kind, long period, int chunk) {
            ElemTally e = elems.get(elemKey(kind, period));
            return e == null || e.chunkMasks == null || chunk < 0 || chunk >= e.chunkMasks.length ? 0L
                    : e.chunkMasks[chunk];
        }

        /**
         * A subject of a list kind changes hands (voters: a voter slot given to another wallet):
         * its values and decisions leave every pending period, so nothing said about the previous
         * holder counts for the new one.
         */
        void clearSubject(String kind, int subject) {
            for (ElemTally e : ofKind(elems, kind).values()) {
                if (subject < 0 || subject >= e.subjects) {
                    continue;
                }
                for (int k = 0; k < e.indices; k++) {
                    int cell = subject * e.indices + k;
                    e.cells[2 * cell] = 0L;
                    e.cells[2 * cell + 1] = 0L;
                    e.decided[cell] = 0;
                }
            }
        }

        private ElemTally elem(String kind, long period, long subject, int index) {
            ElemTally e = elems.get(elemKey(kind, period));
            return e == null || subject < 0 || subject >= e.subjects || index < 0 || index >= e.indices ? null : e;
        }

        /** {yesMask, noMask} of one element; zeros when nothing was submitted. */
        long[] masks(String kind, long period, long subject, int index) {
            ElemTally e = elem(kind, period, subject, index);
            if (e == null) {
                return new long[2];
            }
            int cell = (int) subject * e.indices + index;
            return new long[] {e.cells[2 * cell], e.cells[2 * cell + 1]};
        }

        int decided(String kind, long period, long subject, int index) {
            ElemTally e = elem(kind, period, subject, index);
            return e == null ? 0 : e.decided[(int) subject * e.indices + index];
        }

        void decide(String kind, long period, long subject, int index, int outcome) {
            ElemTally e = elem(kind, period, subject, index);
            e.decided[(int) subject * e.indices + index] = (byte) outcome;
        }

        long submitted(String kind, long period) {
            ElemTally e = elems.get(elemKey(kind, period));
            return e == null ? 0L : e.submitted;
        }

        /** True when slot's value for a decided element of day differs from the decided one (`u` never does). */
        boolean differs(String kind, long day, int slot, long subject, int index) {
            int d = decided(kind, day, subject, index);
            long[] m = masks(kind, day, subject, index);
            long bit = 1L << slot;
            return d == YES && (m[1] & bit) != 0 || d == NO && (m[0] & bit) != 0;
        }

        /**
         * A divergence of slot on element (subject, index) of day was just established: the number
         * of neighbouring days (day - 1, day + 1, still kept) on which slot also differed on the same
         * element. Each pair of consecutive days is so counted once, when its second divergence is
         * established (§5.8 finding 8: a value is divergent only on two consecutive days).
         */
        int divergencePairs(String kind, long day, int slot, long subject, int index) {
            return (differs(kind, day - 1, slot, subject, index) ? 1 : 0)
                    + (differs(kind, day + 1, slot, subject, index) ? 1 : 0);
        }

        /**
         * A slot changes hands (Decision 8): its submissions and evictions leave every tally, and the
         * element tallies whose subjects are relayer slots (conditions) forget that subject.
         */
        void clearSlot(int slot) {
            long keep = ~bit(slot);
            for (Tally t : exact.values()) {
                t.evicted &= keep;
                for (int i = 0; i < t.n(); i++) {
                    t.masks[i] &= keep;
                }
            }
            for (ElemTally e : elems.values()) {
                e.submitted &= keep;
                for (int c = 0; e.chunkMasks != null && c < e.chunkMasks.length; c++) {
                    e.chunkMasks[c] &= keep;
                }
                for (int i = 0; i < e.cells.length; i++) {
                    e.cells[i] &= keep;
                }
                if (K_CONDITIONS.equals(e.kind)) {
                    for (int k = 0; k < e.indices; k++) {
                        int cell = slot * e.indices + k;
                        e.cells[2 * cell] = 0L;
                        e.cells[2 * cell + 1] = 0L;
                        e.decided[cell] = 0;
                    }
                }
            }
        }

        /**
         * getAttestation: {"kind","period","chunk","hashes":[{"hash","count","slots","state"}],"evicted"}
         * (count: counted submitters; state open|accepted|done; evicted: slots evicted and not
         * counted now: they re-send), or "" when nothing is pending for the key.
         */
        String json(String kind, long period, int chunk, long counted) {
            Tally t = tally(kind, period, chunk);
            if (t == null) {
                return "";
            }
            StringBuilder hs = new StringBuilder("[");
            String[] st = {"open", "accepted", "done"};
            for (int i = 0; i < t.n(); i++) {
                if (i > 0) {
                    hs.append(',');
                }
                hs.append(Json.obj().put("hash", t.hashHex(i)).put("count", Long.bitCount(t.masks[i] & counted))
                        .raw("slots", Mints.slots(t.masks[i])).put("state", st[t.states[i]]).end());
            }
            return Json.obj().put("kind", kind).put("period", period).put("chunk", chunk)
                    .raw("hashes", hs.append(']').toString()).raw("evicted", Mints.slots(t.evicted & ~t.seen())).end();
        }
    }

    /**
     * Accepted participation reports (§5.1 recentTrusted and reportDays, §5.8): the window is the
     * TRUST_WINDOW days before baseDay; bit i of every bitmap is day baseDay - 1 - i. Days are
     * accepted in any order (finding 2), and every accepted report of a day is OR-ed in. The
     * bitmaps move with the window lazily (shift) when a report is accepted; the getters compute
     * the moved view without changing the state.
     */
    static final class Trust implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int WINDOW_MASK = (1 << TRUST_WINDOW) - 1;

        /** Sorted TR-byte records (D24): wallet key32 ‖ day bits (int); entries are never 0. */
        static final int TR = 36;
        byte[] recentTrusted = Recs.EMPTY;
        int reportDays;
        long baseDay;

        /** bits relative to day from, seen from day to (≥ from). */
        static int moved(int bits, long from, long to) {
            long d = to - from;
            if (d <= 0) {
                return bits;
            }
            return d >= TRUST_WINDOW ? 0 : (bits << d) & WINDOW_MASK;
        }

        /** Moves the window to today (never back); entries left empty are removed. */
        void shift(long today) {
            if (today <= baseDay) {
                return;
            }
            byte[] x = new byte[recentTrusted.length];
            int n = 0;
            for (int off = 0; off < recentTrusted.length; off += TR) {
                int b = moved(Recs.getInt(recentTrusted, off + 32), baseDay, today);
                if (b != 0) {
                    System.arraycopy(recentTrusted, off, x, n, 32);
                    Recs.putInt(x, n + 32, b);
                    n += TR;
                }
            }
            recentTrusted = Arrays.copyOf(x, n);
            reportDays = moved(reportDays, baseDay, today);
            baseDay = today;
        }

        private long base(long today) {
            return Math.max(today, baseDay);
        }

        /**
         * An accepted report of day `day` listing wallets: the day's bit in reportDays and in each
         * wallet's entry. Returns true when the day had no report before; a further report of the
         * same day only adds its wallets (any report counts, §5.8). `time` outside the window,
         * `limit` when the new wallets would take recentTrusted above MAX_RECENT_TRUSTED.
         */
        boolean acceptReport(long day, List<String> wallets, long today) {
            long b0 = base(today);
            if (day >= b0 || day < b0 - TRUST_WINDOW) {
                throw err("time", "a report is for one of the " + TRUST_WINDOW + " days before today");
            }
            shift(today);
            int bit = 1 << (int) (baseDay - 1 - day);
            int fresh = 0;
            byte[][] keys = new byte[wallets.size()][];
            for (int i = 0; i < keys.length; i++) {
                keys[i] = Addr.key(wallets.get(i));
                if (Recs.find(recentTrusted, TR, keys[i], 32) < 0) {
                    fresh++;
                }
            }
            if (recentCount() + fresh > MAX_RECENT_TRUSTED) {
                throw err("limit", "at most " + MAX_RECENT_TRUSTED + " wallets in the reports of the last "
                        + TRUST_WINDOW + " days");
            }
            boolean first = (reportDays & bit) == 0;
            reportDays |= bit;
            for (byte[] k : keys) {
                int i = Recs.find(recentTrusted, TR, k, 32);
                if (i < 0) {
                    i = -i - 1;
                    recentTrusted = Recs.insert(recentTrusted, TR, i, Recs.rec(TR, k));
                }
                Recs.putInt(recentTrusted, i * TR + 32, Recs.getInt(recentTrusted, i * TR + 32) | bit);
            }
            return first;
        }

        int recentCount() {
            return recentTrusted.length / TR;
        }

        /** True when the wallet is in an accepted report of the stored window. */
        boolean isRecent(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            return k != null && Recs.find(recentTrusted, TR, k, 32) >= 0;
        }

        int trustedDays(String wallet, long today) {
            byte[] k = Addr.keyOrNull(wallet);
            int i = k == null ? -1 : Recs.find(recentTrusted, TR, k, 32);
            return i < 0 ? 0 : Integer.bitCount(moved(Recs.getInt(recentTrusted, i * TR + 32), baseDay, base(today)));
        }

        int reportDayCount(long today) {
            return Integer.bitCount(moved(reportDays, baseDay, base(today)));
        }

        /** 1 trusted, 0 not (≥ 20 of the last 30 days reported without it), -1 unknown (§5.8). */
        int trusted(String wallet, long today) {
            if (trustedDays(wallet, today) > 0) {
                return 1;
            }
            return reportDayCount(today) >= TRUST_MIN_DAYS ? 0 : -1;
        }

        /** The accepted report days of the window, ascending. */
        List<Long> days(long today) {
            long b = base(today);
            int bits = moved(reportDays, baseDay, b);
            List<Long> out = new java.util.ArrayList<>();
            for (int i = TRUST_WINDOW - 1; i >= 0; i--) {
                if ((bits & (1 << i)) != 0) {
                    out.add(b - 1 - i);
                }
            }
            return out;
        }
    }

    // =============================================================================================
    // State digests (§7.6, §7.7)
    // =============================================================================================

    /** The snapshot of one digest period (§7.6): the contract's own values at the first call of it. */
    static final class Snapshot implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        long period;                // hour index
        BigDecimal totalSupply;
        long nextWithdrawalId;
        long signerNonce;           // the current signer set (-1 = none)
        long mintedBelow;

        /** getSnapshot (Decision 26). */
        String json() {
            return Json.obj().put("period", period).put("totalSupply", totalSupply)
                    .put("nextWithdrawalId", nextWithdrawalId).put("signerNonce", signerNonce)
                    .put("mintedBelow", mintedBelow).end();
        }
    }

    /**
     * State digests (§7.6): the snapshots of the last 2 periods and, per period (the last 2 kept),
     * the submitted digest hashes with their submitter slots. Each slot submits once per period
     * (`limit`), so a period holds at most MAX_RELAYERS hashes and none is ever evicted: there is
     * no churn to defend against, and the bound is the slot count. One tally is a long[]:
     * period, accepted hash index + 1 (0 = none), marked (slots that got a divergence mark for
     * the period, earlier or later differing submitters), then per hash its four 64-bit words and
     * its submitter mask (40 bytes a hash; 64 hashes x 2 periods ≈ 5 KB at most).
     */
    static final class Digests implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int D_PERIOD = 0, D_ACCEPTED = 1, D_MARKED = 2, D_HASHES = 3, D_LEN = 5;
        static final int KEPT = 2;

        final java.util.ArrayList<Snapshot> snapshots = new java.util.ArrayList<>();
        final TreeMap<Long, long[]> tallies = new TreeMap<>();

        // ---- snapshots ---------------------------------------------------------------------------

        /** Takes the snapshot of period at its first call (a later call of the same period keeps it). */
        void snapshot(long period, BigDecimal supply, long nextWid, long nonce, long mintedBelow) {
            Snapshot last = latest();
            if (last != null && last.period >= period) {
                return;
            }
            Snapshot s = new Snapshot();
            s.period = period;
            s.totalSupply = supply;
            s.nextWithdrawalId = nextWid;
            s.signerNonce = nonce;
            s.mintedBelow = mintedBelow;
            snapshots.add(s);
            if (snapshots.size() > KEPT) {
                snapshots.remove(0);
            }
        }

        Snapshot latest() {
            return snapshots.isEmpty() ? null : snapshots.get(snapshots.size() - 1);
        }

        /** The snapshot of period while kept, else null. */
        Snapshot snapshot(long period) {
            for (Snapshot s : snapshots) {
                if (s.period == period) {
                    return s;
                }
            }
            return null;
        }

        // ---- tallies -----------------------------------------------------------------------------

        private static int hashCount(long[] e) {
            return (e.length - D_HASHES) / D_LEN;
        }

        private static long maskOf(long[] e, int i) {
            return e[D_HASHES + D_LEN * i + 4];
        }

        private static int find(long[] e, long[] w) {
            for (int i = 0; i < hashCount(e); i++) {
                int o = D_HASHES + D_LEN * i;
                if (e[o] == w[0] && e[o + 1] == w[1] && e[o + 2] == w[2] && e[o + 3] == w[3]) {
                    return i;
                }
            }
            return -1;
        }

        /** Every slot that submitted for the period: the hash masks and the marked late submitters. */
        long seen(long period) {
            long[] e = tallies.get(period);
            if (e == null) {
                return 0L;
            }
            long s = e[D_MARKED];
            for (int i = 0; i < hashCount(e); i++) {
                s |= maskOf(e, i);
            }
            return s;
        }

        long marked(long period) {
            long[] e = tallies.get(period);
            return e == null ? 0L : e[D_MARKED];
        }

        int hashes(long period) {
            long[] e = tallies.get(period);
            return e == null ? 0 : hashCount(e);
        }

        int periods() {
            return tallies.size();
        }

        /** True when hash is the accepted digest of period. */
        boolean isAccepted(long period, byte[] hash) {
            long[] e = tallies.get(period);
            return e != null && e[D_ACCEPTED] > 0 && find(e, Mints.words(hash)) == e[D_ACCEPTED] - 1;
        }

        /** True when period has an accepted digest. */
        boolean hasAccepted(long period) {
            long[] e = tallies.get(period);
            return e != null && e[D_ACCEPTED] > 0;
        }

        /** The tally of period, made when absent (the oldest of KEPT dropped; an older period: `time`). */
        private long[] tally(long period) {
            long[] e = tallies.get(period);
            if (e != null) {
                return e;
            }
            if (tallies.size() >= KEPT && period < tallies.firstKey()) {
                throw err("time", "digest period " + period + " is older than the kept ones");
            }
            e = new long[D_HASHES];
            e[D_PERIOD] = period;
            return e;
        }

        private void put(long[] e) {
            tallies.put(e[D_PERIOD], e);
            while (tallies.size() > KEPT) {
                tallies.remove(tallies.firstKey());
            }
        }

        /** True when slot backs hash in period (a submission of that hash kept in its mask). */
        boolean backs(long period, byte[] hash, int slot) {
            long[] e = tallies.get(period);
            return e != null && backed(e, Mints.words(hash), 1L << slot) != 0L;
        }

        /** The mask of the hash slot backs in e, or 0. */
        private static long backed(long[] e, long[] w, long bit) {
            int i = find(e, w);
            return i >= 0 && (maskOf(e, i) & bit) != 0 ? maskOf(e, i) : 0L;
        }

        private static void checkOnce(long[] e, long bit) {
            long s = e[D_MARKED];
            for (int i = 0; i < hashCount(e); i++) {
                s |= maskOf(e, i);
            }
            if ((s & bit) != 0) {
                throw err("limit", "one digest per relayer per period");
            }
        }

        /**
         * Records slot's digest hash for period and returns the mask of the submitters of that hash.
         * One digest per slot and period: the same hash again records nothing and returns the mask
         * (the caller re-counts it against the T of now, Task 9 fix 1); another hash is `limit`.
         * Changes nothing on a throw.
         */
        long submit(long period, byte[] hash, int slot) {
            long bit = Attest.bit(slot);
            long[] e = tally(period);
            long[] w = Mints.words(hash);
            long again = backed(e, w, bit);
            if (again != 0L) {
                return again;
            }
            checkOnce(e, bit);
            int i = find(e, w);
            if (i < 0) {
                i = hashCount(e);
                e = Arrays.copyOf(e, e.length + D_LEN);
                System.arraycopy(w, 0, e, D_HASHES + D_LEN * i, 4);
            }
            e[D_HASHES + D_LEN * i + 4] |= bit;
            put(e);
            return maskOf(e, i);
        }

        /**
         * hash (present) reached T: it becomes the period's digest and the submitters of every other
         * hash get a divergence mark (returned, each slot once per period). 0 when already accepted.
         */
        long accept(long period, byte[] hash) {
            long[] e = tallies.get(period);
            if (e == null || e[D_ACCEPTED] > 0) {
                return 0L;
            }
            int i = find(e, Mints.words(hash));
            if (i < 0) {
                throw err("state", "digest hash not submitted");
            }
            e[D_ACCEPTED] = i + 1;
            long others = 0L;
            for (int j = 0; j < hashCount(e); j++) {
                if (j != i) {
                    others |= maskOf(e, j);
                }
            }
            long fresh = others & ~maskOf(e, i) & ~e[D_MARKED];
            e[D_MARKED] |= fresh;
            return fresh;
        }

        /**
         * A submission after acceptance that differs from the accepted digest: the slot is marked
         * (returned) and counts as its one submission of the period; the hash is not kept.
         */
        long lateDiffering(long period, int slot) {
            long bit = Attest.bit(slot);
            long[] e = tallies.get(period);
            if (e == null || e[D_ACCEPTED] == 0) {
                throw err("state", "no accepted digest");
            }
            checkOnce(e, bit);
            e[D_MARKED] |= bit;
            return bit;
        }

        /** Forgets a slot before it is given to another relayer (Decision 8); empty hashes go. */
        void clearSlot(int slot) {
            long keep = ~(1L << slot);
            for (Map.Entry<Long, long[]> me : tallies.entrySet()) {
                long[] e = me.getValue();
                e[D_MARKED] &= keep;
                int acc = (int) e[D_ACCEPTED] - 1;
                long[] accW = acc >= 0 ? Arrays.copyOfRange(e, D_HASHES + D_LEN * acc, D_HASHES + D_LEN * acc + 4)
                        : null;
                for (int j = hashCount(e) - 1; j >= 0; j--) {
                    int o = D_HASHES + D_LEN * j;
                    e[o + 4] &= keep;
                    if (e[o + 4] == 0 && j != acc) {
                        long[] x = new long[e.length - D_LEN];
                        System.arraycopy(e, 0, x, 0, o);
                        System.arraycopy(e, o + D_LEN, x, o, e.length - o - D_LEN);
                        e = x;
                    }
                }
                if (accW != null) {
                    e[D_ACCEPTED] = find(e, accW) + 1;
                }
                me.setValue(e);
            }
        }

        /**
         * getDigests: [{"period","accepted","hashes":[{"hash","count","slots"}],"marked"}] for the
         * kept periods (count: active submitters; accepted: the hash or "").
         */
        String json(long activeMask) {
            StringBuilder sb = new StringBuilder("[");
            for (long[] e : tallies.values()) {
                if (sb.length() > 1) {
                    sb.append(',');
                }
                StringBuilder hs = new StringBuilder("[");
                for (int j = 0; j < hashCount(e); j++) {
                    if (j > 0) {
                        hs.append(',');
                    }
                    hs.append(Json.obj().put("hash", hashHex(e, j))
                            .put("count", Long.bitCount(maskOf(e, j) & activeMask))
                            .raw("slots", Mints.slots(maskOf(e, j))).end());
                }
                sb.append(Json.obj().put("period", e[D_PERIOD])
                        .put("accepted", e[D_ACCEPTED] > 0 ? hashHex(e, (int) e[D_ACCEPTED] - 1) : "")
                        .raw("hashes", hs.append(']').toString()).raw("marked", Mints.slots(e[D_MARKED])).end());
            }
            return sb.append(']').toString();
        }

        private static String hashHex(long[] e, int i) {
            byte[] b = new byte[32];
            int o = D_HASHES + D_LEN * i;
            for (int k = 0; k < 32; k++) {
                b[k] = (byte) (e[o + k / 8] >>> (56 - 8 * (k % 8)));
            }
            return Hex.of(b);
        }
    }

    // =============================================================================================
    // Voting: community voters and the admission vote after activation (§5.4, §8.5, D18, D19)
    // =============================================================================================

    /** One registered voter as a view of its Voters record (getVoter, getVoters). Not state. */
    static final class Voter {
        int slot;
        String wallet;
        long registeredAt;
        int eligible;               // 1 true, 0 false, -1 unknown (the last accepted voters value)
        long lastPositiveDay;       // UTC day of the last accepted positive value, -1 = none
        long decidedDay;            // UTC day of the last accepted value, -1 = none

        /** getVoters entry (Decision 26): {"slot","wallet","registeredAt","eligible"}. */
        String json() {
            return Json.obj().put("slot", slot).put("wallet", wallet).put("registeredAt", registeredAt)
                    .put("eligible", eligible).end();
        }

        /** getVoter: the getVoters entry plus "lastPositiveDay". */
        String jsonFull() {
            return Json.obj().put("slot", slot).put("wallet", wallet).put("registeredAt", registeredAt)
                    .put("eligible", eligible).put("lastPositiveDay", lastPositiveDay).end();
        }
    }

    /**
     * Registered community node voters (§5.1 voters, D19, finding 3), compact (D24): one VR-byte
     * record per voter slot 0-1,023, indexed by slot (key32 ‖ registeredAt ‖ state ‖ lastPositiveDay
     * (int) ‖ decidedDay (int); state 0 = free slot, 1 unknown, 2 false, 3 true). A slot is stable
     * while its voter stays registered and is reused after an eviction; the attestation tallies of a
     * reused slot are cleared by the caller (Attest.clearSubject).
     *
     * Eligibility (§5.8 voters): positive at T active relayers, negative at more than half of them;
     * the latest decided day wins (a late acceptance of an older day changes nothing). A voter is
     * eligible on a day when its last value is true and was accepted positive in the 90 days before.
     * A voter accepted false, or without an accepted positive value for 90 days (counted from its
     * registration when it never had one), is evictable: when all 1,024 slots are taken a
     * registration evicts the oldest evictable voter (registration time, then slot), and with none
     * it is refused (`limit`).
     *
     * The static methods run the vote on a Relayer record in Normal (voteApplication, activate,
     * the vote clock); the outer class only adds the lifecycle state and the signer set.
     */
    static final class Voters implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int VR = 49;
        static final byte FREE = 0, UNKNOWN = 1, FALSE = 2, TRUE = 3;
        static final long STALE_DAYS = 90;

        byte[] recs = Recs.EMPTY;

        int slots() {
            return recs.length / VR;
        }

        private byte state(int s) {
            return s >= 0 && s < slots() ? recs[s * VR + 40] : FREE;
        }

        boolean used(int s) {
            return state(s) != FREE;
        }

        int count() {
            int n = 0;
            for (int s = 0; s < slots(); s++) {
                n += used(s) ? 1 : 0;
            }
            return n;
        }

        /** The slot of a registered key, or -1. */
        int findKey(byte[] k) {
            for (int s = 0; s < slots(); s++) {
                if (recs[s * VR + 40] != FREE && Recs.cmp(recs, s * VR, k, 32) == 0) {
                    return s;
                }
            }
            return -1;
        }

        /** The slot of a registered wallet, or -1 (also for a malformed address). */
        int find(String wallet) {
            byte[] k = wallet == null ? null : Addr.keyOrNull(wallet);
            return k == null ? -1 : findKey(k);
        }

        long registeredAt(int s) {
            return Recs.getLong(recs, s * VR + 32);
        }

        /** 1 true, 0 false, -1 unknown (also for a free slot). */
        int eligible(int s) {
            byte st = state(s);
            return st == TRUE ? 1 : st == FALSE ? 0 : -1;
        }

        long lastPositiveDay(int s) {
            return Recs.getInt(recs, s * VR + 41);
        }

        private long decidedDay(int s) {
            return Recs.getInt(recs, s * VR + 45);
        }

        /** Eligible on day: the last accepted value true, accepted positive in the 90 days before. */
        boolean eligibleOn(int s, long day) {
            return state(s) == TRUE && day - lastPositiveDay(s) < STALE_DAYS;
        }

        /** Accepted false, or no accepted positive value for 90 days (from its registration day if never). */
        boolean evictable(int s, long day) {
            byte st = state(s);
            if (st == FREE) {
                return false;
            }
            if (st == FALSE) {
                return true;
            }
            long last = lastPositiveDay(s);
            return (last < 0 ? registeredAt(s) / DAY_MS : last) + STALE_DAYS <= day;
        }

        /** register without open applications (unit tests of the table alone). */
        int register(String w, long now) {
            return register(w, now, null);
        }

        /**
         * registerVoter (§5.4): the wallet gets the lowest free slot, eligibility unknown; with all
         * MAX_VOTERS slots taken the oldest evictable voter is evicted and its slot reused; none →
         * `limit`. A voter whose vote is marked on an open (Applied) application of reg is never
         * evicted (fix round 1: evicted and admitted as a relayer, it could vote again on the same
         * application, since its voter bit would no longer be found). A wallet registers once
         * (`state`). Returns the slot.
         */
        int register(String w, long now, Registry reg) {
            byte[] k = Addr.key(w);
            if (findKey(k) >= 0) {
                throw err("state", "already a registered voter");
            }
            int slot = -1;
            for (int s = 0; s < slots() && slot < 0; s++) {
                if (!used(s)) {
                    slot = s;
                }
            }
            if (slot < 0 && slots() < MAX_VOTERS) {
                slot = slots();
                recs = Arrays.copyOf(recs, recs.length + VR);
            }
            if (slot < 0) {
                long day = now / DAY_MS;
                byte[] held = held(reg);
                for (int s = 0; s < slots(); s++) {
                    if (evictable(s, day) && (held[s >> 3] & (1 << (s & 7))) == 0
                            && (slot < 0 || registeredAt(s) < registeredAt(slot))) {
                        slot = s;
                    }
                }
                if (slot < 0) {
                    throw err("limit", "all " + MAX_VOTERS + " voter slots are taken by voters not evictable now");
                }
            }
            int o = slot * VR;
            System.arraycopy(k, 0, recs, o, 32);
            Recs.putLong(recs, o + 32, now);
            recs[o + 40] = UNKNOWN;
            Recs.putInt(recs, o + 41, -1);
            Recs.putInt(recs, o + 45, -1);
            return slot;
        }

        /** The voter slots with a vote marked on an open (Applied) application of reg (none when reg is null). */
        private static byte[] held(Registry reg) {
            byte[] held = new byte[MAX_VOTERS / 8];
            for (Relayer r : reg == null ? java.util.Collections.<Relayer>emptyList() : reg.relayers.values()) {
                if (r.status == RS_APPLIED && r.voted != null) {
                    for (int i = 0; i < held.length; i++) {
                        held[i] |= r.voted[i];
                    }
                }
            }
            return held;
        }

        /** No accepted positive value for 90 days (from its registration day if never): stale, whatever its state. */
        boolean stale(int s, long day) {
            if (!used(s)) {
                return false;
            }
            long last = lastPositiveDay(s);
            return (last < 0 ? registeredAt(s) / DAY_MS : last) + STALE_DAYS <= day;
        }

        /**
         * The lazy voter eviction (§5.1 voters, Decision 30; Task 18): frees, lowest slot first, at
         * most budget stale voters (no accepted positive value for 90 days, so also one accepted
         * false that long) whose vote is marked on no open application (the rule of register). A
         * voter accepted false more recently stays registered (getVoter shows eligible 0) until a
         * registration needs its slot (register evicts it then, as before). A freed slot is FREE
         * (getVoter answers ""); its pending voters tallies are cleared when register reuses it.
         * Free slots at the end of the table are dropped, so the table shrinks. Returns the voters
         * evicted. Never throws.
         */
        int evictStale(long now, Registry reg, int budget) {
            if (budget <= 0) {
                return 0;
            }
            long day = now / DAY_MS;
            byte[] held = null;
            int used = 0;
            for (int s = 0; s < slots() && used < budget; s++) {
                if (!stale(s, day)) {
                    continue;
                }
                if (held == null) {
                    held = held(reg);
                }
                if ((held[s >> 3] & (1 << (s & 7))) == 0) {
                    Arrays.fill(recs, s * VR, (s + 1) * VR, (byte) 0);     // FREE
                    used++;
                }
            }
            int keep = slots();
            while (keep > 0 && !used(keep - 1)) {
                keep--;
            }
            if (keep < slots()) {
                recs = Arrays.copyOf(recs, keep * VR);
            }
            return used;
        }

        /** An accepted voters value of day for slot: 1 true, 0 false; a day before the last decided one changes nothing. */
        void setEligibility(int s, int value, long day) {
            if (!used(s) || day < decidedDay(s)) {
                return;
            }
            int o = s * VR;
            recs[o + 40] = value == 1 ? TRUE : FALSE;
            Recs.putInt(recs, o + 45, (int) day);
            if (value == 1 && day > lastPositiveDay(s)) {
                Recs.putInt(recs, o + 41, (int) day);
            }
        }

        /** The voter of slot s as a view, or null when the slot is free. */
        Voter get(int s) {
            if (!used(s)) {
                return null;
            }
            Voter v = new Voter();
            v.slot = s;
            v.wallet = Base58.encode(Recs.slice(recs, s * VR, 32));
            v.registeredAt = registeredAt(s);
            v.eligible = eligible(s);
            v.lastPositiveDay = lastPositiveDay(s);
            v.decidedDay = decidedDay(s);
            return v;
        }

        String json(int s) {
            Voter v = get(s);
            return v == null ? "" : v.jsonFull();
        }

        /** getVoters(from, count): the registered voters with slot ≥ from, by slot, at most count (≤ MAX_LIST). */
        String list(int from, int count) {
            StringBuilder sb = new StringBuilder("[");
            int n = 0;
            for (int s = Math.max(0, from); s < slots() && n < Math.min(count, MAX_LIST); s++) {
                if (used(s)) {
                    sb.append(n++ > 0 ? "," : "").append(get(s).json());
                }
            }
            return sb.append(']').toString();
        }

        // ---- the vote on an application (static: the record lives in the Registry) --------------

        /**
         * Voters count when registered strictly before this (fix round 1): appliedAt for an
         * application made in Normal, the start of Normal for one carried over from Bootstrap
         * (openVotes), so every application after activation gets a community vote (D18).
         */
        static long voteStart(Relayer app) {
            return app.voteStart != 0L ? app.voteStart : app.appliedAt;
        }

        private static boolean votedSlot(Relayer app, int v) {
            return app.voted != null && (app.voted[v >> 3] & (1 << (v & 7))) != 0;
        }

        private static void markSlot(Relayer app, int v) {
            if (app.voted == null) {
                app.voted = new byte[MAX_VOTERS / 8];
            }
            app.voted[v >> 3] |= (byte) (1 << (v & 7));
        }

        /** The vote data of an application, dropped once it is decided (Active or Rejected). */
        static void dropVotes(Relayer app) {
            app.voted = null;
            app.votedRelayerMask = 0L;
            app.yesRelayerMask = 0L;
        }

        /**
         * voteApplication (§5.4; the caller checks the lifecycle state): the applicant is Applied
         * (`state`) and now < voteEnd (`time`); not the applicant's own node wallet (`vote`). An Active
         * relayer votes as a relayer: its yes counts while it is Active (D19). Anyone else votes as
         * a registered voter, registered before voteStart (finding 5c) and eligible now (`vote`): its
         * yes stays counted if it later loses eligibility (D18). One vote per wallet, final (`vote`):
         * a wallet that is both a voter and a relayer holding a slot is marked on both sides. When
         * the vote makes the rule hold, passedAt is recorded (the vote passes as soon as both thirds
         * hold, D19).
         */
        static void vote(Relayer app, Voters vs, Registry reg, String wallet, boolean yes, long now) {
            vote(app, vs, reg, wallet, yes, now, -1L);
        }

        /**
         * vote while a pause that began at pausedSince is open (-1 = not paused): the end is checked
         * as extended by the time paused so far when the vote was still running at the pause start
         * (Task 10 ruling), the end onUnpause will store.
         */
        static void vote(Relayer app, Voters vs, Registry reg, String wallet, boolean yes, long now, long pausedSince) {
            if (app == null || app.status != RS_APPLIED) {
                throw err("state", "not an open application");
            }
            long end = app.voteEnd;
            if (pausedSince >= 0L && end > pausedSince && now > pausedSince) {
                end += now - pausedSince;
            }
            if (now >= end) {
                throw err("time", "the vote ended at " + end);
            }
            if (wallet.equals(app.nodeWallet)) {
                throw err("vote", "no vote on the own application");
            }
            Relayer r = reg.byNodeWallet(wallet);
            long rbit = r != null && r.slot >= 0 ? 1L << r.slot : 0L;
            int v = vs.find(wallet);
            if ((app.votedRelayerMask & rbit) != 0 || (v >= 0 && votedSlot(app, v))) {
                throw err("vote", "one vote per wallet, final");
            }
            if (r != null && r.status == RS_ACTIVE) {
                app.votedRelayerMask |= rbit;
                if (yes) {
                    app.yesRelayerMask |= rbit;
                    app.votesYesRelayers++;
                }
            } else {
                if (v < 0) {
                    throw err("vote", "not a registered voter nor an active relayer");
                }
                if (vs.registeredAt(v) >= voteStart(app)) {
                    throw err("vote", "voter registered after the application");
                }
                if (!vs.eligibleOn(v, now / DAY_MS)) {
                    throw err("vote", "voter not eligible (voters attestation)");
                }
                app.votedRelayerMask |= rbit;
                if (yes) {
                    app.votesYesVoters++;
                }
            }
            if (v >= 0) {
                markSlot(app, v);
            }
            if (!yes) {
                app.votesNo++;
            }
            if (app.passedAt == 0L && passes(tally(app, vs, reg, now))) {
                app.passedAt = now;
            }
        }

        /**
         * {yesRelayers, N, yesTotal, E} of §5.4 activate (D19): N the Active relayers, yesRelayers
         * their yes votes; E the voters registered before voteStart and eligible now, together with
         * the Active relayers, each wallet once; yesTotal the voters' yes votes (kept, D18) plus
         * yesRelayers (disjoint: a wallet votes once, on one side).
         */
        static int[] tally(Relayer app, Voters vs, Registry reg, long now) {
            long day = now / DAY_MS;
            long active = reg.activeMask();
            int n = Long.bitCount(active);
            int yesRelayers = Long.bitCount(app.yesRelayerMask & active);
            long start = voteStart(app);
            int e = n;
            for (int s = 0; s < vs.slots(); s++) {
                if (vs.eligibleOn(s, day) && vs.registeredAt(s) < start) {
                    e++;
                }
            }
            for (Relayer r : reg.relayers.values()) {
                if (r.status == RS_ACTIVE) {
                    int s = vs.find(r.nodeWallet);
                    if (s >= 0 && vs.eligibleOn(s, day) && vs.registeredAt(s) < start) {
                        e--;
                    }
                }
            }
            return new int[] {yesRelayers, n, app.votesYesVoters + yesRelayers, e};
        }

        /**
         * D19: yesRelayers ≥ ceil(N/3) and yesTotal ≥ ceil(E/3), with at least one relayer yes and
         * one yes in all (so no admission without an Active relayer's yes, I18).
         */
        static boolean passes(int[] t) {
            return t[0] >= Math.max(1, (t[1] + 2) / 3) && t[2] >= Math.max(1, (t[3] + 2) / 3);
        }

        /**
         * activate(relayerId) (§5.4, §8.5 step 6; the caller checks Normal and not paused): Applied
         * (`state`). Not passed: before voteEnd the rule is evaluated (passedAt when it holds, else
         * `vote`); from voteEnd on the application is Rejected (bond withdrawable 7 days later). Passed:
         * with the conditions accepted true on today or yesterday (the last decided day all true,
         * Decision 23) and N < 64 the relayer is Active (the caller records the signer set);
         * otherwise "passed" and later calls retry until passedAt + 90 days, then Rejected. No cap
         * check (D20). Returns "Active", "passed" or "Rejected".
         */
        static String activate(Relayer app, Voters vs, Registry reg, long now) {
            if (app == null || app.status != RS_APPLIED) {
                throw err("state", "not an open application");
            }
            if (app.voteEnd == 0L) {                // requirement a: no application stays without a clock
                app.voteStart = now;
                app.voteEnd = now + VOTE_MS;
            }
            if (app.passedAt == 0L) {
                if (now >= app.voteEnd) {
                    reject(app, now);
                    return "Rejected";
                }
                int[] t = tally(app, vs, reg, now);
                if (!passes(t)) {
                    throw err("vote", "not passed: relayers " + t[0] + " of " + t[1] + ", in all " + t[2] + " of "
                            + t[3] + " (one third of each needed)");
                }
                app.passedAt = now;
            }
            if (now >= app.passedAt + PASSED_RETRY_MS) {
                reject(app, now);
                return "Rejected";
            }
            long today = now / DAY_MS;
            boolean fresh = app.conditionsOkSince != 0L && app.conditionsFailSince == 0L
                    && app.condAcceptedDay >= today - 1;
            if (!fresh || reg.activeCount() >= MAX_RELAYERS) {
                return "passed";
            }
            app.status = RS_ACTIVE;
            app.activatedAt = now;
            app.activeSince = now;
            app.inactiveReasons = 0;
            app.inactiveSince = 0L;
            app.divergentSince = 0L;
            dropVotes(app);
            return "Active";
        }

        /** Rejected: terminal, the slot is free again (cleared when reused, Decision 8); the bond waits 7 days. */
        static void reject(Relayer app, long now) {
            app.status = RS_REJECTED;
            app.rejectedAt = now;
            app.slot = -1;
            dropVotes(app);
        }

        /**
         * Requirement a of Task 10 and fix round 1: applicants left Applied by Bootstrap get their
         * vote from the start of Normal: voteStart = now (voters registered before now count), 14 days.
         */
        static void openVotes(Registry reg, long now) {
            for (Relayer r : reg.relayers.values()) {
                if (r.status == RS_APPLIED && r.voteEnd == 0L) {
                    r.voteStart = now;
                    r.voteEnd = now + VOTE_MS;
                }
            }
        }

        /**
         * The vote clock stops while paused (finding 9): at the end of a pause [start, end) every
         * open application whose vote was still running at start gets voteEnd += end − start (Task
         * 14 calls it). The 90 days of activate retries after a passed vote stop too (Task 10
         * ruling): passedAt moves by the paused time after max(start, passedAt).
         */
        static void onUnpause(Registry reg, long start, long end) {
            if (end <= start) {
                return;
            }
            for (Relayer r : reg.relayers.values()) {
                if (r.status == RS_APPLIED && r.voteEnd > start) {
                    r.voteEnd += end - start;
                }
                if (r.status == RS_APPLIED && r.passedAt != 0L && r.passedAt + PASSED_RETRY_MS > start) {
                    r.passedAt += end - Math.max(start, r.passedAt);
                }
            }
        }

        /** A relayer slot given to a new record (Decision 8): the old holder's votes leave every open application. */
        static void clearRelayerSlot(Registry reg, int slot) {
            long keep = ~(1L << slot);
            for (Relayer r : reg.relayers.values()) {
                r.votedRelayerMask &= keep;
                r.yesRelayerMask &= keep;
            }
        }

        /** getApplication(id) (Task 10): the vote of a relayer record at now. */
        static String json(Relayer app, Voters vs, Registry reg, long now) {
            int[] t = tally(app, vs, reg, now);
            return Json.obj().put("id", app.id).put("status", Relayer.STATUS[app.status]).put("appliedAt", app.appliedAt)
                    .put("voteStart", voteStart(app)).put("voteEnd", app.voteEnd).put("passedAt", app.passedAt).put("rejectedAt", app.rejectedAt)
                    .put("votesYesRelayers", app.votesYesRelayers).put("votesYesVoters", app.votesYesVoters)
                    .put("votesNo", app.votesNo).put("yesRelayers", t[0]).put("n", t[1]).put("yesTotal", t[2])
                    .put("e", t[3]).put("needRelayers", Math.max(1, (t[1] + 2) / 3))
                    .put("needTotal", Math.max(1, (t[3] + 2) / 3)).put("passes", passes(t)).end();
        }
    }

    // =============================================================================================
    // Proofs: slashing by proof of a false withdrawal signature (§8.8, Decisions 11, 13; D4)
    // =============================================================================================

    /**
     * Pure rules of proveFalseSignature. A signature over Claim data is false when no withdrawal
     * the contract recorded or may still record has that hash:
     * <ol>
     * <li>id ≥ nextWithdrawalId + PROOF_MARGIN (unsigned: the vault's uint64), M2;</li>
     * <li>a kept record whose hash differs, once now − record.time ≥ proofDepthMs (Decision 11);</li>
     * <li>a compacted id whose true leaf, proven by merklePath to the stored root, differs
     * (Decision 13 with the D24 folds; Withdrawals.provenLeaf).</li>
     * </ol>
     * A correct signature is never provable: its hash is the record's (rule 2) or the leaf the
     * root commits to at that index (rule 3, a path of fixed length: a different verifying leaf
     * needs a keccak collision), and its id is below nextWithdrawalId (rule 1).
     */
    static final class Proof {
        private Proof() {
        }

        /** proofDepth (blocks) = max(100, 10 x creditsConfirmations), §8.8 F12. */
        static long depthBlocks(long creditsConfirmations) {
            return Math.max(100L, 10L * creditsConfirmations);
        }

        /** proofDepth as time (Decision 11): blocks x 2,000 ms. */
        static long depthMs(long creditsConfirmations) {
            return depthBlocks(creditsConfirmations) * PROOF_BLOCK_MS;
        }

        /**
         * hashStruct(Claim) of the signed data, for every claim the vault's _validateClaim accepts:
         * kind 0 (creditsTo and fallback "", `address` otherwise) or 1 (`proof` for any other kind);
         * amount positive with at most 6 decimals, any uint256 of 10^-6 units (`amount`).
         */
        static byte[] claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback) {
            if (kind != Eip712.KIND_EVM && kind != Eip712.KIND_MIGRATION) {
                throw err("proof", "claim kind " + kind + ": the vault refuses it");
            }
            if (amount == null || amount.signum() <= 0) {
                throw err("amount", "a claim amount is positive with at most 6 decimals");
            }
            Amt.sane(amount, 72, "claim amount");      // (2^256 - 1) / 10^6 has 72 integer digits
            BigInteger units = amount.setScale(6, RoundingMode.UNNECESSARY).unscaledValue();
            if (units.bitLength() > 256) {
                throw err("amount", "not a uint256");
            }
            if (kind == Eip712.KIND_EVM) {
                if (!"".equals(creditsTo) || !"".equals(fallback)) {
                    throw err("address", "creditsTo and fallback of a kind-0 claim are empty");
                }
                return Eip712.hashClaimUnits(id, kind, to, units, null, null);
            }
            return Eip712.hashClaimUnits(id, kind, to, units, Addr.credits(creditsTo), fallback);
        }

        /** The signer of digest (0x + 40 hex); a malformed, invalid or high-s signature, or v ∉ {27, 28}: `proof`. */
        static String signer(byte[] digest, String sigHex) {
            String s = Secp.recoverAddress(digest, Hex.bytes(sigHex, 65, "proof"));
            if (s == null || s.isEmpty()) {
                throw err("proof", "no signer recovered (invalid or high-s signature)");
            }
            return s;
        }

        /**
         * The relayer whose signer key (current or rotated, M1) this is, while it holds a bond:
         * bondCs > 0 and not Exited, Slashed or Cancelled (any record not yet compacted: Applied,
         * Active, Inactive, Exiting, Rejected). Otherwise `proof`.
         */
        static Relayer slashable(Registry reg, String signer) {
            SignerUse use = reg.signerUse(signer);
            Relayer r = use == null ? null : reg.byId(use.relayerId);
            if (r == null) {
                throw err("proof", "signer " + signer + " belongs to no relayer record");
            }
            if (r.bondCs == null || r.bondCs.signum() <= 0 || r.status == RS_EXITED || r.status == RS_SLASHED
                    || r.status == RS_CANCELLED) {
                throw err("proof", "relayer " + r.id + " holds no bond");
            }
            return r;
        }

        /**
         * The three rules (class comment). merklePath is "" unless id is compacted (`proof`
         * otherwise); a compacted id needs a verifying path (`proof`). False = not shown false.
         */
        static boolean isFalse(long id, byte[] signedHash, Withdrawals w, long now, long proofDepthMs,
                               String merklePath) {
            long next = w.next();
            if (Long.compareUnsigned(id, next + PROOF_MARGIN) >= 0) {
                return true;
            }
            if (id >= next) {
                return false;               // inside the margin: not provable
            }
            if (id >= w.firstKept()) {
                if (merklePath != null && !merklePath.isEmpty()) {
                    throw err("proof", "merklePath is given only for a compacted withdrawal");
                }
                WRecord r = w.get(id);
                return !Arrays.equals(r.hash, signedHash) && now - r.time >= proofDepthMs;
            }
            return !Arrays.equals(w.provenLeaf(id, merklePath), signedHash);
        }
    }

    /**
     * What governance reads and changes: the other areas, passed by the caller (not state: built per
     * call by the contract, by hand in GovTest).
     */
    static final class World {
        final Params params;
        final Life life;
        final Registry reg;
        final PauseState pause;
        final Mints mints;
        final CsBook cs;
        final String self;          // this contract's address (refused as a migration target)

        World(Params params, Life life, Registry reg, PauseState pause, Mints mints, CsBook cs, String self) {
            this.params = params;
            this.life = life;
            this.reg = reg;
            this.pause = pause;
            this.mints = mints;
            this.cs = cs;
            this.self = self;
        }
    }

    /** A proposal as Gov shows it (a view: Gov keeps packed records). */
    static final class Proposal {
        long id;
        int kindCode;
        String kind;
        String key;
        String value;
        long creator;               // relayer id; -1 = created by the contract (auto)
        long created;
        long votingEnd;
        long passedAt;
        long executedAt;
        long yesMask;
        long noMask;
        boolean twoThirds;
        boolean riskLowering;       // at propose; re-checked at execution
        boolean auto;
        boolean failed;             // not passed at its voting end
        byte[] payees;              // reserve reimbursement: key32 ‖ CS units, sorted by key (null = none)

        long base() {
            return Math.max(passedAt, votingEnd);
        }

        /** open, passed, executed, failed or expired at now (§8.7). */
        String status(long now) {
            if (executedAt > 0L) {
                return "executed";
            }
            if (failed || (passedAt == 0L && now >= votingEnd)) {
                return "failed";
            }
            if (passedAt == 0L) {
                return "open";
            }
            return now > base() + Gov.DELAY_MS + Gov.EXEC_MS ? "expired" : "passed";
        }

        boolean closed(long now) {
            String s = status(now);
            return !"open".equals(s) && !"passed".equals(s);
        }

        /** When it closed (executed, failed at the voting end, expired at the window end). */
        long closedAt() {
            if (executedAt > 0L) {
                return executedAt;
            }
            return passedAt == 0L ? votingEnd : base() + Gov.DELAY_MS + Gov.EXEC_MS;
        }
    }

    /**
     * Governance (§8.7, §5.4 propose/vote/execute, §5.10, §8.8 D4, §11; D20, D21, D22; Decisions 16,
     * 22, 26, 27). Active relayers propose (at most MAX_OPEN open) and vote (slot masks, changeable
     * until votingEnd = created + 14 days); passedAt is recorded at the first call where the yes
     * votes of the Active relayers of that moment pass: more than half, or ceil(2N/3) for the
     * two-thirds kinds (cap, bond, reserve, minDeposit, and the minWithdrawal parameter, §11). A
     * proposal not passed at its voting end has failed. Execution (anyone) re-checks the votes and
     * every hard cap, in [max(passedAt, votingEnd) + 7 d, + 21 d], or from passedAt for the
     * risk-lowering kinds (a lower cap or price, a retired version, the block) and admitVersion
     * (Decision 16). While paused only the risk-lowering kinds and the conflict resolution execute
     * (the mint-mismatch pause ends only through it). Closed proposals are removed 21 days after
     * they closed (lazy). The automatic pay-prover proposal (N10) is created by the lazy update.
     *
     * Storage (D24): one packed byte[] per proposal: H header bytes (id, creator, created, passedAt,
     * executedAt, yes mask, no mask as longs; kind, flags, key and value lengths as bytes), the key
     * and value text (ASCII), then the reserve payees (RESERVE_PAYEE bytes each). At most
     * MAX_PROPOSALS records: a new one evicts a closed one (failed or expired first, then the oldest
     * executed); MAX_OPEN relayer proposals and MAX_AUTO_OPEN automatic ones are open at a time.
     */
    static final class Gov implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final long VOTING_MS = 14L * DAY_MS;
        static final long DELAY_MS = 7L * DAY_MS;
        static final long EXEC_MS = 21L * DAY_MS;
        static final long KEEP_CLOSED_MS = 21L * DAY_MS;
        static final long RAISE_MS = 7L * DAY_MS;          // cap and price raises: at most x2 per 7 days (§11)
        static final long VERSION_GRACE_MS = 14L * DAY_MS;  // retireVersion grace (Decision 16)
        static final long EXCESS_MS = 30L * DAY_MS;         // D21
        static final int MAX_OPEN = 32;                     // open relayer proposals (§5.1)
        static final int MAX_OPEN_PER_CREATOR = 3;          // fix round 1: one relayer cannot hold the table
        static final int RESERVED_OPEN = 4;                 // the last open slots: risk-lowering, block, conflict
        static final int MAX_AUTO_OPEN = 4;                 // open automatic pay-prover proposals
        static final int MAX_PROPOSALS = 48;                // records kept, open and closed
        static final int MAX_KEY = 80;
        static final int MAX_VALUE = 120;
        static final int MAX_RESERVE_PAYEES = 16;           // per reimbursement proposal (spec 100; D24)
        static final int MAX_RESERVE_LISTS = 4;             // proposals holding a payee list
        static final int RESERVE_PAYEE = 40;                // key32 ‖ CS units
        static final int MAX_WEI_DIGITS = 30;

        static final String[] KINDS = {"param", "admitVersion", "retireVersion", "price", "cap", "bond", "block",
            "migration", "conflict", "reserve", "gasParams", "minDeposit"};
        static final int K_PARAM = 0, K_ADMIT = 1, K_RETIRE = 2, K_PRICE = 3, K_CAP = 4, K_BOND = 5, K_BLOCK = 6,
                K_MIGRATION = 7, K_CONFLICT = 8, K_RESERVE = 9, K_GAS = 10, K_MIN_DEPOSIT = 11;
        static final String[] GAS_KEYS = {"gasFee", "gasPoolTarget", "maxRefundPerTx", "maxRefundGasPrice",
            "maxRefundPerHour"};
        /** The vault's GasPoolLib limits in wei: 0.1 POL, 500 POL, 5 POL, 5,000 gwei, 25 POL (§11, F3). */
        static final BigInteger[] GAS_CAPS = {new BigInteger("100000000000000000"),
            new BigInteger("500000000000000000000"), new BigInteger("5000000000000000000"),
            new BigInteger("5000000000000"), new BigInteger("25000000000000000000")};

        // record layout
        static final int ID = 0, CREATOR = 8, CREATED = 16, PASSED = 24, EXECUTED = 32, YES = 40, NO = 48,
                KIND = 56, FLAGS = 57, KLEN = 58, VLEN = 59, SEQ = 60, H = 68;
        static final int F_AUTO = 1, F_LOWER = 2, F_TWO = 4, F_FAILED = 8;

        final TreeMap<Long, byte[]> props = new TreeMap<>();
        long nextId;
        long capRaisedAt;           // last executed cap raise
        long priceRaisedAt;         // last executed conservative-price raise
        BigDecimal lastCap;         // the last executed cap and daily cap (null = none): raises, lowering and
        BigDecimal lastDailyCap;    // x2 compare to the stricter of them and the attested view (fix round 1)
        final long[] seq = new long[KINDS.length];   // executed vault actions per kind (getApproved seq)

        /** A proposal's value parsed and checked against the hard caps now. */
        static final class Parsed {
            BigDecimal a;
            BigDecimal b;
            BigInteger[] gas;
            long ref;               // deposit id (conflict), relayer id (reserve)
            boolean lowering;
        }

        static int kindCode(String kind) {
            for (int i = 0; i < KINDS.length; i++) {
                if (KINDS[i].equals(kind)) {
                    return i;
                }
            }
            throw err("mismatch", "unknown proposal kind " + kind);
        }

        /** Kinds the vault must apply (getApproved). */
        static boolean vaultKind(int kind) {
            return kind == K_CAP || kind == K_BLOCK || kind == K_MIGRATION || kind == K_GAS || kind == K_MIN_DEPOSIT;
        }

        /** The purpose of a reserve value: return, prover, or reimburse (value `reimburse|0x<list hash>`). */
        static String purpose(String value) {
            int bar = value.indexOf('|');
            return bar < 0 ? value : value.substring(0, bar);
        }

        static boolean reimburse(Proposal p) {
            return p.kindCode == K_RESERVE && "reimburse".equals(purpose(p.value));
        }

        static boolean twoThirds(int kind, String key) {
            return kind == K_CAP || kind == K_BOND || kind == K_RESERVE || kind == K_MIN_DEPOSIT
                    || (kind == K_PARAM && "minWithdrawal".equals(key));
        }

        // ---- the packed record --------------------------------------------------------------------

        static Proposal decode(byte[] e) {
            Proposal p = new Proposal();
            p.id = Recs.getLong(e, ID);
            p.creator = Recs.getLong(e, CREATOR);
            p.created = Recs.getLong(e, CREATED);
            p.votingEnd = p.created + VOTING_MS;
            p.passedAt = Recs.getLong(e, PASSED);
            p.executedAt = Recs.getLong(e, EXECUTED);
            p.yesMask = Recs.getLong(e, YES);
            p.noMask = Recs.getLong(e, NO);
            p.kindCode = e[KIND];
            p.kind = KINDS[p.kindCode];
            int f = e[FLAGS];
            p.auto = (f & F_AUTO) != 0;
            p.riskLowering = (f & F_LOWER) != 0;
            p.twoThirds = (f & F_TWO) != 0;
            p.failed = (f & F_FAILED) != 0;
            int kl = e[KLEN] & 0xff;
            int vl = e[VLEN] & 0xff;
            p.key = new String(e, H, kl, java.nio.charset.StandardCharsets.US_ASCII);
            p.value = new String(e, H + kl, vl, java.nio.charset.StandardCharsets.US_ASCII);
            int off = H + kl + vl;
            p.payees = e.length > off ? Arrays.copyOfRange(e, off, e.length) : null;
            return p;
        }

        private static int flags(byte[] e) {
            return e[FLAGS];
        }

        private static long votingEnd(byte[] e) {
            return Recs.getLong(e, CREATED) + VOTING_MS;
        }

        Proposal proposal(long id) {
            byte[] e = props.get(id);
            return e == null ? null : decode(e);
        }

        /** The yes votes of the Active relayers pass: > N/2, or ≥ ceil(2N/3) for a two-thirds kind (N ≥ 1). */
        boolean passes(Proposal p, long activeMask, int n) {
            return passes(p.yesMask, p.twoThirds, activeMask, n);
        }

        static boolean passes(long yesMask, boolean two, long activeMask, int n) {
            if (n <= 0) {
                return false;
            }
            int yes = Long.bitCount(yesMask & activeMask);
            return two ? yes >= Registry.twoThirds(n) : 2 * yes > n;
        }

        /** The execution window {start, end} (inclusive) as decided at propose; {-1, -1} before passedAt. */
        long[] window(Proposal p) {
            if (p.passedAt == 0L) {
                return new long[]{-1L, -1L};
            }
            long end = p.base() + DELAY_MS + EXEC_MS;
            boolean now = p.riskLowering || p.kindCode == K_ADMIT;
            return new long[]{now ? p.passedAt : p.base() + DELAY_MS, end};
        }

        // ---- values -------------------------------------------------------------------------------

        /** A plain decimal (digits, at most one '.', ≤ 6 decimals, ≤ 20 integer digits); `mismatch` otherwise. */
        static BigDecimal dec(String s, String what) {
            int dot = -1;
            if (s.isEmpty() || s.length() > 30) {
                throw err("mismatch", what + ": a decimal number");
            }
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if (c == '.' && dot < 0 && i > 0 && i < s.length() - 1) {
                    dot = i;
                } else if (c < '0' || c > '9') {
                    throw err("mismatch", what + ": a decimal number without sign or exponent");
                }
            }
            if ((dot >= 0 && s.length() - dot - 1 > 6) || (dot < 0 ? s.length() : dot) > 20) {
                throw err("mismatch", what + ": at most 20 digits and 6 decimals");
            }
            BigDecimal v = new BigDecimal(s);
            Amt.sane(v, 20, what);
            return v;
        }

        /** A wei amount: a decimal integer of 1-30 digits without leading zeros; `mismatch` otherwise. */
        static BigInteger wei(String s) {
            if (s.isEmpty() || s.length() > MAX_WEI_DIGITS || (s.length() > 1 && s.charAt(0) == '0')) {
                throw err("mismatch", "a wei amount is a decimal integer");
            }
            for (int i = 0; i < s.length(); i++) {
                if (s.charAt(i) < '0' || s.charAt(i) > '9') {
                    throw err("mismatch", "a wei amount is a decimal integer");
                }
            }
            return new BigInteger(s);
        }

        private static void empty(String s, String what) {
            if (!s.isEmpty()) {
                throw err("mismatch", what + " is empty for this kind");
            }
        }

        private static String[] split(String v, int n, String format) {
            String[] f = v.split("\\|", -1);
            if (f.length != n) {
                throw err("mismatch", format);
            }
            return f;
        }

        /**
         * The value of a proposal parsed and checked now, at propose and again at execute: every hard
         * cap of §11 (`cap`), the state rules (`state`), the formats (`mismatch`, `address`, `limit`).
         * Changes nothing.
         */
        Parsed parse(int kind, String key, String value, World w, long now) {
            Parsed x = new Parsed();
            switch (kind) {
                case K_PARAM: {
                    if (!Params.isKey(key) || "minDeposit".equals(key)) {
                        throw err("mismatch", "unknown parameter " + key + " (minDeposit has its own kind)");
                    }
                    x.a = dec(value, key);
                    w.params.validate(key, x.a);
                    return x;
                }
                case K_ADMIT: {
                    empty(value, "value");
                    if (key.isEmpty() || key.length() > MAX_VERSION_LENGTH) {
                        throw err("mismatch", "a version of 1 to " + MAX_VERSION_LENGTH + " characters");
                    }
                    Long r = w.life.versions.get(key);
                    if (r != null && r == Long.MAX_VALUE) {
                        throw err("state", "version admitted already");
                    }
                    if (r == null && w.life.versions.size() >= MAX_VERSIONS) {
                        throw err("limit", "at most " + MAX_VERSIONS + " versions");
                    }
                    return x;
                }
                case K_RETIRE: {
                    empty(value, "value");
                    Long r = w.life.versions.get(key);
                    if (r == null || r != Long.MAX_VALUE) {
                        throw err("state", "not an admitted version");
                    }
                    x.lowering = true;
                    return x;
                }
                case K_PRICE: {
                    empty(key, "key");
                    x.a = dec(value, "price");
                    BigDecimal cur = w.life.conservativePrice;
                    if (cur == null) {
                        throw err("state", "no conservative price before the link");
                    }
                    if (x.a.signum() <= 0 || x.a.compareTo(cur.add(cur)) > 0) {
                        throw err("cap", "a price above 0 and at most twice the current " + cur.toPlainString());
                    }
                    boolean raise = x.a.compareTo(cur) > 0;
                    if (raise && priceRaisedAt > 0L && now < priceRaisedAt + RAISE_MS) {
                        throw err("cap", "the price is raised at most x2 per 7 days");
                    }
                    x.lowering = x.a.compareTo(cur) < 0;
                    return x;
                }
                case K_CAP: {
                    empty(key, "key");
                    String[] f = split(value, 2, "cap|dailyCap");
                    x.a = dec(f[0], "cap").setScale(6);
                    x.b = dec(f[1], "dailyCap").setScale(6);
                    VaultView vv = w.life.vaultView;
                    if (vv == null) {
                        throw err("state", "no vault before the link");
                    }
                    if (x.a.signum() <= 0 || x.b.signum() <= 0) {
                        throw err("cap", "cap and dailyCap are positive");
                    }
                    if (x.a.compareTo(MAX_CAP) > 0) {
                        throw err("cap", "cap above MAX_CAP");
                    }
                    if (x.a.compareTo(FOUNDER_CAP) > 0 && w.reg.foundersReachT(now)) {
                        throw err("cap", "cap above 20,000 while the founders reach T (H4)");
                    }
                    if (Amt.units(x.b).compareTo(Amt.units(x.a).divide(BigInteger.valueOf(5))) > 0) {
                        throw err("cap", "dailyCap above cap / 5");
                    }
                    BigDecimal bc = lastCap == null ? vv.cap : vv.cap.min(lastCap);
                    BigDecimal bd = lastDailyCap == null ? vv.dailyCap : vv.dailyCap.min(lastDailyCap);
                    if (x.a.compareTo(bc.add(bc)) > 0 || x.b.compareTo(bd.add(bd)) > 0) {
                        throw err("cap", "an increase is at most x2 of the stricter of the attested and the last"
                                + " approved cap and daily cap");
                    }
                    boolean raise = x.a.compareTo(bc) > 0 || x.b.compareTo(bd) > 0;
                    if (raise && capRaisedAt > 0L && now < capRaisedAt + RAISE_MS) {
                        throw err("cap", "the cap is raised at most x2 per 7 days");
                    }
                    x.lowering = !raise;
                    return x;
                }
                case K_BOND: {
                    empty(key, "key");
                    x.a = dec(value, "bond");
                    if (x.a.compareTo(BigDecimal.valueOf(MIN_BOND)) < 0 || x.a.compareTo(Amt.MAX_CS) > 0) {
                        throw err("cap", "a bond of " + MIN_BOND + " to " + Amt.MAX_CS.toPlainString() + " CS");
                    }
                    return x;
                }
                case K_BLOCK: {
                    empty(key, "key");
                    empty(value, "value");
                    if (w.life.blocked) {
                        throw err("state", "blocked already");
                    }
                    x.lowering = true;
                    return x;
                }
                case K_MIGRATION: {
                    VaultView vv = w.life.vaultView;
                    // §8.10 step 6: only after steps 1-3: blocked, and the vault's withdrawOnly attested
                    // while blocked (blockDepositLimit recorded) and still shown
                    if (!w.life.blocked || vv == null || !vv.withdrawOnly || w.life.blockDepositLimit < 0) {
                        throw err("state", "a migration needs the block and the vault in withdrawOnly (Decision 27)");
                    }
                    if (w.life.migrationAt > 0L) {
                        throw err("state", "the migration is set");
                    }
                    if (Addr.isZero(Addr.credits(key)) || key.equals(w.self)) {
                        throw err("address", "the new Credits contract is neither all zero (Decision 28) nor this one");
                    }
                    String v = Addr.evm(value);
                    if (v.equals(USDC_TOKEN) || (w.life.link != null && v.equals(w.life.link.vault))) {
                        throw err("address", "the new vault is neither the USDC token nor this vault");
                    }
                    return x;
                }
                case K_CONFLICT: {
                    x.ref = Life.number(key);
                    String[] c = w.mints.conflicts.get(x.ref);
                    if (c == null) {
                        throw err("state", "no mint conflict for deposit " + key);
                    }
                    if (!value.equals(c[0]) && !value.equals(c[1])) {
                        throw err("mismatch", "the value is one of the data hashes approved by T relayers (Decision 22)");
                    }
                    return x;
                }
                case K_RESERVE: {
                    if ("pool".equals(key)) {           // the pooled reserve of compacted records (fix round 1)
                        x.ref = Registry.POOL;
                        if (!"reimburse".equals(purpose(value)) || value.length() != 10 + 66 || value.charAt(9) != '|') {
                            throw err("mismatch", "the pooled reserve is spent by reimburse|0x<list hash> only");
                        }
                        Hex.bytes(value.substring(10), 32, "mismatch");
                        if (w.reg.pooledReserveCs.signum() <= 0) {
                            throw err("state", "the pooled reserve is empty");
                        }
                        return x;
                    }
                    x.ref = Life.number(key);
                    Relayer r = w.reg.relayers.get(x.ref);
                    if (r == null || r.status != RS_SLASHED || r.reserveCs == null) {
                        throw err("state", "relayer " + key + " has no slash reserve");
                    }
                    if ("return".equals(value)) {
                        if (r.appealHash == null || r.reserveCs.signum() <= 0) {
                            throw err("state", "a return needs an appeal and a reserve");
                        }
                    } else if ("prover".equals(value)) {
                        if (r.proverShare == null || r.proverShare.signum() <= 0 || r.prover == null) {
                            throw err("state", "no prover share left");
                        }
                    } else if ("reimburse".equals(purpose(value))) {
                        if (value.length() != 10 + 66 || value.charAt(9) != '|') {
                            throw err("mismatch", "reimburse|0x<keccak of the reservePayees payload>");
                        }
                        Hex.bytes(value.substring(10), 32, "mismatch");
                        if (r.reserveCs.subtract(r.proverShare).signum() <= 0) {
                            throw err("state", "nothing left besides the prover share");
                        }
                    } else {
                        throw err("mismatch", "a reserve use is return, prover or reimburse|0x<list hash>");
                    }
                    return x;
                }
                case K_GAS: {
                    empty(key, "key");
                    String[] f = split(value, 5, "gasFee|gasPoolTarget|maxRefundPerTx|maxRefundGasPrice|maxRefundPerHour");
                    x.gas = new BigInteger[5];
                    for (int i = 0; i < 5; i++) {
                        x.gas[i] = wei(f[i]);
                    }
                    for (int i = 0; i < 5; i++) {
                        if (x.gas[i].compareTo(GAS_CAPS[i]) > 0) {
                            throw err("cap", GAS_KEYS[i] + " above " + GAS_CAPS[i] + " wei");
                        }
                    }
                    return x;
                }
                default: {                      // K_MIN_DEPOSIT (D22)
                    empty(key, "key");
                    x.a = dec(value, "minDeposit");
                    w.params.validate("minDeposit", x.a);
                    return x;
                }
            }
        }

        // ---- propose, vote, execute ---------------------------------------------------------------

        /**
         * propose (§5.4) by an Active relayer (`not relayer`): kind, key ≤ 80 and value ≤ 120
         * printable ASCII characters (`limit`, `mismatch`), checked by parse; at most MAX_OPEN open
         * relayer proposals (`limit`). Returns the id.
         */
        long propose(String kind, String key, String value, Relayer creator, long now, World w) {
            if (creator == null || creator.status != RS_ACTIVE || creator.slot < 0) {
                throw err("not relayer", "only an active relayer proposes");
            }
            int k = kindCode(kind);
            String ky = key == null ? "" : key;
            String v = value == null ? "" : value;
            text(ky, MAX_KEY, "key");
            text(v, MAX_VALUE, "value");
            Parsed x = parse(k, ky, v, w, now);
            int open = 0;
            int mine = 0;
            for (byte[] e : props.values()) {
                if ((flags(e) & F_AUTO) == 0 && !decodeHead(e).closed(now)) {
                    open++;
                    mine += Recs.getLong(e, CREATOR) == creator.id ? 1 : 0;
                }
            }
            if (mine >= MAX_OPEN_PER_CREATOR) {
                throw err("limit", "at most " + MAX_OPEN_PER_CREATOR + " open proposals per relayer");
            }
            boolean reserved = x.lowering || k == K_BLOCK || k == K_CONFLICT;
            if (open >= MAX_OPEN || (open >= MAX_OPEN - RESERVED_OPEN && !reserved)) {
                throw err("limit", "at most " + MAX_OPEN + " open proposals, the last " + RESERVED_OPEN
                        + " for risk-lowering changes, the block and the conflict resolution");
            }
            return create(k, ky, v, creator.id, x.lowering, false, now);
        }

        private static void text(String s, int max, String what) {
            if (s.length() > max) {
                throw err("limit", what + " of at most " + max + " characters");
            }
            for (int i = 0; i < s.length(); i++) {
                char c = s.charAt(i);
                if (c < 0x20 || c > 0x7e) {
                    throw err("mismatch", what + " is printable ASCII");
                }
            }
        }

        int openCount(long now, boolean auto) {
            int n = 0;
            for (byte[] e : props.values()) {
                if (((flags(e) & F_AUTO) != 0) == auto && !decodeHead(e).closed(now)) {
                    n++;
                }
            }
            return n;
        }

        /** The header fields only (no text), for the counts and the lazy step. */
        private static Proposal decodeHead(byte[] e) {
            Proposal p = new Proposal();
            p.id = Recs.getLong(e, ID);
            p.created = Recs.getLong(e, CREATED);
            p.votingEnd = p.created + VOTING_MS;
            p.passedAt = Recs.getLong(e, PASSED);
            p.executedAt = Recs.getLong(e, EXECUTED);
            p.yesMask = Recs.getLong(e, YES);
            p.kindCode = e[KIND];
            int f = e[FLAGS];
            p.auto = (f & F_AUTO) != 0;
            p.twoThirds = (f & F_TWO) != 0;
            p.failed = (f & F_FAILED) != 0;
            return p;
        }

        /**
         * The record a new one evicts (fix round 1): the oldest failed, else the oldest expired, else the
         * oldest executed one that is not the latest executed vault action of its kind (getApproved
         * keeps that one); null when none. "Latest" is the highest seq, the last executed (Task 17
         * ruling c): a younger proposal may execute before an older one.
         */
        Long victim(long now) {
            long[] latestSeq = new long[KINDS.length];
            for (byte[] e : props.values()) {
                if (Recs.getLong(e, EXECUTED) > 0L && vaultKind(e[KIND])) {
                    latestSeq[e[KIND]] = Math.max(latestSeq[e[KIND]], Recs.getLong(e, SEQ));
                }
            }
            Long expired = null;
            Long executed = null;
            for (Map.Entry<Long, byte[]> en : props.entrySet()) {
                Proposal p = decodeHead(en.getValue());
                if (!p.closed(now)) {
                    continue;
                }
                if (p.executedAt == 0L && (p.failed || p.passedAt == 0L)) {
                    return en.getKey();
                }
                if (p.executedAt == 0L) {
                    expired = expired == null ? en.getKey() : expired;
                } else if (executed == null
                        && !(vaultKind(p.kindCode) && latestSeq[p.kindCode] == Recs.getLong(en.getValue(), SEQ))) {
                    executed = en.getKey();
                }
            }
            return expired != null ? expired : executed;
        }

        /** A new record (room made by evicting a closed one; none closed: `limit`). Returns the id. */
        private long create(int kind, String key, String value, long creator, boolean lowering, boolean auto, long now) {
            if (props.size() >= MAX_PROPOSALS) {
                Long victim = victim(now);
                if (victim == null) {
                    throw err("limit", "at most " + MAX_PROPOSALS + " proposals kept");
                }
                props.remove(victim);
            }
            byte[] kb = key.getBytes(java.nio.charset.StandardCharsets.US_ASCII);
            byte[] vb = value.getBytes(java.nio.charset.StandardCharsets.US_ASCII);
            byte[] e = new byte[H + kb.length + vb.length];
            long id = nextId++;
            Recs.putLong(e, ID, id);
            Recs.putLong(e, CREATOR, creator);
            Recs.putLong(e, CREATED, now);
            e[KIND] = (byte) kind;
            e[FLAGS] = (byte) ((auto ? F_AUTO : 0) | (lowering ? F_LOWER : 0) | (twoThirds(kind, key) ? F_TWO : 0));
            e[KLEN] = (byte) kb.length;
            e[VLEN] = (byte) vb.length;
            System.arraycopy(kb, 0, e, H, kb.length);
            System.arraycopy(vb, 0, e, H + kb.length, vb.length);
            props.put(id, e);
            return id;
        }

        /**
         * vote (§5.4) of the Active relayer in slot (the caller checks it): yes or no, changeable
         * until votingEnd (`time` from then on); unknown or closed proposal: `state`. Returns
         * "passed" when passedAt is set, else "pending k" (the yes votes of Active relayers).
         */
        String vote(long id, int slot, boolean yes, long now, World w) {
            byte[] e = props.get(id);
            if (e == null) {
                throw err("state", "unknown proposal " + id);
            }
            Proposal p = decodeHead(e);
            if (p.executedAt > 0L || p.failed) {
                throw err("state", "proposal " + id + " is closed");
            }
            if (now >= p.votingEnd) {
                throw err("time", "the vote ended at " + p.votingEnd);
            }
            if (p.kindCode == K_RESERVE && e.length == H + (e[KLEN] & 0xff) + (e[VLEN] & 0xff)
                    && reimburse(decode(e))) {
                throw err("state", "no vote before the reservePayees list hashed in the proposal is attached");
            }
            long bit = 1L << slot;
            long y = Recs.getLong(e, YES) & ~bit;
            long n = Recs.getLong(e, NO) & ~bit;
            if (yes) {
                y |= bit;
            } else {
                n |= bit;
            }
            Recs.putLong(e, YES, y);
            Recs.putLong(e, NO, n);
            long mask = w.reg.activeMask();
            if (p.passedAt == 0L && passes(y, p.twoThirds, mask, Long.bitCount(mask))) {
                Recs.putLong(e, PASSED, now);
            }
            return Recs.getLong(e, PASSED) > 0L ? "passed" : "pending " + Long.bitCount(y & mask);
        }

        /**
         * execute (§5.4, §8.7) by anyone: not executed (`state`); the votes pass among the Active
         * relayers of now (`vote`); inside the window (`time`); while paused only a risk-lowering
         * change or the conflict resolution (`paused`); every hard cap again (parse); then the
         * effect. Returns "executed".
         */
        String execute(long id, long now, World w) {
            byte[] e = props.get(id);
            if (e == null) {
                throw err("state", "unknown proposal " + id);
            }
            Proposal p = decode(e);
            if (p.executedAt > 0L) {
                throw err("state", "executed already");
            }
            long mask = w.reg.activeMask();
            if (p.failed || (p.passedAt == 0L && now >= p.votingEnd)) {
                throw err("vote", "proposal " + id + " did not pass");
            }
            if (!passes(p, mask, Long.bitCount(mask))) {
                throw err("vote", "the yes votes do not pass among the active relayers of now");
            }
            if (p.passedAt == 0L) {
                p.passedAt = now;
            }
            long[] win = window(p);
            Parsed x = null;
            if (p.riskLowering) {
                x = parse(p.kindCode, p.key, p.value, w, now);
                if (!x.lowering && now < p.base() + DELAY_MS) {
                    throw err("time", "no longer a risk-lowering change: executable from " + (p.base() + DELAY_MS));
                }
            }
            if (now < win[0] || now > win[1]) {
                throw err("time", "executable in [" + win[0] + ", " + win[1] + "]");
            }
            if (x == null) {
                x = parse(p.kindCode, p.key, p.value, w, now);
            }
            boolean lowering = p.riskLowering && x.lowering;
            if (w.pause.on && !lowering && p.kindCode != K_CONFLICT) {
                throw err("paused", "only risk-lowering changes execute while paused");
            }
            apply(p, x, now, w);
            if (vaultKind(p.kindCode)) {
                Recs.putLong(e, SEQ, ++seq[p.kindCode]);
            }
            if (p.payees != null) {             // fix round 1: the list's bytes are not kept once paid
                e = Arrays.copyOf(e, H + (e[KLEN] & 0xff) + (e[VLEN] & 0xff));
                props.put(id, e);
            }
            Recs.putLong(e, PASSED, p.passedAt);
            Recs.putLong(e, EXECUTED, now);
            return "executed";
        }

        private void apply(Proposal p, Parsed x, long now, World w) {
            switch (p.kindCode) {
                case K_PARAM:
                    w.params.set(p.key, x.a);
                    return;
                case K_ADMIT:
                    w.life.versions.put(p.key, Long.MAX_VALUE);
                    return;
                case K_RETIRE:
                    w.life.versions.put(p.key, now + VERSION_GRACE_MS);
                    return;
                case K_PRICE:
                    if (x.a.compareTo(w.life.conservativePrice) > 0) {
                        priceRaisedAt = now;
                    }
                    // the band's reference comes from trades: an open band does not move (Task 16 ruling g)
                    w.life.conservativePrice = x.a.setScale(6);
                    return;
                case K_CAP:
                    if (!x.lowering) {
                        capRaisedAt = now;
                    }
                    lastCap = x.a;
                    lastDailyCap = x.b;
                    return;                     // signed by T relayers for the vault (getApproved)
                case K_BOND: {
                    BigDecimal old = w.params.bondAmount;
                    BigDecimal nb = x.a.setScale(6);
                    w.params.bondAmount = nb;
                    if (nb.compareTo(old) < 0) {        // D21: the excess returns 30 days later
                        for (Relayer r : w.reg.relayers.values()) {
                            if (r.status != RS_SLASHED && r.bondCs != null && r.bondCs.compareTo(nb) > 0) {
                                r.excessReleaseAt = now + EXCESS_MS;
                            }
                        }
                    }
                    return;
                }
                case K_BLOCK:
                    w.life.block(now, p.id);
                    return;
                case K_MIGRATION:
                    w.life.migrationProposalId = p.id;
                    w.life.migrationCredits = p.key;
                    w.life.migrationVault = p.value;
                    w.life.migrationAt = now;
                    return;
                case K_CONFLICT:
                    if (w.pause.mismatch && w.pause.mismatchId == x.ref) {
                        w.pause.clearMismatch(now, w.reg);
                    }
                    return;
                case K_RESERVE:
                    payReserve(p, x.ref, w);
                    return;
                case K_GAS:
                    return;                     // signed by T relayers for the vault (getApproved)
                default:
                    w.params.set("minDeposit", x.a);
            }
        }

        /**
         * A reserve use (§8.8 D4, N4): return → the whole reserve to csReturn; prover → the prover's
         * share to the prover; reimburse → the attached reservePayees list (Σ ≤ reserve − prover
         * share, `cap`; none attached: `state`). Every claim slot is checked first (`limit`).
         */
        private void payReserve(Proposal p, long relayerId, World w) {
            Relayer r = w.reg.relayers.get(relayerId);
            boolean pool = relayerId == Registry.POOL;
            String[] to = null;
            BigDecimal[] amt = null;
            if (pool) {
                to = null;                      // the pool pays a reservePayees list only
            } else if ("return".equals(p.value)) {
                to = new String[]{r.csReturn};
                amt = new BigDecimal[]{r.reserveCs};
            } else if ("prover".equals(p.value)) {
                to = new String[]{r.prover};
                amt = new BigDecimal[]{r.proverShare};
            }
            if (pool || reimburse(p)) {
                if (p.payees == null) {
                    throw err("state", "no reservePayees list accepted for proposal " + p.id);
                }
                int n = p.payees.length / RESERVE_PAYEE;
                to = new String[n];
                amt = new BigDecimal[n];
                for (int i = 0; i < n; i++) {
                    to[i] = Base58.encode(Recs.slice(p.payees, i * RESERVE_PAYEE, 32));
                    amt[i] = Ledger.amount(Recs.getLong(p.payees, i * RESERVE_PAYEE + 32));
                }
            }
            BigDecimal sum = Amt.ZERO;
            for (BigDecimal a : amt) {
                sum = sum.add(a);
            }
            BigDecimal avail = pool ? w.reg.pooledReserveCs : r.reserveCs.subtract(r.proverShare);
            if (reimburse(p) && sum.compareTo(avail) > 0) {
                throw err("cap", "the reimbursement exceeds the reserve less the prover share");
            }
            byte[] exclude = new byte[32 * to.length];
            int newEntries = 0;
            int ownSmall = 0;
            for (int i = 0; i < to.length; i++) {
                System.arraycopy(Addr.key(to[i]), 0, exclude, 32 * i, 32);
                BigDecimal c = w.cs.claimableOf(to[i]);
                if (c.signum() == 0) {
                    newEntries++;
                } else if (c.compareTo(MIN_DELIVERY) < 0) {
                    ownSmall++;
                }
            }
            if (to.length > 1) {
                sortKeys(exclude);
            }
            long room = (MAX_CLAIMABLE - w.cs.claimableCount()) + w.cs.undeliverableCount() - ownSmall;
            if (newEntries > room) {
                throw err("limit", "not enough CS claim slots: deliverCs frees them");
            }
            for (int i = 0; i < to.length; i++) {
                w.cs.credit(to[i], amt[i], exclude);
            }
            if (pool) {
                w.reg.pooledReserveCs = w.reg.pooledReserveCs.subtract(sum);
            } else {
                r.reserveCs = r.reserveCs.subtract(sum);
                if (!reimburse(p)) {
                    r.proverShare = Amt.ZERO;
                }
            }
            w.reg.slashReserveCs = w.reg.slashReserveCs.subtract(sum);
        }

        /** The 32-byte keys of a ascending as unsigned bytes (a few entries: insertion sort). */
        private static void sortKeys(byte[] a) {
            int n = a.length / 32;
            for (int i = 1; i < n; i++) {
                byte[] k = Recs.slice(a, 32 * i, 32);
                int j = i - 1;
                while (j >= 0 && Recs.cmp(a, 32 * j, k, 32) > 0) {
                    System.arraycopy(a, 32 * j, a, 32 * (j + 1), 32);
                    j--;
                }
                System.arraycopy(k, 0, a, 32 * (j + 1), 32);
            }
        }

        /**
         * reservePayees body (§5.8): `wallet:amount,...`, 1 to MAX_RESERVE_PAYEES entries (`limit`),
         * CS with exactly 6 decimals, each at least 0.001, sorted by raw key, each wallet once
         * (`mismatch`). Returns key32 ‖ CS units records.
         */
        static byte[] parseReservePayees(String body) {
            String[] items = body.isEmpty() ? new String[0] : body.split(",", -1);
            if (items.length == 0) {
                throw err("mismatch", "at least one payee");
            }
            if (items.length > MAX_RESERVE_PAYEES) {
                throw err("limit", "at most " + MAX_RESERVE_PAYEES + " payees per reserve proposal");
            }
            byte[] out = new byte[items.length * RESERVE_PAYEE];
            for (int i = 0; i < items.length; i++) {
                String it = items[i];
                int c = it.indexOf(':');
                byte[] k = c < 1 ? null : Addr.keyOrNull(it.substring(0, c));
                if (k == null) {
                    throw err("mismatch", "a payee is wallet:amount");
                }
                BigDecimal a = Life.decimal6(it.substring(c + 1), Amt.MAX_CS);
                if (a.compareTo(MIN_DELIVERY) < 0) {
                    throw err("mismatch", "a payee amount is at least 0.001 CS");
                }
                System.arraycopy(k, 0, out, i * RESERVE_PAYEE, 32);
                Recs.putLong(out, i * RESERVE_PAYEE + 32, Ledger.units(a));
                if (i > 0 && Recs.cmp(out, (i - 1) * RESERVE_PAYEE, k, 32) >= 0) {
                    throw err("mismatch", "payees sorted by key, each once");
                }
            }
            return out;
        }

        /**
         * The payload hash of a reservePayees submission for proposal id (fix round 1, CRITICAL 1): the
         * proposal is a reserve reimbursement (`state`) whose value carries exactly this keccak of the
         * payload text (`mismatch`): attesters cannot choose another list than the one proposed.
         */
        void checkReserveHash(long id, byte[] payloadHash) {
            Proposal p = proposal(id);
            if (p == null || !reimburse(p)) {
                throw err("state", "proposal " + id + " is no reserve reimbursement");
            }
            if (!Arrays.equals(Hex.bytes(p.value.substring(10), 32, "mismatch"), payloadHash)) {
                throw err("mismatch", "the list differs from the one hashed in proposal " + id);
            }
        }

        /**
         * An accepted reservePayees list (period = proposal id): the proposal is an open reserve
         * reimbursement of relayerId without a list (`state`), the list's payload hash is the one in
         * its value (`mismatch`), Σ ≤ its reserve less the prover share (`cap`), at most
         * MAX_RESERVE_LISTS open proposals hold a list (`limit`). Votes open once it is attached.
         */
        void attachPayees(long id, long relayerId, byte[] list, byte[] payloadHash, World w) {
            byte[] e = props.get(id);
            Proposal p = e == null ? null : decode(e);
            String k = relayerId == Registry.POOL ? "pool" : String.valueOf(relayerId);
            if (p == null || !reimburse(p) || p.executedAt > 0L || p.failed || !k.equals(p.key) || p.payees != null) {
                throw err("state", "proposal " + id + " is no open reimbursement of relayer " + relayerId
                        + " waiting for its list");
            }
            checkReserveHash(id, payloadHash);
            Relayer r = w.reg.relayers.get(relayerId);
            BigDecimal sum = Amt.ZERO;
            for (int i = 0; i < list.length / RESERVE_PAYEE; i++) {
                sum = sum.add(Ledger.amount(Recs.getLong(list, i * RESERVE_PAYEE + 32)));
            }
            BigDecimal avail = relayerId == Registry.POOL ? w.reg.pooledReserveCs
                    : r == null || r.reserveCs == null ? null : r.reserveCs.subtract(r.proverShare);
            if (avail == null || sum.compareTo(avail) > 0) {
                throw err("cap", "the reimbursement exceeds the reserve less the prover share");
            }
            int lists = 0;
            for (byte[] x : props.values()) {
                lists += hasList(x) && Recs.getLong(x, EXECUTED) == 0L && (x[FLAGS] & F_FAILED) == 0 ? 1 : 0;
            }
            if (lists >= MAX_RESERVE_LISTS) {
                throw err("limit", "at most " + MAX_RESERVE_LISTS + " reserve payee lists");
            }
            byte[] n = Arrays.copyOf(e, e.length + list.length);
            System.arraycopy(list, 0, n, e.length, list.length);
            props.put(id, n);
        }

        private static boolean hasList(byte[] e) {
            return e.length > H + (e[KLEN] & 0xff) + (e[VLEN] & 0xff);
        }

        /** Open proposals holding a reserve payee list (the MAX_RESERVE_LISTS bound). */
        int listsOpen(long now) {
            int n = 0;
            for (byte[] e : props.values()) {
                n += hasList(e) && !decodeHead(e).closed(now) ? 1 : 0;
            }
            return n;
        }

        /** A reserve proposal concerning relayerId is open (N10: its record is not compacted meanwhile). */
        boolean reserveOpen(long relayerId, long now) {
            String key = String.valueOf(relayerId);
            for (byte[] e : props.values()) {
                if (e[KIND] == K_RESERVE) {
                    Proposal p = decode(e);
                    if (key.equals(p.key) && !p.closed(now)) {
                        return true;
                    }
                }
            }
            return false;
        }

        // ---- lazy update (Decision 30: proposals, then auto proposals) ----------------------------

        /** Both lazy governance steps without a budget (the unit tests; Lazy.run budgets them). */
        void lazy(long now, World w) {
            proposals(now, w, Integer.MAX_VALUE);
            autoProposals(now, w, Integer.MAX_VALUE);
        }

        /**
         * The lazy proposal step (Decision 30): an open proposal passing among the Active relayers of
         * now gets passedAt = now (at or after its voting end it is decided once: passed at votingEnd,
         * or failed); closed proposals are removed 21 days after they closed, and a closed one drops
         * its reserve payee list. Each change takes one unit of budget, charged before it (never more
         * than budget); the rest wait for the next call (Task 18). So passedAt is recorded by the
         * first call that reaches this step within its budget (or by a vote or an execute), which may
         * be a later call than the first one after the votes passed (M3). Returns the units used.
         * Bounded by MAX_PROPOSALS records. Never throws.
         */
        int proposals(long now, World w, int budget) {
            long mask = w.reg.activeMask();
            int n = Long.bitCount(mask);
            int used = 0;
            Iterator<Map.Entry<Long, byte[]>> it = props.entrySet().iterator();
            while (it.hasNext() && used < budget) {
                Map.Entry<Long, byte[]> en = it.next();
                byte[] e = en.getValue();
                Proposal p = decodeHead(e);
                if (p.executedAt == 0L && !p.failed && p.passedAt == 0L) {
                    boolean pass = passes(p.yesMask, p.twoThirds, mask, n);
                    if (now < p.votingEnd) {
                        if (pass) {
                            Recs.putLong(e, PASSED, now);
                            used++;
                        }
                        continue;
                    }
                    if (pass) {
                        Recs.putLong(e, PASSED, p.votingEnd);
                    } else {
                        e[FLAGS] = (byte) (e[FLAGS] | F_FAILED);
                    }
                    used++;
                    p = decodeHead(e);
                }
                if (used >= budget) {           // fix round 1 (M1): the budget is charged before each change
                    break;
                }
                if (p.closed(now) && now >= p.closedAt() + KEEP_CLOSED_MS) {
                    it.remove();
                    used++;
                } else if (p.closed(now) && hasList(e)) {
                    en.setValue(Arrays.copyOf(e, H + (e[KLEN] & 0xff) + (e[VLEN] & 0xff)));
                    used++;
                }
            }
            return used;
        }

        /**
         * The lazy auto-proposal step (Decision 30, N10): the automatic pay-prover proposals of
         * relayers slashed 30 days ago without an appeal, at most MAX_AUTO_OPEN open and at most
         * budget created (the others wait for a later call; proverProposal is set only when created).
         * Returns the units used (one per proposal created). Never throws.
         */
        int autoProposals(long now, World w, int budget) {
            int used = 0;
            int open = openCount(now, true);
            for (Relayer r : w.reg.relayers.values()) {
                if (used >= budget || open >= MAX_AUTO_OPEN || props.size() >= MAX_PROPOSALS && !roomFor(now)) {
                    break;
                }
                if (w.reg.dueProverProposal(r, now)) {
                    create(K_RESERVE, String.valueOf(r.id), "prover", -1L, false, true, now);
                    r.proverProposal = true;
                    open++;
                    used++;
                }
            }
            return used;
        }

        private boolean roomFor(long now) {
            for (byte[] e : props.values()) {
                if (decodeHead(e).closed(now)) {
                    return true;
                }
            }
            return false;
        }

        // ---- excess bond (D21) --------------------------------------------------------------------

        /** The lazy release may run: not slashed, a release time, reached with its pauses, an excess. */
        boolean releaseDue(Relayer r, long now) {
            return r != null && r.status != RS_SLASHED && r.excessReleaseAt > 0L
                    && now >= r.excessReleaseAt + r.pausesMs && r.bondCs != null;
        }

        /**
         * releaseExcessBond (§5.4, D21): not slashed and a release pending (`state`), now ≥
         * excessReleaseAt + the pauses it started (`time`); bondCs − bondAmount to csClaimable[csReturn]
         * after the free-slot check (`limit`); bondCs = bondAmount. An excess gone (the bond raised
         * since) clears the release and pays nothing. Only the bond is read (never the rewards).
         * While blocked, a relayer bound by the end-of-life rule (Life.boundAtBlock) needs
         * Life.checkBoundRelease (fix rounds 1-2: the same rule on every bond-out path). Returns the CS released.
         */
        BigDecimal releaseExcess(Relayer r, long now, World w) {
            if (r == null || r.status == RS_SLASHED || r.excessReleaseAt == 0L || r.bondCs == null) {
                throw err("state", "no excess bond release pending");
            }
            if (now < r.excessReleaseAt + r.pausesMs) {
                throw err("time", "the excess is released at " + (r.excessReleaseAt + r.pausesMs));
            }
            if (w.life.boundAtBlock(r)) {
                w.life.checkBoundRelease(r, now);   // fix rounds 1-2: the rule of every bond-out path while blocked
            }
            BigDecimal excess = r.bondCs.subtract(w.params.bondAmount);
            if (excess.signum() <= 0) {
                r.excessReleaseAt = 0L;
                return Amt.ZERO;
            }
            w.cs.checkCredit(r.csReturn);
            w.cs.credit(r.csReturn, excess);
            r.bondCs = w.params.bondAmount;
            r.excessReleaseAt = 0L;
            return excess;
        }

        // ---- getters ------------------------------------------------------------------------------

        /**
         * getProposal (Task 16): {"id","kind","key","value","creator","auto","created","votingEnd",
         * "passedAt","executedAt","status","yes","no","n","need","twoThirds","riskLowering",
         * "windowStart","windowEnd","yesSlots","noSlots","payees":[{"wallet","amount"}]}, evaluated
         * at now as the lazy step would (yes, no, n, need among the Active relayers of now), or "".
         */
        String json(long id, long now, World w) {
            byte[] e = props.get(id);
            if (e == null) {
                return "";
            }
            Proposal p = decode(e);
            long mask = w.reg.activeMask();
            int n = Long.bitCount(mask);
            if (p.passedAt == 0L && !p.failed && p.executedAt == 0L
                    && passes(p.yesMask, p.twoThirds, mask, n)) {
                p.passedAt = Math.min(now, p.votingEnd);
            }
            long[] win = window(p);
            int need = p.twoThirds ? Registry.twoThirds(n) : n / 2 + 1;
            StringBuilder pay = new StringBuilder("[");
            for (int i = 0; p.payees != null && i < p.payees.length / RESERVE_PAYEE; i++) {
                if (i > 0) {
                    pay.append(',');
                }
                pay.append(Json.obj().put("wallet", Base58.encode(Recs.slice(p.payees, i * RESERVE_PAYEE, 32)))
                        .put("amount", Ledger.amount(Recs.getLong(p.payees, i * RESERVE_PAYEE + 32))).end());
            }
            return Json.obj().put("id", p.id).put("kind", p.kind).put("key", p.key).put("value", p.value)
                    .put("creator", p.creator).put("auto", p.auto).put("created", p.created)
                    .put("votingEnd", p.votingEnd).put("passedAt", p.passedAt).put("executedAt", p.executedAt)
                    .put("status", p.status(now)).put("yes", Long.bitCount(p.yesMask & mask))
                    .put("no", Long.bitCount(p.noMask & mask)).put("n", n).put("need", need)
                    .put("twoThirds", p.twoThirds).put("riskLowering", p.riskLowering).put("windowStart", win[0])
                    .put("windowEnd", win[1]).raw("yesSlots", slots(p.yesMask)).raw("noSlots", slots(p.noMask))
                    .raw("payees", pay.append(']').toString()).end();
        }

        private static String slots(long m) {
            StringBuilder sb = new StringBuilder("[");
            for (long x = m; x != 0L; x &= x - 1) {
                if (sb.length() > 1) {
                    sb.append(',');
                }
                sb.append(Long.numberOfTrailingZeros(x));
            }
            return sb.append(']').toString();
        }

        /**
         * getApproved (Decision 26, F14; fix round 1): the vault actions to sign, ordered by executedAt
         * (then id): [{"proposalId","kind":"cap|block|migration|gasParams|minDeposit","seq","cap",
         * "dailyCap","target","gasFee","gasPoolTarget","maxRefundPerTx","maxRefundGasPrice",
         * "maxRefundPerHour","minDeposit","executedAt"}], unused keys "": cap and dailyCap csUSDC with 6
         * decimals, target the new vault, gas values in wei, minDeposit in 10^-6 USDC units; seq the
         * action's number among the executed ones of its kind (1, 2, ...), which relayers map to the
         * vault's nonce of that kind. cap, gasParams and minDeposit are listed while their record is
         * kept (21 days after execution; the latest of each kind is never evicted); block and
         * migration come from Life and stay for as long as the block and the migration hold.
         */
        String approvedJson(Life life) {
            List<long[]> order = new ArrayList<>();     // executedAt, id, source (0 record, 1 block, 2 migration)
            for (byte[] e : props.values()) {
                int k = e[KIND];
                if (Recs.getLong(e, EXECUTED) > 0L && (k == K_CAP || k == K_GAS || k == K_MIN_DEPOSIT)) {
                    order.add(new long[]{Recs.getLong(e, EXECUTED), Recs.getLong(e, ID), 0L});
                }
            }
            if (life.blocked && life.blockProposalId >= 0L) {
                order.add(new long[]{life.blockedAt, life.blockProposalId, 1L});
            }
            if (life.migrationAt > 0L && life.migrationProposalId >= 0L) {
                order.add(new long[]{life.migrationAt, life.migrationProposalId, 2L});
            }
            order.sort(new java.util.Comparator<long[]>() {
                @Override
                public int compare(long[] a, long[] b) {
                    return a[0] != b[0] ? Long.compare(a[0], b[0]) : Long.compare(a[1], b[1]);
                }
            });
            StringBuilder sb = new StringBuilder("[");
            for (long[] o : order) {
                String kind;
                long sq = 1L;
                String value = "";
                int k;
                if (o[2] == 1L) {
                    k = K_BLOCK;
                } else if (o[2] == 2L) {
                    k = K_MIGRATION;
                    value = life.migrationVault;
                } else {
                    byte[] e = props.get(o[1]);
                    Proposal p = decode(e);
                    k = p.kindCode;
                    value = p.value;
                    sq = Recs.getLong(e, SEQ);
                }
                kind = KINDS[k];
                String[] f = k == K_CAP ? value.split("\\|", -1) : null;
                String[] g = k == K_GAS ? value.split("\\|", -1) : null;
                Json j = Json.obj().put("proposalId", o[1]).put("kind", kind).put("seq", sq)
                        .put("cap", f == null ? "" : new BigDecimal(f[0]).setScale(6).toPlainString())
                        .put("dailyCap", f == null ? "" : new BigDecimal(f[1]).setScale(6).toPlainString())
                        .put("target", k == K_MIGRATION ? value : "");
                for (int i = 0; i < 5; i++) {
                    j.put(GAS_KEYS[i], g == null ? "" : g[i]);
                }
                j.put("minDeposit", k == K_MIN_DEPOSIT ? new BigDecimal(value).setScale(6).unscaledValue().toString() : "")
                        .put("executedAt", o[0]);
                if (sb.length() > 1) {
                    sb.append(',');
                }
                sb.append(j.end());
            }
            return sb.append(']').toString();
        }

        /** A slot given to another relayer (Decision 8): the old holder's votes go. */
        void clearSlot(int slot) {
            long keep = ~(1L << slot);
            for (byte[] e : props.values()) {
                Recs.putLong(e, YES, Recs.getLong(e, YES) & keep);
                Recs.putLong(e, NO, Recs.getLong(e, NO) & keep);
            }
        }
    }

    // =============================================================================================
    // Order book (§5.9; Task 12)
    // =============================================================================================

    /** An order as the book shows it (not state: the book keeps packed records). */
    static final class Order {
        long id;
        String owner;
        BigDecimal price;
        BigDecimal remaining;       // CS for asks, csUSDC for bids (0 for a closed bid)
        long at;
        boolean ask;
        BigDecimal filledCs;        // bids: CS filled into the bid, not yet collected by its maker (ruling b)

        String json() {
            return Json.obj().put("id", id).put("side", ask ? "ask" : "bid").put("owner", owner)
                    .put("price", price).put("remaining", remaining).put("filledCs", filledCs).put("at", at).end();
        }
    }

    /** One fill (not state). usdc = the cost paid by the buyer side (ceil6), fee = ceil6(usdc × swapFee). */
    static final class Fill {
        long orderId;
        String maker;
        String taker;
        BigDecimal price;
        BigDecimal cs;
        BigDecimal usdc;
        BigDecimal fee;
        BigDecimal refund = Amt.ZERO;   // bids: the remainder of a bid closed by this fill, back to its maker
        boolean self;                   // taker == maker: allowed, never a qualifying fill (D17, Task 13)
    }

    /** What one matching call did (not state). unspent: csUSDC of the budget (takeAsks) or CS (sellIntoBids). */
    static final class TakeResult {
        BigDecimal cs = Amt.ZERO;
        BigDecimal usdcGross = Amt.ZERO;
        BigDecimal fee = Amt.ZERO;
        BigDecimal unspent = Amt.ZERO;
        final List<Fill> fills = new ArrayList<>();
    }

    /**
     * The CS/csUSDC order book (§5.1, §5.9). Asks escrow CS, bids escrow csUSDC; the book only moves
     * orders and returns what moved, the outer method applies the money (Ledger.settle for every
     * csUSDC paid out, csBook.credit for the taker's CS, Rewards.addFee for fees).
     *
     * Storage (D24, compact; ruling a): two sorted byte[] of fixed-length records, no String key and
     * no BigDecimal per order. Ask record (ASK = 64 bytes): priceUnits (long) ‖ id (long) ‖ owner32 ‖
     * remaining CS units ‖ placed at. Bid record (BID = 72 bytes): (MAX_PRICE_UNITS − priceUnits) ‖
     * id ‖ owner32 ‖ remaining csUSDC units ‖ placed at ‖ filled CS units. The 16-byte key sorts asks
     * by price ascending then id and bids by price descending then id (§5.9). An id is found by a
     * scan (≤ MAX_BOOK_RECORDS records).
     *
     * A bid keeps the CS filled into it on its record until its maker collects them (claimOrder or
     * cancelBid; ruling b): no taker's call ever writes another wallet's csClaimable, so a full claim
     * table never blocks a trade. A bid whose remainder cannot buy 0.000001 CS is closed: the
     * remainder is refunded (Fill.refund) and the record stays, with remaining 0, until its CS are
     * collected.
     *
     * Limits (fix round 1): at most MAX_SIDE_ORDERS open asks and MAX_SIDE_ORDERS open bids (bids
     * with something left to spend; MAX_ORDERS in all), so a full side never blocks the other;
     * closed bids do not count. All records (open and closed) are at most MAX_BOOK_RECORDS, and a
     * wallet has at most MAX_ORDERS_PER_WALLET records. When a side is full, a new order strictly
     * better priced than the worst open order of its side evicts it (worst price, then the
     * newest id): an evicted bid's remainder is refunded (its filled CS stay as a closed bid), an
     * evicted ask's CS go to its owner's csClaimable only if a claim slot is free (else `limit`).
     * When the records are at their bound, the oldest closed bid whose owner has a claim slot gives
     * its CS to that claim (else `limit`). At most one claim is credited per placement. Every check
     * runs before any change (Placed reports what the outer method must pay out).
     *
     * Holder bound (fix round 1): every csUSDC the book pays out goes to a wallet that has a
     * balance entry or holds a slot reserved by its open orders (reservedHolders: the distinct
     * owners of open asks and open bids without an entry). New entries elsewhere (transfers, new
     * sellers, entry-less ask makers) need holders() + reserved < MAX_HOLDERS (admitPayee), so fills
     * and refunds never take holders() past MAX_HOLDERS.
     */
    static final class Book implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int ASK = 64, BID = 72, KEY = 16, ID = 8, OWNER = 16, REM = 48, AT = 56, FILLED = 64;
        static final long MAX_PRICE_UNITS = 1_000_000_000_000L;     // Amt.MAX_PRICE in 10^-6 units
        static final BigDecimal MIN_ASK_CS = new BigDecimal("10.000000");
        static final BigDecimal MIN_BID_USDC = new BigDecimal("0.100000");
        /** A bid may buy at most 10^12 CS (far above the CS supply), so its filled CS fit a long. */
        static final BigDecimal MAX_BID_CS = new BigDecimal("1000000000000");

        byte[] asks = Recs.EMPTY;
        byte[] bids = Recs.EMPTY;
        BigDecimal asksEscrowCs = Amt.ZERO;     // Σ ask remainders (CS, §10 I4)
        BigDecimal bidEscrow = Amt.ZERO;        // Σ bid remainders (csUSDC, §10 I5)
        BigDecimal bidFilledCs = Amt.ZERO;      // Σ CS filled into bids, not yet collected (CS, §10 I4)
        long nextOrderId = 1L;

        /** Open orders: asks and bids with something left to spend (MAX_ORDERS). */
        int orderCount() {
            return asks.length / ASK + openBids();
        }

        int openBids() {
            int n = 0;
            for (int off = REM; off < bids.length; off += BID) {
                n += Recs.getLong(bids, off) > 0 ? 1 : 0;
            }
            return n;
        }

        /** All records, open and closed (MAX_BOOK_RECORDS). */
        int records() {
            return asks.length / ASK + bids.length / BID;
        }

        /**
         * The holder slots the book reserves: distinct owners of open asks and open bids (remaining
         * > 0: a fill or a refund settles csUSDC to them) with no balance entry, not counting `except`;
         * `emptied` is counted as entry-less (its entry is being removed by the same operation).
         */
        int reservedHolders(Ledger led, byte[] except, byte[] emptied) {
            TreeSet<BigInteger> seen = new TreeSet<>();
            reserve(led, asks, ASK, except, emptied, seen);
            reserve(led, bids, BID, except, emptied, seen);
            return seen.size();
        }

        private static void reserve(Ledger led, byte[] a, int len, byte[] except, byte[] emptied,
                                    TreeSet<BigInteger> seen) {
            for (int off = 0; off < a.length; off += len) {
                if (Recs.getLong(a, off + REM) == 0L
                        || (except != null && Recs.cmp(a, off + OWNER, except, 32) == 0)) {
                    continue;
                }
                byte[] o = Recs.slice(a, off + OWNER, 32);
                boolean gone = emptied != null && Recs.cmp(a, off + OWNER, emptied, 32) == 0;
                if (gone || !led.hasEntry(o)) {
                    seen.add(new BigInteger(1, o));
                }
            }
        }

        /**
         * The holder rule for a wallet the book is about to pay (a new seller, amount = its net) or
         * to reserve a slot for (an entry-less ask maker, amount null): with no balance entry, the
         * amount must be at least 1 csUSDC (`amount`) and holders() + the other reserved slots must
         * stay below MAX_HOLDERS (`limit`). A wallet with an entry, or nothing to pay, passes.
         * Changes nothing.
         */
        static void admitPayee(Ledger led, Book book, String wallet, BigDecimal amount) {
            byte[] k = Addr.key(wallet);
            if (led.hasEntry(k) || (amount != null && amount.signum() == 0)) {
                return;
            }
            if (amount != null && amount.compareTo(BigDecimal.ONE) < 0) {
                throw err("amount", "new holder needs at least 1 csUSDC");
            }
            if (led.holders() + book.reservedHolders(led, k, null) >= MAX_HOLDERS) {
                throw err("limit", "at most " + MAX_HOLDERS + " csUSDC holders, counting the slots open orders reserve");
            }
        }

        private static byte[] key(long first, long id) {
            byte[] k = new byte[KEY];
            Recs.putLong(k, 0, first);
            Recs.putLong(k, ID, id);
            return k;
        }

        private static long priceUnits(BigDecimal price) {
            return price.setScale(6, RoundingMode.UNNECESSARY).unscaledValue().longValue();
        }

        private static long priceAt(byte[] a, int off, boolean ask) {
            long k = Recs.getLong(a, off);
            return ask ? k : MAX_PRICE_UNITS - k;
        }

        /** A positive price, at most 6 decimals, at most Amt.MAX_PRICE. */
        private static BigDecimal positivePrice(BigDecimal price) {
            BigDecimal p = Amt.price(price);
            if (p.signum() == 0) {
                throw err("amount", "an order needs a positive price");
            }
            return p;
        }

        /** What a placement did besides adding the order; the outer method pays the evicted owners. */
        static final class Placed {
            long id;
            Order evicted;          // the worst open order evicted (ask: CS to its claim; bid: remaining refunded)
            Order evictedClosed;    // the oldest closed bid evicted (its filled CS to its owner's claim)
        }

        /** The per-wallet limit (`limit`): MAX_ORDERS_PER_WALLET records, open or closed. */
        private void checkWallet(byte[] owner) {
            int n = 0;
            for (int off = OWNER; off < asks.length; off += ASK) {
                n += Recs.cmp(asks, off, owner, 32) == 0 ? 1 : 0;
            }
            for (int off = OWNER; off < bids.length; off += BID) {
                n += Recs.cmp(bids, off, owner, 32) == 0 ? 1 : 0;
            }
            if (n >= MAX_ORDERS_PER_WALLET) {
                throw err("limit", "at most " + MAX_ORDERS_PER_WALLET + " orders per wallet");
            }
        }

        /** The index of the worst open order of a side (asks: the last record; bids: the last open one), or -1. */
        private int worstOpen(boolean ask) {
            if (ask) {
                return asks.length / ASK - 1;
            }
            for (int i = bids.length / BID - 1; i >= 0; i--) {
                if (Recs.getLong(bids, i * BID + REM) > 0) {
                    return i;
                }
            }
            return -1;
        }

        private static boolean canCredit(CsBook claims, String wallet) {
            return claims == null || claims.canCredit(wallet);
        }

        /**
         * Makes room for a new order of a side at priceUnits (fix round 1): decides every eviction
         * first (`limit` before any change), then applies them. claims null: every claim slot free
         * (unit tests).
         */
        private Placed makeRoom(boolean ask, long pu, CsBook claims) {
            Placed p = new Placed();
            int w = -1;
            boolean removes = false;
            if ((ask ? asks.length / ASK : openBids()) >= MAX_SIDE_ORDERS) {
                w = worstOpen(ask);
                long wp = w < 0 ? 0L : priceAt(ask ? asks : bids, w * (ask ? ASK : BID), ask);
                if (w < 0 || (ask ? pu >= wp : pu <= wp)) {
                    throw err("limit", "at most " + MAX_SIDE_ORDERS + " open " + (ask ? "asks" : "bids")
                            + ", and the price is not better than the worst one");
                }
                Order o = order(ask, w);
                // fix round 3: a remainder below 1 CS of an owner without a claim is emitted (or to the
                // CS dust) by the outer payEvicted, so it needs no claim slot
                boolean direct = claims != null && o.remaining.compareTo(BigDecimal.ONE) < 0
                        && claims.claimableOf(o.owner).signum() == 0;
                if (ask && !direct && !canCredit(claims, o.owner)) {
                    throw err("limit", "the worst ask cannot be evicted: no claim slot for its CS");
                }
                removes = ask || o.filledCs.signum() == 0;
            }
            int c = -1;
            if (records() - (removes ? 1 : 0) >= MAX_BOOK_RECORDS) {
                // the claim table is the same for every candidate: scanned once (Task 13, ruling e); with no
                // slot for anyone, only owners that already hold a claim entry qualify
                boolean any = claims == null || claims.anySlot();
                for (int i = 0; i < bids.length / BID; i++) {      // the oldest (lowest id) closed bid with a slot
                    int off = i * BID;
                    if (Recs.getLong(bids, off + REM) == 0L
                            && (c < 0 || Recs.getLong(bids, off + ID) < Recs.getLong(bids, c * BID + ID))
                            && (any || claims.hasClaim(bids, off + OWNER))) {
                        c = i;
                    }
                }
                if (c < 0) {
                    throw err("limit", "at most " + MAX_BOOK_RECORDS + " orders and closed bids, and no closed bid"
                            + " can be evicted: no claim slot");
                }
            }
            if (w >= 0) {
                Order o = order(ask, w);
                if (ask) {
                    asks = Recs.remove(asks, ASK, w);
                    asksEscrowCs = asksEscrowCs.subtract(o.remaining);
                } else {
                    bidEscrow = bidEscrow.subtract(o.remaining);
                    if (o.filledCs.signum() == 0) {
                        bids = Recs.remove(bids, BID, w);
                    } else {
                        Recs.putLong(bids, w * BID + REM, 0L);     // closed: its CS wait for the maker
                    }
                }
                p.evicted = o;
            }
            if (c >= 0) {
                long cid = Recs.getLong(bids, c * BID + ID);
                int ci = indexOf(false, cid);                   // the open eviction may have moved it
                Order o = order(false, ci);
                bids = Recs.remove(bids, BID, ci);
                bidFilledCs = bidFilledCs.subtract(o.filledCs);
                p.evictedClosed = o;
            }
            return p;
        }

        private long insert(boolean ask, byte[] owner, long first, long remUnits, long now) {
            long id = nextOrderId;
            int len = ask ? ASK : BID;
            byte[] r = Recs.rec(len, key(first, id));
            System.arraycopy(owner, 0, r, OWNER, 32);
            Recs.putLong(r, REM, remUnits);
            Recs.putLong(r, AT, now);
            byte[] a = ask ? asks : bids;
            int at = -Recs.find(a, len, r, KEY) - 1;
            a = Recs.insert(a, len, at, r);
            if (ask) {
                asks = a;
            } else {
                bids = a;
            }
            nextOrderId = id + 1;
            return id;
        }

        long placeAsk(String owner, BigDecimal cs, BigDecimal price, long now) {
            return ask(owner, cs, price, now, null).id;
        }

        /** An ask of cs CS at price (§5.5 `ask`): at least 10 CS. The CS are already in the contract. */
        Placed ask(String owner, BigDecimal cs, BigDecimal price, long now, CsBook claims) {
            cs = Amt.cs(cs);
            BigDecimal p = positivePrice(price);
            if (cs.compareTo(MIN_ASK_CS) < 0) {
                throw err("amount", "an ask is at least 10 CS");
            }
            byte[] o = Addr.key(owner);
            long units = Ledger.units(cs);
            checkWallet(o);
            Placed r = makeRoom(true, priceUnits(p), claims);
            r.id = insert(true, o, priceUnits(p), units, now);
            asksEscrowCs = asksEscrowCs.add(cs);
            return r;
        }

        long placeBid(String owner, BigDecimal usdc, BigDecimal price, long now) {
            return bid(owner, usdc, price, now, null).id;
        }

        /** A bid of usdc csUSDC at price: at least 0.10 csUSDC, buying at least 0.000001 CS. The caller escrows it. */
        Placed bid(String owner, BigDecimal usdc, BigDecimal price, long now, CsBook claims) {
            usdc = Amt.usdc(usdc);
            BigDecimal p = positivePrice(price);
            if (usdc.compareTo(MIN_BID_USDC) < 0) {
                throw err("amount", "a bid is at least 0.10 csUSDC");
            }
            BigDecimal buys = usdc.divide(p, 6, RoundingMode.DOWN);
            if (buys.signum() == 0) {
                throw err("amount", "the bid buys less than 0.000001 CS");
            }
            if (buys.compareTo(MAX_BID_CS) > 0) {
                throw err("amount", "a bid buys at most " + MAX_BID_CS.toPlainString() + " CS");
            }
            long u = Ledger.units(usdc);
            byte[] o = Addr.key(owner);
            checkWallet(o);
            Placed r = makeRoom(false, priceUnits(p), claims);
            r.id = insert(false, o, MAX_PRICE_UNITS - priceUnits(p), u, now);
            bidEscrow = bidEscrow.add(usdc);
            return r;
        }

        /** The index of the record with this id in a side, or -1. */
        private int indexOf(boolean ask, long id) {
            byte[] a = ask ? asks : bids;
            int len = ask ? ASK : BID;
            for (int i = 0; i < a.length / len; i++) {
                if (Recs.getLong(a, i * len + ID) == id) {
                    return i;
                }
            }
            return -1;
        }

        private Order order(boolean ask, int i) {
            byte[] a = ask ? asks : bids;
            int off = i * (ask ? ASK : BID);
            Order o = new Order();
            o.ask = ask;
            o.id = Recs.getLong(a, off + ID);
            o.owner = Base58.encode(Recs.slice(a, off + OWNER, 32));
            o.price = Ledger.amount(priceAt(a, off, ask));
            o.remaining = Ledger.amount(Recs.getLong(a, off + REM));
            o.at = Recs.getLong(a, off + AT);
            o.filledCs = ask ? Amt.ZERO : Ledger.amount(Recs.getLong(a, off + FILLED));
            return o;
        }

        /** The order with this id (ask or bid, also a closed bid), or null. */
        Order get(long id) {
            int i = indexOf(true, id);
            if (i >= 0) {
                return order(true, i);
            }
            i = indexOf(false, id);
            return i < 0 ? null : order(false, i);
        }

        /** An order of this side owned by owner (`state` otherwise); changes nothing. */
        Order owned(long id, String owner, boolean ask) {
            int i = indexOf(ask, id);
            if (i < 0) {
                throw err("state", "no " + (ask ? "ask" : "bid") + " " + id);
            }
            Order o = order(ask, i);
            if (!o.owner.equals(owner)) {
                throw err("state", "not the owner of order " + id);
            }
            return o;
        }

        /** Removes the owner's order and returns it (its remaining escrow and, for a bid, its filled CS). */
        Order cancel(long id, String owner, boolean ask) {
            Order o = owned(id, owner, ask);
            int i = indexOf(ask, id);
            if (ask) {
                asks = Recs.remove(asks, ASK, i);
                asksEscrowCs = asksEscrowCs.subtract(o.remaining);
            } else {
                bids = Recs.remove(bids, BID, i);
                bidEscrow = bidEscrow.subtract(o.remaining);
                bidFilledCs = bidFilledCs.subtract(o.filledCs);
            }
            return o;
        }

        /** Takes the CS filled into the owner's bid (`state` when none) and returns them; a closed bid is removed. */
        BigDecimal claimFills(long id, String owner) {
            Order o = owned(id, owner, false);
            if (o.filledCs.signum() == 0) {
                throw err("state", "no CS filled into bid " + id);
            }
            int i = indexOf(false, id);
            if (o.remaining.signum() == 0) {
                bids = Recs.remove(bids, BID, i);
            } else {
                Recs.putLong(bids, i * BID + FILLED, 0L);
            }
            bidFilledCs = bidFilledCs.subtract(o.filledCs);
            return o.filledCs;
        }

        /** Open orders of a side, best first (asks lowest price, bids highest; then id), at most count. */
        List<Order> list(boolean ask, int count) {
            List<Order> out = new ArrayList<>();
            byte[] a = ask ? asks : bids;
            int len = ask ? ASK : BID;
            for (int i = 0; i < a.length / len && out.size() < count; i++) {
                if (Recs.getLong(a, i * len + REM) > 0) {
                    out.add(order(ask, i));
                }
            }
            return out;
        }

        /** A band edge or price limit clamped to [0, Amt.MAX_PRICE] (Task 13 passes computed values). */
        static BigDecimal clamp(BigDecimal v) {
            return v.signum() < 0 ? Amt.ZERO : v.min(Amt.MAX_PRICE);
        }

        static BigDecimal ceil6(BigDecimal v) {
            return v.setScale(6, RoundingMode.CEILING);
        }

        static BigDecimal floor6(BigDecimal v) {
            return v.setScale(6, RoundingMode.DOWN);
        }

        /**
         * The closed-form fill of §5.9 (F9) for a buyer with `rem` csUSDC left (fee included) at
         * `price`, at most maxQty CS: {qty, cost, fee, steps}. cost = ceil6(qty × price), fee =
         * ceil6(cost × rate), cost + fee ≤ rem, qty the largest such 6-decimal quantity. cMax, the
         * largest cost with cMax + ceil6(cMax × rate) ≤ rem, starts from floor6(rem / (1 + rate))
         * with at most 2 steps of 0.000001; qty = floor6(cMax / price) with at most 2 further steps.
         * No unbounded step-down loop (10^6 steps at a price of 0.000001). qty 0: nothing fits.
         */
        static BigDecimal[] budgetFill(BigDecimal rem, BigDecimal price, BigDecimal rate, BigDecimal maxQty) {
            int steps = 0;
            BigDecimal c = rem.divide(BigDecimal.ONE.add(rate), 6, RoundingMode.DOWN);
            while (c.signum() > 0 && c.add(ceil6(c.multiply(rate))).compareTo(rem) > 0 && steps < 2) {
                c = c.subtract(Amt.UNIT);
                steps++;
            }
            BigDecimal qty = c.signum() > 0 ? c.divide(price, 6, RoundingMode.DOWN).min(maxQty) : Amt.ZERO;
            BigDecimal cost = ceil6(qty.multiply(price));
            BigDecimal fee = ceil6(cost.multiply(rate));
            for (int k = 0; k < 2 && qty.signum() > 0 && cost.add(fee).compareTo(rem) > 0; k++) {
                qty = qty.subtract(Amt.UNIT);
                cost = ceil6(qty.multiply(price));
                fee = ceil6(cost.multiply(rate));
                steps++;
            }
            if (qty.signum() <= 0 || cost.add(fee).compareTo(rem) > 0) {
                return new BigDecimal[] {Amt.ZERO, Amt.ZERO, Amt.ZERO, BigDecimal.valueOf(steps)};
            }
            return new BigDecimal[] {qty, cost, fee, BigDecimal.valueOf(steps)};
        }

        private static Fill fill(long id, String maker, String taker, BigDecimal price, BigDecimal cs, BigDecimal usdc,
                                 BigDecimal fee) {
            Fill f = new Fill();
            f.orderId = id;
            f.maker = maker;
            f.taker = taker;
            f.price = price;
            f.cs = cs;
            f.usdc = usdc;
            f.fee = fee;
            f.self = maker.equals(taker);
            return f;
        }

        /**
         * A buyer takes asks from the lowest price, then the oldest (§5.9), spending at most budget
         * csUSDC including the fee, not above maxPrice (null = no limit), within [floor, ceil] of the
         * band (ceil null = none): matching starts at the first ask ≥ floor and stops above ceil. At
         * most maxFills fills; a fill below 0.000001 CS stops the order. The asks' CS leave the escrow.
         */
        TakeResult takeAsks(String taker, BigDecimal budget, BigDecimal maxPrice, BigDecimal floor, BigDecimal ceil,
                            BigDecimal feeRate, int maxFills) {
            TakeResult r = new TakeResult();
            BigDecimal rem = Amt.usdc(budget);
            long top = ceil == null ? MAX_PRICE_UNITS : priceUnits(floor6(clamp(ceil)));
            if (maxPrice != null && maxPrice.signum() > 0) {
                top = Math.min(top, priceUnits(floor6(clamp(maxPrice))));
            }
            long bottom = floor == null ? 0L : priceUnits(ceil6(clamp(floor)));
            int i = Recs.lower(asks, ASK, key(bottom, 0L), KEY);
            while (i < asks.length / ASK && r.fills.size() < maxFills) {
                int off = i * ASK;
                long pu = Recs.getLong(asks, off);
                if (pu > top) {
                    break;
                }
                BigDecimal p = Ledger.amount(pu);
                long remUnits = Recs.getLong(asks, off + REM);
                BigDecimal[] f = budgetFill(rem, p, feeRate, Ledger.amount(remUnits));
                if (f[0].signum() == 0) {
                    break;
                }
                long id = Recs.getLong(asks, off + ID);
                String maker = Base58.encode(Recs.slice(asks, off + OWNER, 32));
                long left = remUnits - Ledger.units(f[0]);
                if (left == 0L) {
                    asks = Recs.remove(asks, ASK, i);
                } else {
                    Recs.putLong(asks, off + REM, left);
                    i++;
                }
                asksEscrowCs = asksEscrowCs.subtract(f[0]);
                rem = rem.subtract(f[1]).subtract(f[2]);
                r.cs = r.cs.add(f[0]);
                r.usdcGross = r.usdcGross.add(f[1]);
                r.fee = r.fee.add(f[2]);
                r.fills.add(fill(id, maker, taker, p, f[0], f[1], f[2]));
            }
            r.unspent = rem;
            return r;
        }

        /**
         * A seller sells cs CS into bids from the highest price, then the oldest (§5.5 `sell`), not
         * below minPrice (0 = any), within [floor, ceil] of the band. Per fill: qty = min(CS left,
         * floor6(bid remainder / price)), the bid pays cost = ceil6(qty × price) (≤ its remainder),
         * the fee ceil6(cost × rate) comes from the seller's proceeds (§8.3), so the seller gets
         * cost − fee = floor6(qty × price − fee). The CS stay on the bid record (filled CS, ruling b).
         * unspent = the CS not sold.
         */
        TakeResult sellIntoBids(String seller, BigDecimal cs, BigDecimal minPrice, BigDecimal floor, BigDecimal ceil,
                                BigDecimal feeRate, int maxFills) {
            return sell(seller, cs, minPrice, floor, ceil, feeRate, maxFills, true);
        }

        /** sellIntoBids computed without any change (the outer sell checks the seller's holder rule first). */
        TakeResult previewSell(String seller, BigDecimal cs, BigDecimal minPrice, BigDecimal floor, BigDecimal ceil,
                               BigDecimal feeRate, int maxFills) {
            return sell(seller, cs, minPrice, floor, ceil, feeRate, maxFills, false);
        }

        private TakeResult sell(String seller, BigDecimal cs, BigDecimal minPrice, BigDecimal floor, BigDecimal ceil,
                                BigDecimal feeRate, int maxFills, boolean apply) {
            TakeResult r = new TakeResult();
            BigDecimal left = Amt.cs(cs);
            long bottom = floor == null ? 0L : priceUnits(ceil6(clamp(floor)));
            if (minPrice != null && minPrice.signum() > 0) {
                bottom = Math.max(bottom, priceUnits(ceil6(clamp(minPrice))));
            }
            long top = ceil == null ? MAX_PRICE_UNITS : priceUnits(floor6(clamp(ceil)));
            int i = Recs.lower(bids, BID, key(MAX_PRICE_UNITS - top, 0L), KEY);
            for (; i < bids.length / BID && r.fills.size() < maxFills && left.signum() > 0; i++) {
                int off = i * BID;
                long pu = MAX_PRICE_UNITS - Recs.getLong(bids, off);
                if (pu < bottom) {
                    break;
                }
                long remUnits = Recs.getLong(bids, off + REM);
                if (remUnits == 0L) {
                    continue;                       // closed, waiting for its maker to collect the CS
                }
                BigDecimal p = Ledger.amount(pu);
                BigDecimal rem = Ledger.amount(remUnits);
                BigDecimal qty = left.min(rem.divide(p, 6, RoundingMode.DOWN));
                if (qty.signum() == 0) {
                    continue;                       // never for an open bid: it is closed when it cannot buy
                }
                BigDecimal cost = ceil6(qty.multiply(p));
                BigDecimal fee = ceil6(cost.multiply(feeRate));
                BigDecimal after = rem.subtract(cost);
                BigDecimal refund = Amt.ZERO;
                if (after.signum() > 0 && after.divide(p, 6, RoundingMode.DOWN).signum() == 0) {
                    refund = after;                 // cannot buy 0.000001 CS any more: closed, refunded
                    after = Amt.ZERO;
                }
                long id = Recs.getLong(bids, off + ID);
                String maker = Base58.encode(Recs.slice(bids, off + OWNER, 32));
                if (apply) {
                    Recs.putLong(bids, off + REM, Ledger.units(after));
                    Recs.putLong(bids, off + FILLED, Recs.getLong(bids, off + FILLED) + Ledger.units(qty));
                    bidEscrow = bidEscrow.subtract(cost).subtract(refund);
                    bidFilledCs = bidFilledCs.add(qty);
                }
                left = left.subtract(qty);
                r.cs = r.cs.add(qty);
                r.usdcGross = r.usdcGross.add(cost);
                r.fee = r.fee.add(fee);
                Fill f = fill(id, maker, seller, p, qty, cost, fee);
                f.refund = refund;
                r.fills.add(f);
            }
            r.unspent = left;
            return r;
        }
    }

    // =============================================================================================
    // Daily price band and conversion at mint (§5.7.1, §5.9; D1, D11, D17; Task 13)
    // =============================================================================================

    /**
     * The daily price band (§5.9, D11): every ask and bid price lies in [floor, ceil] of the day's
     * reference price, and every match (buy, sell, the conversion at mint, the buyback of Task 15)
     * starts at the first order inside the band and stops at its edge, so orders left outside a new
     * band are parked, not filled.
     *
     * refPrice for a UTC day = the VWAP of the previous day's qualifying fills (value ≥ bandMinTrade
     * and taker ≠ maker, D17), rounded down to 6 decimals; at the opening (no reference yet) the
     * conservative price of the link. A day without a qualifying fill keeps the reference; after
     * bandIdleDays such days in a row it falls by bandDown per further idle day (anti-freeze),
     * rounded down, never below one tick (0.000001: a reference of 0 would close the market for
     * ever, as no fill could then reset it).
     *
     * roll runs lazily at the first call of each UTC day (Decision 30: after the epoch roll, before
     * the digest snapshot and the buyback). It is bounded and never throws: a regressing day is
     * treated as the same day; a gap of more than 60 days takes 60 daily steps, then the remaining
     * idle days as one power (MathContext.DECIMAL128, then rounded down; results within a few ticks
     * of the daily steps). days keeps the volumes of the current day and the 7 complete days before
     * it ({csAll, usdcAll, csQual, usdcQual}, ≤ 8 entries) for vwap7.
     */
    static final class Band implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final int MAX_STEPS = 60;           // daily steps per roll; the rest as one power
        static final int MAX_DAYS = 8;             // the current day and the 7 complete days of vwap7
        static final int IDLE_MAX = 1_000_000_000; // idleDays saturates (no overflow on absurd gaps)

        BigDecimal refPrice = Amt.ZERO;
        BigDecimal lastPrice = Amt.ZERO;
        long refDay = -1L;                         // the UTC day refPrice applies to; -1 = not opened
        int idleDays;
        final TreeMap<Long, BigDecimal[]> days = new TreeMap<>();

        /** Brings the band to `day` (see the class comment); conservative opens it while unopened. */
        void roll(long day, Params p, BigDecimal conservative) {
            roll(day, p, conservative, Long.MAX_VALUE);
        }

        /**
         * The first UTC day the open pause covers in full (ceil(since / day)); Long.MAX_VALUE when
         * not paused. Task 13 ruling b(ii): such a day is neither idle nor a reset.
         */
        static long pausedFrom(PauseState pause) {
            return pause.on ? (pause.since + DAY_MS - 1) / DAY_MS : Long.MAX_VALUE;
        }

        /**
         * roll with the days from pausedFrom on (fully paused: the market was closed all day) left
         * out: only the days before them are evaluated, then refDay moves to `day`. Every pause starts
         * and ends inside a call that rolls first, so the open pause is the only one that can cover
         * a day still to be evaluated.
         */
        void roll(long day, Params p, BigDecimal conservative, long pausedFrom) {
            if (refDay >= 0L && day > refDay) {
                long until = Math.min(day, Math.max(refDay, pausedFrom));
                if (until > refDay) {
                    rollDays(until, p);
                }
                refDay = day;
                days.headMap(day - (MAX_DAYS - 1)).clear();
                return;
            }
            rollDays(day, p, conservative);
        }

        private void rollDays(long day, Params p) {
            rollDays(day, p, null);
        }

        private void rollDays(long day, Params p, BigDecimal conservative) {
            if (refDay < 0L) {
                if (conservative != null && conservative.signum() > 0) {
                    refPrice = conservative.setScale(6, RoundingMode.DOWN).max(Amt.UNIT);
                    refDay = day;
                    idleDays = 0;
                }
                return;
            }
            if (day <= refDay) {
                return;
            }
            long gap = day - refDay;
            BigDecimal[] s = days.get(refDay);
            if (s != null && s[2].signum() > 0) {
                refPrice = s[3].divide(s[2], 6, RoundingMode.DOWN).max(Amt.UNIT);
                idleDays = 0;
            } else {
                idle(p);
            }
            long left = gap - 1;
            for (int i = 1; i < MAX_STEPS && left > 0; i++) {
                idle(p);
                left--;
            }
            if (left > 0) {
                long before = Math.max(0L, (long) idleDays - p.bandIdleDays);
                long after = Math.min((long) IDLE_MAX, idleDays + left);
                long steps = Math.max(0L, after - p.bandIdleDays) - before;
                if (left > IDLE_MAX) {
                    steps = Long.MAX_VALUE;        // saturated idleDays: decay all the way
                }
                idleDays = (int) after;
                decay(p, steps);
            }
            refDay = day;
            days.headMap(day - (MAX_DAYS - 1)).clear();
        }

        private void idle(Params p) {
            if (idleDays < IDLE_MAX) {
                idleDays++;
            }
            if (idleDays > p.bandIdleDays) {
                decay(p, 1L);
            }
        }

        /** refPrice × (1 − bandDown)^steps, rounded down, at least one tick. */
        private void decay(Params p, long steps) {
            if (steps <= 0L || refPrice.compareTo(Amt.UNIT) <= 0) {
                return;
            }
            BigDecimal f = BigDecimal.ONE.subtract(p.bandDown);
            BigDecimal v;
            if (steps == 1L) {
                v = refPrice.multiply(f);
            } else if (f.signum() <= 0 || steps > 100_000L) {
                v = Amt.ZERO;      // bandDown ≥ 1 %: 0.99^100,000 takes any price below one tick
            } else {
                v = refPrice.multiply(f.pow((int) steps, java.math.MathContext.DECIMAL128));
            }
            refPrice = v.setScale(6, RoundingMode.DOWN).max(Amt.UNIT);
        }

        /** ceil6(ref × (1 − bandDown)); 0 before the opening. Callers clamp it (Book.clamp) for the book. */
        BigDecimal floor(Params p) {
            return Book.ceil6(refPrice.multiply(BigDecimal.ONE.subtract(p.bandDown)));
        }

        /**
         * floor6(ref × (1 + bandUp)), at least ref + 1 tick (Task 13 ruling b(i): a market at a few
         * ticks can still rise); 0 before the opening.
         */
        BigDecimal ceil(Params p) {
            if (refPrice.signum() == 0) {
                return Amt.ZERO;
            }
            return Book.floor6(refPrice.multiply(BigDecimal.ONE.add(p.bandUp))).max(refPrice.add(Amt.UNIT));
        }

        /**
         * An order price (§5.9): `state` while there is no reference, `amount` for a price that is
         * not a positive 6-decimal price ≤ Amt.MAX_PRICE, `limit` outside [floor, ceil].
         */
        void check(BigDecimal price, Params p) {
            if (refPrice.signum() == 0) {
                throw err("state", "no reference price: orders cannot be placed");
            }
            BigDecimal v = Amt.price(price);
            if (v.signum() == 0) {
                throw err("amount", "an order needs a positive price");
            }
            if (v.compareTo(floor(p)) < 0 || v.compareTo(ceil(p)) > 0) {
                throw err("limit", "price " + v.toPlainString() + " outside the daily band [" + floor(p).toPlainString()
                        + ", " + ceil(p).toPlainString() + "]");
            }
        }

        /**
         * Counts a fill on `day` (the current day): every fill in the volumes and lastPrice; in the
         * qualifying volumes only a fill worth at least minTrade csUSDC between two wallets (D17:
         * neither the self flag nor taker = maker).
         */
        void record(Fill f, String taker, long day, BigDecimal minTrade) {
            BigDecimal[] s = days.get(day);
            if (s == null) {
                if (days.size() >= MAX_DAYS) {
                    days.remove(days.firstKey());
                }
                s = new BigDecimal[] {Amt.ZERO, Amt.ZERO, Amt.ZERO, Amt.ZERO};
                days.put(day, s);
            }
            s[0] = s[0].add(f.cs);
            s[1] = s[1].add(f.usdc);
            if (!f.self && !f.maker.equals(taker) && f.usdc.compareTo(minTrade) >= 0) {
                s[2] = s[2].add(f.cs);
                s[3] = s[3].add(f.usdc);
            }
            lastPrice = f.price.setScale(6, RoundingMode.DOWN);
        }

        void recordAll(TakeResult r, String taker, long day, Params p) {
            for (Fill f : r.fills) {
                record(f, taker, day, p.bandMinTrade);
            }
        }

        /** The VWAP of all fills of the 7 complete days before refDay (§5.9), rounded down; 0 without volume. */
        BigDecimal vwap7() {
            BigDecimal cs = Amt.ZERO;
            BigDecimal usdc = Amt.ZERO;
            for (Map.Entry<Long, BigDecimal[]> e : days.entrySet()) {
                if (e.getKey() < refDay && e.getKey() >= refDay - (MAX_DAYS - 1)) {
                    cs = cs.add(e.getValue()[0]);
                    usdc = usdc.add(e.getValue()[1]);
                }
            }
            return cs.signum() == 0 ? Amt.ZERO : usdc.divide(cs, 6, RoundingMode.DOWN);
        }

        /** A copy for getters (the roll of a day nobody has called yet, without changing the state). */
        Band copy() {
            Band b = new Band();
            b.refPrice = refPrice;
            b.lastPrice = lastPrice;
            b.refDay = refDay;
            b.idleDays = idleDays;
            for (Map.Entry<Long, BigDecimal[]> e : days.entrySet()) {
                b.days.put(e.getKey(), e.getValue().clone());
            }
            return b;
        }

        /**
         * §5.7.1 step 2: min(conversionRate × net, conversionMax) rounded down; raised to
         * conversionMin when below it and net ≥ 10 × conversionMin; for smaller deposits the rate
         * alone (M3).
         */
        static BigDecimal conversionBudget(BigDecimal net, Params p) {
            BigDecimal b = net.multiply(p.conversionRate).setScale(6, RoundingMode.DOWN).min(p.conversionMax);
            if (b.compareTo(p.conversionMin) < 0 && net.compareTo(p.conversionMin.multiply(BigDecimal.TEN)) >= 0) {
                b = p.conversionMin;
            }
            return b.setScale(6, RoundingMode.DOWN);
        }

        /**
         * §5.7.1 step 3: the asks `to` takes for a deposit of net csUSDC (after the bridge fee):
         * conversionBudget including the swap fee, inside the band (clamped to the price range), not
         * above maxCsPrice (0 = none, D1), at most MAX_FILLS fills. Moves the asks only; the outer
         * mint pays the makers, the fund and `to`. Never throws for the book's sake: with no
         * reference or no budget nothing is taken.
         */
        TakeResult convert(Book book, Params p, String to, BigDecimal net, BigDecimal maxCsPrice) {
            BigDecimal budget = conversionBudget(net, p);
            if (refPrice.signum() == 0 || budget.signum() <= 0) {
                TakeResult r = new TakeResult();
                r.unspent = budget;
                return r;
            }
            return book.takeAsks(to, budget, maxCsPrice == null || maxCsPrice.signum() == 0 ? null : maxCsPrice,
                    Book.clamp(floor(p)), Book.clamp(ceil(p)), p.swapFee, MAX_FILLS);
        }
    }

    // =============================================================================================
    // Buyback slots, epochs, participation and rewards (§8.4, §5.8 payees, §8.6; D1; Decisions 17, 18; Task 15)
    // =============================================================================================

    /**
     * The buyback fund, the hourly slots, the epochs, participation and the relayer rewards (§8.4,
     * D1 option d; plan Decisions 17, 18; Task 15).
     *
     * Epochs: 7 days of 168 hour slots from epochStart, which the first call in Normal sets to the
     * start of its hour. roll (first in begin, Decision 30) moves epochStart by whole epochs once an
     * epoch has ended: epochFund = the whole buybackFund (a sub-ledger of it), sliceBudget =
     * floor6(epochFund / 168); fees arriving later wait for the next epoch. It also takes the
     * eligibility snapshot of the ended epoch, applies the participation rule and splits the CS
     * bought (plus carry) among the eligible relayers: each share goes to the relayer's pending
     * entry (with nobody eligible the pot carries over).
     *
     * Slots: the first call of each hour (block time; regressing time is the same hour) runs that
     * slot: it buys CS from the lowest asks inside the day's band (the band is rolled first, F13), no
     * price limit, no swap fee, at most MAX_SLOT_FILLS fills, for min(sliceBudget, buybackFund).
     * Paused or blocked, without a reference price or with an empty book the slot is consumed
     * without buying. Skipped slots are not caught up. The slot never throws.
     *
     * Participation (Decision 17, §8.4 step 6), per slot, for the current and the previous epoch:
     * expected = for every Active slot one digest per hour slot (each hour with a call has a
     * snapshot), one conditions and one report per UTC day, one approval per minted deposit; done
     * = digests of Active submitters (once per period), today's conditions and yesterday's report
     * (once per slot and day), approvals of minted deposits by the minted hash's approvers and by
     * late approvers within 10 minutes (once per slot and id), less the conditionDivergences
     * counted in the epoch (never below 0). A relayer Inactive for participation alone has one
     * digest expected per hour slot and its digests count (fix round 1): they measure its recovery
     * for the inactivity rule only, as it is never eligible for that epoch. Eligible for an
     * epoch's share: Active for the whole epoch and done ≥ 80 % of expected (nothing expected
     * counts as 100 %). Inactive (reason participation): done < 50 % of expected over the two
     * complete epochs before the roll, applied lowest ratio first and only while at least
     * max(3, T of the current signer set) relayers stay Active; the flag clears when the measured
     * ratio is no longer below (or nothing was expected).
     *
     * Rewards (fix rounds 1-3): each eligible relayer's share = floor6(pot / n) goes to the pending
     * entry of its slot (so every eligible relayer has room), which keeps the relayer id, its own
     * copy of the payee list of that epoch and the ownerShare of the roll (a later share of the same
     * relayer is added to the entry it already has, paid with that list). When a slot is given to
     * another relayer, the previous holder's entry is paid at once or moved to departed (at most
     * MAX_DEPARTED; beyond, applyRelayer is refused `limit` until a close pays one). closeEpoch pays
     * departed, then pending entries, in one piece each: ownerShare (rounded down) and the rounding
     * of the payees to csReturn, the rest to the payees pro rata (rounded down); a payee part below
     * MIN_DELIVERY joins the csReturn part (and a csReturn part below it the first payee's); an
     * entry whose whole share is below MIN_DELIVERY waits for more (departed: to the CS dust).
     * An entry that does not fit the claim and owed tables is skipped (kept) and the close goes on;
     * unpaid shares are never merged or redistributed. A wallet's amount no claim slot takes goes
     * to owed[wallet] (≥ MIN_DELIVERY only, at most MAX_OWED wallets), retried first at every
     * closeEpoch; a wallet credited while it has an owed entry gets that amount too. Only the pot's
     * rounding is carried.
     *
     * Storage (D24): counters as long arrays by slot, payee lists packed (PAYEE bytes each), pending
     * entries packed (PE bytes + PAYEE bytes per payee), owed packed (OWED bytes each, by key).
     */
    static final class Rewards implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final long EPOCH_MS = 7L * DAY_MS;
        static final int EPOCH_SLOTS = 168;
        static final int MAX_SLOT_FILLS = 25;       // fills of one buyback slot (§8.4 step 3)
        static final int MAX_ALLOCATIONS = 100;     // reward credits per closeEpoch call (§5.11)
        static final int MAX_PAYEES = 16;           // payees per relayer and epoch (owner's decision; spec: 100)
        static final int MAX_DEPARTED = 8;          // pending shares of relayers whose slot was reused
        static final int PE = 64;                   // csReturn key32 ‖ share ‖ ownerShare ‖ epoch ‖ relayer id
        static final int MAX_OWED = 256;            // wallets with reward parts waiting for a claim slot
        static final int PAYEE = 40;                // key32 ‖ whole CS (long)
        static final int OWED = 40;                 // wallet key32 ‖ CS units
        static final long MAX_PAYEE_CS = 1_000_000_000_000L;   // whole CS of one payee entry

        BigDecimal buybackFund = Amt.ZERO;      // csUSDC from fees, not yet spent (§5.1)
        BigDecimal epochFund = Amt.ZERO;        // buybackFund at the epoch roll
        BigDecimal sliceBudget = Amt.ZERO;      // floor6(epochFund / 168)
        BigDecimal csBought = Amt.ZERO;         // CS the slots bought in the current epoch
        BigDecimal carry = Amt.ZERO;            // CS for the next epoch's pot
        BigDecimal slotCs = Amt.ZERO;           // what the last slot bought
        BigDecimal slotSpent = Amt.ZERO;
        long epochStart;                        // 0 = not started (before the first call in Normal)
        long epochIndex;
        long lastSlot = -1L;                    // the hour index of the last slot run
        long lastDay = -1L;                     // the last UTC day counted in expected
        final long[] done = new long[2 * MAX_RELAYERS];        // [2 slot] current epoch, [2 slot + 1] previous
        final long[] expected = new long[2 * MAX_RELAYERS];
        final long[] condDay = new long[MAX_RELAYERS];         // the last day whose conditions counted
        final long[] repDay = new long[MAX_RELAYERS];          // the last day whose report counted
        final TreeMap<Long, byte[]> lists = new TreeMap<>();   // relayer id -> epoch ‖ n × PAYEE
        final TreeMap<Long, byte[]> pending = new TreeMap<>(); // slot -> PE head ‖ n × PAYEE (≤ 64)
        final TreeMap<Long, byte[]> departed = new TreeMap<>(); // relayer id -> entry (≤ MAX_DEPARTED)
        byte[] owed = Recs.EMPTY;               // OWED records by wallet key
        boolean fundClosed;                     // the blocked fund distribution has started (once, §8.10 step 4)
        long fundMask;                          // slots whose csUSDC share of that distribution is unpaid
        long fundShare;                         // that share, csUSDC units
        long[] fundIds;                         // the relayer id of each slot at the freeze (null when none open)
        transient long touched;                 // slots whose participation flag the last roll changed
        transient boolean more;                 // the last close stopped on its credit budget
        private transient int displaceable;     // close call: claims below 0.001 a new entry may displace
        private transient byte[] creditedKeys;  // close call: wallets credited (never displaced)

        void addFee(BigDecimal v) {
            buybackFund = buybackFund.add(v);
        }

        /** CS held by the rewards (§10 I4): bought, carried, being allocated, owed. */
        BigDecimal csHeld() {
            BigDecimal s = csBought.add(carry);
            for (byte[] e : pending.values()) {
                s = s.add(Ledger.amount(Recs.getLong(e, 32)));
            }
            for (byte[] e : departed.values()) {
                s = s.add(Ledger.amount(Recs.getLong(e, 32)));
            }
            for (int off = 32; off < owed.length; off += OWED) {
                s = s.add(Ledger.amount(Recs.getLong(owed, off)));
            }
            return s;
        }

        // ---- epochs ----------------------------------------------------------------------------

        /**
         * The epoch roll (§8.4 step 2, Decision 18; see the class comment). Returns true when it
         * started the first epoch or rolled; touched = the slots whose participation flag changed.
         */
        boolean roll(long now, Registry reg) {
            return roll(now, reg, null);
        }

        /** roll with the ownerShare of p for the shares it adds (null: Params.initial's). */
        boolean roll(long now, Registry reg, Params p) {
            touched = 0L;
            if (epochStart == 0L) {
                epochStart = Math.max(HOUR_MS, now - now % HOUR_MS);
                epochIndex = 0L;
                newFund();
                return true;
            }
            if (now < epochStart + EPOCH_MS) {
                return false;
            }
            long k = (now - epochStart) / EPOCH_MS;
            long ended = epochIndex;
            List<Relayer> elig = eligible(reg, epochStart);
            participationRule(reg, k);
            for (int i = 0; i < done.length; i += 2) {
                done[i + 1] = k == 1L ? done[i] : 0L;
                expected[i + 1] = k == 1L ? expected[i] : 0L;
                done[i] = 0L;
                expected[i] = 0L;
            }
            BigDecimal pot = csBought.add(carry);       // pending shares never merge (fix round 2)
            csBought = Amt.ZERO;
            carry = Amt.ZERO;
            List<Relayer> paid = elig;                  // every eligible relayer has its slot's entry
            int n = paid.size();
            if (n > 0 && pot.signum() > 0) {
                BigDecimal share = pot.divide(BigDecimal.valueOf(n), 6, RoundingMode.DOWN);
                BigDecimal os = (p == null ? Params.initial() : p).ownerShare;
                for (Relayer r : paid) {
                    addPending(r, share, ended, os);
                }
                carry = pot.subtract(share.multiply(BigDecimal.valueOf(n)));
            } else {
                carry = pot;
            }
            dropLists(ended);                           // copied into the pending entries
            epochStart += k * EPOCH_MS;
            epochIndex += k;
            newFund();
            return true;
        }

        private void newFund() {
            epochFund = buybackFund;
            sliceBudget = epochFund.divide(BigDecimal.valueOf(EPOCH_SLOTS), 6, RoundingMode.DOWN);
        }

        /** Active for the whole epoch (from start on) with done ≥ 80 % of expected; by relayer id. */
        private List<Relayer> eligible(Registry reg, long start) {
            List<Relayer> out = new ArrayList<>();
            for (Relayer r : reg.relayers.values()) {
                if (r.slot < 0 || r.status != RS_ACTIVE || Math.max(r.activatedAt, r.activeSince) > start) {
                    continue;
                }
                long d = done[2 * r.slot];
                long e = expected[2 * r.slot];
                if (e > 0L && 5L * d < 4L * e) {
                    continue;
                }
                out.add(r);
            }
            return out;
        }

        /**
         * Adds share to r's pending entry; a new entry copies r's csReturn, the ownerShare of the
         * roll and r's accepted payee list of epoch (none: the whole share to csReturn).
         */
        void addPending(Relayer r, BigDecimal share, long epoch, BigDecimal ownerShare) {
            byte[] e = pending.get((long) r.slot);
            if (e != null && Recs.getLong(e, 56) != r.id) {
                // not reached: releaseSlot ran at the reuse; the table bound holds anyway (fails closed)
                if (departed.size() >= MAX_DEPARTED && !departed.containsKey(Recs.getLong(e, 56))) {
                    throw err("limit", "at most " + MAX_DEPARTED + " departed shares");
                }
                departed.put(Recs.getLong(e, 56), e);
                e = null;
            }
            if (e != null) {
                Recs.putLong(e, 32, Recs.getLong(e, 32) + Ledger.units(share));
                return;
            }
            byte[] l = list(r.id, epoch);
            int m = l == null ? 0 : (l.length - 8) / PAYEE;
            e = new byte[PE + m * PAYEE];
            System.arraycopy(Addr.key(r.csReturn), 0, e, 0, 32);
            Recs.putLong(e, 32, Ledger.units(share));
            Recs.putLong(e, 40, Ledger.units(ownerShare));
            Recs.putLong(e, 48, epoch);
            Recs.putLong(e, 56, r.id);
            if (m > 0) {
                System.arraycopy(l, 8, e, PE, m * PAYEE);
            }
            pending.put((long) r.slot, e);
        }

        /**
         * §8.6, Decision 17 and fix round 1: done < 50 % of expected over the two complete epochs
         * before the roll (k epochs ended: the current counters and, when k = 1, the previous ones)
         * is "low". The participation reason of an Active or Inactive relayer that is not low is
         * cleared (measured recovery; nothing expected is not low). Low Active relayers get it,
         * lowest ratio first (then lowest slot), only while at least max(3, T of the current signer
         * set) relayers stay Active after the roll; a relayer already flagged and still low keeps it.
         */
        private void participationRule(Registry reg, long k) {
            long[] d = new long[MAX_RELAYERS];
            long[] e = new long[MAX_RELAYERS];
            Relayer[] cand = new Relayer[MAX_RELAYERS];
            int nc = 0;
            int staying = 0;                    // Active after this roll, before new flags
            for (Relayer r : reg.relayers.values()) {
                if (r.slot < 0 || (r.status != RS_ACTIVE && r.status != RS_INACTIVE)) {
                    continue;
                }
                int i = 2 * r.slot;
                d[r.slot] = k == 1L ? done[i] + done[i + 1] : k == 2L ? done[i] : 0L;
                e[r.slot] = k == 1L ? expected[i] + expected[i + 1] : k == 2L ? expected[i] : 0L;
                boolean low = e[r.slot] > 0L && 2L * d[r.slot] < e[r.slot];
                int before = r.inactiveReasons;
                if (!low) {
                    r.inactiveReasons = before & ~IR_PARTICIPATION;
                } else if ((before & IR_PARTICIPATION) == 0 && r.status == RS_ACTIVE) {
                    cand[nc++] = r;
                }
                if (r.inactiveReasons != before) {
                    touched |= 1L << r.slot;
                }
                if (r.inactiveReasons == 0 && (r.status == RS_ACTIVE || r.status == RS_INACTIVE)) {
                    staying++;
                }
            }
            SignerSetRecord set = reg.current();
            int floor = Math.max(MIN_FOUNDERS, Registry.threshold(set == null ? 0 : set.signers.length));
            for (int n = 0; n < nc && staying - 1 >= floor; n++) {
                int best = -1;
                for (int j = 0; j < nc; j++) {
                    if (cand[j] == null) {
                        continue;
                    }
                    if (best < 0 || lower(d, e, cand[j].slot, cand[best].slot)) {
                        best = j;
                    }
                }
                Relayer r = cand[best];
                cand[best] = null;
                if (r.inactiveReasons == 0) {
                    staying--;
                }
                r.inactiveReasons |= IR_PARTICIPATION;
                touched |= 1L << r.slot;
            }
        }

        /** d[a]/e[a] < d[b]/e[b], ties: the lower slot first. */
        private static boolean lower(long[] d, long[] e, int a, int b) {
            java.math.BigInteger x = java.math.BigInteger.valueOf(d[a]).multiply(java.math.BigInteger.valueOf(e[b]));
            java.math.BigInteger y = java.math.BigInteger.valueOf(d[b]).multiply(java.math.BigInteger.valueOf(e[a]));
            int c = x.compareTo(y);
            return c < 0 || (c == 0 && a < b);
        }

        // ---- slots -----------------------------------------------------------------------------

        boolean slotDue(long now) {
            return now / HOUR_MS > lastSlot;
        }

        /**
         * The buyback of the slot of now (§8.4 step 3), or null when the slot already ran. skip
         * (paused or blocked) consumes the slot without buying; so do no reference price, no budget
         * and an empty book. Moves the asks only: the caller pays the makers (Ledger.settle) and
         * records the fills in the band. Never throws.
         */
        TakeResult runSlot(long now, boolean skip, Book book, Band band, Params p, String taker) {
            if (!slotDue(now)) {
                return null;
            }
            BigDecimal budget = sliceBudget.min(buybackFund);
            TakeResult r;
            if (skip || budget.signum() <= 0 || band.refPrice.signum() == 0) {
                r = new TakeResult();
            } else {
                r = book.takeAsks(taker, budget, null, Book.clamp(band.floor(p)), Book.clamp(band.ceil(p)), Amt.ZERO,
                        MAX_SLOT_FILLS);
            }
            afterSlot(r, now);
            return r;
        }

        /** The slot of now is consumed; the fund pays what the fills cost, the CS join the epoch's. */
        void afterSlot(TakeResult r, long now) {
            lastSlot = Math.max(lastSlot, now / HOUR_MS);
            BigDecimal spent = r.usdcGross.add(r.fee);
            buybackFund = buybackFund.subtract(spent);
            csBought = csBought.add(r.cs);
            slotCs = r.cs.setScale(6, RoundingMode.DOWN);
            slotSpent = spent.setScale(6, RoundingMode.DOWN);
        }

        // ---- participation ---------------------------------------------------------------------

        /** One digest expected of every Active slot (the hour's snapshot, §7.6). */
        void expectHour(long activeMask) {
            for (long m = activeMask; m != 0L; m &= m - 1) {
                expected[2 * Long.numberOfTrailingZeros(m)]++;
            }
        }

        /** The first call of a UTC day: today's conditions and yesterday's report expected of every Active slot. */
        boolean expectDay(long day, long activeMask) {
            if (day <= lastDay) {
                return false;
            }
            lastDay = day;
            for (long m = activeMask; m != 0L; m &= m - 1) {
                expected[2 * Long.numberOfTrailingZeros(m)] += 2L;
            }
            return true;
        }

        /** A mint: one approval expected of every Active slot, done by the approvers of the minted hash. */
        void onMint(long approvers, long activeMask) {
            for (long m = activeMask; m != 0L; m &= m - 1) {
                int s = Long.numberOfTrailingZeros(m);
                expected[2 * s]++;
                if ((approvers & (1L << s)) != 0L) {
                    done[2 * s]++;
                }
            }
        }

        void countDone(int slot) {
            done[2 * slot]++;
        }

        /** Today's conditions, once per slot and day (a repeat or another day counts nothing). */
        boolean countConditions(int slot, long day, long today) {
            if (day != today || condDay[slot] >= day) {
                return false;
            }
            condDay[slot] = day;
            done[2 * slot]++;
            return true;
        }

        /** Yesterday's participation report, once per slot and day (its other chunk or a repeat: nothing). */
        boolean countReport(int slot, long day, long today) {
            if (day != today - 1 || repDay[slot] >= day) {
                return false;
            }
            repDay[slot] = day;
            done[2 * slot]++;
            return true;
        }

        /** conditionDivergences (§5.8, rewards only): n fewer done this epoch, never below 0. */
        void penalize(int slot, int n) {
            done[2 * slot] = Math.max(0L, done[2 * slot] - n);
        }

        /** {done, expected} of the current epoch. */
        long[] participation(int slot) {
            return new long[] {done[2 * slot], expected[2 * slot]};
        }

        /** Decision 8: the counters of a slot given to another relayer start empty. */
        void clearSlot(int slot) {
            done[2 * slot] = 0L;
            done[2 * slot + 1] = 0L;
            expected[2 * slot] = 0L;
            expected[2 * slot + 1] = 0L;
            condDay[slot] = 0L;
            repDay[slot] = 0L;
        }

        // ---- payees (§5.8) ---------------------------------------------------------------------

        /**
         * The `wallet:amount,...` part of a payees payload: canonical Credits wallets, whole CS
         * (1 to MAX_PAYEE_CS, no leading zeros), by amount descending then raw key ascending, each
         * wallet once (`mismatch`), at most MAX_PAYEES (`limit`); "" is an empty list. Packed
         * PAYEE bytes per entry.
         */
        static byte[] parsePayees(String body) {
            if (body.isEmpty()) {
                return Recs.EMPTY;
            }
            String[] items = body.split(",", -1);
            if (items.length > MAX_PAYEES) {
                throw err("limit", "at most " + MAX_PAYEES + " payees per relayer");
            }
            byte[] out = new byte[items.length * PAYEE];
            TreeSet<String> seen = new TreeSet<>();
            for (int i = 0; i < items.length; i++) {
                String it = items[i];
                int c = it.indexOf(':');
                byte[] k = c < 1 ? null : Addr.keyOrNull(it.substring(0, c));
                if (k == null || !seen.add(it.substring(0, c))) {
                    throw err("mismatch", "a payee is wallet:amount, each wallet once");
                }
                long a = Life.number(it.substring(c + 1));
                if (a == 0L || a > MAX_PAYEE_CS) {
                    throw err("mismatch", "a payee amount is 1 to " + MAX_PAYEE_CS + " whole CS");
                }
                int off = i * PAYEE;
                System.arraycopy(k, 0, out, off, 32);
                Recs.putLong(out, off + 32, a);
                if (i > 0) {
                    long prev = Recs.getLong(out, off - PAYEE + 32);
                    if (a > prev || (a == prev && Attest.compareKeys(out, off - PAYEE, out, off) >= 0)) {
                        throw err("mismatch", "payees sorted by amount descending, then by key");
                    }
                }
            }
            return out;
        }

        /** An accepted payee list of relayerId for epoch (replaces the relayer's older one). */
        void acceptPayees(long relayerId, long epoch, byte[] packed) {
            byte[] v = new byte[8 + packed.length];
            Recs.putLong(v, 0, epoch);
            System.arraycopy(packed, 0, v, 8, packed.length);
            lists.put(relayerId, v);
        }

        /** The accepted list of relayerId for epoch (epoch ‖ entries), or null. */
        byte[] list(long relayerId, long epoch) {
            byte[] v = lists.get(relayerId);
            return v != null && Recs.getLong(v, 0) == epoch ? v : null;
        }

        private void dropLists(long upTo) {
            java.util.Iterator<byte[]> it = lists.values().iterator();
            while (it.hasNext()) {
                if (Recs.getLong(it.next(), 0) <= upTo) {
                    it.remove();
                }
            }
        }

        // ---- close -----------------------------------------------------------------------------

        /**
         * A close has work: a departed entry (paid, or to the dust below 0.001 CS), or a live share of
         * at least 0.001 CS. A live share below it waits for later shares and is not due (Task 16,
         * carried from the Task 15 review: epochCloseDue must not stay true for ever).
         */
        boolean closePending() {
            if (!departed.isEmpty()) {
                return true;
            }
            long min = Ledger.units(MIN_DELIVERY);
            for (byte[] e : pending.values()) {
                if (Recs.getLong(e, 32) >= min) {
                    return true;
                }
            }
            return false;
        }

        /** The share pending for a relayer, live or departed (0 when none). */
        BigDecimal pendingOf(long relayerId) {
            for (byte[] e : pending.values()) {
                if (Recs.getLong(e, 56) == relayerId) {
                    return Ledger.amount(Recs.getLong(e, 32));
                }
            }
            byte[] e = departed.get(relayerId);
            return e == null ? Amt.ZERO : Ledger.amount(Recs.getLong(e, 32));
        }

        private void beginCall(CsBook cs) {
            displaceable = cs.undeliverableCount();
            creditedKeys = Recs.EMPTY;
            more = false;
        }

        /**
         * closeEpoch (§8.4 step 5, Decision 26): retries the owed amounts, then pays the departed
         * entries (by relayer id) and the pending ones (by slot), each in one piece, at most budget
         * credits in all (one per wallet paid). An entry that does not fit the claim and owed tables
         * (or, live, whose share is still below MIN_DELIVERY) is skipped and kept (fix round 2);
         * more = the budget ran out with entries not visited. Returns the credits made. The
         * displaceable claims are counted once per call (no per-claim encoding). Never throws.
         */
        int close(int budget, CsBook cs) {
            beginCall(cs);
            int used = retryOwed(budget, cs);
            used = pay(departed, true, used, budget, cs);
            if (!more) {
                used = pay(pending, false, used, budget, cs);
            }
            return used;
        }

        private int pay(TreeMap<Long, byte[]> m, boolean gone, int used, int budget, CsBook cs) {
            for (Long k : new ArrayList<>(m.keySet())) {
                if (used >= budget) {
                    more = true;
                    break;
                }
                int n = allocate(m.get(k), cs, budget - used, gone);
                if (n == NO_ROOM) {
                    more = true;
                    break;
                }
                if (n >= 0) {
                    used += n;
                    m.remove(k);
                }
            }
            return used;
        }

        /**
         * Before slot is given to another relayer (applyRelayer, Decision 8): the previous holder's
         * pending entry is paid now (one piece, within MAX_ALLOCATIONS credits) or moved to departed.
         * False (the caller refuses `limit`) when neither is possible: departed is full; a close
         * after claims are delivered (deliverCs, anyone) pays departed entries and frees room.
         */
        boolean releaseSlot(int slot, CsBook cs) {
            byte[] e = pending.get((long) slot);
            if (e == null) {
                return true;
            }
            beginCall(cs);
            int n = allocate(e, cs, MAX_ALLOCATIONS, true);
            if (n >= 0) {
                pending.remove((long) slot);
                return true;
            }
            if (departed.size() >= MAX_DEPARTED) {
                return false;
            }
            departed.put(Recs.getLong(e, 56), e);
            pending.remove((long) slot);
            return true;
        }

        static final int NO_ROOM = -2;
        static final int TOO_SMALL = -3;

        /** A new claim entry can be made now (a free slot or a displaceable claim of this call's pool). */
        private boolean newEntry(CsBook cs) {
            return cs.claimableCount() < MAX_CLAIMABLE || displaceable > 0;
        }

        /**
         * Credits amt (≥ MIN_DELIVERY) to w, keeping the pool count: a claim below 0.001 of w
         * leaves the pool when it grows; a new entry in a full table displaces one claim below
         * 0.001 of a wallet not credited in this call (CsBook.credit with an exclusion set).
         */
        private void creditWallet(CsBook cs, String w, BigDecimal amt) {
            BigDecimal had = cs.claimableOf(w);
            if (had.signum() > 0 && had.compareTo(MIN_DELIVERY) < 0) {
                displaceable--;
            } else if (had.signum() == 0 && cs.claimableCount() >= MAX_CLAIMABLE) {
                displaceable--;
            }
            byte[] k = Addr.key(w);
            cs.credit(w, amt, creditedKeys);
            int i = Recs.find(creditedKeys, 32, k, 32);
            if (i < 0) {
                creditedKeys = Recs.insert(creditedKeys, 32, -i - 1, k);
            }
        }

        /**
         * Retries the owed amounts (all ≥ MIN_DELIVERY, fix round 3), charging the budget only for
         * credits made: a wallet with a claim entry, or a new entry while the pool allows one.
         * Failed retries cost nothing, so owed wallets that cannot be paid never starve the close.
         */
        private int retryOwed(int budget, CsBook cs) {
            int used = 0;
            for (int i = 0; i < owed.length / OWED && used < budget; ) {
                BigDecimal amt = Ledger.amount(Recs.getLong(owed, i * OWED + 32));
                String w = Base58.encode(Recs.slice(owed, i * OWED, 32));
                if (cs.claimableOf(w).signum() > 0 || newEntry(cs)) {
                    creditWallet(cs, w, amt);
                    owed = Recs.remove(owed, OWED, i);
                    used++;
                } else {
                    i++;
                }
            }
            return used;
        }

        /**
         * Pays entry e in one piece, planned before any change (fix rounds 1-3): its parts (split
         * with the entry's ownerShare); a payee part below MIN_DELIVERY joins the csReturn part, and
         * a csReturn total below it joins the first payee paid (largest amount); summed per wallet.
         * A wallet with an owed entry gets it merged into its credit (the entry removed). A wallet
         * with a claim entry is credited; one without takes a new entry while the pool allows (free
         * slots plus displaceable claims, less the plan's own small claims it tops up), otherwise
         * owed (its entry, or a new one within MAX_OWED). Existing claims are credited first.
         * NO_ROOM when the wallets exceed room credits; -1 (nothing changed) when the owed table
         * cannot take the plan; TOO_SMALL (nothing changed) when the whole share is below
         * MIN_DELIVERY, except for a departed entry (gone), whose dust goes to the CS dust; else the
         * credits made.
         */
        private int allocate(byte[] e, CsBook cs, int room, boolean gone) {
            int m = (e.length - PE) / PAYEE;
            BigDecimal share = Ledger.amount(Recs.getLong(e, 32));
            if (share.compareTo(MIN_DELIVERY) < 0) {
                if (!gone) {
                    return TOO_SMALL;
                }
                cs.dust = cs.dust.add(share);           // a departed relayer's share below 0.001
                return 0;
            }
            BigDecimal[] parts = split(share, e, PE, m, Ledger.amount(Recs.getLong(e, 40)));
            int firstPayee = -1;
            for (int j = 1; j < parts.length; j++) {
                if (parts[j].signum() > 0 && parts[j].compareTo(MIN_DELIVERY) < 0) {
                    parts[0] = parts[0].add(parts[j]);
                    parts[j] = Amt.ZERO;
                } else if (parts[j].signum() > 0 && firstPayee < 0) {
                    firstPayee = j;
                }
            }
            TreeMap<String, BigDecimal> pay = new TreeMap<>();
            List<String> order = new ArrayList<>();
            for (int j = 0; j < parts.length; j++) {
                if (parts[j].signum() == 0) {
                    continue;
                }
                String w = Base58.encode(Recs.slice(e, j == 0 ? 0 : PE + (j - 1) * PAYEE, 32));
                BigDecimal prev = pay.get(w);
                if (prev == null) {
                    order.add(w);
                }
                pay.put(w, prev == null ? parts[j] : prev.add(parts[j]));
            }
            String ret = Base58.encode(Recs.slice(e, 0, 32));
            BigDecimal r0 = pay.get(ret);
            if (r0 != null && r0.compareTo(MIN_DELIVERY) < 0 && firstPayee > 0) {
                String p = Base58.encode(Recs.slice(e, PE + (firstPayee - 1) * PAYEE, 32));
                pay.put(p, pay.get(p).add(r0));         // the share is ≥ 0.001, so the first payee's is
                pay.remove(ret);
                order.remove(ret);
            }
            if (order.size() > room) {
                return NO_ROOM;
            }
            long pool = MAX_CLAIMABLE - cs.claimableCount() + displaceable;
            for (String w : order) {
                BigDecimal had = cs.claimableOf(w);
                if (had.signum() > 0 && had.compareTo(MIN_DELIVERY) < 0) {
                    pool--;                             // topped up: no longer displaceable
                }
            }
            int freeOwed = MAX_OWED - owedCount();
            List<String> existing = new ArrayList<>();
            List<String> fresh = new ArrayList<>();
            List<String> toOwed = new ArrayList<>();
            for (String w : order) {
                if (cs.claimableOf(w).signum() > 0) {
                    existing.add(w);
                } else if (pool > 0) {
                    fresh.add(w);
                    pool--;
                } else {
                    if (owedIndex(Addr.key(w)) < 0) {
                        if (freeOwed == 0) {
                            return -1;                  // the owed table cannot take it: no change
                        }
                        freeOwed--;
                    }
                    toOwed.add(w);
                }
            }
            for (String w : existing) {
                creditWallet(cs, w, pay.get(w).add(takeOwed(w)));
            }
            for (String w : fresh) {
                creditWallet(cs, w, pay.get(w).add(takeOwed(w)));
            }
            for (String w : toOwed) {
                addOwed(Addr.key(w), pay.get(w));
            }
            return order.size();
        }

        /** Removes w's owed entry and returns its amount (0 when none): merged into a credit. */
        private BigDecimal takeOwed(String w) {
            int i = owedIndex(Addr.key(w));
            if (i < 0) {
                return Amt.ZERO;
            }
            BigDecimal v = Ledger.amount(Recs.getLong(owed, i * OWED + 32));
            owed = Recs.remove(owed, OWED, i);
            return v;
        }

        /**
         * A relayer's share (§8.4 step 7): [0] csReturn = floor6(share × ownerShare) plus the
         * rounding of the payees, [j] payee j = floor6(rest × amount_j / Σ amounts); without a
         * list (or an empty one) the whole share to csReturn. The parts add up to share.
         */
        static BigDecimal[] split(BigDecimal share, byte[] list, BigDecimal ownerShare) {
            return split(share, list, 8, list == null ? 0 : (list.length - 8) / PAYEE, ownerShare);
        }

        /** split over m payee records at off in a. */
        static BigDecimal[] split(BigDecimal share, byte[] a, int off, int m, BigDecimal ownerShare) {
            byte[] list = a;
            BigDecimal[] out = new BigDecimal[m + 1];
            if (m == 0) {
                out[0] = share;
                return out;
            }
            BigDecimal owner = share.multiply(ownerShare).setScale(6, RoundingMode.DOWN);
            BigDecimal rest = share.subtract(owner);
            long sum = 0L;
            for (int j = 0; j < m; j++) {
                sum += Recs.getLong(list, off + j * PAYEE + 32);
            }
            BigDecimal total = BigDecimal.valueOf(sum);
            BigDecimal paid = Amt.ZERO;
            for (int j = 0; j < m; j++) {
                out[j + 1] = rest.multiply(BigDecimal.valueOf(Recs.getLong(list, off + j * PAYEE + 32)))
                        .divide(total, 6, RoundingMode.DOWN);
                paid = paid.add(out[j + 1]);
            }
            out[0] = share.subtract(paid);
            return out;
        }

        private int owedIndex(byte[] k) {
            return Recs.find(owed, OWED, k, 32);
        }

        /** Adds a part to owed[k]; a new entry beyond MAX_OWED throws (`limit`; allocate plans within it). */
        private void addOwed(byte[] k, BigDecimal amt) {
            int i = owedIndex(k);
            if (i < 0) {
                if (owedCount() >= MAX_OWED) {
                    throw err("limit", "at most " + MAX_OWED + " owed reward wallets");
                }
                i = -i - 1;
                owed = Recs.insert(owed, OWED, i, Recs.rec(OWED, k));
            }
            Recs.putLong(owed, i * OWED + 32, Recs.getLong(owed, i * OWED + 32) + Ledger.units(amt));
        }

        int owedCount() {
            return owed.length / OWED;
        }

        /** The CS owed to a wallet (0 when none). */
        BigDecimal owedOf(String wallet) {
            byte[] k = Addr.keyOrNull(wallet);
            int i = k == null ? -1 : owedIndex(k);
            return i < 0 ? Amt.ZERO : Ledger.amount(Recs.getLong(owed, i * OWED + 32));
        }

        // ---- end of life: the remaining fund (§8.10 step 4; Task 17) -----------------------------

        /** The blocked fund distribution has work: started and unfinished, or not started with a fund. */
        boolean fundDue() {
            return fundMask != 0L || (!fundClosed && buybackFund.signum() > 0);
        }

        /**
         * After the block, closeEpoch credits the remaining buybackFund once, in csUSDC: the first
         * call freezes it into equal shares of the relayers Active then (floor6(fund / n); the
         * rounding to the csUSDC dust) and records each slot's relayer id; every later call pays whole
         * relayers within budget credits, each only to the relayer recorded for its slot. "The same
         * split" is the ownerShare/payee split of a CS share: ownerShare (rounded down) and the
         * payees' rounding to csReturn, the rest to the relayer's payees pro rata (its accepted list,
         * else the list kept by its pending share, else none: all to csReturn), summed per wallet and
         * credited to balances (Ledger.settle: supply unchanged, I5). A payee without a balance entry
         * while the ledger is at MAX_HOLDERS gets nothing: its part joins csReturn's. A slot emptied
         * or given to another relayer since the freeze pays its share to the csUSDC dust (counted in
         * I5: nothing lost). No fee arrives after the block (no bridge fee while blocked, no
         * conversion, no trade), so the freeze takes the whole remaining fund. With no Active relayer
         * nothing is frozen (a later close tries again). Returns the credits made; never throws.
         */
        int closeFund(int budget, Registry reg, Ledger ledger, BigDecimal ownerShare) {
            if (!fundClosed) {
                long mask = 0L;
                long[] ids = new long[MAX_RELAYERS];
                for (Relayer r : reg.relayers.values()) {
                    if (r.slot >= 0 && r.status == RS_ACTIVE) {
                        mask |= 1L << r.slot;
                        ids[r.slot] = r.id;
                    }
                }
                if (mask == 0L && buybackFund.signum() > 0) {
                    return 0;
                }
                fundClosed = true;
                int n = Long.bitCount(mask);
                if (n == 0) {
                    return 0;
                }
                BigDecimal share = buybackFund.divide(BigDecimal.valueOf(n), 6, RoundingMode.DOWN);
                BigDecimal rest = buybackFund.subtract(share.multiply(BigDecimal.valueOf(n)));
                ledger.dust = ledger.dust.add(rest);
                buybackFund = buybackFund.subtract(rest);
                fundShare = Ledger.units(share);
                fundMask = share.signum() > 0 ? mask : 0L;
                fundIds = fundMask != 0L ? ids : null;
            }
            Relayer[] bySlot = reg.slotTable();
            BigDecimal share = Ledger.amount(fundShare);
            int used = 0;
            while (fundMask != 0L) {
                int slot = Long.numberOfTrailingZeros(fundMask);
                Relayer r = bySlot[slot];
                if (r == null || r.id != fundIds[slot]) {   // emptied or reused since the freeze: no new occupant
                    ledger.dust = ledger.dust.add(share);
                } else {
                    TreeMap<String, BigDecimal> pay = fundParts(r, share, ledger, ownerShare);
                    if (pay.size() > budget - used) {
                        break;
                    }
                    for (Map.Entry<String, BigDecimal> en : pay.entrySet()) {
                        ledger.settle(en.getKey(), en.getValue());
                    }
                    used += pay.size();
                }
                buybackFund = buybackFund.subtract(share);
                fundMask &= ~(1L << slot);
            }
            if (fundMask == 0L) {
                fundIds = null;
            }
            return used;
        }

        /** The csUSDC parts of r's fund share by wallet (zero parts left out); see closeFund. */
        private TreeMap<String, BigDecimal> fundParts(Relayer r, BigDecimal share, Ledger ledger, BigDecimal os) {
            byte[] a = lists.get(r.id);
            int off = 8;
            if (a == null) {
                byte[] e = pending.get((long) r.slot);
                if (e != null && Recs.getLong(e, 56) == r.id) {
                    a = e;
                    off = PE;
                }
            }
            int m = a == null ? 0 : (a.length - off) / PAYEE;
            BigDecimal[] parts = split(share, a, off, m, os);
            TreeMap<String, BigDecimal> pay = new TreeMap<>();
            int fresh = 0;
            for (int j = 1; j < parts.length; j++) {
                byte[] k = Recs.slice(a, off + (j - 1) * PAYEE, 32);
                if (parts[j].signum() == 0) {
                    continue;
                }
                if (!ledger.hasEntry(k)) {
                    if (ledger.holders() + fresh >= MAX_HOLDERS) {
                        parts[0] = parts[0].add(parts[j]);   // no new holder beyond the cap
                        continue;
                    }
                    fresh++;
                }
                String w = Base58.encode(k);
                BigDecimal prev = pay.get(w);
                pay.put(w, prev == null ? parts[j] : prev.add(parts[j]));
            }
            if (parts[0].signum() > 0) {
                BigDecimal prev = pay.get(r.csReturn);
                pay.put(r.csReturn, prev == null ? parts[0] : prev.add(parts[0]));
            }
            return pay;
        }

        // ---- getters ---------------------------------------------------------------------------

        /** getEpoch (see the README). */
        String json(long now) {
            StringBuilder ps = new StringBuilder("[");
            for (int i = 0; i < owedCount(); i++) {
                ps.append(i == 0 ? "" : ",").append(Json.obj().put("wallet", Base58.encode(Recs.slice(owed, i * OWED, 32)))
                        .put("amount", Ledger.amount(Recs.getLong(owed, i * OWED + 32))).end());
            }
            StringBuilder pe = new StringBuilder("[");
            List<byte[]> all = new ArrayList<>(pending.values());
            all.addAll(departed.values());
            for (byte[] e : all) {
                pe.append(pe.length() == 1 ? "" : ",").append(Json.obj().put("relayerId", Recs.getLong(e, 56))
                        .put("departed", departed.containsKey(Recs.getLong(e, 56)))
                        .put("csReturn", Base58.encode(Recs.slice(e, 0, 32)))
                        .put("share", Ledger.amount(Recs.getLong(e, 32)))
                        .put("ownerShare", Ledger.amount(Recs.getLong(e, 40))).put("epoch", Recs.getLong(e, 48))
                        .put("payees", (e.length - PE) / PAYEE).end());
            }
            StringBuilder ls = new StringBuilder("[");
            for (Map.Entry<Long, byte[]> e : lists.entrySet()) {
                ls.append(ls.length() == 1 ? "" : ",").append(Json.obj().put("relayerId", e.getKey())
                        .put("epoch", Recs.getLong(e.getValue(), 0)).put("count", (e.getValue().length - 8) / PAYEE).end());
            }
            return Json.obj().put("epochIndex", epochIndex).put("epochStart", epochStart)
                    .put("epochEnd", epochStart == 0L ? 0L : epochStart + EPOCH_MS).put("lastSlot", lastSlot)
                    .put("buybackFund", buybackFund).put("epochFund", epochFund).put("sliceBudget", sliceBudget)
                    .put("slotCs", slotCs).put("slotSpent", slotSpent).put("csBought", csBought).put("carry", carry)
                    .put("rollDue", epochStart != 0L && now >= epochStart + EPOCH_MS)
                    .raw("pending", pe.append(']').toString()).raw("owed", ps.append(']').toString())
                    .raw("payees", ls.append(']').toString()).end();
        }
    }

    // =============================================================================================
    // Governance (parameters; Task 16 adds the rest)
    // =============================================================================================

    /** Governable parameters (§11). Task 16 adds the keys, the hard caps and validate. */
    static final class Params implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        /** The governable keys (Task 16), in getParams order; minDeposit has its own kind (D22). */
        static final String[] KEYS = {"bridgeFee", "swapFee", "minDeposit", "minWithdrawal", "conversionRate",
            "conversionMin", "conversionMax", "bandDown", "bandUp", "bandMinTrade", "bandIdleDays", "ownerShare",
            "delegationMin", "minDonors", "maxDonorShare", "creditsConfirmations"};
        static final BigDecimal MAX_BRIDGE_FEE = new BigDecimal("1");
        static final BigDecimal MAX_SWAP_FEE = new BigDecimal("0.01");
        static final BigDecimal MIN_DEPOSIT_FLOOR = new BigDecimal("2");    // vault 1; controller: a new holder nets ≥ 1
        static final BigDecimal MIN_DEPOSIT_CEIL = new BigDecimal("1000");
        static final BigDecimal MAX_CONFIRMATIONS = new BigDecimal("10000");  // sanity: proofDepth stays a long

        BigDecimal bondAmount;      // CS bond for new applicants (D20)
        BigDecimal bridgeFee;       // csUSDC per direction, to the fund (§11: 0.05, ≤ 1)
        BigDecimal minWithdrawal;   // csUSDC, burnForEvm minimum (§11: 5, ≥ bridgeFee + 1)
        BigDecimal swapFee;         // taker fee rate of the order book (§11: 0.1 %, ≤ 1 %)
        BigDecimal conversionRate;  // share of a deposit's net bought as CS at mint (§5.7.1: 2 %, ≤ 10 %)
        BigDecimal conversionMin;   // csUSDC (§11: 1)
        BigDecimal conversionMax;   // csUSDC (§11: 20, ≤ 100)
        BigDecimal bandDown;        // daily band below refPrice (D11: 5 %, 1-20 %)
        BigDecimal bandUp;          // daily band above refPrice (D11: 20 %, 5-100 %)
        BigDecimal bandMinTrade;    // csUSDC value of a qualifying fill (D17: 100, 10-10,000)
        int bandIdleDays;           // idle days before the anti-freeze decay (D11: 3, 1-30)
        BigDecimal ownerShare;      // of a relayer's reward to its csReturn, the rest to its payees (§8.4: 20 %, ≤ 50 %)
        BigDecimal minDeposit;      // USDC (D22: 5; the vault's too, by a signed MinDeposit)
        BigDecimal delegationMin;   // CS of one-year delegations a relayer or voter needs (D18: 500,000, ≥ 500,000)
        int minDonors;              // donors of those delegations (2, ≥ 2)
        BigDecimal maxDonorShare;   // of one donor (70 %, ≤ 90 %)
        long creditsConfirmations;  // Credits signing depth in blocks (10, ≥ 10); proofDepth follows it (F12)

        static Params initial() {
            Params p = new Params();
            p.bondAmount = BigDecimal.valueOf(BOND_INITIAL).setScale(6);
            p.bridgeFee = new BigDecimal("0.050000");
            p.minWithdrawal = new BigDecimal("5.000000");
            p.swapFee = new BigDecimal("0.001");
            p.conversionRate = new BigDecimal("0.02");
            p.conversionMin = new BigDecimal("1.000000");
            p.conversionMax = new BigDecimal("20.000000");
            p.bandDown = new BigDecimal(BAND_DOWN);
            p.bandUp = new BigDecimal(BAND_UP);
            p.bandMinTrade = new BigDecimal("100.000000");
            p.bandIdleDays = 3;
            p.ownerShare = new BigDecimal("0.20");
            p.minDeposit = new BigDecimal("5.000000");
            p.delegationMin = new BigDecimal("500000.000000");
            p.minDonors = 2;
            p.maxDonorShare = new BigDecimal("0.70");
            p.creditsConfirmations = CREDITS_CONFIRMATIONS;
            return p;
        }

        static boolean isKey(String key) {
            for (String k : KEYS) {
                if (k.equals(key)) {
                    return true;
                }
            }
            return false;
        }

        /** The integer keys (a value with decimals is outside the caps). */
        static boolean integral(String key) {
            return "bandIdleDays".equals(key) || "minDonors".equals(key) || "creditsConfirmations".equals(key);
        }

        private static void range(BigDecimal v, String min, String max, String what) {
            if ((min != null && v.compareTo(new BigDecimal(min)) < 0) || (max != null && v.compareTo(new BigDecimal(max)) > 0)) {
                throw err("cap", what + " " + v.toPlainString() + " outside [" + (min == null ? "" : min) + ", "
                        + (max == null ? "" : max) + "]");
            }
        }

        /**
         * The hard caps of §11 for a proposed value of key (`cap` outside; `mismatch` for an unknown
         * key), against the other current values (minWithdrawal ≥ bridgeFee + 1, minDeposit >
         * bridgeFee). Applied to proposals only, at propose and at execute: never to the deployed
         * initial values or to a test variant's (a harness variant has bandDown 0.99999).
         */
        void validate(String key, BigDecimal v) {
            if (!isKey(key)) {
                throw err("mismatch", "unknown parameter " + key);
            }
            if (v.signum() < 0) {
                throw err("cap", key + " is negative");
            }
            if (integral(key) && v.stripTrailingZeros().scale() > 0) {
                throw err("cap", key + " is a whole number");
            }
            switch (key) {
                case "bridgeFee":
                    range(v, null, "1", key);
                    if (minWithdrawal.compareTo(v.add(BigDecimal.ONE)) < 0) {
                        throw err("cap", "minWithdrawal must stay at least bridgeFee + 1 (L3)");
                    }
                    if (minDeposit.compareTo(v) <= 0) {
                        throw err("cap", "minDeposit must stay above bridgeFee (D22)");
                    }
                    return;
                case "swapFee":
                    range(v, null, "0.01", key);
                    return;
                case "minDeposit":
                    range(v, MIN_DEPOSIT_FLOOR.toPlainString(), MIN_DEPOSIT_CEIL.toPlainString(), key);
                    if (v.compareTo(bridgeFee) <= 0) {
                        throw err("cap", "minDeposit must be above bridgeFee (D22)");
                    }
                    return;
                case "minWithdrawal":
                    range(v, "1", null, key);
                    if (v.compareTo(bridgeFee.add(BigDecimal.ONE)) < 0) {
                        throw err("cap", "minWithdrawal below bridgeFee + 1 (L3)");
                    }
                    return;
                case "conversionRate":
                    range(v, null, "0.10", key);
                    return;
                case "conversionMin":
                    range(v, null, conversionMax.toPlainString(), key);
                    return;
                case "conversionMax":
                    range(v, conversionMin.toPlainString(), "100", key);
                    return;
                case "bandDown":
                    range(v, "0.01", "0.20", key);
                    return;
                case "bandUp":
                    range(v, "0.05", "1", key);
                    return;
                case "bandMinTrade":
                    range(v, "10", "10000", key);
                    return;
                case "bandIdleDays":
                    range(v, "1", "30", key);
                    return;
                case "ownerShare":
                    range(v, null, "0.50", key);
                    return;
                case "delegationMin":
                    range(v, "500000", Amt.MAX_CS.toPlainString(), key);
                    return;
                case "minDonors":
                    range(v, "2", "64", key);
                    return;
                case "maxDonorShare":
                    range(v, "0.000001", "0.90", key);
                    return;
                default:                        // creditsConfirmations
                    range(v, "10", MAX_CONFIRMATIONS.toPlainString(), key);
            }
        }

        /** Sets key to v (validated by the caller); csUSDC and CS amounts at scale 6. */
        void set(String key, BigDecimal v) {
            switch (key) {
                case "bridgeFee": bridgeFee = v.setScale(6); return;
                case "swapFee": swapFee = v; return;
                case "minDeposit": minDeposit = v.setScale(6); return;
                case "minWithdrawal": minWithdrawal = v.setScale(6); return;
                case "conversionRate": conversionRate = v; return;
                case "conversionMin": conversionMin = v.setScale(6); return;
                case "conversionMax": conversionMax = v.setScale(6); return;
                case "bandDown": bandDown = v; return;
                case "bandUp": bandUp = v; return;
                case "bandMinTrade": bandMinTrade = v.setScale(6); return;
                case "bandIdleDays": bandIdleDays = v.intValueExact(); return;
                case "ownerShare": ownerShare = v; return;
                case "delegationMin": delegationMin = v.setScale(6); return;
                case "minDonors": minDonors = v.intValueExact(); return;
                case "maxDonorShare": maxDonorShare = v; return;
                default: creditsConfirmations = v.longValueExact();
            }
        }

        /**
         * getParams (Decision 26): {key: value} in KEYS order, then bondAmount and conservativePrice
         * (additive); decimals as strings, the whole-number keys as numbers.
         */
        String json(BigDecimal conservativePrice) {
            return Json.obj().put("bridgeFee", bridgeFee).put("swapFee", swapFee).put("minDeposit", minDeposit)
                    .put("minWithdrawal", minWithdrawal).put("conversionRate", conversionRate)
                    .put("conversionMin", conversionMin).put("conversionMax", conversionMax).put("bandDown", bandDown)
                    .put("bandUp", bandUp).put("bandMinTrade", bandMinTrade).put("bandIdleDays", bandIdleDays)
                    .put("ownerShare", ownerShare).put("delegationMin", delegationMin).put("minDonors", minDonors)
                    .put("maxDonorShare", maxDonorShare).put("creditsConfirmations", creditsConfirmations)
                    .put("bondAmount", bondAmount)
                    .put("conservativePrice", conservativePrice == null ? "" : conservativePrice.toPlainString()).end();
        }
    }

    // =============================================================================================
    // Pause (§8.9; D2, D9, D16)
    // =============================================================================================

    /**
     * The pause (§8.9). An episode runs from the first pause to its end; nonce numbers the episodes
     * (approveUnpause names it). Any signer-set member pauses (the caller checks it); one pause per
     * relayer per 7 days and once per episode; a second distinct pauser makes the full level for 72
     * hours (D9, D16), each later distinct pauser renews it from its own pause. The automatic
     * mint-mismatch pause (§5.7 step 5) is full until the conflict proposal clears it (Task 16,
     * clearMismatch); approvals never lift it. At U approvals of Active relayers the pause ends:
     * every pauser's pausesMs grows by end − since (C1), the vote clock moves (Voters.onUnpause), and
     * if at least U declared it unfounded every pauser is Inactive and may not pause for 30 days (H2,
     * IR_UNFOUNDED). Same rules as the vault's PauseLib.
     */
    static final class PauseState implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        static final long FULL_PAUSE_MAX_MS = 72L * 3600 * 1000;      // D16: fullPauseMax
        static final long COOLDOWN_MS = 7L * 24 * 3600 * 1000;        // one pause per relayer per 7 days
        static final int MAX_REASON = 80;                              // characters of printable ASCII
        static final String MISMATCH_REASON = "mint-mismatch";

        boolean on;
        long nonce;                 // the episode number: 0 = never paused, then 1, 2, ...
        long since;                 // start of the open episode
        long by = -1L;              // first relayer pauser (id; -1 = none)
        long second = -1L;          // second distinct relayer pauser (id; -1 = none)
        long fullUntil;             // the full level of the pausers holds while now < fullUntil (D16)
        boolean mismatch;           // mint-mismatch full pause (§5.7 step 5): ends only by the conflict proposal
        long mismatchId = -1L;
        String reason = "";         // the reason of the latest pause of the episode
        final TreeSet<Long> pausers = new TreeSet<>();   // ids of the relayers that paused in the episode
        long approveMask;           // slots that approved the unpause of this episode
        long unfoundedMask;         // of those, the slots that declared it unfounded

        /** Full level: the mint-mismatch pause, or a second distinct pauser within 72 hours (D9, D16). */
        boolean full(long now) {
            return on && (mismatch || now < fullUntil);
        }

        private void open(long now) {
            on = true;
            nonce++;
            since = now;
            by = -1L;
            second = -1L;
            fullUntil = 0L;
            pausers.clear();
            approveMask = 0L;
            unfoundedMask = 0L;
        }

        /**
         * A pause by relayer r (the caller checks it may pause): reason of at most MAX_REASON
         * printable ASCII characters (`limit`, `mismatch`); once per episode (`state`); not before
         * r.noPauseUntil (7 days after its last pause, 30 days after an unfounded one: `time`).
         * Returns "paused" (single level) or "full" (the full level set or renewed until now + 72 h).
         */
        String pause(Relayer r, String reason, long now) {
            String why = reason == null ? "" : reason;
            if (why.length() > MAX_REASON) {
                throw err("limit", "a reason of at most " + MAX_REASON + " characters");
            }
            for (int i = 0; i < why.length(); i++) {
                char c = why.charAt(i);
                if (c < 0x20 || c > 0x7e) {
                    throw err("mismatch", "a reason is printable ASCII");
                }
            }
            if (on && pausers.contains(r.id)) {
                throw err("state", "already paused in this episode");
            }
            if (now < r.noPauseUntil) {
                throw err("time", "no pause by this relayer before " + r.noPauseUntil);
            }
            if (on && pausers.size() >= MAX_RELAYERS) {
                throw err("limit", "pausers");
            }
            String level = "paused";
            if (!on) {
                open(now);
                by = r.id;
            } else if (by < 0L) {
                by = r.id;                      // the first relayer pauser of a mint-mismatch episode
            } else {
                if (second < 0L) {
                    second = r.id;
                }
                fullUntil = now + FULL_PAUSE_MAX_MS;
                level = "full";
            }
            pausers.add(r.id);
            this.reason = why;
            r.lastPauseAt = now;
            r.noPauseUntil = Math.max(r.noPauseUntil, now + COOLDOWN_MS);
            return level;
        }

        /** The automatic full pause of §5.7 step 5: T relayers disagree with T others on a minted id. */
        void mismatch(long now, long depositId) {
            if (!on) {
                open(now);
            }
            mismatch = true;
            mismatchId = depositId;
            reason = MISMATCH_REASON;
        }

        /**
         * An unpause approval of the Active relayer in slot (the caller checks the nonce): refused
         * during the mint-mismatch pause (`mismatch`). Once per slot: a repeat records nothing (the
         * first unfounded value stays) but counts again, so a drop of N lets the pause end. Returns
         * true when the approvals of Active relayers reach U (the caller then ends the pause).
         */
        boolean approve(int slot, boolean unfounded, int u, long activeMask) {
            if (mismatch) {
                throw err("mismatch", "the mint-mismatch pause ends only through the conflict proposal");
            }
            long bit = 1L << slot;
            if ((approveMask & bit) == 0L) {
                approveMask |= bit;
                if (unfounded) {
                    unfoundedMask |= bit;
                }
            }
            return approvals(activeMask) >= u;
        }

        int approvals(long activeMask) {
            return Long.bitCount(approveMask & activeMask);
        }

        /** At least U Active relayers declared the pause unfounded (§8.9, H2). */
        boolean unfounded(int u, long activeMask) {
            return Long.bitCount(unfoundedMask & activeMask) >= u;
        }

        /**
         * The end of the episode at now: every pauser still recorded gets pausesMs += now − since
         * (C1); unfounded → unfoundedUntil and noPauseUntil at least now + 30 days (H2); the vote
         * clock moves (Voters.onUnpause); both levels cleared, nonce kept. Returns the slots of the
         * pausers, for the status refresh (IR_UNFOUNDED) and the signer set.
         */
        long end(long now, Registry reg, boolean unfounded) {
            long slots = 0L;
            long d = Math.max(0L, now - since);
            for (Long id : pausers) {
                Relayer r = reg.relayers.get(id);
                if (r == null) {
                    continue;
                }
                r.pausesMs += d;
                if (unfounded) {
                    r.unfoundedUntil = now + Status.UNFOUNDED_MS;
                    r.noPauseUntil = Math.max(r.noPauseUntil, now + Status.UNFOUNDED_MS);
                }
                if (r.slot >= 0) {
                    slots |= 1L << r.slot;
                }
            }
            Voters.onUnpause(reg, since, now);
            on = false;
            by = -1L;
            second = -1L;
            fullUntil = 0L;
            mismatch = false;
            mismatchId = -1L;
            reason = "";
            pausers.clear();
            approveMask = 0L;
            unfoundedMask = 0L;
            return slots;
        }

        /**
         * Hook of the conflict proposal (Task 16, Decision 22): clears the mint-mismatch level. With no
         * relayer pauser the episode ends (end effects included) and true is returned; otherwise the
         * relayers' pause stays, approvals count again.
         */
        boolean clearMismatch(long now, Registry reg) {
            if (!mismatch) {
                return false;
            }
            mismatch = false;
            mismatchId = -1L;
            if (pausers.isEmpty()) {
                end(now, reg, false);
                return true;
            }
            return false;
        }

        /** A slot given to another relayer (Decision 8): the old holder's approval goes. */
        void clearSlot(int slot) {
            long keep = ~(1L << slot);
            approveMask &= keep;
            unfoundedMask &= keep;
        }

        /** getState().pause: {"on","full","mismatch","nonce","by","second","since","fullUntil"}. */
        String stateJson(long now) {
            return Json.obj().put("on", on).put("full", full(now)).put("mismatch", mismatch).put("nonce", nonce)
                    .put("by", by).put("second", second).put("since", on ? since : 0L)
                    .put("fullUntil", on ? fullUntil : 0L).end();
        }

        /** getPause(): stateJson plus reason, mismatchId, pausers, approvals, unfounded, n, u. */
        String json(long now, int n, long activeMask) {
            StringBuilder ids = new StringBuilder("[");
            for (Long id : pausers) {
                if (ids.length() > 1) {
                    ids.append(',');
                }
                ids.append(id);
            }
            String st = stateJson(now);
            return st.substring(0, st.length() - 1) + "," + Json.obj().put("reason", reason)
                    .put("mismatchId", mismatchId).raw("pausers", ids.append(']').toString())
                    .put("approvals", approvals(activeMask)).put("unfounded", Long.bitCount(unfoundedMask & activeMask))
                    .put("n", n).put("u", Registry.unpauseThreshold(n)).end().substring(1);
        }
    }

    // =============================================================================================
    // Lifecycle
    // =============================================================================================

    /**
     * The lifecycle (§5.14): state, the link, the attested vault view and the admitted versions.
     * Bootstrap → (activateBootstrap) AwaitingVault → (link) Normal; AwaitingVault returns to
     * Bootstrap when fewer than 3 founders stay (N7). The methods take the registry and the
     * attestations as parameters, so LifeTest drives them without an executor.
     */
    static final class Life implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        int state = ST_BOOTSTRAP;
        final long deployedAt;
        long lastTime;              // highest block time seen: time never goes back (Global Constraints)
        long normalSince;           // when the link was accepted (0 before)
        Link link;                  // set once by the link attestation (§5.14 step 5); null until then
        VaultView vaultView;        // last attested vault values (§5.1, F13); null until linked
        BigDecimal conservativePrice;   // csUSDC per CS, from the link (F9); governance changes it (Task 16)
        long blockDepositLimit = -1L;   // blockedDepositId of the first withdrawOnly view while blocked (H6); -1 = none
        boolean blocked;            // permanent block (§8.10 step 1), set by an executed block proposal (Task 16)
        long blockedAt;
        BigDecimal userUsdcAtBlock; // the attested userUsdc at the block (end of life, Decision 19); null before
        String migrationCredits;    // the executed migration proposal (§8.10 step 6, Decision 27): new contract,
        String migrationVault;      // new vault (the vault's Migration target) and the execution time
        long migrationAt;           // (0 = none); migrate opens at migrationAt + 7 days (Task 17)
        long blockProposalId = -1L;     // the executed block / migration proposals: getApproved lists them
        long migrationProposalId = -1L; // for as long as the block / the migration holds (fix round 1)
        /** Admitted version → retirement time (Long.MAX_VALUE = none), ≤ MAX_VERSIONS (§5.1, Decision 15). */
        final TreeMap<String, Long> versions = new TreeMap<>();

        Life(long deployedAt) {
            this.deployedAt = deployedAt;
            this.lastTime = deployedAt;
        }

        /**
         * The executed block proposal (§8.10 step 1): blocked at once; userUsdcAtBlock = the held
         * vault view's userUsdc (zero without a view). The first withdrawOnly view accepted later (the
         * vault's own block, step 2) raises it to the larger of the two (applyVault; fix round 1).
         */
        void block(long now, long proposalId) {
            blocked = true;
            blockedAt = now;
            blockProposalId = proposalId;
            userUsdcAtBlock = vaultView == null ? Amt.ZERO : vaultView.userUsdc;
        }

        /**
         * End of life (§8.10 step 5, Decision 19), while blocked: a bond is released only from
         * blockedAt + 365 days when the attested userUsdc (= totalSupply + unpaid withdrawals) is
         * below 1 % of its value at the block or zero, and from blockedAt + 730 days in any case
         * (`time` before). Not blocked: no rule.
         */
        void checkEndOfLife(long now) {
            if (!blocked || endOfLife(now)) {
                return;
            }
            throw err("time", "end of life: bonds from " + (blockedAt + END_OF_LIFE_MIN_MS)
                    + " with userUsdc below 1 % of " + userUsdcAtBlock + ", else from "
                    + (blockedAt + END_OF_LIFE_MAX_MS));
        }

        /** Blocked and the end-of-life time reached (checkEndOfLife passes). */
        boolean endOfLife(long now) {
            if (!blocked) {
                return false;
            }
            if (now >= blockedAt + END_OF_LIFE_MAX_MS) {
                return true;
            }
            BigDecimal u = vaultView == null ? Amt.ZERO : vaultView.userUsdc;
            BigDecimal at = userUsdcAtBlock == null ? Amt.ZERO : userUsdcAtBlock;
            boolean low = u.signum() == 0 || u.multiply(BigDecimal.valueOf(100)).compareTo(at) < 0;
            return now >= blockedAt + END_OF_LIFE_MIN_MS && low;
        }

        /**
         * The end-of-life rule binds r (fix round 1, ruling 3): blocked and r was in the vault's
         * signer set at the block: a vault signer (in a recorded set, or one it left) whose removal by
         * the vault was not yet seen at blockedAt. A relayer the vault had already dropped keeps the
         * normal exit rule.
         */
        boolean boundAtBlock(Relayer r) {
            boolean signer = r.inSignerSet || r.exitNonce >= 0;
            // removedFromVaultAt is when a view showing the removal was accepted, not when the vault
            // applied it: a removal applied just before the block but attested after it binds the
            // relayer. Conservative: a longer wait for its bond, never a loss.
            return blocked && signer && (r.removedFromVaultAt == 0L || r.removedFromVaultAt > blockedAt);
        }

        /**
         * The final release (fix rounds 2-3), the fallback of every bound relayer: blocked, the end of
         * life, and either now ≥ blockedAt + 730 days or the latest attested userUsdc is zero in a
         * view accepted after the block. A zero counts only once a withdrawOnly view was attested while
         * blocked (blockDepositLimit ≥ 0; the latest view is that one or newer), so the default zero
         * of a view never attested or an old pre-block view never releases anyone early.
         */
        boolean finalRelease(long now) {
            if (!endOfLife(now)) {
                return false;
            }
            if (now >= blockedAt + END_OF_LIFE_MAX_MS) {
                return true;
            }
            return blockDepositLimit >= 0 && vaultView != null && vaultView.userUsdc.signum() == 0;
        }

        /**
         * Bond CS out of a relayer bound at the block (withdrawBond, releaseExcess, the lazy excess
         * release; §8.10 step 5, fix rounds 2-3): the end of life (`time`), and either finalRelease,
         * the fallback of every bound relayer (the last members have no reason to sign or attest the
         * vault's set update, so it may never be applied), or, for a member the set could lose (it
         * left while the set kept ≥ 2 members: exitNonce ≥ 0 and out of the last set), the vault
         * applied a set without it (the view's signerNonce ≥ exitNonce, `state`) and removedFromVaultAt
         * + 30 days (`time`). A member that cannot be removed needs finalRelease (`time`). Changes nothing.
         */
        void checkBoundRelease(Relayer r, long now) {
            checkEndOfLife(now);
            if (finalRelease(now)) {
                return;
            }
            if (r.exitNonce >= 0 && !r.inSignerSet) {
                if (vaultView == null || vaultView.signerNonce < r.exitNonce) {
                    throw err("state", "the vault has not applied a signer set without this relayer (exitNonce "
                            + r.exitNonce + ")");
                }
                if (r.removedFromVaultAt == 0L || now < r.removedFromVaultAt + Status.EXIT_LOCK_MS) {
                    throw err("time", "30 days after the vault applied a set without the relayer");
                }
            } else {
                throw err("time", "a member the signer set cannot lose (below 2) is released when a view attested "
                        + "after the block shows userUsdc 0, or from " + (blockedAt + END_OF_LIFE_MAX_MS));
            }
        }

        /** checkBoundRelease without throwing (the lazy excess release). */
        boolean boundReleaseOk(Relayer r, long now) {
            try {
                checkBoundRelease(r, now);
                return true;
            } catch (IllegalStateException e) {
                return false;
            }
        }

        /** now = max(block time, last seen time); records it. */
        long tick(long blockTime) {
            if (blockTime > lastTime) {
                lastTime = blockTime;
            }
            return lastTime;
        }

        /**
         * Decision 15: in Bootstrap any version of 1-80 characters; from activateBootstrap on only an
         * admitted version not retired at now.
         */
        boolean admitted(String version, long now) {
            if (version == null || version.isEmpty() || version.length() > MAX_VERSION_LENGTH) {
                return false;
            }
            if (state == ST_BOOTSTRAP) {
                return true;
            }
            Long retires = versions.get(version);
            return retires != null && now < retires;
        }

        /**
         * The applicants (Applied, with a slot and a bond) whose three conditions are accepted true
         * on today or yesterday (Decision 23) by the Bootstrap rule, evaluated now from the tallies
         * against the applicants of now (Attest.accepted: at least 3 applicants, at least 2 votes and
         * more than half of the applicants other than the subject). The runs (okSince, failSince,
         * condAcceptedDay) are never read: a Bootstrap outcome is not final. Sorted by id.
         */
        static List<Relayer> qualified(Registry reg, Attest att, long today) {
            long applicants = reg.mask(RS_APPLIED);
            List<Relayer> out = new java.util.ArrayList<>();
            for (Relayer r : reg.relayers.values()) {
                if (r.status != RS_APPLIED || r.slot < 0 || r.bondCs == null || r.bondCs.signum() <= 0) {
                    continue;
                }
                if (qualifiedOn(att, applicants, r.slot, today) || qualifiedOn(att, applicants, r.slot, today - 1)) {
                    out.add(r);
                }
            }
            return out;
        }

        /** The day on which r qualifies (today first), or -1. */
        private static long qualifyingDay(Attest att, long applicants, int slot, long today) {
            if (qualifiedOn(att, applicants, slot, today)) {
                return today;
            }
            return qualifiedOn(att, applicants, slot, today - 1) ? today - 1 : -1L;
        }

        private static boolean qualifiedOn(Attest att, long applicants, int slot, long day) {
            for (int k = 0; k < 3; k++) {
                long yes = att.masks(K_CONDITIONS, day, slot, k)[0];
                if (!Attest.accepted(yes, applicants, slot, true, true)) {
                    return false;
                }
            }
            return true;
        }

        /**
         * activateBootstrap (§5.4, §5.14 step 3): by an applicant (`not relayer` otherwise), in
         * Bootstrap (`state`), with at least 3 qualified applicants (`state`). They become Active
         * founders holding their set-0 key; their runs restart from the day they qualified and the
         * runs of the applicants left Applied are cleared; the conditions tallies of Bootstrap are
         * dropped (not final there, so never treated as decided in Normal, finding 8); signer set 0
         * is recorded (founders sorted by signer, freezeFounders false); the versions the founders
         * declared become the admitted ones; state AwaitingVault. Returns the founders.
         */
        List<Relayer> activateBootstrap(Registry reg, Attest att, Mints mints, Relayer caller, long now) {
            if (state != ST_BOOTSTRAP) {
                throw err("state", "not in Bootstrap");
            }
            if (caller == null || caller.status != RS_APPLIED) {
                throw err("not relayer", "only an applicant activates");
            }
            long today = now / DAY_MS;
            long applicants = reg.mask(RS_APPLIED);
            List<Relayer> founders = qualified(reg, att, today);
            if (founders.size() < MIN_FOUNDERS) {
                throw err("state", founders.size() + " applicants meet the conditions, " + MIN_FOUNDERS + " needed");
            }
            TreeMap<String, Long> declared = new TreeMap<>();
            for (Relayer r : founders) {
                declared.put(r.firstVersion, Long.MAX_VALUE);
                declared.put(r.version, Long.MAX_VALUE);
            }
            if (declared.size() > MAX_VERSIONS) {
                throw err("limit", "at most " + MAX_VERSIONS + " versions");
            }
            for (Relayer r : founders) {
                long day = qualifyingDay(att, applicants, r.slot, today);
                if (r.conditionsFailSince != 0 || r.conditionsOkSince == 0 || r.conditionsOkSince > day * DAY_MS) {
                    r.conditionsOkSince = day * DAY_MS;
                }
                r.conditionsFailSince = 0L;
                r.condFailDays = 0;
                r.condAcceptedDay = day;
            }
            for (Relayer r : reg.relayers.values()) {
                if (r.status == RS_APPLIED && !founders.contains(r)) {
                    r.conditionsOkSince = 0L;
                    r.conditionsFailSince = 0L;
                    r.condFailDays = 0;
                    r.condAcceptedDay = -1L;
                }
            }
            for (Relayer r : founders) {
                r.status = RS_ACTIVE;
                r.founder = true;
                r.founderKey = r.evmSigner;
                r.activatedAt = now;
                r.activeSince = now;
                r.inactiveReasons = 0;
                mints.clearSlot(r.slot);    // no approval exists before Normal; kept for Decision 8's rule
            }
            att.removeBefore(K_CONDITIONS, Long.MAX_VALUE);
            att.removePeriod(K_LINK, 0L);
            reg.resetSets();
            reg.recordSignerSet(now);
            versions.clear();
            versions.putAll(declared);
            state = ST_AWAITING;
            return founders;
        }

        /**
         * leave in AwaitingVault (N7), after the Leave signature was checked: an Active founder
         * becomes Exiting (its bond withdrawable 7 days later, no vault condition). No vault holds a
         * set yet, so set 0 is the founders of now: with at least 3 left it is recorded again (nonce
         * 0) and the link attests that one; with fewer the state returns to Bootstrap, the remaining
         * founders become applicants again (their applications keep appliedAt) and no set exists.
         */
        void leaveAwaiting(Registry reg, Attest att, Relayer r, long now) {
            if (state != ST_AWAITING) {
                throw err("state", "not in AwaitingVault");
            }
            if (r == null || r.status != RS_ACTIVE) {
                throw err("state", "only an active founder leaves");
            }
            r.status = RS_EXITING;
            r.exitAt = now;
            r.leftInAwaiting = true;
            att.removePeriod(K_LINK, 0L);
            reg.resetSets();
            if (reg.activeCount() >= MIN_FOUNDERS) {
                reg.recordSignerSet(now);
                return;
            }
            for (Relayer x : reg.relayers.values()) {
                if (x.status == RS_ACTIVE) {
                    x.status = RS_APPLIED;
                    x.founder = false;
                    x.founderKey = null;
                    x.activatedAt = 0L;
                    x.conditionsOkSince = 0L;
                    x.conditionsFailSince = 0L;
                    x.condFailDays = 0;
                    x.condAcceptedDay = -1L;
                }
            }
            versions.clear();
            state = ST_BOOTSTRAP;
        }

        /** The parsed link payload: the link and the initial cap, daily cap and conservative price. */
        static final class LinkPayload {
            Link link;
            BigDecimal cap;
            BigDecimal dailyCap;
            BigDecimal price;
        }

        /**
         * link = `vault|chainId|initialSignerSetHash|cap|dailyCap|conservativePrice` (§5.8): a
         * Polygon address other than USDC_TOKEN (`address`), chainId = EVM_CHAIN_ID and the hash of
         * signer set 0 (`mismatch`), csUSDC amounts and a positive price with 6 decimals (`mismatch`),
         * and the vault constructor's cap rules (BadCapValues: cap ≤ MAX_CAP, ≤ 20,000 while the
         * founders reach T, dailyCap ≤ cap/5 in units; `cap`). Changes nothing.
         */
        static LinkPayload parseLink(String payload, SignerSetRecord set0, boolean foundersReachT) {
            if (set0 == null || set0.nonce != 0) {
                throw err("state", "no signer set 0");
            }
            String[] f = payload.split("\\|", -1);
            if (f.length != 6) {
                throw err("mismatch", "vault|chainId|initialSignerSetHash|cap|dailyCap|conservativePrice");
            }
            String vault = Addr.evm(f[0]);
            if (vault.equals(USDC_TOKEN)) {
                throw err("address", "the vault is not the USDC token");
            }
            if (number(f[1]) != EVM_CHAIN_ID) {
                throw err("mismatch", "chain id " + f[1] + ", the contract's is " + EVM_CHAIN_ID);
            }
            byte[] h = Hex.bytes(f[2], 32, "mismatch");
            if (!Arrays.equals(h, set0.hash)) {
                throw err("mismatch", "initialSignerSetHash differs from signer set 0");
            }
            LinkPayload p = new LinkPayload();
            p.cap = decimal6(f[3], Amt.MAX_USDC);
            p.dailyCap = decimal6(f[4], Amt.MAX_USDC);
            p.price = decimal6(f[5], Amt.MAX_PRICE);
            if (p.price.signum() <= 0) {
                throw err("mismatch", "the conservative price is positive");
            }
            if (p.cap.compareTo(MAX_CAP) > 0 || (foundersReachT && p.cap.compareTo(FOUNDER_CAP) > 0)) {
                throw err("cap", "cap " + p.cap.toPlainString() + " above the vault's limit");
            }
            if (Amt.units(p.dailyCap).compareTo(Amt.units(p.cap).divide(BigInteger.valueOf(5))) > 0) {
                throw err("cap", "dailyCap above cap / 5");
            }
            Link l = new Link();
            l.vault = vault;
            l.chainId = EVM_CHAIN_ID;
            l.domain = Eip712.domainVault(EVM_CHAIN_ID, vault);
            l.initialSetHash = h;
            p.link = l;
            return p;
        }

        /** The link is accepted (§5.14 step 5): the vault view starts from its cap and daily cap; Normal. */
        void applyLink(LinkPayload p, long now) {
            if (state != ST_AWAITING) {
                throw err("state", "the link is set once, in AwaitingVault");
            }
            link = p.link;
            VaultView v = new VaultView();
            v.cap = p.cap;
            v.dailyCap = p.dailyCap;
            v.at = now;
            vaultView = v;
            conservativePrice = p.price;
            state = ST_NORMAL;
            normalSince = now;
        }

        /**
         * vault = `userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId`
         * (§5.8, Decision 10): csUSDC with exactly 6 decimals, integers, withdrawOnly 0 or 1
         * (`mismatch` otherwise).
         */
        static VaultView parseVault(String payload) {
            String[] f = payload.split("\\|", -1);
            if (f.length != 7) {
                throw err("mismatch", "userUsdc|nextDepositId|cap|dailyCap|signerNonce|withdrawOnly|blockedDepositId");
            }
            VaultView v = new VaultView();
            v.userUsdc = decimal6(f[0], Amt.MAX_USDC);
            v.nextDepositId = number(f[1]);
            v.cap = decimal6(f[2], Amt.MAX_USDC);
            v.dailyCap = decimal6(f[3], Amt.MAX_USDC);
            v.signerNonce = number(f[4]);
            if (!"0".equals(f[5]) && !"1".equals(f[5])) {
                throw err("mismatch", "withdrawOnly is 0 or 1");
            }
            v.withdrawOnly = "1".equals(f[5]);
            v.blockedDepositId = number(f[6]);
            return v;
        }

        /**
         * An accepted vault view of hour `period` (§5.8, F13): applied only when newer than the
         * current one (a late acceptance of an older hour changes nothing; returns false). The
         * relayers that left a set the vault has applied (exitNonce ≤ signerNonce) get
         * removedFromVaultAt = now once (C2); the first withdrawOnly view accepted while blocked
         * records blockedDepositId as the block limit (H6) and raises the value at the block to its
         * userUsdc when larger (Decision 19, fix round 1); a withdrawOnly view before the Credits block records nothing (Task 17 ruling b). Values not attested again stay as they are: the cap and daily cap of the
         * link (or of the last view) hold while attestations are stale.
         */
        boolean applyVault(VaultView v, long period, Registry reg, long now) {
            if (vaultView == null) {
                throw err("state", "the vault is not linked");
            }
            checkVaultNonce(v, period, reg.currentNonce());
            if (period <= vaultView.period) {
                return false;
            }
            v.period = period;
            v.at = now;
            vaultView = v;
            for (Relayer r : reg.relayers.values()) {
                if (r.exitNonce >= 0 && r.exitNonce <= v.signerNonce && r.removedFromVaultAt == 0) {
                    r.removedFromVaultAt = now;
                }
            }
            if (v.withdrawOnly && blocked && blockDepositLimit < 0) {
                blockDepositLimit = v.blockedDepositId;     // ruling b: only after the Credits block
                userUsdcAtBlock = userUsdcAtBlock == null ? v.userUsdc     // max of the Credits block and the
                        : userUsdcAtBlock.max(v.userUsdc);                  // vault's own block (§8.10 step 2)
            }
            return true;
        }

        /**
         * Requirement e of Task 9: the vault applies only sets this contract recorded, in nonce order,
         * so a view whose signerNonce is above the last recorded set is false, and a view newer than
         * the held one (period) whose signerNonce is below the held view's is false too (`mismatch`).
         * removedFromVaultAt and withdrawBond rely on it: an exitNonce is always above every nonce a
         * view accepted before it could show.
         */
        void checkVaultNonce(VaultView v, long period, long lastRecorded) {
            if (v.signerNonce > lastRecorded) {
                throw err("mismatch", "signerNonce " + v.signerNonce + " above the last recorded set " + lastRecorded);
            }
            if (vaultView != null && period > vaultView.period && v.signerNonce < vaultView.signerNonce) {
                throw err("mismatch", "signerNonce " + v.signerNonce + " below the held view's "
                        + vaultView.signerNonce);
            }
        }

        /** A decimal integer of 1-18 digits without sign or leading zeros (Decision 10); `mismatch` otherwise. */
        static long number(String s) {
            if (s.isEmpty() || s.length() > 18 || (s.length() > 1 && s.charAt(0) == '0')) {
                throw err("mismatch", "not a decimal integer: " + s);
            }
            for (int i = 0; i < s.length(); i++) {
                if (s.charAt(i) < '0' || s.charAt(i) > '9') {
                    throw err("mismatch", "not a decimal integer: " + s);
                }
            }
            return Long.parseLong(s);
        }

        /** A non-negative decimal with exactly 6 decimals and no leading zeros, at most max (Decision 10). */
        static BigDecimal decimal6(String s, BigDecimal max) {
            int dot = s.indexOf('.');
            if (dot < 1 || s.length() != dot + 7) {
                throw err("mismatch", "not an amount with 6 decimals: " + s);
            }
            number(s.substring(0, dot));
            for (int i = dot + 1; i < s.length(); i++) {
                if (s.charAt(i) < '0' || s.charAt(i) > '9') {
                    throw err("mismatch", "not an amount with 6 decimals: " + s);
                }
            }
            BigDecimal v = new BigDecimal(s);
            if (v.compareTo(max) > 0) {
                throw err("mismatch", "amount above " + max.toPlainString());
            }
            return v;
        }
    }

    /** The vault link (§5.1 `link`, §5.14 step 5): set once, never changed. */
    static final class Link implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        String vault;               // lowercase 0x + 40 hex
        long chainId;               // EVM_CHAIN_ID
        byte[] domain;              // the vault's EIP-712 domain separator (§6.2)
        byte[] initialSetHash;      // hashStruct(SignerSet) of set 0

        /** getLink (Decision 26). */
        String json() {
            return Json.obj().put("vault", vault).put("chainId", chainId).put("domainSeparator", Hex.of(domain))
                    .put("initialSetHash", Hex.of(initialSetHash)).end();
        }
    }

    /** The attested vault values (§5.1 `vaultView`); cap and dailyCap keep their last value while stale (F13). */
    static final class VaultView implements java.io.Serializable {
        private static final long serialVersionUID = 1L;

        BigDecimal userUsdc = Amt.ZERO;     // USDC of users in the vault (= supply + unpaid withdrawals)
        long nextDepositId;
        BigDecimal cap;             // csUSDC scale 6
        BigDecimal dailyCap;        // csUSDC scale 6
        long signerNonce;           // the signer set the vault applied
        boolean withdrawOnly;
        long blockedDepositId;
        long period = -1L;          // hour index of the view (-1: the link's values)
        long at;                    // when it was accepted

        /** getVaultView (Decision 26). */
        String json() {
            return Json.obj().put("userUsdc", userUsdc).put("nextDepositId", nextDepositId).put("cap", cap)
                    .put("dailyCap", dailyCap).put("signerNonce", signerNonce).put("withdrawOnly", withdrawOnly ? 1 : 0)
                    .put("blockedDepositId", blockedDepositId).put("period", period).put("at", at).end();
        }
    }

    // =============================================================================================
    // Gate: the state matrix of §5.12
    // =============================================================================================

    static final class Gate {
        // condition bits: one lifecycle state, plus the modifiers that hold in Normal
        static final int C_BOOTSTRAP = 1, C_AWAITING = 2, C_NORMAL = 4, C_PAUSED = 8, C_FULL = 16,
                C_BLOCKED = 32, C_MIGRATION = 64;
        static final int ALL = C_BOOTSTRAP | C_AWAITING | C_NORMAL | C_PAUSED | C_FULL | C_BLOCKED | C_MIGRATION;

        private Gate() {
        }

        /** The conditions under which a method is open. Each task adds the rows of its methods. */
        static int row(int method) {
            switch (method) {
                case M_TRANSFER:                // §5.12: every state after Normal is reached ("everything
                case M_TRANSFER_FROM:           // else: no" in Bootstrap and AwaitingVault; fix round 1)
                case M_APPROVE:
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                case M_DELIVER_CS:
                case M_CLAIM_CS:
                case M_SET_RETURN:
                case M_SET_RELAYER_RETURN:
                case M_CANCEL_APPLICATION:      // any state (N5); the 7 days and the status are checked by the method
                case M_SET_SIGNATURE_URL:       // §5.4 "immediate"; not in §5.12: open like setRelayerReturn
                case M_ATTEST:                  // every state; kinds and attesters per state checked by attest
                case M_REGISTER_VOTER:          // §5.12: every state (eligibility from the next voters attestation)
                    return ALL;
                case M_VOTE_APPLICATION:        // §5.12: Normal, also paused (finding 9: the clock stops); not blocked
                    return C_NORMAL | C_PAUSED | C_FULL;
                case M_ACTIVATE:                // §5.12: Normal, not paused, not blocked
                case M_BUYBACK_TICK:            // §5.12: Normal; not paused, not blocked (the lazy slot skips then)
                    return C_NORMAL;
                case M_CLOSE_EPOCH:             // §5.12: Normal, paused (allocation of what was bought), blocked
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                case M_PAYABLE_BOND:            // §5.12: Bootstrap and Normal; not paused, not blocked
                case M_APPLY_RELAYER:
                    return C_BOOTSTRAP | C_NORMAL;
                case M_ROTATE_SIGNER:           // not in §5.12: closed before Normal (no vault, set 0 pending);
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);   // open in Normal, also paused or blocked
                case M_PAYABLE_ORDER:           // §5.12: ask/sell, placeBid, buy: Normal only, not paused, not blocked
                case M_PLACE_BID:
                case M_BUY:
                    return C_NORMAL;
                case M_CANCEL_ORDER:            // §5.12: cancelAsk, cancelBid in every state from Normal on
                case M_CLAIM_ORDER:             // collecting the CS filled into a bid: like a cancel (ruling b)
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                case M_WITHDRAW_BOND_DEPOSIT:   // Decision 7: any state, not while paused (C1)
                    return ALL & ~(C_PAUSED | C_FULL);
                case M_APPROVE_MINT:            // Normal; blocked (ids < blockDepositLimit); not paused
                    return C_NORMAL | C_BLOCKED | C_MIGRATION;
                case M_BURN_FOR_EVM:            // Normal, blocked; paused below delayThreshold (burnNet); no full pause
                    return C_NORMAL | C_PAUSED | C_BLOCKED | C_MIGRATION;
                case M_ACTIVATE_BOOTSTRAP:      // §5.12: Bootstrap only
                    return C_BOOTSTRAP;
                case M_LEAVE:                   // §5.12: AwaitingVault (N7) and Normal, not paused (C1); blocked yes
                    return C_AWAITING | C_NORMAL | C_BLOCKED | C_MIGRATION;
                case M_SUBMIT_DIGEST:           // §5.12: every state after Normal is reached
                case M_UPDATE_STATUS:
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                case M_WITHDRAW_BOND:           // not paused (C1); every state: a founder that left in AwaitingVault
                    return ALL & ~(C_PAUSED | C_FULL);  // withdraws in Bootstrap too (N7); branches in the method
                case M_PROPOSE:                 // §5.12: propose, vote, execute in Normal, paused, blocked;
                case M_VOTE:                    // while paused only risk-lowering kinds (and the conflict
                case M_EXECUTE:                 // resolution) execute: Gov.execute checks it
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                case M_RELEASE_EXCESS:          // §5.4 releaseExcessBond: not paused (D21)
                    return C_NORMAL | C_BLOCKED | C_MIGRATION;
                case M_MIGRATE:                 // §5.12: Blocked + migration only (— in Normal and Blocked); not paused
                    return C_MIGRATION;
                case M_PAUSE:                   // §5.12: pause, approveUnpause in Normal, paused, blocked
                case M_APPROVE_UNPAUSE:
                case M_PROVE_FALSE:             // every state once the link is set (C1): no vault before
                case M_APPEAL:                  // §5.12: Normal, paused, blocked (a Slashed record exists only then)
                    return ALL & ~(C_BOOTSTRAP | C_AWAITING);
                default:
                    return 0;
            }
        }

        static int conditions(Life life, PauseState pause, long now) {
            switch (life.state) {
                case ST_BOOTSTRAP:
                    return C_BOOTSTRAP;
                case ST_AWAITING:
                    return C_AWAITING;
                default:
                    int c = C_NORMAL;
                    if (life.blocked) {
                        c |= life.migrationAt > 0L ? C_BLOCKED | C_MIGRATION : C_BLOCKED;
                    }
                    if (pause.on) {
                        c |= pause.full(now) ? C_PAUSED | C_FULL : C_PAUSED;
                    }
                    return c;
            }
        }

        /**
         * The column of §5.12 the conditions are in: Bootstrap, AwaitingVault, Normal, Blocked or
         * Blocked + migration (the pause is a modifier of the last three).
         */
        static int column(int c) {
            if ((c & (C_BOOTSTRAP | C_AWAITING)) != 0) {
                return c & (C_BOOTSTRAP | C_AWAITING);
            }
            return (c & C_MIGRATION) != 0 ? C_MIGRATION : (c & C_BLOCKED) != 0 ? C_BLOCKED : C_NORMAL;
        }

        /**
         * Refuses a method closed in the current state (§5.12; GateTest compares every cell with the
         * spec text): `state` when its column is closed and it is not a Normal method closed by the
         * block (a lifecycle state, or "—"), `blocked` for a Normal method closed by the block, then
         * `paused` for a method closed by the pause or the full pause.
         */
        static void check(int method, Life life, PauseState pause, long now) {
            int row = row(method);
            int c = conditions(life, pause, now);
            int col = column(c);
            if ((row & col) == 0) {
                if ((col & (C_BLOCKED | C_MIGRATION)) != 0 && (row & C_NORMAL) != 0) {
                    throw err("blocked", "not open while blocked");
                }
                throw err("state", "not open in this state");
            }
            if ((c & C_PAUSED) != 0 && (row & C_PAUSED) == 0) {
                throw err("paused", "not open while paused");
            }
            if ((c & C_FULL) != 0 && (row & C_FULL) == 0) {
                throw err("paused", "not open during a full pause");
            }
        }
    }

    // =============================================================================================
    // Lazy updates and bounds (Decision 30, §5.1, §5.11; Task 18)
    // =============================================================================================

    /**
     * The lazy updates every state-changing call runs before its body (Decision 30, §5.11), in one
     * fixed order: epoch roll (with the status refresh of at most 15 relayers whose participation
     * flag changed) → band roll of the UTC day → digest snapshot → slot buyback (skipped while
     * paused or blocked) → mint expiry → proposals → relayer compaction → voter eviction → auto
     * proposals → the caller's excess bond release. The steps before the mint expiry are bounded by
     * themselves (≤ 15 refreshes, one band roll of ≤ 60 steps, one snapshot, one slot of ≤ 25
     * fills) and always run, so the band is rolled before the buyback (F13) and every hour has its
     * snapshot; each charges its updates to the call's budget (MAX_LAZY = 50). The later steps take
     * what is left, one unit per record changed, and stop when it runs out: nothing is lost, the
     * next call resumes (each step works from the state, so no cursor is kept). Only the steps
     * before the mint expiry and the mint expiry run outside Normal.
     *
     * A view over the areas, built per call (not state). getBounds is computed here too.
     */
    static final class Lazy {
        static final int S_ROLL = 0, S_BAND = 1, S_SNAPSHOT = 2, S_SLOT = 3, S_MINTS = 4, S_PROPOSALS = 5,
                S_COMPACT = 6, S_VOTERS = 7, S_AUTO = 8, S_EXCESS = 9, STEPS = 10;
        /** A Slashed record is kept 30 days after the slash (N10), then while a reserve proposal on it is open. */
        static final long SLASHED_KEEP_MS = APPEAL_MS;
        /**
         * ... and while its reserve is not empty, up to max(slashedAt, appealAt) + 90 days (fix round 1):
         * then the rest moves to the pooled reserve (Registry.compact).
         */
        static final long SLASHED_CAP_MS = 90L * DAY_MS;
        /** A Rejected record whose owner did not withdraw its bond: compacted 30 days after the rejection. */
        static final long REJECTED_KEEP_MS = 30L * DAY_MS;

        final Life life;
        final Params params;
        final Ledger ledger;
        final PauseState pause;
        final CsBook cs;
        final Mints mints;
        final Rewards rewards;
        final Withdrawals withdrawals;
        final Registry reg;
        final Attest attest;
        final Trust trust;
        final Digests digests;
        final Voters voters;
        final Book book;
        final Band band;
        final Gov gov;
        final String self;          // this contract's address
        final String caller;        // the initiator (its excess bond release); null = none
        /** Units each step used in the last run (unit tests and the timing). */
        final int[] spent = new int[STEPS];

        Lazy(Life life, Params params, Ledger ledger, PauseState pause, CsBook cs, Mints mints, Rewards rewards,
             Withdrawals withdrawals, Registry reg, Attest attest, Trust trust, Digests digests, Voters voters,
             Book book, Band band, Gov gov, String self, String caller) {
            this.life = life;
            this.params = params;
            this.ledger = ledger;
            this.pause = pause;
            this.cs = cs;
            this.mints = mints;
            this.rewards = rewards;
            this.withdrawals = withdrawals;
            this.reg = reg;
            this.attest = attest;
            this.trust = trust;
            this.digests = digests;
            this.voters = voters;
            this.book = book;
            this.band = band;
            this.gov = gov;
            this.self = self;
            this.caller = caller;
        }

        World world() {
            return new World(params, life, reg, pause, mints, cs, self);
        }

        private int take(int step, int n) {
            spent[step] += n;
            return n;
        }

        /**
         * Runs the lazy steps at now with budget units (Decision 30, class comment); returns the
         * units used (≤ budget, since the fixed steps use at most 18 of 50). Never throws.
         */
        int run(long now, int budget) {
            Arrays.fill(spent, 0);
            int used = 0;
            if (life.state == ST_NORMAL) {
                if (rewards.roll(now, reg, params)) {
                    used += take(S_ROLL, refreshTouched(rewards.touched, now));    // the participation rule (§8.6)
                }
                long day = now / DAY_MS;
                if (band.refDay < day) {
                    used += take(S_BAND, 1);
                }
                band.roll(day, params, life.conservativePrice, Band.pausedFrom(pause));
                // §7.6: the digest snapshot at the first call of the hour
                Snapshot last = digests.latest();
                if (last == null || last.period < now / HOUR_MS) {
                    used += take(S_SNAPSHOT, 1);
                }
                digests.snapshot(now / HOUR_MS, ledger.totalSupply, withdrawals.next(), reg.currentNonce(),
                        mints.mintedBelow);
                if (rewards.lastDay < day) {
                    rewards.expectDay(day, reg.activeMask());
                }
                if (rewards.slotDue(now)) {
                    // the hour's snapshot: one digest expected of the Active relayers and of those Inactive
                    // for participation alone (their recovery is measured, fix round 1; Decision 17)
                    rewards.expectHour(reg.activeMask() | reg.participationOnlyMask());
                    buybackSlot(now);
                    used += take(S_SLOT, 1);
                }
            }
            used += take(S_MINTS, mints.expire(now, Math.max(0, budget - used)));
            if (life.state != ST_NORMAL) {
                return used;
            }
            World w = world();
            used += take(S_PROPOSALS, gov.proposals(now, w, budget - used));
            used += take(S_COMPACT, compactRelayers(reg, gov, cs, now, budget - used, pause.on, caller));
            used += take(S_VOTERS, voters.evictStale(now, reg, budget - used));
            used += take(S_AUTO, gov.autoProposals(now, w, budget - used));
            Relayer me = reg.byNodeWallet(caller);
            if (used < budget && !pause.on && gov.releaseDue(me, now) && cs.canCredit(me.csReturn)
                    && (!life.boundAtBlock(me) || life.boundReleaseOk(me, now))) {
                gov.releaseExcess(me, now, w);  // the caller's own release (D21); never throws here
                used += take(S_EXCESS, 1);
            }
            return used;
        }

        /**
         * The status refresh after an epoch roll: the relayers holding the slots of touched (lowest
         * slot first, at most MAX_STATUS_UPDATES - 1; the rest move at their next call or an
         * updateStatus). No signer set is recorded here: the method's own end (settleStatuses,
         * leave, rotateSigner) or the next such call records it, so a call records at most one set
         * (fix round 1). Returns the refreshes made.
         */
        private int refreshTouched(long touched, long now) {
            Relayer[] bySlot = reg.slotTable();
            long mask = reg.activeMask();
            int n = 0;
            for (long m = touched; m != 0L && n < MAX_STATUS_UPDATES - 1; m &= m - 1) {
                Relayer x = bySlot[Long.numberOfTrailingZeros(m)];
                if (x != null) {
                    Status.update(x, now, params, Registry.threshold(Long.bitCount(mask)), mask);
                    mask = reg.activeMask();
                    n++;
                }
            }
            return n;
        }

        /**
         * The buyback of the hour slot (§8.4 step 3, D1): at most min(sliceBudget, buybackFund) csUSDC
         * of the lowest asks inside the day's band, no price limit, no fee, at most 25 fills; skipped
         * (the slot consumed) while paused or blocked. The fund pays the makers (Ledger.settle: they
         * hold an entry or a reserved slot), the CS stay in the rewards (csBought, §10 I4), the fills
         * count in the band like any other. Never throws.
         */
        private void buybackSlot(long now) {
            boolean skip = (Gate.conditions(life, pause, now) & (Gate.C_PAUSED | Gate.C_BLOCKED)) != 0;
            TakeResult r = rewards.runSlot(now, skip, book, band, params, self);
            if (r == null || r.fills.isEmpty()) {
                return;
            }
            band.recordAll(r, self, now / DAY_MS, params);
            for (Fill f : r.fills) {
                ledger.settle(f.maker, f.usdc);
            }
        }

        /**
         * The relayer compaction step (§5.1 relayers, N10; Task 18 and its fix round 1), at most budget
         * records, each through Registry.compact (the node wallet's bindNonce stays as its nonce floor,
         * a Slashed record's leftover reserve moves to the pooled reserve): first the Slashed records
         * that were Rejected applications, then the other Slashed ones, then the Rejected ones, by id;
         * never the caller's own record (its call may be withdrawBond). A Slashed record goes once
         * SLASHED_KEEP_MS (30 days) after the slash, its automatic pay-prover proposal created or an
         * appeal made (so the N10 proposal is never skipped), no reserve proposal concerning it open
         * (Gov.reserveOpen), and its reserve empty or max(slashedAt, appealAt) + SLASHED_CAP_MS (90
         * days) reached, so an appeal on day 29 can still propose `return` for 60 days. A Rejected
         * record whose bond was not withdrawn goes REJECTED_KEEP_MS after the rejection, not while
         * paused (withdrawBond's rule), its bond credited to csReturn when a claim slot can take it
         * (else it waits). Returns the records compacted. Never throws.
         */
        static int compactRelayers(Registry reg, Gov gov, CsBook cs, long now, int budget, boolean paused,
                                   String caller) {
            if (budget <= 0) {
                return 0;
            }
            List<Relayer> due = new ArrayList<>();
            for (int rank = 0; rank < 3; rank++) {
                for (Relayer r : reg.relayers.values()) {
                    if (rank(r) == rank && !r.nodeWallet.equals(caller) && due(r, gov, now, paused)) {
                        due.add(r);
                    }
                }
            }
            int used = 0;
            for (Relayer r : due) {
                if (used >= budget) {
                    break;
                }
                if (r.status == RS_REJECTED && r.bondCs.signum() > 0) {
                    if (!cs.canCredit(r.csReturn)) {
                        continue;                   // no claim slot now: the bond stays, a later call retries
                    }
                    cs.credit(r.csReturn, r.bondCs);
                    r.bondCs = Amt.ZERO;
                }
                reg.compact(r, now);
                used++;
            }
            return used;
        }

        /** 0 a Slashed record that was a Rejected application, 1 another Slashed one, 2 a Rejected one, 3 none. */
        private static int rank(Relayer r) {
            if (r.status == RS_SLASHED) {
                return r.rejectedAt > 0L ? 0 : 1;
            }
            return r.status == RS_REJECTED ? 2 : 3;
        }

        /** The record may be compacted now (compactRelayers). */
        static boolean due(Relayer r, Gov gov, long now, boolean paused) {
            if (r.status == RS_REJECTED) {
                return !paused && now >= r.rejectedAt + REJECTED_KEEP_MS;
            }
            if (r.status != RS_SLASHED || now < r.slashedAt + SLASHED_KEEP_MS
                    || (r.appealHash == null && !r.proverProposal)) {
                return false;
            }
            boolean empty = r.reserveCs == null || r.reserveCs.signum() == 0;
            if (!empty && now < Math.max(r.slashedAt, r.appealAt) + SLASHED_CAP_MS) {
                return false;
            }
            return !gov.reserveOpen(r.id, now);
        }

        // ---- getBounds ------------------------------------------------------------------------------

        private static String sb(long size, long bound) {
            return Json.obj().put("size", size).put("bound", bound).end();
        }

        /**
         * getBounds (Task 18): every bounded collection of the state with its current size and its
         * bound, {"name":{"size","bound"},...} in the order of the README table.
         */
        String bounds(long now) {
            int asks = book.asks.length / Book.ASK;
            int pool = 0;
            for (int r : reg.poolRefs) {
                pool += r > 0 ? 1 : 0;
            }
            int maxReserve = 0;
            for (byte[] e : gov.props.values()) {
                Proposal p = Gov.decode(e);
                maxReserve = Math.max(maxReserve, p.payees == null ? 0 : p.payees.length / Gov.RESERVE_PAYEE);
            }
            int maxPayees = 0;
            for (byte[] l : rewards.lists.values()) {
                maxPayees = Math.max(maxPayees, (l.length - 8) / Rewards.PAYEE);
            }
            return Json.obj()
                    .raw("holders", sb(ledger.holders(), MAX_HOLDERS))
                    .raw("allowances", sb(ledger.allowanceCount(), MAX_ALLOWANCE_ENTRIES))
                    .raw("claims", sb(cs.claimableCount(), MAX_CLAIMABLE))
                    .raw("returnAddresses", sb(cs.ret.length / CsBook.RET, MAX_RETURN_ADDRESSES))
                    .raw("bondDeposits", sb(cs.bondDepositCount(), MAX_BOND_DEPOSITS))
                    .raw("pendingMints", sb(mints.pending.size(), MINT_WINDOW))
                    .raw("mintedAbove", sb(mints.mintedAbove.size(), MINT_WINDOW))
                    .raw("mintRecords", sb(mints.records.size(), MAX_MINT_RECORDS))
                    .raw("recentMints", sb(mints.recentMintCount(), MAX_MINT_RECORDS))
                    .raw("mintConflicts", sb(mints.conflicts.size(), MAX_CONFLICTS))
                    .raw("withdrawalRecords", sb(withdrawals.kept(), 2 * WITHDRAWAL_BUCKET - 1))
                    .raw("withdrawalRoots", sb(withdrawals.roots.length / 32, ROOT_FOLD - 1))
                    .raw("withdrawalFolds", sb(withdrawals.folds(), MAX_ROOT_FOLDS))
                    .raw("relayers", sb(reg.relayers.size(), MAX_RELAYERS))
                    .raw("applications", sb(reg.count(RS_APPLIED), MAX_APPLIED))
                    .raw("signerKeys", sb(reg.signerCount(), MAX_SIGNER_HISTORY))
                    .raw("nonceFloors", sb(reg.nonceFloorCount(), MAX_SIGNER_HISTORY))
                    .raw("signerSets", sb(reg.setCount(), MAX_SIGNER_SETS))
                    .raw("olderSetHashes", sb(reg.olderSetHashCount(), MAX_OLD_SET_HASHES))
                    .raw("setMembers", sb(pool, MAX_SIGNER_HISTORY))
                    .raw("attestTallies", sb(attest.exact.size(), Attest.MAX_TALLIES))
                    .raw("attestLists", sb(attest.elems.size(), Attest.MAX_LIST_TALLIES))
                    .raw("reportBodies", sb(attest.waitingBodies(), MAX_REPORT_BODIES))
                    .raw("recentTrusted", sb(trust.recentCount(), MAX_RECENT_TRUSTED))
                    .raw("digestPeriods", sb(digests.periods(), Digests.KEPT))
                    .raw("voters", sb(voters.count(), MAX_VOTERS))
                    .raw("proposals", sb(gov.props.size(), Gov.MAX_PROPOSALS))
                    .raw("openProposals", sb(gov.openCount(now, false), Gov.MAX_OPEN))
                    .raw("autoProposals", sb(gov.openCount(now, true), Gov.MAX_AUTO_OPEN))
                    .raw("reserveLists", sb(gov.listsOpen(now), Gov.MAX_RESERVE_LISTS))
                    .raw("reservePayees", sb(maxReserve, Gov.MAX_RESERVE_PAYEES))
                    .raw("versions", sb(life.versions.size(), MAX_VERSIONS))
                    .raw("asks", sb(asks, MAX_SIDE_ORDERS))
                    .raw("bids", sb(book.openBids(), MAX_SIDE_ORDERS))
                    .raw("bookRecords", sb(book.records(), MAX_BOOK_RECORDS))
                    .raw("bandDays", sb(band.days.size(), Band.MAX_DAYS))
                    .raw("payeeLists", sb(rewards.lists.size(), MAX_RELAYERS))
                    .raw("payees", sb(maxPayees, Rewards.MAX_PAYEES))
                    .raw("pendingShares", sb(rewards.pending.size(), MAX_RELAYERS))
                    .raw("departedShares", sb(rewards.departed.size(), Rewards.MAX_DEPARTED))
                    .raw("owed", sb(rewards.owedCount(), Rewards.MAX_OWED))
                    .raw("pausers", sb(pause.pausers.size(), MAX_RELAYERS))
                    .end();
        }
    }

    // =============================================================================================
    // Outer contract: state and methods
    // =============================================================================================

    private final Life life;
    private final Params params;
    private final Ledger ledger = new Ledger();
    private final PauseState pause = new PauseState();
    private final CsBook csBook = new CsBook();
    private final Mints mints = new Mints();
    private final Rewards rewards = new Rewards();
    private final Withdrawals withdrawals = new Withdrawals();
    private final Registry registry = new Registry();
    private final Attest attestations = new Attest();
    private final Trust trust = new Trust();
    private final Digests digests = new Digests();
    private final Voters voters = new Voters();
    private final Book book = new Book();
    private final Band band = new Band();
    private final Gov gov = new Gov();

    public CsUsdcBridge() {
        super();
        life = new Life(getBlockchainTimeMills());
        params = Params.initial();
    }

    /** Start of every state-changing method: the time read once, lazy updates, the state matrix. */
    private long begin(int method) {
        long now = life.tick(getBlockchainTimeMills());
        lazy().run(now, MAX_LAZY);     // Decision 30: the fixed order, 50 updates (Lazy)
        Gate.check(method, life, pause, now);
        return now;
    }

    /** The lazy runner and getBounds over the areas of this contract (not state). */
    private Lazy lazy() {
        return new Lazy(life, params, ledger, pause, csBook, mints, rewards, withdrawals, registry, attestations,
                trust, digests, voters, book, band, gov, contractAddress, initiator);
    }

    /** The areas governance reads and changes (not state). */
    private World world() {
        return new World(params, life, registry, pause, mints, csBook, contractAddress);
    }

    /** A checked Credits address, returned unchanged (base58 of 32 bytes). */
    private static String credits(String s) {
        Addr.credits(s);
        return s;
    }

    private String target(String to) {
        String t = credits(to);
        if (t.equals(contractAddress)) {
            throw err("address", "the contract itself");
        }
        return t;
    }

    // ---- Token (standard v1, §5.4) --------------------------------------------------------------

    @Override
    @Getter
    public String getName() {
        return NAME;
    }

    @Override
    @Getter
    public String getSymbol() {
        return SYMBOL;
    }

    @Override
    @Getter
    public int getDecimal() {
        return DECIMALS;
    }

    @Override
    @Getter
    public BigDecimal totalSupply() {
        return ledger.totalSupply;
    }

    @Override
    @Getter
    public BigDecimal balanceOf(String owner) {
        return ledger.balance(owner);
    }

    @Override
    @Getter
    public BigDecimal allowance(String owner, String spender) {
        return ledger.allowance(owner, spender);
    }

    @Override
    public boolean transfer(String to, BigDecimal amount) {
        begin(M_TRANSFER);
        ledger.transfer(initiator, target(to), amount, book);
        return true;
    }

    @Override
    public boolean transferFrom(String from, String to, BigDecimal amount) {
        begin(M_TRANSFER_FROM);
        String f = credits(from);
        ledger.transferFrom(initiator, f, target(to), amount, book);
        return true;
    }

    @Override
    public void approve(String spender, BigDecimal amount) {
        begin(M_APPROVE);
        ledger.approve(initiator, credits(spender), amount);
    }

    /** Always refused: csUSDC is burnt only by burnForEvm, which records the withdrawal. */
    @Override
    public boolean burn(BigDecimal amount) {
        throw err("use burnForEvm", "burn records no withdrawal");
    }

    /** Always refused: there is no admin. */
    @Override
    public boolean setFrozen(boolean frozen) {
        throw err("state", "no admin");
    }

    @Override
    public void register() {
    }

    /**
     * Incoming CS (§5.5). Every invalid payment throws, so the node returns the CS. `bond` (Decision
     * 7), `ask|price` (an ask of the amount, returns "ask <id>"), `sell|minPrice` (into the bids,
     * returns "sold <cs> for <net>"; the unsold CS to the caller's csClaimable, whose slot is checked
     * first: with none the payment throws `limit` and the CS go back).
     */
    @Override
    public String payable(BigDecimal amount, byte[] userData) {
        Payable.Cmd cmd = Payable.parse(userData);
        BigDecimal cs = Amt.cs(amount);
        long now = begin(cmd.kind == Payable.BOND ? M_PAYABLE_BOND : M_PAYABLE_ORDER);
        if (cmd.kind == Payable.BOND) {
            if (isRelayerWallet(initiator)) {
                throw err("state", "a relayer pays no bond deposit");
            }
            BondPaid paid = csBook.payBond(initiator, cs, params.bondAmount, now, new CsBook.Applied() {
                @Override
                public boolean has(String wallet) {
                    return hasApplication(wallet);
                }
            });
            String ret = "bond " + paid.total.toPlainString();
            if (paid.evictedWallet != null) {
                ret += " evicted " + paid.evictedWallet + " " + paid.evictedAmount.toPlainString();
            }
            return ret;
        }
        if (cmd.kind == Payable.ASK) {
            band.check(cmd.price, params);
            Book.admitPayee(ledger, book, initiator, null);     // an entry-less maker reserves a holder slot
            Book.Placed placed = book.ask(initiator, cs, cmd.price, now, csBook);
            payEvicted(placed);
            return "ask " + placed.id;
        }
        // sell (§5.5): the unsold CS go to the seller's csClaimable, so its slot is checked before any change
        csBook.checkCredit(initiator);
        BigDecimal floor = Book.clamp(band.floor(params));
        BigDecimal ceil = Book.clamp(band.ceil(params));
        TakeResult pre = book.previewSell(initiator, cs, cmd.price, floor, ceil, params.swapFee, MAX_FILLS);
        Book.admitPayee(ledger, book, initiator, pre.usdcGross.subtract(pre.fee));   // new seller: ≥ 1 and a slot
        TakeResult r = book.sellIntoBids(initiator, cs, cmd.price, floor, ceil, params.swapFee, MAX_FILLS);
        band.recordAll(r, initiator, now / DAY_MS, params);
        BigDecimal net = r.usdcGross.subtract(r.fee);
        for (Fill f : r.fills) {
            if (f.refund.signum() > 0) {
                ledger.settle(f.maker, f.refund);       // the remainder of a closed bid, back to its maker
            }
        }
        if (net.signum() > 0) {
            ledger.settle(initiator, net);
        }
        if (r.fee.signum() > 0) {
            rewards.addFee(r.fee);
        }
        tradeClaim(initiator, r.unspent);
        csBook.credit(initiator, r.unspent);
        return "sold " + r.cs.toPlainString() + " for " + net.toPlainString();
    }

    /**
     * Fix round 1 of Task 15: a NEW csClaimable entry created by a user trade (buy, the unsold CS
     * of a sell) needs at least 1 CS (`amount`; a payable sell then throws and the
     * node returns the CS), so filling the 1,024-claim table costs at least 1,024 CS. Adding to an
     * existing claim, cancelAsk (the maker's own escrow), and bond, reward, eviction and conversion
     * claims are not affected.
     */
    private void tradeClaim(String wallet, BigDecimal cs) {
        if (cs.signum() > 0 && cs.compareTo(BigDecimal.ONE) < 0 && csBook.claimableOf(wallet).signum() == 0) {
            throw err("amount", "a new CS claim from a trade needs at least 1 CS, got " + cs.toPlainString());
        }
    }

    /** True for the node wallet of a relayer record (any status until compacted: it holds or may hold a bond). */
    private boolean isRelayerWallet(String wallet) {
        return registry.byNodeWallet(wallet) != null;
    }

    /**
     * True while a wallet has a relayer record (the bond-deposit eviction skips it): any status until
     * the record is compacted, so an application Applied (also passed and waiting for fresh
     * conditions), Active, Inactive, Exiting or Rejected (bond not yet withdrawn). Such a wallet holds
     * no bond deposit anyway (payable bond refuses a relayer wallet, applyRelayer consumes the deposit).
     */
    private boolean hasApplication(String wallet) {
        return registry.byNodeWallet(wallet) != null;
    }

    /** Slot of the caller if it is the node wallet of an Active relayer, else -1. */
    private int activeSlotOf(String wallet) {
        Relayer r = registry.byNodeWallet(wallet);
        return r != null && r.status == RS_ACTIVE ? r.slot : -1;
    }

    /** Slots of the Active relayers. */
    private long activeMask() {
        return registry.activeMask();
    }

    /** The caller's relayer record, or "not relayer". */
    private Relayer callerRecord() {
        Relayer r = registry.byNodeWallet(initiator);
        if (r == null) {
            throw err("not relayer", "the caller is not the node wallet of a relayer");
        }
        return r;
    }

    /** vaultView.nextDepositId as attested (0 before the link). */
    private long attestedNextDepositId() {
        return life.vaultView == null ? 0L : life.vaultView.nextDepositId;
    }

    /**
     * The blockedDepositId of a vault view with withdrawOnly (H6), -1 otherwise: approvals of ids at
     * or above it are refused. Task 17 adds the Credits block.
     */
    private long blockDepositLimit() {
        return life.blockDepositLimit;
    }

    /**
     * Decision 15: in Bootstrap any version of 1-80 characters; from activateBootstrap on an admitted
     * version (the founders' declared builds, then governance).
     */
    private void checkVersion(String version, long now) {
        if (!life.admitted(version, now)) {
            throw err("version", life.state == ST_BOOTSTRAP ? "a version of 1 to " + MAX_VERSION_LENGTH + " characters"
                    : "version not admitted");
        }
    }

    /** The H4 founder cap rule (Registry.foundersReachT: founders among the signer-set members ≥ T). */
    private boolean foundersReachT(long now) {
        return registry.foundersReachT(now);
    }

    /**
     * The status rules (Status.update) for r in Normal, with the active set of now; true when its
     * status changed. Outside Normal, or for a record that is not Active or Inactive, nothing.
     */
    private boolean refresh(Relayer r, long now) {
        if (life.state != ST_NORMAL || r == null) {
            return false;
        }
        long mask = activeMask();
        return Status.update(r, now, params, Registry.threshold(Long.bitCount(mask)), mask);
    }

    /**
     * The end of a Normal call that touched relayers: refreshes the relayers holding the slots of
     * touched (lowest slot first; with the caller's refresh at most MAX_STATUS_UPDATES per call,
     * within the 50 lazy updates; the rest keep their marks and move at their next call or an
     * updateStatus), then records a signer set if the membership changed (Registry.syncSignerSet).
     */
    private void settleStatuses(long touched, long now) {
        if (life.state != ST_NORMAL) {
            return;
        }
        if (touched != 0L) {
            Relayer[] bySlot = registry.slotTable();
            int n = 0;
            for (long m = touched; m != 0L && n < MAX_STATUS_UPDATES - 1; m &= m - 1) {
                Relayer x = bySlot[Long.numberOfTrailingZeros(m)];
                if (x != null) {
                    refresh(x, now);
                    n++;
                }
            }
        }
        registry.syncSignerSet(now);
    }

    /** A status change by a method (leave): the status, then a signer set if the membership changed. */
    private void setStatus(Relayer r, int status, long now) {
        r.status = status;
        registry.syncSignerSet(now);
    }

    /** An accepted vault view (§5.8): Life.applyVault on the registry, at now. */
    private boolean applyVaultView(VaultView v, long period, long now) {
        return life.applyVault(v, period, registry, now);
    }

    /** The only place CS leave the contract (§5.6): one transfer, no user data. */
    private void emit(String to, BigDecimal cs) {
        sendTransaction(contractAddress, to, cs.doubleValue());
    }

    /** Sends the wallet's claimable CS to its return address in one emitted transfer (§5.6). */
    public void deliverCs(String wallet) {
        begin(M_DELIVER_CS);
        deliver(credits(wallet));
    }

    /** deliverCs for the caller. */
    public void claimCs() {
        begin(M_CLAIM_CS);
        deliver(initiator);
    }

    private void deliver(String wallet) {
        String to = csBook.returnOf(wallet);
        emit(to, csBook.takeForDelivery(wallet));
    }

    /** Where the caller's CS are delivered; for ordinary wallets (a relayer's go to csReturn, D15). */
    public void setReturnAddress(String addr) {
        begin(M_SET_RETURN);
        String a = target(addr);
        if (isRelayerWallet(initiator)) {
            throw err("state", "a relayer's CS go to its csReturn");
        }
        csBook.setReturn(initiator, a);
    }

    /** Takes back a bond deposit never used by an application: 7 days after the last payment (Decision 7). */
    public void withdrawBondDeposit() {
        long now = begin(M_WITHDRAW_BOND_DEPOSIT);
        if (isRelayerWallet(initiator)) {
            throw err("state", "a relayer's bond is withdrawn with withdrawBond");
        }
        Long at = csBook.bondDepositAt(initiator);
        if (at == null) {
            throw err("bond", "no bond deposit");
        }
        if (now < at + BOND_DEPOSIT_LOCK_MS) {
            throw err("time", "a bond deposit is locked for 7 days after the last payment");
        }
        csBook.bondToClaim(initiator);
    }

    // ---- Order book (§5.4, §5.9) --------------------------------------------------------------

    /**
     * Pays the owners of the orders a placement evicted (fix round 1): an ask's CS and a closed bid's
     * filled CS to the owner's csClaimable (a slot was checked by the book), an open bid's remainder
     * back to its owner (Ledger.settle; the owner held a reserved holder slot), its filled CS staying
     * on the now closed bid.
     */
    private void payEvicted(Book.Placed p) {
        boolean emitted = false;
        if (p.evicted != null) {
            if (p.evicted.ask) {
                emitted = returnCs(p.evicted.owner, p.evicted.remaining, true);
            } else if (p.evicted.remaining.signum() > 0) {
                ledger.settle(p.evicted.owner, p.evicted.remaining);
            }
        }
        if (p.evictedClosed != null) {
            returnCs(p.evictedClosed.owner, p.evictedClosed.filledCs, !emitted);
        }
    }

    /** True when returnCs(wallet, cs, …) delivers directly: below 1 CS for a wallet without a claim. */
    private boolean direct(String wallet, BigDecimal cs) {
        return cs.signum() > 0 && cs.compareTo(BigDecimal.ONE) < 0 && csBook.claimableOf(wallet).signum() == 0;
    }

    /**
     * Task 15 fix round 2: the CS a user-trade path returns to a wallet (claimOrder, cancelBid,
     * cancelAsk, an evicted ask's remainder, an evicted closed bid's fills). Below 1 CS for a wallet
     * without a claim entry no claim is opened: e = Amt.emittable(cs) is emitted to the wallet's
     * return address when e ≥ MIN_DELIVERY (the rest to the CS dust), else all of it goes to the CS
     * dust (§10 I4 exact). emitFree false (the call's one emitted transfer is used already; only
     * the second eviction of one placement): a deliverable amount becomes a claim instead (the
     * book checked the slot). Otherwise a claim (the caller checked the slot). True when it emitted.
     */
    private boolean returnCs(String wallet, BigDecimal cs, boolean emitFree) {
        if (cs.signum() == 0) {
            return false;
        }
        if (!direct(wallet, cs)) {
            csBook.credit(wallet, cs);
            return false;
        }
        BigDecimal e = Amt.emittable(cs);
        if (e.compareTo(MIN_DELIVERY) < 0) {
            csBook.dust = csBook.dust.add(cs);
            return false;
        }
        if (!emitFree) {
            csBook.credit(wallet, cs);
            return false;
        }
        csBook.dust = csBook.dust.add(cs.subtract(e));
        emit(csBook.returnOf(wallet), e);
        return true;
    }

    /** A bid of csUsdcAmount csUSDC at price (§5.4): escrowed from the caller's balance. Returns the order id. */
    public long placeBid(BigDecimal csUsdcAmount, BigDecimal price) {
        long now = begin(M_PLACE_BID);
        band.check(price, params);
        BigDecimal v = Amt.usdc(csUsdcAmount);
        BigDecimal b = ledger.balance(initiator);
        if (b.compareTo(v) < 0) {
            throw err("amount", "balance " + b.toPlainString() + " below " + v.toPlainString());
        }
        Book.Placed placed = book.bid(initiator, v, price, now, csBook);
        ledger.debit(initiator, v);
        payEvicted(placed);
        return placed.id;
    }

    /**
     * Cancels the caller's ask: its remaining CS to the caller's csClaimable (a free slot checked
     * first), or, for a remainder below 1 CS of a maker without a claim, emitted directly (below
     * 0.001 CS: to the CS dust).
     */
    public void cancelAsk(long id) {
        begin(M_CANCEL_ORDER);
        Order own = book.owned(id, initiator, true);
        if (!direct(initiator, own.remaining)) {
            csBook.checkCredit(initiator);
        }
        Order o = book.cancel(id, initiator, true);
        returnCs(initiator, o.remaining, true);    // below 1 CS without a claim: emitted or dust
    }

    /**
     * Cancels the caller's bid (also a closed one): the remaining csUSDC back to its balance
     * (Ledger.settle), the CS filled into it to its csClaimable (a free slot checked first).
     */
    public void cancelBid(long id) {
        begin(M_CANCEL_ORDER);
        Order o = book.owned(id, initiator, false);
        if (o.filledCs.signum() > 0 && !direct(initiator, o.filledCs)) {
            csBook.checkCredit(initiator);
        }
        book.cancel(id, initiator, false);
        if (o.remaining.signum() > 0) {
            ledger.settle(initiator, o.remaining);
        }
        returnCs(initiator, o.filledCs, true);    // below 1 CS without a claim: emitted or dust
    }

    /**
     * Collects the CS filled into the caller's bid into its csClaimable (ruling b: fills never
     * write the maker's claim); the bid stays open, or is removed when closed. Returns the CS.
     */
    public BigDecimal claimOrder(long id) {
        begin(M_CLAIM_ORDER);
        Order own = book.owned(id, initiator, false);
        if (!direct(initiator, own.filledCs)) {
            csBook.checkCredit(initiator);
        }
        BigDecimal cs = book.claimFills(id, initiator);
        returnCs(initiator, cs, true);              // below 1 CS without a claim: emitted or dust
        return cs;
    }

    /**
     * Buys CS from the asks (§5.4, §5.9): spends at most maxCsUsdc including the swap fee, not above
     * maxPrice (0 = no limit), at most 50 fills. The sellers' csUSDC through Ledger.settle, the fee
     * to the fund, the CS to the caller's csClaimable (its slot checked before any change).
     * Returns "bought <cs> for <spent>".
     */
    public String buy(BigDecimal maxCsUsdc, BigDecimal maxPrice) {
        long now = begin(M_BUY);
        BigDecimal budget = Amt.usdc(maxCsUsdc);
        BigDecimal mp = Amt.price(maxPrice);
        BigDecimal b = ledger.balance(initiator);
        if (b.compareTo(budget) < 0) {
            throw err("amount", "balance " + b.toPlainString() + " below " + budget.toPlainString());
        }
        csBook.checkCredit(initiator);
        TakeResult r = book.takeAsks(initiator, budget, mp.signum() == 0 ? null : mp, Book.clamp(band.floor(params)),
                Book.clamp(band.ceil(params)), params.swapFee, MAX_FILLS);
        band.recordAll(r, initiator, now / DAY_MS, params);
        for (Fill f : r.fills) {
            ledger.settle(f.maker, f.usdc);
        }
        BigDecimal spent = r.usdcGross.add(r.fee);
        if (spent.signum() > 0) {
            ledger.debit(initiator, spent);
        }
        if (r.fee.signum() > 0) {
            rewards.addFee(r.fee);
        }
        tradeClaim(initiator, r.cs);
        csBook.credit(initiator, r.cs);
        return "bought " + r.cs.toPlainString() + " for " + spent.toPlainString();
    }

    private static String orders(List<Order> list) {
        StringBuilder sb = new StringBuilder("[");
        for (Order o : list) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            sb.append(o.json());
        }
        return sb.append(']').toString();
    }

    /** The open asks, lowest price first, then id; at most count (≤ 100). */
    @Getter
    public String getAsks(int count) {
        return orders(book.list(true, Math.max(0, Math.min(count, MAX_LIST))));
    }

    /** The open bids, highest price first, then id; at most count (≤ 100). Closed bids are not listed. */
    @Getter
    public String getBids(int count) {
        return orders(book.list(false, Math.max(0, Math.min(count, MAX_LIST))));
    }

    /**
     * The daily band (§5.9, Decision 21): {"refPrice","floor","ceil","refDay","idleDays","lastPrice",
     * "vwap7"}, rolled to the current day as the next call would (without changing the state);
     * floor and ceil as the book uses them (clamped to the price range); all 0 and refDay -1 before
     * the opening.
     */
    @Getter
    public String getMarket() {
        Band b = band.copy();
        if (life.state == ST_NORMAL) {
            b.roll(Math.max(getBlockchainTimeMills(), life.lastTime) / DAY_MS, params, life.conservativePrice,
                    Band.pausedFrom(pause));
        }
        return Json.obj().put("refPrice", b.refPrice).put("floor", Book.clamp(b.floor(params)).setScale(6))
                .put("ceil", Book.clamp(b.ceil(params)).setScale(6)).put("refDay", b.refDay)
                .put("idleDays", (long) b.idleDays).put("lastPrice", b.lastPrice).put("vwap7", b.vwap7()).end();
    }

    /** {"id","side","owner","price","remaining","filledCs","at"} of an order (also a closed bid), or "". */
    @Getter
    public String getOrder(long id) {
        Order o = book.get(id);
        return o == null ? "" : o.json();
    }

    // ---- Bridge (§5.4, §5.7) ------------------------------------------------------------------

    /**
     * A relayer's approval of a deposit (§5.7): "pending k", "minted", "done", "mismatch" or
     * "evicted" (the caller's earlier approval was evicted and this hash is not present: nothing is
     * recorded; re-send while getMint lists the slot as evicted, README). A mismatch starts the full
     * mint-mismatch pause once and is returned, not thrown.
     */
    public String approveMint(long depositId, String to, BigDecimal amount, BigDecimal maxCsPrice, String evmTxHash,
                              String version) {
        long now = begin(M_APPROVE_MINT);
        refresh(registry.byNodeWallet(initiator), now);
        int slot = activeSlotOf(initiator);
        if (slot < 0) {
            throw err("not relayer", "the caller is not the node wallet of an active relayer");
        }
        checkVersion(version, now);
        MintData d = MintData.of(depositId, to, amount, maxCsPrice, evmTxHash);
        long mask = activeMask();
        long bit = 1L << slot;
        boolean approvedMinted = (mints.mintedApprovers(depositId) & bit) != 0L;
        MintResult r = mints.approve(d, slot, mask, Registry.threshold(Long.bitCount(mask)), now,
                attestedNextDepositId(), blockDepositLimit());
        if (r.minted != null) {
            mintFor(r.minted, now);
            rewards.onMint(mints.mintedApprovers(depositId), mask);     // Decision 17: once per (slot, id)
        }
        if (r.newConflict) {                // the pause starts once, when the conflict appears
            pause.mismatch(now, depositId);
        }
        if (r.orphanMask != 0L) {           // §7.7: one orphan mark per relayer and id (Mints marks each once)
            Relayer[] bySlot = registry.slotTable();
            for (long m = r.orphanMask; m != 0L; m &= m - 1) {
                Relayer x = bySlot[Long.numberOfTrailingZeros(m)];
                if (x != null && (x.status == RS_ACTIVE || x.status == RS_INACTIVE)) {
                    x.addOrphan(now);
                }
            }
        }
        settleStatuses(r.orphanMask, now);
        if ("evicted".equals(r.code)) {
            return r.code;                  // nothing recorded: re-send once the hash is back (README)
        }
        if ("done".equals(r.code) && !approvedMinted && (mints.mintedApprovers(depositId) & bit) != 0L
                && mints.recentlyMinted(depositId, now)) {
            rewards.countDone(slot);        // a late approval of the minted data within 10 minutes, once
        }
        return "pending".equals(r.code) ? "pending " + r.count : r.code;
    }

    /**
     * The mint of §5.7.1: amount A = bridgeFee (to the fund) + the conversion (the sellers' csUSDC
     * and the swap fee) + the rest to `to`. The conversion takes asks inside the daily band, not
     * above maxCsPrice (0 = none), for conversionBudget(net) including the swap fee; the CS go to
     * csClaimable[to]. A mint never fails (§5.7.1): when `to` cannot get a claim slot (full table,
     * no entry, nothing undeliverable to displace) the conversion is skipped and the whole net is
     * minted to `to`, as with an empty book; so it is while blocked (no fills, §8.10 step 1; mints
     * continue until blockDepositLimit, I13). The ask makers are paid with Ledger.mint (exempt from
     * the holder rule; their holder slots are reserved by the book anyway).
     */
    private void mintFor(MintData d, long now) {
        BigDecimal fee = Withdrawals.fee(params, life).min(d.amount);     // none while blocked (fix round 1)
        BigDecimal net = d.amount.subtract(fee);
        // no fills while blocked (§8.10 step 1): the whole net is minted, as with an empty book
        TakeResult r = !life.blocked && csBook.canCredit(d.to) ? band.convert(book, params, d.to, net, d.maxCsPrice)
                : new TakeResult();
        BigDecimal toFund = fee.add(r.fee);
        if (toFund.signum() > 0) {
            ledger.mintOutside(toFund);
            rewards.addFee(toFund);
        }
        for (Fill f : r.fills) {
            ledger.mint(f.maker, f.usdc);
        }
        band.recordAll(r, d.to, now / DAY_MS, params);
        BigDecimal rest = net.subtract(r.usdcGross).subtract(r.fee);
        if (rest.signum() > 0) {
            ledger.mint(d.to, rest);
        }
        csBook.credit(d.to, r.cs);
    }

    /**
     * Burns csUSDC for USDC on Polygon (§5.4): the bridge fee to the fund, amount − fee burnt, a
     * kind-0 withdrawal recorded whose Claim the relayers sign. Returns the withdrawal id.
     */
    public long burnForEvm(BigDecimal amount, String evmAddress) {
        long now = begin(M_BURN_FOR_EVM);
        BigDecimal net = Withdrawals.burnNet(amount, evmAddress, params, pause, life, now);
        BigDecimal bridgeFee = Withdrawals.fee(params, life);       // none while blocked (fix round 1)
        BigDecimal a = net.add(bridgeFee);
        BigDecimal b = ledger.balance(initiator);
        if (b.compareTo(a) < 0) {
            throw err("amount", "balance " + b.toPlainString() + " below " + a.toPlainString());
        }
        if (bridgeFee.signum() > 0) {
            ledger.debit(initiator, bridgeFee);
            rewards.addFee(bridgeFee);
        }
        ledger.burn(initiator, net);
        return withdrawals.add(Eip712.KIND_EVM, initiator, evmAddress, "", "", net, now);
    }

    /**
     * migrate(amount, newCreditsAddress, fallbackEvmAddress) (§5.4, §8.10 step 6; Decisions 27, 28):
     * Blocked + migration only, not paused (Gate). Opens at the migration proposal's executedAt +
     * 7 days (`time`). As burnForEvm with kind 1 and no bridge fee: amount ≥ minWithdrawal and ≤
     * vaultView.dailyCap (`amount`, `cap`), the whole amount burnt and recorded as a kind-1
     * withdrawal to the registered new vault, creditsTo = newCreditsAddress (a Credits address, not
     * all zero, not this contract, not the new contract), fallback = the user's Polygon address (valid, not zero, not the
     * vault, not the USDC token, not the new vault: `address`). The contract does not enforce the
     * vault's migrationTime(): relayers and the claim page hold kind-1 claims until it (Decision 27).
     * Returns the withdrawal id.
     */
    public long migrate(BigDecimal amount, String newCreditsAddress, String fallbackEvmAddress) {
        long now = begin(M_MIGRATE);
        if (now < life.migrationAt + MIGRATE_DELAY_MS) {
            throw err("time", "migrate opens at " + (life.migrationAt + MIGRATE_DELAY_MS));
        }
        byte[] ct = Addr.credits(newCreditsAddress);
        if (Addr.isZero(ct) || newCreditsAddress.equals(contractAddress)
                || newCreditsAddress.equals(life.migrationCredits)) {
            throw err("address", "the user's new Credits address is neither all zero, this contract nor the new one");
        }
        Addr.key(newCreditsAddress);                    // canonical base58
        String fb = Addr.evm(fallbackEvmAddress);
        if (fb.equals(life.link.vault) || fb.equals(USDC_TOKEN) || fb.equals(life.migrationVault)) {
            throw err("address", "the fallback is the user's own Polygon address: not the vault, the USDC token "
                    + "or the new vault");
        }
        BigDecimal a = Amt.usdc(amount);
        if (a.compareTo(params.minWithdrawal) < 0) {
            throw err("amount", "below the minimum withdrawal " + params.minWithdrawal.toPlainString());
        }
        if (a.compareTo(life.vaultView.dailyCap) > 0) {
            throw err("cap", "above the daily cap " + life.vaultView.dailyCap.toPlainString() + ": split it");
        }
        BigDecimal b = ledger.balance(initiator);
        if (b.compareTo(a) < 0) {
            throw err("amount", "balance " + b.toPlainString() + " below " + a.toPlainString());
        }
        ledger.burn(initiator, a);
        return withdrawals.add(Eip712.KIND_MIGRATION, initiator, life.migrationVault, newCreditsAddress, fb, a, now);
    }

    // ---- Relayers (§5.4) -------------------------------------------------------------------------

    /** Bind.verify on this contract and EVM_CHAIN_ID: both signatures mandatory ("signature"). */
    private void verifyBind(String node, String evmWallet, String evmSigner, String csReturn, long nonce,
                            String walletSig, String signerSig) {
        Bind.verify(EVM_CHAIN_ID, contractAddress, node, evmWallet, evmSigner, csReturn, nonce, walletSig, signerSig);
    }

    /** Printable ASCII without spaces, 1 to max characters ("address" otherwise). */
    private static String text(String s, int max, String what) {
        if (s == null || s.isEmpty() || s.length() > max) {
            throw err("address", what + " must have 1 to " + max + " characters");
        }
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c <= 0x20 || c >= 0x7f) {
                throw err("address", what + " must be printable ASCII without spaces");
            }
        }
        return s;
    }

    private static String signatureUrl(String url) {
        text(url, MAX_URL, "signatureUrl");
        if (!url.startsWith("https://") || url.length() == 8) {
            throw err("address", "signatureUrl must be an https:// URL");
        }
        return url;
    }

    /**
     * Applies as a relayer (§5.4): the caller's whole bond deposit (exactly the bond amount) becomes
     * its bond; evmWallet and evmSigner both sign Bind with the node wallet's nonce (0, or the floor
     * its compacted records left, Registry.applyNonce).
     * Status Applied with the lowest free slot (its old approvals are cleared, Decision 8); in Normal
     * the 14-day vote opens. Returns the relayer id.
     */
    public long applyRelayer(String evmWallet, String evmSigner, String csReturn, String signatureUrl, String nodeApi,
                             String version, String walletSig, String signerSig) {
        long now = begin(M_APPLY_RELAYER);
        checkVersion(version, now);
        String wallet = Addr.evm(evmWallet);
        String signer = Addr.evm(evmSigner);
        String ret = target(csReturn);
        signatureUrl(signatureUrl);
        text(nodeApi, MAX_NODE_API, "nodeApi");
        if (registry.relayers.size() >= MAX_RELAYERS) {
            // fix round 1: a full table evicts the oldest Rejected record whose bond may leave (7 days
            // after the rejection, not paused, a claim slot for csReturn); none: checkNew refuses `limit`
            Relayer victim = registry.rejectedVictim(now, pause.on, csBook);
            if (victim != null && !victim.nodeWallet.equals(initiator)) {
                registry.evictRejected(victim, csBook, now);
            }
        }
        registry.checkNew(initiator, wallet, signer);
        BigDecimal deposit = csBook.bondDeposit(initiator);
        if (deposit == null || deposit.compareTo(params.bondAmount) != 0) {
            throw err("bond", "a bond deposit of exactly " + params.bondAmount.toPlainString() + " CS is needed");
        }
        verifyBind(initiator, wallet, signer, ret, registry.applyNonce(initiator), walletSig, signerSig);
        Relayer r = registry.add(initiator, wallet, signer, ret, signatureUrl, nodeApi, version,
                csBook.removeBondDeposit(initiator), now);
        mints.clearSlot(r.slot);
        pause.clearSlot(r.slot);
        attestations.clearSlot(r.slot);
        digests.clearSlot(r.slot);
        gov.clearSlot(r.slot);
        if (!rewards.releaseSlot(r.slot, csBook)) {
            throw err("limit", "the slot's previous relayer has rewards pending and the departed table is full:"
                    + " closeEpoch after deliverCs frees claim slots");
        }
        rewards.clearSlot(r.slot);
        Voters.clearRelayerSlot(registry, r.slot);
        if (life.state == ST_NORMAL) {
            r.voteStart = now;
            r.voteEnd = now + VOTE_MS;
        }
        return r.id;
    }

    /** Withdraws an application 7 days after applying (§5.4): Cancelled, the bond to csClaimable[csReturn]. */
    public void cancelApplication() {
        long now = begin(M_CANCEL_APPLICATION);
        Relayer r = callerRecord();
        if (r.status != RS_APPLIED) {
            throw err("state", "only an application in status Applied is cancelled");
        }
        if (now < r.appliedAt + APPLICATION_LOCK_MS) {
            throw err("time", "an application is cancelled at least 7 days after applying");
        }
        csBook.checkCredit(r.csReturn);            // limit before any change: the bond stays (D24)
        csBook.credit(r.csReturn, r.bondCs);
        r.bondCs = Amt.ZERO;
        r.status = RS_CANCELLED;
        registry.compact(r, now);
    }

    /** The https base URL where the caller's relayer publishes signatures and digests. */
    public void setSignatureUrl(String url) {
        long now = begin(M_SET_SIGNATURE_URL);
        Relayer r = callerRecord();
        refresh(r, now);
        r.signatureUrl = signatureUrl(url);
        settleStatuses(0L, now);
    }

    /** A new csReturn, signed by the registered evmWallet as Bind over the current signer and bindNonce (D15). */
    public void setRelayerReturn(String csReturn, String walletSig) {
        long now = begin(M_SET_RELAYER_RETURN);
        Relayer r = callerRecord();
        refresh(r, now);
        String ret = target(csReturn);
        Bind.verifyWallet(EVM_CHAIN_ID, contractAddress, r.nodeWallet, r.evmWallet, r.evmSigner, ret, r.bindNonce,
                walletSig);
        r.csReturn = ret;
        r.bindNonce++;
        settleStatuses(0L, now);
    }

    /**
     * A new signer key (§5.4): Bind by the registered evmWallet and the new key over the unchanged
     * csReturn and bindNonce; the key was never registered (M1); status Active or Inactive. If the
     * relayer is in the current signer set, a new set carrying the new key is recorded (F3); when
     * that set cannot be recorded (fewer than 2 members) the rotation is refused (state).
     */
    public void rotateSigner(String evmSigner, String walletSig, String signerSig) {
        long now = begin(M_ROTATE_SIGNER);
        Relayer r = callerRecord();
        refresh(r, now);
        String signer = Addr.evm(evmSigner);
        registry.checkRotate(r, signer, now);
        verifyBind(r.nodeWallet, r.evmWallet, signer, r.csReturn, r.bindNonce, walletSig, signerSig);
        registry.rotate(r, signer, now);
        r.bindNonce++;
        if (registry.inCurrent(r)) {
            registry.recordSignerSet(now);
        }
        settleStatuses(0L, now);
    }

    // ---- Attestations (§5.8) ---------------------------------------------------------------------

    /** The slots that attest now: the applicants in Bootstrap, the active relayers otherwise (§5.8). */
    private long attesters() {
        return life.state == ST_BOOTSTRAP ? registry.mask(RS_APPLIED) : activeMask();
    }

    /**
     * A value good for its subject: T active relayers; in Bootstrap at least 3 applicants, 2 votes
     * and more than half of the other applicants (Attest.accepted).
     */
    private boolean acceptedPositive(long yesMask, int subjectSlot) {
        return Attest.accepted(yesMask, attesters(), subjectSlot, life.state == ST_BOOTSTRAP, true);
    }

    /** A value that harms its subject: more than half of the active relayers (Bootstrap: as positive). */
    private boolean acceptedNegative(long noMask, int subjectSlot) {
        return Attest.accepted(noMask, attesters(), subjectSlot, life.state == ST_BOOTSTRAP, false);
    }

    /**
     * A relayer's attestation (§5.8): "pending k", "accepted" or "evicted" (an exact payload whose
     * key evicted the caller earlier and whose hash is absent: nothing recorded; re-send while
     * getAttestation does not count the slot, README). Open kinds: conditions and participation; in
     * Bootstrap the applicants attest, in AwaitingVault only link (Task 8), in Normal the active
     * relayers; payees (Task 15). Participation (Decision 17) counts today's conditions and yesterday's
     * report, once per relayer and day (Rewards).
     */
    public String attest(long period, String kind, String payload, String version) {
        long now = begin(M_ATTEST);
        refresh(registry.byNodeWallet(initiator), now);
        Relayer r = attester(kind);
        checkVersion(version, now);
        if (payload == null || payload.isEmpty()) {
            throw err("mismatch", "empty payload");
        }
        if (payload.length() > MAX_PAYLOAD) {
            throw err("limit", "a payload has at most " + MAX_PAYLOAD + " characters");
        }
        for (int i = 0; i < payload.length(); i++) {
            char c = payload.charAt(i);
            if (c <= 0x20 || c >= 0x7f) {
                throw err("mismatch", "a payload is printable ASCII without spaces");
            }
        }
        long today = now / DAY_MS;
        String ret;
        long[] touched = {0L};
        boolean[] repeat = {false};         // the same exact payload again: re-evaluated, counted once
        if (K_CONDITIONS.equals(kind)) {
            ret = attestConditions(r, period, payload, today, touched);
        } else if (K_PARTICIPATION.equals(kind)) {
            ret = attestParticipation(r, period, payload, today, repeat);
        } else if (K_LINK.equals(kind)) {
            repeat[0] = attestations.slotState(K_LINK, period, 0, r.slot) == Attest.SLOT_COUNTED;
            ret = attestLink(r, period, payload, now);
        } else if (K_VOTERS.equals(kind)) {
            ret = attestVoters(r, period, payload, today, repeat);
        } else if (K_PAYEES.equals(kind)) {
            ret = attestPayees(r, period, payload);
        } else if (K_RESERVE_PAYEES.equals(kind)) {
            ret = attestReservePayees(r, period, payload, now);
        } else {
            repeat[0] = attestations.slotState(K_VAULT, period, 0, r.slot) == Attest.SLOT_COUNTED;
            ret = attestVault(r, period, payload, now);
        }
        r.version = version;
        if (life.state == ST_NORMAL && !"evicted".equals(ret)) {     // Decision 17: once per slot and day
            if (K_CONDITIONS.equals(kind)) {
                rewards.countConditions(r.slot, period, today);
            } else if (K_PARTICIPATION.equals(kind)) {
                rewards.countReport(r.slot, period, today);
            }
        }
        settleStatuses(touched[0], now);
        return ret;
    }

    /**
     * The caller's record if it may attest this kind now (§5.12): in Bootstrap an applicant,
     * conditions and participation; in AwaitingVault an active founder, link only; in Normal an
     * active relayer, conditions, participation, vault and voters (payees, reservePayees with
     * their tasks).
     */
    private Relayer attester(String kind) {
        if (!Attest.isKind(kind)) {
            throw err("mismatch", "unknown attestation kind");
        }
        Relayer r = registry.byNodeWallet(initiator);
        boolean bootstrap = life.state == ST_BOOTSTRAP;
        if (r == null || r.status != (bootstrap ? RS_APPLIED : RS_ACTIVE)) {
            throw err("not relayer", bootstrap ? "the caller is not an applicant" : "the caller is not an active relayer");
        }
        boolean open;
        if (life.state == ST_AWAITING) {
            open = K_LINK.equals(kind);
        } else {
            open = K_CONDITIONS.equals(kind) || K_PARTICIPATION.equals(kind)
                    || (!bootstrap && (K_VAULT.equals(kind) || K_VOTERS.equals(kind) || K_PAYEES.equals(kind)
                    || K_RESERVE_PAYEES.equals(kind)));
        }
        if (!open) {
            throw err("state", "kind " + kind + " is not open in this state");
        }
        return r;
    }

    /** A decimal integer of 1-18 digits without sign or leading zeros (Decision 10); `mismatch` otherwise. */
    private static long number(String s) {
        return Life.number(s);
    }

    /** The outcome of a conditions element by the rule now: Attest.YES, Attest.NO or 0. */
    private int conditionOutcome(long period, int subjectSlot, int index) {
        long[] m = attestations.masks(K_CONDITIONS, period, subjectSlot, index);
        if (acceptedPositive(m[0], subjectSlot)) {
            return Attest.YES;
        }
        return acceptedNegative(m[1], subjectSlot) ? Attest.NO : 0;
    }

    /**
     * conditions = `relayerId:DTF,...` sorted by id over Applied/Active/Inactive relayers, the
     * caller's own entry `uuu`; period = today or yesterday (UTC). Each value is tallied per
     * element (Decision 9). In Normal an element is decided once; in Bootstrap the elements of the
     * payload are re-evaluated against the current applicants at every submission (a later
     * majority can overturn an outcome). A decided day (all three true, or one false) updates the
     * subject's runs (§5.3). In Normal a submitted value that differs from the decided one on two
     * consecutive days counts in the submitter's conditionDivergences (rewards only, finding 1b).
     */
    private String attestConditions(Relayer me, long period, String payload, long today, long[] touched) {
        if (period != today && period != today - 1) {
            throw err("time", "conditions are attested for the current or the previous UTC day");
        }
        String[] items = payload.split(",", -1);
        if (items.length > MAX_RELAYERS) {
            throw err("limit", "at most " + MAX_RELAYERS + " relayers");
        }
        Relayer[] rs = new Relayer[items.length];
        long[] subjects = new long[items.length];
        int[][] values = new int[items.length][];
        long prev = -1L;
        for (int i = 0; i < items.length; i++) {
            String it = items[i];
            int c = it.indexOf(':');
            if (c < 0 || it.length() != c + 4) {
                throw err("mismatch", "an entry is id:DTF");
            }
            long id = number(it.substring(0, c));
            if (id <= prev) {
                throw err("mismatch", "entries sorted by id, once each");
            }
            prev = id;
            Relayer s = registry.byId(id);
            if (s == null || s.slot < 0
                    || (s.status != RS_APPLIED && s.status != RS_ACTIVE && s.status != RS_INACTIVE)) {
                throw err("mismatch", "relayer " + id + " is not Applied, Active or Inactive");
            }
            int[] v = new int[3];
            for (int k = 0; k < 3; k++) {
                char ch = it.charAt(c + 1 + k);
                if (ch != '1' && ch != '0' && ch != 'u') {
                    throw err("mismatch", "a value is 1, 0 or u");
                }
                v[k] = ch == '1' ? 1 : ch == '0' ? 0 : -1;
            }
            if (s == me && (v[0] != -1 || v[1] != -1 || v[2] != -1)) {
                throw err("mismatch", "the own entry is uuu");
            }
            rs[i] = s;
            subjects[i] = s.slot;
            values[i] = v;
        }
        attestations.removeBefore(K_CONDITIONS, today - 1);
        attestations.submitElements(K_CONDITIONS, period, me.slot, subjects, values);
        boolean bootstrap = life.state == ST_BOOTSTRAP;
        Relayer[] bySlot = bootstrap ? null : registry.slotTable();
        long active = bootstrap ? 0L : activeMask();
        int definite = 0;
        int open = 0;
        for (int i = 0; i < rs.length; i++) {
            Relayer s = rs[i];
            boolean changed = false;
            for (int k = 0; k < 3; k++) {
                int d = attestations.decided(K_CONDITIONS, period, s.slot, k);
                if (bootstrap || d == 0) {
                    int nd = conditionOutcome(period, s.slot, k);
                    if (nd != d) {
                        attestations.decide(K_CONDITIONS, period, s.slot, k, nd);
                        changed = true;
                        if (!bootstrap) {           // Normal: d was 0, nd is final
                            long[] m = attestations.masks(K_CONDITIONS, period, s.slot, k);
                            countConditionDivergences(bySlot, (nd == Attest.YES ? m[1] : m[0]) & active, period,
                                    s.slot, k);
                        }
                    }
                    d = nd;
                } else if (attestations.differs(K_CONDITIONS, period, me.slot, s.slot, k)) {
                    countConditionDivergences(bySlot, (1L << me.slot) & active, period, s.slot, k);
                }
                if (values[i][k] >= 0) {
                    definite++;
                    if (d == 0) {
                        open++;
                    }
                }
            }
            if (changed) {
                conditionsDay(s, period);
                touched[0] |= 1L << s.slot;
            }
        }
        if (definite > 0 && open == 0) {
            return "accepted";
        }
        return "pending " + Long.bitCount(attestations.submitted(K_CONDITIONS, period) & attesters());
    }

    /**
     * The Active relayers of mask now differ from the decided value of (subject, index) on day:
     * each pair of consecutive days with such a difference on the same value adds one to the
     * relayer's conditionDivergences, which lowers its rewards only (Task 15); it never feeds the
     * divergence rule of §7.7 (§5.8 findings 1b and 8).
     */
    private void countConditionDivergences(Relayer[] bySlot, long mask, long day, int subjectSlot, int index) {
        for (long m = mask; m != 0; m &= m - 1) {
            int slot = Long.numberOfTrailingZeros(m);
            Relayer x = bySlot[slot];
            if (x != null) {
                int pairs = attestations.divergencePairs(K_CONDITIONS, day, slot, subjectSlot, index);
                x.conditionDivergences += pairs;
                rewards.penalize(slot, pairs);  // rewards only (§5.8): fewer done in the epoch
            }
        }
    }

    /**
     * The runs of §5.3 after a decision about subject s on day: all three true → the ok run goes
     * on (or starts) and the fail run ends; one false → the reverse. A day with undecided values
     * extends neither (an outcome overturned in Bootstrap to undecided leaves the runs as they
     * are); a day before the last decided one changes nothing (Status.conditionsRun, which also
     * counts the fail days of the run for the 30-day rule of §8.6).
     */
    private void conditionsDay(Relayer s, long day) {
        int ok = 0;
        boolean fail = false;
        for (int k = 0; k < 3; k++) {
            int d = attestations.decided(K_CONDITIONS, day, s.slot, k);
            ok += d == Attest.YES ? 1 : 0;
            fail |= d == Attest.NO;
        }
        Status.conditionsRun(s, day, !fail && ok == 3, fail);
    }

    /**
     * participation = `day|chunkIndex|chunkCount|listHash|w1,w2,...` (Decision 10), period = day,
     * one of the 30 days before today, any order; then Attest.report.
     */
    private String attestParticipation(Relayer me, long period, String payload, long today, boolean[] repeat) {
        String[] f = payload.split("\\|", -1);
        if (f.length != 5) {
            throw err("mismatch", "day|chunkIndex|chunkCount|listHash|wallets");
        }
        long day = number(f[0]);
        if (day != period) {
            throw err("mismatch", "the payload day differs from the period");
        }
        long chunk = number(f[1]);
        long count = number(f[2]);
        if (count < 1 || count > Attest.maxChunks(K_PARTICIPATION) || chunk >= count) {
            throw err("mismatch", "chunkIndex < chunkCount ≤ " + Attest.maxChunks(K_PARTICIPATION));
        }
        byte[] listHash = Hex.bytes(f[3], 32, "mismatch");
        String[] ws = f[4].isEmpty() ? new String[0] : f[4].split(",", -1);
        int n = ws.length;
        if (n > REPORT_CHUNK || (chunk < count - 1 && n != REPORT_CHUNK) || (n == 0 && count != 1)) {
            throw err("mismatch", "a chunk holds " + REPORT_CHUNK + " wallets, the last one 1 to " + REPORT_CHUNK);
        }
        byte[] keys = new byte[32 * n];
        for (int i = 0; i < n; i++) {
            System.arraycopy(Addr.credits(ws[i]), 0, keys, 32 * i, 32);
        }
        if (!Attest.sortedKeys(keys)) {
            throw err("mismatch", "wallets sorted by key, once each");
        }
        if (day >= today || day < today - TRUST_WINDOW) {
            throw err("time", "a report is for one of the " + TRUST_WINDOW + " days before today");
        }
        if (count == 1 && !Arrays.equals(Keccak.hash(keys), listHash)) {
            throw err("mismatch", "listHash is not the keccak of the list");
        }
        byte[] hash = Keccak.hash(payload.getBytes(java.nio.charset.StandardCharsets.US_ASCII));
        repeat[0] = attestations.slotState(K_PARTICIPATION, day, (int) chunk, me.slot) == Attest.SLOT_COUNTED;
        return attestations.report(trust, day, (int) chunk, (int) count, listHash, keys, hash, me.slot, attesters(),
                life.state == ST_BOOTSTRAP, today);
    }

    /**
     * link (§5.8, §5.14 step 5), period 0 (the only one: the link is attested once; `time`
     * otherwise): Life.parseLink, then the exact payload is counted; accepted when more than half
     * of the active founders submitted it (N12): the link is set and the state becomes Normal.
     */
    private String attestLink(Relayer me, long period, String payload, long now) {
        if (period != 0L) {
            throw err("time", "the link is attested for period 0");
        }
        Life.LinkPayload p = Life.parseLink(payload, registry.set(0L), foundersReachT(now));
        long counted = attesters();
        long mask = attestations.submitExact(K_LINK, 0L, 0, payloadHash(payload), me.slot, counted);
        if (mask == 0L) {
            return "evicted";
        }
        int c = Long.bitCount(mask & counted);
        if (2 * c <= Long.bitCount(counted)) {
            return "pending " + c;
        }
        life.applyLink(p, now);
        band.roll(now / DAY_MS, params, life.conservativePrice);    // the opening: ref = the conservative price
        attestations.removePeriod(K_LINK, 0L);
        Voters.openVotes(registry, now);    // applicants left Applied by Bootstrap: 14 days from now
        return "accepted";
    }

    /**
     * vault (§5.8): the hour index of the view, the current or the previous hour only (`time`), so
     * one slot cannot push a pending honest hour out with a far-future one; accepted at T active
     * submitters of the same payload, then applied if newer than the view held (applyVaultView).
     * A submission joining an accepted payload answers "accepted".
     */
    private String attestVault(Relayer me, long period, String payload, long now) {
        long hour = now / HOUR_MS;
        if (period != hour && period != hour - 1) {
            throw err("time", "a vault view is attested for the current or the previous hour");
        }
        VaultView v = Life.parseVault(payload);
        life.checkVaultNonce(v, period, registry.currentNonce());
        byte[] hash = payloadHash(payload);
        long counted = attesters();
        long mask = attestations.submitExact(K_VAULT, period, 0, hash, me.slot, counted);
        if (mask == 0L) {
            return "evicted";
        }
        Tally t = attestations.tally(K_VAULT, period, 0);
        int i = t.find(Mints.words(hash));
        if (t.states[i] == Tally.DONE) {
            return "accepted";
        }
        if (!acceptedPositive(mask, -1)) {
            return "pending " + Long.bitCount(mask & counted);
        }
        t.states[i] = Tally.DONE;
        applyVaultView(v, period, now);
        return "accepted";
    }

    /**
     * payees = `relayerId|wallet:amount,...` (§5.8, Decision 10): period = the current epoch index
     * (`time`), chunk = relayerId, a relayer holding a slot (`mismatch`); the list as
     * Rewards.parsePayees (whole CS, by amount descending then key, at most MAX_PAYEES). An exact
     * payload: accepted at T active relayers (one accepted list per relayer and epoch); the
     * accepted list is the relayer's payees for this epoch's share (the roll copies it into the
     * relayer's pending entry, so a list never waits for a pending share; fix round 2).
     */
    /**
     * reservePayees = `relayerId|reimburse|wallet:amount,...` (§5.8, §8.8 N4), period = the id of an
     * open reserve reimbursement proposal of that relayer (`state` otherwise): CS with 6 decimals,
     * at least 0.001 each, sorted by raw key, at most Gov.MAX_RESERVE_PAYEES (`limit`). Accepted at
     * T active relayers: the list is attached to the proposal (Gov.attachPayees), which pays it at
     * execution.
     */
    private String attestReservePayees(Relayer me, long period, String payload, long now) {
        String[] f = payload.split("\\|", -1);
        if (f.length != 3 || !"reimburse".equals(f[1])) {
            throw err("mismatch", "relayerId|reimburse|wallet:amount,...");
        }
        long id = "pool".equals(f[0]) ? Registry.POOL : number(f[0]);
        byte[] list = Gov.parseReservePayees(f[2]);
        Proposal p = gov.proposal(period);
        if (p == null || !Gov.reimburse(p) || !f[0].equals(p.key) || p.closed(now) || p.payees != null) {
            throw err("state", "period " + period + " is no open reimbursement proposal of relayer " + id
                    + " waiting for its list");
        }
        byte[] hash = payloadHash(payload);
        gov.checkReserveHash(period, hash);     // only the list hashed in the proposal (fix round 1)
        long counted = attesters();
        long mask = attestations.submitExact(K_RESERVE_PAYEES, period, 0, hash, me.slot, counted);
        if (mask == 0L) {
            return "evicted";
        }
        Tally t = attestations.tally(K_RESERVE_PAYEES, period, 0);
        int i = t.find(Mints.words(hash));
        if (t.states[i] == Tally.DONE) {
            return "accepted";
        }
        if (!acceptedPositive(mask, -1)) {
            return "pending " + Long.bitCount(mask & counted);
        }
        gov.attachPayees(period, id, list, hash, world());
        t.states[i] = Tally.DONE;
        return "accepted";
    }

    private String attestPayees(Relayer me, long period, String payload) {
        if (period != rewards.epochIndex) {
            throw err("time", "payees are attested for the current epoch " + rewards.epochIndex);
        }
        int bar = payload.indexOf('|');
        if (bar < 0 || payload.indexOf('|', bar + 1) >= 0) {
            throw err("mismatch", "relayerId|wallet:amount,...");
        }
        long id = number(payload.substring(0, bar));
        Relayer s = registry.byId(id);
        if (s == null || s.slot < 0 || id > Integer.MAX_VALUE) {
            throw err("mismatch", "relayer " + id + " holds no slot");
        }
        byte[] list = Rewards.parsePayees(payload.substring(bar + 1));
        byte[] hash = payloadHash(payload);
        long counted = attesters();
        long mask = attestations.submitExact(K_PAYEES, period, (int) id, hash, me.slot, counted);
        if (mask == 0L) {
            return "evicted";
        }
        Tally t = attestations.tally(K_PAYEES, period, (int) id);
        int i = t.find(Mints.words(hash));
        if (t.states[i] == Tally.DONE) {
            return "accepted";
        }
        boolean other = false;
        for (byte st : t.states) {
            other |= st == Tally.DONE;
        }
        if (other || !acceptedPositive(mask, -1)) {
            return "pending " + Long.bitCount(mask & counted);
        }
        t.states[i] = Tally.DONE;
        rewards.acceptPayees(id, period, list);
        return "accepted";
    }

    /**
     * voters = `chunkIndex|chunkCount|wallet:E,...` (§5.8, Decision 10), period = today or yesterday
     * (`time`): chunkCount 1-16, chunk i the entries [64i, 64i + 64) of the list sorted by raw key
     * (64 in every chunk but the last; an empty list is one empty chunk), E `1`, `0` or `u`
     * (`mismatch` otherwise). Wallets that are not registered voters (a registration the relayer saw
     * before an eviction, or one the contract has not seen) are skipped. Tallied per element with
     * the voter slot as subject (Attest.submitChunk; the same chunk again re-evaluates): a value is
     * decided once, positive at T active relayers, negative at more than half of them, and sets the
     * voter's eligibility for that day (Voters.setEligibility). Returns "accepted" when every
     * definite value of the payload is decided, else "pending k" (k: active submitters of the chunk).
     */
    private String attestVoters(Relayer me, long period, String payload, long today, boolean[] repeat) {
        if (period != today && period != today - 1) {
            throw err("time", "voters are attested for the current or the previous UTC day");
        }
        String[] f = payload.split("\\|", -1);
        if (f.length != 3) {
            throw err("mismatch", "chunkIndex|chunkCount|wallet:E,...");
        }
        long chunk = number(f[0]);
        long count = number(f[1]);
        if (count < 1 || count > Attest.listChunks(K_VOTERS) || chunk >= count) {
            throw err("mismatch", "chunkIndex < chunkCount ≤ " + Attest.listChunks(K_VOTERS));
        }
        String[] items = f[2].isEmpty() ? new String[0] : f[2].split(",", -1);
        int n = items.length;
        if (n > REPORT_CHUNK || (chunk < count - 1 && n != REPORT_CHUNK) || (n == 0 && count != 1)) {
            throw err("mismatch", "a chunk holds " + REPORT_CHUNK + " wallets, the last one 0 to " + REPORT_CHUNK);
        }
        byte[] keys = new byte[32 * n];
        int[] vals = new int[n];
        for (int i = 0; i < n; i++) {
            String it = items[i];
            int c = it.length() - 2;
            if (c < 1 || it.charAt(c) != ':') {
                throw err("mismatch", "an entry is wallet:E");
            }
            byte[] k = Addr.keyOrNull(it.substring(0, c));
            if (k == null) {
                throw err("mismatch", "not a canonical Credits address: " + it.substring(0, c));
            }
            System.arraycopy(k, 0, keys, 32 * i, 32);
            char ch = it.charAt(c + 1);
            if (ch != '1' && ch != '0' && ch != 'u') {
                throw err("mismatch", "a value is 1, 0 or u");
            }
            vals[i] = ch == '1' ? 1 : ch == '0' ? 0 : -1;
        }
        if (!Attest.sortedKeys(keys)) {
            throw err("mismatch", "wallets sorted by key, once each");
        }
        int m = 0;
        long[] subjects = new long[n];
        int[] values = new int[n];
        for (int i = 0; i < n; i++) {
            int s = voters.findKey(Arrays.copyOfRange(keys, 32 * i, 32 * i + 32));
            if (s >= 0) {
                subjects[m] = s;
                values[m++] = vals[i];
            }
        }
        subjects = Arrays.copyOf(subjects, m);
        values = Arrays.copyOf(values, m);
        attestations.removeBefore(K_VOTERS, today - 1);
        repeat[0] = attestations.submitChunk(K_VOTERS, period, (int) chunk, me.slot, subjects, values);
        int definite = 0;
        int open = 0;
        for (int i = 0; i < m; i++) {
            int s = (int) subjects[i];
            int d = attestations.decided(K_VOTERS, period, s, 0);
            if (d == 0) {
                long[] mk = attestations.masks(K_VOTERS, period, s, 0);
                d = acceptedPositive(mk[0], -1) ? Attest.YES : acceptedNegative(mk[1], -1) ? Attest.NO : 0;
                if (d != 0) {
                    attestations.decide(K_VOTERS, period, s, 0, d);
                    voters.setEligibility(s, d == Attest.YES ? 1 : 0, period);
                }
            }
            if (values[i] >= 0) {
                definite++;
                open += d == 0 ? 1 : 0;
            }
        }
        if (definite > 0 && open == 0) {
            return "accepted";
        }
        return "pending " + Long.bitCount(attestations.chunkSubmitted(K_VOTERS, period, (int) chunk) & attesters());
    }

    private static byte[] payloadHash(String payload) {
        return Keccak.hash(payload.getBytes(java.nio.charset.StandardCharsets.US_ASCII));
    }

    // ---- Lifecycle (§5.14, §5.4) ------------------------------------------------------------------

    /**
     * activateBootstrap (§5.4, §5.14 step 3): an applicant (N6) activates once at least 3
     * applicants meet the conditions by the Bootstrap rule on today or yesterday (Decision 23);
     * they become Active founders, signer set 0 is recorded, their versions are admitted and the
     * state is AwaitingVault (Life.activateBootstrap).
     */
    public void activateBootstrap() {
        long now = begin(M_ACTIVATE_BOOTSTRAP);
        life.activateBootstrap(registry, attestations, mints, registry.byNodeWallet(initiator), now);
    }

    /**
     * leave(walletSig) (§5.4): the Leave signature of the registered evmWallet with the current
     * bindNonce (Bind.verifyLeave), then bindNonce + 1. AwaitingVault (N7): an active founder
     * becomes Exiting; below 3 founders the state returns to Bootstrap (Life.leaveAwaiting).
     * Normal (not paused, C1): an Active or Inactive relayer; the signature may be empty after 180
     * days Inactive (finding 12: the bond still goes only to csReturn); refused (`state`) when the
     * signer set would fall below 2 members (Decision 14); status Exiting, exitAt = now, a new
     * set is recorded and its nonce is the exitNonce (a relayer already out of the last recorded
     * set keeps the exitNonce it got then).
     */
    public void leave(String walletSig) {
        long now = begin(M_LEAVE);
        Relayer r = callerRecord();
        if (life.state == ST_AWAITING) {
            if (r.status != RS_ACTIVE) {
                throw err("state", "status " + Relayer.STATUS[r.status]);
            }
            Bind.verifyLeave(EVM_CHAIN_ID, contractAddress, r.nodeWallet, r.evmWallet, r.bindNonce, walletSig);
            life.leaveAwaiting(registry, attestations, r, now);
            r.bindNonce++;
            return;
        }
        refresh(r, now);
        if (r.status != RS_ACTIVE && r.status != RS_INACTIVE) {
            throw err("state", "status " + Relayer.STATUS[r.status]);
        }
        boolean lostKey = (walletSig == null || walletSig.isEmpty()) && Status.leaveWithoutSignature(r, now);
        if (!lostKey) {
            Bind.verifyLeave(EVM_CHAIN_ID, contractAddress, r.nodeWallet, r.evmWallet, r.bindNonce, walletSig);
        }
        if (!life.finalRelease(now)) {
            registry.checkVoluntaryLeave(r, now);   // the last members leave too at their final release (no set below 2)
        }
        r.bindNonce++;
        r.exitAt = now;
        setStatus(r, RS_EXITING, now);
    }

    /**
     * withdrawBond() (§5.4): not paused (C1). Rejected: 7 days after the rejection; Exiting after a
     * leave in AwaitingVault: 7 days after it, in any state (N7); no vault condition for either
     * (never a signer on a vault). The bond goes to csClaimable[csReturn] (D15) and the record is
     * compacted (Exited, or Rejected). Exiting from Normal (C2): the vault view shows a signer set
     * with nonce ≥ exitNonce (`state` before), now ≥ exitAt + 30 days + the pauses it started and
     * now ≥ removedFromVaultAt + 30 days (`time`); while blocked also the end-of-life rule (§8.10
     * step 5, Decision 19: from blockedAt + 365 days when the attested userUsdc is below 1 % of its
     * value at the block, else from blockedAt + 730 days; `time`). A Rejected applicant or a founder
     * that left in AwaitingVault was never a signer on the vault: no end-of-life rule.
     */
    public void withdrawBond() {
        long now = begin(M_WITHDRAW_BOND);
        Relayer r = callerRecord();
        if (r.status == RS_REJECTED) {
            if (now < r.rejectedAt + REJECTED_EXIT_MS) {
                throw err("time", "a rejected bond is withdrawn 7 days after the rejection");
            }
        } else if (r.status == RS_EXITING && r.leftInAwaiting) {
            if (now < r.exitAt + AWAITING_EXIT_MS) {
                throw err("time", "a founder that left in AwaitingVault withdraws 7 days after leaving");
            }
        } else if (r.status == RS_EXITING && life.boundAtBlock(r)) {
            // §8.10 step 5 (fix rounds 1-2): the end of life, and the vault applied a set without it,
            // or for the last members (no set of 2 without them) userUsdc 0 or 730 days; the 30 days
            // after leave and the pauses stay, so proofs remain possible until then
            life.checkBoundRelease(r, now);
            Status.checkExitTime(r, now);
        } else if (r.status == RS_EXITING) {
            Status.checkExitRelease(r, life.vaultView, now);
        } else {
            throw err("state", "status " + Relayer.STATUS[r.status] + ": no bond to withdraw now");
        }
        boolean some = r.bondCs.signum() > 0;      // a slashed bond (later task) may be 0: no claim slot needed
        if (some) {
            csBook.checkCredit(r.csReturn);        // limit before any change: the bond stays (D24)
        }
        if (r.status == RS_EXITING) {
            r.status = RS_EXITED;
        }
        if (some) {
            csBook.credit(r.csReturn, r.bondCs);
        }
        r.bondCs = Amt.ZERO;
        registry.compact(r, now);
    }

    /**
     * A state digest (§7.6): period = the hour index of a snapshot, the current or the previous hour
     * (`time`); digestHash = 0x + 64 hex of the keccak the relayer computed (`mismatch`); an
     * admitted version. Open to Active and Inactive relayers (an Inactive one shows it is back in
     * line; its digest is compared but not counted). One per relayer per period (`limit`). A hash
     * reaching T active submitters is accepted; the submitters of every other hash, earlier and
     * later, get a divergence mark for the period (§7.7: 3 of the last 24 → Inactive). Returns
     * "pending k", "accepted" (the caller's hash is the accepted one) or "divergent".
     */
    public String submitDigest(long period, String digestHash, String version) {
        long now = begin(M_SUBMIT_DIGEST);
        Relayer me = callerRecord();
        refresh(me, now);
        if (me.status != RS_ACTIVE && me.status != RS_INACTIVE) {
            throw err("not relayer", "the caller is not an Active or Inactive relayer");
        }
        checkVersion(version, now);
        long hour = now / HOUR_MS;
        if (period != hour && period != hour - 1) {
            throw err("time", "a digest is submitted for the current or the previous hour");
        }
        if (digests.snapshot(period) == null) {
            throw err("time", "no snapshot of period " + period);
        }
        byte[] hash = Hex.bytes(digestHash, 32, "mismatch");
        long active = activeMask();
        long marks = 0L;
        String ret;
        boolean repeat = (digests.seen(period) & (1L << me.slot)) != 0L;   // the same hash again (else limit)
        if (digests.hasAccepted(period) && !digests.isAccepted(period, hash)) {
            if (repeat && digests.backs(period, hash, me.slot)) {
                ret = "divergent";          // its differing digest again: already marked, nothing new
            } else {
                marks = digests.lateDiffering(period, me.slot);
                ret = "divergent";
            }
        } else {
            long mask = digests.submit(period, hash, me.slot);
            int count = Long.bitCount(mask & active);
            if (digests.hasAccepted(period)) {
                ret = "accepted";
            } else if (count >= Registry.threshold(Long.bitCount(active))) {
                marks = digests.accept(period, hash);
                ret = "accepted";
            } else {
                ret = "pending " + count;
            }
        }
        Relayer[] bySlot = registry.slotTable();
        for (long m = marks; m != 0L; m &= m - 1) {
            Relayer x = bySlot[Long.numberOfTrailingZeros(m)];
            if (x != null) {
                x.addDivergence(period);
            }
        }
        me.version = version;
        if (!repeat && (me.status == RS_ACTIVE
                || (me.status == RS_INACTIVE && me.inactiveReasons == IR_PARTICIPATION))) {
            // Decision 17; an Inactive relayer's digest is compared, not credited, except that of one
            // Inactive for participation alone: it measures its recovery (never a reward: not
            // Active for the whole epoch)
            rewards.countDone(me.slot);
        }
        settleStatuses(marks, now);
        return ret;
    }

    /**
     * updateStatus(relayerId) (§5.4, §8.6), by anyone: the status rules for that relayer at now
     * (Status), then a signer set if the membership changed. Returns the status.
     */
    public String updateStatus(long relayerId) {
        long now = begin(M_UPDATE_STATUS);
        Relayer r = registry.byId(relayerId);
        if (r == null) {
            throw err("state", "unknown relayer " + relayerId);
        }
        refresh(r, now);       // the pay-prover proposal (N10) is the lazy update's (Gov.lazy, in begin)
        settleStatuses(0L, now);
        return Relayer.STATUS[r.status];
    }

    // ---- Community voters and admission (§5.4, §8.5, D18, D19) ------------------------------------

    /**
     * registerVoter() (§5.4, every state): the caller becomes a community voter with eligibility
     * unknown until an accepted voters attestation (D19); when all 1,024 slots are taken the oldest
     * evictable voter (accepted false, or no positive value for 90 days) is evicted, none → `limit`
     * (finding 3). The slot's pending voters tallies are cleared (they spoke of its previous holder).
     * Returns the voter slot.
     */
    public long registerVoter() {
        long now = begin(M_REGISTER_VOTER);
        int slot = voters.register(initiator, now, registry);
        attestations.clearSubject(K_VOTERS, slot);
        return slot;
    }

    /**
     * voteApplication(relayerId, yes) (§5.4): Normal, also while paused (the clock stops, finding 9);
     * by an Active relayer or an eligible voter registered before the vote started (voteStart), never the
     * applicant's node wallet; one vote, final (Voters.vote: `vote`, `time`, `state`). The caller's
     * relayer status is refreshed first, so an Active relayer that should be Inactive votes as a
     * voter or not at all.
     */
    public void voteApplication(long relayerId, boolean yes) {
        long now = begin(M_VOTE_APPLICATION);
        refresh(registry.byNodeWallet(initiator), now);
        Voters.vote(registry.byId(relayerId), voters, registry, initiator, yes, now, pause.on ? pause.since : -1L);
        settleStatuses(0L, now);
    }

    /**
     * activate(relayerId) (§5.4, §8.5 step 6), by anyone, Normal and not paused: Voters.activate.
     * "Active": the relayer's statuses are settled and a new signer set is recorded when it can be
     * (Registry.syncSignerSet: at least 2 members, the next nonce, sorted by signer; Decision 14);
     * "passed": conditions not fresh or N = 64, retry later; "Rejected": the vote did not pass by
     * voteEnd, or 90 days passed since it did (withdrawBond 7 days later). Not passed yet: `vote`.
     */
    public String activate(long relayerId) {
        long now = begin(M_ACTIVATE);
        Relayer r = registry.byId(relayerId);
        String ret = Voters.activate(r, voters, registry, now);
        settleStatuses("Active".equals(ret) ? 1L << r.slot : 0L, now);
        return ret;
    }

    /**
     * proveFalseSignature(id, kind, to, amount, creditsTo, fallback, sigHex, merklePath) (§8.8), by
     * anyone, in every state once the link is set (C1), also paused or blocked. sigHex signs the
     * EIP-712 digest of Claim in the vault's domain (link); the recovered key (current or rotated,
     * M1) must belong to a relayer that still holds a bond (Proof.slashable); the prover (the
     * caller) is neither its node wallet nor its csReturn; Proof.isFalse must hold. Every refusal
     * is `proof` (malformed claim fields: `address`, `amount`). Then slash; returns the relayer id.
     */
    public long proveFalseSignature(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback,
                                    String sigHex, String merklePath) {
        long now = begin(M_PROVE_FALSE);
        byte[] signed = Proof.claimHash(id, kind, to, amount, creditsTo, fallback);
        String signer = Proof.signer(Eip712.digest(life.link.domain, signed), sigHex);
        Relayer r = Proof.slashable(registry, signer);
        if (initiator.equals(r.nodeWallet) || initiator.equals(r.csReturn)) {
            throw err("proof", "the prover is the slashed relayer's node wallet or csReturn");
        }
        if (!Proof.isFalse(id, signed, withdrawals, now, Proof.depthMs(params.creditsConfirmations), merklePath)) {
            throw err("proof", "the signed claim " + id + " is not shown false (a recorded claim, inside the margin of "
                    + PROOF_MARGIN + " ids, or a recent record younger than proofDepth)");
        }
        slash(r, initiator, now);
        return r.id;
    }

    /**
     * The slash (§8.8 step 4): Registry.slash (status Slashed, bond to the reserve, 10 % earmarked
     * for the prover), then a new signer set without the relayer when one of at least 2 members can
     * be recorded (Decision 14: otherwise the last set stays current and the relayer gets the first
     * later set as exitNonce). Mint, attestation and digest records of its slot stay (they count
     * only with the active mask) until the slot is reused.
     */
    private void slash(Relayer r, String prover, long now) {
        registry.slash(r, prover, now);
        registry.syncSignerSet(now);
    }

    /**
     * appeal(evidenceHash) (§5.4, D4): the caller's record is Slashed, within 30 days of the slash,
     * once; records the hash of the published evidence. The slash stays in force; only a
     * two-thirds vote can return the bond (Task 16).
     */
    public void appeal(String evidenceHash) {
        long now = begin(M_APPEAL);
        registry.appeal(callerRecord(), evidenceHash, now);
    }

    // ---- Pause (§8.9, §5.4 pause/approveUnpause; D2, D9, D16) ------------------------------------

    /**
     * pause(reason) (§5.4, §8.9), once the link is set, in every state (§5.12): by a signer-set member
     * (Active, or Inactive for divergence for less than 7 days: it keeps its pause right, M7; `not
     * relayer` otherwise). The first pause opens an episode (single level: burns with a net below
     * delayThreshold continue, D2); a second distinct pauser makes the full level for 72 hours (D9,
     * D16), each later distinct pauser renews it. Once per episode (`state`), one pause per 7 days
     * and none for 30 days after an unfounded one (`time`). Returns "paused" or "full".
     */
    public String pause(String reason) {
        long now = begin(M_PAUSE);
        Relayer r = callerRecord();
        refresh(r, now);
        if (pause.on && pause.pausers.contains(r.id)) {
            throw err("state", "already paused in this episode");
        }
        if (now < r.noPauseUntil) {             // before membership: an unfounded pauser is Inactive (H2)
            throw err("time", "no pause by this relayer before " + r.noPauseUntil);
        }
        if (!registry.isMember(r, now)) {
            throw err("not relayer", "only a signer-set member pauses");
        }
        String level = pause.pause(r, reason, now);
        settleStatuses(0L, now);
        return level;
    }

    /**
     * approveUnpause(nonce, unfounded) (§5.4, §8.9) by an Active relayer (`not relayer`): nonce is
     * getState().pause.nonce. While paused another nonce is `mismatch`; once that pause has ended
     * a late approval of it answers "done" and records nothing (a nonce never used: `mismatch`).
     * The mint-mismatch pause is not lifted by approvals (`mismatch`). Returns "pending k" (k
     * approvals of Active relayers), or at U "unpaused" / "unfounded" (at least U declared it
     * unfounded: every pauser Inactive and without pause for 30 days).
     */
    public String approveUnpause(long nonce, boolean unfounded) {
        long now = begin(M_APPROVE_UNPAUSE);
        refresh(registry.byNodeWallet(initiator), now);
        int slot = activeSlotOf(initiator);
        if (slot < 0) {
            throw err("not relayer", "the caller is not the node wallet of an active relayer");
        }
        if (!pause.on && nonce >= 1L && nonce <= pause.nonce) {
            settleStatuses(0L, now);
            return "done";
        }
        if (!pause.on || nonce != pause.nonce) {
            throw err("mismatch", "nonce " + nonce + ", the open pause is " + (pause.on ? pause.nonce : -1L));
        }
        long mask = activeMask();
        int u = Registry.unpauseThreshold(Long.bitCount(mask));
        if (!pause.approve(slot, unfounded, u, mask)) {
            settleStatuses(0L, now);
            return "pending " + pause.approvals(mask);
        }
        boolean unf = pause.unfounded(u, mask);
        settleStatuses(pause.end(now, registry, unf), now);
        return unf ? "unfounded" : "unpaused";
    }

    /**
     * getPause(): getState().pause plus {"reason","mismatchId","pausers" (ids),"approvals",
     * "unfounded" (of Active relayers),"n","u"}.
     */
    @Getter
    public String getPause() {
        long now = Math.max(getBlockchainTimeMills(), life.lastTime);
        long mask = activeMask();
        return pause.json(now, Long.bitCount(mask), mask);
    }

    // ---- Getters for relayers and tests ----------------------------------------------------------

    private static final String[] STATE_NAMES = {"Bootstrap", "AwaitingVault", "Normal"};

    // ---- Buyback and rewards (§8.4; Task 15) ----------------------------------------------------

    /**
     * buybackTick() (§5.4, anyone; Normal, not paused, not blocked): the slot buyback of §8.4 step 3
     * runs at the start of every state-changing call (begin); this call only triggers it. Returns
     * "slot <hour index> bought <cs> for <csUSDC>" of the current hour's slot, whichever call ran it.
     */
    public String buybackTick() {
        begin(M_BUYBACK_TICK);
        return "slot " + rewards.lastSlot + " bought " + rewards.slotCs.toPlainString() + " for "
                + rewards.slotSpent.toPlainString();
    }

    /**
     * closeEpoch() (§5.4, anyone; Normal, also paused or blocked): allocates the CS bought in the
     * ended epoch (§8.4 steps 5 and 7), at most 100 credits per call, after retrying the owed parts of
     * rewards no claim slot could take; while blocked and not paused, then the remaining buybackFund
     * once, in csUSDC (§8.10 step 4, Rewards.closeFund), within the same 100 credits. Returns "more" when the credit budget ran out before every
     * pending share was visited (call again; Decision 26), else "done" (shares that did not fit
     * the claim and owed tables stay pending for a later call). Never fails for a full claim table.
     */
    public String closeEpoch() {
        begin(M_CLOSE_EPOCH);
        int used = rewards.close(Rewards.MAX_ALLOCATIONS, csBook);
        boolean fund = life.blocked && !pause.on;   // §5.12: while paused only the allocation of what was bought
        if (fund && !rewards.more) {                // §8.10 step 4: the remaining fund, once, in csUSDC
            rewards.closeFund(Rewards.MAX_ALLOCATIONS - used, registry, ledger, params.ownerShare);
        }
        return rewards.more || (fund && rewards.fundMask != 0L) ? "more" : "done";
    }

    /**
     * A close has work: CS shares (closePending) or, while blocked and not paused, the remaining
     * fund with someone to pay (started, or a fund and an Active relayer).
     */
    private boolean closeDue() {
        return rewards.closePending() || (life.blocked && !pause.on && (rewards.fundMask != 0L
                || (rewards.fundDue() && registry.activeCount() > 0)));
    }

    /** The epoch, the fund, the slot, the pending and departed shares, the owed amounts and the payee lists (README); stored values. */
    // ---- Governance (§5.4 propose/vote/execute, §8.7, §5.10, D4, D20, D21, D22; Task 16) ---------

    /**
     * propose(kind, key, value) (§5.4) by an Active relayer: Normal, also paused or blocked. Kinds
     * and formats: param (key a Params key, value a decimal), admitVersion / retireVersion (key the
     * version), price (value), cap (value `cap|dailyCap`), bond (value CS), block, migration (key the
     * new Credits contract, value the new vault; only while blocked and the vault withdrawOnly),
     * conflict (key the deposit id, value one of its approved data hashes), reserve (key the
     * slashed relayer id, value return, prover or reimburse), gasParams (value the five wei values
     * `gasFee|gasPoolTarget|maxRefundPerTx|maxRefundGasPrice|maxRefundPerHour`), minDeposit (value
     * USDC). Every hard cap of §11 is checked (`cap`). Returns the proposal id.
     */
    public long propose(String kind, String key, String value) {
        long now = begin(M_PROPOSE);
        Relayer r = registry.byNodeWallet(initiator);
        refresh(r, now);
        long id = gov.propose(kind, key, value, r, now, world());
        settleStatuses(0L, now);
        return id;
    }

    /** vote(proposalId, yes) (§5.4) by an Active relayer, changeable until the voting end: "pending k" or "passed". */
    public String vote(long proposalId, boolean yes) {
        long now = begin(M_VOTE);
        refresh(registry.byNodeWallet(initiator), now);
        int slot = activeSlotOf(initiator);
        if (slot < 0) {
            throw err("not relayer", "the caller is not the node wallet of an active relayer");
        }
        String ret = gov.vote(proposalId, slot, yes, now, world());
        settleStatuses(0L, now);
        return ret;
    }

    /** execute(proposalId) (§5.4, §8.7) by anyone: "executed" (Gov.execute has the rules). */
    public String execute(long proposalId) {
        long now = begin(M_EXECUTE);
        String ret = gov.execute(proposalId, now, world());
        settleStatuses(0L, now);
        return ret;
    }

    /**
     * releaseExcessBond(relayerId) (§5.4, D21) by anyone, not paused: the excess over the bond amount
     * 30 days after a decrease (plus the pauses the relayer started) to csClaimable[csReturn].
     * Returns the CS released.
     */
    public BigDecimal releaseExcessBond(long relayerId) {
        long now = begin(M_RELEASE_EXCESS);
        return gov.releaseExcess(registry.byId(relayerId), now, world());
    }

    /** getProposal(id): Gov.json at now, or "". */
    @Getter
    public String getProposal(long id) {
        return gov.json(id, Math.max(getBlockchainTimeMills(), life.lastTime), world());
    }

    /** getParams() (Decision 26): Params.json. */
    @Getter
    public String getParams() {
        return params.json(life.conservativePrice);
    }

    /** getApproved() (Decision 26, F14): Gov.approvedJson. */
    @Getter
    public String getApproved() {
        return gov.approvedJson(life);
    }

    /**
     * Every bounded collection of the state with its current size and its bound (Task 18, §5.1):
     * {"holders":{"size","bound"},"allowances":{...},...} in the order of the README's bounds table.
     * Sizes as stored (the lazy updates of the next call may still shrink them).
     */
    @Getter
    public String getBounds() {
        return lazy().bounds(Math.max(getBlockchainTimeMills(), life.lastTime));
    }

    @Getter
    public String getEpoch() {
        return rewards.json(Math.max(getBlockchainTimeMills(), life.lastTime));
    }

    /**
     * The contract state (Decision 26): {"state","now","pause":{...},"blocked","blockDepositLimit",
     * "nextWithdrawalId","mintedBelow","totalSupply","n","t","u","delayThreshold",
     * "creditsConfirmations","proofDepth","signerNonce","lastSlot","epochIndex","epochStart",
     * "epochCloseDue","link","vaultView"}; link and vaultView null before the link; areas not
     * built yet report their initial values.
     */
    @Getter
    public String getState() {
        long now = Math.max(getBlockchainTimeMills(), life.lastTime);
        int n = registry.activeCount();
        String p = pause.stateJson(now);
        return Json.obj().put("state", STATE_NAMES[life.state]).put("now", now).raw("pause", p)
                .put("blocked", life.blocked).put("blockDepositLimit", life.blockDepositLimit)
                .put("nextWithdrawalId", withdrawals.next()).put("mintedBelow", mints.mintedBelow)
                .put("totalSupply", ledger.totalSupply).put("n", n).put("t", Registry.threshold(n))
                .put("u", Registry.unpauseThreshold(n)).put("delayThreshold", DELAY_THRESHOLD)
                .put("creditsConfirmations", params.creditsConfirmations)
                .put("proofDepth", Proof.depthBlocks(params.creditsConfirmations))
                .put("signerNonce", registry.currentNonce()).put("lastSlot", rewards.lastSlot)
                .put("epochIndex", rewards.epochIndex).put("epochStart", rewards.epochStart)
                .put("epochCloseDue", closeDue()
                        || (rewards.epochStart != 0L && now >= rewards.epochStart + Rewards.EPOCH_MS))
                .raw("link", life.link == null ? "null" : life.link.json())
                .raw("vaultView", life.vaultView == null ? "null" : life.vaultView.json()).end();
    }

    /** {"vault","chainId","domainSeparator","initialSetHash"}, or "" before the link. */
    @Getter
    public String getLink() {
        return life.link == null ? "" : life.link.json();
    }

    /**
     * {"userUsdc","nextDepositId","cap","dailyCap","signerNonce","withdrawOnly","blockedDepositId",
     * "period","at"} (period -1: the link's values), or "" before the link.
     */
    @Getter
    public String getVaultView() {
        return life.vaultView == null ? "" : life.vaultView.json();
    }

    /** The admitted versions (Decision 15): [{"version","retiresAt"}] (-1 = not retiring); [] in Bootstrap. */
    @Getter
    public String getVersions() {
        StringBuilder sb = new StringBuilder("[");
        for (Map.Entry<String, Long> e : life.versions.entrySet()) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            sb.append(Json.obj().put("version", e.getKey())
                    .put("retiresAt", e.getValue() == Long.MAX_VALUE ? -1L : e.getValue()).end());
        }
        return sb.append(']').toString();
    }

    /**
     * The slash reserve of a slashed relayer whose record is kept: {"relayerId","amount",
     * "proverShare","prover","slashedAt","appealHash","proverProposal"} (appealHash "" = none), or "".
     */
    @Getter
    public String getReserve(long relayerId) {
        Reserve v = registry.reserve(relayerId);
        return v == null ? "" : v.json();
    }

    /** A withdrawal record (Decision 26), or "" if compacted or not yet used. */
    @Getter
    public String getWithdrawal(long id) {
        WRecord r = withdrawals.get(id);
        return r == null ? "" : r.json();
    }

    /** Up to n (≤ 100) kept records from id on, compacted ids skipped (Decision 26). */
    @Getter
    public String getWithdrawalsFrom(long id, int n) {
        StringBuilder sb = new StringBuilder("[");
        for (WRecord r : withdrawals.from(id, n)) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            sb.append(r.json());
        }
        return sb.append(']').toString();
    }

    /**
     * The Merkle root of a compacted bucket of WITHDRAWAL_BUCKET withdrawals while its fold is
     * open, or "" (not compacted yet, or folded: see getWithdrawalFoldRoot).
     */
    @Getter
    public String getWithdrawalRoot(long bucket) {
        byte[] r = withdrawals.root(bucket);
        return r == null ? "" : Hex.of(r);
    }

    /** The Merkle root of the ROOT_FOLD bucket roots of fold f (buckets f x ROOT_FOLD..), or "". */
    @Getter
    public String getWithdrawalFoldRoot(long fold) {
        byte[] r = withdrawals.foldRoot(fold);
        return r == null ? "" : Hex.of(r);
    }

    /** The id the next withdrawal will get. */
    @Getter
    public long getNextWithdrawalId() {
        return withdrawals.next();
    }

    /** The approvals of a deposit id (Decision 26). */
    @Getter
    public String getMint(long id) {
        return mints.json(id, activeMask());
    }

    /** The relayer records (Decision 26), at most 100, by id. */
    @Getter
    public String getRelayers() {
        long now = Math.max(getBlockchainTimeMills(), life.lastTime);
        StringBuilder sb = new StringBuilder("[");
        int n = 0;
        for (Relayer r : registry.relayers.values()) {
            if (n++ == MAX_LIST) {
                break;
            }
            if (sb.length() > 1) {
                sb.append(',');
            }
            sb.append(relayerJson(r, now));
        }
        return sb.append(']').toString();
    }

    /** One relayer record (Decision 26), or "". */
    @Getter
    public String getRelayer(long id) {
        Relayer r = registry.byId(id);
        return r == null ? "" : relayerJson(r, Math.max(getBlockchainTimeMills(), life.lastTime));
    }

    /**
     * Relayer.json plus (additive, Task 15) participation {"done","expected"} of the current epoch
     * (Decision 17, 0 without a slot), exitAt, removedFromVaultAt, excessReleaseAt, inactiveSince.
     */
    private String relayerJson(Relayer r, long now) {
        long[] p = r.slot < 0 ? new long[2] : rewards.participation(r.slot);
        String j = r.json(now);
        return j.substring(0, j.length() - 1) + "," + Json.obj().raw("participation",
                Json.obj().put("done", p[0]).put("expected", p[1]).end()).put("exitAt", r.exitAt)
                .put("removedFromVaultAt", r.removedFromVaultAt).put("excessReleaseAt", r.excessReleaseAt)
                .put("inactiveSince", r.inactiveSince).end().substring(1);
    }

    /**
     * The digest snapshot of the latest period taken (§7.6, Decision 26):
     * {"period","totalSupply","nextWithdrawalId","signerNonce","mintedBelow"}, or "" before any.
     */
    @Getter
    public String getSnapshot() {
        Snapshot s = digests.latest();
        return s == null ? "" : s.json();
    }

    /**
     * The digest tallies of the kept periods (§7.6):
     * [{"period","accepted","hashes":[{"hash","count","slots"}],"marked"}].
     */
    @Getter
    public String getDigests() {
        return digests.json(activeMask());
    }

    /** A signer set kept in full (-1 = the latest; Decision 26), or "". */
    @Getter
    public String getSignerSet(long nonce) {
        SignerSetRecord s = nonce == -1L ? registry.current() : registry.set(nonce);
        return s == null ? "" : s.json();
    }

    /**
     * The Bind nonce a node wallet signs now: to apply, the floor its compacted records left (0
     * for a new wallet); with a live record, that record's bindNonce (its next Bind or Leave).
     */
    @Getter
    public long getApplyNonce(String nodeWallet) {
        Relayer r = registry.byNodeWallet(credits(nodeWallet));
        return r != null ? r.bindNonce : registry.applyNonce(nodeWallet);
    }

    /** The UTC day of the block time (never before the last seen time). */
    private long today() {
        return Math.max(getBlockchainTimeMills(), life.lastTime) / DAY_MS;
    }

    /** {"wallet","trusted":1|0|-1,"trustedDays","reportDays"} over the 30 days before today (§5.8). */
    @Getter
    public String getTrust(String wallet) {
        credits(wallet);
        long d = today();
        return Json.obj().put("wallet", wallet).put("trusted", trust.trusted(wallet, d))
                .put("trustedDays", trust.trustedDays(wallet, d)).put("reportDays", trust.reportDayCount(d)).end();
    }

    /** {"baseDay","days":[...]}: today and the accepted report days of the 30 days before it, ascending. */
    @Getter
    public String getReportDays() {
        long d = today();
        StringBuilder sb = new StringBuilder("[");
        for (Long day : trust.days(d)) {
            if (sb.length() > 1) {
                sb.append(',');
            }
            sb.append(day);
        }
        return Json.obj().put("baseDay", d).raw("days", sb.append(']').toString()).end();
    }

    /**
     * A relayer's conditions (§5.3): {"id","okSince","failSince","acceptedDay","today","yesterday"};
     * today and yesterday are the accepted values of delegations, trusted and full node as `1`,
     * `0` or `u` (not decided). "" for an unknown id.
     */
    /** getVoter(wallet): {"slot","wallet","registeredAt","eligible","lastPositiveDay"}, or "" when not registered. */
    @Getter
    public String getVoter(String wallet) {
        Addr.key(wallet);
        return voters.json(voters.find(wallet));
    }

    /**
     * getVoters(from, count) (Decision 26): [{"slot","wallet","registeredAt","eligible"}] of the
     * registered voters with slot ≥ from, by slot, at most count (≤ 100): the list the relayers
     * attest (sorted by key in the payload).
     */
    @Getter
    public String getVoters(int from, int count) {
        return voters.list(from, count);
    }

    /**
     * getApplication(id): {"id","status","appliedAt","voteStart","voteEnd","passedAt","rejectedAt",
     * "votesYesRelayers","votesYesVoters","votesNo","yesRelayers","n","yesTotal","e","needRelayers",
     * "needTotal","passes"}: the community vote of a relayer record evaluated now (D19), or "".
     */
    @Getter
    public String getApplication(long id) {
        Relayer r = registry.byId(id);
        return r == null ? "" : Voters.json(r, voters, registry, Math.max(getBlockchainTimeMills(), life.lastTime));
    }

    @Getter
    public String getConditions(long id) {
        Relayer r = registry.byId(id);
        if (r == null) {
            return "";
        }
        long d = today();
        return Json.obj().put("id", id).put("okSince", r.conditionsOkSince).put("failSince", r.conditionsFailSince)
                .put("acceptedDay", r.condAcceptedDay).put("today", conditionText(r, d))
                .put("yesterday", conditionText(r, d - 1)).put("conditionDivergences", r.conditionDivergences).end();
    }

    /** The outcomes as `1`/`0`/`u`; in Bootstrap by the rule against the current applicants (not final). */
    private String conditionText(Relayer r, long day) {
        char[] c = {'u', 'u', 'u'};
        for (int k = 0; k < 3 && r.slot >= 0; k++) {
            int d = life.state == ST_BOOTSTRAP ? conditionOutcome(day, r.slot, k)
                    : attestations.decided(K_CONDITIONS, day, r.slot, k);
            c[k] = d == Attest.YES ? '1' : d == Attest.NO ? '0' : 'u';
        }
        return new String(c);
    }

    /**
     * The pending submissions of an exact-payload key (README): {"kind","period","chunk","hashes":
     * [{"hash","count","slots","state"}],"evicted"}, or "" when nothing is pending. A relayer whose
     * slot is in no hash's slots re-sends its payload.
     */
    @Getter
    public String getAttestation(String kind, long period, int chunk) {
        if (!Attest.isKind(kind)) {
            throw err("mismatch", "unknown attestation kind");
        }
        return attestations.json(kind, period, chunk, attesters());
    }

    /** {"n","t","u","twoThirds"}: active relayers, mint threshold, unpause threshold, ceil(2N/3). */
    @Getter
    public String getThresholds() {
        int n = registry.activeCount();
        return Json.obj().put("n", n).put("t", Registry.threshold(n)).put("u", Registry.unpauseThreshold(n))
                .put("twoThirds", Registry.twoThirds(n)).end();
    }

    /** Every deposit id below this is minted. */
    @Getter
    public long getMintedBelow() {
        return mints.mintedBelow;
    }

    /** The CS owed to a wallet, rounded down to 6 decimals (what deliverCs may send, up to 10^8). */
    @Getter
    public BigDecimal getCsClaimable(String wallet) {
        return csBook.claimableOf(wallet).setScale(6, RoundingMode.DOWN);
    }

    /** The block time the contract sees (for tests and relayers). */
    @Getter
    public long getTime() {
        return getBlockchainTimeMills();
    }

    /**
     * The EIP-712 digest a relayer's evmWallet and evmSigner sign to bind (§4.1): domain
     * CreditsUsdcBridgeBind/1 on EVM_CHAIN_ID, creditsContract = this contract's key. 0x + 64 hex.
     */
    @Getter
    public String bindDigest(String nodeWallet, String evmWallet, String evmSigner, String csReturn, long nonce) {
        return Hex.of(Bind.bindDigest(EVM_CHAIN_ID, contractAddress, nodeWallet, evmWallet, evmSigner, csReturn,
                nonce));
    }

    /** The EIP-712 digest evmWallet signs to leave (§4.1), same domain. 0x + 64 hex. */
    @Getter
    public String leaveDigest(String nodeWallet, long nonce) {
        return Hex.of(Bind.leaveDigest(EVM_CHAIN_ID, contractAddress, nodeWallet, nonce));
    }

    /**
     * hashStruct(Claim) of §6.2 (the vault domain is not applied): amount in csUSDC (scale 6), id
     * unsigned; creditsTo (base58) and fallback are "" for kind 0 (Decision 26). 0x + 64 hex.
     */
    @Getter
    public String claimHash(long id, int kind, String to, BigDecimal amount, String creditsTo, String fallback) {
        if (kind == Eip712.KIND_EVM) {
            if (!"".equals(creditsTo) || !"".equals(fallback)) {
                throw err("address", "creditsTo and fallback of a kind-0 claim are empty");
            }
            return Hex.of(Eip712.hashClaim(id, kind, to, amount, null, null));
        }
        return Hex.of(Eip712.hashClaim(id, kind, to, amount, Addr.credits(creditsTo), fallback));
    }

    /** hashStruct(Pause(nonce, deadline)) of §6.2. 0x + 64 hex. */
    @Getter
    public String pauseHash(long nonce, long deadline) {
        return Hex.of(Eip712.hashPause(nonce, deadline));
    }

    /**
     * The address (0x + 40 lowercase hex) that signed digestHex (0x + 64 hex) with sigHex (0x + 130
     * hex, r ‖ s ‖ v), or "" when the signature is invalid or high-s. Malformed hex throws.
     */
    @Getter
    public String recover(String digestHex, String sigHex) {
        return Secp.recoverAddress(Hex.bytes(digestHex, 32, "signature"), Hex.bytes(sigHex, 65, "signature"));
    }

    /**
     * recover for up to MAX_RECOVER_MANY signatures over one digest in one call: sigsHex is 0x +
     * 130 hex per signature, concatenated; the result is the addresses (or "") joined by ",". It
     * changes nothing; it exists so the harness can time T recoveries inside one executor call
     * (§5.11: every call < 1 s), the work a threshold proof does.
     */
    @Getter
    public String recoverMany(String digestHex, String sigsHex) {
        byte[] d = Hex.bytes(digestHex, 32, "signature");
        int n = sigsHex == null || sigsHex.length() < 2 ? 0 : (sigsHex.length() - 2) / 130;
        if (n < 1 || n > MAX_RECOVER_MANY || sigsHex.length() != 2 + 130 * n) {
            throw err("signature", "expected 1 to " + MAX_RECOVER_MANY + " signatures of 65 bytes");
        }
        byte[] all = Hex.bytes(sigsHex, 65 * n, "signature");
        StringBuilder sb = new StringBuilder();
        for (int i = 0; i < n; i++) {
            if (i > 0) {
                sb.append(',');
            }
            sb.append(Secp.recoverAddress(d, Arrays.copyOfRange(all, 65 * i, 65 * i + 65)));
        }
        return sb.toString();
    }

    /**
     * Every account of the two ledgers (§10 I4, I5): csUSDC (supply, balances, bid escrow, fund, dust:
     * balances left below 0.01 csUSDC, D24) and
     * CS (claimable, ask escrow, CS filled into bids not yet collected, bonds, bond deposits, slash
     * reserve, dust, liabilities; claims
     * and dust may hold more than 6 decimals: each is shown rounded down and csLiabilities is the
     * sum of the shown values, so the identity is exact and the hidden part is below 2 x 10^-6). Areas not
     * built yet report 0. It iterates the balances, so it is a getter only.
     */
    @Getter
    public String getAccounts() {
        return Json.obj()
                .put("supply", ledger.totalSupply)
                .put("balances", ledger.sumBalances())
                .put("bidEscrow", book.bidEscrow)
                .put("fund", rewards.buybackFund)
                .put("usdcDust", ledger.dust)
                .put("csClaimable", csBook.sumClaimable().setScale(6, RoundingMode.DOWN))
                .put("asksEscrow", book.asksEscrowCs)
                .put("bidFilledCs", book.bidFilledCs)
                .put("bonds", registry.sumBonds())
                .put("bondDeposits", csBook.sumBondDeposits())
                .put("reserve", registry.slashReserveCs)
                .put("rewards", rewards.csHeld())
                .put("dust", csBook.dust.setScale(6, RoundingMode.DOWN))
                .put("csLiabilities", csBook.sumClaimable().setScale(6, RoundingMode.DOWN).add(book.asksEscrowCs)
                        .add(book.bidFilledCs).add(registry.sumBonds())
                        .add(csBook.sumBondDeposits()).add(registry.slashReserveCs).add(rewards.csHeld())
                        .add(csBook.dust.setScale(6, RoundingMode.DOWN)))
                .end();
    }
}
