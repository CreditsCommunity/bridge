"""Certificates for the Credits contracts (plan Task 6, "Shared interfaces"; spec §5.4).

The reference side of lib/Cert, built with eth-account (never with the contract's code):

- TYPES: the 21 type strings of the certificate catalogue, verbatim, in catalogue order (SignerSet
  first, in the vault's domain; the other 20 in the domain CreditsUsdcBridgeCert; the four of
  revision 9.6 appended as 17-20).
- fields_text: the canonical `relay` fields of a certificate (Decision 6); parse_fields reads them back.
- struct_hash / digest: EIP-712 hashStruct and digest of a type's full values.
- TestSigner: signs certificates and SignerSet messages with test keys, signatures sorted by signer.
- key: the certificate key of Decision 7 (wallets base58, integers decimal).
- acc / check_channel: the channel accumulator of Decision 18 and the channel tests (a)-(c).

Nothing here imports the executor harness: tools/vectors/gen_certs.py and the pure-Python tests use
it without a node checkout.
"""
import dataclasses
import itertools
import json
from fractions import Fraction

from eth_account import Account
from eth_account.messages import encode_typed_data
from eth_utils import keccak

CERT_NAME, VAULT_NAME, VERSION = "CreditsUsdcBridgeCert", "CreditsUsdcVault", "1"
U63 = 2 ** 63 - 1                       # Decision 6: every uint64 and uint256 of a relay is at most Long.MAX_VALUE
PAYLOAD_MAX = 4096                      # Decision 6, spec §5.4 (cert-domain types)
SET_PAYLOAD_MAX = 64 * 131 - 1          # SignerSet: 64 entries of signer(42):node(<=44):evm(42), comma-joined
MAX_SIGS = 64

TYPES = [
    "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,address[] foundersToAdd,"
    "bool freezeFounders)",
    "Genesis(bytes32 bridge,bytes32 token,bytes32 custody,bytes32 exchange,bytes32 attest,bytes32 tally,bytes32 gov,"
    "bytes32 bonds,bytes32 mint,bytes32 rewards,address vault,bytes32 initialSetHash,uint256 cap,uint256 dailyCap,"
    "uint256 conservativePrice,uint64 t0,bytes32 versionsHash)",
    "VaultView(bytes32 bridge,uint64 hour,uint256 userUsdc,uint64 nextDepositId,uint256 cap,uint256 dailyCap,"
    "uint64 signerNonce,bool withdrawOnly,uint64 blockedDepositId)",
    "Mint(bytes32 bridge,uint64 depositId,bytes32 to,uint256 amount,uint64 maxCsPrice,bytes32 evmTxHash)",
    "Burn(bytes32 bridge,uint64 withdrawalId,uint8 kind,bytes32 from,address to,uint256 amount,bytes32 creditsTo,"
    "address fallback)",
    "ExchangeCredit(bytes32 bridge,uint64 creditId,uint8 kind,bytes32 wallet,uint256 amount,uint64 price)",
    "ExchangeDebits(bytes32 bridge,uint64 fromId,uint64 toId,bytes32 payloadHash)",
    "Slashed(bytes32 bridge,uint64 slashId,bytes32 nodeWallet,address signer,uint64 slashedAt,bytes32 prover,"
    "uint256 reserveCs)",
    "RelayerFlag(bytes32 bridge,uint8 source,uint64 seq,bytes32 nodeWallet,uint8 reason,bool on,uint64 at)",
    "RelayerStatus(bytes32 bridge,uint64 seq,uint64 relayerId,bytes32 nodeWallet,uint8 status,bytes32 csReturn,"
    "uint64 voteStart,uint64 voteEnd)",
    "ConditionsDay(bytes32 bridge,uint64 day,bytes32 payloadHash)",
    "VoteOutcome(bytes32 bridge,uint64 relayerId,uint64 voteStart,bool passed,uint64 passedAt)",
    "BootstrapConditions(bytes32 bridge,uint64 day,bytes32 payloadHash)",
    "Participation(bytes32 bridge,uint64 epoch,uint8 source,bytes32 payloadHash)",
    "Payees(bytes32 bridge,uint64 epoch,bytes32 nodeWallet,bytes32 payloadHash)",
    "Payout(bytes32 bridge,uint64 epoch,uint32 part,bytes32 payloadHash)",
    "Decision(bytes32 bridge,uint64 proposalId,uint8 kind,uint64 seq,bytes32 keyHash,bytes32 valueHash,"
    "uint64 executedAt)",
    "FalseClaim(bytes32 bridge,uint64 falseId,address signer,uint64 withdrawalId,bytes32 claimHash,bytes32 prover,"
    "uint64 provedAt)",
    "BondClear(bytes32 bridge,bytes32 nodeWallet,uint64 exitNonce,uint64 at)",
    "BandDay(bytes32 bridge,uint64 day,uint64 ref,uint64 floor,uint64 ceil)",
    "MintOrder(bytes32 bridge,uint64 depositId,bytes32 to,uint256 net,uint256 fee,uint256 conversion,"
    "uint64 maxCsPrice)",
]
NAMES = [t[:t.index("(")] for t in TYPES]
TYPE_STRINGS = dict(zip(NAMES, TYPES))
(C_SIGNER_SET, C_GENESIS, C_VAULT_VIEW, C_MINT, C_BURN, C_EXCHANGE_CREDIT, C_EXCHANGE_DEBITS, C_SLASHED,
 C_RELAYER_FLAG, C_RELAYER_STATUS, C_CONDITIONS_DAY, C_VOTE_OUTCOME, C_BOOTSTRAP_CONDITIONS, C_PARTICIPATION,
 C_PAYEES, C_PAYOUT, C_DECISION, C_FALSE_CLAIM, C_BOND_CLEAR, C_BAND_DAY, C_MINT_ORDER) = range(21)

