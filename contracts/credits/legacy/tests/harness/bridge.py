"""Helpers for the CsUsdcBridge scenario tests on the node's executor harness.

The harness module (CreditsCommunity/node ci/contracts/executor_harness.py) is put on sys.path by
conftest.py from --node. Shared interface: see the plan's "Shared interfaces" section.
"""
import json
import os
import sys
from dataclasses import dataclass
from decimal import Decimal

import executor_harness as h
from eth_account import Account
from eth_account.signers.local import LocalAccount
from eth_utils import keccak

import variants

CONTRACT_SOURCE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "CsUsdcBridge.java")
CLASS_NAME = "CsUsdcBridge"
DEFAULT_TIME_MS = 1_700_000_000_000


# ---- argument constructors (Variants) -------------------------------------------------------
def v_long(i):
    return h.general.Variant(v_long=int(i))


v_int = h.v_int
v_str = h.v_str
v_dec = h.v_dec
v_bool = h.v_bool
v_bytes = h.v_bytes
L, I, S, D, B = v_long, v_int, v_str, v_dec, v_bool
b58 = h.b58
key = h.key


def source():
    with open(CONTRACT_SOURCE) as f:
        return f.read()


@dataclass
class Relayer:
    """A relayer's identities (§4.1): Credits node wallet and csReturn, Polygon wallet and signer.
    Keys are deterministic, so both executor runs see the same values (traces are compared)."""
    name: str
    node: bytes
    csreturn: bytes
    evm_wallet: LocalAccount
    evm_signer: LocalAccount
    url: str
    api: str
    slot: int = None
    id: int = None


def make_relayers(n: int, prefix="R") -> list:
    out = []
    for i in range(n):
        name = f"{prefix}{i}"
        out.append(Relayer(name=name, node=key(f"relayer:{name}:node"), csreturn=key(f"relayer:{name}:csreturn"),
                           evm_wallet=Account.from_key(keccak(text=f"relayer:{name}:evm-wallet")),
                           evm_signer=Account.from_key(keccak(text=f"relayer:{name}:evm-signer")),
                           url=f"https://{name.lower()}.relayer.test", api=f"https://{name.lower()}.relayer.test/api"))
    return out


CONTRACT_KEY = key("contract:" + CLASS_NAME)   # the harness derives the address from the class name


def bind_sigs(rel: Relayer, nonce: int, *, node: bytes = None, evm_signer: LocalAccount = None,
              cs_return: bytes = None, contract: bytes = None, chain_id: int = 137) -> tuple:
    """(walletSig, signerSig) as 0x + 130 hex: the Bind (§4.1) of rel's node wallet, evmWallet, evmSigner
    and csReturn with bindNonce nonce (chain 137: the default contract), signed by rel's evmWallet and
    by the signer key. Any part can be replaced (another signer for rotateSigner, another csReturn
    for setRelayerReturn)."""
    import eip712
    signer = evm_signer or rel.evm_signer
    msg = eip712.bind_message(node or rel.node, rel.evm_wallet.address, signer.address, cs_return or rel.csreturn,
                              chain_id, contract or CONTRACT_KEY, nonce)
    dom = eip712.bind_domain(chain_id)
    return ("0x" + eip712.sign(rel.evm_wallet.key, "Bind", msg, dom).hex(),
            "0x" + eip712.sign(signer.key, "Bind", msg, dom).hex())


DAY_MS = 86_400_000


def day_of(ms: int) -> int:
    """The UTC day index of a block time (attestation periods, §5.8)."""
    return ms // DAY_MS


def apply_relayer(b: "Bridge", rel: Relayer, version="v1") -> int:
    """bond + applyRelayer with the nonce getApplyNonce gives; sets rel.id and rel.slot."""
    r = b.pay(rel.node, "100000", "bond")
    assert r["ok"], r["error"]
    nonce = b.get("getApplyNonce", v_str(b58(rel.node)))
    w, s = bind_sigs(rel, nonce)
    rel.id = b.ok(rel.node, "applyRelayer", v_str(rel.evm_wallet.address.lower()),
                  v_str(rel.evm_signer.address.lower()), v_str(b58(rel.csreturn)), v_str(rel.url), v_str(rel.api),
                  v_str(version), v_str(w), v_str(s))
    rel.slot = b.getj("getRelayer", v_long(rel.id))["slot"]
    return rel.id


def conditions_payload(ids, values: dict, own: int) -> str:
    """The conditions payload (Decision 10): `id:DTF,...` sorted by id over ids, `uuu` for the
    submitter's own id and for ids without a value in values (id -> "DTF")."""
    return ",".join(f"{i}:{'uuu' if i == own else values.get(i, 'uuu')}" for i in sorted(ids))


