"""Registry's rows of the certificate matrix (plan Task 25): BootstrapConditions (signed by Applied applicants, one signer is
enough: the rule counts values, not signatures), Genesis (more than half of its own set 0, in AwaitingVault),
ConditionsDay (`T` of the latest set) and VoteOutcome (a majority of the latest set, H4).

Three relayers apply, qualify and become the founders (T and the majority are 2). A BootstrapConditions relayed twice is
idempotent (spec §5.4: "idempotent"), so that row declares no replay check; its first-row-stays rule is a harness test.
Task 26 adds RelayerFlag (a superseding channel: an older seq is counted and `received`), Slashed and Decision
(admitVersion; an older seq of the same subject is `done`); all three at a majority of the latest set.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "registry"))

import certs  # noqa: E402,F401
import contract as cm  # noqa: E402
from checks import Row  # noqa: E402
from renv import Env as REnv, Relayer  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("r-matrix-relayer")
        self.rs = [Relayer(f"m{i}") for i in range(3)]
        self.signer = None
        self._made = {}

    def fresh(self, target):
        return REnv(self.deploy, self.clock).c

    def env(self, target):
        """The harness Env of target: Registry in Bootstrap (3 applicants), AwaitingVault or Normal (+ an applicant x)."""
        if target not in self._made:
            r = REnv(self.deploy, self.clock)
            for x in self.rs:
                r.apply(x)
            if target != "Registry(bootstrap)":
                r.conditions(self.rs)
                r.c.ok(self.rs[0].node, "activateBootstrap")
            if target == "Registry":
                r.relay(r.genesis_cert(self.rs))
                self.x = Relayer("x")
                self.xid = r.apply(self.x)
            self._made[target] = r
        r = self._made[target]
        self.signer = r.signer_of(self.rs, vault=None)
        return r

    def contract(self, target):
        return self.env(target).c

    def need(self, row):
        return 1 if row.type == "BootstrapConditions" else 2

    def state(self, c):
        return "#".join(c.get(g) for g in ("getState", "getChannels", "getRelayers", "getGenesis", "getVersions"))


def make_env(deploy, clock):
    return Env(deploy, clock)


def conditions(env):
    r = env.env("Registry(bootstrap)")
    return r.cond_cert(env.rs[0], {0: "1111", 1: "1111", 2: "1111"})


def genesis(env):
    r = env.env("Registry(awaiting)")
    return r.genesis_cert(env.rs)


def day(env):
    r = env.env("Registry")
    return r.day_cert(env.rs, [env.xid])


def outcome(env):
    r = env.env("Registry")
    return r.outcome_cert(env.rs, env.xid, r.relayer(env.xid)["voteStart"])


def flag(env, seq=5, on=True):
    r = env.env("Registry")
    return r.signer_of(env.rs).cert("RelayerFlag", [5, seq, env.rs[2].node, 2, on, r.clock.now])


def slashed(env):
    r = env.env("Registry")
    return r.signer_of(env.rs).cert("Slashed", [1, env.rs[2].node, env.rs[2].signer(0), r.clock.now, cm.key("prover"), 0])


def decision(env, pid=1, seq=5):
    r = env.env("Registry")
    return r.signer_of(env.rs).cert("Decision", [pid, 2, seq, certs.payload_hash("1.1.0"), certs.payload_hash(""), r.clock.now],
                                    "1.1.0|")


CORE = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("BootstrapConditions", "Registry(bootstrap)", conditions, {"threshold_edge", "noncanonical"}),
    Row("Genesis", "Registry(awaiting)", genesis, CORE),
    Row("ConditionsDay", "Registry", day, CORE),
    Row("VoteOutcome", "Registry", outcome, CORE),
    Row("RelayerFlag", "Registry", flag, CORE | {"superseded_seq"}, older=lambda e: flag(e, 4, False), superseding=True),
    Row("Slashed", "Registry", slashed, CORE),
    Row("Decision", "Registry", decision, CORE | {"superseded_seq"}, older=lambda e: decision(e, 2, 4)),
]
