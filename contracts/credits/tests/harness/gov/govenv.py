"""Gov on the executor (plan Task 32): its genesis, a copy of n members (node wallets are the callers), proposals, votes, execution
and the decisions it emits.

    g = setup(deploy, clock)                  # deployed, genesis applied, 7 members (majority 4, two thirds 5)
    pid = g.propose(0, "param", "bridgeFee", "0.1")   # member 0 proposes
    g.vote_n(pid, 4)                          # members 0..3 vote yes
    g.clock_to_end(pid); g.execute(pid)       # at the end of the vote, anyone executes

Relayer i is key i of the genesis and its node wallet is cm.key("t-node-<i>") (the helpers of the Token tests, tenv).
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
VOTING = 14 * DAY
TARGETS = ("Token", "Custody", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards")
K_PARAM, K_ADMIT, K_RETIRE, K_PRICE, K_CAP, K_GAS, K_MIN_DEPOSIT, K_BOND, K_BLOCK, K_MIGRATION, K_CONFLICT, K_RESERVE, \
    K_VOID, K_BOND_RELEASE = range(1, 15)


@dataclasses.dataclass
class G:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    clock: object
    relayer: bytes = cm.key("g-relayer")

    @property
    def n(self):
        return len(self.members)

    def node(self, i):
        return self.members[i].node

    def propose(self, i, kind, key="", value=""):
        return self.c.ok(self.node(i), "propose", cm.S(kind), cm.S(key), cm.S(value))

    def refused_propose(self, i, kind, key, value, prefix):
        return self.c.fails(self.node(i), "propose", cm.S(kind), cm.S(key), cm.S(value), prefix=prefix)

    def vote(self, i, pid, yes=True):
        return self.c.ok(self.node(i), "vote", cm.L(pid), cm.B(yes))

    def vote_n(self, pid, n, first=0):
        r = None
        for i in range(first, first + n):
            r = self.vote(i, pid)
        return r

    def execute(self, pid, who=None):
        return self.c.ok(who or self.relayer, "execute", cm.L(pid))

    def refused_execute(self, pid, prefix, who=None):
        return self.c.fails(who or self.relayer, "execute", cm.L(pid), prefix=prefix)

    def attach(self, pid, payload, who=None):
        return self.c.ok(who or self.relayer, "attachReserveList", cm.L(pid), cm.S(payload))

    def proposal(self, pid):
        t = self.c.get("getProposal", cm.L(pid))
        return json.loads(t) if t else {}

    def decision(self, pid):
        t = self.c.get("getDecision", cm.L(pid))
        return json.loads(t) if t else {}

    def state(self):
        return self.c.getj("getState")

    def ends(self):
        return self.c.getj("getChannels")

    def refused_cert(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)

    def decision_cert(self, pid, kind, key="", value="", seq=1, at=None):
        at = self.clock.now if at is None else at
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), at],
                                f"{key}|{value}")


def deploy_gov(deploy, n=7, label="t-member", **extra):
    keys, ms, h = set0(n, label)
    consts = consts_for(h, **extra)
    return deploy("CsUsdcGov", consts), keys, ms, h, consts


def setup(deploy, clock, n=7):
    c, keys, ms, h, consts = deploy_gov(deploy, n)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("g-relayer"), genesis_cert(signer, ms, h)) == "applied"
    return G(c, signer, ms, consts, clock)


def slashed_cert(g, slash_id, node, prover=None, cs=10_000_000, signer=None, at=None, signers=None):
    """A Slashed of Bonds (majority of the copy): slashId, node wallet, signer address, slashedAt, prover, reserveCs (10^-6 CS)."""
    at = g.clock.now if at is None else at
    signer = g.members[0].signer if signer is None else signer
    prover = cm.key(f"g-prover-{slash_id}") if prover is None else prover
    return g.signer.cert("Slashed", [slash_id, node, signer, at, prover, cs], signers=signers)


def slashed(g, slash_id, node, **kw):
    return g.c.relay(g.relayer, slashed_cert(g, slash_id, node, **kw))


def slash_json(g, slash_id):
    t = g.c.get("getSlash", cm.L(slash_id))
    return json.loads(t) if t else {}


def approved(g):
    return json.loads(g.c.get("getApproved"))
