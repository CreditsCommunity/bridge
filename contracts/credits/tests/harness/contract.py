"""Helpers for the Credits contract scenario tests on the node's executor harness (plan Task 2,
"Shared interfaces"; from the legacy harness/bridge.py).

Every test runs the deployable bytes: deploy_contract builds the contract with tools/build.py
(the pinned JDK, the constants given) and deploys its build/ classes as ByteCodeObjects sorted by
name; the executor's own compile is never used. executor_harness (CreditsCommunity/node
ci/contracts) is put on sys.path by conftest.py from --node.

With CREDITS_UNPRUNED=1 in the environment every contract is built from its unpruned text
(tools/assemble.py --no-prune) instead of the pruned gen/ file: CI runs the harness both ways and
compares the traces, the proof that pruning changes no behaviour (plan Task 8b, Decision 23).
"""
import hashlib
import json
import os
import pathlib
import sys

import executor_harness as h

CREDITS = pathlib.Path(__file__).resolve().parent.parent.parent
sys.path.insert(0, str(CREDITS / "tools"))

import assemble  # noqa: E402
import build  # noqa: E402

DEFAULT_TIME_MS = 1_700_000_000_000
# The network the harness builds for (the build supplies USDC_TOKEN per network, Decision 3).
NETWORK_NAME = "polygon"
NETWORK = dict(build.NETWORKS[NETWORK_NAME])


# ---- argument constructors (Variants) -------------------------------------------------------------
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


class Clock:
    """The block time every executor sees: executor_harness.BLOCK_TIME_MS, read by the stub's
    GetDateTime on every call."""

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


class Contract:
    """A deployed contract driven the way the node drives it (replaces the legacy Bridge)."""

    def __init__(self, name, contract):
        self.name = name
        self.contract = contract
        self.address = b58(contract.address)

    def call(self, who: bytes, method: str, *args) -> dict:
        return self.contract.call(who, method, *args)

    def ok(self, who: bytes, method: str, *args):
        r = self.call(who, method, *args)
        assert r["ok"], f"{self.name}.{method} failed: {r['error']}"
        return r["ret"]

    def fails(self, who: bytes, method: str, *args, prefix: str) -> str:
        """A call that must throw '<prefix>: ...': state unchanged, nothing emitted."""
        before = self.contract.state
        r = self.call(who, method, *args)
        assert not r["ok"], f"{self.name}.{method} succeeded, expected an error '{prefix}: ...'"
        message = error_message(r["error"])
        assert message.startswith(prefix), f"{self.name}.{method}: expected '{prefix}: ...', got '{r['error']}'"
        assert self.contract.state == before, "a failed call changed the state"
        assert not r.get("emitted"), "a failed call emitted transactions"
        return message

    def get(self, method: str, *args):
        r = self.contract.get(method, *args)
        assert r["ok"], f"getter {self.name}.{method} failed: {r['error']}"
        return r["ret"]

    def getj(self, method: str, *args):
        return json.loads(self.get(method, *args))

    def gett(self, method: str, *args) -> list:
        """A text getter (Custody): its lines."""
        return self.get(method, *args).splitlines()

    def pay(self, who: bytes, amount: str, text) -> dict:
        data = text.encode() if isinstance(text, str) else bytes(text)
        return self.call(who, "payable", v_dec(amount), v_bytes(data))

    def relay(self, who: bytes, cert) -> str:
        """relay(type, fields, payload, sigs) of a Cert (certs.py, Task 6)."""
        return self.ok(who, "relay", v_str(cert.type), v_str(cert.fields), v_str(cert.payload), v_str(cert.sigs))

    def channels(self) -> dict:
        """getChannels (Decision 18) as {"<channel>:<role>": (counter, acc)}; Custody's text lines too."""
        text = self.get("getChannels")
        if text.lstrip().startswith("["):
            rows = [(e["channel"], e["role"], e["counter"], e["acc"]) for e in json.loads(text)]
        else:
            rows = [tuple(line.split("|")) for line in text.splitlines() if line]
        return {f"{c}:{role}": (int(n), a) for c, role, n, a in rows}


# ---- builds and deploys ---------------------------------------------------------------------------
_built = {}


def unpruned():
    """True when the harness builds the unpruned text (CREDITS_UNPRUNED=1)."""
    return os.environ.get("CREDITS_UNPRUNED") == "1"


def _key(name, consts, patch=None):
    parts = [name, sorted((consts or {}).items())] + (["unpruned"] if unpruned() else []) + ([list(patch)] if patch else [])
    return hashlib.sha256(json.dumps(parts).encode()).hexdigest()[:12]


def build_dir(name: str, consts: dict = None, patch=None) -> pathlib.Path:
    """build/harness/<name>-<key of consts>/<name>: where deploy_contract builds name with consts."""
    return CREDITS / "build" / "harness" / f"{name}-{_key(name, consts, patch)}" / name


def load_classes(name: str, consts: dict = None, patch=None) -> list:
    """The build's classes of name as ByteCodeObjects sorted by name, built once per session (the
    harness network's EVM_CHAIN_ID and USDC_TOKEN for the constants name declares, then consts).

    patch (old, new), for a test that injects a bug only (Task 18: a shortfall can only come from a bug): the
    contract text with its one occurrence of old replaced by new; never a deployable build."""
    k = (name, _key(name, consts, patch))
    if k not in _built:
        out = build_dir(name, consts, patch)
        text = assemble.generate(name, prune=False)[f"{name}.java"] if unpruned() else None
        if patch:
            text = text if text is not None else (CREDITS / "gen" / f"{name}.java").read_text()
            assert text.count(patch[0]) == 1, f"patch: {patch[0]!r} must occur once in {name}"
            text = text.replace(patch[0], patch[1])
        build.build(name, {kk: str(v) for kk, v in (consts or {}).items()}, out.parent, network=NETWORK_NAME,
                    gen_text=text)
        files = sorted((out / "classes").glob("*.class"), key=lambda p: p.stem)   # class name, not file name
        _built[k] = [h.general.ByteCodeObject(name=p.stem, byteCode=p.read_bytes()) for p in files]
    return _built[k]


RACE_ERROR = "java.lang.NullPointerException: contract constants is null."
DEPLOY_ATTEMPTS = 3


def deploy_contract(ex, recorder, name: str, consts: dict = None, executor=None, deployer=None, patch=None) -> Contract:
    """A fresh contract name on executor ex, from the bytes build.py makes with consts.

    On the official 1518 executor (executor == "official") a deploy that fails with the WeakHashMap
    constants race (RACE_ERROR) is retried, up to DEPLOY_ATTEMPTS attempts; the failed step is
    removed from the recorder so the traces still compare step for step. Any other executor and any
    other error fail at once. The address is the harness's, derived from the class name."""
    bco = load_classes(name, consts, patch)
    for attempt in range(1, DEPLOY_ATTEMPTS + 1):
        n = len(recorder.steps)
        c = h.Contract(ex, name, "", deployer or key("deployer"), recorder)
        c.bco = bco
        r = c.deploy()
        if (r and not r["ok"] and executor == "official" and attempt < DEPLOY_ATTEMPTS
                and str(r.get("error") or "").startswith(RACE_ERROR)):
            del recorder.steps[n:]
            print(f"official 1518 WeakHashMap constants race (fixed in community 7b3e0d32), "
                  f"deploy of {name} retried (attempt {attempt + 1})", file=sys.stderr)
            continue
        break
    assert r and r["ok"], f"deploy of {name} failed: {r and r['error']}"
    c.get_methods()
    return Contract(name, c)
