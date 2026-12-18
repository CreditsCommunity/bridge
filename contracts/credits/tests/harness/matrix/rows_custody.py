"""Custody's rows of the certificate matrix (plan Task 22): Genesis (more than half of set 0, SET0_HASH), SignerSet (T of
the copy, the vault's rule), Burn (a majority, strictly in order) and Decision(param) (`creditsConfirmations`, a majority).
Task 23 adds the false-claim source (no certificate in: `proveFalseSignature` takes none).

Three founders: T and every majority are 2. Targets: "Custody" is the contract after its genesis; "Custody(unlinked)" a
fresh one, for the Genesis row (a row is one (type, target) pair).
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "custody"))

import certs  # noqa: E402
import cenv  # noqa: E402
import contract as cm  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("c-matrix-relayer")
        self.keys, self.members, self.set_hash = cenv.set0(3, "c-member")
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcCustody", cenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Custody(unlinked)":
                assert c.relay(self.who, cenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getParams") + "#" + c.get("getNextWithdrawalId").__str__()


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, cenv.members(certs.make_keys(3, "c-member-next")))


def burn(env):
    return env.signer.cert("Burn", cenv.burn_values(0, cenv.ALICE, 5_000_000))


def decision(kind, key, value):
    def build(env):
        return env.signer.cert("Decision", [7, kind, 1, certs.payload_hash(key), certs.payload_hash(value),
                                            env.clock.now], f"{key}|{value}")
    return build


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Custody(unlinked)", lambda env: cenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Custody", next_set, CHECKS),
    Row("Burn", "Custody", burn, CHECKS),
    Row("Decision", "Custody(param)", decision(cenv.K_PARAM, "creditsConfirmations", "20"), CHECKS),
]
