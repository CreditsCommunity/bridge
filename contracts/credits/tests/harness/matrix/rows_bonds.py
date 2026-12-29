"""Bonds' rows of the certificate matrix (plan Tasks 12-14): Genesis (more than half of set 0, every set-0 bond bound),
SignerSet (a majority of the copy, the vault's rule since revision 9.10), RelayerStatus (majority, per-wallet seq), FalseClaim (majority,
falseId once in a 2,048-bit done-set; the genesis locked every founder, so it slashes), VaultView (T, hour newer),
BondClear (two thirds, (nodeWallet, exitNonce) once) and Decision of kinds bond (two thirds, at once), reserve
(`uphold`, two thirds, at once), bondRelease (majority, 7 days) and block (majority, at once).

Four founders. Targets: "Bonds" is the contract after its genesis; "Bonds(unlinked)" a fresh one whose founders are
bonded and bound, for the Genesis row; "Bonds(exit)" after m0 left the copy (SignerSet 1 of m1-m3, its Leave, the vault
view) and 31 days; "Bonds(appeal)" with m3 slashed and under appeal; "Bonds(blocked)" blocked 730 days ago; "Bonds(bond)"
and "Bonds(block)" after the genesis (one target per Decision kind: a row is one (type, target) pair).
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "bonds"))

import benv  # noqa: E402
import certs  # noqa: E402
import contract as cm  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("b-matrix-relayer")
        self.founders = [benv.Relayer(f"m{i}") for i in range(4)]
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
            if target != "Bonds(unlinked)":
                assert c.relay(self.who, self.genesis) == "applied"
            b = benv.Env(self.deploy, self.clock, c=c, signer=self.signer, relayer=self.who)
            f = self.founders
            if target == "Bonds(exit)":
                b.exit(f, [f[0]])
                self.clock.advance(days=31)
                self.signer = b.signer
            elif target == "Bonds(appeal)":
                assert b.slash(f[3], 0) == "applied"
                c.ok(f[3].node, "appeal", cm.L(0), cm.S("0x" + "ab" * 32))
            elif target == "Bonds(blocked)":
                assert b.decide(900, benv.K_BLOCK, "", "") == "applied"
                self.clock.advance(days=730)
            self._made[target] = c
            self.bonds = b
        return self._made[target]

    def need(self, row):
        """3 of the four founders for every row (majority, T and two thirds of 4); BondClear two thirds of the 3 left."""
        return 2 if row.type == "BondClear" else 3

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


def vault_view(env):
    return env.signer.cert("VaultView", [env.clock.now // benv.HOUR, 1, 0, 0, 0, 0, False, 0])


def bond_clear(env):
    c = env.contract("Bonds(exit)")
    t = c.get("getBond", cm.S(env.founders[0].b58)).split("|")
    at = benv.canonical_at({"exitAt": t[9], "removedAt": t[10]})
    return env.signer.cert("BondClear", [env.founders[0].node, 1, at])


def decision(kind, key, value):
    def build(env):
        return env.signer.cert("Decision", [7, kind, 1, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                               f"{key}|{value}")
    return build


DECISION_CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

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
    Row("VaultView", "Bonds", vault_view,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    Row("BondClear", "Bonds(exit)", bond_clear,
        {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}),
    Row("Decision", "Bonds(bond)", decision(benv.K_BOND, "", "60000.000000"), DECISION_CHECKS),
    Row("Decision", "Bonds(appeal)", decision(benv.K_RESERVE, "0", "uphold"), DECISION_CHECKS),
    Row("Decision", "Bonds(blocked)", decision(benv.K_BOND_RELEASE, "final", ""), DECISION_CHECKS),
    Row("Decision", "Bonds(block)", decision(benv.K_BLOCK, "", ""), DECISION_CHECKS),
]
