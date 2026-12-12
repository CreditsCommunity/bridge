"""Exchange's rows of the certificate matrix (plan Tasks 9-10): Genesis, SignerSet and ExchangeCredit (majority,
window 256). Task 11 adds BandDay and Payout.

Targets: "Exchange" is the contract after its genesis; "Exchange(unlinked)" a fresh one, for the Genesis row
(replaying a genesis needs a contract that has not applied one).
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "exchange"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import xenv  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("x-matrix-relayer")
        self.keys, self.members, self.set_hash = xenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcExchange", xenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target == "Exchange":
                assert c.relay(self.who, xenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        n = len(self.members)
        return n // 2 + 1 if row.type in ("Genesis", "ExchangeCredit") else max(2, min(n // 2 + 1, 7))

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    keys = certs.make_keys(3, "x-member-next")
    return env.signer.signer_set(1, xenv.members(keys))


def credit(env):
    """Credit 0, a buy of 1 csUSDC that finds no ask: applied, its amount back as one debit."""
    return env.signer.cert("ExchangeCredit", [0, 0, cm.key("x-matrix-buyer"), 1_000_000, 0])


ROWS = [
    Row("Genesis", "Exchange(unlinked)",
        lambda env: xenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Exchange", next_set,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    Row("ExchangeCredit", "Exchange", credit,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
]
