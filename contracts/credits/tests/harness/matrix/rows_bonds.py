"""Bonds' rows of the certificate matrix (plan Tasks 12-13): Genesis (more than half of set 0, every set-0 bond bound),
SignerSet (T of the copy, the vault's rule), RelayerStatus (majority, per-wallet seq) and FalseClaim (majority,
falseId once in a 2,048-bit done-set; the genesis locked every founder, so it slashes).

Targets: "Bonds" is the contract after its genesis; "Bonds(unlinked)" a fresh one whose founders are bonded and
bound, for the Genesis row.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "bonds"))

import benv  # noqa: E402
import contract as cm  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("b-matrix-relayer")
        self.founders = [benv.Relayer(f"m{i}") for i in range(3)]
        self.signer, self.genesis = benv.Env(deploy, clock, c=object()).genesis_cert(self.founders)
        self._made = {}

    def fresh(self, target):
        b = benv.Env(self.deploy, self.clock)
        if target == "Bonds(unlinked)":
            for r in self.founders:
                b.bonded(r)
        return b.c

    def contract(self, target):
        if target not in self._made:
            c = self.fresh("Bonds(unlinked)")
            if target == "Bonds":
                assert c.relay(self.who, self.genesis) == "applied"
            self._made[target] = c
        return self._made[target]

    def need(self, row):
        n = len(self.founders)
        return n // 2 + 1 if row.type in ("Genesis", "RelayerStatus", "FalseClaim") else max(2, min(n // 2 + 1, 7))

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, [r.member(1) for r in env.founders])


def older_status(env):
    return env.signer.cert("RelayerStatus", [6, 0, env.founders[0].node, benv.RS_ACTIVE, env.founders[0].ret, 0, 0])


def status(env):
    return env.signer.cert("RelayerStatus", [7, 0, env.founders[0].node, benv.RS_INACTIVE, env.founders[0].ret, 0, 0])


def false_claim(env):
    return env.signer.cert("FalseClaim", [5, env.founders[0].signer(), 3, b"\x11" * 32, cm.key("b-prover"), env.clock.now])


ROWS = [
    Row("Genesis", "Bonds(unlinked)", lambda env: env.genesis,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Bonds", next_set,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    Row("RelayerStatus", "Bonds", status,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis", "superseded_seq"},
        older=older_status, superseding=True),
    Row("FalseClaim", "Bonds", false_claim,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
]
