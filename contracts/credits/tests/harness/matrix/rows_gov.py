"""Gov's rows of the certificate matrix (plan Task 32): Genesis (more than half of set 0, SET0_HASH) and SignerSet (T of the
copy, the vault's rule). Gov receives no other certificate: a Decision relayed to it is refused `state` (test_gov.py). Three
founders: T and every majority are 2. Targets: "Gov" is the contract after its genesis; "Gov(unlinked)" a fresh one, for the
Genesis row.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "gov"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import govenv  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("w-matrix-relayer")
        self.keys, self.members, self.set_hash = govenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=govenv.REG, vault=govenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcGov", govenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Gov(unlinked)":
                assert c.relay(self.who, govenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getBandParams")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, govenv.members(certs.make_keys(3, "g-member-next")))


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Gov(unlinked)", lambda env: govenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Gov", next_set, CHECKS),
]