# The relayed fields of SignerSet (Decision 6): nonce|freezeFounders; the members are the payload.
SIGNER_SET_RELAY_FIELDS = [("uint64", "nonce"), ("bool", "freezeFounders")]


def fields(type_name):
    """[(type, name)] of a type string, in order (bridge first for the cert-domain types)."""
    ts = TYPE_STRINGS[type_name]
    return [tuple(p.rsplit(" ", 1)) for p in ts[ts.index("(") + 1:-1].split(",")]


def relay_fields(type_name):
    """The fields a `relay` carries: those after bridge (SignerSet: nonce, freezeFounders)."""
    return list(SIGNER_SET_RELAY_FIELDS) if type_name == "SignerSet" else fields(type_name)[1:]


# ---- base58 (Credits keys) --------------------------------------------------------------------------
B58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"


def b58(b: bytes) -> str:
    n = int.from_bytes(bytes(b), "big")
    out = ""
    while n:
        n, r = divmod(n, 58)
        out = B58[r] + out
    return "1" * (len(b) - len(bytes(b).lstrip(b"\0"))) + out


def b58decode(s: str) -> bytes:
    n = 0
    for c in s:
        n = n * 58 + B58.index(c)
    body = n.to_bytes((n.bit_length() + 7) // 8, "big") if n else b""
    return b"\0" * (len(s) - len(s.lstrip("1"))) + body


# ---- canonical text (Decision 6) --------------------------------------------------------------------
def _hex(b) -> str:
    return "0x" + bytes(b).hex()


def _b32(v) -> bytes:
    if isinstance(v, str):
        v = bytes.fromhex(v[2:] if v.startswith("0x") else v)
    v = bytes(v)
    if len(v) != 32:
        raise ValueError("bytes32 must be 32 bytes")
    return v


def _addr(v) -> str:
    v = v.lower()
    if len(v) != 42 or not v.startswith("0x"):
        raise ValueError("address must be 0x + 40 hex")
    int(v[2:], 16)
    return v


def _uint(v) -> int:
    if isinstance(v, bool) or not isinstance(v, int) or v < 0:
        raise ValueError(f"not a uint: {v!r}")
    return v


def value_text(typ: str, v) -> str:
    """One field as relay text: integers decimal, bytes32 and addresses 0x lowercase, bool 1/0."""
    if typ == "bytes32":
        return _hex(_b32(v))
    if typ == "address":
        return _addr(v)
    if typ == "bool":
        if not isinstance(v, bool):
            raise ValueError("bool expected")
        return "1" if v else "0"
    return str(_uint(v))


def fields_text(type_name: str, values: list) -> str:
    """The canonical `relay` fields: the values after bridge (SignerSet: [nonce, freeze]), `|`-joined."""
    decl = relay_fields(type_name)
    if len(values) != len(decl):
        raise ValueError(f"{type_name} takes {len(decl)} relay fields, got {len(values)}")
    return "|".join(value_text(t, v) for (t, _), v in zip(decl, values))


def parse_fields(type_name: str, text: str) -> list:
    """fields_text read back: ints, bytes, address strings, bools."""
    out = []
    for (t, _), s in zip(relay_fields(type_name), text.split("|"), strict=True):
        if t == "bytes32":
            out.append(bytes.fromhex(s[2:]))
        elif t == "address":
            out.append(s)
        elif t == "bool":
            out.append(s == "1")
        else:
            out.append(int(s))
    return out


# ---- EIP-712 ------------------------------------------------------------------------------------------
def cert_domain(chain_id: int) -> dict:
    return {"name": CERT_NAME, "version": VERSION, "chainId": int(chain_id)}


def vault_domain(chain_id: int, vault: str) -> dict:
    return {"name": VAULT_NAME, "version": VERSION, "chainId": int(chain_id), "verifyingContract": _addr(vault)}


def message(type_name: str, values: list) -> dict:
    """The EIP-712 message of a type from its full values in type-string order (bridge included)."""
    decl = fields(type_name)
    if len(values) != len(decl):
        raise ValueError(f"{type_name} has {len(decl)} fields, got {len(values)}")
    msg = {}
    for (t, name), v in zip(decl, values):
        if t == "bytes32":
            v = _b32(v)
        elif t == "bytes32[]":
            v = [_b32(x) for x in v]
        elif t == "address":
            v = _addr(v)
        elif t == "address[]":
            v = [_addr(x) for x in v]
        elif t == "bool":
            v = bool(v)
        else:
            v = _uint(v)
        msg[name] = v
    return msg


def _full(type_name, values, domain):
    dom = [{"name": "name", "type": "string"}, {"name": "version", "type": "string"},
           {"name": "chainId", "type": "uint256"}]
    if "verifyingContract" in domain:
        dom.append({"name": "verifyingContract", "type": "address"})
    return {"types": {"EIP712Domain": dom, type_name: [{"name": n, "type": t} for t, n in fields(type_name)]},
            "primaryType": type_name, "domain": domain, "message": message(type_name, values)}


def _signable(type_name, values, domain):
    return encode_typed_data(full_message=_full(type_name, values, domain))


def struct_hash(type_name: str, values: list) -> bytes:
    """hashStruct of the full values in type-string order (bridge first; SignerSet: nonce, signers,
    nodeWallets, evmWallets, foundersToAdd, freezeFounders). The domain does not enter it."""
    return bytes(_signable(type_name, values, cert_domain(1)).body)


def separator(domain: dict) -> bytes:
    return bytes(_signable("ConditionsDay", [b"\0" * 32, 0, b"\0" * 32], domain).header)


def digest(type_name: str, values: list, domain: dict) -> bytes:
    s = _signable(type_name, values, domain)
    return keccak(b"\x19\x01" + bytes(s.header) + bytes(s.body))


def payload_hash(payload: str) -> bytes:
    return keccak(payload.encode("utf-8"))


# ---- members and certificates -----------------------------------------------------------------------
@dataclasses.dataclass(frozen=True)
class Member:
    signer: str            # Polygon signing key (evmSigner), 0x + 40 lowercase hex
    node: bytes            # node wallet, 32 bytes
    evm: str               # Polygon wallet

    def text(self) -> str:
        return f"{_addr(self.signer)}:{b58(self.node)}:{_addr(self.evm)}"


def members_text(members) -> str:
    """The SignerSet payload: signer:nodeWallet:evmWallet,... sorted by signer (node wallet base58)."""
    return ",".join(m.text() for m in sorted(members, key=lambda m: _addr(m.signer)))


def signer_set_values(nonce: int, members, freeze: bool) -> list:
    ms = sorted(members, key=lambda m: _addr(m.signer))
    return [nonce, [m.signer for m in ms], [bytes(m.node) for m in ms], [m.evm for m in ms], [], bool(freeze)]


@dataclasses.dataclass
class Cert:
    type: str
    fields: str
    payload: str
    sigs: str


class TestSigner:
    """Signs certificates with test keys (eth-account LocalAccount). `signers` are indexes into keys;
    None means every key. Signatures are 0x + 130 hex each, concatenated, sorted by signer."""
    __test__ = False                    # not a pytest class

    def __init__(self, keys: list, *, chain_id=137, bridge: bytes, vault: str | None = None):
        self.keys = list(keys)
        self.chain_id = int(chain_id)
        self.bridge = _b32(bridge)
        self.vault = vault

    def addresses(self) -> list:
        return [k.address.lower() for k in self.keys]

    def sign(self, digest_: bytes, signers=None) -> str:
        idx = range(len(self.keys)) if signers is None else signers
        sigs = sorted((self.keys[i].address.lower(), bytes(self.keys[i].unsafe_sign_hash(digest_).signature))
                      for i in idx)
        return "".join(_hex(s) for _, s in sigs)

    @staticmethod
    def recover(digest_: bytes, sig_text: str) -> str:
        """The signer (0x + 40 lowercase hex) of one 0x + 130 hex signature."""
        return Account._recover_hash(digest_, signature=bytes.fromhex(sig_text[2:])).lower()

    def domain(self, type_name: str) -> dict:
        if type_name == "SignerSet":
            if self.vault is None:
                raise ValueError("SignerSet needs the vault address")
            return vault_domain(self.chain_id, self.vault)
        return cert_domain(self.chain_id)

    def values(self, type_name: str, relay_values: list, payload: str = "") -> list:
        """The full values of a cert-domain type: bridge, then relay_values; a payloadHash given as
        None is filled with keccak256(payload)."""
        vals = list(relay_values)
        for i, (t, name) in enumerate(relay_fields(type_name)):
            if name == "payloadHash" and vals[i] is None:
                vals[i] = payload_hash(payload)
        return [self.bridge] + vals

    def cert(self, type_name: str, values: list, payload: str = "", signers=None) -> Cert:
        if type_name == "SignerSet":
            raise ValueError("use signer_set")
        full = self.values(type_name, values, payload)
        d = digest(type_name, full, self.domain(type_name))
        return Cert(type_name, fields_text(type_name, full[1:]), payload, self.sign(d, signers))

    def signer_set(self, nonce: int, members: list, signers=None, *, freeze: bool | None = None) -> Cert:
        """The vault's SignerSet message as a relay (Decision 6): fields nonce|freezeFounders, payload the
        members sorted by signer, foundersToAdd empty. freeze defaults to the spec's rule: set 0 false,
        every later set true."""
        freeze = nonce > 0 if freeze is None else freeze
        d = digest("SignerSet", signer_set_values(nonce, members, freeze), self.domain("SignerSet"))
        return Cert("SignerSet", fields_text("SignerSet", [nonce, freeze]), members_text(members), self.sign(d, signers))

    def digest_of(self, cert: Cert) -> bytes:
        """The digest a target verifies for cert (from its text)."""
        vals = parse_fields(cert.type, cert.fields)
        if cert.type == "SignerSet":
            ms = [Member(s, b58decode(n), e) for s, n, e in (x.split(":") for x in cert.payload.split(","))]
            return digest("SignerSet", signer_set_values(vals[0], ms, vals[1]), self.domain("SignerSet"))
        return digest(cert.type, [self.bridge] + vals, self.domain(cert.type))

    def resign(self, cert: Cert, signers=None) -> Cert:
        """The same certificate signed by other keys (threshold edges, stale sets)."""
        return Cert(cert.type, cert.fields, cert.payload, self.sign(self.digest_of(cert), signers))


def make_keys(n: int, label: str = "member") -> list:
    """n deterministic LocalAccounts (keccak256 of label-i): public test keys, never funded."""
    return [Account.from_key(keccak(text=f"{label}-{i}")) for i in range(n)]


# ---- keys (Decision 7) ------------------------------------------------------------------------------
def key(type_name: str, values: list) -> str:
    """The certificate key of Decision 7 from the relay values (after bridge)."""
    v = values
    if type_name == "Genesis":
        return "0"
    if type_name == "RelayerFlag":                       # source, seq, nodeWallet, reason
        return f"{v[0]}:{b58(v[2])}:{v[3]}:{v[1]}"
    if type_name == "RelayerStatus":                     # seq, relayerId, nodeWallet
        return f"{b58(v[2])}:{v[0]}"
    if type_name in ("VoteOutcome", "Participation", "Payout"):
        return f"{v[0]}:{v[1]}"
    if type_name == "Payees":
        return f"{v[0]}:{b58(v[1])}"
    if type_name == "BondClear":                         # nodeWallet, exitNonce
        return f"{b58(v[0])}:{v[1]}"
    return str(v[0])


# ---- record leaves (Decision 8) ----------------------------------------------------------------------
def pad32(v: int) -> bytes:
    """An unsigned integer as one 32-byte big-endian word (EIP-712 uint256 encoding)."""
    return _uint(v).to_bytes(32, "big")


def debit_leaf(debit_id: int, credit_id: int, kind: int, wallet: bytes, units: int) -> bytes:
    """Exchange's debit leaf (R3, spec §5.7.2): keccak256(pad32(debitId) ‖ pad32(creditId) ‖ pad32(kind) ‖
    wallet32 ‖ pad32(units)), the recordHash of the `debits` channel."""
    return keccak(pad32(debit_id) + pad32(credit_id) + pad32(kind) + _b32(wallet) + pad32(units))


# ---- Mint's order (spec §5.5b step 3, revision 8 §5.7.1 step 2, R2) --------------------------------------
# Mint's parameters at the genesis, in 10^-6 units (the rates as Fractions of 1): bridgeFee 0.05 (the minimum), bridgeFeeRate 0.5 %, minDeposit 5,
# conversionRate 2 %, conversionMin 1, conversionMax 20, swapFee 0.1 %.
MINT_PARAMS = {"bridgeFee": 50_000, "minDeposit": 5_000_000, "conversionRate": Fraction(2, 100),
               "conversionMin": 1_000_000, "conversionMax": 20_000_000, "swapFee": Fraction(1, 1000),
               "bridgeFeeRate": Fraction(5, 1000)}


def bridge_fee(amount, minimum=MINT_PARAMS["bridgeFee"], rate=Fraction(5, 1000)):
    """max(bridgeFee, floor(amount × bridgeFeeRate)) in 10^-6 units, at most the amount (spec §11)."""
    return min(amount, max(minimum, int(rate * amount)))


MAX_CS_PRICE = 10 ** 12          # Amt.MAX_PRICE (1,000,000 csUSDC per CS) in 10^-6 units; the vault refuses a deposit above it (C-1)


def clamp_max_price(deposit_max_cs_price: int) -> int:
    """The maxCsPrice a relayer signs in Mint for a deposit already made (spec §5.5b step 1, C-1): the deposit's
    own value, at most MAX_CS_PRICE. The vault refuses higher values now; this guards the deposits of a vault that
    did not, and the clamp never changes a fill (no ask is above MAX_CS_PRICE)."""
    return min(deposit_max_cs_price, MAX_CS_PRICE)


def mint_order(amount, params=None, to_is_genesis=False, blocked=False):
    """The reference (net, fee, conversion) of a Mint of `amount` units: bridge = bridge_fee(A) (none while blocked); budget = floor6(min(conversionRate × (A − bridge), conversionMax)), raised to conversionMin
    when A − bridge ≥ 10 × conversionMin; none while blocked or when `to` is one of the nine genesis addresses
    (N8); swap = ceil6(swapFee × budget) on the budget, whether or not it fills (R2). fee = bridge + swap,
    conversion = budget − swap, net = A − bridge − budget, so net + fee + conversion = A."""
    p = {**MINT_PARAMS, **(params or {})}
    bridge = 0 if blocked else bridge_fee(amount, p["bridgeFee"], p["bridgeFeeRate"])
    n = amount - bridge
    budget = swap = 0
    if not blocked and not to_is_genesis:
        budget = min(int(p["conversionRate"] * n), p["conversionMax"])
        if budget < p["conversionMin"] and n >= 10 * p["conversionMin"]:
            budget = p["conversionMin"]
        swap = -(-p["swapFee"] * budget // 1)
        swap = int(swap)
    return n - budget, bridge + swap, budget - swap


# ---- the relayers' BandDay (spec §5.7.3, revision 9.7 review M-7) -----------------------------------------
BAND_THRESHOLDS = (10_000_000, 100_000_000, 1_000_000_000, 10_000_000_000)   # bandMinTrade's four values (units)
MAX_PRICE = 10 ** 12                                                        # 10^6 csUSDC per CS in 10^-6 units
WEEK_MS = 7 * 86_400_000
RISK_UP = ("bandDown", "bandUp")            # a larger value raises the risk
RISK_DOWN = ("bandMinTrade", "bandIdleDays")  # a smaller value raises the risk


def band_params(params_at_t0, t0):
    """Gov's band parameters as they count at T0 = 00:00 UTC of the day: params_at_t0 is {"previous": {...},
    "current": {...}, "executedAt": ms}; the current values count if executed by T0, a risk-raising one (a larger
    bandDown or bandUp, a smaller bandMinTrade or bandIdleDays) only if executed by T0 − 7 days."""
    prev, cur, at = params_at_t0["previous"], params_at_t0["current"], params_at_t0["executedAt"]
    out = {}
    for k in RISK_UP + RISK_DOWN:
        raises = cur[k] > prev[k] if k in RISK_UP else cur[k] < prev[k]
        out[k] = cur[k] if at <= (t0 - WEEK_MS if raises else t0) else prev[k]
    assert out["bandMinTrade"] in BAND_THRESHOLDS
    return out


def band_day(held, day_sums, last_qualifying, params_at_t0, blocked_at_t0):
    """The relayers' BandDay for a day, a pure function of on-chain values (§5.7.3): returns [day, ref, floor,
    ceil] in 10^-6 units, the values of the certificate after bridge.

    held: (day h, ref) of Exchange's held band; day_sums: (day, Σ CS, Σ csUSDC) where day is the certified day
    and the sums are getBandDay(day − 1) at the threshold equal to bandMinTrade; last_qualifying: Exchange's last
    qualifying day at that threshold (−1: none); a relayer passes no earlier a day than the genesis' (spec 9.12);
    params_at_t0: see band_params (bandDown, bandUp as Fractions or
    Decimals of 1, e.g. Decimal("0.05")); blocked_at_t0: Gov's block flag set by T0 (a neutral day: the held ref).
    """
    from fractions import Fraction
    h, held_ref = held
    day, cs, usdc = day_sums
    assert day > h
    p = band_params(params_at_t0, day * 86_400_000)
    down, up = Fraction(str(p["bandDown"])), Fraction(str(p["bandUp"]))
    if blocked_at_t0:
        ref = held_ref
    elif cs > 0:
        ref = usdc * 10 ** 6 // cs                                    # floor6(Σ csUSDC / Σ CS)
    else:
        decay = min(day - h, max(0, (day - 1) - last_qualifying - p["bandIdleDays"] + 1))
        ref = held_ref
        for _ in range(decay):                                        # each day's factor applied and floored
            ref = int(ref * (1 - down))
        ref = max(1, ref)
    ref = min(ref, MAX_PRICE)
    floor = -(-ref * (1 - down).numerator // (1 - down).denominator)  # ceil6(ref × (1 − down))
    ceil = max(int(ref * (1 + up)), ref + 1)                          # floor6(ref × (1 + up))
    return [day, ref, floor, ceil]


# ---- channel checksums (Decision 18) ----------------------------------------------------------------
def acc_term(channel: str, key_text: str, record_hash: bytes) -> int:
    return int.from_bytes(keccak(keccak(channel.encode()) + keccak(key_text.encode()) + _b32(record_hash)), "big")


def acc(channel: str, records: list) -> tuple:
    """The reference of Chan: (count, acc) over [(key text, recordHash)], acc = Σ keccak256(channelId ‖
    recordKey ‖ recordHash) mod 2^256 as 32 big-endian bytes, channelId = keccak256(channel name),
    recordKey = keccak256(key text)."""
    total = sum(acc_term(channel, k, h) for k, h in records) % (1 << 256)
    return len(records), total.to_bytes(32, "big")


def check_channel(contract, channel: str, role: str, records, *, resend, superseded=None) -> None:
    """The channel tests (a)-(c) of Decision 18 on one end (`getChannels` "<channel>:<role>").

    records: [(key text, recordHash)] the end must count, applied ones; superseded: those counted
    without being applied (superseding channels). resend(keys) re-sends the records of the given keys
    to the contract.
    (a) the end equals acc of the records in any order (the accumulator is order-free, so the order
        the test relayed in does not matter);
    (b) an end short of records differs from acc by a counter gap only: the missing keys (at most 3)
        are found, re-sent, and the end then equals acc;
    (c) each superseded record re-sent once more adds nothing.
    """
    records = list(records)
    superseded = list(superseded or [])
    every = records + superseded
    end = f"{channel}:{role}"
    want_n, want = acc(channel, every)
    assert acc(channel, list(reversed(every))) == (want_n, want)
    assert acc(channel, sorted(every)) == (want_n, want)

    def held():
        n, a = contract.channels()[end]
        return int(n), bytes.fromhex(a[2:]) if isinstance(a, str) else bytes(a)

    n, a = held()
    if (n, a) != (want_n, want):
        gap = want_n - n
        assert 0 < gap <= 3, f"{end}: counter {n} against {want_n} records: not a gap of 1-3 records"
        missing = None
        for combo in itertools.combinations(every, gap):
            rest = list(every)
            for r in combo:
                rest.remove(r)
            if acc(channel, rest) == (n, a):
                missing = combo
                break
        assert missing is not None, f"{end}: the end differs from every subset short of {gap} records"
        resend([k for k, _ in missing])
        assert held() == (want_n, want), f"{end}: re-sending {[k for k, _ in missing]} did not repair the gap"
    for k, _ in superseded:
        resend([k])
        assert held() == (want_n, want), f"{end}: a repeat of superseded {k} changed the end"


# ---- the digest of the ten snapshots (spec §7.6, M7; plan Task 30) ------------------------------------
# The contracts in the order of the digest (the contract ids of the plan, revision 9.6) and the number of words of each
# snapshot (the digest values, then count and acc of every channel end): the zeros a contract without a snapshot gives.
# Gov (Task 32): 21 = 1 (copy nonce) + 2 x 10 ends (sets, slashes, and decisions.<target> for the eight targets).
DIGEST_CONTRACTS = ("Token", "Custody", "Exchange", "Registry", "Attest", "Tally", "Gov", "Bonds", "Mint", "Rewards")
DIGEST_ZERO_WORDS = {"Token": 7 + 2 * 7, "Custody": 4 + 2 * 4, "Exchange": 7 + 2 * 4, "Registry": 2 + 2 * 11,
                     "Attest": 1 + 2 * 6, "Tally": 1 + 2 * 6, "Gov": 1 + 2 * 10, "Bonds": 5 + 2 * 5, "Mint": 4 + 2 * 6, "Rewards": 1 + 2 * 8}


def snapshot_lines(raw) -> list:
    """The kept snapshots of a getSnapshot answer as [(period, [word strings])], oldest first. Accepts the text of
    Token, Custody, Exchange, Bonds, Mint and Attest (period|w|w... lines joined by \\n), the JSON of Registry and Tally
    ([{"period","words":[...]}]), or an already parsed list."""
    if not isinstance(raw, str):
        return [(int(p), [str(w) for w in ws]) for p, ws in raw]
    if raw.lstrip().startswith("["):
        return [(int(e["period"]), [str(w) for w in e["words"]]) for e in json.loads(raw)]
    return [(int(line.split("|")[0]), line.split("|")[1:]) for line in raw.split("\n") if line]


def digest_word(value) -> bytes:
    """One 32-byte big-endian word: an integer (negative: two's complement), a decimal string, a boolean or 0x hex."""
    if isinstance(value, str):
        value = int(value, 16) if value.startswith("0x") else int(value)
    return (int(value) % (1 << 256)).to_bytes(32, "big")


def digest_words(snapshots, vault_values, period=None) -> bytes:
    """The 32-byte words a relayer hashes for the digest of `period` (spec §7.6): the period; then, for Token, Custody,
    Exchange, Registry, Attest, Tally, Gov, Bonds, Mint and Rewards in that order, the words of each contract's latest snapshot
    with period <= the digest period (none: DIGEST_ZERO_WORDS zero words); then the vault values (userUsdc, nextDepositId,
    cap, dailyCap, vault signer nonce, withdrawOnly) and invariantOk. snapshots is a dict by contract name or a list of ten
    in order; each entry is None, a raw getSnapshot answer or [(period, words)]. period defaults to the newest snapshot's.
    The digest is keccak256 of this (digest_hash)."""
    items = dict(zip(DIGEST_CONTRACTS, snapshots)) if not isinstance(snapshots, dict) else dict(snapshots)
    if set(items) - set(DIGEST_CONTRACTS) or len(vault_values) != 7:
        raise ValueError("ten contracts and seven vault values")
    lines = {n: snapshot_lines(items[n]) if items.get(n) is not None else [] for n in DIGEST_CONTRACTS}
    if period is None:
        period = max((p for ls in lines.values() for p, _ in ls), default=0)
    out = [digest_word(period)]
    for n in DIGEST_CONTRACTS:
        kept = [ws for p, ws in lines[n] if p <= period]
        words = kept[-1] if kept else ["0"] * DIGEST_ZERO_WORDS[n]
        out += [digest_word(w) for w in words]
    out += [digest_word(v) for v in vault_values]
    return b"".join(out)


def digest_hash(snapshots, vault_values, period=None) -> bytes:
    return keccak(digest_words(snapshots, vault_values, period))
