"""Attest's rows of the certificate matrix (plan Task 27): Genesis (more than half of set 0, SET0_HASH), SignerSet (T of
the copy, the vault's rule) and RelayerStatus (majority of the copy, a per-wallet seq: an older one is counted, not
applied). Task 28 adds the Decision row (kinds admitVersion, retireVersion, param, block).

Three founders: T and every majority are 2. Targets: "Attest" is the contract after its genesis; "Attest(unlinked)" a
fresh one, for the Genesis row.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "attest"))

import aenv  # noqa: E402
import certs  # noqa: E402
import contract as cm  # noqa: E402
from checks import Row  # noqa: E402

NODE = cm.key("a-matrix-node")


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("a-matrix-relayer")
        self.keys, self.members, self.set_hash = aenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=aenv.REG, vault=aenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcAttest", aenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Attest(unlinked)":
                assert c.relay(self.who, aenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getConditions", cm.L(100))


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, aenv.members(certs.make_keys(3, "a-member-next")))


def status(env):
    return env.signer.cert("RelayerStatus", [7, 100, NODE, aenv.ACTIVE, cm.key("a-matrix-cs"), 0, 0])


def older_status(env):
    return env.signer.cert("RelayerStatus", [6, 100, NODE, aenv.APPLIED, cm.key("a-matrix-cs"), 0, 0])


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Attest(unlinked)", lambda env: aenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Attest", next_set, CHECKS),
    Row("RelayerStatus", "Attest", status, CHECKS | {"superseded_seq"}, older=older_status, superseding=True),
]
