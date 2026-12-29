"""Per-contract builders of tests/perf_bounds.py (plan Task 8, Decision 17).

A builder is tests/bounds/<contract>.py (CsUsdcToken -> token.py, CsUsdcProbe -> probe.py) with:

- ``state_target: int`` - the synthetic size of the contract's worst-case state (its StateBudgetTest),
  printed against the measured state;
- ``consts: dict`` (optional) - the build constants (tools/build.py --const) the deploy needs;
- ``build_max(env)`` - fills every bounded structure to its bound through public calls (S16: keys,
  nonce floors, the copy of 64 members, flags, pending decisions, channel ends), with env.small scaling
  the sizes down for a local smoke run; env.save(label) keeps a state to time calls at, "max" is saved
  after build_max returns;
- ``calls(env) -> list[Call]`` - every state-changing method and every getter to time at its state, each
  with its exact expected outcome (legacy T19 Important): an answer (Answer) or a refusal message
  (Refused), compared exactly. A call that does not take its path fails the run.
"""
import dataclasses


@dataclasses.dataclass(frozen=True)
class Answer:
    """The call succeeds and answers exactly value (the executor's plain value: str, int, ...)."""
    value: object


@dataclasses.dataclass(frozen=True)
class Refused:
    """The call fails with exactly this contract message ('<prefix>: <detail>')."""
    message: str


@dataclasses.dataclass
class Call:
    """One timed call. who None: a getter (executeByteCodeMultiple, nothing kept); else a transaction
    by who (a key, bytes). args are executor Variants (contract.L, S, D, ...). state: the saved state
    label it runs at (each repetition starts from the same state bytes)."""
    label: str
    who: object
    method: str
    args: tuple = ()
    expect: object = None
    state: str = "max"
