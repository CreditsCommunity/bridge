"""Attest on the executor (plan Tasks 27-28): its genesis, a copy of n members, the mirror of their records, attestations.

    a = setup(deploy, clock)                  # deployed, genesis applied, 14 members, every member's status relayed
    a.attest(3, a.today, "conditions", "112:1111")      # relayer 3 (key and node wallet 3; relayer id 100 + 3)
    a.conditions(112)                         # getConditions(112) as a dict

n = 14 members make T = 7 and the majority 8, so the two differ. Relayer i is key i of the genesis, node wallet
cm.key("t-node-<i>"), relayer id 100 + i, mirror slot i (the statuses are relayed in that order, seq i + 1).
The helpers of the Token tests (tenv) make the genesis and the signer, so an Attest and a Token set up here share set 0.
"""
import dataclasses
import json
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tenv  # noqa: E402

REG, VAULT, T0 = tenv.REG, tenv.VAULT, tenv.T0
set0, members, consts_for, genesis_cert = tenv.set0, tenv.members, tenv.consts_for, tenv.genesis_cert
VERSION = tenv.VERSIONS
DAY = 86_400_000
HOUR = 3_600_000
APPLIED, ACTIVE, INACTIVE, EXITING, EXITED, SLASHED, REJECTED, CANCELLED = range(8)
K_COND, K_PART = "conditions", "participation"
K_PARAM, K_ADMIT, K_RETIRE, K_BLOCK = 1, 2, 3, 9


def wallet(i):
    """A trusted-wallet key for the reports: 32 bytes, ordered by i."""
    return (i + 1).to_bytes(32, "big")


def report(day, wallets):
    """The participation payload of a whole list: day|0|1|listHash|w1,w2,... (wallets sorted by key)."""
    keys = [wallet(w) for w in sorted(wallets)]
    return f"{day}|0|1|0x{certs.keccak(b''.join(keys)).hex()}|" + ",".join(cm.b58(k) for k in keys)


def chunk_payload(day, idx, count, list_hash, wallets):
    return f"{day}|{idx}|{count}|0x{list_hash.hex()}|" + ",".join(cm.b58(wallet(w)) for w in sorted(wallets))


@dataclasses.dataclass
class A:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    clock: object
    relayer: bytes = cm.key("a-relayer")

    @property
    def n(self):
        return len(self.members)

    @property
    def today(self):
        return self.clock.now // DAY

    def node(self, i):
        return self.members[i].node

    # ---- statuses ----
    def status_cert(self, seq, rid, node, status, cs=None, vote_start=0, vote_end=0, signers=None):
        cs = cs if cs is not None else cm.key(f"a-cs-{rid}")
        return self.signer.cert("RelayerStatus", [seq, rid, node, status, cs, vote_start, vote_end], signers=signers)

    def maj(self):
        return list(range(self.n // 2 + 1))

    def relay_status(self, seq, rid, node, status, **kw):
        kw.setdefault("signers", self.maj())
        return self.c.relay(self.relayer, self.status_cert(seq, rid, node, status, **kw))

    def mirror_up(self, status=ACTIVE):
        """Every member's status: seq i + 1, relayer id 100 + i, in key order."""
        for i in range(self.n):
            assert self.relay_status(i + 1, 100 + i, self.node(i), status) == "applied"

    def refused_cert(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)

    # ---- decisions ----
    def decision(self, pid, kind, key="", value="", seq=1, executed_at=0, signers=None):
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value),
                                             executed_at], f"{key}|{value}",
                                signers=self.maj() if signers is None else signers)

    def decide(self, pid, kind, key="", value="", seq=1, executed_at=0, signers=None):
        return self.c.relay(self.relayer, self.decision(pid, kind, key, value, seq, executed_at, signers))

    def getj(self, getter, *args):
        t = self.c.get(getter, *args)
        return json.loads(t) if t else {}

    # ---- attest ----
    def args(self, period, kind, payload, version=VERSION):
        return cm.L(period), cm.S(kind), cm.S(payload), cm.S(version)

    def attest(self, i, period, kind, payload, version=VERSION, who=None):
        return self.c.ok(who or self.node(i), "attest", *self.args(period, kind, payload, version))

    def refused(self, i, period, kind, payload, prefix, version=VERSION, who=None):
        return self.c.fails(who or self.node(i), "attest", *self.args(period, kind, payload, version), prefix=prefix)

    # ---- getters ----
    def conditions(self, rid):
        t = self.c.get("getConditions", cm.L(rid))
        return json.loads(t) if t else {}

    def attestation(self, kind, period, chunk=0):
        t = self.c.get("getAttestation", cm.S(kind), cm.L(period), cm.I(chunk))
        return json.loads(t) if t else {}

    def trust(self, wallet_key):
        return json.loads(self.c.get("getTrust", cm.S(cm.b58(wallet_key))))

    def report_days(self):
        return json.loads(self.c.get("getReportDays"))

    def state(self):
        return json.loads(self.c.get("getState"))


def deploy_attest(deploy, n=14, label="t-member", **extra):
    keys, ms, h = set0(n, label)
    consts = consts_for(h, **extra)
    return deploy("CsUsdcAttest", consts), keys, ms, h, consts


def setup(deploy, clock, n=14, mirror=True):
    c, keys, ms, h, consts = deploy_attest(deploy, n)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("a-relayer"), genesis_cert(signer, ms, h)) == "applied"
    a = A(c, signer, ms, consts, clock)
    if mirror:
        a.mirror_up()
    return a
