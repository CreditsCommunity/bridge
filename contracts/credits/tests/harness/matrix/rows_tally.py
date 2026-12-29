"""Tally's rows of the certificate matrix (plan Task 29): Genesis (more than half of set 0, SET0_HASH), SignerSet (T of the
copy, the vault's rule) and RelayerStatus (a majority of the copy, a per-wallet seq: an older one is counted, not applied).
Task 31b adds Decision (a majority; one target per kind: a row is one (type, target) pair): block, admitVersion, retireVersion.

Three founders: T and every majority are 2. Targets: "Tally" is the contract after its genesis; "Tally(unlinked)" a fresh
one, for the Genesis row; "Tally(block)", "Tally(admitVersion)" and "Tally(retireVersion)" (2.0.0 admitted first), one per
Decision kind.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "tally"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tallyenv  # noqa: E402
from checks import Row  # noqa: E402

NODE = cm.key("y-matrix-node")


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("y-matrix-relayer")
        self.keys, self.members, self.set_hash = tallyenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=tallyenv.REG, vault=tallyenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcTally", tallyenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Tally(unlinked)":
                assert c.relay(self.who, tallyenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            if target == "Tally(retireVersion)":
                assert c.relay(self.who, self.signer.cert("Decision", decision_values(90, tallyenv.K_ADMIT, "2.0.0", "", at=self.clock.now),
                                                          "2.0.0|")) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getApplication", cm.L(100)) + "#" + c.get("getVoters", cm.I(0), cm.I(100)) + "#" + c.get("getParams")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, tallyenv.members(certs.make_keys(3, "y-member-next")))


def status(env):
    return env.signer.cert("RelayerStatus", [7, 100, NODE, tallyenv.APPLIED, cm.key("y-matrix-cs"), 5, 6])


def older_status(env):
    return env.signer.cert("RelayerStatus", [6, 100, NODE, tallyenv.APPLIED, cm.key("y-matrix-cs"), 5, 6])


def decision_values(pid, kind, key, value, seq=1, at=0):
    return [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), at]


def decision(kind, key):
    def build(env):
        return env.signer.cert("Decision", decision_values(7, kind, key, "", at=env.clock.now), f"{key}|")
    return build


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Tally(unlinked)", lambda env: tallyenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Tally", next_set, CHECKS),
    Row("RelayerStatus", "Tally", status, CHECKS | {"superseded_seq"}, older=older_status, superseding=True),
    Row("Decision", "Tally(block)", decision(tallyenv.K_BLOCK, ""), CHECKS),
    Row("Decision", "Tally(admitVersion)", decision(tallyenv.K_ADMIT, "2.0.0"), CHECKS),
    Row("Decision", "Tally(retireVersion)", decision(tallyenv.K_RETIRE, "2.0.0"), CHECKS),
]
