"""The nine certificate checks of the matrix (plan Task 6; Review Focus 1 and 2; S12, N8).

A Row names one (type, target) pair and the checks that apply to it. `build(env) -> certs.Cert` makes a
valid certificate signed by every key of env.signer; `older(env)` (only for superseded_seq) makes a
certificate of the same subject with an older seq.

An Env (built by the rows module's make_env(deploy, clock)) gives the checks what they need:

    contract(name) -> contract.Contract        the deployed target, after its genesis
    signer: certs.TestSigner                    keys of the target's copy, member order
    who: bytes                                  the submitter
    clock: contract.Clock
    need(row) -> int                            the row's threshold on the copy
    state(c) -> str                             what must not change on a refusal (default getState)
    others(row) -> list[Contract]               contracts the type is not listed for   (wrong_target)
    fresh(target) -> Contract                   the target deployed, before its genesis (before_genesis)
    stale: certs.TestSigner                     keys of members a newer set removed      (stale_set)
    newcomer: certs.TestSigner                  a key of the next set, not in the copy   (lag)

A declared check whose Env piece is missing fails: a check is run or skipped, never passed vacuously.
"""
import dataclasses
from typing import Callable

CHECK_NAMES = ["threshold_edge", "replay", "replay_same_block", "wrong_target", "stale_set", "lag",
               "before_genesis", "noncanonical", "superseded_seq"]


@dataclasses.dataclass
class Row:
    type: str
    target: str
    build: Callable
    checks: set
    older: Callable | None = None
    # a superseding channel target (spec §7.11: statuses, flags.<source>): an older seq is counted on its first
    # receipt and answers `received`, then `done` on a repeat (Review Focus 2 read against §7.11, Task 12)
    superseding: bool = False
    # a row submitted through a method of its own instead of `relay` (Mint's `mint`, plan Task 20): the method name
    # and args(cert) -> the call's arguments (Variants); wrong_target, stale_set, lag and noncanonical are
    # relay-only and refused at declaration for such a row
    method: str | None = None
    args: Callable | None = None

    def __post_init__(self):
        unknown = set(self.checks) - set(CHECK_NAMES)
        if unknown:
            raise ValueError(f"{self.type} -> {self.target}: unknown checks {sorted(unknown)}")
        if "superseded_seq" in self.checks and self.older is None:
            raise ValueError(f"{self.type} -> {self.target}: superseded_seq needs older(env)")
        if self.method and (self.args is None or set(self.checks) & {"wrong_target", "stale_set", "lag", "noncanonical"}):
            raise ValueError(f"{self.type} -> {self.target}: a method row needs args(cert) and only the relay-free checks")

    @property
    def id(self) -> str:
        return f"{self.type}->{self.target}"


def plan(rows) -> list:
    """[(row, check, runs)] for every row and every check: runs is whether the row declared it."""
    return [(r, c, c in r.checks) for r in rows for c in CHECK_NAMES]


# ---- helpers ------------------------------------------------------------------------------------------
def _need(env, what):
    v = getattr(env, what, None)
    assert v is not None, f"the Env has no {what}: the declared check cannot run"
    return v


def _args(cert):
    from contract import v_str
    return v_str(cert.type), v_str(cert.fields), v_str(cert.payload), v_str(cert.sigs)


def _send(env, row, c, cert):
    """The row's submission: relay(cert), or the row's own method."""
    if row.method:
        return c.ok(env.who, row.method, *row.args(cert))
    return c.relay(env.who, cert)


def _refused(env, c, cert, prefix, row=None):
    before = env.state(c)
    if row is not None and row.method:
        msg = c.fails(env.who, row.method, *row.args(cert), prefix=prefix)
    else:
        msg = c.fails(env.who, "relay", *_args(cert), prefix=prefix)
    assert env.state(c) == before, f"refused relay ({msg}) changed the state"
    return msg


# ---- the checks ---------------------------------------------------------------------------------------
def threshold_edge(env, row):
    """need - 1 signatures: `signature`, nothing changes; need: applied or pending."""
    c = env.contract(row.target)
    cert = row.build(env)
    n = env.need(row)
    _refused(env, c, env.signer.resign(cert, list(range(n - 1))), "signature", row)
    assert _send(env, row, c, env.signer.resign(cert, list(range(n)))).split(" ")[0] in ("applied", "pending")


def _replay(env, row, advance):
    c = env.contract(row.target)
    cert = row.build(env)
    _send(env, row, c, cert)
    if advance:
        env.clock.advance(seconds=1)
    _refused(env, c, cert, "done", row)


def replay(env, row):
    """The same certificate in a later block: `done`, nothing changes."""
    _replay(env, row, True)


def replay_same_block(env, row):
    """The same certificate twice in one block: the second `done`, nothing changes."""
    _replay(env, row, False)


def wrong_target(env, row):
    """Every contract the type is not listed for: `state`."""
    others = _need(env, "others")(row)
    assert others, f"{row.id}: no contract without {row.type} to try"
    cert = row.build(env)
    for c in others:
        _refused(env, c, cert, "state")


def stale_set(env, row):
    """Signed only by members a newer set removed: `signature`."""
    stale = _need(env, "stale")
    c = env.contract(row.target)
    _refused(env, c, stale.resign(row.build(env)), "signature")


def lag(env, row):
    """need - 1 members plus a member of the next set: the newcomer does not count, `signature`."""
    new = _need(env, "newcomer")
    c = env.contract(row.target)
    cert = row.build(env)
    n = env.need(row)
    sigs = env.signer.resign(cert, list(range(n - 1))).sigs
    extra = new.resign(cert).sigs
    parts = sorted((s[i:i + 132] for s in (sigs, extra) for i in range(0, len(s), 132)),
                   key=lambda x: env.signer.recover(env.signer.digest_of(cert), x))
    _refused(env, c, dataclasses.replace(cert, sigs="".join(parts)), "signature")


def before_genesis(env, row):
    """A target before its genesis: `state`."""
    c = _need(env, "fresh")(row.target)
    _refused(env, c, row.build(env), "state", row)


def noncanonical(env, row):
    """Each non-canonical rewrite of the fields, with the same signatures: `mismatch`."""
    c = env.contract(row.target)
    cert = row.build(env)
    fs = cert.fields.split("|")
    variants = [cert.fields + "|", " " + cert.fields, cert.fields.replace("0x", "0X", 1)]
    for i, f in enumerate(fs):
        if f.isdigit():
            variants.append("|".join(fs[:i] + ["0" + f] + fs[i + 1:]))
            variants.append("|".join(fs[:i] + ["+" + f] + fs[i + 1:]))
        elif f.startswith("0x") and any(ch in "abcdef" for ch in f[2:]):
            variants.append("|".join(fs[:i] + [f.upper().replace("0X", "0x")] + fs[i + 1:]))
    variants.append("|".join(fs[:-1]))
    for v in dict.fromkeys(x for x in variants if x != cert.fields):
        _refused(env, c, dataclasses.replace(cert, fields=v), "mismatch")


def superseded_seq(env, row):
    """The newer certificate first, then one with an older seq for the same subject: `done`. On a superseding channel
    target the older one is first counted, not applied (`received`, spec §7.11), and `done` when repeated."""
    c = env.contract(row.target)
    c.relay(env.who, row.build(env))
    older = row.older(env)
    if row.superseding:
        assert c.relay(env.who, older) == "received"
    _refused(env, c, older, "done")


CHECKS = [threshold_edge, replay, replay_same_block, wrong_target, stale_set, lag, before_genesis, noncanonical,
          superseded_seq]
assert [f.__name__ for f in CHECKS] == CHECK_NAMES