def participation_payloads(day: int, keys) -> list:
    """The participation chunks (Decision 10) of the wallets keys (32-byte Credits keys) for day:
    sorted by raw key, 64 per chunk, listHash = keccak of the concatenated keys."""
    ks = sorted(set(bytes(k) for k in keys))
    list_hash = "0x" + keccak(b"".join(ks)).hex()
    count = max(1, (len(ks) + 63) // 64)
    return [f"{day}|{i}|{count}|{list_hash}|" + ",".join(b58(k) for k in ks[64 * i:64 * i + 64])
            for i in range(count)]


def attest(b: "Bridge", rel: Relayer, period: int, kind: str, payload: str, version="v1") -> str:
    return b.ok(rel.node, "attest", v_long(period), v_str(kind), v_str(payload), v_str(version))


def bootstrap(b: "Bridge", clock: "Clock", rels: list, activate=True) -> None:
    """Bootstrap: every relayer bonds and applies, attests the others' conditions true for today and
    submits yesterday's participation report with every node wallet; then (activate) the first
    relayer calls activateBootstrap: all become Active founders, state AwaitingVault, set 0."""
    for rel in rels:
        apply_relayer(b, rel)
    today = day_of(clock.now)
    ids = [r.id for r in rels]
    for rel in rels:
        attest(b, rel, today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, rel.id))
    for rel in rels:
        for chunk in participation_payloads(today - 1, [r.node for r in rels]):
            attest(b, rel, today - 1, "participation", chunk)     # "accepted" once the day is
    if activate:
        b.ok(rels[0].node, "activateBootstrap")


def usdc6(v) -> str:
    """A csUSDC amount or price with exactly 6 decimals (Decision 10)."""
    return f"{Decimal(str(v)):.6f}"


DEFAULT_VAULT = "0x" + "11" * 20


def link_payload(b: "Bridge", *, vault=DEFAULT_VAULT, chain_id=137, set_hash=None, cap="10000", daily="2000",
                 price="0.02") -> str:
    """The link payload (§5.8): vault|chainId|initialSignerSetHash|cap|dailyCap|conservativePrice,
    the hash of signer set 0 as the contract recorded it unless given."""
    h = set_hash or b.getj("getSignerSet", v_long(0))["hash"]
    return f"{vault}|{chain_id}|{h}|{usdc6(cap)}|{usdc6(daily)}|{usdc6(price)}"


def link(b: "Bridge", clock: "Clock", rels, *, vault=DEFAULT_VAULT, cap="10000", daily="2000", price="0.02") -> None:
    """More than half of the founders attest link (period 0): state Normal."""
    payload = link_payload(b, vault=vault, cap=cap, daily=daily, price=price)
    need = len(rels) // 2 + 1
    for i, rel in enumerate(rels[:need]):
        r = attest(b, rel, 0, "link", payload)
        assert r == ("accepted" if i == need - 1 else f"pending {i + 1}"), r


def normal(b: "Bridge", clock: "Clock", n: int, prefix="R") -> list:
    """A contract (fresh, given as b) in Normal with n founders: bootstrap, activateBootstrap, link.
    The founders are also kept as b.rels, the active relayers admit() uses."""
    rels = make_relayers(n, prefix)
    bootstrap(b, clock, rels)
    link(b, clock, rels)
    b.rels = list(rels)
    return rels


def voter_key(name: str) -> bytes:
    """A community voter's node wallet (a Credits key), deterministic."""
    return key(f"voter:{name}")


def voters_payloads(entries: dict) -> list:
    """The voters chunks (§5.8, Decision 10): `chunkIndex|chunkCount|wallet:E,...` of entries
    (32-byte key -> "1", "0" or "u"), sorted by raw key, 64 per chunk."""
    ks = sorted(bytes(k) for k in entries)
    count = max(1, (len(ks) + 63) // 64)
    return [f"{i}|{count}|" + ",".join(f"{b58(k)}:{entries[k]}" for k in ks[64 * i:64 * i + 64])
            for i in range(count)]


def attest_voters(b: "Bridge", rels, entries: dict, period: int = None) -> list:
    """Each relayer of rels attests every voters chunk of entries for period (default today);
    returns the answers of the last relayer."""
    p = period if period is not None else day_of(b.get("getTime"))
    out = []
    for rel in rels:
        out = [attest(b, rel, p, "voters", c) for c in voters_payloads(entries)]
    return out


def admit(b: "Bridge", clock: "Clock", rel: Relayer) -> None:
    """Task 10 (F15): rel bonds and applies in Normal; on the next UTC day T active relayers of
    b.rels attest every open relayer's conditions true; active relayers vote yes until the vote
    passes (one third of the relayers and of all eligible voters, D19); activate → Active. rel is
    appended to b.rels."""
    actives = b.rels
    apply_relayer(b, rel)
    clock.advance(days=1)                       # a new UTC day: one conditions payload per relayer per day
    today = day_of(clock.now)
    ids = [r["id"] for r in b.getj("getRelayers") if r["status"] in ("Applied", "Active", "Inactive")]
    t = b.getj("getThresholds")["t"]
    for a in actives[:t]:
        attest(b, a, today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, a.id))
    for a in actives:
        if b.getj("getApplication", v_long(rel.id))["passes"]:
            break
        b.ok(a.node, "voteApplication", v_long(rel.id), v_bool(True))
    assert b.ok(rel.node, "activate", v_long(rel.id)) == "Active"
    actives.append(rel)
    participate(b, clock)


