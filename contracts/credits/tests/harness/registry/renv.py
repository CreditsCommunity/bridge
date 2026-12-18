"""Registry on the executor (plan Tasks 24-26): relayers with their Bind signatures, applications, the status records.

    r = Env(deploy, clock)                 # a deployed Registry in Bootstrap
    a = Relayer("a")                       # node wallet, Polygon wallet, signer keys, csReturn
    r.apply(a)                             # applyRelayer with both Bind signatures (nonce from getApplyNonce)
    r.relayer(0)                           # getRelayer(0) as a dict; r.status(a) getRelayerStatus; r.bind(0, 0) getBind

Registry's own address is the `bridge` of every certificate and the `creditsContract` of every Bind it checks.
"""
import dataclasses
import json

import certs
import contract as cm
import eip712

CHAIN = 137
DAY = 86_400_000
HOUR = 3_600_000
VERSION = "1.0.0"
URL = "https://relayer.example/sig"
API = "https://relayer.example:9090"
APPLIED, ACTIVE, INACTIVE, EXITING, EXITED, SLASHED, REJECTED, CANCELLED = range(8)
NAMES = ["Applied", "Active", "Inactive", "Exiting", "Exited", "Slashed", "Rejected", "Cancelled"]


def sig(account, digest):
    return "0x" + bytes(account.unsafe_sign_hash(digest).signature).hex()


class Relayer:
    """A relayer: its node wallet, Polygon wallet, signer keys (key i) and csReturn."""

    def __init__(self, label, nkeys=20):
        self.label = label
        self.node = cm.key(f"r-node-{label}")
        self.wallet = certs.make_keys(1, f"r-wallet-{label}")[0]
        self.keys = certs.make_keys(nkeys, f"r-signer-{label}")
        self.ret = cm.key(f"r-ret-{label}")

    @property
    def evm(self):
        return self.wallet.address.lower()

    @property
    def b58(self):
        return cm.b58(self.node)

    def signer(self, i=0):
        return self.keys[i].address.lower()

    def member(self, i=0):
        return certs.Member(self.signer(i), self.node, self.evm)


@dataclasses.dataclass
class Env:
    deploy: object
    clock: object
    c: cm.Contract = None

    def __post_init__(self):
        if self.c is None:
            self.c = self.deploy("CsUsdcRegistry")
        self.reg = certs.b58decode(self.c.address)           # Registry's own key: the bridge and the Bind contract

    # ---- Bind signatures ----
    def bind_sigs(self, r, key, nonce, ret=None):
        d = eip712.bind_digest(r.node, r.evm, r.signer(key), ret or r.ret, CHAIN, self.reg, nonce)
        return sig(r.wallet, d), sig(r.keys[key], d)

    def leave_sig(self, r, nonce):
        return sig(r.wallet, eip712.leave_digest(r.node, CHAIN, self.reg, nonce))

    def apply_args(self, r, key=0, nonce=None, ret=None, version=VERSION, url=URL, api=API, wallet_sig=None,
                   signer_sig=None, wallet=None, signer=None):
        n = int(self.c.get("getApplyNonce", cm.S(r.b58))) if nonce is None else nonce
        ws, ss = self.bind_sigs(r, key, n, ret)
        return (cm.S(wallet or r.evm), cm.S(signer or r.signer(key)), cm.S(cm.b58(ret or r.ret)), cm.S(url), cm.S(api),
                cm.S(version), cm.S(ws if wallet_sig is None else wallet_sig),
                cm.S(ss if signer_sig is None else signer_sig))

    def apply(self, r, **kw):
        return int(self.c.ok(r.node, "applyRelayer", *self.apply_args(r, **kw)))

    def refused(self, r, prefix, **kw):
        return self.c.fails(r.node, "applyRelayer", *self.apply_args(r, **kw), prefix=prefix)

    def return_args(self, r, ret, nonce, key=0):
        ws, _ = self.bind_sigs(r, key, nonce, ret)
        return cm.S(cm.b58(ret)), cm.S(ws)

    # ---- getters ----
    def relayer(self, rid):
        t = self.c.get("getRelayer", cm.L(rid))
        return json.loads(t) if t else {}

    def relayers(self):
        return json.loads(self.c.get("getRelayers"))

    def bind(self, rid, k):
        t = self.c.get("getBind", cm.L(rid), cm.I(k))
        return json.loads(t) if t else {}

    def status(self, r):
        t = self.c.get("getRelayerStatus", cm.S(r.b58))
        return json.loads(t) if t else {}

    def state(self):
        return json.loads(self.c.get("getState"))

    # ---- the statuses channel (source) ----
    def status_record(self, r):
        """(key text, recordHash) of the last status published for r, from getRelayerStatus."""
        s = self.status(r)
        values = [s["seq"], s["relayerId"], r.node, s["status"], certs.b58decode(s["csReturn"]), s["voteStart"],
                  s["voteEnd"]]
        return f"{r.b58}:{s['seq']}", certs.struct_hash("RelayerStatus", [self.reg] + values)

    def channel(self, name):
        n, a = self.c.channels()[name]
        return n, bytes.fromhex(a[2:])
