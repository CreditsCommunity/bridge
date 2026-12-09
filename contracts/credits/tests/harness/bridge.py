"""Helpers for the CsUsdcBridge scenario tests on the node's executor harness.

The harness module (CreditsCommunity/node ci/contracts/executor_harness.py) is put on sys.path by
conftest.py from --node. Shared interface: see the plan's "Shared interfaces" section.
"""
import json
import os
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
        """getAccounts, with the two ledger identities checked (§10 I5 exactly; I4's sum of CS)."""
        a = self.getj("getAccounts")
        dec = {k: Decimal(v) for k, v in a.items()}
        assert dec["balances"] + dec["bidEscrow"] + dec["fund"] == dec["supply"], f"I5 broken: {a}"
        cs = (dec["csClaimable"] + dec["asksEscrow"] + dec["bonds"] + dec["bondDeposits"] + dec["reserve"]
              + dec["dust"])
        assert cs == dec["csLiabilities"], f"I4 liabilities do not add up: {a}"
        return a


def compile_source(ex, src: str):
    """Byte code of a contract source (slow: one compile per variant)."""
    c = h.Contract(ex, CLASS_NAME, src, key("deployer"), h.Recorder())
    assert c.compile(), "CsUsdcBridge variant does not compile: " + str(c.rec.steps[-1])
    return c.bco


def deploy_variant(ex, recorder, constants: dict, cache: dict = None) -> Bridge:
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
    return deploy(ex, recorder, bco, src=src)


def deploy(ex, recorder, bco=None, deployer=None, src=None) -> Bridge:
    """A fresh contract on executor ex; bco reuses compiled byte code (compiling is slow)."""
    c = h.Contract(ex, CLASS_NAME, src if src is not None else source(), deployer or key("deployer"), recorder)
    if bco is not None:
        c.bco = bco
    r = c.deploy()
    assert r and r["ok"], f"deploy failed: {r and r['error']}"
    c.get_methods()
    return Bridge(c)
