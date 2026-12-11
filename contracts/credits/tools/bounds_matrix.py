#!/usr/bin/env python3
"""Which contracts the CI bounds job measures (plan Decision 17, S17, N9).

    bounds_matrix.py --event push|workflow_dispatch --ref REF --before SHA --after SHA [--request R]

Prints `contracts=<JSON list>` for $GITHUB_OUTPUT. A contract is measurable when it has a generated
file gen/<C>.java and a builder tests/bounds/<c>.py. Then:

- a dispatch measures what its `bounds` input asks: a contract name, `all`, or `all-heap` (every
  contract; Task 34 adds the seven states on one executor heap to the same job), and nothing when the
  input is empty;
- a push to main, or a push whose `before` is zero or unknown here (a new branch, a force push),
  measures every measurable contract;
- any other push measures the contracts whose gen/<C>.java or tests/bounds/<c>.py changed, and every
  one when tests/perf_bounds.py or tests/bounds/__init__.py changed.

Exit 1 when a non-test contract of manifest.json has no builder: its bounds would never be measured.
The controller batches pushes that change lib or shared modules (each changes every gen/ file).
"""
import argparse
import json
import pathlib
import re
import subprocess
import sys

CREDITS = pathlib.Path(__file__).resolve().parent.parent
PREFIX = "contracts/credits/"
COMMON = (PREFIX + "tests/perf_bounds.py", PREFIX + "tests/bounds/__init__.py")


def short(contract: str) -> str:
    return (contract[len("CsUsdc"):] if contract.startswith("CsUsdc") else contract).lower()


def measurable(root: pathlib.Path = CREDITS) -> list:
    """Contracts with a gen/ file and a bounds builder, sorted."""
    return sorted(p.stem for p in (root / "gen").glob("*.java")
                  if (root / "tests" / "bounds" / f"{short(p.stem)}.py").is_file())


def missing_builders(root: pathlib.Path = CREDITS) -> list:
    """Non-test contracts of manifest.json without tests/bounds/<c>.py: the gate would measure nothing."""
    m = json.loads((root / "manifest.json").read_text())
    return sorted(c for c, e in m["contracts"].items()
                  if not e.get("test") and not (root / "tests" / "bounds" / f"{short(c)}.py").is_file())


def select(available: list, *, event: str, ref: str, changed, request: str = "") -> list:
    """The contracts to measure; changed is None when the diff is unknown."""
    request = (request or "").strip()
    if event == "workflow_dispatch":
        if not request:
            return []
        if request in ("all", "all-heap"):
            return list(available)
        if request not in available:
            raise ValueError(f"bounds: {request!r} is not one of {available}")
        return [request]
    if ref == "refs/heads/main" or changed is None:
        return list(available)
    changed = set(changed)
    if changed & set(COMMON):
        return list(available)
    return [c for c in available
            if f"{PREFIX}gen/{c}.java" in changed or f"{PREFIX}tests/bounds/{short(c)}.py" in changed]


def changed_files(before: str, after: str):
    """Paths changed between before and after, or None when before is zero or not in this clone."""
    if not before or re.fullmatch(r"0+", before):
        return None
    try:
        subprocess.run(["git", "cat-file", "-e", before + "^{commit}"], check=True, capture_output=True)
        out = subprocess.run(["git", "diff", "--name-only", before, after], check=True, capture_output=True, text=True)
    except (subprocess.CalledProcessError, FileNotFoundError):
        return None
    return [line for line in out.stdout.splitlines() if line]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--event", required=True)
    ap.add_argument("--ref", required=True)
    ap.add_argument("--before", default="")
    ap.add_argument("--after", default="HEAD")
    ap.add_argument("--request", default="")
    a = ap.parse_args(argv)
    missing = missing_builders()
    if missing:
        print(f"bounds: no builder tests/bounds/<c>.py for {missing}: every non-test contract needs one",
              file=sys.stderr)
        return 1
    changed = None if a.event == "workflow_dispatch" else changed_files(a.before, a.after)
    try:
        out = select(measurable(), event=a.event, ref=a.ref, changed=changed, request=a.request)
    except ValueError as e:
        print(e, file=sys.stderr)
        return 1
    print("contracts=" + json.dumps(out))
    print(f"bounds: {out} (event {a.event}, ref {a.ref}, "
          f"{'diff unknown: all' if changed is None and a.event != 'workflow_dispatch' else 'from the diff'})",
          file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