PARTICIPATION_DIGEST = "0x" + "ab" * 32


def participate(b: "Bridge", clock: "Clock", rels=None) -> None:
    """Task 15 (Decision 17): every relayer of rels (default b.rels) does what is expected of it now:
    a digest of this hour (the same hash for all), today's conditions (every open relayer 111, its
    own entry uuu; skipped when it already attested today) and yesterday's participation report (the node wallets of rels). Tests that cross
    an epoch end call it in each hour and day with calls, so the participation rule (§8.6) keeps
    the relayers Active; admit() calls it after the activation."""
    rels = rels if rels is not None else b.rels
    hour = clock.now // HOUR_MS
    today = day_of(clock.now)
    ids = [r["id"] for r in b.getj("getRelayers") if r["status"] in ("Applied", "Active", "Inactive")]
    reports = participation_payloads(today - 1, [r.node for r in rels])
    for rel in rels:
        b.ok(rel.node, "submitDigest", v_long(hour), v_str(PARTICIPATION_DIGEST), v_str("v1"))
        r = b.call(rel.node, "attest", v_long(today), v_str("conditions"),
                   v_str(conditions_payload(ids, {i: "111" for i in ids}, rel.id)), v_str("v1"))
        # conditions are submitted once per relayer and day: an earlier one today stands
        assert r["ok"] or error_message(r["error"]).startswith("limit: one submission per relayer"), r
        for c in reports:
            attest(b, rel, today - 1, "participation", c)


HOUR_MS = 3_600_000


def vault_payload(*, user_usdc, next_deposit, cap="10000", daily="2000", nonce=0, wo=0, blocked=0) -> str:
    return f"{usdc6(user_usdc)}|{next_deposit}|{usdc6(cap)}|{usdc6(daily)}|{nonce}|{wo}|{blocked}"


def attest_vault(b: "Bridge", rels, *, user_usdc, next_deposit, cap="10000", daily="2000", nonce=0, wo=0,
                 blocked=0, period=None) -> None:
    """T active relayers attest the vault view of the current hour (§5.8 vault)."""
    t = b.getj("getThresholds")["t"]
    p = period if period is not None else b.get("getTime") // HOUR_MS
    payload = vault_payload(user_usdc=user_usdc, next_deposit=next_deposit, cap=cap, daily=daily, nonce=nonce,
                            wo=wo, blocked=blocked)
    for i, rel in enumerate(rels[:t]):
        r = attest(b, rel, p, "vault", payload)
        assert r == ("accepted" if i == t - 1 else f"pending {i + 1}"), r


def leave_sig(rel: Relayer, nonce: int, chain_id=137, contract: bytes = None) -> str:
    """The Leave signature (§4.1) of rel's evmWallet with bindNonce nonce."""
    import eip712
    msg = eip712.leave_message(rel.node, chain_id, contract or CONTRACT_KEY, nonce)
    return "0x" + eip712.sign(rel.evm_wallet.key, "Leave", msg, eip712.bind_domain(chain_id)).hex()


class Clock:
    """The block time every executor sees: executor_harness.BLOCK_TIME_MS, read by the stub's
    GetDateTime on every call (plan Decision 4)."""

    def set(self, ms: int) -> None:
        h.BLOCK_TIME_MS = int(ms)

    def advance(self, *, days=0, hours=0, minutes=0, seconds=0, ms=0) -> int:
        h.BLOCK_TIME_MS += ((days * 24 + hours) * 60 + minutes) * 60_000 + seconds * 1000 + ms
        return h.BLOCK_TIME_MS

    @property
    def now(self) -> int:
        return h.BLOCK_TIME_MS


def error_message(error: str) -> str:
    """The contract's message out of the executor's first line, e.g.
    'java.lang.IllegalStateException: amount: ...' -> 'amount: ...'."""
    error = error or ""
    marker = "IllegalStateException: "
    i = error.find(marker)
    return error[i + len(marker):] if i >= 0 else error


