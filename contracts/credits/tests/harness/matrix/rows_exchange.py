"""Exchange's rows of the certificate matrix (plan Tasks 9-11): Genesis, SignerSet, ExchangeCredit (majority,
window 256), BandDay (majority, the next day, no channel) and Payout (T, an ended epoch).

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
        return n // 2 + 1 if row.type in ("Genesis", "ExchangeCredit", "BandDay") else max(2, min(n // 2 + 1, 7))

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    keys = certs.make_keys(3, "x-member-next")
    return env.signer.signer_set(1, xenv.members(keys))


DAY = 86_400_000


def band_day(env):
    """The held band kept for the next day: the clock moves to that day once, the certificate is built once."""
    if "band_day" not in env._made:
        day = env.clock.now // DAY + 1
        env.clock.set(day * DAY)
        env._made["band_day"] = env.signer.cert("BandDay", [day, 50_000, 47_500, 60_000])
    return env._made["band_day"]


def payout(env):
    """Part 0 of epoch 0 (an empty pot: nothing credited, applied), once epoch 0 has ended."""
    if "payout" not in env._made:
        env.clock.set(max(env.clock.now, xenv.T0 + 7 * DAY))
        env._made["payout"] = env.signer.cert("Payout", [0, 0, None], f"{cm.b58(cm.key('x-matrix-payee'))}:1")
    return env._made["payout"]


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
    Row("BandDay", "Exchange", band_day,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    Row("Payout", "Exchange", payout,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
]
