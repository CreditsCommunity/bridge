"""Custody on the executor (plan Tasks 22-23): its genesis, a signer, withdrawal records made from Burn certificates.

    c = setup(deploy, clock)                  # deployed, genesis applied (three founders: T and the majority are 2)
    c.burn(0, ALICE, 5_000_000)               # `relay` of a Burn certificate (kind 0 to EVM)
    c.record(0)                               # getWithdrawal(0) as a dict

Amounts in certificates are 10^-6 units. The helpers of the Token tests (tenv) make the genesis and the signer, so a
Custody and a Token set up here share set 0.
"""
import dataclasses
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tenv  # noqa: E402

REG, VAULT, T0 = tenv.REG, tenv.VAULT, tenv.T0
set0, members, consts_for, genesis_cert = tenv.set0, tenv.members, tenv.consts_for, tenv.genesis_cert
HOUR = 3_600_000
DAY = 86_400_000
WEEK = 7 * DAY
K_PARAM, K_BLOCK = 1, 9
EVM = "0x" + "11" * 20
ZERO20 = "0x" + "00" * 20
ALICE = cm.key("c-alice")
FIELDS = ("id", "kind", "from", "to", "creditsTo", "fallback", "amount", "time", "hash")


def relay_args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def burn_values(w, frm, net, to=EVM, kind=0, credits_to=bytes(32), fallback=ZERO20):
    """The Burn fields after bridge, as Token's getBurn shows them."""
    return [w, kind, frm, to, net, credits_to, fallback]


@dataclasses.dataclass
class C:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    relayer: bytes = cm.key("c-relayer")

    def burn_cert(self, w, frm, net, to=EVM, kind=0, credits_to=bytes(32), fallback=ZERO20, signers=None):
        return self.signer.cert("Burn", burn_values(w, frm, net, to, kind, credits_to, fallback), signers=signers)

    def burn(self, w, frm, net, **kw):
        return self.c.relay(self.relayer, self.burn_cert(w, frm, net, **kw))

    def refused(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", *relay_args(cert), prefix=prefix)

    def decision(self, pid, kind, key="", value="", seq=1, executed_at=0, signers=None):
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value),
                                             executed_at], f"{key}|{value}", signers=signers)

    def decide(self, pid, kind, key="", value="", seq=1, executed_at=0, signers=None):
        return self.c.relay(self.relayer, self.decision(pid, kind, key, value, seq, executed_at, signers))

    def record(self, w):
        """getWithdrawal(w) as a dict, None when not kept."""
        t = self.c.get("getWithdrawal", cm.L(w))
        return dict(zip(FIELDS, t.split("|"))) if t else None

    def params(self):
        """getParams as (creditsConfirmations, proofDepthMs)."""
        a, b = self.c.get("getParams").split("|")
        return int(a), int(b)

    def nodes(self):
        return [cm.b58(x.node) for x in sorted(self.members, key=lambda x: x.signer)]


def setup(deploy, clock, n=3, patch=None, **extra):
    keys, ms, h = set0(n, "c-member")
    consts = consts_for(h, **extra)
    c = deploy("CsUsdcCustody", consts, patch) if patch else deploy("CsUsdcCustody", consts)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("c-relayer"), genesis_cert(signer, ms, h)) == "applied"
    return C(c, signer, ms, consts)
