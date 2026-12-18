"""Registry on the executor (plan Tasks 24-26): relayers with their Bind signatures, applications, the status records.

    r = Env(deploy, clock)                 # a deployed Registry in Bootstrap
    a = Relayer("a")                       # node wallet, Polygon wallet, signer keys, csReturn
    r.apply(a)                             # applyRelayer with both Bind signatures (nonce from getApplyNonce)
    r.relayer(0)                           # getRelayer(0) as a dict; r.status(a) getRelayerStatus; r.bind(0, 0) getBind

Registry's own address is the `bridge` of every certificate and the `creditsContract` of every Bind it checks.
"""
import dataclasses
import json
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import eip712  # noqa: E402
import tenv  # noqa: E402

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
        self.cur = 0                       # index of the current signer key (rotateSigner moves it)

    @property
    def evm(self):
        return self.wallet.address.lower()

    @property
    def b58(self):
        return cm.b58(self.node)

    def signer(self, i=0):
        return self.keys[i].address.lower()

    def member(self, i=None):
        return certs.Member(self.signer(self.cur if i is None else i), self.node, self.evm)

    @property
    def key(self):
        """The current signer key (a LocalAccount)."""
        return self.keys[self.cur]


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

    # ---- Task 25: bootstrap, genesis, activation ----
    caller = cm.key("r-submitter")

    def day(self):
        return self.clock.now // DAY

    def signer_of(self, rs, **kw):
        """A TestSigner over the current keys of rs (certificates of Registry: bridge = its own key)."""
        return certs.TestSigner([x.key for x in rs], chain_id=CHAIN, bridge=self.reg, **kw)

    def cond_cert(self, who, rows, day=None):
        """BootstrapConditions signed by `who` (an applicant, with its current key); rows {relayerId: "DTFB"}."""
        payload = ",".join(f"{i}:{v}" for i, v in sorted(rows.items()))
        return self.signer_of([who]).cert("BootstrapConditions", [self.day() if day is None else day, None], payload)

    def relay(self, cert):
        return self.c.relay(self.caller, cert)

    def relay_args(self, cert):
        return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)

    def relay_refused(self, cert, prefix):
        return self.c.fails(self.caller, "relay", *self.relay_args(cert), prefix=prefix)

    def conditions(self, rs, ids=None, value="1111", day=None):
        """Every applicant of rs signs `value` for every other (ids: the subjects, default all of rs by position)."""
        ids = list(range(len(rs))) if ids is None else ids
        for who in rs:
            rows = {j: value for j in ids}
            self.relay(self.cond_cert(who, rows, day))

    def bootstrap(self, rs):
        """Apply every relayer (ids 0..), all conditions true from every one, then activateBootstrap by the first."""
        for x in rs:
            self.apply(x)
        self.conditions(rs)
        self.c.ok(rs[0].node, "activateBootstrap")

    def set_hash(self, nonce=0):
        return "0x" + json.loads(self.c.get("getSignerSet", cm.L(nonce)))["hash"][2:]

    def genesis_cert(self, founders, signers=None, versions=VERSION, set_hash=None, **kw):
        sg = self.signer_of(founders, vault=tenv.VAULT)
        vals = tenv.genesis_values(set_hash or self.set_hash(), **kw)
        vals[-1] = certs.payload_hash(versions)
        return sg.cert("Genesis", vals, certs.members_text([x.member() for x in founders]) + "|" + versions,
                       signers=signers)

    def to_normal(self, founders, others=()):
        """Bootstrap with the founders (and the applicants `others`), the vault linked: Registry Normal."""
        for x in others:
            self.apply(x)
        self.bootstrap(founders)
        self.relay(self.genesis_cert(founders))

    def outcome_cert(self, members, rid, vote_start, passed=True, at=None, signers=None):
        at = self.clock.now if at is None else at
        return self.signer_of(members).cert("VoteOutcome", [rid, vote_start, passed, at], signers=signers)

    def day_cert(self, members, ids, day=None, signers=None):
        payload = ",".join(str(i) for i in sorted(ids))
        return self.signer_of(members).cert("ConditionsDay", [self.day() if day is None else day, None], payload,
                                            signers=signers)
