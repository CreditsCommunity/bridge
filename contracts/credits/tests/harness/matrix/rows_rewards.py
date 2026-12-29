"""Rewards' rows of the certificate matrix (plan Task 31a): Genesis (more than half of set 0, SET0_HASH), SignerSet (T of the
copy, the vault's rule) and RelayerStatus (a majority of the copy, a per-wallet seq: an older one is counted, not applied).
Task 31 adds Participation (a majority; once per (epoch, source), the last ended epoch), Payees (T of the copy, a member's
list, once per (epoch, member)) and Decision (a majority; one target per kind: a row is one (type, target) pair).

Three founders: T and every majority are 2. Targets: "Rewards" is the contract after its genesis; "Rewards(unlinked)" a fresh
one, for the Genesis row; "Rewards(ended-...)" after its genesis at the end of epoch 0 (the epoch of the Participation and Payees
rows); "Rewards(block)", "Rewards(param)", "Rewards(admitVersion)" and "Rewards(retireVersion)" (2.0.0 admitted first), one per
Decision kind.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "rewards"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import rwenv  # noqa: E402
from checks import Row  # noqa: E402

NODE = cm.key("w-matrix-node")


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("w-matrix-relayer")
        self.keys, self.members, self.set_hash = rwenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=rwenv.REG, vault=rwenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcRewards", rwenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Rewards(unlinked)":
                assert c.relay(self.who, rwenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            if target.startswith("Rewards(ended"):
                self.clock.set(rwenv.T0 + rwenv.EPOCH)
            if target == "Rewards(retireVersion)":
                assert c.relay(self.who, self.signer.cert("Decision", decision_values(90, rwenv.K_ADMIT, "2.0.0", "", at=self.clock.now),
                                                          "2.0.0|")) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getAccounting", cm.L(0)) + "#" + \
            c.get("getParams") + "#" + c.get("getPayout", cm.L(0), cm.I(0))


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, rwenv.members(certs.make_keys(3, "y-member-next")))


def status(env):
    return env.signer.cert("RelayerStatus", [7, 100, NODE, rwenv.APPLIED, cm.key("w-matrix-cs"), 5, 6])


def older_status(env):
    return env.signer.cert("RelayerStatus", [6, 100, NODE, rwenv.APPLIED, cm.key("w-matrix-cs"), 5, 6])


def participation(source):
    def build(env):
        p = ",".join(f"{cm.b58(m.node)}:10:10" for m in env.members)
        return env.signer.cert("Participation", [0, source, certs.payload_hash(p)], p)
    return build


def payees(env):
    p = f"{cm.b58(cm.key('w-matrix-payee'))}:5"
    return env.signer.cert("Payees", [0, env.members[0].node, certs.payload_hash(p)], p)


def decision_values(pid, kind, key, value, seq=1, at=0):
    return [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), at]


def decision(kind, key, value):
    def build(env):
        return env.signer.cert("Decision", decision_values(7, kind, key, value, at=env.clock.now), f"{key}|{value}")
    return build


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Rewards(unlinked)", lambda env: rwenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Rewards", next_set, CHECKS),
    Row("RelayerStatus", "Rewards", status, CHECKS | {"superseded_seq"}, older=older_status, superseding=True),
    Row("Participation", "Rewards(ended-mint)", participation(rwenv.SRC_MINT), CHECKS),
    Row("Participation", "Rewards(ended-attest)", participation(rwenv.SRC_ATTEST), CHECKS),
    Row("Participation", "Rewards(ended-tally)", participation(rwenv.SRC_TALLY), CHECKS),
    Row("Payees", "Rewards(ended-payees)", payees, CHECKS),
    Row("Decision", "Rewards(block)", decision(rwenv.K_BLOCK, "", ""), CHECKS),
    Row("Decision", "Rewards(param)", decision(rwenv.K_PARAM, "ownerShare", "0.5"), CHECKS),
    Row("Decision", "Rewards(admitVersion)", decision(rwenv.K_ADMIT, "2.0.0", ""), CHECKS),
    Row("Decision", "Rewards(retireVersion)", decision(rwenv.K_RETIRE, "2.0.0", ""), CHECKS),
]
