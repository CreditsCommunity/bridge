"""The certificate matrix (plan Task 6, S12, N8): every row of matrix/rows_*.py against every check.

A check a row declares runs; every other check is reported as skipped with its reason, never as passed.
With no rows yet, test_registry skips explicitly ("0 rows, skipped").
"""
import importlib
import pathlib
import sys

import pytest

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import checks  # noqa: E402


def load_rows():
    """[(make_env, row)] of every rows_<contract>.py, in file-name order."""
    out = []
    for f in sorted(HERE.glob("rows_*.py")):
        mod = importlib.import_module(f.stem)
        out += [(mod.make_env, r) for r in mod.ROWS]
    return out


ROWS = load_rows()
CASES = [(env, r, c, runs) for (env, r), (_, c, runs) in
         ((er, p) for er in ROWS for p in checks.plan([er[1]]))]


def test_registry():
    if not ROWS:
        pytest.skip("0 rows, skipped")
    ids = [r.id for _, r in ROWS]
    assert len(ids) == len(set(ids)), "one row per (type, target)"
    assert all(r.checks for _, r in ROWS), "every row declares at least one check"


@pytest.mark.parametrize("make_env,row,check,runs", CASES, ids=[f"{r.id}:{c}" for _, r, c, _ in CASES])
def test_cert_matrix(make_env, row, check, runs, deploy, clock):
    if not runs:
        pytest.skip(f"{check} not declared for {row.id}")
    env = make_env(deploy, clock)
    getattr(checks, check)(env, row)
