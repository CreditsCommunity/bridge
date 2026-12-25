//! module: Cert
//! requires: Enc Err Secp
    /**
     * Certificates (spec §5.4; plan Decisions 6 and 7, Tasks 6 and 6b). The statics hold the 21 type
     * strings of the catalogue (the four of revision 9.6 appended as 17-20) (a contract with a manifest "types" list carries only its own, plus
     * SignerSet and Genesis; the others are null at the same index), the canonical relay text, struct
     * hashes in the domain CreditsUsdcBridgeCert (SignerSet: the vault's, through Members), keys, and
     * signature counting against a copy. An instance is one parsed certificate: type, the canonical
     * field texts after bridge (f), payload, bridge and, for SignerSet, its members. A uint64 or
     * uint256 relay field is at most 2^63-1; a uint256 is 10^-6 units.
     */
    static final class Cert {
        // Each type string stays on ONE line, followed by its marker comment (type, colon, Name):
        // tools/assemble.py (TYPE_LINE) nulls the lines of the types a contract does not list.
        static final String[] TYPES = {
            "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,bool freezeFounders)", // type:SignerSet
            "Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,uint256 conservativePrice,uint64 t0,bytes32 versionsHash)", // type:Genesis
            "VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)", // type:VaultView
            "Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)", // type:Mint
            "Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,address fallback)", // type:Burn
            "ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)", // type:ExchangeCredit
            "ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)", // type:ExchangeDebits
            "Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,uint256 reserveCs)", // type:Slashed
            "RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)", // type:RelayerFlag
            "RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,uint64 voteStart,uint64 voteEnd)", // type:RelayerStatus
            "ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)", // type:ConditionsDay
            "VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)", // type:VoteOutcome
            "BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)", // type:BootstrapConditions
            "Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)", // type:Participation
            "Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)", // type:Payees
            "Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)", // type:Payout
            "Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,uint64 executedAt)", // type:Decision
            "FalseClaim(bytes32 bridge,uint64 falseId,address signer,uint64 withdrawalId,bytes32 claimHash,bytes32 prover,uint64 provedAt)", // type:FalseClaim
            "BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)", // type:BondClear
            "BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)", // type:BandDay
            "MintOrder(bytes32 bridge,uint64 depositId,bytes32 to,uint256 net,uint256 fee,uint256 conversion,uint64 maxCsPrice)", // type:MintOrder
        };
        static final int C_SIGNER_SET = 0;
        static final int C_GENESIS = 1;
        static final int C_VAULT_VIEW = 2;
        static final int C_MINT = 3;
        static final int C_BURN = 4;
        static final int C_EXCHANGE_CREDIT = 5;
        static final int C_EXCHANGE_DEBITS = 6;
        static final int C_SLASHED = 7;
        static final int C_RELAYER_FLAG = 8;
        static final int C_RELAYER_STATUS = 9;
        static final int C_CONDITIONS_DAY = 10;
        static final int C_VOTE_OUTCOME = 11;
        static final int C_BOOTSTRAP_CONDITIONS = 12;
        static final int C_PARTICIPATION = 13;
        static final int C_PAYEES = 14;
        static final int C_PAYOUT = 15;
        static final int C_DECISION = 16;
        static final int C_FALSE_CLAIM = 17;
        static final int C_BOND_CLEAR = 18;
        static final int C_BAND_DAY = 19;
        static final int C_MINT_ORDER = 20;
        static final String NAME = "CreditsUsdcBridgeCert";
        static final int MAX_PAYLOAD = 4096;
        /** SignerSet payload: 64 entries signer(42):nodeWallet(<=44):evmWallet(42), comma-joined. */
        static final int MAX_SET_PAYLOAD = 64 * 131 - 1;
        static final int MAX_SIGS = 64;
        private static final int SIG_TEXT = 132;

        final int type;
        final String[] f;
        final String payload;
        final byte[] bridge;
        /** SignerSet: its members. */
        Members members;

        private Cert(int type, String[] f, String payload, byte[] bridge) {
            this.type = type;
            this.f = f;
            this.payload = payload;
            this.bridge = bridge;
        }

        /** A uint64 field; its value as the unsigned bits of a long (a FalseClaim withdrawalId may be above 2^63-1). */
        long u64(int i) {
            return Long.parseUnsignedLong(f[i]);
        }

        int u8(int i) {
            return Integer.parseInt(f[i]);
        }

        long units(int i) {
            return Long.parseLong(f[i]);
        }

        byte[] b32(int i) {
            return Enc.bytes(f[i], 32, "mismatch");
        }

        String addr(int i) {
            return f[i];
        }

        boolean bool(int i) {
            return f[i].equals("1");
        }

        /** T = max(2, min(floor(N/2) + 1, 7)). */
        static int threshold(int n) {
            return Math.max(2, Math.min(n / 2 + 1, 7));
        }

        static int majority(int n) {
            return n / 2 + 1;
        }

        /** ceil(2N/3). */
        static int twoThirds(int n) {
            return (2 * n + 2) / 3;
        }

        /** U = max(T, ceil(2N/3)). */
        static int unpause(int n) {
            return Math.max(threshold(n), twoThirds(n));
        }

        /** The relayed field declarations ("type name") of type t: after bridge; SignerSet nonce|freezeFounders. */
        static String[] decls(int t) {
            if (t == C_SIGNER_SET) {
                return new String[]{"uint64 nonce", "bool freezeFounders"};
            }
            String s = type(t);
            String[] d = s.substring(s.indexOf('(') + 1, s.length() - 1).split(",");
            return Arrays.copyOfRange(d, 1, d.length);
        }

        /** TYPES[t]; a type this contract does not carry (nulled by its "types" list) throws `state`. */
        static String type(int t) {
            String s = TYPES[t];
            if (s == null) {
                throw Err.err("state", "certificate type not accepted");
            }
            return s;
        }

        static IllegalStateException bad() {
            return Err.err("mismatch", "not canonical");
        }

        /**
         * A canonical decimal (no sign, no leading zero) of a uintN at most 2^63-1. Above it: `amount`
         * for a uint256 (units), `mismatch` otherwise (S11). The magnitude is judged from the digits
         * before any parse.
         */
        static long uint(String v, String kind) {
            return uint(v, kind, false);
        }

        /**
         * As uint, with wide set a uint64 may reach 2^64-1 (the unsigned bits are returned): only the FalseClaim's
         * withdrawalId, since the vault accepts any uint64 id and a false claim on one must be certifiable.
         */
        static long uint(String v, String kind, boolean wide) {
            int n = v.length();
            boolean ok = n > 0 && (n == 1 || v.charAt(0) != '0');
            for (int i = 0; ok && i < n; i++) {
                ok = v.charAt(i) >= '0' && v.charAt(i) <= '9';
            }
            if (!ok) {
                throw bad();
            }
            if (wide && kind.equals("uint64") && (n <= 19 || n == 20 && v.compareTo("18446744073709551615") <= 0)) {
                return Long.parseUnsignedLong(v);
            }
            if (n > 19 || n == 19 && v.compareTo("9223372036854775807") > 0) {
                throw kind.equals("uint256") ? Err.err("amount", "above 2^63-1 units") : bad();
            }
            long x = Long.parseLong(v);
            int bits = Integer.parseInt(kind.substring(4));
            if (bits < 63 && x >>> bits != 0) {
                throw bad();
            }
            return x;
        }

        /**
         * The relay of one certificate, checked for canonical text: an unknown type (or one this
         * contract does not carry) throws `state`; a payload above 4,096 B (SignerSet:
         * MAX_SET_PAYLOAD) `limit`; any other text than the one canonical form, a uint64 above 2^63-1,
         * a payload on a type without one or a payloadHash that is not keccak256(payload) `mismatch`;
         * a uint256 above 2^63-1 units `amount`. The Genesis and Decision payloads are checked
         * against their hashes by Genesis and Decisions.
         */
        static Cert parse(String type, String fields, String payload, byte[] bridge32) {
            int t = TYPES.length - 1;
            while (t >= 0 && (type == null || TYPES[t] == null || !TYPES[t].startsWith(type.concat("(")))) {
                t--;
            }
            if (t < 0) {
                throw Err.err("state", "certificate type not accepted");
            }
            if (fields == null || payload == null) {
                throw bad();
            }
            if (payload.length() > (t == C_SIGNER_SET ? MAX_SET_PAYLOAD : MAX_PAYLOAD)) {
                throw Err.err("limit", "payload too large");
            }
            for (int i = 0; i < payload.length(); i++) {
                if (payload.charAt(i) < 0x20 || payload.charAt(i) > 0x7e) {
                    throw bad();
                }
            }
            String[] d = decls(t);
            String[] f = fields.split("\\|", -1);
            if (f.length != d.length) {
                throw bad();
            }
            byte[] ph = null;
            for (int i = 0; i < d.length; i++) {
                String kind = d[i].substring(0, d[i].indexOf(' '));
                if (kind.equals("bytes32")) {
                    byte[] b = Enc.bytes(f[i], 32, "mismatch");
                    if (d[i].endsWith(" payloadHash")) {
                        ph = b;
                    }
                } else if (kind.equals("address")) {
                    Enc.bytes(f[i], 20, "mismatch");
                } else if (kind.equals("bool")) {
                    if (!f[i].equals("0") && !f[i].equals("1")) {
                        throw bad();
                    }
                } else {
                    uint(f[i], kind, t == C_FALSE_CLAIM && d[i].endsWith(" withdrawalId"));
                }
            }
            Cert p = new Cert(t, f, payload, bridge32);
            if (t == C_SIGNER_SET) {
                p.members = Members.parse(payload);
            } else if (ph != null ? !Arrays.equals(ph, Enc.text(payload))
                    : t != C_GENESIS && t != C_DECISION && !payload.isEmpty()) {
                throw bad();
            }
            return p;
        }

        /**
         * The entries of a batch (§5.4): every line `fields#sigs` parsed as type, the sigs of line i put in sigs[i]
         * (16 slots). `limit` above 16 entries, 20,480 characters or 64 signatures in all, counted from the lengths of
         * the sigs before anything is recovered; an empty text is one malformed entry (`mismatch`).
         */
        static Cert[] many(String type, String entries, byte[] bridge32, String[] sigs) {
            if (entries == null) {
                throw bad();
            }
            String[] e = entries.length() > 20_480 ? null : entries.split("\n", -1);
            if (e == null || e.length > 16) {
                throw Err.err("limit", "batch too large");
            }
            Cert[] out = new Cert[e.length];
            int n = 0;
            for (int i = 0; i < e.length; i++) {
                int h = e[i].indexOf('#');
                if (h < 0 || e[i].indexOf('#', h + 1) >= 0) {
                    throw bad();
                }
                sigs[i] = e[i].substring(h + 1);
                if (sigs[i].length() % SIG_TEXT != 0) {
                    throw Err.err("signature", "malformed signatures");
                }
                n += sigs[i].length() / SIG_TEXT;
                if (n > MAX_SIGS) {
                    throw Err.err("limit", "more than 64 signatures");
                }
                out[i] = parse(type, e[i].substring(0, h), "", bridge32);
            }
            return out;
        }

        /** hashStruct of a parsed certificate; SignerSet: the vault's (Members.hashStruct). */
        static byte[] hashStruct(Cert p) {
            if (p.type == C_SIGNER_SET) {
                return p.members.hashStruct(p.u64(0), p.bool(1));
            }
            String[] d = decls(p.type);
            byte[][] w = new byte[d.length + 2][];
            w[0] = Enc.text(type(p.type));
            w[1] = Enc.b32(p.bridge);
            for (int i = 0; i < d.length; i++) {
                String kind = d[i].substring(0, d[i].indexOf(' '));
                w[i + 2] = kind.equals("bytes32") ? p.b32(i)
                        : kind.equals("address") ? Enc.addr(Enc.bytes(p.f[i], 20, "mismatch"))
                        : kind.equals("bool") ? Enc.bool(p.bool(i)) : Enc.u64(p.u64(i));
            }
            return Enc.hash(w);
        }

        /** The domain separator: EIP712Domain(string name,string version,uint256 chainId), no verifyingContract. */
        static byte[] domain(long chainId) {
            return Enc.hash(Enc.text(Enc.DOMAIN_BIND_TYPE), Enc.text(NAME), Enc.text(Enc.VERSION),
                    Enc.u64(chainId));
        }

        /**
         * The digest the signers of p signed, in the certificate domain. SignerSet is the vault's message
         * (vault domain, from the genesis): `state` here; its copy digests it with Enc.domainVault.
         */
        static byte[] digest(long chainId, Cert p) {
            if (p.type == C_SIGNER_SET) {
                throw Err.err("state", "SignerSet is in the vault domain");
            }
            return Enc.digest(domain(chainId), hashStruct(p));
        }

        /** The key of Decision 7: wallets base58, integers decimal. */
        static String key(Cert p) {
            String[] f = p.f;
            switch (p.type) {
                case C_GENESIS:
                    return "0";
                case C_RELAYER_FLAG:
                    return String.join(":", f[0], Enc.encode(p.b32(2)), f[3], f[1]);
                case C_RELAYER_STATUS:
                    return String.join(":", Enc.encode(p.b32(2)), f[0]);
                case C_PAYEES:
                    return String.join(":", f[0], Enc.encode(p.b32(1)));
                case C_BOND_CLEAR:
                    return String.join(":", Enc.encode(p.b32(0)), f[1]);
                case C_VOTE_OUTCOME:
                case C_PARTICIPATION:
                case C_PAYOUT:
                    return String.join(":", f[0], f[1]);
                default:
                    return f[0];
            }
        }

        /**
         * The members of m that signed digest, as a bitmask of member indexes, without the members in
         * excluded (a mask of member indexes that never count, e.g. Custody's slashed keys). sigs is
         * 0x + 130 hex per signature, concatenated, sorted by recovered signer with no duplicates
         * (`signature` otherwise, also for a bad length or bad hex); more than 64 throw `limit` before
         * any recovery. Every signature is recovered (no early exit); one that recovers nothing (high
         * s, v not 27/28) and a non-member are ignored.
         */
        static long signers(byte[] digest, String sigs, Members m, long excluded) {
            int len = sigs == null ? 0 : sigs.length();
            if (len > MAX_SIGS * SIG_TEXT) {
                throw Err.err("limit", "more than 64 signatures");
            }
            if (len % SIG_TEXT != 0) {
                throw Err.err("signature", "malformed signatures");
            }
            byte[][] all = new byte[len / SIG_TEXT][];
            for (int i = 0; i < all.length; i++) {
                all[i] = Enc.bytes(sigs.substring(i * SIG_TEXT, (i + 1) * SIG_TEXT), 65, "signature");
            }
            long mask = 0;
            String prev = null;
            for (byte[] s : all) {
                String a = Secp.recoverAddress(digest, s);
                if (a.isEmpty()) {
                    continue;
                }
                if (prev != null && a.compareTo(prev) <= 0) {
                    throw Err.err("signature", "signers unsorted or repeated");
                }
                prev = a;
                int i = m.indexOfSigner(a);
                if (i >= 0) {
                    mask |= 1L << i;
                }
            }
            return mask & ~excluded;
        }

        static void need(long mask, int threshold) {
            if (Long.bitCount(mask) < threshold) {
                throw Err.err("signature", "below the threshold");
            }
        }
    }

    /**
     * A signer set as the vault holds it (§5.3, §6.2; B1): 2 to 64 members sorted by signer, each with
     * its node wallet and Polygon wallet. Payload text signer:nodeWallet:evmWallet,... (node wallet
     * base58); foundersToAdd is always empty in a relayed set (Decision 6).
     */
    static final class Members implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        final String[] signers;
        final byte[][] nodes;
        final String[] evms;

        Members(String[] signers, byte[][] nodes, String[] evms) {
            this.signers = signers;
            this.nodes = nodes;
            this.evms = evms;
        }

        private static String evm(String s) {
            if (Enc.isZero(Enc.bytes(s, 20, "mismatch"))) {
                throw Cert.bad();
            }
            return s;
        }

        /** The vault's rules: 2-64 members, signers strictly ascending, nothing zero, node wallets distinct. */
        static Members parse(String payload) {
            String[] e = payload.split(",", -1);
            int n = e.length;
            if (n < 2 || n > 64) {
                throw Cert.bad();
            }
            Members m = new Members(new String[n], new byte[n][], new String[n]);
            for (int i = 0; i < n; i++) {
                String[] p = e[i].split(":", -1);
                if (p.length != 3) {
                    throw Cert.bad();
                }
                m.signers[i] = evm(p[0]);
                m.nodes[i] = Enc.keyOrNull(p[1]);
                m.evms[i] = evm(p[2]);
                if (m.nodes[i] == null || Enc.isZero(m.nodes[i])
                        || i > 0 && m.signers[i].compareTo(m.signers[i - 1]) <= 0) {
                    throw Cert.bad();
                }
                for (int j = 0; j < i; j++) {
                    if (Arrays.equals(m.nodes[j], m.nodes[i])) {
                        throw Cert.bad();
                    }
                }
            }
            return m;
        }

        /** hashStruct(SignerSet) of this set with nonce and freezeFounders, foundersToAdd empty. */
        byte[] hashStruct(long nonce, boolean freeze) {
            return Enc.hashSignerSet(nonce, signers, nodes, evms, new String[0], freeze);
        }

        int indexOfSigner(String signer) {
            int i = Arrays.binarySearch(signers, signer);
            return i < 0 ? -1 : i;
        }

        int indexOfNode(byte[] node) {
            for (int i = 0; i < nodes.length; i++) {
                if (Arrays.equals(nodes[i], node)) {
                    return i;
                }
            }
            return -1;
        }

        /** The payload text (the form parse reads). */
        String text() {
            StringBuilder sb = new StringBuilder();
            for (int i = 0; i < signers.length; i++) {
                sb.append(i == 0 ? "" : ",").append(signers[i]).append(':').append(Enc.encode(nodes[i]))
                        .append(':').append(evms[i]);
            }
            return sb.toString();
        }
    }

    /**
     * Ids applied once (§5.4): a watermark below which every id is done, and a 256-bit window above
     * it. add beyond the window throws `limit`.
     */
    static final class Done implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        static final int WINDOW = 256;
        long below;
        final long[] w = new long[4];

        boolean has(long id) {
            if (id < below) {
                return true;
            }
            long o = id - below;
            return o < WINDOW && (w[(int) (o >>> 6)] >>> (o & 63) & 1) != 0;
        }

        void add(long id) {
            if (id < below) {
                return;
            }
            long o = id - below;
            if (o >= WINDOW) {
                throw Err.err("limit", "id beyond the window");
            }
            w[(int) (o >>> 6)] |= 1L << o;
            int k = 0;
            while (k < WINDOW && (w[k >>> 6] >>> (k & 63) & 1) != 0) {
                k++;
            }
            for (; k >= 64; k -= 64) {
                w[0] = w[1];
                w[1] = w[2];
                w[2] = w[3];
                w[3] = 0;
                below += 64;
            }
            if (k > 0) {
                for (int j = 0; j < 4; j++) {
                    w[j] = w[j] >>> k | (j < 3 ? w[j + 1] << (64 - k) : 0);
                }
                below += k;
            }
        }
    }

    /** The last sequence number applied per subject (§5.4, M6), for at most max subjects (`limit`). */
    static final class Seqs implements java.io.Serializable {
        private static final long serialVersionUID = 1L;
        final int max;
        final java.util.TreeMap<String, Long> last = new java.util.TreeMap<>();
        /** The time each subject last applied, Long.MAX_VALUE while a decision of it is pending (Decisions: an idle one may make room). */
        final java.util.TreeMap<String, Long> at = new java.util.TreeMap<>();

        Seqs(int max) {
            this.max = max;
        }

        boolean newer(String key, long seq) {
            Long l = last.get(key);
            return l == null || Long.compareUnsigned(seq, l) > 0;
        }

        void set(String key, long seq) {
            if (!last.containsKey(key) && last.size() >= max) {
                throw Err.err("limit", "too many subjects");
            }
            last.put(key, seq);
        }
    }