class Bridge:
    """A deployed CsUsdcBridge driven the way the node drives it."""

    def __init__(self, contract):
        self.contract = contract
        self.address = b58(contract.address)

    def call(self, who: bytes, method: str, *args) -> dict:
        return self.contract.call(who, method, *args)

    def ok(self, who: bytes, method: str, *args):
        r = self.call(who, method, *args)
        assert r["ok"], f"{method} failed: {r['error']}"
        return r["ret"]

    def fails(self, who: bytes, method: str, *args, prefix: str) -> str:
        before = self.contract.state
        r = self.call(who, method, *args)
        assert not r["ok"], f"{method} succeeded, expected an error '{prefix}: ...'"
        message = error_message(r["error"])
        assert message.startswith(prefix), f"{method}: expected '{prefix}: ...', got '{r['error']}'"
        assert self.contract.state == before, "a failed call changed the state"
        assert not r.get("emitted"), "a failed call emitted transactions"
        return message

    def get(self, method: str, *args):
        r = self.contract.get(method, *args)
        assert r["ok"], f"getter {method} failed: {r['error']}"
        return r["ret"]

    def getj(self, method: str, *args):
        return json.loads(self.get(method, *args))

    def pay(self, who: bytes, amount: str, text) -> dict:
        data = text.encode() if isinstance(text, str) else bytes(text)
        return self.call(who, "payable", v_dec(amount), v_bytes(data))

    def pay_fails(self, who: bytes, amount: str, text, prefix: str) -> str:
        """A payable that must throw (the node then returns the CS): state unchanged, nothing emitted."""
        data = text.encode() if isinstance(text, str) else bytes(text)
        return self.fails(who, "payable", v_dec(amount), v_bytes(data), prefix=prefix)

    def accounts(self) -> dict:
        """getAccounts, with the two ledger identities checked (§10 I5 exactly, with the csUSDC dust of D24;
        I4's sum of CS)."""
        a = self.getj("getAccounts")
        dec = {k: Decimal(v) for k, v in a.items()}
        assert dec["balances"] + dec["bidEscrow"] + dec["fund"] + dec["usdcDust"] == dec["supply"], f"I5 broken: {a}"
        cs = (dec["csClaimable"] + dec["asksEscrow"] + dec["bidFilledCs"] + dec["bonds"] + dec["bondDeposits"]
              + dec["reserve"] + dec["rewards"] + dec["dust"])
        assert cs == dec["csLiabilities"], f"I4 liabilities do not add up: {a}"
        return a


def compile_source(ex, src: str):
    """Byte code of a contract source (slow: one compile per variant)."""
    c = h.Contract(ex, CLASS_NAME, src, key("deployer"), h.Recorder())
    assert c.compile(), "CsUsdcBridge variant does not compile: " + str(c.rec.steps[-1])
    return c.bco


def deploy_variant(ex, recorder, constants: dict, cache: dict = None, executor=None) -> Bridge:
    """A fresh contract compiled with other compile-time constants (variants.with_constants). The
    address is the same as the default contract's (the harness derives it from the class name).
    The conftest fixture deploy_variant binds ex, recorder and a session cache: deploy_variant(constants)."""
    src = variants.with_constants(source(), constants)
    k = tuple(sorted(constants.items()))
    bco = cache.get(k) if cache is not None else None
    if bco is None:
        bco = compile_source(ex, src)
        if cache is not None:
            cache[k] = bco
    return deploy(ex, recorder, bco, src=src, executor=executor)


RACE_ERROR = "java.lang.NullPointerException: contract constants is null."
DEPLOY_ATTEMPTS = 3


def deploy(ex, recorder, bco=None, deployer=None, src=None, executor=None) -> Bridge:
    """A fresh contract on executor ex; bco reuses compiled byte code (compiling is slow).

    On the official 1518 executor (executor == "official") a deploy that fails with the
    WeakHashMap constants race (RACE_ERROR) is retried with a fresh contract, up to DEPLOY_ATTEMPTS
    attempts; the failed step is removed from the recorder so the traces still compare step for
    step. Any other executor (community, unknown) and any other error fail at once."""
    for attempt in range(1, DEPLOY_ATTEMPTS + 1):
        n = len(recorder.steps)
        c = h.Contract(ex, CLASS_NAME, src if src is not None else source(), deployer or key("deployer"), recorder)
        if bco is not None:
            c.bco = bco
        r = c.deploy()
        if (r and not r["ok"] and executor == "official" and attempt < DEPLOY_ATTEMPTS
                and str(r.get("error") or "").startswith(RACE_ERROR)):
            del recorder.steps[n:]
            print(f"official 1518 WeakHashMap constants race (fixed in community 7b3e0d32), "
                  f"deploy retried (attempt {attempt + 1})", file=sys.stderr)
            continue
        break
    assert r and r["ok"], f"deploy failed: {r and r['error']}"
    c.get_methods()
    return Bridge(c)
