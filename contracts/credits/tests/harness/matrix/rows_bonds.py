"""Bonds' rows of the certificate matrix (plan Task 12): Genesis (more than half of set 0, every set-0 bond bound),
SignerSet (T of the copy, the vault's rule) and RelayerStatus (majority, per-wallet seq).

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
        return n // 2 + 1 if row.type in ("Genesis", "RelayerStatus") else max(2, min(n // 2 + 1, 7))

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, [r.member(1) for r in env.founders])


def status(env):
    return env.signer.cert("RelayerStatus", [7, 0, env.founders[0].node, benv.RS_INACTIVE, env.founders[0].ret, 0, 0])


ROWS = [
    Row("Genesis", "Bonds(unlinked)", lambda env: env.genesis,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Bonds", next_set,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    # superseded_seq is not declared: on a superseding channel target an older seq is counted on its first receipt
    # and answers `received` (spec §7.11, Decision 18), `done` only when repeated (test_bonds.py
    # test_status_seq_survives_compaction and test_old_newest_status_applied_below_seqwin cover both)
    Row("RelayerStatus", "Bonds", status,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
]
